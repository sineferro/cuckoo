// SPDX-License-Identifier: Apache-2.0

package cardfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sineferro/cuckoo/internal/image"
)

func example(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../examples/connectx-7-ethernet.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// parsed has all that is wrong as one error.
func parsed(text string, unit Unit) (Card, Family, error) {
	c, f, errs := parse(strings.NewReader(text), unit)
	return c, f, errors.Join(errs...)
}

func TestExamples(t *testing.T) {
	files, _ := filepath.Glob("../../examples/connectx-*.yaml")
	more, _ := filepath.Glob("../../examples/bluefield-*.yaml")
	if files = append(files, more...); len(files) != 5 {
		t.Fatal(files)
	}
	for _, path := range files {
		if _, _, err := Read(path, Unit{}); err != nil {
			t.Error(err)
		}
	}
	c, f, err := parsed(example(t), Unit{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Unit != (Unit{SerialNumber: "SIM0000001", MAC: 0x020000007101, GUID: 0x0200000300007101}) || f.Hardware != 0x218 ||
		c.PCI.ID != (id{Vendor: 0x15b3, Device: 0x1021}) || c.PCI.VFID != (id{Vendor: 0x15b3, Device: 0x101e}) ||
		c.PCI.Subsystem != (id{Vendor: 0x15b3, Device: 0xf001}) ||
		c.PCI.MaxLink.Speed != 5 || c.PCI.MaxLink.Width != 16 ||
		c.Firmware.Version.Version != (image.Version{Major: 28, Minor: 99, Sub: 1000}) || c.Firmware.Built.Day() != 31 {
		t.Errorf("%+v %+v", c, f)
	}
}

func TestMistakes(t *testing.T) {
	for _, c := range []struct{ old, new, want string }{
		{"family: connectx-7", "family: connectx-3",
			`/family: wants bluefield-3 or connectx-7 or connectx-8, and not "connectx-3"`},
		{"name: SIM-CX7-1E\n", "name: \"\"\n", "name"},
		{"name: SIM-CX7-1E\n", "nmae: x\n", "nmae"},
		{"apiVersion: cuckoo/v0", "apiVersion: cuckoo/v9\nnews: 1",
			`has an unknown version: line 2: /apiVersion: "cuckoo/v9", expected cuckoo/v0`},
		{"apiVersion: cuckoo/v0\n", "", "/apiVersion: missing, expected cuckoo/v0"},
		{"kind: Card\n", "", "/kind: missing, expected Card"},
		{"kind: Card", "kind: Machine", `/kind: "Machine", expected Card`},
		{"serialNumber: SIM0000001", "serialNumber: \"a\\nb\"", "/unit/serialNumber: wants"},
		{"boardRevision: A1", "boardRevision: " + strings.Repeat("A", 256), "boardRevision"},
		{"key: V0", "key: V", "/vpd/0/key"},
		{"key: V0", "key: RV", "/vpd/0/key: RV is made here"},
		{"  - {key: V0", strings.Repeat("  - {key: V1, value: x}\n", 4096) + "  - {key: V0", "/vpd: "},
		{"  - {key: V0", strings.Repeat("  - {key: V1, value: "+strings.Repeat("x", 255)+"}\n", 65) + "  - {key: V0", "/vpd: "},
		{`id: "15b3:1021"`, `id: "0000:1021"`, "/pci/id"},
		{`id: "15b3:1021"`, `id: "15B3:1021"`, `line 12: /pci/id: "15B3:1021"`},
		{`id: "15b3:1021"`, "id: 0x1021", "15b3:1021"},
		{`subsystem: "15b3:f001"`, `subsystem: "15b3:f0011"`, "15b3:f0011"},
		{"  subsystem: \"15b3:f001\"\n", "", "/pci/subsystem: wants a vendor and a number"},
		{`revision: "00"`, "revision: 0", "two hexadecimal digits"},
		{`revision: "00"`, "revision: 0A", "two hexadecimal digits"},
		{"speed: 32GT/s", "speed: 64GT/s", "/pci/maxLink/speed: wants one, up to 32GT/s"},
		{", speed: 32GT/s", "", "/pci/maxLink/speed"},
		{"speed: 32GT/s", "speed: 5", `line 16: /pci/maxLink/speed: "5" is none of 2.5GT/s`},
		{"speed: 32GT/s", "speed: 32.0GT/s", "is none of"},
		{"width: 16", "width: 12", "/pci/maxLink/width"},
		{"28.99.1000", "28.99", "no version"},
		{"28.99.1000", "40.99.1000", "/firmware/version"},
		{"2026-01-31", "yesterday", "no date"},
		{"psid: SIM0000000001", "psid: SIM00000000000001", "/firmware/psid"},
		{"type: ethernet", "type: token-ring", "/port/type"},
		{"mac: 02:00:00:00:71:01", "mac: 02:00:00:00:71:01:02", "six bytes"},
		{"mac: 02:00:00:00:71:01", "mac: 03:00:00:00:71:01", "/unit/mac: a multicast"},
		{"mac: 02:00:00:00:71:01", "mac: router", "line 32: /unit/mac: \"router\""},
		{"mac: 02:00:00:00:71:01", "mac: 02:00:00:00:71:0A", "small"},
		{"mac: 02:00:00:00:71:01", "mac: \"00:00:00:00:00:00\"", "all zeros"},
		{"guid: 02:00:00:03:00:00:71:01", "guid: 02:01", "eight bytes"},
		{"guid: 02:00:00:03:00:00:71:01", "guid: 02:00:00:03:00:00:71:01:02", "eight bytes"},
		{"lanes: 4", "lanes: 3", "/port: "},
		{"speed: 400Gb/s", "speed: 401Gb/s", "/port: no port has 401Gb/s over 4 lanes"},
		{"speed: 400Gb/s", "speed: 400", `line 23: /port/speed: "400" is no speed of a port, such as 400Gb/s`},
		{"speed: 400Gb/s", "speed: 400GB/s", "such as 400Gb/s"},
		{"  speed: 400Gb/s\n", "", "/port: "},
		{"  defaultVfs: 2", "  defaultVfs: 9", "maxVfs"},
		{"  defaultVfs: 2", "  defaultVfs: 0", "without defaultVfs"},
		{"maxVfs: 8", "maxVfs: 128", "127"},
		{"enabled: true\n  defaultVfs: 2\n  maxVfs: 8", "enabled: false\n  defaultVfs: -3\n  maxVfs: -2", "maxVfs"},
		{"serialNumber: SIM0000001", "serialNumber: SIM\u00e9", "/unit/serialNumber: wants"},
		{"apiVersion", "---\nnonsense: true\n---\napiVersion", "more than one document"},
		{"  vfId: \"15b3:101e\"\n", "", "/pci/vfId"},
		{`vfId: "15b3:101e"`, `vfId: "15b4:101e"`, "/pci/vfId"},
	} {
		text := example(t)
		if !strings.Contains(text, c.old) {
			t.Fatalf("no %q in the example", c.old)
		}
		_, _, err := parsed(strings.Replace(text, c.old, c.new, 1), Unit{})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v", c.new, err)
		}
	}
}

// Each mistake has the file's name before it, and its place as the ones that YAML's reader finds.
func TestEveryMistakeNamesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "card.yaml")
	text := strings.NewReplacer("lanes: 4", "lanes: 3", "width: 16", "width: 12").Replace(example(t))
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	want := path + ": /pci/maxLink/width: wants 1, 2, 4, 8 or 16\n" + path + ": /port: no port has 400Gb/s over 3 lanes"
	if _, _, err := Read(path, Unit{}); err == nil || err.Error() != want {
		t.Errorf("%v, want %s", err, want)
	}
}

// Without those that may be left out it is a card.
func TestWhatMayBeLeftOut(t *testing.T) {
	text := example(t)
	for _, part := range []string{"vpd:\n  - {key: V0, value: PCIeGen5 x16}\n", "  revision: \"00\"\n",
		"sriov:\n  enabled: true\n  defaultVfs: 2\n  maxVfs: 8\n", "  vfId: \"15b3:101e\"\n"} {
		if !strings.Contains(text, part) {
			t.Fatalf("no %q in the example", part)
		}
		text = strings.Replace(text, part, "", 1)
	}
	if c, _, err := parsed(text, Unit{}); err != nil || c.PCI.Revision != 0 || c.SRIOV.MaxVFs != 0 {
		t.Errorf("%+v, %v", c, err)
	}
}

func TestUnit(t *testing.T) {
	file, _, _ := strings.Cut(example(t), "unit:\n")
	_, _, err := parsed(file, Unit{})
	for _, lacks := range []string{
		"/unit/serialNumber: not in the file, and no --serial-number is given",
		"/unit/mac: not in the file, and no --mac is given", "/unit/guid: not in the file, and no --guid is given",
	} {
		if err == nil || !strings.Contains(err.Error(), lacks) {
			t.Errorf("no %q in %v", lacks, err)
		}
	}
	given := Unit{SerialNumber: "SIM0000009"}
	const mac, guid = "02:00:00:00:71:09", "02:00:00:03:00:00:71:09"
	if err := errors.Join(given.MAC.Set(mac), given.GUID.Set(guid)); err != nil {
		t.Fatal(err)
	}
	if m, g := given.MAC.String(), given.GUID.String(); m != mac || g != guid {
		t.Errorf("they are written %s and %s", m, g)
	}
	for name, text := range map[string]string{"alone": file, "over the file's": example(t)} {
		if c, _, err := parsed(text, given); err != nil || c.Unit != given {
			t.Errorf("%s: %+v, %v", name, c.Unit, err)
		}
	}
	want := Unit{SerialNumber: "SIM0000009", MAC: 0x020000007101, GUID: 0x0200000300007101}
	if c, _, err := parsed(example(t), Unit{SerialNumber: "SIM0000009"}); err != nil || c.Unit != want {
		t.Errorf("a serial number alone: %+v, %v", c.Unit, err)
	}
}

func TestTheCardsComputer(t *testing.T) {
	b, err := os.ReadFile("../../examples/bluefield-3-dpu.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ old, new, want string }{
		{"mode: dpu", "mode: nic", ""},
		{"mode: dpu", "mode: dpu\n  rshim: false", ""},
		{"mode: dpu", "mode: dpu\n  rshim: maybe", "/computer/rshim: text, expected true or false"},
		{"mode: dpu", "rshim: true", "/computer/mode: wants dpu or nic"},
		{"mode: dpu", "mode: DPU", "/computer/mode: wants dpu or nic"},
		{"computer:\n  mode: dpu", "computer: {}", "/computer/mode: wants dpu or nic"},
		{"computer:\n  mode: dpu\n", "", ""},
		{"family: bluefield-3", "family: connectx-7", "/computer: no card of this family has one"},
		{"type: ethernet", "type: infiniband", "/port/type: wants ethernet with a computer"},
		{"mac: 02:00:00:00:a2:11", "mac: 02:00:00:ff:ff:fe", "/unit/mac: the two that follow it"},
		{"mac: 02:00:00:00:a2:11", "mac: 02:00:00:ff:ff:fd", ""},
		{"guid: 02:00:00:03:00:00:a2:11", "guid: ff:ff:ff:ff:ff:ff:ff:fe", "/unit/guid: the two that follow it"},
	} {
		if !strings.Contains(string(b), c.old) {
			t.Fatalf("no %q in the example", c.old)
		}
		_, _, err := parsed(strings.Replace(string(b), c.old, c.new, 1), Unit{})
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v", c.new, err)
		}
	}
}
