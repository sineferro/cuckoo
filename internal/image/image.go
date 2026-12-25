// SPDX-License-Identifier: Apache-2.0

// Package image reads a firmware image of the format that the tools call FS4, as far as a card must to take or refuse it. What
// the firmware is, is of no interest: only its sums and what it says of itself.
package image

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
)

// Where things are in an image.
const (
	PointersAt   = 0x18 // pairs of an address and its checksum
	Pointers     = 16
	PointerTOC   = 2 // which of them points to the table of contents
	HeaderSize   = 32
	EntrySize    = 32
	SectionEnd   = 0xff
	SectionInfo  = 0x10
	InfoSize     = 1024
	MaxSize      = 32 << 20
	maxSections  = 64
	hardwareIDs  = 4
	hardwareIDAt = 280
	psidAt       = 36
	psidSize     = 16
)

// Signatures of an image and of its table of contents.
var (
	Magic        = []byte{0x4d, 0x54, 0x46, 0x57, 0xab, 0xcd, 0xef, 0x00, 0xfa, 0xde, 0x12, 0x34, 0x56, 0x78, 0xde, 0xad}
	TOCSignature = []byte{0x49, 0x54, 0x4f, 0x43, 0x04, 0x08, 0x15, 0x16, 0x23, 0x42, 0xca, 0xfa, 0xba, 0xca, 0xfe, 0x00}
)

// ErrFormat is an image that is damaged, or not of this format.
var ErrFormat = errors.New("not a sound image")

var be = binary.BigEndian

// Version is a firmware's version.
type Version struct{ Major, Minor, Sub uint16 }

func (v Version) String() string { return fmt.Sprintf("%d.%02d.%04d", v.Major, v.Minor, v.Sub) }

// Info is what an image says of itself.
type Info struct {
	Version     Version
	Built       time.Time
	PSID        string
	HardwareIDs []uint32
}

// Image is a sound image. Only Parse makes one, and works through all of its bytes for that, so what it says of itself is kept.
type Image struct {
	bytes []byte
	info  Info
}

// Info is what it says of itself.
func (i *Image) Info() Info { return i.info }

// Bytes is all of it, not to be changed. No image has none.
func (i *Image) Bytes() []byte {
	if i == nil {
		return nil
	}
	return i.bytes
}

// GobEncode implements [encoding/gob.GobEncoder].
func (i *Image) GobEncode() ([]byte, error) { return i.bytes, nil }

// GobDecode implements [encoding/gob.GobDecoder]. What is not sound is refused here too.
func (i *Image) GobDecode(b []byte) error {
	parsed, err := Parse(bytes.Clone(b)) // which are the decoder's
	if err != nil {
		return err
	}
	*i = *parsed
	return nil
}

// remainders has what a byte that is shifted out of a sum does to the rest.
var remainders = func() (table [256]uint16) {
	const polynomial = 0x100b
	for i := range table {
		r := uint16(i) << 8
		for range 8 {
			r = r<<1 ^ r>>15*polynomial
		}
		table[i] = r
	}
	return table
}()

// CRC is the checksum of most of an image. Its input is a multiple of four bytes, and the rest is ignored.
func CRC(b []byte) uint16 {
	crc := uint16(0xffff)
	shift := func(v byte) { crc = crc<<8 | uint16(v) ^ remainders[crc>>8] }
	for _, v := range b[:len(b)&^3] {
		shift(v)
	}
	shift(0)
	shift(0)
	return ^crc
}

// PointerCRC is the checksum of a hardware pointer, over its six first bytes.
func PointerCRC(b []byte) uint16 {
	crc := uint16(0xffff)
	for i, v := range b[:6] {
		if i < 2 {
			v = ^v
		}
		crc ^= uint16(v)
		for range 8 {
			odd := crc & 1
			crc >>= 1
			if odd != 0 {
				crc ^= 0xd008
			}
		}
	}
	return crc<<8 | crc>>8
}

// Parse checks an image, whose bytes are its own from then on. A tool that burns one blanks the magic at its start, so that a
// burn cut short is never taken for an image.
func Parse(b []byte) (*Image, error) {
	bad := func(what string) (*Image, error) { return nil, fmt.Errorf("%w: %s", ErrFormat, what) }
	if len(b) < PointersAt+8*Pointers || len(b) > MaxSize {
		return bad("size")
	}
	if !bytes.Equal(b[:16], Magic) && !bytes.Equal(b[:16], bytes.Repeat([]byte{0xff}, 16)) {
		return bad("magic")
	}
	for i := range Pointers {
		if p := b[PointersAt+8*i:]; be.Uint32(p) != 0xffffffff && be.Uint16(p[6:]) != PointerCRC(p) {
			return bad("hardware pointer")
		}
	}
	toc := uint64(be.Uint32(b[PointersAt+8*PointerTOC:]))
	if toc+HeaderSize > uint64(len(b)) {
		return bad("table of contents")
	}
	if h := b[toc:]; !bytes.Equal(h[:16], TOCSignature) || be.Uint16(h[30:]) != CRC(h[:28]) {
		return bad("table of contents")
	}
	var info []byte
	for i := range uint64(maxSections) {
		at := toc + HeaderSize + i*EntrySize
		if at+EntrySize > uint64(len(b)) {
			return bad("entry")
		}
		e := b[at:][:EntrySize]
		if e[0] == SectionEnd {
			break
		}
		if be.Uint16(e[30:]) != CRC(e[:28]) {
			return bad("entry")
		}
		size, start := uint64(be.Uint32(e)&0xfffffc), uint64(be.Uint32(e[20:])&^3)
		if start+size > uint64(len(b)) {
			return bad("section")
		}
		section := b[start:][:size]
		const inEntry = 0
		if e[25]&7 == inEntry && be.Uint16(e[26:]) != CRC(section) {
			return bad("section")
		}
		if e[0] == SectionInfo {
			info = section
		}
	}
	if len(info) < InfoSize {
		return bad("no information")
	}
	return &Image{b, parseInfo(info)}, nil
}

func parseInfo(b []byte) Info {
	psid, _, _ := bytes.Cut(b[psidAt:][:psidSize], []byte{0})
	i := Info{
		Version: Version{be.Uint16(b[4:]), be.Uint16(b[8:]), be.Uint16(b[10:])},
		Built: time.Date(decimal(b[16:18]), time.Month(decimal(b[18:19])), decimal(b[19:20]),
			decimal(b[14:15]), decimal(b[13:14]), decimal(b[12:13]), 0, time.UTC),
		PSID: string(psid),
	}
	for n := range hardwareIDs {
		if id := be.Uint32(b[hardwareIDAt+4*n:]); id != 0 {
			i.HardwareIDs = append(i.HardwareIDs, id)
		}
	}
	return i
}

func decimal(bcd []byte) (n int) {
	for _, b := range bcd {
		n = n*100 + int(b>>4)*10 + int(b&15)
	}
	return n
}

// BCD is the inverse of how dates are kept: two decimal digits to a byte.
func BCD(n int) byte { return byte(n/10%10<<4 | n%10) }
