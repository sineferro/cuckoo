// SPDX-License-Identifier: Apache-2.0

// Package listed is a device that a machine lists and that does nothing, whatever it says that it is. It has the identity, the
// link and the ranges of memory of its file, and fails as any device on the bus may.
package listed

import (
	"fmt"
	"strings"
	"sync"

	"github.com/sineferro/cuckoo/internal/listedfile"
	"github.com/sineferro/cuckoo/internal/pci"
	"github.com/sineferro/cuckoo/internal/pcitext"
	"github.com/sineferro/cuckoo/internal/state"
	"github.com/sineferro/cuckoo/internal/vfiouser"
)

// Device is one with a single function.
type Device struct {
	file listedfile.File
	is   pci.Function

	mu       sync.Mutex // of what is below: the machine and the operator come at any time
	space    *pci.Space
	attached bool
	off      bool         // the bus
	slower   pcitext.Link // than the file has it, with a zero for what is not
}

// New makes a device.
func New(f listedfile.File) *Device {
	is := pci.Function{
		Vendor: f.PCI.ID.Vendor, Device: f.PCI.ID.Device,
		SubsystemVendor: f.PCI.Subsystem.Vendor, Subsystem: f.PCI.Subsystem.Device,
		Revision: uint8(f.PCI.Revision), Class: uint32(f.PCI.Class), BARs: make([]pci.BAR, 6),
		Speed: int(f.PCI.MaxLink.Speed), Width: f.PCI.MaxLink.Width, Serial: uint64(f.Unit.PCISerialNumber),
	}
	for _, m := range f.PCI.Memory {
		is.BARs[m.BAR] = pci.BAR{Size: uint64(m.Size), Wide: m.Bits == 64, Prefetchable: m.Prefetchable}
	}
	is.VPD = product(&f)
	d := &Device{file: f, is: is}
	d.start()
	return d
}

// product is the vital product data, or nil.
func product(f *listedfile.File) []byte {
	if f.VPD == nil {
		return nil
	}
	var fields []pci.Field
	for _, v := range f.VPD.Fields {
		fields = append(fields, pci.Field(v))
	}
	return pci.VPD(f.VPD.Name, append(fields, pci.Field{Key: "SN", Value: f.Unit.SerialNumber}))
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
	return nil
}

// start gives the device its registers as they are with new power.
func (d *Device) start() {
	d.space = pci.New(d.is)
	d.showLink()
}

func (d *Device) best() pcitext.Link { return pcitext.Link(d.file.PCI.Link) }

func (d *Device) showLink() {
	l := d.slower.Or(d.best())
	d.space.SetLink(int(l.Speed), l.Width)
}

// Regions implements [vfiouser.Device].
func (d *Device) Regions() (r [vfiouser.RegionCount]uint64) {
	for i, b := range d.is.BARs {
		r[i] = b.Size
	}
	r[vfiouser.RegionConfig] = pci.Size
	return r
}

// Vectors implements [vfiouser.Device].
func (*Device) Vectors() uint32 { return 0 }

// Read implements [vfiouser.Device]. Memory reads as zeros, which a device that is off the bus does not give.
func (d *Device) Read(region uint32, offset uint64, p []byte) {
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
	}
}

// Write implements [vfiouser.Device].
func (d *Device) Write(region uint32, offset uint64, p []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if region == vfiouser.RegionConfig && d.space.Write(offset, p) {
		d.reset()
	}
}

// Reset implements [vfiouser.Device].
func (d *Device) Reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reset()
}

func (d *Device) reset() {
	before := d.space
	d.start()
	d.space.KeepErrors(before)
}

// Attach implements [vfiouser.Device]. The device has its power of the machine.
func (d *Device) Attach(*vfiouser.Host) {
	d.setAttached(true)
	d.PowerCycle()
}

// Detach implements [vfiouser.Device].
func (d *Device) Detach() { d.setAttached(false) }

func (d *Device) setAttached(attached bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.attached = attached
}

// Quiesce implements [vfiouser.Device]. There is no work to finish.
func (*Device) Quiesce() {}

// Resume implements [vfiouser.Device].
func (*Device) Resume() {}

// PowerCycle takes the device's power and gives it back.
func (d *Device) PowerCycle() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.off = false
	d.start()
}

// FallOff takes the device off the bus until its next power cycle.
func (d *Device) FallOff() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.off = true
}

// SetLink has the link run slower or narrower than its file has it. A zero is as there.
func (d *Device) SetLink(l pcitext.Link) error {
	l, err := d.best().Fault(l)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.slower = l
	d.showLink()
	return nil
}

// RaiseError has the device report an error of PCI Express.
func (d *Device) RaiseError(name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.space.Raise(name)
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
	return Status{Name: d.file.Name, Unit: d.file.Unit, Attached: d.attached, Link: d.slower.Or(d.best()), OffBus: d.off,
		Degraded: d.slower}
}

// stateVersion changes with the form of what is saved, to which TestSavedForm holds it, and with its meaning, which no test sees,
// as where a capability moves in the configuration space.
const stateVersion = 1

type saved struct {
	Device string
	Space  [pci.Size]byte
	Off    bool
	Slower pcitext.Link
}

// name is all that tells the device from others of its kind, as a machine that goes on with a state is to find the same.
func (d *Device) name() string {
	unit := d.file.Unit
	return strings.Join([]string{d.file.Name, unit.SerialNumber, d.file.PartNumber(), unit.PCISerialNumber.String()}, " ")
}

// Save implements [vfiouser.Device].
func (d *Device) Save() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return state.Encode(stateVersion, saved{d.name(), d.space.Bytes, d.off, d.slower})
}

// Load implements [vfiouser.Device].
func (d *Device) Load(b []byte) error {
	var s saved
	if err := state.Decode(b, stateVersion, &s); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if name := d.name(); s.Device != name {
		return fmt.Errorf("%w: it is of %q, and this is %q", state.Err, s.Device, name)
	}
	slower, err := d.best().Fault(s.Slower)
	if err != nil {
		return fmt.Errorf("%w: %w", state.Err, err)
	}
	d.space.Bytes, d.off, d.slower = s.Space, s.Off, slower
	return nil
}

// StateSize implements [vfiouser.Device]. It is the space, and little more.
func (*Device) StateSize() uint64 { return 2 * pci.Size }
