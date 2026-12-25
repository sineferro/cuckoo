// SPDX-License-Identifier: Apache-2.0

package registers

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/cuckoo/internal/flash"
	"github.com/sineferro/cuckoo/internal/image"
)

var (
	made = image.Info{
		Version: image.Version{Major: 28, Minor: 99, Sub: 1000}, PSID: "SIM0000000001",
		Built: time.Date(2026, 1, 31, 12, 30, 0, 0, time.UTC),
	}
	newer = image.Info{
		Version: image.Version{Major: 28, Minor: 99, Sub: 2000}, PSID: made.PSID, Built: made.Built, HardwareIDs: []uint32{0x218},
	}
	card = Identity{
		Device: 0x1021, Hardware: 0x218, MAC: 0x020011223344, GUID: 0x0200110003223344,
		Name: "SIM-1", Description: "A simulated card",
		Firmware: made, VFs: 2, MaxVFs: 8,
	}
)

type rig struct {
	*Registers
	t    *testing.T
	said *strings.Builder // its log
	dir  string
}

func start(t *testing.T) rig {
	t.Helper()
	dir, said := t.TempDir(), &strings.Builder{}
	f, err := flash.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return rig{New(card, f, slog.New(slog.NewTextHandler(said, nil))), t, said, dir}
}

// ask goes through the mailbox as a tool does.
func (r rig) ask(want Status, id uint16, set bool, data []byte) []byte {
	r.t.Helper()
	m := make([]byte, 0x340)
	be.PutUint16(m, 1<<11|4)
	be.PutUint16(m[4:], id)
	if m[6] = 1; set {
		m[6] = 2
	}
	be.PutUint16(m[16:], uint16(3<<11|(len(data)/4+1)))
	copy(m[20:], data)
	if status := r.Execute(accessRegister, m); status != 0 {
		r.t.Fatalf("mailbox status %d", status)
	}
	if got := Status(m[2] & 0x7f); got != want || m[6]&0x80 == 0 {
		r.t.Fatalf("register %#x: status %#x, want %#x; header % x", id, got, want, m[:20])
	}
	return m[20:][:len(data)]
}

func words(v ...uint32) (b []byte) {
	for _, w := range v {
		b = be.AppendUint32(b, w)
	}
	return b
}

func TestMailbox(t *testing.T) {
	r := start(t)
	m := make([]byte, 0x340)
	if r.Execute(0x1234, m) == 0 {
		t.Error("an unknown command worked")
	}
	if r.Execute(accessRegister, m) == 0 {
		t.Error("a register of no length")
	}
	be.PutUint16(m[16:], 0x340/4-3)
	if r.Execute(accessRegister, m) == 0 {
		t.Error("a register longer than the mailbox")
	}
	r.ask(NoRegister, 0x5004, false, make([]byte, 64))
	for id, at := range registers {
		r.ask(BadParameter, id, false, make([]byte, at.size-4))
	}
	r.ask(NoRegister, abilityRegister, false, make([]byte, 20))
}

func TestIdentity(t *testing.T) {
	b := start(t).ask(OK, 0x9020, false, make([]byte, 160))
	if !bytes.Equal(b[:24], words(0x1021, 1<<16, 0x218, 0, 0x0200, 0x11223344)) {
		t.Errorf("% x", b[:24])
	}
	if !bytes.Equal(b[32:48], words(3<<24|28<<16|99<<8|1000&0xff, 0, 0x01312026, 0x1230)) ||
		!bytes.HasPrefix(b[48:], []byte("SIM0000000001\x00")) {
		t.Errorf("% x", b[32:64])
	}
	if !bytes.Equal(b[68:80], words(28, 99, 1000)) {
		t.Errorf("% x", b[68:80])
	}
}

func TestAbilities(t *testing.T) {
	r := start(t)
	b := r.ask(OK, abilityRegister, false, make([]byte, 72))
	if !bytes.Equal(b[8:24], words(0x1f, 0, 1<<0|1<<4|1<<5|1<<8|1<<12|1<<16|1<<19|1<<20, 0)) {
		t.Errorf("% x", b[8:24])
	}
	if b = r.ask(OK, abilityRegister, false, append(words(2), make([]byte, 68)...)); !bytes.Equal(b[8:], make([]byte, 64)) {
		t.Errorf("another group: % x", b)
	}
}

func TestTimestamp(t *testing.T) {
	r := start(t)
	if b := r.ask(OK, 0x902c, false, words(0, 1, 2, 3, 4)); !bytes.Equal(b, make([]byte, 20)) {
		t.Errorf("% x", b)
	}
	r.ask(BadParameter, 0x902c, true, words(0, 1, 2, 3, 4))
}

func TestDescription(t *testing.T) {
	r := start(t)
	b := r.ask(OK, 0x9064, false, append(words(2, 0, 2<<16, 0), make([]byte, 16)...))
	if string(b[16:]) != "simulated card\x00\x00" || b[7] != 16 {
		t.Errorf("%q", b)
	}
	b = r.ask(OK, 0x9064, false, append(words(1, 0, 99<<16, 0), 1, 2, 3, 4))
	if !bytes.Equal(b[16:], make([]byte, 4)) || b[7] != 5 {
		t.Errorf("past the end: %q", b)
	}
}

func restart(r rig) {
	r.t.Helper()
	if err := r.Restart(); err != nil {
		r.t.Fatal(err)
	}
}

func TestReset(t *testing.T) {
	r := start(t)
	if b := r.ask(OK, 0x9028, false, words(0, 0)); b[6] != 9 || b[7] != 0x40 {
		t.Errorf("% x", b)
	}
	r.ask(BadParameter, 0x9028, true, words(0, 1))
	r.ask(BadParameter, 0x9028, true, words(0, 1<<3)) // one that the card and all drivers do together
	if r.Armed {
		t.Error("by a trigger that is not there")
	}
	if r.ask(OK, 0x9028, true, words(0, 0x40)); !r.Armed {
		t.Error("not armed")
	}
	if restart(r); r.Armed {
		t.Error("armed for ever")
	}
}

func FuzzExecute(f *testing.F) {
	for id := range registers {
		for _, method := range []byte{1, 2} {
			m := make([]byte, 200)
			be.PutUint16(m[4:], id)
			m[6], m[17] = method, 40
			f.Add(uint16(accessRegister), m)
		}
	}
	for _, size := range []uint32{8, 6} { // a download that goes well, and one of no whole words
		m := make([]byte, 200)
		be.PutUint16(m[4:], 0x9063)
		m[6], m[17] = 2, 40
		copy(m[20:], words(0, 0, size, 0, 1, 2))
		f.Add(uint16(accessRegister), m)
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, opcode uint16, in []byte) {
		fl, err := flash.Open(dir)
		if err != nil {
			t.Skip(err)
		}
		defer fl.Close()
		r := New(card, fl, slog.New(slog.DiscardHandler))
		fl.Fail(0) // so that nothing goes to the disk
		r.Burn = Burn{State: downloading, Size: 64}
		m := make([]byte, 0x340)
		copy(m, in)
		r.Execute(opcode, m)
		if len(r.Burn.Incoming) > 64 {
			t.Error("more came in than was to")
		}
	})
}
