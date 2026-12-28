// SPDX-License-Identifier: Apache-2.0

// Package imagetest makes firmware images for tests. They hold no firmware: the code is noise, and signature and keys, which
// the tools want to see before they burn an image, are zeros.
package imagetest

import (
	"encoding/binary"
	"math/rand/v2"
	"slices"

	"github.com/sineferro/cuckoo/internal/image"
)

const (
	toolsAt = 0x500
	bootAt  = 0x1000
	tocAt   = 0x2000
	signAt  = 0x2800
	infoAt  = 0x3000
	keysAt  = 0x3400
	codeAt  = 0x4000

	sectionCode      = 3
	sectionSignature = 0xa0
	sectionKeys      = 0xa1
	signatureSize    = 0x140
	keysSize         = 0x900

	sectionManufacture = 0xe0
	manufactureSize    = 0x140
	sectionDevice      = 0xe1
	deviceSize         = 0x200
)

var be = binary.BigEndian

// Build makes an image with the given information and about so many bytes of code.
func Build(info image.Info, code int) []byte {
	code = (code + 0xfff) &^ 0xfff
	made, deviceTable := codeAt+code, codeAt+code+0x1000 // what belongs to one card comes behind the rest
	all := make([]byte, deviceTable+0x1000)
	b := all[:made]
	noise := rand.New(rand.NewPCG(1, uint64(info.Version.Sub)))
	for i := codeAt; i < len(b); i += 8 {
		be.PutUint64(b[i:], noise.Uint64())
	}
	copy(b, image.Magic)
	b[16] = 1 // of the format, FS4
	pointer := func(n int, to uint32) {
		p := b[image.PointersAt+8*n:]
		be.PutUint32(p, to)
		be.PutUint16(p[6:], image.PointerCRC(p))
	}
	for i := range image.Pointers {
		pointer(i, 0)
	}
	pointer(1, bootAt)
	pointer(image.PointerTOC, tocAt)
	pointer(3, toolsAt)
	pointer(10, infoAt)

	tools := b[toolsAt:][:64]
	tools[1], tools[5], tools[6] = 1, 0x18, 1 // slots of 16 MiB
	be.PutUint16(tools[62:], image.CRC(tools[:60]))

	const bootWords = 0x100
	boot := b[bootAt:][:4*(bootWords+4)]
	be.PutUint32(boot[4:], bootWords)
	be.PutUint16(boot[len(boot)-2:], image.CRC(boot[:len(boot)-4]))

	write(b[infoAt:][:image.InfoSize], info, len(b))

	manufacture := all[made:][:manufactureSize]
	copy(manufacture, info.PSID)
	manufacture[28] = 1 // of the format

	device := all[made+manufactureSize:][:deviceSize]
	for i, v := range []uint32{0x6d446576, 0x496e666f, 0x2342cafa, 0xbacafe00} {
		be.PutUint32(device[4*i:], v)
	}
	device[18] = 2 // of the format
	be.PutUint16(device[deviceSize-2:], image.CRC(device[:deviceSize-4]))

	table(all, tocAt, image.TOCSignature, []section{
		{sectionSignature, signAt, signatureSize}, {image.SectionInfo, infoAt, image.InfoSize}, {sectionKeys, keysAt, keysSize},
		{sectionCode, codeAt, code},
	})
	table(all, deviceTable, append([]byte("DTOC"), image.TOCSignature[4:]...), []section{
		{sectionManufacture, made, manufactureSize}, {sectionDevice, made + manufactureSize, deviceSize},
	})
	return all
}

// Parsed is the same as a card has it. What Build makes is sound.
func Parsed(info image.Info, code int) *image.Image {
	i, err := image.Parse(Build(info, code))
	if err != nil {
		panic(err)
	}
	return i
}

type section struct {
	kind     byte
	at, size int
}

func table(b []byte, at int, signature []byte, sections []section) {
	toc := b[at:]
	copy(toc, signature)
	be.PutUint16(toc[30:], image.CRC(toc[:28]))
	for i, s := range sections {
		e := toc[image.HeaderSize+i*image.EntrySize:]
		be.PutUint32(e, uint32(s.size))
		e[0] = s.kind
		be.PutUint32(e[20:], uint32(s.at))
		be.PutUint16(e[26:], image.CRC(b[s.at:][:s.size]))
		be.PutUint16(e[30:], image.CRC(e[:28]))
	}
	toc[image.HeaderSize+len(sections)*image.EntrySize] = image.SectionEnd
}

func write(b []byte, info image.Info, size int) {
	const updatable, signed, secure = 1, 1 << 6, 1 << 7
	b[1], b[2] = 3, updatable|signed|secure
	v, at := info.Version, info.Built
	be.PutUint16(b[4:], v.Major)
	be.PutUint16(b[8:], v.Minor)
	be.PutUint16(b[10:], v.Sub)
	b[12], b[13], b[14] = image.BCD(at.Second()), image.BCD(at.Minute()), image.BCD(at.Hour())
	b[16], b[17], b[18], b[19] = image.BCD(at.Year()/100), image.BCD(at.Year()), image.BCD(int(at.Month())), image.BCD(at.Day())
	device := uint16(0x1021) // a ConnectX-7
	if slices.Contains(info.HardwareIDs, 0x21c) {
		device = 0xa2dc // a BlueField-3
	}
	be.PutUint16(b[28:], device)
	be.PutUint16(b[30:], 0x15b3)
	copy(b[36:52], info.PSID)
	for i, id := range info.HardwareIDs {
		be.PutUint32(b[280+4*i:], id)
	}
	be.PutUint32(b[300:], uint32(size))
	copy(b[448:], v.String())
	copy(b[464:], "An image without firmware")
	copy(b[832:], "TEST")
}
