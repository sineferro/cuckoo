// SPDX-License-Identifier: Apache-2.0

// Package pci is the configuration space of a function: its registers with what may be written to each, its capabilities, its
// vital product data and its errors.
package pci

import (
	"encoding/binary"
	"errors"
	"maps"
	"slices"
)

// Size is that of a PCI Express configuration space.
const Size = 4096

// Where the capabilities are.
const (
	power   = 0x40
	vpd     = 0x48
	express = 0x60
	msix    = 0x9c
	Vendor  = 0xc0 // the vendor's own, whose registers belong to another package
	aer     = 0x100
	serial  = 0x150
	sriov   = 0x180 // an emulator adds its own after this one, so it is the last

	VendorSize = 0x18
)

// Where the MSI-X tables are in the first BAR, before the pages that a driver rings doorbells in. An emulator keeps them itself.
const (
	msixTable   = 0x2000
	msixPending = 0x3000
)

var le = binary.LittleEndian

// Function is what a configuration space tells of a function.
type Function struct {
	Vendor, Device, SubsystemVendor, Subsystem uint16
	Revision                                   uint8
	Class                                      uint32
	BARs                                       []BAR  // by their registers; the one behind a wide one is empty
	Vectors                                    int    // 0 is a function that interrupts nobody
	Speed, Width                               int    // of the link, at best
	Serial                                     uint64 // 0 is none
	VPD                                        []byte
	VendorSpecific                             bool
	VFs                                        *VFs
}

// BAR is a range of addresses that a function asks for. One of no size is not there.
type BAR struct {
	Size         uint64
	Wide         bool // of 64 bits, in two registers
	Prefetchable bool
}

// VFs are the virtual functions of a function.
type VFs struct {
	Count  int
	Device uint16
	BAR    uint64
}

// Space is a configuration space.
type Space struct {
	Bytes [Size]byte
	write [Size]byte // which bits a write changes
	clear [Size]byte // which bits a written 1 clears
	vpd   []byte
	speed int
	width int
}

func (s *Space) set16(at int, v, write uint16) {
	le.PutUint16(s.Bytes[at:], v)
	le.PutUint16(s.write[at:], write)
}

func (s *Space) set32(at int, v, write uint32) {
	le.PutUint32(s.Bytes[at:], v)
	le.PutUint32(s.write[at:], write)
}

// New makes the space as it is after a reset.
func New(f Function) *Space {
	s := &Space{vpd: f.VPD, speed: f.Speed, width: f.Width}
	s.set16(0, f.Vendor, 0)
	s.set16(2, f.Device, 0)
	s.set16(4, 0, 0x0546) // memory, bus mastering, parity, SERR, no INTx
	const hasCapabilities = 0x10
	s.set16(6, hasCapabilities, 0)
	le.PutUint16(s.clear[6:], 0xf900)
	s.set32(8, f.Class<<8|uint32(f.Revision), 0)
	s.set32(0xc, 0, 0xff)
	for i, b := range f.BARs {
		if b.Size > 0 {
			s.bar(0x10+4*i, b)
		}
	}
	s.set16(0x2c, f.SubsystemVendor, 0)
	s.set16(0x2e, f.Subsystem, 0)
	s.set32(0x3c, 0, 0xff)

	next := 0x34
	capability := func(at int, id byte) {
		s.Bytes[next] = byte(at)
		s.Bytes[at] = id
		next = at + 1
	}
	capability(express, 0x10)
	s.express()
	if f.VPD != nil {
		capability(vpd, 0x03)
	}
	if f.Vectors > 0 {
		capability(msix, 0x11)
		s.set16(msix+2, uint16(f.Vectors-1), 0xc000)
		s.set32(msix+4, msixTable, 0)
		s.set32(msix+8, msixPending, 0)
	}
	if f.VendorSpecific {
		capability(Vendor, 0x09)
		s.Bytes[Vendor+2] = VendorSize
	}
	capability(power, 0x01)
	const keepsStateInD3 = 1 << 3
	s.set16(power+2, 3, 0)
	s.set16(power+4, keepsStateInD3, 3)

	s.extended(f)
	return s
}

func (s *Space) bar(at int, b BAR) {
	const wide, prefetchable = 1 << 2, 1 << 3
	kind := uint32(0)
	if b.Prefetchable {
		kind |= prefetchable
	}
	if b.Wide {
		kind |= wide
		s.set32(at+4, 0, uint32(-b.Size>>32))
	}
	s.set32(at, kind, uint32(-b.Size))
}

func (s *Space) express() {
	const version, functionReset, roleBased = 2, 1 << 28, 1 << 15
	s.set16(express+2, version, 0)
	s.set32(express+4, functionReset|roleBased|0xfe2, 0) // payloads of up to 512 bytes, and any latency
	s.set16(express+8, 0x2810, 0x7fff)
	le.PutUint16(s.clear[express+0xa:], 0xf)
	s.set32(express+0xc, uint32(s.speed|s.width<<4), 0)
	s.set16(express+0x10, 0, 0x0fcb)
	s.set32(express+0x24, 0x1f, 0) // completion timeouts of every range
	s.set16(express+0x28, 0, 0x7fff)
	s.set32(express+0x2c, 1<<(s.speed+1)-2, 0)
	s.set16(express+0x30, uint16(s.speed), 0xffff)
	s.SetLink(0, 0)
}

func (s *Space) extended(f Function) {
	last := 0
	capability := func(at, id, version int) {
		if last != 0 {
			s.set32(last, le.Uint32(s.Bytes[last:])|uint32(at)<<20, 0)
		}
		s.set32(at, uint32(id|version<<16), 0)
		last = at
	}
	capability(aer, 0x01, 2)
	le.PutUint32(s.clear[aer+uncorrectableStatus:], 0xffffffff)
	s.set32(aer+8, 0, 0x07fff030)
	s.set32(aer+0xc, 0x00462030, 0x07fff030) // which are fatal: the specification's defaults
	le.PutUint32(s.clear[aer+correctableStatus:], 0xffffffff)
	s.set32(aer+0x14, 0x2000, 0xf1c1)
	s.set32(aer+0x18, 0, 0x140)
	if f.Serial != 0 {
		capability(serial, 0x03, 1)
		s.set32(serial+4, uint32(f.Serial), 0)
		s.set32(serial+8, uint32(f.Serial>>32), 0)
	}
	if f.VFs == nil {
		return
	}
	capability(sriov, 0x10, 1)
	s.set16(sriov+8, 0, 0x19)
	s.set16(sriov+0xc, uint16(f.VFs.Count), 0)
	s.set16(sriov+0xe, uint16(f.VFs.Count), 0)
	s.set16(sriov+0x10, 0, 0xffff)
	s.set16(sriov+0x14, 1, 0) // the first follows its physical function, and each the one before
	s.set16(sriov+0x16, 1, 0)
	s.set16(sriov+0x1a, f.VFs.Device, 0)
	s.set32(sriov+0x1c, 0x7ff, 0)
	s.set32(sriov+0x20, 1, 0x7ff)
	s.bar(sriov+0x24, BAR{f.VFs.BAR, true, true})
}

// Master tells if the function may reach the machine's memory, and interrupt it: it is the bus's master, and has its power.
func (s *Space) Master() bool {
	const master, off = 1 << 2, 3
	return s.Bytes[4]&master != 0 && s.Bytes[power+4]&off == 0
}

// Read gives what is at an offset. The two are inside the space.
func (s *Space) Read(offset uint64, p []byte) { copy(p, s.Bytes[offset:]) }

// Write is a write by the machine. It tells whether that asks for a reset of the function, which is the caller's to do.
func (s *Space) Write(offset uint64, p []byte) (reset bool) {
	for i, v := range p {
		at := int(offset) + i
		b := s.Bytes[at]
		b = b&^s.write[at] | v&s.write[at]
		s.Bytes[at] = b &^ (v & s.clear[at])
		reset = reset || at == express+9 && v&0x80 != 0
		if at == vpd+3 && s.Bytes[vpd] == 0x03 {
			s.readVPD(uint16(v)<<8 | uint16(s.vpdLow(offset, p)))
		}
	}
	return reset
}

// vpdLow is the low byte of the address in a write that has its high byte.
func (s *Space) vpdLow(offset uint64, p []byte) byte {
	if i := vpd + 2 - int(offset); i >= 0 {
		return p[i]
	}
	return s.Bytes[vpd+2]
}

func (s *Space) readVPD(address uint16) {
	const done = 0x8000
	if address&done != 0 {
		le.PutUint16(s.Bytes[vpd+2:], address) // a write, and there is nothing to write to: a tool times out on the flag
		return
	}
	var data [4]byte
	if int(address) < len(s.vpd) {
		copy(data[:], s.vpd[address:])
	}
	copy(s.Bytes[vpd+4:], data[:])
	le.PutUint16(s.Bytes[vpd+2:], address|done)
}

// SetLink has the link run at a speed and width, 0 being the best.
func (s *Space) SetLink(speed, width int) {
	if speed == 0 {
		speed = s.speed
	}
	if width == 0 {
		width = s.width
	}
	const commonClock = 1 << 12
	s.set16(express+0x12, uint16(speed|width<<4|commonClock), 0)
}

const (
	uncorrectableStatus = 4
	correctableStatus   = 0x10
)

// errorBits has the names of the errors that a function can report, to their bits. The uncorrectable have theirs above the
// correctable.
var errorBits = map[string]int{
	"receiver-error": 0, "bad-tlp": 6, "bad-dllp": 7, "replay-rollover": 8, "replay-timeout": 12,

	"data-link": 32 + 4, "surprise-down": 32 + 5, "poisoned-tlp": 32 + 12, "flow-control": 32 + 13, "completion-timeout": 32 + 14,
	"completer-abort": 32 + 15, "unexpected-completion": 32 + 16, "receiver-overflow": 32 + 17, "malformed-tlp": 32 + 18,
	"ecrc": 32 + 19, "unsupported-request": 32 + 20,
}

// Errors are their names, in the order of their bits: those that are correctable, and the others.
func Errors() (correctable, uncorrectable []string) {
	for _, name := range slices.SortedFunc(maps.Keys(errorBits), func(a, b string) int { return errorBits[a] - errorBits[b] }) {
		if errorBits[name] < 32 {
			correctable = append(correctable, name)
		} else {
			uncorrectable = append(uncorrectable, name)
		}
	}
	return correctable, uncorrectable
}

// ErrUnknown is an error that no function reports.
var ErrUnknown = errors.New("no such PCI Express error")

// KeepErrors takes over what a reset leaves alone: the errors of the function before it, with their masks.
func (s *Space) KeepErrors(from *Space) { copy(s.Bytes[aer+4:serial], from.Bytes[aer+4:serial]) }

// Raise records an error in the function's registers, as its link or its transactions would.
func (s *Space) Raise(name string) error {
	bit, known := errorBits[name]
	if !known {
		return ErrUnknown
	}
	const correctable, nonFatal, fatal = 1, 2, 4
	status, kind := aer+correctableStatus, byte(correctable)
	if bit >= 32 {
		bit -= 32
		status, kind = aer+uncorrectableStatus, nonFatal
		if le.Uint32(s.Bytes[aer+0xc:])>>bit&1 != 0 {
			kind = fatal
		}
		if le.Uint32(s.Bytes[status:]) == 0 {
			s.Bytes[aer+0x18] = s.Bytes[aer+0x18]&^0x1f | byte(bit) // the first error since they were cleared
		}
	}
	le.PutUint32(s.Bytes[status:], le.Uint32(s.Bytes[status:])|1<<bit)
	s.Bytes[express+0xa] |= kind
	return nil
}
