// SPDX-License-Identifier: Apache-2.0

package device

import (
	"fmt"
	"strings"
	"sync"

	"github.com/sineferro/cuckoo/internal/flash"
	"github.com/sineferro/cuckoo/internal/gateway"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/pci"
	"github.com/sineferro/cuckoo/internal/registers"
	"github.com/sineferro/cuckoo/internal/state"
	"github.com/sineferro/cuckoo/internal/vfiouser"
)

// Function is one of the card's functions, as a machine attaches it.
type Function struct {
	card     *Card
	number   int
	hca      hca.HCA
	space    *pci.Space
	attached bool // written with run held too

	// Held while the adapter is told to stop or to go on, and while the function is saved or loaded. It is never taken with the
	// card locked, and of several functions in their order.
	run     sync.Mutex
	stopped bool // the machine stands still, as for a snapshot, whatever happens to the card meanwhile
}

func (f *Function) physical() bool { return f.number == 0 }

// Regions implements [vfiouser.Device].
func (f *Function) Regions() (r [vfiouser.RegionCount]uint64) {
	r[0], r[vfiouser.RegionConfig] = virtualBAR, pci.Size
	if f.physical() {
		r[0] = physicalBAR
	}
	return r
}

// Vectors implements [vfiouser.Device].
func (f *Function) Vectors() uint32 { return vectors }

// The gateway's registers, which stand in the configuration space of the physical function.
const (
	gatewayStart = pci.Vendor + 4
	gatewayEnd   = pci.Vendor + pci.VendorSize
)

// Read implements [vfiouser.Device].
func (f *Function) Read(region uint32, offset uint64, p []byte) {
	c := f.card
	if c.off.Load() {
		for i := range p {
			p[i] = 0xff
		}
		return
	}
	if region != vfiouser.RegionConfig {
		f.hca.Read(offset, p)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	f.space.Read(offset, p)
	from, to := max(int(offset), gatewayStart), min(int(offset)+len(p), gatewayEnd)
	if f.physical() && from < to {
		c.gateway.Read(from-pci.Vendor, p[from-int(offset):to-int(offset)])
	}
}

// Write implements [vfiouser.Device].
func (f *Function) Write(region uint32, offset uint64, p []byte) {
	c := f.card
	switch {
	case c.off.Load():
	case region != vfiouser.RegionConfig:
		f.hca.Write(offset, p)
	case f.physical() && offset >= gatewayStart && offset < gatewayEnd:
		c.mu.Lock()
		defer c.mu.Unlock()
		c.gateway.Write(int(offset)-pci.Vendor, p[:min(len(p), gatewayEnd-int(offset))])
	default:
		c.mu.Lock()
		reset := f.space.Write(offset, p)
		f.hca.Master(f.space.Master())
		c.mu.Unlock()
		if reset {
			f.reset(false)
		}
	}
}

// Reset implements [vfiouser.Device]: it is that of the machine, or of the bus.
func (f *Function) Reset() { f.reset(true) }

// reset is that of the function alone, or of the bus. After the latter the firmware starts anew if a tool has asked it to.
func (f *Function) reset(bus bool) {
	c := f.card
	c.mu.Lock()
	if c.off.Load() {
		c.mu.Unlock()
		return
	}
	if f.physical() {
		if bus && c.registers.Armed {
			c.restart()
		}
		c.gateway.State = gateway.State{}
	}
	before := f.space
	f.space = c.space(f.number)
	f.space.KeepErrors(before)
	c.mu.Unlock()
	f.run.Lock()
	defer f.run.Unlock()
	f.resetAdapter(f.hca.Reset)
}

// resetAdapter is called with run held. How the adapter is reset is its Reset or its Start.
func (f *Function) resetAdapter(how func(hca.Boot)) {
	f.card.mu.Lock()
	boot := hca.Boot{Firmware: f.card.registers.Firmware().Version, InfiniBand: f.card.registers.InfiniBand()}
	f.card.mu.Unlock()
	f.hca.Quiesce()
	how(boot)
	f.card.mu.Lock()
	f.hca.Master(f.space.Master()) // as the machine may have written it meanwhile
	f.card.mu.Unlock()
	f.resume()
}

// resume has the adapter go on, unless there is a reason that it should not. It is called with run held.
func (f *Function) resume() {
	if !f.card.off.Load() && !f.stopped {
		f.hca.Resume()
	}
}

// Attach implements [vfiouser.Device]. The card has its power from the machine that has its physical function, so it starts
// with it.
func (f *Function) Attach(h *vfiouser.Host) {
	f.run.Lock()
	f.setAttached(true) // before the adapter reaches a machine, as the card may be another one until then
	f.run.Unlock()
	f.hca.Attach(h)
	if f.physical() {
		f.card.PowerCycle()
	} else {
		f.reset(true)
	}
}

// Detach implements [vfiouser.Device].
func (f *Function) Detach() {
	f.run.Lock()
	f.hca.Quiesce() // what the machine sent last is still on its way
	f.hca.Detach()
	f.stopped = false
	f.setAttached(false)
	f.run.Unlock()
}

func (f *Function) setAttached(attached bool) {
	f.card.mu.Lock()
	defer f.card.mu.Unlock()
	f.attached = attached
}

// Quiesce implements [vfiouser.Device].
func (f *Function) Quiesce() {
	f.run.Lock()
	defer f.run.Unlock()
	f.stopped = true
	f.hca.Quiesce()
}

// Resume implements [vfiouser.Device].
func (f *Function) Resume() {
	f.run.Lock()
	defer f.run.Unlock()
	f.stopped = false
	f.resume()
}

// stateVersion changes with the form of what is saved, to which TestSavedForm holds it, and with its meaning, which no test sees,
// as where a capability moves in the configuration space.
const stateVersion = 5

type saved struct {
	Card     string
	Function int
	Space    [pci.Size]byte
	HCA      []byte
	Shared   *shared // by the physical function
}

type shared struct {
	Flash        flash.Contents
	Registers    registers.State
	Gateway      gateway.State
	Off          bool
	Speed, Width int
}

// name is all that Identify can change, and the file's name. Neither may be another's where a machine goes on with its state.
func (c *Card) name() string {
	unit := c.file.Unit
	return strings.Join([]string{
		c.shortName(), c.file.PartNumber, unit.MAC.String(), unit.GUID.String(), unit.NodeGUID.String(),
	}, " ")
}

// shortName is all that the states of v0.1 have. It stands for whatever they were of, as they do not say more.
func (c *Card) shortName() string { return c.file.Name + " " + c.file.Unit.SerialNumber }

// Save implements [vfiouser.Device].
func (f *Function) Save() ([]byte, error) {
	f.run.Lock()
	defer f.run.Unlock()
	adapter, err := f.hca.Save()
	if err != nil {
		return nil, err
	}
	c := f.card
	c.mu.Lock()
	defer c.mu.Unlock()
	s := saved{Card: c.name(), Function: f.number, Space: f.space.Bytes, HCA: adapter}
	if f.physical() {
		s.Shared = &shared{c.flash.Contents, c.registers.State, c.gateway.State, c.off.Load(), c.speed, c.width}
	}
	return state.Encode(stateVersion, s)
}

// Load implements [vfiouser.Device]. What was saved takes the place of all that the card holds, its flash included.
func (f *Function) Load(b []byte) error {
	var s saved
	if err := state.Decode(b, stateVersion, &s); err != nil {
		return err
	}
	f.run.Lock() // with which the card stays the one that it is
	defer f.run.Unlock()
	if name := f.card.name(); s.Card != name && s.Card != f.card.shortName() {
		return fmt.Errorf("%w: it is of %q, and this is %q", state.Err, s.Card, name)
	}
	if s.Function != f.number {
		return fmt.Errorf("%w: it is of function %d, and this is function %d", state.Err, s.Function, f.number)
	}
	if err := f.hca.Check(s.HCA); err != nil {
		return err
	}
	if err := f.load(&s); err != nil {
		return err
	}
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
		c.registers.State, c.gateway.State = h.Registers, h.Gateway
		c.off.Store(h.Off)
		c.speed, c.width = h.Speed, h.Width
	}
	f.space = c.space(f.number) // with the masks that go with the settings
	f.space.Bytes = s.Space
	f.hca.Master(f.space.Master())
	return nil
}

// StateSize implements [vfiouser.Device]. All but the images is small.
func (f *Function) StateSize() uint64 {
	const space = 16 << 10 // and the rest that is small
	others := space + int(f.hca.StateSize())
	if !f.physical() {
		return uint64(others)
	}
	c := f.card
	c.mu.Lock()
	defer c.mu.Unlock()
	images := len(c.flash.Running.Bytes()) + len(c.flash.Pending.Bytes()) + len(c.registers.Burn.Verified.Bytes())
	return uint64(others + images + len(c.registers.Burn.Incoming))
}
