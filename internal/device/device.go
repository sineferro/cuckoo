// SPDX-License-Identifier: Apache-2.0

// Package device puts a card together: its functions as the bus sees them, and what they share.
package device

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/sineferro/libhootl/pcie/configspace"
	"github.com/sineferro/libhootl/pcie/vfiouser"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/flash"
	"github.com/sineferro/cuckoo/internal/gateway"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/pcitext"
	"github.com/sineferro/cuckoo/internal/registers"
)

// Sizes of the BARs.
const (
	physicalBAR = 32 << 20
	virtualBAR  = hca.BARSize
)

// Card is a card with all of its functions.
type Card struct {
	file      cardfile.Card
	log       *slog.Logger
	functions []*Function // of all sides, each side's together
	sides     []*side     // by their numbers: that of the server, and of the card's own computer if it has one
	inside    Inside
	beside    Beside
	crossing  sync.Mutex // held while the mode is read and brought into force, and taken with nothing else held but run

	mu        sync.Mutex // of what is below, and of each side; the functions are described, get power and fall off with it held
	wanted    *identity  // that the card gets once its own computer has let go of it, or nil
	flash     *flash.Flash
	registers *registers.Registers
}

// side is an adapter's functions with what they have of a bus of their own.
type side struct {
	is        hca.Side
	functions []*Function
	gateway   gateway.Gateway
}

// Inside is what joins the adapters of a card that has a computer of its own.
type Inside interface {
	// Attached says whether a machine has a side's function.
	Attached(s hca.Side, is bool)
	// Cross has the server's adapter at the cable itself, or the computer between them. It takes the adapters' locks. With loaded
	// the mode is a snapshot's, and so is what is broken at the cable, which each adapter then has by itself.
	Cross(direct, loaded bool)
}

// alone is the inside of a card without a computer.
type alone struct{}

func (alone) Attached(hca.Side, bool) {}
func (alone) Cross(_, _ bool)         {}

// identity is what one card is told from others of its kind by.
type identity struct {
	partNumber string
	unit       cardfile.Unit
}

// Beside is a function that the server's machine has of the card and that no adapter is behind. What the bus does to
// the card is done to it too, with the card locked: it asks nothing of the card then. It also is who has the card's own computer
// do something.
type Beside interface {
	Attached() bool // which waits for nobody
	PowerCycle()
	FallOff()
	SetLink(speed, width int) // with a zero for the best

	LetGo()     // has the computer let go of its functions, for a time and unless something else is to happen to it
	Goes() bool // tells if that is so still
	GoOn()      // ends it, and the computer starts again
}

// none is beside a card that has no such function.
type none struct{}

func (none) Attached() bool   { return false }
func (none) PowerCycle()      {}
func (none) FallOff()         {}
func (none) SetLink(_, _ int) {}
func (none) LetGo()           {}
func (none) Goes() bool       { return false }
func (none) GoOn()            {}

// Join puts a function beside the card's. It is done before a machine has either.
func (c *Card) Join(b Beside) { c.beside = b }

// Common is what the bus sees alike of all functions of the server's side.
func (c *Card) Common() configspace.Description {
	return configspace.Description{
		SubsystemVendor: c.file.PCI.Subsystem.Vendor, Subsystem: c.file.PCI.Subsystem.Device,
		Revision: uint8(c.file.PCI.Revision), Speed: int(c.file.PCI.MaxLink.Speed), Width: c.file.PCI.MaxLink.Width,
	}
}

// Shown is what a function beside the card tells of it: its part number, and whether the server has the port itself.
func (c *Card) Shown() (partNumber string, direct bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.file.PartNumber, c.registers.Direct()
}

// New makes a card that has no power yet: that comes with a machine. It makes an adapter for each function, the physical one
// first. An adapter may reach the card's registers while it works, so the card asks nothing of one with its own lock held, but
// for Master, which waits for nobody. What joins them is nil for a card without a computer.
func New(c cardfile.Card, f cardfile.Family, fl *flash.Flash, adapter func(hca.Place) hca.HCA, inside Inside,
	log *slog.Logger) *Card {
	id := registers.Identity{
		Device: c.PCI.ID.Device, Hardware: f.Hardware, Revision: uint16(c.PCI.Revision),
		MAC: uint64(c.Unit.MAC), GUID: uint64(c.Unit.GUID), Name: c.Name, Description: c.Description,
		Firmware:   image.Info{Version: c.Firmware.Version.Version, Built: c.Firmware.Built.Time, PSID: c.Firmware.PSID},
		InfiniBand: c.Port.Type == cardfile.InfiniBand, MaxVFs: c.SRIOV.MaxVFs,
	}
	if c.SRIOV.Enabled {
		id.VFs = c.SRIOV.VFs
	}
	if own := c.Computer; own != nil {
		id.Computer, id.Direct = true, own.Mode == cardfile.NIC
	}
	if inside == nil {
		inside = alone{}
	}
	card := &Card{file: c, log: log, inside: inside, beside: none{}, flash: fl, registers: registers.New(id, fl, log)}
	for _, setting := range card.registers.Misfits(fl.Settings) {
		log.Warn("a setting that was kept is left out, as it does not fit the card file", "setting", setting)
		delete(fl.Settings, setting)
	}
	counts := []int{1 + c.SRIOV.MaxVFs}
	if id.Computer {
		counts = append(counts, 1, 1)
	}
	for is, count := range counts {
		of := &side{is: hca.Side(is)}
		of.gateway = gateway.Gateway{Hardware: uint32(f.Hardware) | uint32(c.PCI.Revision)<<16, Commands: card.registers}
		card.sides = append(card.sides, of)
		for n := range count {
			function := &Function{card: card, side: of, number: n}
			function.hca = adapter(hca.Place{Number: n, Side: of.is, Access: function.access})
			function.Function = vfiouser.NewFunction(card.tells(function), function)
			of.functions = append(of.functions, function)
		}
		card.functions = append(card.functions, of.functions...)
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
	status := registers.NoRegister
	if f.physical() || !set && (id == identity || id == abilities) {
		f.card.mu.Lock()
		status = f.card.registers.Access(id, set, data)
		f.card.mu.Unlock()
	}
	if status != registers.OK {
		f.card.log.Debug("refused", "function", f.number, "register", registers.Name(id), "status", fmt.Sprintf("%#x", status))
	}
	return byte(status)
}

// Functions are the card's functions: the physical one, as many virtual ones as it can ever have, and then those of the card's
// own computer if there is one, that at the port first.
func (c *Card) Functions() []*Function { return c.functions }

// describe has each function tell from its next reset on what the firmware and the card are now.
func (c *Card) describe() {
	for _, f := range c.functions {
		f.Describe(c.tells(f))
	}
}

// tells is what a function's configuration space is made from.
func (c *Card) tells(function *Function) configspace.Description {
	const ethernetController, infiniBandController = 0x020000, 0x020700
	f := c.Common()
	f.Vendor, f.Device, f.Class, f.Vectors = c.file.PCI.ID.Vendor, c.file.PCI.ID.Device, ethernetController, hca.Vectors
	f.Table, f.Pending = configspace.Place{Offset: hca.VectorTable}, configspace.Place{Offset: hca.PendingBits}
	if c.registers.InfiniBand() {
		f.Class = infiniBandController
	}
	size := uint64(physicalBAR)
	if !function.physical() {
		f.Device, size = c.file.PCI.VFID.Device, virtualBAR
	} else {
		f.Serial = uint64(c.file.Unit.GUID)
		f.VendorSpecific = &configspace.VendorSpecific{Size: gateway.Size, Registers: ofGateway{c, function.side}}
		f.VPD = configspace.VPD(c.file.Description, c.vpd())
		if n := c.registers.VFs(); n > 0 && function.side.is == hca.Server {
			f.VFs = &configspace.VFs{Count: n, Device: c.file.PCI.VFID.Device, BAR: virtualBAR}
		}
	}
	f.BARs = []configspace.BAR{{Size: size, Wide: true, Prefetchable: true}}
	return f
}

func (c *Card) vpd() []configspace.Field {
	fields := []configspace.Field{
		{Key: "PN", Value: c.file.PartNumber}, {Key: "EC", Value: c.file.BoardRevision},
		{Key: "SN", Value: c.file.Unit.SerialNumber},
	}
	for _, f := range c.file.VPD {
		fields = append(fields, configspace.Field(f))
	}
	return fields
}

// PowerCycle takes the card's power and gives it back, as unplugging and a cold start of the machine do. The card's own computer
// finds its functions reset too.
func (c *Card) PowerCycle() {
	c.power(c.functions, true, c.beside)
}

// power has some functions, all of a side or more, start as after a loss of power, and the firmware too or not. It holds them
// meanwhile, so that none is saved with its space from after it and its adapter from before. The function beside gets its
// power at the same moment as the bus, so that a card which falls off meanwhile is off it with both or with neither.
func (c *Card) power(functions []*Function, firmware bool, b Beside) {
	for _, f := range functions {
		f.run.Lock()
		defer f.run.Unlock()
	}
	c.mu.Lock()
	if firmware {
		c.restart()
	}
	for _, f := range functions {
		if f.physical() {
			f.side.gateway.State = gateway.State{}
		}
		f.PowerCycle()
	}
	b.PowerCycle()
	c.mu.Unlock()
	if firmware {
		c.change(functions)
	}
	for _, f := range functions {
		f.resetAdapter(f.hca.Start)
	}
}

// change is cross once some functions stand still, which their run is held for: what a machine had sent before leaves by the
// cable that was there then.
func (c *Card) change(functions []*Function) {
	if c.file.Computer == nil {
		return
	}
	for _, f := range functions {
		f.hca.Quiesce()
	}
	c.cross(false)
}

// cross brings the mode that the firmware runs with into force. It is called without the card's lock, as it takes the adapters'.
func (c *Card) cross(loaded bool) {
	c.crossing.Lock()
	defer c.crossing.Unlock()
	c.mu.Lock()
	direct := c.registers.Direct()
	c.mu.Unlock()
	c.inside.Cross(direct, loaded)
}

// ErrNoComputer is of a card that has no mode, as it has no computer.
var ErrNoComputer = errors.New("the card has no computer of its own")

// SetDirect has the server have the port itself from the firmware's next start on, or the card's own computer.
func (c *Card) SetDirect(is bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.file.Computer == nil {
		return ErrNoComputer
	}
	return c.registers.SetDirect(is)
}

// Identify has the card be another one of its kind, by its part number and what is one unit's. What is empty stays. Only a card
// that no machine has can be another. If the card's own computer is all that has it, that is told to let go, and the card is the
// other one once it has.
func (c *Card) Identify(partNumber string, unit cardfile.Unit) error {
	return c.become(func() *identity { return &identity{partNumber, unit} })
}

// letGo is told that the card's own computer has let go of a function.
func (c *Card) letGo() {
	_ = c.become(func() *identity { // an error is for who asks again
		if !c.beside.Goes() { // as its time was up, or it was told something else
			c.wanted = nil
		}
		return c.wanted
	})
}

// become has the card be what is given with the card locked, if anything is. It holds all functions, so that a machine that comes
// meanwhile finds one card or the other. The computer starts again once it can find neither the old one nor half of the new.
func (c *Card) become(is func() *identity) error {
	for _, f := range c.functions {
		f.run.Lock()
		defer f.run.Unlock()
	}
	unit, changed, waits, err := c.identify(is)
	if changed {
		for _, s := range c.sides {
			mac, guid := s.is.Addresses(uint64(unit.MAC), uint64(unit.GUID))
			node := unit.NodeGUID
			if s.is != hca.Server {
				node = 0
			}
			s.functions[0].hca.Identify(mac, guid, uint64(node))
		}
	}
	if !waits {
		c.beside.GoOn()
	}
	return err
}

// identify is all of it but for the adapters, which are not to be asked with the card locked, and tells if the card's own
// computer is waited for.
func (c *Card) identify(asked func() *identity) (_ cardfile.Unit, changed, waits bool, _ error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := asked()
	if w == nil {
		return cardfile.Unit{}, false, false, nil
	}
	is, err := c.file.With(w.partNumber, w.unit)
	if err != nil {
		return is.Unit, false, c.wanted != nil, err
	}
	c.wanted = nil
	attached := func(f *Function) bool { return f.attached }
	switch {
	case is.PartNumber == c.file.PartNumber && is.Unit == c.file.Unit:
		return is.Unit, false, false, nil
	case c.beside.Attached() || slices.ContainsFunc(c.server().functions, attached):
		return is.Unit, false, false, pcitext.ErrAttached
	case slices.ContainsFunc(c.functions, attached):
		c.wanted = w
		c.beside.LetGo()
		return is.Unit, false, true, pcitext.ErrAttached
	}
	c.file.PartNumber, c.file.Unit = is.PartNumber, is.Unit // and no more, as the rest is read without the lock
	c.registers.Identify(uint64(is.Unit.MAC), uint64(is.Unit.GUID))
	c.describe()
	return is.Unit, true, false, nil
}

// restart starts the firmware.
func (c *Card) restart() {
	if err := c.registers.Restart(); err != nil {
		c.log.Error("the firmware starts with the image that it had, as the flash could not be written", "error", err)
	}
	c.describe()
	c.log.Info("firmware started", "version", c.registers.Firmware().Version)
}

// server is the side that the faults of the bus are of.
func (c *Card) server() *side { return c.sides[hca.Server] }

// SetLink has the link run slower or narrower than it could. A zero is the best.
func (c *Card) SetLink(l pcitext.Link) error {
	l, err := pcitext.Link(c.file.PCI.MaxLink).Fault(l)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range c.server().functions {
		f.SetLink(int(l.Speed), l.Width)
	}
	c.beside.SetLink(int(l.Speed), l.Width)
	return nil
}

// RaiseError has the physical function report an error of PCI Express.
func (c *Card) RaiseError(name string) error { return c.functions[0].RaiseError(name) }

// FallOff takes the card off the server's bus until its next power cycle: nothing answers there any more.
func (c *Card) FallOff() {
	s := c.server()
	c.mu.Lock()
	for _, f := range s.functions {
		f.FallOff()
	}
	c.beside.FallOff()
	c.mu.Unlock()
	for _, f := range s.functions {
		f.run.Lock()
		if f.Off() { // a power cycle may have come between, and has it back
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
	Computer   *Computer    // the card's own, if it has one

	// The faults that are in force.
	OffBus       bool
	Degraded     pcitext.Link // with a zero for what is the best
	FlashFailing bool
	FlashAfter   int // bytes that go well before that
}

// Computer is how a card's own computer is.
type Computer struct {
	Direct, NextDirect bool // the server has the port itself, now and after the firmware's next start
	Attached           bool // a machine has a function of its side
}

// Status tells how the card is.
func (c *Card) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	unit, server := c.file.Unit, c.functions[0]
	speed, width := server.Link()
	s := Status{
		Name: c.file.Name, SerialNumber: unit.SerialNumber, MAC: unit.MAC, GUID: unit.GUID, NodeGUID: unit.NodeGUID,
		Attached: c.functions[0].attached,
		Firmware: c.registers.Firmware().Version.String(), Settings: len(c.flash.Settings), VFs: c.registers.VFs(),
		InfiniBand: c.registers.InfiniBand(), OffBus: server.Off(),
		Degraded: pcitext.Link{Speed: pcitext.Speed(speed), Width: width},
	}
	s.Link = s.Degraded.Or(pcitext.Link(c.file.PCI.MaxLink))
	if c.file.Computer != nil {
		s.Computer = &Computer{Direct: c.registers.Direct(), NextDirect: c.registers.NextDirect()}
		for _, inner := range c.sides[1:] {
			s.Computer.Attached = s.Computer.Attached || inner.functions[0].attached
		}
	}
	s.FlashAfter, s.FlashFailing = c.flash.Failing()
	if p, pending := c.registers.Pending(); pending {
		s.Pending = p.Version.String()
	}
	return s
}
