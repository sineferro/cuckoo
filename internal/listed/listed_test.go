// SPDX-License-Identifier: Apache-2.0

package listed

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/sineferro/cuckoo/internal/listedfile"
	"github.com/sineferro/cuckoo/internal/pci"
	"github.com/sineferro/cuckoo/internal/pcitext"
	"github.com/sineferro/cuckoo/internal/savedtest"
	"github.com/sineferro/cuckoo/internal/state"
	"github.com/sineferro/cuckoo/internal/vfiouser"
)

var le = binary.LittleEndian

const (
	config = vfiouser.RegionConfig
	link   = 0x70 // control, and above it status
	bad    = 0x110
	gone   = 1<<32 - 1
)

type rig struct {
	*Device
	t testing.TB
}

func example(t testing.TB) string {
	t.Helper()
	b, err := os.ReadFile("../../examples/listed-gpu.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func of(t testing.TB, text string) *rig {
	t.Helper()
	f, err := listedfile.From(strings.NewReader(text), "FILE", listedfile.Unit{})
	if err != nil {
		t.Fatal(err)
	}
	return &rig{New(f), t}
}

// start gives a machine the example, with a part of it replaced.
func start(t testing.TB, old, new string) *rig {
	t.Helper()
	r := of(t, strings.Replace(example(t), old, new, 1))
	r.Attach(&vfiouser.Host{})
	return r
}

// get reads over what a buffer had before, as no reader is to rely on zeros there.
func (r *rig) get(region uint32, at uint64) uint32 {
	b := []byte{0xa5, 0xa5, 0xa5, 0xa5}
	r.Read(region, at, b)
	return le.Uint32(b)
}

func (r *rig) put(region uint32, at uint64, v uint32) { r.Write(region, at, le.AppendUint32(nil, v)) }

// runs is the speed and the width that the guest reads.
func (r *rig) runs() pcitext.Link {
	v := int(r.get(config, link) >> 16)
	return pcitext.Link{Speed: pcitext.Speed(v & 0xf), Width: v >> 4 & 0x3f}
}

func (r *rig) product() (b []byte) {
	for at := range uint32(32) {
		r.put(config, 0x48, at*4<<16)
		b = le.AppendUint32(b, r.get(config, 0x4c))
	}
	return b
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func TestWhatTheMachineSees(t *testing.T) {
	r := start(t, "  memory:", "  link: {width: 8}\n  memory:")
	want := [vfiouser.RegionCount]uint64{0: 16 << 20, 1: 64 << 30, 3: 32 << 20, config: pci.Size}
	if got := r.Regions(); got != want {
		t.Errorf("regions %v", got)
	}
	if n := r.Vectors(); n != 0 {
		t.Errorf("%d interrupts", n)
	}
	for _, c := range []struct {
		name string
		at   uint64
		want uint32
	}{
		{"vendor and device", 0, 0x233010de}, {"class and revision", 8, 0x03020001}, {"board", 0x2c, 0xf00310de},
		{"32 bits", 0x10, 0}, {"64 bits, prefetchable", 0x14, 0xc}, {"another", 0x1c, 0xc},
		{"the most of the link", 0x6c, 0x105}, {"serial number", 0x154, 0x00009101}, {"serial number, high", 0x158, 0x02000003},
	} {
		if got := r.get(config, c.at); got != c.want {
			t.Errorf("%s: %#x", c.name, got)
		}
	}
	if got := r.runs(); got != (pcitext.Link{Speed: 5, Width: 8}) {
		t.Errorf("the link runs at %+v", got)
	}
	r.put(config, 0x18, gone)
	if got := r.get(config, 0x18); got != 0xfffffff0 {
		t.Errorf("the size of 64 GiB: %#x", got)
	}
	product := r.product()
	for _, has := range []string{"Simulated GPU that does nothing", "PN\x07SIM-GPU", "EC\x02A1", "SN\x0aSIM0000003"} {
		if !bytes.Contains(product, []byte(has)) {
			t.Errorf("no %q in %q", has, product)
		}
	}
}

// Without vital product data and a serial number of the bus the machine sees neither.
func TestWhatIsLeftOut(t *testing.T) {
	text := example(t)
	before, unit, _ := strings.Cut(text, "vpd:\n")
	_, unit, _ = strings.Cut(unit, "unit:\n")
	unit, _, _ = strings.Cut(unit, "  pciSerialNumber")
	r := of(t, before+"unit:\n"+unit)
	at := r.get(config, 0x34) & 0xff
	for n := 0; at != 0 && n < 20; n, at = n+1, r.get(config, uint64(at))>>8&0xff {
		if r.get(config, uint64(at))&0xff == 3 {
			t.Error("there is vital product data")
		}
	}
	if next := r.get(config, 0x100) >> 20; next != 0 {
		t.Errorf("a capability at %#x", next)
	}
}

func TestMemoryIsNowhere(t *testing.T) {
	r := start(t, "", "")
	r.put(1, 64<<30-4, 0x12345678)
	if a, b := r.get(1, 64<<30-4), r.get(0, 0); a != 0 || b != 0 {
		t.Errorf("%#x, %#x", a, b)
	}
}

func TestLinkFault(t *testing.T) {
	r := start(t, "  memory:", "  link: {width: 8}\n  memory:")
	r.must(r.SetLink(pcitext.Link{Speed: 3, Width: 4}))
	slow := pcitext.Link{Speed: 3, Width: 4}
	if s := r.Status(); s.Link != slow || s.Degraded != slow || r.runs() != slow {
		t.Errorf("%+v, and the machine sees %+v", s, r.runs())
	}
	for name, again := range map[string]func(){"a reset": r.Reset, "a power cycle": r.PowerCycle} {
		if again(); r.runs() != slow {
			t.Errorf("%s has mended the link", name)
		}
	}
	if err := r.SetLink(pcitext.Link{Width: 16}); !errors.Is(err, pcitext.ErrFault) || r.runs() != slow {
		t.Errorf("a link that is wider than the slot: %v", err)
	}
	r.must(r.SetLink(pcitext.Link{}))
	usual := pcitext.Link{Speed: 5, Width: 8}
	if s := r.Status(); s.Link != usual || s.Degraded != (pcitext.Link{}) || r.runs() != usual {
		t.Errorf("%+v, and the machine sees %+v", s, r.runs())
	}
}

func TestErrorsStayOverAReset(t *testing.T) {
	r := start(t, "", "")
	r.must(r.RaiseError("bad-tlp"))
	for name, reset := range map[string]func(){"machine": r.Reset, "function": func() { r.put(config, 0x68, 0x8000) }} {
		r.put(config, 4, 6)
		if reset(); r.get(config, bad) != 1<<6 || r.get(config, 4)&0xffff != 0 {
			t.Errorf("a reset of the %s: errors %#x, command %#x", name, r.get(config, bad), r.get(config, 4))
		}
	}
	if r.PowerCycle(); r.get(config, bad) != 0 {
		t.Error("an error is there with new power")
	}
	if err := r.RaiseError("spilt-coffee"); !errors.Is(err, pci.ErrUnknown) {
		t.Error(err)
	}
}

func TestFallOff(t *testing.T) {
	r := start(t, "", "")
	r.put(config, 4, 6)
	r.FallOff()
	r.put(config, 4, 0)
	r.Reset()
	if a, b := r.get(config, 0), r.get(1, 0); a != gone || b != gone || !r.Status().OffBus {
		t.Errorf("%#x, %#x, %+v", a, b, r.Status())
	}
	r.PowerCycle()
	if a, b := r.get(config, 0), r.get(1, 0); a != 0x233010de || b != 0 || r.Status().OffBus {
		t.Errorf("%#x, %#x, %+v", a, b, r.Status())
	}
}

// The device has its power of the machine.
func TestAnotherMachine(t *testing.T) {
	r := start(t, "", "")
	if !r.Status().Attached {
		t.Error("no machine has it")
	}
	r.FallOff()
	if r.Detach(); r.Status().Attached {
		t.Error("a machine has it still")
	}
	if r.Attach(&vfiouser.Host{}); r.get(config, 0) != 0x233010de {
		t.Error("it has not come back with its power")
	}
}

func TestSavedForm(t *testing.T) { savedtest.Is(t, stateVersion, saved{}, nil) }

func TestSnapshot(t *testing.T) {
	r, o := start(t, "", ""), start(t, "", "")
	r.put(config, 4, 6)
	r.must(errors.Join(r.SetLink(pcitext.Link{Width: 4}), r.RaiseError("bad-tlp")))
	b, err := r.Save()
	r.must(err)
	if size := r.StateSize(); size < uint64(len(b)) {
		t.Errorf("%d bytes were announced, and %d came", size, len(b))
	}
	r.must(o.Load(b))
	if o.get(config, 4)&0xffff != 6 || o.get(config, bad) != 1<<6 || o.runs().Width != 4 || o.Status().Degraded.Width != 4 {
		t.Errorf("another device is there: %+v", o.Status())
	}
	o.put(config, 4, 0)
	if o.get(config, 4)&0xffff != 0 {
		t.Error("its registers do not take writes")
	}
	r.FallOff()
	b, err = r.Save()
	r.must(err)
	if r.must(o.Load(b)); o.get(config, 0) != gone {
		t.Error("the one that was loaded is on the bus")
	}

	r.PowerCycle()
	b, err = r.Save()
	r.must(err)
	older := bytes.Clone(b)
	state.Seal(older, stateVersion-1)
	faster, err := state.Encode(stateVersion, saved{Device: r.name(), Slower: pcitext.Link{Speed: 99}})
	r.must(err)
	theirs, err := start(t, "SIM0000003", "SIM0000009").Save()
	r.must(err)
	for name, c := range map[string]struct {
		state []byte
		want  string
	}{
		"cut short":       {b[:len(b)/2], "it is damaged"},
		"another version": {older, "with version 0 of its form"},
		"no such link":    {faster, "no such fault"},
		"another device":  {theirs, `it is of "SIM-GPU SIM0000009 SIM-GPU 02:00:00:03:00:00:91:01", and this is "SIM-GPU`},
	} {
		if err := o.Load(c.state); !errors.Is(err, state.Err) || !strings.Contains(err.Error(), c.want) || !o.Status().OffBus {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// FuzzLoad has a state as it may be on a disk, and then one whose checksum fits whatever is in it.
func FuzzLoad(f *testing.F) {
	r := start(f, "", "")
	b, err := r.Save()
	r.must(err)
	f.Add(b)
	f.Add(b[:len(b)/2])
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < state.Head {
			b = make([]byte, state.Head)
		}
		_ = r.Load(b)
		state.Seal(b, stateVersion)
		_ = r.Load(b)
		_ = r.Status().Link.Speed.String()
		r.Reset()
		if _, err := r.Save(); err != nil {
			t.Fatal(err)
		}
	})
}
