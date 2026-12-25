// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const driverFile = head + `switch: {address: 192.0.2.1, port: 9000}
cards:
  - {name: mlx5_0, type: MT4131, firmware: 40.99.1000, revision: "0", psid: SIM_1,
     guid: "02:ab:cd:ff:fe:00:01:01", speed: 200Gb/s}
  - {name: mlx5_1, type: MT4129, firmware: 28.99.1000, revision: "1", psid: SIM_2,
     guid: 02:ab:cd:ff:fe:00:02:01}
`

// The GUIDs of their ports.
const port0, port1 = "02:ab:cd:ff:fe:00:01:01", "02:ab:cd:ff:fe:00:02:01"

func written(t *testing.T, text string) string {
	file := filepath.Join(t.TempDir(), "infiniband.yaml")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestDriverOptions(t *testing.T) {
	got, err := DriverOptions(written(t, driverFile), t.TempDir())
	const want = "addr=192.0.2.1 port=9000 name=mlx5_0,mlx5_1 guid=02abcdfffe000100,02abcdfffe000200 type=MT4131,MT4129 " +
		"firmware=40.99.1000,28.99.1000 revision=0,1 board=SIM_1,SIM_2 rate=200,400"
	if err != nil || got != want {
		t.Errorf("%v\n%s, want\n%s", err, got, want)
	}
	if got, err := DriverOptions(written(t, strings.Replace(driverFile, ", port: 9000", "", 1)), t.TempDir()); err != nil ||
		!strings.HasPrefix(got, "addr=192.0.2.1 name=") {
		t.Errorf("without a port: %v, %s", err, got)
	}
	// The option has the node's, which is the one before. A port may have the number that is another card's node.
	next := strings.Replace(driverFile, port1, "02:ab:cd:ff:fe:00:01:02", 1)
	if got, err := DriverOptions(written(t, next), t.TempDir()); err != nil ||
		!strings.Contains(got, " guid=02abcdfffe000100,02abcdfffe000101 ") {
		t.Errorf("neighbours: %v, %s", err, got)
	}
	for _, c := range []struct{ old, new, says string }{
		{"switch: {address: 192.0.2.1, port: 9000}\n", "", "names no switch"},
		{"192.0.2.1", "2001:db8::1", "IPv4"},
		{"192.0.2.1", "switch.example", "IPv4"},
		{"port: 9000", "port: 70000", "/switch/port: a number, expected a whole number that is not too large"},
		{port1, port0, "card 1 needs a guid of its own"},
		{port1, "00:00:00:00:00:00:00:00", `line 8: /cards/1/guid: "00:00:00:00:00:00:00:00" is nobody's: it is all zeros`},
		{port1, "00:00:00:00:00:00:00:01", "card 1 needs a guid"}, // the node's would be zero
		{port1, "ff:ff:ff:ff:ff:ff:ff:ff", "card 1 needs a guid"},
		{port1, "02abcdfffe000201", `/cards/1/guid: "02abcdfffe000201" is not eight bytes in small letters, such as 02:00:00:`},
		{port1, `"0x02abcdfffe000201"`, "is not eight bytes"},
		{port1, "02:AB:cd:ff:fe:00:02:01", "is not eight bytes"},
		{port1, "02:ab:cd:ff:fe:00", "is not eight bytes"},
		{port1, port1 + ":01", "is not eight bytes"},
		{"guid: " + port1, "speed: 400Gb/s", "card 1 needs a guid"},
		{"speed: 200Gb/s", "speed: 800Gb/s", "card 0 has a speed of 800Gb/s, and there may be [10Gb/s 20Gb/s "},
		{"speed: 200Gb/s", "speed: 0Gb/s", "such as 400Gb/s"},
		{"speed: 200Gb/s", "speed: 200", `line 6: /cards/0/speed: "200" is no speed of a port, such as 400Gb/s`},
		{"speed: 200Gb/s", "speed: 200GB/s", "such as 400Gb/s"},
		{"SIM_1", `"SIM 1"`, `cannot have "SIM 1" as its psid`},
		{"MT4131", `"MT4131,x"`, `as its type`},
		{"name: mlx5_1", "name: mlx5_0", "card 1 needs a name"},
		{"switch: {", "Switch: {}\nswitch: {", "/Switch: the valid keys are "},
		{port1 + "}\n", port1 + "}\n---\n", "more than one document"},
	} {
		_, err := DriverOptions(written(t, strings.Replace(driverFile, c.old, c.new, 1)), t.TempDir())
		if !errors.Is(err, errCards) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want %q", c.new, err, c.says)
		}
	}
}

func TestExamples(t *testing.T) {
	files, _ := filepath.Glob("../../examples/guest/user-data.pib.*.yaml")
	if len(files) != 2 {
		t.Fatal(files)
	}
	for _, file := range files {
		var data struct {
			Files []struct{ Content string } `yaml:"write_files"`
			Run   []string                   `yaml:"runcmd"`
		}
		text, _ := os.ReadFile(file)
		if err := yaml.Unmarshal(text, &data); err != nil || len(data.Files) != 1 {
			t.Fatalf("%s: %v, %+v", file, err, data)
		}
		// Cloud-init makes one script of them, which else goes on after a step that failed.
		if len(data.Run) == 0 || data.Run[0] != "set -e" {
			t.Errorf("%s: it goes on after a step that failed: %q", file, data.Run)
		}
		if _, err := DriverOptions(written(t, data.Files[0].Content), t.TempDir()); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
	if _, err := DriverOptions("testdata/pib.yaml", t.TempDir()); err != nil {
		t.Error(err)
	}
}

// A real card has the name first, and pib's own are there while it is loaded.
func TestDriverOptionsRefuseAName(t *testing.T) {
	sys := t.TempDir()
	if err := os.MkdirAll(filepath.Join(sys, "class/infiniband/mlx5_1"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := DriverOptions(written(t, driverFile), sys)
	if !errors.Is(err, ErrTaken) || !strings.Contains(err.Error(), "mlx5_1") {
		t.Errorf("a name that the kernel has: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(sys, "module/pib"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := DriverOptions(written(t, driverFile), sys); err != nil {
		t.Errorf("with the driver loaded: %v", err)
	}
}
