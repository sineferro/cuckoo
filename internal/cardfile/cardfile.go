// SPDX-License-Identifier: Apache-2.0

// Package cardfile reads the description of a card: which family it is of, and all that tells it from another of that family.
package cardfile

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/yamlfile"
)

// The head of every card file.
const (
	apiVersion = "cuckoo/v0"
	kind       = "Card"
)

const maxBytes = 1 << 20 // of a card file

// Card is a card.
type Card struct {
	// The version of this format: `cuckoo/v0`.
	APIVersion string `yaml:"apiVersion"`
	// What the file describes: `Card`.
	Kind string `yaml:"kind"`
	// `connectx-7` or `connectx-8`: the chip's number, the major version of its firmware, its fastest link.
	Family string `yaml:"family"`
	// The name of the card, as tools print it.
	Name string `yaml:"name"`
	// The product name in the vital product data, as tools print it.
	Description string `yaml:"description"`
	// The board's part number, PN in the vital product data.
	PartNumber string `yaml:"partNumber"`
	// The board's revision, EC in the vital product data. That of its chip is `pci.revision`.
	BoardRevision string `yaml:"boardRevision"`
	// More fields of the vital product data. It may be left out.
	VPD      []Field `yaml:"vpd"`
	PCI      PCI     `yaml:"pci"`
	Firmware struct {
		// The version, such as 28.99.1000, starting with the family's major version.
		Version version `yaml:"version"`
		// The date of the firmware, such as 2026-01-31.
		Built date `yaml:"built"`
		// The board's configuration, up to 16 characters: images for another are refused by the tools.
		PSID string `yaml:"psid"`
	} `yaml:"firmware"`
	Port  Port `yaml:"port"`
	SRIOV struct {
		// The default of the setting SRIOV_EN. All of `sriov` may be left out: the card can then have no virtual functions.
		Enabled bool `yaml:"enabled"`
		// The default of the setting NUM_OF_VFS.
		VFs int `yaml:"defaultVfs"`
		// What NUM_OF_VFS can be raised to, up to 127.
		MaxVFs int `yaml:"maxVfs"`
	} `yaml:"sriov"`
	Unit Unit `yaml:"unit"`
}

// Field is a field of the vital product data.
type Field struct {
	// The field's name: two capitals or digits, the first a capital.
	Key string `yaml:"key"`
	// Its text.
	Value string `yaml:"value"`
}

// PCI is what the bus sees.
type PCI struct {
	// The vendor and the device of the physical function, as `"15b3:1021"`: hexadecimal in small letters.
	ID id `yaml:"id"`
	// The same of the virtual functions. The vendor is that of the physical one.
	VFID id `yaml:"vfId"`
	// The vendor and the number of the board, in the same form.
	Subsystem id `yaml:"subsystem"`
	// The revision of the physical function, as `"00"`: two hexadecimal digits. It may be left out, and is `"00"` then.
	Revision revision `yaml:"revision"`
	MaxLink  struct {
		// The lanes of the link at best.
		Width int `yaml:"width"`
		// The transfer rate of the link at best: `2.5GT/s`, `5GT/s`, `8GT/s`, `16GT/s`, `32GT/s` or `64GT/s`.
		Speed Speed `yaml:"speed"`
	} `yaml:"maxLink"`
}

// Port is the card's port.
type Port struct {
	// `ethernet` or `infiniband`, unless a setting says otherwise. An InfiniBand port has no virtual functions.
	Type string `yaml:"type"`
	// What the port says that it runs at, such as `400Gb/s`.
	Speed PortSpeed `yaml:"speed"`
	// Over how many lanes, such as 4.
	Lanes int `yaml:"lanes"`
}

// Unit is what tells a card from the others of its kind. Each may be left out of the file and given by an option.
type Unit struct {
	// The board's serial number, SN in the vital product data. `--serial-number` wins over it.
	SerialNumber string `yaml:"serialNumber"`
	// The port's address: six bytes with colons, in quotes if YAML would take them for a number. `--mac` wins over it.
	MAC MAC `yaml:"mac"`
	// The port's GUID: eight bytes with colons, in quotes if YAML would take them for a number. `--guid` wins over it.
	GUID GUID `yaml:"guid"`
}

// Family is what the cards of a generation have in common.
type Family struct {
	Hardware uint16 // the chip, as its registers name it
	Firmware uint16 // the major version of all of its firmware
	MaxSpeed Speed
}

var families = map[string]Family{
	"connectx-7": {Hardware: 0x218, Firmware: 28, MaxSpeed: 5},
	"connectx-8": {Hardware: 0x21e, Firmware: 40, MaxSpeed: 6},
}

// The types of a port.
const (
	Ethernet   = "ethernet"
	InfiniBand = "infiniband"
)

var (
	versionForm   = regexp.MustCompile(`^(\d{1,3})\.(\d{1,2})\.(\d{1,4})$`)
	idForm        = regexp.MustCompile(`^([0-9a-f]{4}):([0-9a-f]{4})$`)
	byteForm      = regexp.MustCompile(`^[0-9a-f]{2}$`)
	portSpeedForm = regexp.MustCompile(`^([1-9]\d{0,3})Gb/s$`)
	addressForm   = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2})*$`)
	keyForm       = regexp.MustCompile(`^[A-Z][A-Z0-9]$`)
)

type version struct{ image.Version }

func (v *version) UnmarshalYAML(n *yaml.Node) error {
	m := versionForm.FindStringSubmatch(n.Value)
	if m == nil {
		return fmt.Errorf("line %d: %q is no version such as 28.99.1000", n.Line, n.Value)
	}
	part := func(i int) uint16 { p, _ := strconv.ParseUint(m[i], 10, 16); return uint16(p) }
	v.Version = image.Version{Major: part(1), Minor: part(2), Sub: part(3)}
	return nil
}

type date struct{ time.Time }

func (d *date) UnmarshalYAML(n *yaml.Node) (err error) {
	if d.Time, err = time.Parse(time.DateOnly, n.Value); err != nil {
		return fmt.Errorf("line %d: %q is no date such as 2026-01-31", n.Line, n.Value)
	}
	return nil
}

type id struct{ Vendor, Device uint16 }

func (i *id) UnmarshalYAML(n *yaml.Node) error {
	m := idForm.FindStringSubmatch(n.Value)
	if m == nil {
		return fmt.Errorf("line %d: %q is not a vendor and a number in small letters, such as 15b3:1021", n.Line, n.Value)
	}
	part := func(i int) uint16 { p, _ := strconv.ParseUint(m[i], 16, 16); return uint16(p) }
	*i = id{part(1), part(2)}
	return nil
}

type revision uint8

func (r *revision) UnmarshalYAML(n *yaml.Node) error {
	if !byteForm.MatchString(n.Value) {
		return fmt.Errorf("line %d: %q is not two hexadecimal digits in small letters, such as 00", n.Line, n.Value)
	}
	v, err := strconv.ParseUint(n.Value, 16, 8)
	*r = revision(v)
	return err
}

// Speed is a generation of PCI Express, which is written as its transfer rate.
type Speed int

var speeds = []string{"", "2.5GT/s", "5GT/s", "8GT/s", "16GT/s", "32GT/s", "64GT/s"}

// Speeds are all of them as they are written, the slowest first.
func Speeds() []string { return slices.Clone(speeds[1:]) }

// ParseSpeed is the speed that is written so, or 0.
func ParseSpeed(s string) Speed { return Speed(max(slices.Index(speeds, s), 0)) }

func (s Speed) String() string { return speeds[s] }

// UnmarshalYAML reads it from the file.
func (s *Speed) UnmarshalYAML(n *yaml.Node) error {
	if *s = ParseSpeed(n.Value); *s == 0 {
		return fmt.Errorf("line %d: %q is none of %s", n.Line, n.Value, strings.Join(speeds[1:], ", "))
	}
	return nil
}

// PortSpeed is that of a port, in Gbit/s.
type PortSpeed int

// UnmarshalYAML reads it from the file.
func (s *PortSpeed) UnmarshalYAML(n *yaml.Node) error {
	m := portSpeedForm.FindStringSubmatch(n.Value)
	if m == nil {
		return fmt.Errorf("line %d: %q is no speed of a port, such as 400Gb/s", n.Line, n.Value)
	}
	v, err := strconv.Atoi(m[1])
	*s = PortSpeed(v)
	return err
}

// MAC is an address of Ethernet. It and GUID are values of options too.
type MAC uint64

// Set takes the address as it is written.
func (m *MAC) Set(s string) error {
	v, err := address(s, 6, "six bytes in small letters, such as 02:00:00:00:00:0a")
	*m = MAC(v)
	return err
}

func (m *MAC) String() string { return written(uint64(*m), 6) }

// Type is what the help calls it.
func (*MAC) Type() string { return "address" }

// UnmarshalYAML reads it from the file.
func (m *MAC) UnmarshalYAML(n *yaml.Node) error { return at(n, m.Set(n.Value)) }

// GUID is the fixed name of a port.
type GUID uint64

// Set takes the GUID as it is written.
func (g *GUID) Set(s string) error {
	v, err := address(s, 8, "eight bytes in small letters, such as 02:00:00:03:00:00:00:0a")
	*g = GUID(v)
	return err
}

func (g *GUID) String() string { return written(uint64(*g), 8) }

// Type is what the help calls it.
func (*GUID) Type() string { return "guid" }

// UnmarshalYAML reads it from the file.
func (g *GUID) UnmarshalYAML(n *yaml.Node) error { return at(n, g.Set(n.Value)) }

func at(n *yaml.Node, err error) error {
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	return nil
}

// written is an address as address reads it, and nothing for none.
func written(v uint64, size int) string {
	if v == 0 {
		return ""
	}
	b := binary.BigEndian.AppendUint64(nil, v)
	return strings.ReplaceAll(fmt.Sprintf("% x", b[8-size:]), " ", ":")
}

// address reads one of so many bytes, of which want says how they are written. All zeros stand for none here.
func address(s string, size int, want string) (uint64, error) {
	if !addressForm.MatchString(s) || len(s) != 3*size-1 {
		return 0, fmt.Errorf("%q is not %s", s, want)
	}
	v, err := strconv.ParseUint(strings.ReplaceAll(s, ":", ""), 16, 64)
	if err == nil && v == 0 {
		err = fmt.Errorf("%q is nobody's: it is all zeros", s)
	}
	return v, err
}

// Read reads a card file, and tells all that is wrong with it. What the unit given has wins over the file's.
func Read(path string, unit Unit) (Card, Family, error) {
	file, err := os.Open(path)
	if err != nil {
		return Card{}, Family{}, err
	}
	defer file.Close()
	c, f, errs := parse(file, unit)
	for i, err := range errs {
		errs[i] = yamlfile.At(path, err)
	}
	return c, f, errors.Join(errs...)
}

func parse(r io.Reader, unit Unit) (c Card, f Family, errs []error) {
	if err := yamlfile.Read(r, maxBytes, yamlfile.Head{Version: apiVersion, Kind: kind}, nil, &c); err != nil {
		return c, f, []error{err}
	}
	c.Unit = Unit{
		SerialNumber: cmp.Or(unit.SerialNumber, c.Unit.SerialNumber),
		MAC:          cmp.Or(unit.MAC, c.Unit.MAC),
		GUID:         cmp.Or(unit.GUID, c.Unit.GUID),
	}
	f, known := families[c.Family]
	if !known {
		all := strings.Join(slices.Sorted(maps.Keys(families)), " or ")
		return c, f, []error{fmt.Errorf("/family: wants %s, and not %q", all, c.Family)}
	}
	return c, f, c.check(f)
}

// check names a place as yamlfile does.
func (c *Card) check(f Family) (errs []error) {
	need := func(ok bool, format string, args ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf(format, args...))
		}
	}
	text := func(name, s string, most int) {
		plain := strings.IndexFunc(s, func(r rune) bool { return r < ' ' || r > '~' }) < 0
		need(s != "" && len(s) <= most && plain, "%s: wants 1 to %d plain characters", name, most)
	}
	const field = 255
	text("/name", c.Name, 64)
	text("/description", c.Description, 255)
	text("/partNumber", c.PartNumber, field)
	text("/boardRevision", c.BoardRevision, field)
	text("/firmware/psid", c.Firmware.PSID, 16)
	total := 0
	for i, v := range c.VPD {
		need(keyForm.MatchString(v.Key), "/vpd/%d/key: a key is two capitals or digits", i)
		text(fmt.Sprintf("/vpd/%d/value", i), v.Value, field)
		total += len(v.Value)
	}
	need(total < 16<<10, "/vpd: too much for its place")
	need(c.PCI.ID.Vendor != 0 && c.PCI.ID.Device != 0, "/pci/id: wants a vendor and a device")
	need(c.PCI.Subsystem != id{}, "/pci/subsystem: wants a vendor and a number")
	link := c.PCI.MaxLink
	need(link.Speed >= 1 && link.Speed <= f.MaxSpeed, "/pci/maxLink/speed: wants one, up to %s", f.MaxSpeed)
	switch link.Width {
	case 1, 2, 4, 8, 16:
	default:
		need(false, "/pci/maxLink/width: wants 1, 2, 4, 8 or 16")
	}
	need(c.Firmware.Version.Major == f.Firmware, "/firmware/version: this family has %d", f.Firmware)
	need(!c.Firmware.Built.IsZero(), "/firmware/built: wants a date")
	need(c.Port.Type == Ethernet || c.Port.Type == InfiniBand, "/port/type: wants %s or %s", Ethernet, InfiniBand)
	need(hca.KnownSpeed(int(c.Port.Speed), c.Port.Lanes), "/port: no port has %dGb/s over %d lanes", c.Port.Speed, c.Port.Lanes)
	s := c.SRIOV
	need(s.VFs >= 0 && s.VFs <= s.MaxVFs && s.MaxVFs <= 127, "/sriov: wants defaultVfs up to maxVfs, and that up to 127")
	need(!s.Enabled || s.VFs > 0, "/sriov: enabled without defaultVfs")
	need(s.MaxVFs == 0 || c.PCI.VFID.Device != 0 && c.PCI.VFID.Vendor == c.PCI.ID.Vendor,
		"/pci/vfId: wants a device of the vendor of /pci/id")
	const nowhere = "%s: not in the file, and no %s is given"
	if u := c.Unit; u.SerialNumber == "" {
		need(false, nowhere, "/unit/serialNumber", "--serial-number")
	} else {
		text("/unit/serialNumber", u.SerialNumber, field)
	}
	need(c.Unit.MAC != 0, nowhere, "/unit/mac", "--mac")
	need(c.Unit.MAC>>40&1 == 0, "/unit/mac: a multicast address")
	need(c.Unit.GUID != 0, nowhere, "/unit/guid", "--guid")
	return errs
}
