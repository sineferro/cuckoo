// SPDX-License-Identifier: Apache-2.0

// Package listed is a device that a machine lists and that does nothing, whatever it says that it is. It has the identity, the
// link and the ranges of memory of its file, and fails as any device on the bus may.
package listed

import (
	"fmt"
	"strings"
	"sync"

	"github.com/sineferro/libhootl/pcie/configspace"
	"github.com/sineferro/libhootl/pcie/vfiouser"

	"github.com/sineferro/cuckoo/internal/listedfile"
	"github.com/sineferro/cuckoo/internal/pcitext"
	"github.com/sineferro/cuckoo/internal/state"
)

// Device is one with a single function.
type Device struct {
	*vfiouser.Function
	vfiouser.Nothing
	file listedfile.File
	is   configspace.Description

	mu       sync.Mutex // of what is below: the machine and the operator come at any time
	attached bool
}

var _ vfiouser.Migrator = (*Device)(nil)

// New makes a device.
func New(f listedfile.File) *Device {
	is := configspace.Description{
		Vendor: f.PCI.ID.Vendor, Device: f.PCI.ID.Device,
		SubsystemVendor: f.PCI.Subsystem.Vendor, Subsystem: f.PCI.Subsystem.Device,
		Revision: uint8(f.PCI.Revision), Class: uint32(f.PCI.Class), BARs: make([]configspace.BAR, 6),
		Speed: int(f.PCI.MaxLink.Speed), Width: f.PCI.MaxLink.Width, Serial: uint64(f.Unit.PCISerialNumber),
	}
	for _, m := range f.PCI.Memory {
		is.BARs[m.BAR] = configspace.BAR{Size: uint64(m.Size), Wide: m.Bits == 64, Prefetchable: m.Prefetchable}
	}
	is.VPD = product(&f)
	d := &Device{file: f, is: is}
	d.Function = vfiouser.NewFunction(is, d)
	d.runAt(d.best())
	return d
}

// product is the vital product data, or nil.
func product(f *listedfile.File) []byte {
	if f.VPD == nil {
		return nil
	}
	var fields []configspace.Field
	for _, v := range f.VPD.Fields {
		fields = append(fields, configspace.Field(v))
	}
	return configspace.VPD(f.VPD.Name, append(fields, configspace.Field{Key: "SN", Value: f.Unit.SerialNumber}))
}

// Identify has the device be another one of its kind. What is empty stays, and the serial number of PCI Express does. Only a
// device that no machine has can be another.
func (d *Device) Identify(serialNumber, partNumber string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	f, err := d.file.With(serialNumber, partNumber)
	switch {
	case err != nil:
		return err
	case f.Unit == d.file.Unit && f.PartNumber() == d.file.PartNumber():
		return nil
	case d.attached:
		return pcitext.ErrAttached
	}
	d.file.Unit, d.file.VPD, d.is.VPD = f.Unit, f.VPD, product(&f) // and no more, as the rest is read without the lock
	d.Describe(d.is)
	return nil
}

func (d *Device) best() pcitext.Link { return pcitext.Link(d.file.PCI.Link) }

func (d *Device) runAt(l pcitext.Link) { d.Function.SetLink(int(l.Speed), l.Width) }

func (d *Device) link() pcitext.Link {
	speed, width := d.Link()
	return pcitext.Link{Speed: pcitext.Speed(speed), Width: width}
}

// OnAttach implements [vfiouser.Device].
func (d *Device) OnAttach(*vfiouser.Host) {
	d.setAttached(true)
	d.PowerCycle() // as the device may have become another one until then
}

// OnDetach implements [vfiouser.Device].
func (d *Device) OnDetach() { d.setAttached(false) }

func (d *Device) setAttached(attached bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.attached = attached
}

// Quiesce implements [vfiouser.Migrator]. There is no work to finish.
func (*Device) Quiesce() {}

// Resume implements [vfiouser.Migrator].
func (*Device) Resume() {}

// SetLink has the link run slower or narrower than its file has it. A zero is as there.
func (d *Device) SetLink(l pcitext.Link) error {
	l, err := d.best().Fault(l)
	if err != nil {
		return err
	}
	d.runAt(l.Or(d.best()))
	return nil
}

// Status is how a device is, as seen from outside.
type Status struct {
	Name     string
	Unit     listedfile.Unit
	Attached bool         // a machine has it
	Link     pcitext.Link // as it runs

	// The faults that are in force.
	OffBus   bool
	Degraded pcitext.Link // with a zero for what is as the file has it
}

// Status tells how the device is.
func (d *Device) Status() Status {
	d.mu.Lock()
	defer d.mu.Unlock()
	link := d.link()
	slower, _ := d.best().Fault(link) // which it is not, as it was set or loaded
	return Status{Name: d.file.Name, Unit: d.file.Unit, Attached: d.attached, Link: link, OffBus: d.Off(), Degraded: slower}
}

// stateVersion changes with the form of what is saved, to which TestSavedForm holds it, and with its meaning, which no test sees.
const stateVersion = 2

type saved struct {
	Device string
}

// name is all that tells the device from others of its kind, as a machine that goes on with a state is to find the same.
func (d *Device) name() string {
	unit := d.file.Unit
	return strings.Join([]string{d.file.Name, unit.SerialNumber, d.file.PartNumber(), unit.PCISerialNumber.String()}, " ")
}

// Lock implements [vfiouser.Migrator].
func (d *Device) Lock() { d.mu.Lock() }

// Unlock implements [vfiouser.Migrator].
func (d *Device) Unlock() { d.mu.Unlock() }

// Save implements [vfiouser.Migrator]. The device has nothing of its own but who it is.
func (d *Device) Save() ([]byte, error) { return state.Encode(saved{d.name()}) }

// Load implements [vfiouser.Migrator].
func (d *Device) Load(b []byte) error {
	var s saved
	if err := state.Decode(b, &s); err != nil {
		return err
	}
	if name := d.name(); s.Device != name {
		return fmt.Errorf("%w: it is of %q, and this is %q", state.Err, s.Device, name)
	}
	return nil
}

// StateVersion implements [vfiouser.Migrator].
func (*Device) StateVersion() uint32 { return stateVersion }

// StateSize implements [vfiouser.Migrator].
func (*Device) StateSize() uint64 { return 1 << 10 }
