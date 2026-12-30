// SPDX-License-Identifier: Apache-2.0

// Package hca is what a network driver talks to: the initialization segment at the start of the first BAR, the command
// interface it points to, and behind them the queues of a port, of Ethernet or of InfiniBand. The functions of a card
// share one port.
package hca

import (
	"encoding/binary"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sineferro/libhootl/clock"

	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/infiniband"
	"github.com/sineferro/cuckoo/internal/roce"
	"github.com/sineferro/cuckoo/internal/transport"
)

// Host is the machine: memory that may be read and written, and interrupts. Its methods are called from any goroutine, with the
// adapter locked. So none may wait for the machine, which may itself be waiting for an access that resets the function.
type Host interface {
	ReadMemory(address uint64, p []byte) error
	WriteMemory(address uint64, p []byte) error
	Interrupt(vector uint32)
}

// Boot is what a function starts with.
type Boot struct {
	Firmware   image.Version
	InfiniBand bool // the port's type
}

// HCA is a host channel adapter, as one function shows it. Read, Write and Master never wait for work. All others wait until the
// worker's turn is over, and Quiesce does itself what is left to do.
type HCA interface {
	// Attach gives it a machine, until Detach.
	Attach(Host)
	Detach()
	// Read and Write are accesses of the BAR. An access may have any size and alignment.
	Read(offset uint64, p []byte)
	Write(offset uint64, p []byte)
	// Reset forgets everything, and starts anew. With the physical function all others do. A function that stands still does so
	// until Resume nevertheless, and what Master said stays.
	Reset(Boot)
	// Start is Reset where the card had no power. The port then counts anew too.
	Start(Boot)
	// Identify gives the port other addresses, and the card a GUID of its own, or its port's for 0. No function has a machine
	// then.
	Identify(mac, guid, node uint64)
	// Master tells if the function may reach the machine's memory and interrupt it. While it may not, what is rung for waits,
	// and frames for it are lost.
	Master(bool)
	// Quiesce finishes the work that was asked for, and starts none until Resume. Save and Load come between. Requests to send
	// that a slow cable leaves no time for are done after Resume.
	Quiesce()
	Resume()
	Save() ([]byte, error)
	// Check tells if Load would take a state.
	Check([]byte) error
	Load([]byte) error
	StateSize() uint64
}

// Place is what a function is given by the card that it is on.
type Place struct {
	Number int // 0 is the physical function of its side
	Side   Side
	// Access reaches the registers of the firmware's management side. It gives 0 or the register's status. It is called with
	// the adapter locked and takes the card's lock, so nothing here is to be called with the card's lock held.
	Access func(id uint16, set bool, data []byte) byte
}

// Side is where a function is on a card that has a computer of its own. All functions of other cards are the server's.
type Side int

// The sides. Each has an adapter.
const (
	Server     Side = iota // the machine that the card is plugged into
	InsidePort             // the card's own computer, where it has the cable
	InsideHost             // the card's own computer, where it has the server
	Sides
)

// Addresses are those of a side's port, which follow the card's own.
func (s Side) Addresses(mac, guid uint64) (ofPort, ofGUID uint64) {
	return mac + uint64(s), guid + uint64(s)
}

// Wire is a cable with frames in both directions.
type Wire interface {
	Frames() <-chan []byte
	Send(frame []byte)  // the frame is the caller's again afterwards
	Signal(word []byte) // the same for a word of the link's own, which Dropped does not count
	Busy() bool         // better wait for Ready
	Ready() <-chan struct{}
	Flush() // until all is on its way
	Dropped() uint64
	Connected() bool // there is somebody at the other end
}

// Config is what tells one adapter from another.
type Config struct {
	Hardware     uint16
	Device       uint16 // as the bus knows it
	PSID         string
	MAC, GUID    uint64
	VFs          int  // at most
	Speed, Lanes int  // of the port, in Gbit/s
	Wire         Wire // of an Ethernet port
	Fabric       Wire // of an InfiniBand port
	Clock        clock.Clock
	Log          *slog.Logger
}

var be, le = binary.BigEndian, binary.LittleEndian

// NIC is the adapter that a card's functions share. Work is done under one lock, mu, by whoever holds it: mostly the worker, and
// for a stop, a snapshot, a reset or a fault the goroutine that asks for it. Exported methods take the locks that they need, as
// do run and turn, which are the worker's. All others are called with mu held, but for those that say otherwise and wake, which
// needs none. Where both locks are held, mu was taken first.
type NIC struct {
	Config
	made        time.Time
	kick, ended chan struct{}
	done        chan struct{} // the worker has ended
	functions   []*Function

	// What an access of a BAR needs is apart, so that it never waits for work: this, and what each function has of the front.
	front  sync.Mutex
	health health
	base   uint64 // of the timer, at the time that the adapter was made

	mu      sync.Mutex // of all below, and of all else that the functions have
	port    port
	known   bool   // the switch of an InfiniBand port may have it by its GUID
	node    uint64 // the card's own GUID, or 0 for its port's
	faults  faults
	first   int                // the function whose turn is first
	refused map[complaint]bool // what a driver has asked for in vain, to say it once
	packet  []byte             // room for one that is being gathered
	next    uint64             // time at which some pair wants to be looked at, or 0
	stop    time.Time          // by when a function that is to stand still has to, or zero
	frame   [roce.Room + transport.MaxHeaders + transport.MaxMTU + max(roce.Behind, infiniband.Behind)]byte
}

// New makes one, which works until Close.
func New(c Config) *NIC {
	n := &NIC{
		Config: c, made: c.Clock.Now(), kick: make(chan struct{}, 1), ended: make(chan struct{}), done: make(chan struct{}),
		refused: map[complaint]bool{},
	}
	n.port.reset(n)
	go n.run()
	return n
}

// Close ends the work, and waits until nobody is at it. That has an end also where the machine or the switch is dead: the
// machine's memory is mapped here and asks nobody, its interrupts are counters that do not fill, and a cable drops what finds
// no room for long.
func (n *NIC) Close() {
	close(n.ended)
	<-n.done
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.disconnect(); n.port.InfiniBand {
		n.port.Link.State = linkDown
		n.Fabric.Flush()
	}
}

// cable is the one for the kind of port that there is now.
func (n *NIC) cable() Wire {
	if n.port.InfiniBand {
		return n.Fabric
	}
	return n.Wire
}

// Function makes a function of it. The physical one is the first.
func (n *NIC) Function(p Place) *Function {
	n.mu.Lock()
	defer n.mu.Unlock()
	f := &Function{nic: n, number: uint16(p.Number), access: p.Access}
	f.state.reset()
	f.state.Vport.Admin = adminAuto
	n.functions = append(n.functions, f)
	return f
}

const (
	batch = 64 // frames before others have their turn

	// QEMU gives up a card that does not answer for 5 seconds. So this is how long a function goes on sending once it is to
	// stand still, and how long the frames of one request may take.
	stopIn    = 500 * time.Millisecond
	requestIn = 500 * time.Millisecond
)

// watchEvery is how often the worker looks at the port, and at the time where no alarm is set.
const watchEvery = 250 * time.Millisecond

// run gives turns for as long as there is something to do. Between any two it looks at the time, since the work has no end
// while a driver asks for it faster than it is done.
func (n *NIC) run() {
	defer close(n.done)
	var alarm <-chan time.Time
	var set uint64
	tick := n.Clock.After(watchEvery)
	for {
		n.mu.Lock()
		frames, ready := n.incoming(), n.cable().Ready()
		if n.next == 0 {
			alarm, set = nil, 0
		} else if n.next != set {
			alarm, set = n.Clock.After(time.Duration(n.next-min(n.next, n.timer()))), n.next
		}
		n.mu.Unlock()
		select {
		case <-n.ended:
			return
		case <-n.kick:
		case <-ready:
		case <-tick:
			n.mu.Lock()
			n.watch()
			n.expire()
			n.mu.Unlock()
			tick = n.Clock.After(watchEvery)
		case <-alarm:
			alarm, set = nil, 0
			n.mu.Lock()
			n.expire()
			n.mu.Unlock()
		case frame := <-frames:
			n.mu.Lock()
			n.port.Arrived = append(n.port.Arrived, frame)
			n.mu.Unlock()
		}
		if n.turn() {
			n.wake()
		}
	}
}

// turn has each function do some of its work, and tells if there is more that can be done now. Who has filled the cable is behind
// the others the next time.
func (n *NIC) turn() (more bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	more = n.receive(batch)
	first := n.first
	for i := range n.functions {
		at := (first + i) % len(n.functions)
		f, room := n.functions[at], !n.cable().Busy()
		if !f.quiet && f.work(true) {
			more = true
		}
		if room && n.cable().Busy() {
			n.first = at + 1
		}
	}
	for _, f := range n.functions { // one may have given work to another whose turn was before
		more = more || !f.quiet && f.ready()
	}
	return more
}

// busy tells if a function may send nothing now.
func (f *Function) busy() bool { return f.off.Load() || f.nic.cable().Busy() }

func (n *NIC) wake() {
	select {
	case n.kick <- struct{}{}:
	default:
	}
}

// incoming is where frames come from. Those that come while the physical function is still wait there. But one that the worker
// has taken when a function is made still waits for the lock with it: a snapshot of that moment does not have it, as if the cable
// had lost it, and here it comes behind those that the snapshot has taken in.
func (n *NIC) incoming() <-chan []byte {
	if len(n.functions) == 0 || n.functions[0].quiet {
		return nil
	}
	return n.cable().Frames()
}

// receive takes in what waits on the wire, up to a number of frames, and tells if there may be more.
func (n *NIC) receive(most int) bool {
	frames := n.incoming()
	if frames == nil {
		return false
	}
	arrived := n.port.Arrived
	n.port.Arrived = nil
	for _, frame := range arrived {
		n.arrive(frame)
	}
	for range most {
		select {
		case frame := <-frames:
			n.arrive(frame)
		default:
			return false
		}
	}
	return true
}

// Function is an adapter as one function shows it.
type Function struct {
	nic    *NIC
	number uint16
	access func(id uint16, set bool, data []byte) byte

	segment segment // these three are of the front
	bells   []bell
	half    half

	off atomic.Bool // it is not the bus's master; under no lock, since Master does not wait

	host  Host
	quiet bool
	boot  Boot
	state state
	due   []*pair // that have something to do, in turn
}

func (f *Function) physical() bool { return f.number == 0 }

// bell is something that a driver has rung for. One that rings again before it was heard is still one.
type bell struct {
	kind   byte
	number uint32
	value  uint32
}

// The kinds of bells, and what their values have. Snapshots have them, so a change here changes the version in state.go.
const (
	bellCommands  = iota // value has a bit for each
	bellSend             // number is the queue
	bellArm              // number is the completion queue, value the driver's index
	bellConsumed         // number is the event queue, value the driver's index, with armed
	bellRestart          // of the firmware, by the driver
	armed         = 1 << 31
	indexMask     = 1<<24 - 1
	maxBells      = 1 << 13 // one for each of 1024 send queues, 4096 pairs, 2048 completion queues and 63 event queues, and more
	bellPage      = 0xfff
	firstUserPage = PendingBits + pageSize
)

// BARSize is what a function has to have of its first BAR: the segment, the tables of the interrupts and the pages for doorbells
// behind them, of which a driver is given all that there are.
const (
	logBAR   = 21
	BARSize  = 1 << logBAR
	pageSize = 1 << 12

	// Vectors is how many interrupts a function has. Their tables have a page each, and are not served here: an emulator keeps
	// them itself.
	Vectors     = 64
	VectorTable = 0x2000
	PendingBits = VectorTable + pageSize
)

// No table is longer than its page.
const _ = uint(pageSize - 16*Vectors)

// note is called with the front locked, and with a wish to wake the worker unless it is that which calls.
func (f *Function) note(b bell, wake bool) {
	for i := range f.bells {
		if old := &f.bells[i]; old.kind == b.kind && old.number == b.number {
			switch b.kind {
			case bellCommands:
				b.value |= old.value
			case bellConsumed:
				b.value |= old.value & armed
			}
			old.value = b.value
			return
		}
	}
	if len(f.bells) < maxBells || b.kind == bellCommands || b.kind == bellRestart { // of which there is one each
		f.bells = append(f.bells, b)
	}
	if wake {
		f.nic.wake()
	}
}

// work does what was rung for, and tells if there is more that can be done now.
// Patient, it leaves requests to send to a time when the wire is not busy.
func (f *Function) work(patient bool) (more bool) {
	if f.off.Load() {
		return false
	}
	n := f.nic
	n.front.Lock()
	bells := f.bells
	f.bells = nil
	n.front.Unlock()
	if f.physical() {
		n.tellChanges()
	}
	held := f.state.Held
	f.state.Held = nil
	for _, frame := range held {
		f.deliver(frame)
	}
	for _, b := range bells {
		switch b.kind {
		case bellCommands:
			for i := range 32 {
				if b.value>>i&1 != 0 {
					f.command(i)
				}
			}
		case bellSend:
			if p := f.state.Pairs[b.number]; p != nil {
				f.wants(p)
				continue
			}
			q := f.state.SQs[b.number]
			if q == nil {
				continue
			}
			wait := patient && n.cable().Busy()
			if wait || !f.transmit(b.number, q, patient) {
				n.front.Lock()
				f.note(b, false)
				n.front.Unlock()
				more = more || !wait
			}
		case bellArm:
			f.arm(b.number, b.value)
		case bellConsumed:
			f.consumed(b.number, b.value)
		case bellRestart:
			n.restart()
		}
	}
	if patient {
		more = f.serve() || more || len(f.state.Held) > 0
	}
	return more
}

var errNoHost = errors.New("no machine")

func (f *Function) read(address uint64, p []byte) error {
	if f.host == nil {
		return errNoHost
	}
	return f.host.ReadMemory(address, p)
}

func (f *Function) write(address uint64, p []byte) error {
	if f.host == nil {
		return errNoHost
	}
	return f.host.WriteMemory(address, p)
}

// Attach implements [HCA].
func (f *Function) Attach(h Host) {
	f.nic.mu.Lock()
	defer f.nic.mu.Unlock()
	f.host = h
}

// Detach implements [HCA].
func (f *Function) Detach() {
	f.nic.mu.Lock()
	defer f.nic.mu.Unlock()
	if f.physical() {
		f.nic.disconnect()
	}
	f.forget()
	f.host = nil
}

// forget is called with all locked but the front.
func (f *Function) forget() {
	n := f.nic
	n.front.Lock()
	f.segment, f.half, f.bells = segment{}, half{}, nil
	if f.physical() {
		n.health = health{}
	}
	n.front.Unlock()
	f.state.reset()
	f.due = nil
	if f.physical() {
		n.port.reset(n)
		for _, other := range n.functions {
			other.state.Vport = vport{Admin: adminAuto}
		}
	}
}

// Reset implements [HCA].
func (f *Function) Reset(b Boot) {
	f.nic.mu.Lock()
	defer f.nic.mu.Unlock()
	f.resetAll(b)
}

// Start implements [HCA].
func (f *Function) Start(b Boot) {
	f.nic.mu.Lock()
	defer f.nic.mu.Unlock()
	f.resetAll(b)
	if f.physical() {
		f.nic.port.recount(f.nic.dropped())
	}
}

// resetAll resets a function, and with the physical one all.
func (f *Function) resetAll(b Boot) {
	f.reset(b)
	if f.physical() { // which their drivers find out as this one's does
		for _, other := range f.nic.functions[1:] {
			other.reset(other.boot)
		}
	}
}

// Identify implements [HCA]. A port that has gone may still be known to its switch by the old GUID: if the switch never answered,
// or if somebody held the link down. So that is taken back first, and what the switch has sent to the old one is dropped.
func (f *Function) Identify(mac, guid, node uint64) {
	n := f.nic
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.known {
		n.leave()
	}
	frames := n.Fabric.Frames()
	for range len(frames) {
		select {
		case <-frames:
		default: // the worker was faster
		}
	}
	n.MAC, n.GUID, n.node = mac, guid, node // of which the port takes its own copy with the power
}

// Master implements [HCA]. It does not wait for work, which may wait for the machine: what is under way may still end.
func (f *Function) Master(is bool) {
	f.off.Store(!is)
	f.nic.wake()
}

func (f *Function) reset(b Boot) {
	if f.physical() {
		f.nic.disconnect()
		f.nic.port.InfiniBand = b.InfiniBand
	}
	f.forget()
	f.boot = b
	f.nic.front.Lock()
	f.segment = segment{Boot: b, Interface: interfaceDisabled} // by which a driver that knew of no reset finds out
	f.nic.front.Unlock()
}

// restart is what the firmware does if a driver asks it to, after it has failed. All functions find themselves switched off.
func (n *NIC) restart() {
	n.Log.Info("the driver restarts the firmware")
	for _, f := range n.functions {
		f.reset(f.boot)
	}
}

// Quiesce implements [HCA].
func (f *Function) Quiesce() {
	n := f.nic
	stop := n.Clock.Now().Add(stopIn) // the wait for the worker's turn counts too
	n.mu.Lock()
	defer n.mu.Unlock()
	n.stop = stop
	for !f.quiet && f.work(false) && !n.overdue() {
	}
	n.stop = time.Time{}
	f.quiet = true
	n.cable().Flush()
}

// overdue tells if a function that is to stand still has no time left to send.
func (n *NIC) overdue() bool { return !n.stop.IsZero() && !n.Clock.Now().Before(n.stop) }

// Resume implements [HCA].
func (f *Function) Resume() {
	f.nic.mu.Lock()
	defer f.nic.mu.Unlock()
	f.resume()
}

func (f *Function) resume() {
	f.quiet = false
	f.nic.port.Link.Credits.held = false // the time in which it stood still is none that the switch was silent
	for _, n := range inOrder(f.state.Pairs) {
		f.wants(f.state.Pairs[n])
	}
	f.expire()
	f.nic.release()
	f.nic.wake()
}
