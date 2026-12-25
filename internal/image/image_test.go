// SPDX-License-Identifier: Apache-2.0

package image_test

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/image/imagetest"
)

var be = binary.BigEndian

var info = image.Info{
	Version: image.Version{Major: 28, Minor: 99, Sub: 2000}, PSID: "SIM0000000001",
	Built: time.Date(2026, 11, 23, 14, 5, 59, 0, time.UTC), HardwareIDs: []uint32{0x218},
}

// TestChecksums has sums worked out by the tools themselves, for no image here is from elsewhere.
func TestChecksums(t *testing.T) {
	if got := image.PointerCRC([]byte{0, 0, 0x20, 0, 0, 0}); got != 0xd6cf {
		t.Errorf("%#x", got)
	}
	if got := image.CRC([]byte{0x49, 0x54, 0x4f, 0x43, 1, 2, 3, 4}); got != 0x8d8a {
		t.Errorf("%#x", got)
	}
}

// The definition of the sum, a bit at a time. The image of the other tests has its sums from the code itself.
func TestLongChecksums(t *testing.T) {
	b := imagetest.Build(info, 4096)
	for _, size := range []int{0, 3, 4, 28, 1021, len(b)} {
		crc := uint16(0xffff)
		for _, v := range append(bytes.Clone(b[:size&^3]), 0, 0) {
			for bit := 7; bit >= 0; bit-- {
				top := crc >> 15
				crc = (crc<<1 | uint16(v>>bit)&1) ^ top*0x100b
			}
		}
		if got := image.CRC(b[:size]); got != ^crc {
			t.Errorf("%d bytes: %#x, want %#x", size, got, ^crc)
		}
	}
}

// Images whose sums are right and whose tables are not.
func TestTablesThatAreNotSound(t *testing.T) {
	const toc, firstEntry, information = 0x2000, 0x2020, 0x2040
	point := func(b []byte, to int) {
		p := b[image.PointersAt+8*image.PointerTOC:]
		be.PutUint32(p, uint32(to))
		be.PutUint16(p[6:], image.PointerCRC(p))
	}
	entry := func(b []byte, size uint32, kind byte) {
		e := b[information:][:image.EntrySize]
		be.PutUint32(e, size)
		e[0] = kind
		section := b[be.Uint32(e[20:]):][:size]
		be.PutUint16(e[26:], image.CRC(section))
		be.PutUint16(e[30:], image.CRC(e[:28]))
	}
	for name, damage := range map[string]func(b []byte){
		"a table past the end": func(b []byte) {
			at := len(b) - image.HeaderSize + 4
			copy(b[at:], b[toc:firstEntry])
			point(b, at)
		},
		"a table without room for an entry": func(b []byte) {
			copy(b[len(b)-image.HeaderSize:], b[toc:firstEntry])
			point(b, len(b)-image.HeaderSize)
		},
		"short information": func(b []byte) { entry(b, image.InfoSize-4, image.SectionInfo) },
		"no information":    func(b []byte) { entry(b, image.InfoSize, image.SectionInfo+1) },
	} {
		b := imagetest.Build(info, 4096)
		entry(b, image.InfoSize, image.SectionInfo)
		if _, err := image.Parse(b); err != nil {
			t.Fatal("before the damage:", err)
		}
		damage(b)
		if _, err := image.Parse(b); !errors.Is(err, image.ErrFormat) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestParse(t *testing.T) {
	b := imagetest.Build(info, 100000)
	got, err := image.Parse(b)
	if err != nil || !reflect.DeepEqual(got.Info(), info) || !bytes.Equal(got.Bytes(), b) {
		t.Fatalf("%+v, %v", got, err)
	}
	b = bytes.Clone(b)
	copy(b, bytes.Repeat([]byte{0xff}, 16))
	if _, err := image.Parse(b); err != nil {
		t.Error("with its magic blanked, as it is burnt:", err)
	}
	for name, at := range map[string]int{
		"magic": 3, "hardware pointer": 0x2a, "table of contents": 0x2010, "entry": 0x2024,
		"information": 0x3100, "code": 0x4001,
	} {
		b[at] ^= 1
		if _, err := image.Parse(b); !errors.Is(err, image.ErrFormat) {
			t.Errorf("%s damaged: %v", name, err)
		}
		b[at] ^= 1
	}
	if _, err := image.Parse(b[:len(b)/2]); !errors.Is(err, image.ErrFormat) {
		t.Error("cut short:", err)
	}
	if _, err := image.Parse(append(b, make([]byte, image.MaxSize+1-len(b))...)); !errors.Is(err, image.ErrFormat) {
		t.Error("more than there is room for:", err)
	}
	if v := info.Version.String(); v != "28.99.2000" {
		t.Error(v)
	}
}

// A state that is loaded has its images by this way, and is no more to be trusted than a file.
func TestSaved(t *testing.T) {
	i := imagetest.Parsed(info, 4096)
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(i); err != nil {
		t.Fatal(err)
	}
	var again, damaged image.Image
	if err := gob.NewDecoder(bytes.NewReader(b.Bytes())).Decode(&again); err != nil || !reflect.DeepEqual(&again, i) {
		t.Errorf("%+v, %v", again.Info(), err)
	}
	b.Bytes()[b.Len()-0x2000-9] ^= 1 // in the code, which is before the last two parts
	if err := gob.NewDecoder(&b).Decode(&damaged); !errors.Is(err, image.ErrFormat) {
		t.Error("damaged:", err)
	}
}

func BenchmarkCRC(b *testing.B) {
	all := make([]byte, image.MaxSize)
	b.SetBytes(int64(len(all)))
	for b.Loop() {
		image.CRC(all)
	}
}

func FuzzParse(f *testing.F) {
	b := imagetest.Build(info, 4096)
	f.Add(b, 0, byte(0))
	f.Add(b[:200], 0x2a, byte(9))
	f.Fuzz(func(_ *testing.T, b []byte, at int, v byte) {
		if at >= 0 && at < len(b) {
			b[at] = v
		}
		_, _ = image.Parse(b)
	})
}
