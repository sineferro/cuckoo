// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/image"
)

func TestImageIsForItsExample(t *testing.T) {
	examples := map[string]string{"connectx-7": "connectx-7-ethernet", "bluefield-3": "bluefield-3-rshim"}
	for name := range families {
		c, f, err := cardfile.Read("../../examples/"+examples[name]+".yaml", cardfile.Unit{})
		if err != nil {
			t.Fatal(err)
		}
		b, err := build(name, "", 2000, 1)
		if err != nil {
			t.Fatal(err)
		}
		i, err := image.Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		got := i.Info()
		if c.Family != name || got.PSID != c.Firmware.PSID || !slices.Equal(got.HardwareIDs, []uint32{uint32(f.Hardware)}) ||
			got.Version != (image.Version{Major: f.Firmware, Minor: 99, Sub: 2000}) || got.Version == c.Firmware.Version.Version {
			t.Errorf("%s: the image says %+v, and the card is %+v of %+v", name, got, c.Firmware, f)
		}
	}
}

func TestImageForAnotherBoard(t *testing.T) {
	const longest = "SIM0000000000009"
	b, err := build("bluefield-3", longest, 9999, 1)
	if err != nil {
		t.Fatal(err)
	}
	if i, err := image.Parse(b); err != nil || i.Info().PSID != longest || i.Info().Version.Sub != 9999 {
		t.Errorf("%+v, %v", i.Info(), err)
	}
}

func TestImagesThatCannotBe(t *testing.T) {
	for _, c := range []struct {
		family, psid string
		sub, size    uint
		says         string
	}{
		{"connectx-8", "", 1, 1, "family"},
		{"bluefield-3", "SIM00000000000009", 1, 1, "PSID"},
		{"bluefield-3", "", 10000, 1, "version"},
		{"bluefield-3", "", 1, image.MaxSize + 1, "large"},
		{"bluefield-3", "", 1, image.MaxSize, "size"},
	} {
		if _, err := build(c.family, c.psid, c.sub, c.size); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
