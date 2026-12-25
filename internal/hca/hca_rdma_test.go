// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"slices"
	"testing"

	"github.com/sineferro/cuckoo/internal/roce"
	"github.com/sineferro/cuckoo/internal/transport"
)

const (
	peerMAC      = 0x020000000099
	testMTU      = 1 // 256 bytes
	stride       = 32
	ringBytes    = stride << logRing // of a pair's buffers, before its requests
	addressAt    = 16                // in the command that sets one
	addressIndex = 3
	macMatch     = 8 // in what flow tables compare
)

var (
	ownIP  = roce.Address{10: 0xff, 11: 0xff, 12: 10, 15: 1}
	peerIP = roce.Address{10: 0xff, 11: 0xff, 12: 10, 15: 2}
)

// testPair is a queue pair, or a shared queue, as a program sees it.
type testPair struct {
	d            *driver
	number, kind uint32
	page, bell   uint64
	requests     uint64 // where they start
	asked, given uint32
	flags        byte // of a request, other than usual
}

// speak gives a function an address, and has it take part in RDMA.
func (d *driver) speak() *driver {
	d.t.Helper()
	in := message(0x755, vportContext+vportAddresses)
	with(in, 12, 1<<1)
	vportRDMA.Put(in[vportContext:], 1)
	d.must(in)
	d.must(d.address(addressIndex, ownIP, cardMAC, 2))
	return d
}

func (d *driver) address(index uint32, ip roce.Address, mac uint64, version byte) []byte {
	in := message(0x761, 48)
	be.PutUint16(in[8:], uint16(index))
	copy(in[addressAt:], ip[:])
	be.PutUint64(in[addressAt+16:], mac)
	in[addressAt+27] = version
	return in
}

type pairOption func(c []byte)

func (d *driver) pairCommand(kind uint32, options ...pairOption) ([]byte, *testPair) {
	q := &testPair{d: d, kind: kind, page: d.m.page(), bell: d.m.page()}
	in := d.queueCommand(0x500, q.page)
	c := in[pairContext:]
	pairKind.Put(c, uint64(kind))
	pairDomain.Put(c, uint64(d.domain))
	pairBuffers.Put(c, logRing)
	pairStride.Put(c, 1)
	pairRequests.Put(c, logRing)
	pairSendCQ.Put(c, uint64(d.cq))
	pairReceiveCQ.Put(c, uint64(d.cq))
	pairDoorbell.Put(c, q.bell)
	pairIndex.Put(c, 0x777)
	for _, o := range options {
		o(c)
	}
	q.page += pairOffset.Get(c) << 6
	q.requests = q.page
	if pairSource.Get(c) == 0 {
		q.requests += ringBytes
	}
	return in, q
}

func (d *driver) pair(kind uint32, options ...pairOption) *testPair {
	d.t.Helper()
	in, q := d.pairCommand(kind, options...)
	q.number = d.must(in)
	return q
}

// move takes a pair to its next state.
func (q *testPair) move(opcode uint16, options ...pairOption) []byte {
	in := message(opcode, pageList)
	with(in, 8, q.number)
	for _, o := range options {
		o(in[pairContext:])
	}
	return in
}

// open has a pair send to another, at an address and with a MAC.
func (q *testPair) open(remote uint32, ip roce.Address, mac uint64) {
	d := q.d
	d.t.Helper()
	d.must(q.move(0x502, func(c []byte) {
		pairRights.Put(c, 7)
		pairQKey.Put(c, 0x1234)
	}))
	d.must(q.move(0x503, func(c []byte) {
		pairRemote.Put(c, uint64(remote))
		pairMTU.Put(c, testMTU)
		pairExpected.Put(c, 100)
		pairWait.Put(c, 1)
		pathAddress.Put(c, addressIndex)
		pathHops.Put(c, 9)
		pathDSCP.Put(c, 5)
		copy(c[pathTo:], ip[:])
		be.PutUint16(c[pathToMAC:], uint16(mac>>32))
		be.PutUint32(c[pathToMAC+2:], uint32(mac))
	}))
	d.must(q.move(0x504, func(c []byte) {
		pairNextSend.Put(c, 100)
		pathTimeout.Put(c, 14)
		pairRetries.Put(c, 7)
		pairNotReady.Put(c, 7)
		pairReads.Put(c, 2)
	}))
}

// loop makes two pairs of one function, that send to each other through its own loopback.
func loop(t testing.TB, options ...pairOption) (d *driver, a, b *testPair) {
	d = newLab(t).driver(t, 0).open().speak()
	a, b = d.pair(kindReliable, options...), d.pair(kindReliable, options...)
	a.open(b.number, ownIP, cardMAC)
	b.open(a.number, ownIP, cardMAC)
	return d, a, b
}

func (d *driver) segment(at uint64, size int) []byte {
	b := be.AppendUint32(nil, uint32(size))
	return be.AppendUint64(be.AppendUint32(b, d.key), at)
}

// take gives a buffer to a pair.
func (q *testPair) take(size int) (at uint64) {
	at = q.d.m.page()
	b := append(q.d.segment(at, size), 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	_ = q.d.m.WriteMemory(q.page+uint64(q.given%(1<<logRing))*stride, b)
	q.given++
	_ = q.d.m.WriteMemory(q.bell, be.AppendUint32(nil, q.given))
	return at
}

// ask gives a pair a request, whose parts follow each other after what all have.
func (q *testPair) ask(opcode byte, word uint32, parts ...[]byte) {
	b := make([]byte, 16)
	b[3], b[11] = opcode, 1<<3^q.flags
	with(b, 12, word)
	b = append(b, bytes.Join(parts, nil)...)
	b[7] = byte((len(b) + 15) / 16)
	for i := 0; i < len(b); i += 64 {
		_ = q.d.m.WriteMemory(q.requests+uint64(q.asked%(1<<logRing))*64, b[i:min(i+64, len(b))])
		q.asked++
	}
	_ = q.d.m.WriteMemory(q.bell+sendIndex, be.AppendUint32(nil, q.asked))
	q.d.put(firstUserPage+0x800, 0, q.number<<8)
}

func remote(at uint64, key uint32) []byte {
	return append(be.AppendUint32(be.AppendUint64(nil, at), key), 0, 0, 0, 0)
}

// look has nobody else at work on the adapter meanwhile.
func (d *driver) look(at func(s *state)) {
	d.f.nic.mu.Lock()
	defer d.f.nic.mu.Unlock()
	at(&d.f.state)
}

// peek gives something of a function's state, as the worker may be at it.
func peek[V any](d *driver, at func(s *state) V) (v V) {
	d.look(func(s *state) { v = at(s) })
	return v
}

// dropped is how many frames for a function were lost.
func (d *driver) dropped() uint64 { return peek(d, func(s *state) uint64 { return s.Vport.Dropped }) }

// ends waits for a number of completions, and gives them.
func (d *driver) ends(n int) (all [][]byte) {
	d.t.Helper()
	var there uint32
	count := func(s *state) { there = s.CQs[d.cq].Produced }
	d.wait(func() bool {
		d.look(count)
		return there >= uint32(n)
	})
	d.settle()
	if d.look(count); there != uint32(n) {
		d.t.Errorf("%d completions, not %d", there, n)
	}
	for i := range n {
		all = append(all, d.completion(i))
	}
	return all
}

// wait has the adapter work, and time go on when it has nothing to do, until something is so.
func (d *driver) wait(done func() bool) {
	d.t.Helper()
	l := d.lab
	for range 1 << 12 {
		n := l.nic
		for n.turn() {
		}
		n.mu.Lock()
		if n.next != 0 {
			l.pass(n.next)
		}
		n.expire() // as each tick does
		n.mu.Unlock()
		if done() {
			return
		}
	}
	d.t.Fatal("it never happens")
}

type end struct {
	pair, index uint32
	kind        byte
	size, word  uint32
	syndrome    byte
}

func fields(e []byte) end {
	c := end{be.Uint32(e[56:]) & indexMask, uint32(be.Uint16(e[60:])), e[63] >> 4, 0, 0, e[55]}
	if c.kind < failedSend {
		c.size, c.word, c.syndrome = be.Uint32(e[44:]), be.Uint32(e[36:]), 0
	}
	return c
}

func (d *driver) wantEnds(want ...end) {
	d.t.Helper()
	var got []end
	for _, e := range d.ends(len(want)) {
		got = append(got, fields(e))
	}
	for _, w := range want { // the two sides of a pair are in no order
		if !slices.Contains(got, w) {
			d.t.Errorf("no %+v in %+v", w, got)
		}
	}
}

func q(p *testPair, opcode uint16) []byte { return with(message(opcode, 16), 8, p.number) }

// listen makes an event queue for some kinds.
func (d *driver) listen(kinds uint64) {
	d.extra = d.m.page()
	in := d.queueCommand(0x301, d.extra)
	in[queueContext+12] = logRing
	be.PutUint64(in[eventMask:], kinds)
	d.must(in)
}

// interesting has the events of that queue.
func (d *driver) interesting() (all [][2]uint32) {
	for i := range uint64(1 << logRing) {
		if e := d.m.get(d.extra+i*64, 64); e[1] != 0 {
			all = append(all, [2]uint32{uint32(e[1]), be.Uint32(e[56:])})
		}
	}
	return all
}

// What is under way when a machine is saved goes on in another.
func TestSnapshotOfPairs(t *testing.T) {
	for name, begun := range map[string]bool{"asked for": false, "under way": true} {
		t.Run(name, func(t *testing.T) { snapshotOfPairs(t, begun) })
	}
}

func snapshotOfPairs(t *testing.T, begun bool) {
	d, a, b := loop(t)
	from, to := d.m.page(), d.m.page()
	_ = d.m.WriteMemory(from, bytes.Repeat([]byte("snapshot"), 512))
	b.take(4096)
	d.f.nic.mu.Lock() // so that nobody else begins
	a.ask(opWrite, 0, remote(to, d.key), d.segment(from, 4096))
	a.ask(opSend, 0, d.segment(from, 4096))
	d.f.work(begun)
	d.f.work(false)
	under := len(d.f.state.Pairs[a.number].Link.Queue)
	d.f.quiet = true
	d.f.nic.mu.Unlock()
	state, err := d.f.Save()
	if err != nil {
		t.Fatal(err)
	}
	next := newLab(t)
	other := next.driver(t, 0)
	other.m, other.done, other.cq, other.events = d.m, d.done, d.cq, d.events
	other.f.Attach(d.m)
	other.f.Quiesce()
	if err := other.f.Load(state); err != nil {
		t.Fatal(err)
	}
	other.f.Resume()
	other.wantEnds(end{a.number, 0, completeSend, 4096, 0, 0}, end{a.number, 1, completeSend, 4096, 0, 0},
		end{b.number, 0, completeReceive, 4096, 0, 0})
	if got := d.m.get(to, 4096); !bytes.Equal(got, d.m.get(from, 4096)) {
		t.Error("the contents are not the same")
	}
	if (under > 0) != begun {
		t.Errorf("%d were under way", under)
	}
}

// rounds has the adapter work so many times, and time go on between.
func (d *driver) rounds(n int) { d.wait(func() bool { n--; return n < 0 }) }

func TestTransfersWithoutTheBus(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open().speak()
	a, b := d.pair(kindReliable), d.pair(kindReliable)
	a.open(b.number, ownIP, cardMAC)
	b.open(a.number, ownIP, cardMAC)
	lone := d.pair(kindReliable)
	lone.open(5, peerIP, peerMAC)
	from := d.m.page()
	const packets = 10
	_ = d.m.WriteMemory(from, bytes.Repeat([]byte("bus"), packets*256/3))
	d.f.Attach(halting{d.m, d.f, from})
	lone.ask(opSend, 0, d.segment(from, packets*256))
	d.rounds(20)
	if n := len(l.cable.out); n != 1 {
		t.Fatalf("%d packets were sent, not the one that was under way", n)
	}
	d.f.Attach(d.m)
	to := b.take(packets * 256)
	a.ask(opSend, 0, d.segment(from, packets*256))
	memory := bytes.Clone(d.m.memory)
	d.rounds(50)
	if len(l.cable.out) != 1 || !bytes.Equal(d.m.memory, memory) {
		t.Error("it was at work")
	}
	d.f.Master(true)
	d.wait(func() bool { return len(l.cable.out) >= packets && d.completion(1)[63]&1 == 0 })
	if !bytes.Equal(d.m.get(to, packets*256), d.m.get(from, packets*256)) {
		t.Error("the contents are not the same")
	}
}

// Connections of a virtual function end with a reset of the physical one, and nothing is sent for them any more.
func TestResetUnderTransfers(t *testing.T) {
	l := newLab(t)
	d, v := l.driver(t, 0).open().speak(), l.driver(t, 1).open().speak()
	for _, x := range []*driver{d, v} {
		q := x.pair(kindReliable)
		q.open(5, peerIP, peerMAC)
		q.ask(opSend, 0, x.segment(x.m.page(), 4))
	}
	d.wait(func() bool { return len(l.cable.out) >= 2 })
	d.f.Reset(firmware)
	sent := len(l.cable.out)
	d.rounds(50)
	if n := peek(v, func(s *state) int { return len(s.Pairs) }); n != 0 || len(l.cable.out) != sent {
		t.Errorf("%d pairs are left, and %d packets were sent", n, len(l.cable.out)-sent)
	}
}

func TestStateSizeUnderTransfers(t *testing.T) {
	d, _, _ := loop(t)
	told := d.f.StateSize()
	d.f.Quiesce()
	d.look(func(s *state) {
		whole := transport.Request{Address: 1<<64 - 1, Key: 1<<32 - 1, Size: 1<<32 - 1, First: 1<<24 - 1, Packets: 1<<24 - 1,
			Cookie: 1<<64 - 1}
		for range 62 { // as many as there is room for in the longest request
			whole.Segments = append(whole.Segments, transport.Segment{Address: 1<<64 - 1, Key: 1<<32 - 1, Size: 1<<32 - 1})
		}
		for _, q := range s.Pairs {
			q.Link.Queue = slices.Repeat([]transport.Request{whole}, 256)
		}
	})
	b, err := d.f.Save()
	if less := told - 1<<20 - 2*maxHeldBytes; err != nil || uint64(len(b)) > less || len(b) < 100_000 {
		t.Errorf("%d bytes came, and %d were told: %v", len(b), less, err)
	}
}

func TestLostAndFailedOnPurpose(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open().speak()
	a := d.pair(kindReliable)
	a.open(5, peerIP, peerMAC)
	l.nic.LoseFrames(1, 1)
	at := d.m.page()
	first := d.pair(kindDatagram)
	first.open(0, peerIP, peerMAC)
	first.ask(opSend, 0, onEthernet(1, 1, peerIP, peerMAC), d.segment(at, 1))
	d.ends(1)
	<-l.cable.out
	a.ask(opSend, 0, d.segment(at, 4))
	d.wait(func() bool { return len(l.cable.out) == 1 }) // only when its time is up
	if now := l.nic.timer(); now < 2*4096<<14 {
		t.Errorf("sent at %d", now)
	}
	l.nic.FailSends(1)
	a.ask(opSend, 0, d.segment(at, 4))
	h := transport.Header{Opcode: 0x11, Pair: a.number, PSN: 100, Partition: everyone, Syndrome: 0x1f}
	l.nic.mu.Lock()
	l.nic.arrive(wrap(peerIP, ownIP, h, nil))
	l.nic.mu.Unlock()
	d.wantEnds(end{first.number, 0, completeSend, 0, 0, 0}, end{a.number, 0, completeSend, 4, 0, 0},
		end{a.number, 1, failedSend, 0, 0, byte(transport.LocalOperation)})
}
