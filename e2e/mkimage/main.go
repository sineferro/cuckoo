// SPDX-License-Identifier: Apache-2.0

// Command mkimage writes a firmware image without firmware, for a card of the examples.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/image/imagetest"
)

// family is what an image has to say to be for the cards of one, and the board of an example.
type family struct {
	hardware uint32
	major    uint16
	psid     string
}

var families = map[string]family{
	"connectx-7":  {0x218, 28, "SIM0000000001"},
	"bluefield-3": {0x21c, 32, "SIM0000000006"},
}

func main() {
	log.SetFlags(0)
	name := flag.String("family", "connectx-7", "the `family` of the card: connectx-7 or bluefield-3")
	sub := flag.Uint("sub", 2000, "the last part of the version, up to 9999")
	psid := flag.String("psid", "", "the board that it is for, as mstflint shows it; without it that of an example of the family")
	size := flag.Uint("size", 1<<20, "about how many bytes it has")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: mkimage [flags] FILE")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	b, err := build(*name, *psid, *sub, *size)
	if err == nil {
		err = os.WriteFile(flag.Arg(0), b, 0o600)
	}
	if err != nil {
		log.Fatal("mkimage: ", err)
	}
}

func build(name, psid string, sub, size uint) ([]byte, error) {
	f, known := families[name]
	switch {
	case !known:
		return nil, fmt.Errorf("no image can be made for a card of the family %q", name)
	case sub > 9999:
		return nil, errors.New("the last part of a version is at most 9999")
	case size > image.MaxSize:
		return nil, errors.New("the card takes no image that large")
	}
	if psid == "" {
		psid = f.psid
	}
	b := imagetest.Build(image.Info{
		Version: image.Version{Major: f.major, Minor: 99, Sub: uint16(sub)}, PSID: psid,
		Built: time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC), HardwareIDs: []uint32{f.hardware},
	}, int(size))
	i, err := image.Parse(b)
	if err != nil {
		return nil, err
	}
	if i.Info().PSID != psid {
		return nil, fmt.Errorf("an image has no room for the PSID %q", psid)
	}
	return b, nil
}
