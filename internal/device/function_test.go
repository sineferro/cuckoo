// SPDX-License-Identifier: Apache-2.0

package device

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/files/sealed/sealedtest"
	"github.com/sineferro/libhootl/pcie/configspace"
	"github.com/sineferro/libhootl/pcie/vfiouser"
	"github.com/sineferro/libhootl/testing/await"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/flash"
	"github.com/sineferro/cuckoo/internal/gateway"
	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/image/imagetest"
	"github.com/sineferro/cuckoo/internal/pcitext"
	"github.com/sineferro/cuckoo/internal/savedtest"
	"github.com/sineferro/cuckoo/internal/state"
)

func TestSavedForm(t *testing.T) {
	sealedtest.Gob[saved](t, "testdata/saved.txt", stateVersion, map[string]string{
		"flash.Contents.Pending":  "an image is saved as its own bytes, whose form its version tells",
		"flash.Contents.Running":  "the same",
		"registers.Burn.Verified": "the same",
	})
}

func TestFunctions(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	if n := len(r.Functions()); n != 9 {
		t.Fatal(n, "functions")
	}
	for _, c := range []struct {
		name     string
		function int
		at       uint64
		want     uint32
	}{
		{"identity", 0, 0, 0x102115b3}, {"a virtual one's", 1, 0, 0x101e15b3}, {"class", 0, 8, 0x02000000},
		{"VFs", 0, sriov, 0x00020002}, {"none of a virtual one", 1, 0x180, 0},
		{"no gateway of a virtual one", 1, vendor, 0},
		{"the vectors' table", 0, 0xa0, 0x2000}, {"a virtual one's", 1, 0xa0, 0x2000},
		{"their pending bits", 0, 0xa4, 0x3000}, {"those of a virtual one", 1, 0xa4, 0x3000},
	} {
		if got := r.get(c.function, config, c.at); got != c.want {
			t.Errorf("%s: %#x", c.name, got)
		}
	}
	pf, vf := r.Functions()[0].Regions(), r.Functions()[1].Regions()
	if pf[0] != 32<<20 || vf[0] != 2<<20 || pf[config] != 4096 || r.Functions()[0].Vectors() != 64 {
		t.Error(pf, vf)
	}
	r.put(1, 0, 0x14, 0x00700000)
	if r.get(1, 0, 0x1fc) == 0 || r.get(0, 0, 0x1fc) != 0 {
		t.Error("the adapters are not each function's own")
	}
	b := make([]byte, configspace.Size)
	if r.Functions()[0].Read(config, 0, b); b[vendor+8] == 0 || b[vendor+9] != 0 || b[vendor+gateway.Size] != 0 {
		t.Error("the gateway in a read of everything", b[vendor:][:32])
	}
}

// A snapshot of a card whose file allowed more shows the machine functions that are not there now.
func TestStateWithSettingsThatDoNotFit(t *testing.T) {
	for name, make := range map[string]func(r *rig){
		"in force":           func(r *rig) { r.setVFs(8); r.PowerCycle(); r.setVFs(2) },
		"for the next start": func(r *rig) { r.setVFs(8) },
	} {
		r, o := start(t, t.TempDir()).attach(), start(t, t.TempDir(), func(c *cardfile.Card) { c.SRIOV.MaxVFs = 4 }).attach()
		make(r)
		b, err := r.Functions()[0].Save()
		if err != nil {
			t.Fatal(err)
		}
		if err := o.Functions()[0].Load(b); !errors.Is(err, state.Err) || o.Status().Settings != 0 || o.Status().VFs != 2 {
			t.Errorf("%s: %v, %+v", name, err, o.Status())
		}
	}
}

func TestResets(t *testing.T) {
	for name, reset := range map[string]func(r *rig){
		"function": func(r *rig) { r.put(0, config, 0x68, 0x8000) },
		"machine":  func(r *rig) { r.Functions()[0].Reset() },
	} {
		t.Run(name, func(t *testing.T) {
			r := start(t, t.TempDir()).attach()
			r.put(0, config, 4, 6)
			r.put(0, config, vendor+0xc, 77)
			r.put(0, 0, 0x14, 0x00700000)
			if err := r.RaiseError("bad-tlp"); err != nil {
				t.Fatal(err)
			}
			r.adapters[0].did, r.adapters[1].did = nil, nil
			before := r.adapters[0].master
			if reset(r); !before || r.adapters[0].master {
				t.Error("the adapter does not hear if it may reach the machine")
			}
			if v := r.get(0, config, 4) & 0xffff; v != 0 {
				t.Errorf("command %#x", v)
			}
			if v := r.get(0, config, vendor+0xc); v != 0 {
				t.Error("the semaphore is still held")
			}
			if r.get(0, 0, 0x1fc) != 0 {
				t.Error("the adapter was not reset")
			}
			if r.get(0, config, aer) != 1<<6 {
				t.Error("the errors are gone")
			}
			if got := strings.Join(r.adapters[0].did, " "); got != "quiesce reset resume" || r.adapters[1].did != nil {
				t.Error(got, r.adapters[1].did)
			}
			r.PowerCycle()
			if r.get(0, config, aer) != 0 {
				t.Error("the errors outlived the power")
			}
		})
	}
}

func TestSnapshot(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	r.setVFs(5)
	r.PowerCycle()
	r.setVFs(7)
	r.arm()
	r.put(0, config, 4, 6)
	r.put(0, 0, 0x14, 0x00700000)
	r.put(0, config, 0x48, 0x00040000) // vital product data, half read
	img := imagetest.Parsed(image.Info{Version: image.Version{Major: 28, Minor: 99, Sub: 7}}, 4096)
	if err := errors.Join(r.flash.SetPending(img), r.SetLink(pcitext.Link{Speed: 4, Width: 8})); err != nil {
		t.Fatal(err)
	}
	r.register(0x9062, 1, 0, 9, 0, 0) // an update that has just locked its handle
	r.put(0, config, vendor+0xc, 77)  // a tool has the semaphore,
	r.put(0, config, vendor+0x14, 42) // and half a write
	saved, err := r.Functions()[0].Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if b, err := r.Functions()[0].Save(); err != nil || r.Functions()[0].StateSize() < uint64(len(b)) {
		t.Errorf("%d bytes were announced, and %d came: %v", r.Functions()[0].StateSize(), len(b), err)
	}

	dir := t.TempDir()
	o := start(t, dir).attach()
	if err := o.Functions()[0].Restore(saved); err != nil {
		t.Fatal(err)
	}
	again, err := o.Functions()[0].Snapshot()
	if err != nil || !bytes.Equal(saved, again) {
		t.Error("another card came back", err)
	}
	if !o.adapters[0].master {
		t.Error("the adapter may not reach the machine")
	}
	if o.get(0, config, sriov) != 0x00050005 || o.get(0, config, vendor+0xc) != 77 || o.get(0, 0, 0x1fc) == 0 ||
		o.get(0, config, link)>>16&0x3ff != 4|8<<4 {
		t.Error("another card is seen")
	}
	o.put(0, config, sriov+4, 0xffff)
	if o.get(0, config, sriov+4)&0xffff != 0xffff {
		t.Error("its registers do not take writes")
	}
	o.Functions()[0].Reset() // for which the card was armed
	if got := o.get(0, config, sriov); got != 0x00070007 || o.Status().Firmware != "28.99.0007" {
		t.Errorf("VFs %#x, %+v", got, o.Status())
	}
	o.flash.Close()
	if f, err := flash.Open(dir); err != nil || !reflect.DeepEqual(f.Running, img) {
		t.Error("the flash of the loaded card is not on the disk", err)
	}
}

func TestStateThatDoesNotFit(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	pf, vf := r.Functions()[0], r.Functions()[1]
	saved, err := pf.Save()
	if err != nil {
		t.Fatal(err)
	}
	virtual, err := vf.Save()
	if err != nil {
		t.Fatal(err)
	}
	if err := vf.Load(virtual); err != nil {
		t.Error(err)
	}
	other := start(t, t.TempDir(), func(c *cardfile.Card) { c.Unit.SerialNumber = "SIM0000009" })
	theirs, err := other.attach().Functions()[0].Save()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		state []byte
		want  string
	}{
		"nothing":            {nil, "EOF"},
		"cut short":          {saved[:len(saved)/2], "unexpected EOF"},
		"another card's":     {theirs, fmt.Sprintf("it is of %q, and this is %q", other.name(), r.name())},
		"another function's": {virtual, "it is of function 1 of side 0, and this is function 0 of side 0"},
	} {
		if err := pf.Load(c.state); !errors.Is(err, state.Err) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	o := start(t, t.TempDir()).attach()
	if err := o.flash.Set(0x80, []byte{1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	o.adapters[0].refuses = errors.New("damaged")
	if err := o.Functions()[0].Load(saved); err == nil || len(o.flash.Settings) != 1 {
		t.Errorf("%v, and the card has %d settings", err, len(o.flash.Settings))
	}
	o = start(t, t.TempDir(), func(c *cardfile.Card) { c.PCI.MaxLink.Speed = 3 }).attach()
	if err := o.flash.Set(0x80, []byte{1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	if err := r.SetLink(pcitext.Link{Speed: 4}); err != nil {
		t.Fatal(err)
	}
	if saved, err = pf.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if err := o.Functions()[0].Restore(saved); err == nil || len(o.flash.Settings) != 1 {
		t.Errorf("a link that is too fast: %v, and the card has %d settings", err, len(o.flash.Settings))
	}
}

// What the machine sent last goes out before the adapter forgets it.
func TestDetach(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	r.adapters[0].did = nil
	r.Functions()[0].Detach()
	if got := r.adapters[0].did; !slices.Equal(got, []string{"quiesce", "detach"}) || r.Status().Attached {
		t.Errorf("%v, %+v", got, r.Status())
	}
}

// A function that is saved or loaded while the card loses its power is as it was before or after, and not half of each. What
// comes between the halves does so only where nobody holds the function.
func TestSnapshotWhileThePowerGoes(t *testing.T) {
	const command, seen = 4, 6
	r := start(t, t.TempDir()).attach()
	f, a := r.Functions()[1], r.adapters[1]
	came := 0
	between := func(do func()) func() {
		return func() {
			came++
			r.adapters[0].resetting, a.saving, a.loading = nil, nil, nil
			if f.run.TryLock() {
				f.run.Unlock()
				do()
			}
		}
	}
	whole := func(space byte, word []byte) {
		t.Helper()
		if space, adapter := space == seen, len(word) > 0; space != adapter {
			t.Errorf("from before the power went are its space %t, its adapter %t", space, adapter)
		}
	}
	var last []byte
	save := func() {
		t.Helper()
		b, err := f.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		o := start(t, t.TempDir()).attach()
		if err := o.Functions()[1].Restore(b); err != nil {
			t.Fatal(err)
		}
		whole(byte(o.get(1, config, command)), o.adapters[1].word)
		last = b
	}
	work := func() {
		r.put(1, config, command, seen)
		r.put(1, 0, 0x14, 0x00700000)
	}

	work()
	a.saving = between(r.PowerCycle)
	save()
	work()
	r.adapters[0].resetting = between(save)
	r.PowerCycle()
	work()
	save()
	a.loading = between(r.PowerCycle)
	if err := f.Restore(last); err != nil {
		t.Fatal(err)
	}
	whole(byte(r.get(1, config, command)), a.word)
	if came != 3 {
		t.Errorf("something came between %d times", came)
	}
}

// A machine that enables its card while the operator has the power go is heard.
func TestMasterWhileThePowerGoes(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	r.adapters[0].resetting = func() { r.put(0, config, 4, 6) }
	r.PowerCycle()
	if r.get(0, config, 4)&4 == 0 || !r.adapters[0].master {
		t.Error("the space and the adapter differ on who may reach the machine")
	}
}

// Checking and writing an image takes long, and the card is locked meanwhile. An access of the BAR does not wait for that.
func TestBARWhileTheCardIsLocked(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	r.mu.Lock()
	defer r.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.put(1, 0, 0x14, 0x00700000)
		r.get(1, 0, 0x1fc)
	}()
	await.Within(t, done, "the driver's accesses")
}

func TestSnapshotOffTheBus(t *testing.T) {
	r, o := start(t, t.TempDir()).attach(), start(t, t.TempDir()).attach()
	r.FallOff()
	saved, err := r.Functions()[0].Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Functions()[0].Restore(saved); err != nil || !o.Status().OffBus || o.get(0, config, 0) != 1<<32-1 {
		t.Errorf("%v, the card that was loaded is on the bus: %+v", err, o.Status())
	}
}

// A virtual function has the bus of its physical one: a new machine finds it off the bus, or with a slow link, as the card is.
func TestVirtualFunctionJoinsTheBus(t *testing.T) {
	r, o := start(t, t.TempDir()).attach(), start(t, t.TempDir()).attach()
	if err := r.SetLink(pcitext.Link{Speed: 3}); err != nil {
		t.Fatal(err)
	}
	saved, err := r.Functions()[0].Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Functions()[0].Restore(saved); err != nil {
		t.Fatal(err)
	}
	virtual := o.Functions()[1]
	if virtual.Attach(&vfiouser.Host{}); o.get(1, config, link)>>16&0xf != 3 {
		t.Errorf("its link is %#x", o.get(1, config, link))
	}
	o.FallOff()
	virtual.Detach()
	if virtual.Attach(&vfiouser.Host{}); o.get(1, config, 0) != 1<<32-1 || o.get(1, 0, 0) != 1<<32-1 {
		t.Error("it is on the bus, and the card is not")
	}
}

// The race detector finds a function that is loaded while another one's machine has the card start anew.
func TestLoadWhileThePowerGoes(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	virtual := r.Functions()[1]
	saved, err := virtual.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	loaded, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			r.PowerCycle()
			select {
			case <-loaded:
				return
			default:
			}
		}
	}()
	for range 100 {
		if err := virtual.Restore(saved); err != nil {
			t.Error(err)
		}
	}
	close(loaded)
	<-ended
}

// FuzzLoad has a state that somebody made up. It need not be refused, but the card is there afterwards.
func FuzzLoad(f *testing.F) {
	r := start(f, f.TempDir()).attach()
	r.setVFs(5)
	for _, function := range r.Functions()[:2] {
		b, err := function.Save()
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
		f.Add(b[:len(b)/2])
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, function := range r.Functions()[:2] {
			_ = function.Load(b)
			if _, err := function.Save(); err != nil {
				t.Fatal(err)
			}
		}
		r.PowerCycle()
	})
}

func TestSnapshotsThatAreRefused(t *testing.T) {
	f := start(t, t.TempDir()).attach().Functions()[0]
	savedtest.Refused(t, f.Function, f)
}
