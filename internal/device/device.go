// SPDX-License-Identifier: Apache-2.0

// Package device puts a card together: its functions as the bus sees them, and what they share.
package device

import (
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/flash"
	"github.com/sineferro/cuckoo/internal/gateway"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/pci"
	"github.com/sineferro/cuckoo/internal/pcitext"
	"github.com/sineferro/cuckoo/internal/registers"
)

// Sizes of the BARs, and the number of interrupts.
const (
	physicalBAR = 32 << 20
	virtualBAR  = hca.BARSize
	vectors     = 64
)

// Card is a card with all of its functions.
type Card struct {
	file      cardfile.Card
	log       *slog.Logger
	functions []*Function
	off       atomic.Bool // the bus; written with mu held, and read without, as an access of the BAR waits for nobody

	mu           sync.Mutex // of what is below, and of each function's space
	flash        *flash.Flash
	registers    *registers.Registers
	gateway      gateway.Gateway
	speed, width int // of a link that is to be slower or narrower than at best, or 0
}

// New makes a card that has no power yet: that comes with a machine. It makes an adapter for each function, the physical one
// first. An adapter may reach the card's registers while it works, so the card asks nothing of one with its own lock held, but
// for Master, which waits for nobody.
func New(c cardfile.Card, f cardfile.Family, fl *flash.Flash, adapter func(hca.Place) hca.HCA, log *slog.Logger) *Card {
	id := registers.Identity{
		Device: c.PCI.ID.Device, Hardware: f.Hardware, Revision: uint16(c.PCI.Revision),
		MAC: uint64(c.Unit.MAC), GUID: uint64(c.Unit.GUID), Name: c.Name, Description: c.Description,
		Firmware:   image.Info{Version: c.Firmware.Version.Version, Built: c.Firmware.Built.Time, PSID: c.Firmware.PSID},
		InfiniBand: c.Port.Type == cardfile.InfiniBand, MaxVFs: c.SRIOV.MaxVFs,
	}
	if c.SRIOV.Enabled {
		id.VFs = c.SRIOV.VFs
	}
	card := &Card{file: c, log: log, flash: fl, registers: registers.New(id, fl, log)}
	for _, setting := range card.registers.Misfits(fl.Settings) {
		log.Warn("a setting that was kept is left out, as it does not fit the card file", "setting", setting)
		delete(fl.Settings, setting)
	}
	card.gateway = gateway.Gateway{Hardware: uint32(f.Hardware) | uint32(c.PCI.Revision)<<16, Commands: card.registers}
	for n := range 1 + c.SRIOV.MaxVFs {
		function := &Function{card: card, number: n}
		function.hca = adapter(hca.Place{Number: n, Access: function.access})
		function.space = card.space(n)
		card.functions = append(card.functions, function)
	}
	return card
}

// InfiniBand tells whether the port will be InfiniBand's when the card gets power. A setting may differ from the card file.
func (c *Card) InfiniBand() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.registers.NextInfiniBand()
}

// access is the way to the registers for a driver that has no use for the gateway.
// Virtual functions can only ask who the card is.
func (f *Function) access(id uint16, set bool, data []byte) byte {
	const identity, abilities = 0x9020, 0x907f
	if !f.physical() && (set || id != identity && id != abilities) {
		return byte(registers.NoRegister)
	}
	f.card.mu.Lock()
	defer f.card.mu.Unlock()
	return byte(f.card.registers.Access(id, set, data))
}

// Functions are the card's functions: the physical one, and as many virtual ones as it can ever have.
func (c *Card) Functions() []*Function { return c.functions }

// space is the configuration space of a function as the firmware makes it when it starts.
func (c *Card) space(function int) *pci.Space {
	const ethernetController, infiniBandController = 0x020000, 0x020700
	f := pci.Function{
		Vendor: c.file.PCI.ID.Vendor, Device: c.file.PCI.ID.Device,
		SubsystemVendor: c.file.PCI.Subsystem.Vendor, Subsystem: c.file.PCI.Subsystem.Device,
		Revision: uint8(c.file.PCI.Revision), Class: ethernetController, Vectors: vectors,
		Speed: int(c.file.PCI.MaxLink.Speed), Width: c.file.PCI.MaxLink.Width,
	}
	if c.registers.InfiniBand() {
		f.Class = infiniBandController
	}
	size := uint64(physicalBAR)
	if function > 0 {
		f.Device, size = c.file.PCI.VFID.Device, virtualBAR
	} else {
		f.Serial, f.VendorSpecific = uint64(c.file.Unit.GUID), true
		f.VPD = pci.VPD(c.file.Description, c.vpd())
		if n := c.registers.VFs(); n > 0 {
			f.VFs = &pci.VFs{Count: n, Device: c.file.PCI.VFID.Device, BAR: virtualBAR}
		}
	}
	f.BARs = []pci.BAR{{Size: size, Wide: true, Prefetchable: true}}
	s := pci.New(f)
	s.SetLink(c.speed, c.width)
	return s
}

func (c *Card) vpd() []pci.Field {
	fields := []pci.Field{
		{Key: "PN", Value: c.file.PartNumber}, {Key: "EC", Value: c.file.BoardRevision},
		{Key: "SN", Value: c.file.Unit.SerialNumber},
	}
	for _, f := range c.file.VPD {
		fields = append(fields, pci.Field(f))
	}
	return fields
}

// PowerCycle takes the card's power and gives it back, as unplugging and a cold start of the machine do. It holds all functions
// meanwhile, so that none is saved with its space from after it and its adapter from before.
func (c *Card) PowerCycle() {
	for _, f := range c.functions {
		f.run.Lock()
		defer f.run.Unlock()
	}
	c.mu.Lock()
	c.off.Store(false)
	c.restart()
	for _, f := range c.functions {
		f.space = c.space(f.number)
	}
	c.mu.Unlock()
	for _, f := range c.functions {
		f.resetAdapter(f.hca.Start)
	}
}

// Identify has the card be another one of its kind, by its part number and what is one unit's. What is empty stays. Only a card
// that no machine has can be another. It holds all functions, so that a machine that comes meanwhile finds one card or the other.
func (c *Card) Identify(partNumber string, unit cardfile.Unit) error {
	for _, f := range c.functions {
		f.run.Lock()
		defer f.run.Unlock()
	}
	unit, changed, err := c.identify(partNumber, unit)
	if changed {
		c.functions[0].hca.Identify(uint64(unit.MAC), uint64(unit.GUID), uint64(unit.NodeGUID))
	}
	return err
}

// identify is all of it but for the adapter, which is not to be asked with the card locked.
func (c *Card) identify(partNumber string, unit cardfile.Unit) (_ cardfile.Unit, changed bool, _ error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	is, err := c.file.With(partNumber, unit)
	switch {
	case err != nil:
		return unit, false, err
	case is.PartNumber == c.file.PartNumber && is.Unit == c.file.Unit:
		return unit, false, nil
	case slices.ContainsFunc(c.functions, func(f *Function) bool { return f.attached }):
		return unit, false, pcitext.ErrAttached
	}
	c.file.PartNumber, c.file.Unit = is.PartNumber, is.Unit // and no more, as the rest is read without the lock
	c.registers.Identify(uint64(is.Unit.MAC), uint64(is.Unit.GUID))
	return is.Unit, true, nil
}

// restart starts the firmware.
func (c *Card) restart() {
	if err := c.registers.Restart(); err != nil {
		c.log.Error("the firmware starts with the image that it had, as the flash could not be written", "error", err)
	}
	c.gateway.State = gateway.State{}
	c.log.Info("firmware started", "version", c.registers.Firmware().Version)
}

// SetLink has the link run slower or narrower than it could. A zero is the best.
func (c *Card) SetLink(l pcitext.Link) error {
	l, err := pcitext.Link(c.file.PCI.MaxLink).Fault(l)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.speed, c.width = int(l.Speed), l.Width
	for _, f := range c.functions {
		f.space.SetLink(c.speed, c.width)
	}
	return nil
}

// RaiseError has the physical function report an error of PCI Express.
func (c *Card) RaiseError(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.functions[0].space.Raise(name)
}

// FallOff takes the card off the bus until its next power cycle: nothing answers there any more.
func (c *Card) FallOff() {
	c.mu.Lock()
	c.off.Store(true)
	c.mu.Unlock()
	for _, f := range c.functions {
		f.run.Lock()
		if c.off.Load() { // a power cycle may have come between, and has it back
			f.hca.Quiesce()
		}
		f.run.Unlock()
	}
}

// FailFlash has writes to the flash fail once so many more bytes were written.
func (c *Card) FailFlash(after int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flash.Fail(max(after, 0))
}

// RestoreFlash has them work again.
func (c *Card) RestoreFlash() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flash.Restore()
}

// Status is how a card is, as seen from outside.
type Status struct {
	Name         string
	SerialNumber string
	MAC          cardfile.MAC
	GUID         cardfile.GUID
	NodeGUID     cardfile.GUID // the card's own, or 0 for its port's
	Attached     bool          // a machine has the physical function

	Firmware   string       // that runs
	Pending    string       // that will after the next start, or ""
	Settings   int          // how many groups of them differ from their defaults
	VFs        int          // that the firmware offers
	InfiniBand bool         // the port's kind
	Link       pcitext.Link // as it runs

	// The faults that are in force.
	OffBus       bool
	Degraded     pcitext.Link // with a zero for what is the best
	FlashFailing bool
	FlashAfter   int // bytes that go well before that
}

// Status tells how the card is.
func (c *Card) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	unit := c.file.Unit
	s := Status{
		Name: c.file.Name, SerialNumber: unit.SerialNumber, MAC: unit.MAC, GUID: unit.GUID, NodeGUID: unit.NodeGUID,
		Attached: c.functions[0].attached,
		Firmware: c.registers.Firmware().Version.String(), Settings: len(c.flash.Settings), VFs: c.registers.VFs(),
		InfiniBand: c.registers.InfiniBand(), OffBus: c.off.Load(),
		Degraded: pcitext.Link{Speed: pcitext.Speed(c.speed), Width: c.width},
	}
	s.Link = s.Degraded.Or(pcitext.Link(c.file.PCI.MaxLink))
	s.FlashAfter, s.FlashFailing = c.flash.Failing()
	if p, pending := c.registers.Pending(); pending {
		s.Pending = p.Version.String()
	}
	return s
}
