// SPDX-License-Identifier: Apache-2.0

// Package listedfile reads the description of a device that a machine lists and that does nothing.
package listedfile

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"regexp"
	"slices"
	"strconv"

	"github.com/sineferro/libhootl/files/yamlfile"
	"go.yaml.in/yaml/v3"

	"github.com/sineferro/cuckoo/internal/pcitext"
)

const apiVersion = "cuckoo/v0"

// Kind is what the file of such a device says that it describes.
const Kind = "ListedDevice"

const maxBytes = 1 << 20 // of a file

// File describes a device.
type File struct {
	// The version of this format: `cuckoo/v0`.
	APIVersion string `yaml:"apiVersion"`
	// What the file describes: `ListedDevice`.
	Kind string `yaml:"kind"`
	// The name of the device, for the status and the log. The machine does not see it.
	Name string `yaml:"name"`
	PCI  struct {
		// The vendor and the device, as `"10de:2330"`: hexadecimal in small letters. Tools and drivers go by them.
		ID id `yaml:"id"`
		// What the device is for the bus, as `"030200"` for a 3D controller: the base class, the subclass and the programming
		// interface.
		Class class `yaml:"class"`
		// The vendor and the number of the board, in the form of `pci.id`. It may be left out, and is `"0000:0000"` then.
		Subsystem id `yaml:"subsystem"`
		// The revision, as `"00"`: two hexadecimal digits. It may be left out, and is `"00"` then.
		Revision revision `yaml:"revision"`
		MaxLink  struct {
			// The most lanes that the device can have: 1, 2, 4, 8 or 16.
			Width int `yaml:"width"`
			// The highest transfer rate that it can have: `2.5GT/s`, `5GT/s`, `8GT/s`, `16GT/s`, `32GT/s` or `64GT/s`.
			Speed speed `yaml:"speed"`
		} `yaml:"maxLink"`
		Link struct {
			// The lanes that the link has when nothing is broken, as in a slot that has fewer. Left out, it is
			// `pci.maxLink.width`.
			Width int `yaml:"width"`
			// The transfer rate that it has then. Left out, it is `pci.maxLink.speed`.
			Speed speed `yaml:"speed"`
		} `yaml:"link"`
		// The ranges of memory that the device asks for, if any. Nothing is behind them: a read gives zeros, and a write is lost.
		Memory []Memory `yaml:"memory"`
	} `yaml:"pci"`
	// The vital product data. All of it may be left out: the device then has none.
	VPD *struct {
		// The name of the product.
		Name string `yaml:"name"`
		// Its fields, but for SN, which is `unit.serialNumber`.
		Fields []Field `yaml:"fields"`
	} `yaml:"vpd"`
	Unit Unit `yaml:"unit"`
}

// Memory is a range of memory.
type Memory struct {
	// Which base address register it is of, 0 to 5. One of 64 bits takes the next register too.
	BAR int `yaml:"bar"`
	// Its size, a power of two from `4KiB` to `1TiB`. One over `2GiB` has 64 bits and is prefetchable, or no bridge has room.
	Size size `yaml:"size"`
	// The width of its address, 32 or 64.
	Bits int `yaml:"bits"`
	// Whether it says that it can be read ahead. It may be left out, and is false then.
	Prefetchable bool `yaml:"prefetchable"`
}

// Field is a field of the vital product data.
type Field struct {
	// The field's name: two capitals or digits, the first a capital.
	Key string `yaml:"key"`
	// Its text.
	Value string `yaml:"value"`
}

// Unit is what tells a device from the others of its kind.
type Unit struct {
	// The board's serial number, SN in the vital product data where there is any. `--serial-number` wins over it, and has to be
	// given where the file has none.
	SerialNumber string `yaml:"serialNumber"`
	// The serial number of PCI Express, eight bytes with colons. `--pci-serial-number` wins over it. A device without
	// one has none.
	PCISerialNumber guid `yaml:"pciSerialNumber"`
}

// What a listed device has as cards do.
type (
	id       = pcitext.ID
	revision = pcitext.Revision
	speed    = pcitext.Speed
	guid     = pcitext.GUID
)

// Sizes of a range of memory. A bridge has room above 4 GiB for prefetchable ranges alone, so a larger one of another kind would
// be nowhere.
const (
	minSize   = 4 << 10
	maxSize   = 1 << 40
	maxNarrow = 2 << 30
)

var (
	sizeForm  = regexp.MustCompile(`^([1-9]\d{0,3})(KiB|MiB|GiB|TiB)$`)
	classForm = regexp.MustCompile(`^[0-9a-f]{6}$`)
	units     = map[string]int{"KiB": 10, "MiB": 20, "GiB": 30, "TiB": 40}
)

type size uint64

func (s *size) UnmarshalYAML(n *yaml.Node) error {
	m := sizeForm.FindStringSubmatch(n.Value)
	if m == nil {
		return fmt.Errorf("line %d: %q is no size such as 16MiB or 64GiB", n.Line, n.Value)
	}
	v, err := strconv.ParseUint(m[1], 10, 16)
	*s = size(v << units[m[2]])
	return err
}

type class uint32

func (c *class) UnmarshalYAML(n *yaml.Node) error {
	if !classForm.MatchString(n.Value) {
		return fmt.Errorf("line %d: %q is not six hexadecimal digits in small letters, such as 030200", n.Line, n.Value)
	}
	v, err := strconv.ParseUint(n.Value, 16, 32)
	*c = class(v)
	return err
}

// From reads a file, and tells all that is wrong with it by its path. What the unit given has wins over the file's.
func From(file io.Reader, path string, unit Unit) (File, error) {
	var f File
	if err := yamlfile.Read(file, maxBytes, yamlfile.Head{Version: apiVersion, Kind: Kind}, nil, &f); err != nil {
		return f, yamlfile.At(path, err)
	}
	f.Unit.SerialNumber = cmp.Or(unit.SerialNumber, f.Unit.SerialNumber)
	f.Unit.PCISerialNumber = cmp.Or(unit.PCISerialNumber, f.Unit.PCISerialNumber)
	f.PCI.Link.Width = cmp.Or(f.PCI.Link.Width, f.PCI.MaxLink.Width)
	f.PCI.Link.Speed = cmp.Or(f.PCI.Link.Speed, f.PCI.MaxLink.Speed)
	errs := f.check()
	for i, err := range errs {
		errs[i] = yamlfile.At(path, err)
	}
	return f, errors.Join(errs...)
}

const partNumber = "PN" // among the fields of the vital product data

// PartNumber is the one in the vital product data, or nothing.
func (f *File) PartNumber() string {
	if f.VPD != nil {
		if i := slices.IndexFunc(f.VPD.Fields, isPartNumber); i >= 0 {
			return f.VPD.Fields[i].Value
		}
	}
	return ""
}

func isPartNumber(v Field) bool { return v.Key == partNumber }

// With is the device with another serial number and part number. What is empty stays. It is held to what holds for a file.
func (f File) With(serialNumber, part string) (File, error) {
	f.Unit.SerialNumber = cmp.Or(serialNumber, f.Unit.SerialNumber)
	if part != "" {
		if f.VPD == nil {
			return f, fmt.Errorf("%w: without vital product data it has no part number", pcitext.ErrNoPlace)
		}
		vpd := *f.VPD
		vpd.Fields = slices.Clone(vpd.Fields)
		if i := slices.IndexFunc(vpd.Fields, isPartNumber); i >= 0 {
			vpd.Fields[i].Value = part
		} else {
			vpd.Fields = slices.Insert(vpd.Fields, 0, Field{partNumber, part})
		}
		f.VPD = &vpd
	}
	return f, errors.Join(f.check()...)
}

// check names a place as yamlfile does.
func (f *File) check() (errs pcitext.Mistakes) {
	need := errs.Need
	errs.Text("/name", f.Name, 64)
	p := f.PCI
	need(p.ID.Vendor != 0 && p.ID.Device != 0, "/pci/id: wants a vendor and a device")
	need(p.ID.Vendor != 0xffff, "/pci/id: ffff is the vendor of a device that is not there")
	need(p.Class != 0, "/pci/class: wants a class")
	const bridge, transparent = 0x0604, 0x0609 // whose registers are others
	need(p.Class>>8 != bridge && p.Class>>8 != transparent, "/pci/class: a bridge to another bus is no such device")
	if pcitext.HasWidth(p.MaxLink.Width) {
		need(pcitext.HasWidth(p.Link.Width) && p.Link.Width <= p.MaxLink.Width,
			"/pci/link/width: wants 1, 2, 4, 8 or 16, up to %d", p.MaxLink.Width)
	} else {
		need(false, "/pci/maxLink/width: wants 1, 2, 4, 8 or 16")
	}
	need(p.MaxLink.Speed != 0, "/pci/maxLink/speed: wants one, up to %s", pcitext.Fastest)
	need(p.Link.Speed <= p.MaxLink.Speed || p.MaxLink.Speed == 0, "/pci/link/speed: wants one, up to %s", p.MaxLink.Speed)

	taken := map[int]bool{}
	for i, m := range p.Memory {
		m.check(fmt.Sprintf("/pci/memory/%d", i), taken, need)
	}
	if f.VPD != nil {
		errs.Text("/vpd/name", f.VPD.Name, pcitext.MaxField)
		total := 0
		for i, v := range f.VPD.Fields {
			at := fmt.Sprintf("/vpd/fields/%d", i)
			errs.Field(at, v.Key, v.Value)
			need(v.Key != "SN" && v.Key != "RV", "%s/key: %s is made here: the serial number is /unit/serialNumber", at, v.Key)
			total += pcitext.FieldHead + len(v.Value)
		}
		errs.Fields("/vpd", total)
	}
	if f.Unit.SerialNumber == "" {
		need(false, "/unit/serialNumber: not in the file, and no --serial-number is given")
	} else {
		errs.Text("/unit/serialNumber", f.Unit.SerialNumber, pcitext.MaxField)
	}
	return errs
}

const registers = 6 // for the ranges of a function

func (m *Memory) check(at string, taken map[int]bool, need func(bool, string, ...any)) {
	wide := m.Bits == 64
	need(wide || m.Bits == 32, "%s/bits: wants 32 or 64", at)
	takes := 1
	if wide {
		takes = 2
	}
	need(m.BAR >= 0 && m.BAR < registers, "%s/bar: wants 0 to %d", at, registers-1)
	need(!wide || m.BAR != registers-1, "%s/bar: one of 64 bits takes the next too, and %d is the last", at, registers-1)
	for bar := range takes {
		bar += m.BAR
		need(!taken[bar], "%s/bar: %d is taken", at, bar)
		taken[bar] = true
	}
	need(bits.OnesCount64(uint64(m.Size)) == 1 && m.Size >= minSize && m.Size <= maxSize,
		"%s/size: wants a power of two from 4KiB to 1TiB", at)
	need(m.Size <= maxNarrow || wide, "%s/size: 32 bits have room for 2GiB at most", at)
	need(m.Size <= maxNarrow || !wide || m.Prefetchable,
		"%s/size: a bridge has room for more than 2GiB only where it is prefetchable", at)
}
