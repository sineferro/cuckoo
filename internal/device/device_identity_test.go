// SPDX-License-Identifier: Apache-2.0

package device

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/pcitext"
	"github.com/sineferro/cuckoo/internal/state"
	"github.com/sineferro/cuckoo/internal/vfiouser"
)

const otherPart = "SIM-CX7-9X"

var (
	fileUnit  = cardfile.Unit{SerialNumber: "SIM0000001", MAC: 0x020000007101, GUID: 0x0200000300007101}
	otherUnit = cardfile.Unit{SerialNumber: "SIM0000009", MAC: 0x020000007109, GUID: 0x0200000300007109,
		NodeGUID: 0x0200000300007108}
)

func (r *rig) identify(part string, unit cardfile.Unit) {
	r.t.Helper()
	if err := r.Identify(part, unit); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) product() string {
	const address, data = 0x48, 0x4c
	var b []byte
	for at := range uint32(64) {
		r.put(0, config, address, at*4<<16)
		b = le.AppendUint32(b, r.get(0, config, data))
	}
	return string(b)
}

// shows looks at all that a machine, a tool and the operator read of the card, and at what the adapter was given.
func (r *rig) shows(part string, unit cardfile.Unit) {
	r.t.Helper()
	product := r.product()
	for key, value := range map[string]string{"PN": part, "SN": unit.SerialNumber} {
		if !strings.Contains(product, key+string(rune(len(value)))+value) {
			r.t.Errorf("no %s of %s in %q", key, value, product)
		}
	}
	const serial = 0x154
	if got := uint64(r.get(0, config, serial+4))<<32 | uint64(r.get(0, config, serial)); got != uint64(unit.GUID) {
		r.t.Errorf("the serial number of PCI Express is %x", got)
	}
	for n, a := range r.adapters[:2] {
		id := make([]byte, 80)
		if status := a.place.Access(0x9020, false, id); status != 0 || be.Uint64(id[16:]) != uint64(unit.MAC) {
			r.t.Errorf("function %d: status %d, the register has %x", n, status, id[16:24])
		}
	}
	setting := make([]byte, 12+16)
	be.PutUint32(setting[4:], 2)
	r.adapters[0].place.Access(0x9024, false, setting)
	if mac, guid := be.Uint64(setting[12:]), be.Uint64(setting[20:]); mac != uint64(unit.MAC) || guid != uint64(unit.GUID) {
		r.t.Errorf("the settings have %x and %x", mac, guid)
	}
	s := r.Status()
	if (cardfile.Unit{SerialNumber: s.SerialNumber, MAC: s.MAC, GUID: s.GUID, NodeGUID: s.NodeGUID}) != unit {
		r.t.Errorf("the status has %+v", s)
	}
}

func TestIdentity(t *testing.T) {
	r := start(t, t.TempDir())
	r.identify(otherPart, otherUnit)
	r.attach().shows(otherPart, otherUnit)
	is := otherUnit
	if a := r.adapters[0]; a.mac != uint64(is.MAC) || a.guid != uint64(is.GUID) || a.node != uint64(is.NodeGUID) {
		t.Errorf("the adapter has %x, %x and %x", a.mac, a.guid, a.node)
	}
	r.PowerCycle()
	r.shows(otherPart, otherUnit)

	r.Functions()[0].Detach()
	r.identify("", cardfile.Unit{MAC: fileUnit.MAC}) // and the rest stays
	kept := otherUnit
	kept.MAC = fileUnit.MAC
	r.attach().shows(otherPart, kept)
	if a := r.adapters[0]; a.node != uint64(otherUnit.NodeGUID) {
		t.Errorf("the adapter has the node %x", a.node)
	}
}

// It is the identity and nothing else, and a program that is started again has its file's.
func TestWhatTheIdentityLeaves(t *testing.T) {
	dir := t.TempDir()
	r := start(t, dir).attach()
	r.setVFs(5)
	if err := r.SetLink(pcitext.Link{Speed: 3, Width: 8}); err != nil {
		t.Fatal(err)
	}
	r.FailFlash(7)
	r.Functions()[0].Detach()
	r.identify(otherPart, otherUnit)
	r.attach()
	if s := r.Status(); s.Settings != 1 || s.VFs != 5 || s.Link != (pcitext.Link{Speed: 3, Width: 8}) || s.FlashAfter != 7 {
		t.Errorf("%+v", s)
	}
	r.flash.Close()
	again := start(t, dir).attach()
	again.shows("SIM-CX7-1E", fileUnit)
	if again.Status().VFs != 5 {
		t.Error("the settings are gone")
	}
}

// A card that a machine has stays the one that it is, whichever of its functions that is.
func TestIdentityWhileAttached(t *testing.T) {
	for n := range 2 {
		r := start(t, t.TempDir())
		f := r.Functions()[n]
		f.Attach(&vfiouser.Host{})
		for name, c := range map[string]struct {
			part string
			unit cardfile.Unit
		}{
			"a part number":   {otherPart, cardfile.Unit{}},
			"a serial number": {"", cardfile.Unit{SerialNumber: otherUnit.SerialNumber}},
			"a MAC":           {"", cardfile.Unit{MAC: otherUnit.MAC}},
			"a GUID":          {"", cardfile.Unit{GUID: otherUnit.GUID}},
			"a node GUID":     {"", cardfile.Unit{NodeGUID: otherUnit.NodeGUID}},
		} {
			if err := r.Identify(c.part, c.unit); !errors.Is(err, pcitext.ErrAttached) {
				t.Errorf("function %d, %s: %v", n, name, err)
			}
		}
		r.adapters[0].renamed = func() { t.Error("the adapter was told of the same identity") }
		r.identify("SIM-CX7-1E", fileUnit)
		r.identify("", cardfile.Unit{})
		r.adapters[0].renamed = nil
		if s := r.Status(); s.SerialNumber != fileUnit.SerialNumber || r.adapters[0].mac != 0 {
			t.Errorf("%+v", s)
		}
		f.Detach()
		r.identify(otherPart, otherUnit)
	}
}

func TestIdentityThatIsWrong(t *testing.T) {
	r := start(t, t.TempDir())
	for want, c := range map[string]struct {
		part string
		unit cardfile.Unit
	}{
		"/unit/mac: a multicast address": {otherPart, cardfile.Unit{SerialNumber: "SIM0000009", MAC: 1 << 40}},
		"/unit/serialNumber: wants 1":    {otherPart, cardfile.Unit{SerialNumber: "SIM\n"}},
		"/partNumber: wants 1":           {strings.Repeat("9", 256), otherUnit},
	} {
		if err := r.Identify(c.part, c.unit); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%v, not %s", err, want)
		}
	}
	r.attach().shows("SIM-CX7-1E", fileUnit)
}

// A machine that comes or goes while the card becomes another one finds one of the two, and not half of each.
func TestIdentityWhileAMachineComesAndGoes(t *testing.T) {
	r := start(t, t.TempDir())
	first, asked := r.adapters[0], 0
	first.attaching = func() {
		asked++
		if err := r.Identify(otherPart, otherUnit); !errors.Is(err, pcitext.ErrAttached) {
			t.Error("the adapter has a machine already:", err)
		}
	}
	r.attach().shows("SIM-CX7-1E", fileUnit)
	done := make(chan error, 1)
	first.detaching = func() {
		asked++
		go func() { done <- r.Identify(otherPart, otherUnit) }()
	}
	r.Functions()[0].Detach()
	if err := <-done; err != nil {
		t.Error("it does not wait for the machine to be gone:", err)
	}
	first.attaching = nil
	first.renamed = func() {
		asked++
		if !r.mu.TryLock() {
			t.Fatal("the adapter is asked with the card locked")
		}
		r.mu.Unlock()
		if slices.ContainsFunc(r.Functions(), func(f *Function) bool { return f.run.TryLock() }) {
			t.Error("a machine can come between the card and its adapter")
		}
	}
	r.identify("SIM-CX7-1E", fileUnit)
	last := fileUnit
	last.NodeGUID = otherUnit.NodeGUID // which the file does not have
	if r.attach().shows("SIM-CX7-1E", last); asked != 3 {
		t.Errorf("%d of 3 were asked", asked)
	}
}

// The machine has read the identity, and its driver keeps it. So a state goes on with that card alone.
func TestSnapshotOfAnotherIdentity(t *testing.T) {
	r := start(t, t.TempDir())
	r.identify(otherPart, otherUnit)
	r.attach()
	b, err := r.Functions()[0].Save()
	if err != nil {
		t.Fatal(err)
	}
	but := func(change func(*cardfile.Unit)) cardfile.Unit {
		unit := otherUnit
		change(&unit)
		return unit
	}
	for name, c := range map[string]struct {
		part string
		unit cardfile.Unit
		fits bool
	}{
		"the same":              {otherPart, otherUnit, true},
		"the file's":            {"", cardfile.Unit{}, false},
		"another part number":   {"SIM", otherUnit, false},
		"another serial number": {otherPart, but(func(u *cardfile.Unit) { u.SerialNumber = "SIM" }), false},
		"another MAC":           {otherPart, but(func(u *cardfile.Unit) { u.MAC = 0 }), false},
		"another GUID":          {otherPart, but(func(u *cardfile.Unit) { u.GUID = 0 }), false},
		"another node GUID":     {otherPart, but(func(u *cardfile.Unit) { u.NodeGUID++ }), false},
		"no node GUID":          {otherPart, but(func(u *cardfile.Unit) { u.NodeGUID = 0 }), false},
	} {
		o := start(t, t.TempDir())
		o.identify(c.part, c.unit)
		o.attach()
		if err := o.Functions()[0].Load(b); (err == nil) != c.fits || err != nil && !errors.Is(err, state.Err) {
			t.Errorf("%s: %v", name, err)
		} else if c.fits {
			o.shows(otherPart, otherUnit)
		}
	}
}

// States of v0.1 have only the name and the serial number of the card.
func TestSnapshotWithTheShortName(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	of := func(name string) []byte {
		b, err := state.Encode(stateVersion, saved{Card: name, Space: r.Functions()[0].space.Bytes, Shared: &shared{}})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if err := r.Functions()[0].Load(of("SIM-CX7-1E SIM0000001")); err != nil {
		t.Error(err)
	}
	if err := r.Functions()[0].Load(of("SIM-CX7-1E SIM0000009")); !errors.Is(err, state.Err) {
		t.Error(err)
	}
	if b, err := r.Functions()[0].Save(); err != nil || !bytes.Contains(b, []byte("SIM0000001 SIM-CX7-1E 02:00")) {
		t.Error("the state does not say which card it is of", err)
	}
}
