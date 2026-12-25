// SPDX-License-Identifier: Apache-2.0

// Package guest reads the file that says which InfiniBand cards a virtual machine has by the kernel's module pib, and makes the
// module's options of it.
package guest

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/sineferro/cuckoo/internal/yamlfile"
)

const (
	maxCards = 32
	maxBytes = 1 << 20 // of a file of cards
)

// The head of every file of cards.
const (
	apiVersion = "cuckoo/v0"
	kind       = "GuestCards"
)

// card is what a card says of itself.
type card struct {
	// The name, as programs call the card, of at most 63 letters, digits, _ and -. No device of the kernel's may have it.
	Name string `yaml:"name"`
	// The type, as MT4131.
	Type string `yaml:"type"`
	// The version of the firmware.
	Firmware string `yaml:"firmware"`
	// The chip's revision, as the kernel shows it.
	Revision string `yaml:"revision"`
	// The board's configuration, which the kernel calls its id.
	PSID string `yaml:"psid"`
	// The port's GUID, once on a fabric: eight bytes with colons, in quotes if YAML would take them for a number. The node's is
	// the number before it.
	GUID portGUID `yaml:"guid"`
	// What the port says that it runs at: `10Gb/s`, `20Gb/s`, `40Gb/s`, `56Gb/s`, `100Gb/s`, `200Gb/s` or `400Gb/s`, which it is
	// where it is left out.
	Speed portSpeed `yaml:"speed"`
}

// cardsFile is the file.
type cardsFile struct {
	// The version of this format: `cuckoo/v0`.
	APIVersion string `yaml:"apiVersion"`
	// What the file describes: `GuestCards`.
	Kind string `yaml:"kind"`
	// The cards, 1 to 32.
	Cards []card `yaml:"cards"`
	// The switch that the cards are joined to.
	Switch *netSwitch `yaml:"switch"`
}

type netSwitch struct {
	// Where the switch is, an IPv4 address.
	Address string `yaml:"address"`
	// Its UDP port. It may be left out, and is 8432 then.
	Port uint16 `yaml:"port"`
}

var (
	errCards = errors.New("not a guest's InfiniBand cards")

	// It is the name of a directory, and the kernel cuts off what is longer.
	cardName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,63}$`)

	guidForm      = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){7}$`)
	portSpeedForm = regexp.MustCompile(`^([1-9]\d{0,3})Gb/s$`)
)

// portSpeed is that of a port, in Gbit/s.
type portSpeed int

func (s portSpeed) String() string { return strconv.Itoa(int(s)) + "Gb/s" }

// UnmarshalYAML reads a speed as it is written, with its unit.
func (s *portSpeed) UnmarshalYAML(n *yaml.Node) error {
	m := portSpeedForm.FindStringSubmatch(n.Value)
	if m == nil {
		return fmt.Errorf("line %d: %q is no speed of a port, such as 400Gb/s", n.Line, n.Value)
	}
	v, err := strconv.Atoi(m[1])
	*s = portSpeed(v)
	return err
}

// portGUID is the fixed name of a port.
type portGUID uint64

// UnmarshalYAML reads a GUID as the file of a card beside QEMU has it.
func (g *portGUID) UnmarshalYAML(n *yaml.Node) error {
	if !guidForm.MatchString(n.Value) {
		return fmt.Errorf("line %d: %q is not eight bytes in small letters, such as 02:00:00:03:00:00:00:0a", n.Line, n.Value)
	}
	v, err := strconv.ParseUint(strings.ReplaceAll(n.Value, ":", ""), 16, 64)
	if err == nil && v == 0 {
		err = fmt.Errorf("line %d: %q is nobody's: it is all zeros", n.Line, n.Value)
	}
	*g = portGUID(v)
	return err
}

func load(path string) (*cardsFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var has cardsFile
	if err := yamlfile.Read(f, maxBytes, yamlfile.Head{Version: apiVersion, Kind: kind}, errCards, &has); err != nil {
		return nil, yamlfile.At(path, err)
	}
	if has.Switch == nil {
		return nil, fmt.Errorf("%s: %w: the file names no switch", path, errCards)
	}
	if n := len(has.Cards); n == 0 || n > maxCards {
		return nil, fmt.Errorf("%s: %w: it has %d, and there may be 1 to %d", path, errCards, n, maxCards)
	}
	seen := map[string]bool{}
	for i, c := range has.Cards {
		if !cardName.MatchString(c.Name) || seen[c.Name] || c.Type == "" || c.Firmware == "" || c.Revision == "" || c.PSID == "" {
			return nil, fmt.Errorf(
				"%s: %w: card %d needs a name of its own, of 63 letters at most, type, firmware, revision, psid",
				path, errCards, i)
		}
		seen[c.Name] = true
	}
	return &has, nil
}
