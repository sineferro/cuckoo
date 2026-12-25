// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	// ErrTaken is of a card that would take the name of a device of the kernel's.
	ErrTaken = errors.New("a card has the name of a device of the kernel's")

	// A module's options are parted by spaces, and the cards in one by commas.
	optionValue = regexp.MustCompile(`^[a-zA-Z0-9_.:+/-]+$`)
	// What a port can say that it runs at, by four lanes. There is no 800, as older kernels know of none.
	portSpeeds = []portSpeed{0, 10, 20, 40, 56, 100, 200, 400}
)

// DriverOptions gives the options that have the kernel's module pib make the cards of a file. Sys is where the kernel's files
// are, /sys.
func DriverOptions(path, sys string) (string, error) {
	p, err := load(path)
	if err != nil {
		return "", err
	}
	if a, err := netip.ParseAddr(p.Switch.Address); err != nil || !a.Is4() {
		return "", fmt.Errorf("%s: %w: the switch needs an IPv4 address, not %q", path, errCards, p.Switch.Address)
	}
	if err := free(p.Cards, sys); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	seen := map[portGUID]bool{}
	list := map[string][]string{}
	for i, c := range p.Cards {
		// The driver takes the node's, which cannot be 0, and gives the port the next number.
		if c.GUID < 2 || c.GUID == math.MaxUint64 || seen[c.GUID] {
			return "", fmt.Errorf("%s: %w: card %d needs a guid of its own, neither 00:00:00:00:00:00:00:01 nor all ones",
				path, errCards, i)
		}
		seen[c.GUID] = true
		if !slices.Contains(portSpeeds, c.Speed) {
			return "", fmt.Errorf("%s: %w: card %d has a speed of %s, and there may be %v",
				path, errCards, i, c.Speed, portSpeeds[1:])
		}
		if c.Speed == 0 {
			c.Speed = portSpeeds[len(portSpeeds)-1]
		}
		for _, o := range []struct{ option, key, value string }{
			{"name", "name", c.Name}, {"guid", "guid", fmt.Sprintf("%016x", uint64(c.GUID-1))},
			{"type", "type", c.Type}, {"firmware", "firmware", c.Firmware},
			{"revision", "revision", c.Revision}, {"board", "psid", c.PSID}, {"rate", "speed", strconv.Itoa(int(c.Speed))},
		} {
			if !optionValue.MatchString(o.value) {
				return "", fmt.Errorf("%s: %w: card %d: the driver cannot have %q as its %s", path, errCards, i, o.value, o.key)
			}
			list[o.option] = append(list[o.option], o.value)
		}
	}
	options := "addr=" + p.Switch.Address
	if p.Switch.Port != 0 {
		options += " port=" + strconv.Itoa(int(p.Switch.Port))
	}
	for _, name := range []string{"name", "guid", "type", "firmware", "revision", "board", "rate"} {
		options += " " + name + "=" + strings.Join(list[name], ",")
	}
	return options, nil
}

// free is an error where the kernel has a device by the name of a card. With the driver loaded it may be that very card.
func free(cards []card, sys string) error {
	if _, err := os.Stat(filepath.Join(sys, "module/pib")); err == nil {
		return nil
	}
	for _, c := range cards {
		switch _, err := os.Lstat(filepath.Join(sys, "class/infiniband", c.Name)); {
		case err == nil:
			return fmt.Errorf("%w: %s", ErrTaken, c.Name)
		case !errors.Is(err, fs.ErrNotExist):
			return err
		}
	}
	return nil
}
