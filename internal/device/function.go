// SPDX-License-Identifier: Apache-2.0

package device

import (
	"fmt"
	"strings"
	"sync"

	"github.com/sineferro/libhootl/pcie/vfiouser"

	"github.com/sineferro/cuckoo/internal/flash"
	"github.com/sineferro/cuckoo/internal/gateway"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/registers"
	"github.com/sineferro/cuckoo/internal/state"
)

// Function is one of the card's functions, as a machine attaches it.
type Function struct {
	*vfiouser.Function
	card     *Card
	side     *side
	number   int // on its side, where the physical one is 0
	hca      hca.HCA
	attached bool // written with run held too

	// Held while the adapter is told to stop or to go on, and while the function is saved or loaded. It is never taken with the
	// card locked, and of several functions in their order.
	run     sync.Mutex
	stopped bool // the machine stands still, as for a snapshot, whatever happens to the card meanwhile
}

var _ vfiouser.Migrator = (*Function)(nil)

func (f *Function) physical() bool { return f.number == 0 }

// ReadBAR implements [vfiouser.Device].
func (f *Function) ReadBAR(_ int, offset uint64, p []byte) { f.hca.Read(offset, p) }

// WriteBAR implements [vfiouser.Device].
func (f *Function) WriteBAR(_ int, offset uint64, p []byte) { f.hca.Write(offset, p) }

// OnMaster implements [vfiouser.Device].
func (f *Function) OnMaster(may bool) { f.hca.Master(may) }

// ofGateway is the way of a machine to its side's gateway, in the configuration space of the physical function.
type ofGateway struct {
	card *Card
	side *side
}

func (g ofGateway) Read(offset int, p []byte) {
	g.card.mu.Lock()
	defer g.card.mu.Unlock()
	g.side.gateway.Read(offset, p)
}

func (g ofGateway) Write(offset int, p []byte) {
	g.card.mu.Lock()
	defer g.card.mu.Unlock()
	g.side.gateway.Write(offset, p)
}

// leads tells if the firmware starts with the function's machine. It is the server's, and where that has not got the card the
// computer's, by its function at the port. It is called with the card locked.
func (f *Function) leads() bool {
	switch f.side.is {
	case hca.Server:
		return f.physical()
	case hca.InsidePort:
		return !f.card.server().functions[0].attached
	}
	return false
}

// OnReset implements [vfiouser.Device]. After a reset of the bus the firmware starts anew if a tool has asked it to.
func (f *Function) OnReset(bus bool) {
	c := f.card
	c.mu.Lock()
	starts := bus && c.registers.Armed && f.leads()
	if starts {
		c.restart()
	}
	if f.physical() {
		f.side.gateway.State = gateway.State{}
	}
	c.mu.Unlock()
	if starts {
		f.side.change()
	}
	f.run.Lock()
	defer f.run.Unlock()
	f.startAdapter(f.hca.Reset) // which stands still over the reset
}

// change is the card's, for functions that go on afterwards.
func (s *side) change() {
	for _, f := range s.functions {
		f.run.Lock()
		defer f.run.Unlock()
		defer f.resume()
	}
	s.functions[0].card.change(s.functions)
}

// resetAdapter is called with run held. How the adapter is reset is its Reset or its Start.
func (f *Function) resetAdapter(how func(hca.Boot)) {
	f.hca.Quiesce()
	f.startAdapter(how)
	f.resume()
}

func (f *Function) startAdapter(how func(hca.Boot)) {
	f.card.mu.Lock()
	boot := hca.Boot{Firmware: f.card.registers.Firmware().Version, InfiniBand: f.card.registers.InfiniBand()}
	f.card.mu.Unlock()
	how(boot)
}

// resume has the adapter go on, unless there is a reason that it should not. It is called with run held.
func (f *Function) resume() {
	if !f.Off() && !f.stopped {
		f.hca.Resume()
	}
}

// OnAttach implements [vfiouser.Device]. The card has its power from the machine that has its physical function, so it starts
// with it. What the card's own computer has of it goes on over a start of the server, and has its power from its own machine.
func (f *Function) OnAttach(h *vfiouser.Host) {
	f.run.Lock()
	f.setAttached(true) // before the adapter reaches a machine, as the card may be another one until then
	f.run.Unlock()
	f.hca.Attach(h)
	if !f.physical() {
		f.join()
		return
	}
	f.card.mu.Lock()
	firmware := f.leads()
	f.card.mu.Unlock()
	f.card.power(f.side.functions, firmware, none{})
}

// join has a virtual function be on the bus as its physical one is: it has no power and no link of its own.
func (f *Function) join() {
	f.run.Lock()
	defer f.run.Unlock()
	f.card.mu.Lock()
	physical := f.side.functions[0]
	f.SetLink(physical.Link())
	if physical.Off() {
		f.FallOff()
	}
	f.card.mu.Unlock()
	f.resetAdapter(f.hca.Reset)
}

// OnDetach implements [vfiouser.Device].
func (f *Function) OnDetach() {
	f.run.Lock()
	f.hca.Quiesce() // what the machine sent last is still on its way
	f.hca.Detach()
	f.setAttached(false)
	f.run.Unlock()
	if f.side.is != hca.Server {
		f.card.letGo()
	}
}

func (f *Function) setAttached(attached bool) {
	f.card.mu.Lock()
	f.attached = attached
	f.card.mu.Unlock()
	if f.physical() {
		f.card.inside.Attached(f.side.is, attached)
	}
}

// Quiesce implements [vfiouser.Migrator].
func (f *Function) Quiesce() {
	f.run.Lock()
	defer f.run.Unlock()
	f.stopped = true
	f.hca.Quiesce()
}

// Resume implements [vfiouser.Migrator].
func (f *Function) Resume() {
	f.run.Lock()
	defer f.run.Unlock()
	f.stopped = false
	f.resume()
}

// stateVersion changes with the form of what is saved, to which TestSavedForm holds it, and with its meaning, which no test sees.
const stateVersion = 7

type saved struct {
	Card    string
	Side    hca.Side
	Number  int
	HCA     []byte
	Gateway *gateway.State // by the physical function of each side
	Shared  *shared        // by that of the server
}

type shared struct {
	Flash     flash.Contents
	Registers registers.State
}

// name is all that Identify can change, and the file's name. Neither may be another's where a machine goes on with its state.
func (c *Card) name() string {
	unit := c.file.Unit
	return strings.Join([]string{
		c.file.Name, unit.SerialNumber, c.file.PartNumber, unit.MAC.String(), unit.GUID.String(), unit.NodeGUID.String(),
	}, " ")
}

// shares tells if a snapshot of the function has what all sides share. One of the computer's leaves that as the server has it.
func (f *Function) shares() bool { return f.physical() && f.side.is == hca.Server }

// Lock implements [vfiouser.Migrator], as Unlock does. With it the card stays the one that it is.
func (f *Function) Lock() { f.run.Lock() }

// Unlock implements [vfiouser.Migrator].
func (f *Function) Unlock() { f.run.Unlock() }

// Save implements [vfiouser.Migrator].
func (f *Function) Save() ([]byte, error) {
	adapter, err := f.hca.Save()
	if err != nil {
		return nil, err
	}
	c := f.card
	c.mu.Lock()
	defer c.mu.Unlock()
	s := saved{Card: c.name(), Side: f.side.is, Number: f.number, HCA: adapter}
	if f.physical() {
		s.Gateway = &f.side.gateway.State
	}
	if f.shares() {
		s.Shared = &shared{c.flash.Contents, c.registers.State}
	}
	return state.Encode(s)
}

// Load implements [vfiouser.Migrator]. What was saved takes the place of all that the card holds, its flash included.
func (f *Function) Load(b []byte) error {
	var s saved
	if err := state.Decode(b, &s); err != nil {
		return err
	}
	if name := f.card.name(); s.Card != name {
		return fmt.Errorf("%w: it is of %q, and this is %q", state.Err, s.Card, name)
	}
	if s.Number != f.number || s.Side != f.side.is {
		return fmt.Errorf("%w: it is of function %d of side %d, and this is function %d of side %d",
			state.Err, s.Number, s.Side, f.number, f.side.is)
	}
	if f.physical() != (s.Gateway != nil) || f.shares() != (s.Shared != nil) {
		return fmt.Errorf("%w: it is damaged", state.Err)
	}
	if err := f.hca.Check(s.HCA); err != nil {
		return err
	}
	if err := f.load(&s); err != nil {
		return err
	}
	f.card.cross(true)
	return f.hca.Load(s.HCA)
}

func (f *Function) load(s *saved) error {
	c := f.card
	c.mu.Lock()
	defer c.mu.Unlock()
	if h := s.Shared; h != nil {
		if len(c.registers.Misfits(h.Flash.Settings))+len(c.registers.Misfits(h.Registers.Current)) > 0 {
			return fmt.Errorf("%w: it has settings that the card file does not allow", state.Err)
		}
		if err := c.flash.Replace(h.Flash); err != nil {
			return err
		}
		c.registers.State = h.Registers
	}
	if s.Gateway != nil {
		f.side.gateway.State = *s.Gateway
	}
	c.describe() // as the settings are now, before the space that goes with them
	return nil
}

// StateVersion implements [vfiouser.Migrator].
func (*Function) StateVersion() uint32 { return stateVersion }

// StateSize implements [vfiouser.Migrator]. All but the images is small.
func (f *Function) StateSize() uint64 {
	const small = 12 << 10 // what is neither the adapter nor an image
	others := small + int(f.hca.StateSize())
	if !f.shares() {
		return uint64(others)
	}
	c := f.card
	c.mu.Lock()
	defer c.mu.Unlock()
	images := len(c.flash.Running.Bytes()) + len(c.flash.Pending.Bytes()) + len(c.registers.Burn.Verified.Bytes())
	return uint64(others + images + len(c.registers.Burn.Incoming))
}
