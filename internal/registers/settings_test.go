// SPDX-License-Identifier: Apache-2.0

package registers

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setting(header, kind uint32, v ...uint32) []byte {
	return words(append([]uint32{header, kind, 0}, v...)...)
}

func (r rig) value(from, kind uint32, size int) []byte {
	r.t.Helper()
	b := r.ask(OK, 0x9024, false, append(setting(from, kind), make([]byte, size)...))
	if got := int(be.Uint32(b) & lengthMask); got != size {
		r.t.Fatalf("length %d", got)
	}
	return b[12:]
}

func TestSettings(t *testing.T) {
	r := start(t)
	usual, wanted := words(valid, valid|1<<16|2, 0), words(valid, valid|5, 0)
	r.ask(OK, 0x9024, true, setting(12, virtualization, valid, valid|5, 0))
	check := func(when string, current, next []byte) {
		t.Helper()
		if got := r.value(wantCurrent, virtualization, 12); !bytes.Equal(got, current) {
			t.Errorf("%s: current % x", when, got)
		}
		if got := r.value(0, virtualization, 12); !bytes.Equal(got, next) {
			t.Errorf("%s: next % x", when, got)
		}
		if got := r.value(wantDefault, virtualization, 12); !bytes.Equal(got, usual) {
			t.Errorf("%s: default % x", when, got)
		}
	}
	check("set", usual, wanted)
	restart(r)
	check("started", wanted, wanted)
	if r.VFs() != 5 {
		t.Error("VFs", r.VFs())
	}
	r.ask(OK, 0x9025, true, setting(0, virtualization))
	check("forgotten", wanted, usual)
	r.ask(OK, 0x9024, true, setting(12, virtualization, valid, 5, 0))
	restart(r)
	if r.VFs() != 0 {
		t.Error("switched off, and there are VFs")
	}
	r.ask(OK, 0x9033, true, words(0))
	check("all forgotten", words(valid, 5, 0), usual)
}

func TestPortType(t *testing.T) {
	r := start(t)
	r.ask(OK, 0x9024, true, setting(4, linkType, 1<<2))
	if r.InfiniBand() {
		t.Error("before the start")
	}
	if restart(r); !r.InfiniBand() {
		t.Error("after the start")
	}
	r.ask(OK, 0x9024, true, setting(12, virtualization, 1<<31, 5, 0))
	if restart(r); r.VFs() != 0 {
		t.Error("virtual functions of an InfiniBand port")
	}
}

func TestSettingsRefused(t *testing.T) {
	r := start(t)
	for name, b := range map[string][]byte{
		"more VFs than there can be": setting(12, virtualization, valid, valid|9, 0),
		"no such port type":          setting(4, linkType, 3<<2),
		"another length":             setting(8, linkType, 1<<2, 0),
		"one that is fixed":          setting(8, addressAbility, 0, 0),
		"one that is not there":      setting(4, 4711, 0),
	} {
		t.Run(name, func(*testing.T) { r.ask(BadParameter, 0x9024, true, b) })
	}
	r.ask(BadParameter, 0x9024, true, setting(12, virtualization, valid)) // cut short
	r.ask(BadParameter, 0x9024, false, setting(0, virtualization, 0))
	r.ask(BadParameter, 0x9024, false, setting(0, 4711, 0))
	r.ask(BadParameter, 0x9025, true, setting(0, addresses))
	r.flash.Fail(0)
	r.ask(InternalError, 0x9024, true, setting(4, linkType, 1<<2))
	r.ask(InternalError, 0x9025, true, setting(4, linkType))
	r.ask(InternalError, 0x9033, true, words(0))
}

func TestSettingAbilities(t *testing.T) {
	r := start(t)
	for kind, want := range map[uint32]byte{virtualization: 3, addresses: 1, bootROM | 545: 3, bootROMAbility: 1, 4711: 0} {
		if b := r.ask(OK, 0x9030, false, words(kind, 7)); b[7] != want {
			t.Errorf("%d: %d", kind, b[7])
		}
	}
	if b := r.ask(OK, 0x9034, false, words(0)); b[3] != 3 {
		t.Errorf("% x", b)
	}
}

// A tool is only told that a write failed. Whoever runs the card hears why, once until a write works again, and hears nothing of
// a fault that was asked for. A directory in the way is a disk that takes nothing.
func TestFlashThatCannotBeWritten(t *testing.T) {
	r := start(t)
	path := filepath.Join(r.dir, "flash.json.new")
	set := func(want Status) { r.ask(want, 0x9024, true, setting(4, linkType, 1<<2)) }
	want := func(when string, lines int) {
		t.Helper()
		if s := r.said.String(); strings.Count(s, "\n") != lines || strings.Count(s, "level=ERROR") != lines ||
			strings.Count(s, path+":") != lines {
			t.Errorf("%s: want %d errors with %s, have\n%s", when, lines, path, s)
		}
	}
	block := func() {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r.flash.Fail(0)
	set(InternalError)
	want("the fault", 0)
	r.flash.Restore()

	block()
	set(InternalError)
	want("a full disk", 1)
	r.ask(InternalError, 0x9025, true, setting(4, linkType))
	r.ask(InternalError, 0x9033, true, words(0))
	want("still full", 1)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	set(OK)
	block()
	r.update(0, step{lockHandle, 0, 0, locked})
	r.update(0, step{updateImage, 8, flashEraseError, idle})
	want("full again", 2)
}

// The numbers and the bits are those that tools have for INTERNAL_CPU_MODEL and INTERNAL_CPU_OFFLOAD_ENGINE.
func TestMode(t *testing.T) {
	r := start(t)
	r.id.Computer = true
	check := func(when string, v []byte, now, next bool) {
		t.Helper()
		if got := r.value(0, 12, 16); !bytes.Equal(got, v) || r.Direct() != now || r.NextDirect() != next {
			t.Errorf("%s: % x, %v and next %v", when, got, r.Direct(), r.NextDirect())
		}
	}
	check("new", words(1, 0, 0, 0), false, false)
	r.ask(OK, 0x9024, true, setting(16, 12, 0x101, 0, 0, 0))
	check("set by a tool", words(0x101, 0, 0, 0), false, true)
	restart(r)
	check("started", words(0x101, 0, 0, 0), true, true)
	if err := r.SetDirect(false); err != nil {
		t.Fatal(err)
	}
	check("set back", words(1, 0, 0, 0), true, false)
	r.id.Direct = true
	r.ask(OK, 0x9025, true, setting(0, 12))
	check("forgotten, and the file says so", words(0x101, 0, 0, 0), true, true)
	if got := r.value(0, 13, 16); !bytes.Equal(got, words(1<<30|1<<25, 0, 0, 0)) {
		t.Errorf("abilities % x", got)
	}
	r.ask(BadParameter, 0x9024, true, setting(16, 12, 0, 0, 0, 0))      // a computer apart from the card
	r.ask(BadParameter, 0x9024, true, setting(16, 12, 1<<4|1, 0, 0, 0)) // what it does not claim
	r.ask(BadParameter, 0x9024, true, setting(4, linkType, infiniBand))
}

func TestModeOfACardWithoutAComputer(t *testing.T) {
	r := start(t)
	r.ask(BadParameter, 0x9024, false, setting(0, 12, 0, 0, 0, 0))
	r.ask(BadParameter, 0x9024, true, setting(16, 12, 0x101, 0, 0, 0))
	r.ask(BadParameter, 0x9025, true, setting(0, 12))
	if b := r.ask(OK, 0x9030, false, words(12, 0)); b[7] != 0 {
		t.Error("abilities", b[7])
	}
}
