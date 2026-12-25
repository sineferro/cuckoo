// SPDX-License-Identifier: Apache-2.0

// Command mkimage writes a firmware image without firmware, for the card of the examples.
package main

import (
	"flag"
	"log"
	"os"
	"time"

	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/image/imagetest"
)

func main() {
	sub := flag.Uint("sub", 2000, "the last part of the version")
	psid := flag.String("psid", "SIM0000000001", "the board that it is for")
	size := flag.Int("size", 1<<20, "about how large it is")
	flag.Parse()
	info := image.Info{
		Version: image.Version{Major: 28, Minor: 99, Sub: uint16(*sub)}, PSID: *psid,
		Built: time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC), HardwareIDs: []uint32{0x218},
	}
	if err := os.WriteFile(flag.Arg(0), imagetest.Build(info, *size), 0o600); err != nil {
		log.Fatal(err)
	}
}
