// SPDX-License-Identifier: Apache-2.0

// Package rshim is the function by which a server reaches a BlueField's own computer: it resets it, starts it from a stream that
// is pushed, and has a console and a network with it. What the server's driver does to the registers of the function is in
// registers.go. The computer itself is not here: what is to happen to it is given out as orders, and who has it asks for them.
package rshim

import (
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sineferro/cuckoo/internal/clock"
	"github.com/sineferro/cuckoo/internal/pci"
	"github.com/sineferro/cuckoo/internal/state"
	"github.com/sineferro/cuckoo/internal/tmfifo"
	"github.com/sineferro/cuckoo/internal/vfiouser"
)

const barSize = 8 << 20

// maxWaiting is of what the computer has sent and the server's driver has not read, in bytes with their heads.
const maxWaiting = 64 << 10

// Wire is the computer's end of the network.
type Wire interface {
	Frames() <-chan []byte
	Send(frame []byte)
	Connected() bool // which plugs in to the other end, and so is asked again and again
}

// Config is what the function has of the card, and where the computer's end is.
type Config struct {
	PCI     pci.Function // but for what tells the function from others of the card
	Card    func() (partNumber string, direct bool)
	Dir     string // for the files of a stream, which have no name there
	Wire    Wire
	Console interface{ Write(text []byte) } // which waits for nobody
	First   uint64                          // the number that the orders come after, another at each start of the program
	Clock   clock.Clock
	Log     *slog.Logger
}

// Device is the function.
type Device struct {
	Config
	attached atomic.Bool
	end      chan struct{}
	working  sync.WaitGroup
	closing  chan struct{} // tells the worker that a stream may be at its end

	mu           sync.Mutex // of what is below: the machine, the computer and the operator come at any time
	space        *pci.Space
	speed, width int  // of the link, if it is to be slower or narrower than at best, and else 0
	off          bool // the bus
	stopped      bool // the machine stands still
	registers
	started time.Duration // when the uptime was 0
	in      tmfifo.Decoder
	out     []byte // whole words
	push    *push  // the stream that the computer waits for or gets, or nil
	orders
}

// New makes the function, whose machine is still to come. It has to be closed.
func New(c Config) *Device {
	c.PCI.Vendor, c.PCI.Device, c.PCI.Class = 0x15b3, 0xc2d4, 0x080100
	c.PCI.BARs = []pci.BAR{{Size: barSize}}
	d := &Device{Config: c, end: make(chan struct{}), closing: make(chan struct{}, 1)}
	d.order.Number, d.changed = c.First, make(chan struct{})
	d.start()
	d.working.Go(d.work)
	return d
}

// Close ends its work, and lets go of the files.
func (d *Device) Close() {
	d.mu.Lock()
	close(d.end) // locked, as LetGo may add to those that are waited for until then
	d.mu.Unlock()
	d.working.Wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.push.close()
	d.files.close()
	d.push, d.files = nil, files{}
}

// start gives the function and the computer new power. The computer then starts from its disk, for which it needs an order where
// it is held, or where nobody has got what it was to start from. A driver may still be in the midst of a push, whose end the new
// log tells.
func (d *Device) start() {
	d.newSpace()
	d.registers = registers{Boot: bootDisk, Spills: d.Spills}
	d.started = d.Clock.Now()
	d.empty()
	if d.push != nil {
		d.refuse("the card's power was gone")
	}
	if d.waits() {
		d.give(Reset, "")
	}
}

// restart has the server's end of the function be new, and is nothing to the computer. Whoever was in the midst of a message or
// had the log is gone.
func (d *Device) restart() {
	d.newSpace()
	d.empty()
	d.freeLog()
}

func (d *Device) newSpace() {
	d.space = pci.New(d.PCI)
	d.space.SetLink(d.speed, d.width)
}

// empty has nothing be on its way between the two.
func (d *Device) empty() { d.in, d.out = tmfifo.Decoder{}, nil }

// work takes what comes from the computer, and ends a stream whose driver has nothing more to say.
func (d *Device) work() {
	var over <-chan time.Time
	d.Wire.Connected()
	for {
		select {
		case frame := <-d.Wire.Frames():
			if len(frame) <= tmfifo.MaxFrame {
				d.send(tmfifo.Net, frame)
			}
		case <-d.Clock.Ticks:
			d.Wire.Connected()
		case <-d.closing:
			over = d.Clock.Alarm(lastWordIn)
		case <-over:
			if over = nil; d.settle() {
				over = d.Clock.Alarm(lastWordIn)
			}
		case <-d.end:
			return
		}
	}
}

// Type has the computer say something on its console.
func (d *Device) Type(text []byte) {
	for piece := range slices.Chunk(text, tmfifo.MaxText) {
		d.send(tmfifo.Console, piece)
	}
}

// send has a message wait for the server's driver, or be lost if too much does.
func (d *Device) send(kind tmfifo.Kind, payload []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.out)+tmfifo.Size(len(payload)) <= maxWaiting {
		d.out = tmfifo.Append(d.out, kind, payload)
	}
}

// received takes a word that the server's driver has sent.
func (d *Device) received(w [tmfifo.Word]byte) {
	switch kind, payload, ends := d.in.Word(w); {
	case !ends:
	case kind == tmfifo.Net:
		d.Wire.Send(payload)
	case kind == tmfifo.Console:
		d.Console.Write(payload)
	}
}

// Regions implements [vfiouser.Device].
func (*Device) Regions() (r [vfiouser.RegionCount]uint64) {
	r[0], r[vfiouser.RegionConfig] = barSize, pci.Size
	return r
}

// Vectors implements [vfiouser.Device]. The driver looks for itself, again and again.
func (*Device) Vectors() uint32 { return 0 }

// Read implements [vfiouser.Device].
func (d *Device) Read(region uint32, offset uint64, p []byte) {
	partNumber, direct := d.Card() // before the lock, as the card has its own
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.off:
		for i := range p {
			p[i] = 0xff
		}
	case region == vfiouser.RegionConfig:
		d.space.Read(offset, p)
	default:
		clear(p)
		d.readRegister(offset, p, partNumber, direct)
	}
}

// Write implements [vfiouser.Device].
func (d *Device) Write(region uint32, offset uint64, p []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.off:
	case region != vfiouser.RegionConfig:
		d.writeRegister(offset, p)
	case d.space.Write(offset, p):
		d.restart()
	}
}

// Reset implements [vfiouser.Device].
func (d *Device) Reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.restart()
}

// Attach implements [vfiouser.Device]. The card had its power all the while, and so had its computer: only [Device.PowerCycle]
// takes it. The function is on the bus again, as the card's others are with a new machine.
func (d *Device) Attach(*vfiouser.Host) {
	d.attached.Store(true)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.off = false
	d.restart()
}

// Detach implements [vfiouser.Device].
func (d *Device) Detach() {
	d.attached.Store(false)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopped = false
	d.abandon("the server's machine has gone")
	d.Spills = false // as its driver has gone too
}

// Attached tells whether a machine has the function. It waits for nobody.
func (d *Device) Attached() bool { return d.attached.Load() }

// Quiesce implements [vfiouser.Device]. Work that is taken on is done at once, but for the end of a stream.
func (d *Device) Quiesce() { d.stop(true) }

// Resume implements [vfiouser.Device].
func (d *Device) Resume() { d.stop(false) }

func (d *Device) stop(is bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopped = is
}

// PowerCycle takes the power of the function and of the computer, and gives it back.
func (d *Device) PowerCycle() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.off = false
	d.start()
}

// FallOff takes the function off the bus until its next power cycle, as one that the card no longer lets the server have.
func (d *Device) FallOff() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.abandon("the card fell off the bus")
	d.off = true
}

// SetLink has the link run slower or narrower than at best, which is 0.
func (d *Device) SetLink(speed, width int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.speed, d.width = speed, width
	d.space.SetLink(speed, width)
}

// Status is how the function is, as seen from outside.
type Status struct {
	Attached bool   // a machine has it
	Pushing  bool   // the computer waits for a stream, or gets it
	Pushed   uint64 // bytes of that stream, or else of the last one
	Refused  string // why the last stream was not taken, or nothing
}

// Status tells how the function is.
func (d *Device) Status() Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	return Status{Attached: d.Attached(), Pushing: d.push != nil, Pushed: d.pushed, Refused: d.refused}
}

// stateVersion changes with the form of what is saved, to which TestSavedForm holds it, and with its meaning, which no test sees,
// as where a capability moves in the configuration space.
const stateVersion = 2

type saved struct {
	Space        [pci.Size]byte
	Speed, Width int
	Off          bool
	Registers    registers
	Up           time.Duration
	In, Out      []byte
	Held         bool // the computer, or nobody has got yet what it is to start from
	Lost         bool // with this program: a stream on its way, or the files of one
}

// Save implements [vfiouser.Device].
func (d *Device) Save() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.registers
	r.Spills = r.Spills || d.push != nil && !d.push.closed
	return state.Encode(stateVersion, saved{
		Space: d.space.Bytes, Speed: d.speed, Width: d.width, Off: d.off, Registers: r,
		Up: d.Clock.Now() - d.started, In: d.in.Partial(), Out: d.out,
		Held: d.waits() && !d.goes, Lost: d.push != nil || len(d.untaken) > 0,
	})
}

// Load implements [vfiouser.Device]. The files of a stream are not saved, so that one that was on its way has no end, and one
// that was whole is lost unless it was taken before. The computer is held then, as it was.
//
// A computer that is held for what the snapshot does not know of is reset, as nobody in that machine would do it.
func (d *Device) Load(b []byte) error {
	var s saved
	if err := state.Decode(b, stateVersion, &s); err != nil {
		return err
	}
	var in tmfifo.Decoder
	for w := range slices.Chunk(s.In, tmfifo.Word) {
		if len(w) < tmfifo.Word {
			break
		}
		in.Word([tmfifo.Word]byte(w))
	}
	if len(in.Partial()) != len(s.In) || len(s.Out) > maxWaiting || len(s.Out)%tmfifo.Word != 0 || !s.Registers.fit() ||
		s.Speed < 0 || s.Speed > d.PCI.Speed || s.Width < 0 || s.Width > d.PCI.Width {
		return fmt.Errorf("%w: it is damaged", state.Err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.abandon("the server went on from a snapshot")
	d.speed, d.width, d.off = s.Speed, s.Width, s.Off
	d.newSpace()
	d.space.Bytes = s.Space
	d.registers, d.in, d.out = s.Registers, in, s.Out
	d.started = d.Clock.Now() - s.Up
	switch {
	case s.Held:
		d.give(Hold, "")
		if s.Lost {
			d.refuse("it was on its way when the server was saved, and is not in the snapshot")
		}
	case d.waits():
		d.give(Reset, "")
	}
	return nil
}

// StateSize implements [vfiouser.Device].
func (*Device) StateSize() uint64 {
	const others = 32 << 10 // the space, the registers and what is on its way to the computer
	return others + maxWaiting
}
