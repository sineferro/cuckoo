// SPDX-License-Identifier: Apache-2.0

package pci

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

var full = Function{
	Vendor: 0x15b3, Device: 0x1021, SubsystemVendor: 0x15b3, Subsystem: 0x40, Revision: 1, Class: 0x020000,
	BARs: []BAR{{32 << 20, true, true}}, Vectors: 64, Speed: 5, Width: 16, Serial: 0x0011223344556677,
	VPD: VPD("A card", []Field{{"PN", "P-1"}, {"SN", "S-1"}}), VendorSpecific: true,
	VFs: &VFs{Count: 8, Device: 0x101e, BAR: 2 << 20},
}

func (s *Space) get(at, n int) (v uint32) {
	var b [4]byte
	s.Read(uint64(at), b[:n])
	return le.Uint32(b[:])
}

func (s *Space) put(at, n int, v uint32) bool {
	return s.Write(uint64(at), le.AppendUint32(nil, v)[:n])
}

func walk(t *testing.T, s *Space) (plain, extended []uint32) {
	t.Helper()
	for at := s.get(0x34, 1); at != 0; at = s.get(int(at)+1, 1) {
		if plain = append(plain, s.get(int(at), 1)); len(plain) > 20 {
			t.Fatal("a loop")
		}
	}
	for at := 0x100; at != 0; at = int(s.get(at, 4) >> 20) {
		if extended = append(extended, s.get(at, 2)); len(extended) > 20 {
			t.Fatal("a loop")
		}
	}
	return plain, extended
}

func TestCapabilities(t *testing.T) {
	plain, extended := walk(t, New(full))
	if !reflect.DeepEqual(plain, []uint32{0x10, 3, 0x11, 9, 1}) || !reflect.DeepEqual(extended, []uint32{1, 3, 0x10}) {
		t.Errorf("%x %x", plain, extended)
	}
	vf := full
	vf.VPD, vf.Serial, vf.VendorSpecific, vf.VFs = nil, 0, false, nil
	plain, extended = walk(t, New(vf))
	if !reflect.DeepEqual(plain, []uint32{0x10, 0x11, 1}) || !reflect.DeepEqual(extended, []uint32{1}) {
		t.Errorf("%x %x", plain, extended)
	}
}

func TestRegisters(t *testing.T) {
	s := New(full)
	for _, c := range []struct {
		name        string
		at, n       int
		want, after uint32 // after a write of all ones
	}{
		{"vendor and device", 0, 4, 0x102115b3, 0x102115b3},
		{"command", 4, 2, 0, 0x546},
		{"class and revision", 8, 4, 0x02000001, 0x02000001},
		{"BAR", 0x10, 4, 0xc, 0xfe00000c},
		{"BAR, high", 0x14, 4, 0, 0xffffffff},
		{"subsystem", 0x2c, 4, 0x004015b3, 0x004015b3},
		{"MSI-X control", 0x9e, 2, 63, 0xc03f},
		{"power state", 0x44, 2, 8, 11},
		{"link capability", 0x6c, 2, 0x105, 0x105},
		{"link status", 0x72, 2, 0x1105, 0x1105},
		{"link speeds", 0x8c, 4, 0x3e, 0x3e},
		{"serial number", 0x154, 4, 0x44556677, 0x44556677},
		{"serial number, high", 0x158, 4, 0x00112233, 0x00112233},
		{"VFs, first and at most", 0x18c, 4, 0x00080008, 0x00080008},
		{"VFs wanted", 0x190, 2, 0, 0xffff},
		{"VF offset and stride", 0x194, 4, 0x00010001, 0x00010001},
		{"VF device", 0x19a, 2, 0x101e, 0x101e},
		{"VF BAR", 0x1a4, 4, 0xc, 0xffe0000c},
		{"room for an emulator's own", 0x1c0, 4, 0, 0},
	} {
		if got := s.get(c.at, c.n); got != c.want {
			t.Errorf("%s: %#x, want %#x", c.name, got, c.want)
		}
		s.put(c.at, c.n, 0xffffffff)
		if got := s.get(c.at, c.n); got != c.after {
			t.Errorf("%s: %#x after a write, want %#x", c.name, got, c.after)
		}
	}
}

// A range tells its size by the bits that take no write, and its kind by the lowest four.
func TestRanges(t *testing.T) {
	few := full
	few.BARs = []BAR{{Size: 16 << 20}, {64 << 30, true, true}, {},
		{Size: 4 << 10, Prefetchable: true}, {Size: 8 << 10, Wide: true}}
	s := New(few)
	for i, c := range []struct{ before, after uint32 }{
		{0, 0xff000000}, {0xc, 0xc}, {0, 0xfffffff0}, {8, 0xfffff008}, {4, 0xffffe004}, {0, 0xffffffff},
	} {
		at := 0x10 + 4*i
		before := s.get(at, 4)
		if s.put(at, 4, 0xffffffff); before != c.before || s.get(at, 4) != c.after {
			t.Errorf("register %d: %#x, and %#x after a write", i, before, s.get(at, 4))
		}
	}
}

// Without vectors there is no table for them, which would be in a range that may not be there.
func TestNoInterrupts(t *testing.T) {
	few := full
	few.Vectors = 0
	if plain, _ := walk(t, New(few)); !reflect.DeepEqual(plain, []uint32{0x10, 3, 9, 1}) {
		t.Errorf("%x", plain)
	}
}

func TestMaster(t *testing.T) {
	s := New(full)
	for _, c := range []struct {
		at   int
		v    uint32
		want bool
	}{{4, 2, false}, {4, 6, true}, {0x44, 3, false}, {0x44, 0, true}, {4, 0, false}} {
		if s.put(c.at, 2, c.v); s.Master() != c.want {
			t.Errorf("%#x at %#x: %v", c.v, c.at, !c.want)
		}
	}
}

func TestFunctionReset(t *testing.T) {
	s := New(full)
	if s.put(0x68, 2, 0x7fff) {
		t.Error("no reset was asked for")
	}
	if !s.put(0x68, 2, 0x8000) || !s.put(0x68, 4, 0x8000) || !s.put(0x69, 1, 0x80) {
		t.Error("a reset was asked for")
	}
	if got := s.get(0x68, 2); got != 0 {
		t.Errorf("the bit reads %#x", got)
	}
}

func TestVPD(t *testing.T) {
	const text = "\x82\x06\x00A card\x90\x13\x00PN\x03P-1SN\x03S-1RV\x04\x8a\x00\x00\x00x"
	if string(full.VPD) != text {
		t.Fatalf("%q", full.VPD)
	}
	for _, name := range []string{"a", "bb", "ccc", "dddd"} {
		b, sum := VPD(name, []Field{{"SN", "1"}}), byte(0)
		checked, spare, _ := bytes.Cut(b, []byte("RV"))
		for _, v := range append(bytes.Clone(checked), 'R'+'V', spare[0], spare[1]) {
			sum += v
		}
		if len(b)%4 != 0 || sum != 0 || int(spare[0]) != len(spare)-2 || len(spare) > 6 {
			t.Errorf("%s: %q", name, b)
		}
	}

	s := New(full)
	var got []byte
	for at := range (len(full.VPD) + 3) / 4 {
		s.put(0x4a, 2, uint32(4*at))
		if v := s.get(0x4a, 2); v != uint32(4*at)|0x8000 {
			t.Fatalf("address %#x", v)
		}
		got = le.AppendUint32(got, s.get(0x4c, 4))
	}
	if !bytes.Equal(got[:len(full.VPD)], full.VPD) {
		t.Errorf("%q", got)
	}
	s.put(0x4a, 2, 0x7ffc)
	if v := s.get(0x4c, 4); v != 0 {
		t.Errorf("past the end: %#x", v)
	}
	fresh := New(full)
	fresh.put(0x4a, 2, 0x8004)
	if v := fresh.get(0x4a, 2); v != 0x8004 {
		t.Errorf("a write is told as done: %#x", v)
	}
	s.put(0x48, 4, 0x0004_0000)
	if v := s.get(0x4c, 4); v != le.Uint32(full.VPD[4:]) {
		t.Errorf("by a write of the whole register: %#x", v)
	}
	if s.put(0x4a, 2, 0x8004); s.get(0x4c, 4) != le.Uint32(full.VPD[4:]) {
		t.Errorf("a write took the data for a read: %#x", s.get(0x4c, 4))
	}
}

func TestLink(t *testing.T) {
	s := New(full)
	s.SetLink(3, 8)
	if got := s.get(0x72, 2); got != 0x1083 {
		t.Errorf("%#x", got)
	}
	if got := s.get(0x6c, 2); got != 0x105 {
		t.Errorf("what it can do has changed: %#x", got)
	}
	s.SetLink(0, 0)
	if got := s.get(0x72, 2); got != 0x1105 {
		t.Errorf("%#x", got)
	}
}

// The bits are those of the specification's two status registers.
func TestErrorBits(t *testing.T) {
	const correctable, uncorrectable = 0x110, 0x104
	bits := map[string][2]int{
		"receiver-error": {correctable, 0}, "bad-tlp": {correctable, 6}, "bad-dllp": {correctable, 7},
		"replay-rollover": {correctable, 8}, "replay-timeout": {correctable, 12},

		"data-link": {uncorrectable, 4}, "surprise-down": {uncorrectable, 5}, "poisoned-tlp": {uncorrectable, 12},
		"flow-control": {uncorrectable, 13}, "completion-timeout": {uncorrectable, 14}, "completer-abort": {uncorrectable, 15},
		"unexpected-completion": {uncorrectable, 16}, "receiver-overflow": {uncorrectable, 17},
		"malformed-tlp": {uncorrectable, 18}, "ecrc": {uncorrectable, 19}, "unsupported-request": {uncorrectable, 20},
	}
	first, others := Errors()
	if len(first)+len(others) != len(bits) {
		t.Error(first, others)
	}
	for _, name := range append(first, others...) {
		s := New(full)
		if err := s.Raise(name); err != nil || s.get(bits[name][0], 4) != 1<<bits[name][1] {
			t.Errorf("%s: %#x, %v", name, s.get(bits[name][0], 4), err)
		}
	}
}

func TestErrors(t *testing.T) {
	for _, c := range []struct {
		name          string
		status        int
		bit, reported uint32
	}{
		{"bad-tlp", 0x110, 1 << 6, 1}, {"completion-timeout", 0x104, 1 << 14, 2}, {"malformed-tlp", 0x104, 1 << 18, 4},
	} {
		s := New(full)
		if err := s.Raise(c.name); err != nil {
			t.Fatal(err)
		}
		if got := s.get(c.status, 4); got != c.bit {
			t.Errorf("%s: status %#x", c.name, got)
		}
		if got := s.get(0x6a, 2); got != c.reported {
			t.Errorf("%s: device status %#x", c.name, got)
		}
		s.put(c.status, 4, ^c.bit)
		if s.get(c.status, 4) != c.bit {
			t.Errorf("%s: cleared by a 0", c.name)
		}
		s.put(c.status, 4, c.bit)
		s.put(0x6a, 2, c.reported)
		if got := fmt.Sprint(s.get(c.status, 4), s.get(0x6a, 2)); got != "0 0" {
			t.Errorf("%s: %s left", c.name, got)
		}
	}
	s, after := New(full), New(full)
	_, _ = s.Raise("ecrc"), s.Raise("poisoned-tlp")
	if got := s.get(0x118, 4) & 0x1f; got != 19 {
		t.Error("first error", got)
	}
	if after.KeepErrors(s); after.get(0x104, 4) != 1<<19|1<<12 || after.get(0x6a, 2) != 0 {
		t.Errorf("kept over a reset: %#x %#x", after.get(0x104, 4), after.get(0x6a, 2))
	}
	if err := s.Raise("spilt-coffee"); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
}
