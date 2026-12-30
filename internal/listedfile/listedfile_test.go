// SPDX-License-Identifier: Apache-2.0

package listedfile

import (
	"os"
	"strings"
	"testing"

	"github.com/sineferro/cuckoo/internal/pcitext"
)

func example(t testing.TB) string {
	t.Helper()
	b, err := os.ReadFile("../../examples/listed-gpu.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// with is the example with a part of it replaced.
func with(t testing.TB, old, new string) string {
	t.Helper()
	text := example(t)
	if !strings.Contains(text, old) {
		t.Fatalf("no %q in the example", old)
	}
	return strings.Replace(text, old, new, 1)
}

func parsed(text string, unit Unit) (File, error) { return From(strings.NewReader(text), "FILE", unit) }

func TestExample(t *testing.T) {
	f, err := parsed(example(t), Unit{})
	if err != nil {
		t.Fatal(err)
	}
	p := f.PCI
	if p.ID != (id{Vendor: 0x10de, Device: 0x2330}) || p.Class != 0x030200 ||
		p.Subsystem != (id{Vendor: 0x10de, Device: 0xf003}) ||
		p.Revision != 1 || pcitext.Link(p.MaxLink) != (pcitext.Link{Speed: 5, Width: 16}) || p.Link != p.MaxLink ||
		len(p.Memory) != 3 || p.Memory[1] != (Memory{1, 64 << 30, 64, true}) || p.Memory[0] != (Memory{0, 16 << 20, 32, false}) ||
		f.VPD.Name != "Simulated GPU that does nothing" || len(f.VPD.Fields) != 2 ||
		f.Unit != (Unit{"SIM0000003", 0x0200000300009101}) {
		t.Errorf("%+v", f)
	}
}

// What the files here have is a device: the example with a part of it replaced.
var fits = []struct{ name, old, new string }{
	{"a narrower link", "  memory:", "  link: {width: 8}\n  memory:"},
	{"a slower link", "  memory:", "  link: {speed: 8GT/s}\n  memory:"},
	{"no board", "  subsystem: \"10de:f003\"\n", ""},
	{"no revision", "  revision: \"01\"\n", ""},
	{"a last range", "bar: 3, size: 32MiB, bits: 64", "bar: 5, size: 4KiB, bits: 32"},
	{"the longest of 32 bits", "size: 16MiB", "size: 2GiB"},
	{"the longest", "size: 64GiB", "size: 1TiB"},
	{"a bridge to something else", `"030200"`, `"068000"`},
}

func TestWhatFits(t *testing.T) {
	for _, c := range fits {
		if _, err := parsed(with(t, c.old, c.new), Unit{}); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	alone := "apiVersion: cuckoo/v0\nkind: ListedDevice\nname: a\npci:\n  id: \"10de:2330\"\n  class: \"120000\"\n" +
		"  maxLink: {width: 1, speed: 2.5GT/s}\n"
	if f, err := parsed(alone, Unit{SerialNumber: "b"}); err != nil || f.VPD != nil || f.Unit.PCISerialNumber != 0 {
		t.Errorf("the least: %+v, %v", f, err)
	}
	f, err := parsed(with(t, "  memory:", "  link: {width: 8}\n  memory:"), Unit{SerialNumber: "b"})
	if err != nil || pcitext.Link(f.PCI.Link) != (pcitext.Link{Speed: 5, Width: 8}) || f.Unit != (Unit{"b", 0x0200000300009101}) {
		t.Errorf("%+v, %v", f, err)
	}
	if f, err := parsed(example(t), Unit{PCISerialNumber: 9}); err != nil || f.Unit != (Unit{"SIM0000003", 9}) {
		t.Errorf("%+v, %v", f.Unit, err)
	}
}

var mistakes = []struct{ old, new, want string }{
	{"kind: ListedDevice", "kind: Card", `FILE has the wrong kind: line 4: /kind: "Card", expected ListedDevice`},
	{"name: SIM-GPU\n", "", "/name: wants 1 to 64 plain characters"},
	// What a network card has.
	{"name: SIM-GPU\n", "name: a\nfamily: connectx-7\n",
		"line 6: /family: the valid keys are apiVersion, kind, name, pci, unit, vpd"},
	{"name: SIM-GPU\n", "name: a\nport: {type: ethernet}\n", "/port: the valid keys are"},
	{"  revision:", "  vfId: \"10de:0001\"\n  revision:", "/pci/vfId: the valid keys are"},
	{"  serialNumber:", "  mac: 02:00:00:00:71:01\n  serialNumber:", "/unit/mac: the valid keys are"},

	{`"10de:2330"`, `"10de:0000"`, "/pci/id: wants a vendor and a device"},
	{`"10de:2330"`, `"ffff:2330"`, "/pci/id: ffff is the vendor of a device that is not there"},
	{"  class: \"030200\"\n", "", "/pci/class: wants a class"},
	{`"030200"`, `"0302"`, `/pci/class: "0302" is not six hexadecimal digits in small letters, such as 030200`},
	{`"030200"`, `"060400"`, "/pci/class: a bridge to another bus is no such device"},
	{`"030200"`, `"060940"`, "/pci/class: a bridge to another bus is no such device"},
	{"width: 16, ", "", "/pci/maxLink/width: wants 1, 2, 4, 8 or 16"},
	{", speed: 32GT/s", "", "/pci/maxLink/speed: wants one, up to 64GT/s"},
	{"  memory:", "  link: {width: 3}\n  memory:", "/pci/link/width: wants 1, 2, 4, 8 or 16, up to 16"},
	{"width: 16, speed: 32GT/s}", "width: 8, speed: 32GT/s}\n  link: {width: 16}",
		"/pci/link/width: wants 1, 2, 4, 8 or 16, up to 8"},
	{"width: 16, speed: 32GT/s}", "width: 16, speed: 8GT/s}\n  link: {speed: 16GT/s}", "/pci/link/speed: wants one, up to 8GT/s"},

	{"bar: 0", "bar: 6", "/pci/memory/0/bar: wants 0 to 5"},
	{"bar: 0", "bar: -1", "/pci/memory/0/bar: wants 0 to 5"},
	{"bar: 1", "bar: 0", "/pci/memory/1/bar: 0 is taken"},
	{"bar: 3", "bar: 2", "/pci/memory/2/bar: 2 is taken"},
	{"bar: 1", "bar: 2", "/pci/memory/2/bar: 3 is taken"},
	{"bar: 3", "bar: 5", "/pci/memory/2/bar: one of 64 bits takes the next too, and 5 is the last"},
	{"bits: 32", "bits: 16", "/pci/memory/0/bits: wants 32 or 64"},
	{"size: 16MiB", "size: 4GiB", "/pci/memory/0/size: 32 bits have room for 2GiB at most"},
	{"size: 64GiB, bits: 64, prefetchable: true", "size: 4GiB, bits: 64",
		"/pci/memory/1/size: a bridge has room for more than 2GiB only where it is prefetchable"},
	{"size: 16MiB", "size: 24MiB", "/pci/memory/0/size: wants a power of two from 4KiB to 1TiB"},
	{"size: 16MiB", "size: 2KiB", "/pci/memory/0/size: wants a power of two from 4KiB to 1TiB"},
	{"size: 64GiB", "size: 2TiB", "/pci/memory/1/size: wants a power of two from 4KiB to 1TiB"},
	{"size: 16MiB, ", "", "/pci/memory/0/size: wants a power of two from 4KiB to 1TiB"},
	{"size: 16MiB", "size: 16MB", `/pci/memory/0/size: "16MB" is no size such as 16MiB or 64GiB`},
	{"size: 16MiB", "size: 9999TiB", "/pci/memory/0/size: wants a power of two"},

	{"  name: Simulated GPU that does nothing\n", "", "/vpd/name: wants 1 to 255 plain characters"},
	{"key: PN", "key: P", "/vpd/fields/0/key: a key is two capitals or digits"},
	{"key: EC", "key: SN", "/vpd/fields/1/key: SN is made here: the serial number is /unit/serialNumber"},
	{"key: EC", "key: RV", "/vpd/fields/1/key: RV is made here"},
	{"    - {key: PN",
		strings.Repeat("    - {key: V1, value: "+strings.Repeat("x", 255)+"}\n", 65) + "    - {key: PN", "/vpd: too much"},
	{"    - {key: PN", strings.Repeat("    - {key: V1, value: x}\n", 4096) + "    - {key: PN", "/vpd: too much"},
	{"  serialNumber: SIM0000003\n", "", "/unit/serialNumber: not in the file, and no --serial-number is given"},
	{"serialNumber: SIM0000003", "serialNumber: SIM\u00e9", "/unit/serialNumber: wants"},
	{"pciSerialNumber: 02:", "pciSerialNumber: ", "/unit/pciSerialNumber: "},
}

func TestMistakes(t *testing.T) {
	for _, c := range mistakes {
		if _, err := parsed(with(t, c.old, c.new), Unit{}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v", c.new, err)
		}
	}
	_, err := parsed(strings.Replace(with(t, "bar: 0", "bar: 6"), "name: SIM-GPU", "name: \"\"", 1), Unit{})
	const both = "FILE: /name: wants 1 to 64 plain characters\nFILE: /pci/memory/0/bar: wants 0 to 5"
	if err == nil || err.Error() != both {
		t.Errorf("two: %v", err)
	}
}

// A file that is taken is one that a device can be made of.
func FuzzFile(f *testing.F) {
	f.Add(example(f))
	for _, c := range fits {
		f.Add(with(f, c.old, c.new))
	}
	for _, c := range mistakes {
		f.Add(with(f, c.old, c.new))
	}
	f.Fuzz(func(t *testing.T, text string) {
		file, err := parsed(text, Unit{})
		if err != nil {
			return
		}
		had := map[int]bool{}
		for _, m := range file.PCI.Memory {
			for bar := range m.Bits / 32 {
				if bar += m.BAR; bar < 0 || bar > 5 || had[bar] {
					t.Errorf("register %d", bar)
				} else {
					had[bar] = true
				}
			}
			if m.Size < 4096 || m.Size&(m.Size-1) != 0 {
				t.Errorf("a size of %d", m.Size)
			}
		}
		if len(had) > 0 && (file.PCI.Link.Speed == 0 || file.PCI.Link.Width == 0) {
			t.Error("no link")
		}
	})
}
