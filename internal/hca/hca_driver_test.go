// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"

	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/steering"
)

// machine is a host whose memory is a slice.
type machine struct {
	mu         sync.Mutex
	memory     []byte
	free       uint64
	interrupts chan uint32
}

func newMachine() *machine {
	return &machine{memory: make([]byte, 1<<20), free: 1 << 12, interrupts: make(chan uint32, 1024)}
}

var errOutside = errors.New("outside")

func (m *machine) at(address uint64, size int) ([]byte, error) {
	if address > uint64(len(m.memory)) || uint64(size) > uint64(len(m.memory))-address {
		return nil, errOutside
	}
	return m.memory[address:][:size], nil
}

func (m *machine) ReadMemory(address uint64, p []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := m.at(address, len(p))
	copy(p, b)
	return err
}

func (m *machine) WriteMemory(address uint64, p []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := m.at(address, len(p))
	copy(b, p)
	return err
}

func (m *machine) Interrupt(vector uint32) { m.interrupts <- vector }

func (m *machine) page() uint64 {
	const size = 1 << 12
	at := m.free
	m.free += size
	_ = m.WriteMemory(at, make([]byte, size)) // a command may have used it
	return at
}

func (m *machine) get(address uint64, size int) []byte {
	b := make([]byte, size)
	_ = m.ReadMemory(address, b)
	return b
}

// cable is a wire whose other end is the test.
type cable struct {
	in, out   chan []byte
	mu        sync.Mutex
	unplugged bool
	busy      bool
	single    bool // it is busy after each frame
	flushes   int
	words     int // of all that went out, those that were no frames
	dropped   uint64
	ready     chan struct{}
}

func (c *cable) Send(frame []byte) {
	c.mu.Lock()
	c.busy = c.busy || c.single
	c.mu.Unlock()
	c.out <- bytes.Clone(frame)
}

func (c *cable) Signal(word []byte) {
	c.mu.Lock()
	c.words++
	c.mu.Unlock()
	c.Send(word)
}

func (c *cable) Ready() <-chan struct{} { return c.ready }
func (c *cable) Dropped() uint64        { return c.dropped }

func (c *cable) Flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flushes++
}

func (c *cable) Busy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.busy
}
func (c *cable) Frames() <-chan []byte { return c.in }
func (c *cable) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.unplugged
}

func (c *cable) setBusy(is bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.busy = is
}

func (c *cable) plug(in bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unplugged = !in
}

type lab struct {
	nic    *NIC
	cable  *cable
	fabric *cable // of an InfiniBand port
	ticks  chan time.Time
	alarms chan alarm    // the last that the worker has set, if nobody has taken it
	asked  chan struct{} // has something once the adapter has asked for the time
	close  func()
	clock  *clock.Driven
}

type alarm struct {
	after time.Duration
	ring  chan time.Time
}

// byHand is a clock whose timers the test rings. A worker that they woke as time passes would be in the midst of its work when
// the test looks.
type byHand struct {
	*clock.Driven
	ticks  chan time.Time
	alarms chan alarm
	asked  chan struct{}
}

func (c byHand) Now() time.Time {
	now := c.Driven.Now()
	select {
	case c.asked <- struct{}{}:
	default:
	}
	return now
}

func (c byHand) After(d time.Duration) <-chan time.Time {
	if d == watchEvery {
		return c.ticks
	}
	a := alarm{d, make(chan time.Time, 1)}
	select {
	case <-c.alarms:
	default:
	}
	c.alarms <- a
	return a.ring
}

// round has the worker look at everything that is there now.
func (l *lab) round() {
	l.ticks <- time.Time{}
	l.ticks <- time.Time{} // so it is through with the first
}

// pass has it be some time of the adapter's.
func (l *lab) pass(until uint64) {
	if left := time.Duration(until - l.nic.timer()); left > 0 {
		l.clock.Advance(left)
	}
}

const cardMAC = 0x020000000001

func newLab(t testing.TB) *lab {
	wire := func() *cable {
		return &cable{in: make(chan []byte, 64), out: make(chan []byte, 4096), ready: make(chan struct{}, 1)}
	}
	l := &lab{cable: wire(), fabric: wire(), ticks: make(chan time.Time), alarms: make(chan alarm, 1),
		asked: make(chan struct{}, 1),
		clock: clock.NewDriven(time.Unix(0, 0))}
	l.nic = New(Config{
		Hardware: 0x218, PSID: "SIM0000000001", MAC: cardMAC, GUID: 0x0200000300000001,
		VFs: 2, Speed: 400, Lanes: 4, Wire: l.cable, Fabric: l.fabric, Device: 0x1021,
		Clock: byHand{l.clock, l.ticks, l.alarms, l.asked},
		Log:   slog.New(slog.DiscardHandler),
	})
	l.close = sync.OnceFunc(l.nic.Close)
	t.Cleanup(l.close)
	return l
}

var firmware = Boot{Firmware: image.Version{Major: 28, Minor: 99, Sub: 1000}}

// driver does what one in a machine does, in the simplest way.
type driver struct {
	lab    *lab
	extra  uint64 // the memory of another event queue
	t      testing.TB
	f      *Function
	m      *machine
	queue  uint64
	eq, cq uint32
	events uint64 // the memory of the event queue
	done   uint64 // and of the completion queue
	cqBell uint64
	domain uint32
	key    uint32
	told   []uint64 // what an InfiniBand port has said that it has sent
}

func (l *lab) driver(t testing.TB, number int) *driver {
	f := l.nic.Function(Place{Number: number, Access: func(uint16, bool, []byte) byte { return 4 }})
	d := &driver{lab: l, t: t, f: f, m: newMachine()}
	f.Attach(d.m)
	f.Reset(firmware)
	d.queue = d.m.page()
	d.start()
	return d
}

func (d *driver) start() {
	d.put(queueHigh, uint32(d.queue>>32))
	d.put(queueLow, uint32(d.queue))
}

func (d *driver) put(at uint64, words ...uint32) {
	var b []byte
	for _, w := range words {
		b = be.AppendUint32(b, w)
	}
	d.f.Write(at, b)
}

func (d *driver) word(at uint64) uint32 {
	b := make([]byte, 4)
	d.f.Read(at, b)
	return be.Uint32(b)
}

// settle has the adapter do all that it was asked for.
func (d *driver) settle() {
	d.f.Quiesce()
	d.f.Resume()
}

// saved is the state of the function, which stands still from now on.
func (d *driver) saved() []byte {
	d.t.Helper()
	d.f.Quiesce()
	b, err := d.f.Save()
	if err != nil {
		d.t.Fatal(err)
	}
	return b
}

// moves has the machine go on with the same function of another adapter, as from a snapshot. That stands still at first.
func (d *driver) moves(l *lab) *driver {
	d.t.Helper()
	b, there := d.saved(), *d
	there.lab, there.f = l, l.nic.Function(Place{Number: int(d.f.number)})
	there.f.Attach(d.m)
	there.f.Quiesce()
	if err := there.f.Load(b); err != nil {
		d.t.Fatal(err)
	}
	return &there
}

// post puts a command into the queue, and gives where its answer will be.
func (d *driver) post(slot int, in []byte, outSize int) (out uint64) {
	blocks := func(b []byte) uint64 {
		var first, last uint64
		for ; len(b) > 0; b = b[min(len(b), blockData):] {
			page := d.m.page()
			_ = d.m.WriteMemory(page, b[:min(len(b), blockData)])
			if last != 0 {
				_ = d.m.WriteMemory(last+blockNext, be.AppendUint64(nil, page))
			} else {
				first = page
			}
			last = page
		}
		return first
	}
	entry := make([]byte, entrySize)
	entry[0] = transportIO
	be.PutUint32(entry[4:], uint32(len(in)))
	copy(entry[16:32], in)
	be.PutUint64(entry[8:], blocks(in[inline:]))
	out = blocks(make([]byte, outSize-inline))
	be.PutUint64(entry[48:], out)
	be.PutUint32(entry[56:], uint32(outSize))
	entry[63] = 1
	_ = d.m.WriteMemory(d.queue+uint64(slot)*entrySize, entry)
	d.put(commandBell, 1<<slot)
	return out
}

// ask gives a command, and all of its answer.
func (d *driver) ask(in []byte, outSize int) []byte {
	d.t.Helper()
	free := d.m.free
	at := d.post(3, in, outSize)
	d.settle()
	entry := d.m.get(d.queue+3*entrySize, entrySize)
	if entry[63]&1 != 0 {
		d.t.Fatalf("command %#x does not end", in[:2])
	}
	if entry[63] != 0 {
		d.t.Fatalf("command %#x was not delivered: %#x", in[:2], entry[63])
	}
	out := bytes.Clone(entry[32:48])
	for len(out) < outSize {
		out = append(out, d.m.get(at, blockData)...)
		at = be.Uint64(d.m.get(at+blockNext, 8))
	}
	d.m.free = free
	return out[:outSize]
}

func message(opcode uint16, size int) []byte {
	b := make([]byte, size)
	be.PutUint16(b, opcode)
	return b
}

func with(b []byte, at int, v uint32) []byte {
	be.PutUint32(b[at:], v)
	return b
}

// must gives a command that has to work, and the number in its answer.
func (d *driver) must(in []byte) uint32 {
	d.t.Helper()
	out := d.ask(in, 16)
	if out[0] != 0 {
		d.t.Fatalf("command %#x: status %#x", in[:2], out[0])
	}
	return be.Uint32(out[8:])
}

func (d *driver) wants(in []byte, s status) {
	d.t.Helper()
	if out := d.ask(in, 16); status(out[0]) != s {
		d.t.Errorf("command %#x: status %#x, not %#x", in[:2], out[0], s)
	}
}

const logRing = 5 // of the test's queues

func (d *driver) queueCommand(opcode uint16, page uint64) []byte {
	in := message(opcode, pageList+8)
	be.PutUint64(in[pageList:], page)
	return in
}

// open makes what every queue needs: one event queue, a completion queue on it, and a key for all of the memory.
func (d *driver) open() *driver {
	d.t.Helper()
	d.events, d.done, d.cqBell = d.m.page(), d.m.page(), d.m.page()
	in := d.queueCommand(0x301, d.events)
	in[queueContext+12] = logRing
	in[queueContext+23] = 7 // the interrupt
	be.PutUint64(in[eventMask:], 1<<eventPort|1<<eventVport|1<<eventCQError)
	d.eq = d.must(in)
	in = d.queueCommand(0x400, d.done)
	in[queueContext+12] = logRing
	with(in, queueContext+20, d.eq)
	be.PutUint64(in[queueContext+56:], d.cqBell)
	d.cq = d.must(in)
	d.domain = d.must(message(0x800, 16))
	in = message(0x200, pageList)
	in[queueContext+2], in[queueContext+7] = 0x1f<<2, 0x5a // all rights
	with(in, queueContext+12, 1<<31|d.domain)
	d.key = d.must(in)<<8 | 0x5a
	return d
}

type work struct {
	number     uint32
	ring, bell uint64
	posted     uint32
}

func (d *driver) workCommand(opcode uint16, logStride byte) ([]byte, *work) {
	w := &work{ring: d.m.page(), bell: d.m.page()}
	in := d.queueCommand(opcode, w.ring)
	c := in[workContext:]
	with(c, 8, d.cq)
	c[48] = cyclic << 4
	with(c, 48+8, d.domain)
	be.PutUint64(c[48+16:], w.bell)
	c[48+33], c[48+35] = logStride, logRing
	return in, w
}

func (d *driver) work(opcode uint16, logStride byte) *work {
	d.t.Helper()
	in, w := d.workCommand(opcode, logStride)
	w.number = d.must(in)
	in = message(opcode+1, pageList)
	with(in, 8, w.number)
	in[workContext+1] = stateReady << 4
	d.must(in)
	return w
}

func (d *driver) sender() *work   { return d.work(0x904, logBlock) }
func (d *driver) receiver() *work { return d.work(0x908, minRQStride) }

// post gives buffers to a receive queue, and tells where they are.
func (d *driver) buffers(w *work, count, size int) (at []uint64) {
	for range count {
		page := d.m.page()
		at = append(at, page)
		b := be.AppendUint32(nil, uint32(size))
		b = be.AppendUint64(be.AppendUint32(b, d.key), page)
		_ = d.m.WriteMemory(w.ring+uint64(w.posted%(1<<logRing))*16, b)
		w.posted++
	}
	_ = d.m.WriteMemory(w.bell, be.AppendUint32(nil, w.posted))
	return at
}

// request is one to send a frame that is in one piece in memory.
func (d *driver) request(frame []byte) []byte {
	page := d.m.page()
	_ = d.m.WriteMemory(page, frame)
	b := make([]byte, 64)
	b[3], b[7], b[11] = opSend, 3, 1<<3
	with(b, 32, uint32(len(frame)))
	with(b, 36, d.key)
	be.PutUint64(b[40:], page)
	return b
}

func (d *driver) submit(w *work, request []byte) {
	_ = d.m.WriteMemory(w.ring+uint64(w.posted%(1<<logRing))*64, request)
	w.posted += uint32((len(request) + 63) / 64)
	_ = d.m.WriteMemory(w.bell+sendIndex, be.AppendUint32(nil, w.posted))
	d.put(firstUserPage+0x800, 0, w.number<<8)
}

func (d *driver) completion(i int) []byte { return d.m.get(d.done+uint64(i%(1<<logRing))*64, 64) }
func (d *driver) event(i int) []byte      { return d.m.get(d.events+uint64(i%(1<<logRing))*64, 64) }

// steer has all frames that come in go to a receive queue.
func (d *driver) steer(w *work, tag uint32) {
	d.t.Helper()
	in := message(0x900, pageList)
	with(in, workContext+28, w.number)
	tir := d.must(in)
	table := d.table(steering.Receive)
	d.rule(steering.Receive, table, d.group(steering.Receive, table, 0, make([]byte, 64)), 0, tag, nil, to(steering.ToTIR, tir))
}

func to(kind byte, id uint32) uint32 { return uint32(kind)<<24 | id }

func (d *driver) table(kind byte) uint32 {
	d.t.Helper()
	in := message(0x930, 64)
	in[16], in[27] = kind, 4
	table := d.must(in)
	in = message(0x92f, 64)
	in[16] = kind
	d.must(with(in, 20, table))
	return table
}

func (d *driver) group(kind byte, table, at uint32, mask []byte) uint32 {
	d.t.Helper()
	in := message(0x933, 1024)
	in[16] = kind
	with(in, 20, table)
	with(in, 28, at)
	with(in, 36, at)
	in[63] = 3
	copy(in[64:], mask)
	return d.must(in)
}

func (d *driver) rule(kind byte, table, group, at, tag uint32, value []byte, destinations ...uint32) {
	d.t.Helper()
	in := message(0x936, entryDestinations+8*len(destinations))
	in[16] = kind
	with(in, 20, table)
	with(in, 32, at)
	with(in, 68, group)
	with(in, 72, tag)
	in[79] = steering.Forward
	with(in, 80, uint32(len(destinations)))
	copy(in[128:], value)
	for i, to := range destinations {
		with(in, entryDestinations+8*i, to)
	}
	d.must(in)
}

// frame is one of a kind that nobody takes apart.
func frame(to, from uint64, size int) []byte {
	b := be.AppendUint64(nil, to<<16|from>>32)
	b = be.AppendUint32(b, uint32(from))
	b = append(b, 0x88, 0xb5)
	for len(b) < size {
		b = append(b, byte(len(b)))
	}
	return b
}

// waits arms the completion queue from an index on, so that the next interrupt tells of a completion.
func (d *driver) waits(index, events uint32) {
	d.put(firstUserPage+0x40, d.eq<<24|events)
	d.put(firstUserPage+0x20, index, d.cq)
	d.settle()
}

// joined is a physical function and two virtual ones, each with queues, and a switch that knows an address for each.
func joined(t *testing.T) (*lab, [3]*driver, [3]*work) {
	l := newLab(t)
	var d [3]*driver
	var out [3]*work
	for i := range d {
		d[i] = l.driver(t, i)
	}
	mask, value := make([]byte, 64), make([]byte, 64)
	copy(mask[8:14], "\xff\xff\xff\xff\xff\xff")
	table := d[0].table(steering.Switch)
	for i := range d {
		d[i].open()
		out[i] = d[i].sender()
		in := d[i].receiver()
		d[i].steer(in, 0)
		d[i].buffers(in, 8, 2048)
		copy(value[8:14], frame(uint64(cardMAC+i), 0, 14))
		d[0].rule(steering.Switch, table, d[0].group(steering.Switch, table, uint32(i), mask), uint32(i), 0, value,
			to(steering.ToPort, uint32(i)))
	}
	copy(value[8:14], "\xff\xff\xff\xff\xff\xff")
	d[0].rule(steering.Switch, table, d[0].group(steering.Switch, table, 3, mask), 3, 0, value, to(steering.ToPort, 0),
		to(steering.ToPort, 1), to(steering.ToPort, 2), to(steering.ToUplink, uplink))
	return l, d, out
}

// register reads or writes one.
func (d *driver) register(id uint32, set bool, data []byte) []byte {
	d.t.Helper()
	in := append(message(0x805, 16), data...)
	with(in, 8, id)
	if !set {
		in[7] = 1
	}
	out := d.ask(in, len(in))
	if out[0] != 0 {
		d.t.Fatalf("register %#x: status %#x", id, out[0])
	}
	return out[16:]
}
