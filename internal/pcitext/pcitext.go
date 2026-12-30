// SPDX-License-Identifier: Apache-2.0

// Package pcitext has what says which PCI device one is, and how its link runs, as the files, the options and the operator API of
// every kind of device write it.
package pcitext

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

var (
	idForm      = regexp.MustCompile(`^([0-9a-f]{4}):([0-9a-f]{4})$`)
	byteForm    = regexp.MustCompile(`^[0-9a-f]{2}$`)
	addressForm = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2})*$`)
	keyForm     = regexp.MustCompile(`^[A-Z][A-Z0-9]$`)
)

// ID is a vendor with a number of its own: a device's, or a board's.
type ID struct{ Vendor, Device uint16 }

// UnmarshalYAML reads it from a file.
func (i *ID) UnmarshalYAML(n *yaml.Node) error {
	m := idForm.FindStringSubmatch(n.Value)
	if m == nil {
		return fmt.Errorf("line %d: %q is not a vendor and a number in small letters, such as 15b3:1021", n.Line, n.Value)
	}
	part := func(i int) uint16 { p, _ := strconv.ParseUint(m[i], 16, 16); return uint16(p) }
	*i = ID{part(1), part(2)}
	return nil
}

// Revision is that of a chip.
type Revision uint8

// UnmarshalYAML reads it from a file.
func (r *Revision) UnmarshalYAML(n *yaml.Node) error {
	if !byteForm.MatchString(n.Value) {
		return fmt.Errorf("line %d: %q is not two hexadecimal digits in small letters, such as 00", n.Line, n.Value)
	}
	v, err := strconv.ParseUint(n.Value, 16, 8)
	*r = Revision(v)
	return err
}

// Speed is a generation of PCI Express, which is written as its transfer rate.
type Speed int

var speeds = []string{"", "2.5GT/s", "5GT/s", "8GT/s", "16GT/s", "32GT/s", "64GT/s"}

// Fastest is the last of them.
const Fastest Speed = 6

// Speeds are all of them as they are written, the slowest first.
func Speeds() []string { return slices.Clone(speeds[1:]) }

// ParseSpeed is the speed that is written so, or 0.
func ParseSpeed(s string) Speed { return Speed(max(slices.Index(speeds, s), 0)) }

func (s Speed) String() string { return speeds[s] }

// UnmarshalYAML reads it from a file.
func (s *Speed) UnmarshalYAML(n *yaml.Node) error {
	if *s = ParseSpeed(n.Value); *s == 0 {
		return fmt.Errorf("line %d: %q is none of %s", n.Line, n.Value, strings.Join(speeds[1:], ", "))
	}
	return nil
}

// Link is how fast and how wide a link of PCI Express is.
type Link struct {
	Width int
	Speed Speed
}

// HasWidth tells whether links are so wide.
func HasWidth(lanes int) bool { return slices.Contains([]int{1, 2, 4, 8, 16}, lanes) }

// Or is the link with that of another where it says nothing.
func (l Link) Or(other Link) Link {
	return Link{cmp.Or(l.Width, other.Width), cmp.Or(l.Speed, other.Speed)}
}

// What keeps a device from being another one.
var (
	ErrAttached = errors.New("a machine has the device")
	ErrNoPlace  = errors.New("the device has no place for that")
)

// ErrFault is a fault that a device cannot have.
var ErrFault = errors.New("no such fault")

// Fault is what is asked of a link that runs so at best, with a zero for what is the best already.
func (l Link) Fault(asked Link) (Link, error) {
	if asked.Width != 0 && !HasWidth(asked.Width) {
		return Link{}, fmt.Errorf("%w: a link of %d lanes", ErrFault, asked.Width)
	}
	if asked.Speed < 0 || asked.Speed > l.Speed || asked.Width > l.Width {
		return Link{}, fmt.Errorf("%w: the link has %s and %d lanes at most", ErrFault, l.Speed, l.Width)
	}
	if asked.Speed == l.Speed {
		asked.Speed = 0
	}
	if asked.Width == l.Width {
		asked.Width = 0
	}
	return asked, nil
}

// GUID is a number that is one thing's alone, of eight bytes. It is a value of options too.
type GUID uint64

// Set takes the GUID as it is written.
func (g *GUID) Set(s string) error {
	v, err := Address(s, 8, "eight bytes in small letters, such as 02:00:00:03:00:00:00:0a")
	*g = GUID(v)
	return err
}

func (g *GUID) String() string { return Written(uint64(*g), 8) }

// Type is what the help calls it.
func (*GUID) Type() string { return "guid" }

// UnmarshalYAML reads it from a file.
func (g *GUID) UnmarshalYAML(n *yaml.Node) error { return At(n, g.Set(n.Value)) }

// At has an error say the line of a file that it is of.
func At(n *yaml.Node, err error) error {
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	return nil
}

// Written is an address as Address reads it, and nothing for none.
func Written(v uint64, size int) string {
	if v == 0 {
		return ""
	}
	b := binary.BigEndian.AppendUint64(nil, v)
	return strings.ReplaceAll(fmt.Sprintf("% x", b[8-size:]), " ", ":")
}

// Address reads one of so many bytes, of which want says how they are written. All zeros stand for none here.
func Address(s string, size int, want string) (uint64, error) {
	if !addressForm.MatchString(s) || len(s) != 3*size-1 {
		return 0, fmt.Errorf("%q is not %s", s, want)
	}
	v, err := strconv.ParseUint(strings.ReplaceAll(s, ":", ""), 16, 64)
	if err == nil && v == 0 {
		err = fmt.Errorf("%q is nobody's: it is all zeros", s)
	}
	return v, err
}

// MaxField is the longest value of a field of the vital product data.
const MaxField = 255

// FieldHead is what stands before each value there: its key, and its length in a byte.
const FieldHead = 3

// Mistakes are all that is wrong with a file. Each names its place as yamlfile does.
type Mistakes []error

// Need adds a mistake, unless all is well.
func (m *Mistakes) Need(ok bool, format string, args ...any) {
	if !ok {
		*m = append(*m, fmt.Errorf(format, args...))
	}
}

// Text wants one that every tool can print.
func (m *Mistakes) Text(at, s string, most int) {
	plain := strings.IndexFunc(s, func(r rune) bool { return r < ' ' || r > '~' }) < 0
	m.Need(s != "" && len(s) <= most && plain, "%s: wants 1 to %d plain characters", at, most)
}

// Field wants a field of the vital product data, whose place is given.
func (m *Mistakes) Field(at, key, value string) {
	m.Need(keyForm.MatchString(key), "%s/key: a key is two capitals or digits", at)
	m.Text(at+"/value", value, MaxField)
}

// Fields wants them to have room together, with their heads.
func (m *Mistakes) Fields(at string, total int) {
	m.Need(total < 16<<10, "%s: too much for its place", at)
}
