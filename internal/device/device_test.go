// SPDX-License-Identifier: Apache-2.0

package device

import (
	"bytes"
	"encoding/binary"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sineferro/libhootl/pcie/vfiouser"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/flash"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/image/imagetest"
	"github.com/sineferro/cuckoo/internal/pcitext"
)

var le, be = binary.LittleEndian, binary.BigEndian

// adapter keeps the order of what is asked of it, and the last word that was written, which it shows at 0x1fc.
type adapter struct {
	did   []string
	place hca.Place
	word  []byte

	boot    hca.Boot
	master  bool
	refuses error

	mac, guid, node uint64

	saving, resetting, loading    func() // what happens then, if anything does
	attaching, detaching, renamed func()
}

func (a *adapter) Quiesce() { a.did = append(a.did, "quiesce") }

func (a *adapter) Resume() { a.did = append(a.did, "resume") }

func then(what func()) {
	if what != nil {
		what()
	}
}

func (a *adapter) Attach(hca.Host) { then(a.attaching) }

func (a *adapter) Detach() {
	a.did = append(a.did, "detach")
	then(a.detaching)
}

func (a *adapter) Identify(mac, guid, node uint64) {
	a.mac, a.guid, a.node = mac, guid, node
	then(a.renamed)
}

func (a *adapter) Read(_ uint64, p []byte) { clear(p[copy(p, a.word):]) }

func (a *adapter) Write(_ uint64, p []byte) { a.word = append([]byte(nil), p...) }

func (a *adapter) Check([]byte) error { return a.refuses }

func (a *adapter) Master(is bool) { a.master = is }

func (a *adapter) StateSize() uint64 { return uint64(len(a.word)) }

func (a *adapter) Reset(b hca.Boot) {
	if a.resetting != nil {
		a.resetting()
	}
	a.did, a.word, a.boot = append(a.did, "reset"), nil, b
}

func (a *adapter) Start(b hca.Boot) {
	a.Reset(b)
	a.did[len(a.did)-1] = "start"
}

func (a *adapter) Save() ([]byte, error) {
	word := a.word
	if a.saving != nil {
		a.saving()
	}
	return word, nil
}

func (a *adapter) Load(b []byte) error {
	if a.loading != nil {
		a.loading()
	}
	a.word = b
	a.place.Access(0x9020, false, make([]byte, 80)) // which is free to, whoever loads
	return nil
}

// joined keeps what the adapters of a card with a computer are told together.
type joined struct {
	attached [hca.Sides]bool
	direct   bool
	loaded   bool   // by a snapshot, the last time
	crossing func() // what happens then, if anything does
}

func (j *joined) Attached(s hca.Side, is bool) { j.attached[s] = is }
func (j *joined) Cross(direct, loaded bool)    { j.direct, j.loaded = direct, loaded; then(j.crossing) }

type rig struct {
	*Card
	t        testing.TB
	flash    *flash.Flash
	adapters []*adapter
	joined   joined
	said     strings.Builder // its log
}

// start makes a card of the example, with changes to its file if there are any.
func start(t testing.TB, dir string, changes ...func(*cardfile.Card)) *rig {
	t.Helper()
	c, family, err := cardfile.Read("../../examples/connectx-7-ethernet.yaml", cardfile.Unit{})
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range changes {
		change(&c)
	}
	f, err := flash.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	r := &rig{t: t, flash: f}
	make := func(p hca.Place) hca.HCA {
		if p.Side == hca.Server && p.Number != len(r.adapters) || p.Side != hca.Server && p.Number != 0 {
			t.Error("adapters out of order")
		}
		a := &adapter{place: p}
		r.adapters = append(r.adapters, a)
		return a
	}
	r.Card = New(c, family, f, make, &r.joined, slog.New(slog.NewTextHandler(&r.said, nil)))
	return r
}

func (r *rig) attach() *rig {
	r.Functions()[0].Attach(&vfiouser.Host{})
	return r
}

func (r *rig) get(function int, region uint32, at uint64) uint32 {
	b := make([]byte, 4)
	r.Functions()[function].Read(region, at, b)
	return le.Uint32(b)
}

func (r *rig) put(function int, region uint32, at uint64, v uint32) {
	r.Functions()[function].Write(region, at, le.AppendUint32(nil, v))
}

const (
	config = vfiouser.RegionConfig
	aer    = 0x110
	link   = 0x70 // control, and above it status
	sriov  = 0x18c
	vendor = 0xc0 // the capability with the gateway
)

// window writes a word through the gateway, and register runs a register's set.
func (r *rig) window(at, v uint32) {
	r.put(0, config, vendor+0x14, v)
	r.put(0, config, vendor+0x10, at|1<<31)
}

func (r *rig) register(id uint16, data ...uint32) {
	r.t.Helper()
	r.put(0, config, vendor+4, 3)
	r.window(0x100000, 1<<27|4<<16)
	r.window(0x100004, uint32(id)<<16|2<<8)
	r.window(0x100010, uint32(3<<11|len(data)+1)<<16)
	for i, v := range data {
		r.window(0x100014+uint32(4*i), v)
	}
	r.window(0, 0x9001<<16|1)
	r.put(0, config, vendor+0x10, 0x100000)
	if v := r.get(0, config, vendor+0x14); v>>8&0x7f != 0 {
		r.t.Fatalf("register %#x: %#x", id, v)
	}
}

func (r *rig) setVFs(n uint32) { r.register(0x9024, 12, 128, 0, 1<<31, 1<<31|1<<16|n, 0) }

func (r *rig) arm() { r.register(0x9028, 0, 0x40) }

// TestWhenSettingsTakeEffect has each kind of reset after a setting, with and without a tool having asked for it.
func TestWhenSettingsTakeEffect(t *testing.T) {
	pf := func(r *rig) *Function { return r.Functions()[0] }
	for _, c := range []struct {
		name    string
		armed   bool
		do      func(r *rig)
		effects bool
	}{
		{"nothing", true, func(*rig) {}, false},
		{"function reset", true, func(r *rig) { r.put(0, config, 0x68, 0x8000) }, false},
		{"warm reset", true, func(r *rig) { pf(r).Reset() }, true},
		{"warm reset that no tool asked for", false, func(r *rig) { pf(r).Reset() }, false},
		{"reset of a virtual function", true, func(r *rig) { r.Functions()[1].Reset() }, false},
		{"power cycle", false, func(r *rig) { r.PowerCycle() }, true},
		{"unplugged and plugged in", false, func(r *rig) { pf(r).Detach(); r.attach() }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := start(t, t.TempDir()).attach()
			r.setVFs(5)
			if c.armed {
				r.arm()
			}
			c.do(r)
			want := uint32(0x00020002)
			if c.effects {
				want = 0x00050005
			}
			if got := r.get(0, config, sriov); got != want {
				t.Errorf("VFs %#x, want %#x", got, want)
			}
		})
	}
}

func TestKilledServer(t *testing.T) {
	dir := t.TempDir()
	r := start(t, dir).attach()
	r.setVFs(5)
	r.flash.Close()
	if got := start(t, dir).attach().get(0, config, sriov); got != 0x00050005 {
		t.Errorf("VFs %#x", got)
	}
}

// A disk that is full keeps a new image out, and not the settings that were kept before.
func TestStartThatCannotWrite(t *testing.T) {
	dir := t.TempDir()
	r := start(t, dir).attach()
	r.setVFs(5)
	img := imagetest.Parsed(image.Info{Version: image.Version{Major: 28, Minor: 99, Sub: 7}}, 4096)
	err := errors.Join(r.flash.SetPending(img), r.flash.Close(), os.Mkdir(filepath.Join(dir, "flash.json.new"), 0o700))
	if err != nil {
		t.Fatal(err)
	}
	r = start(t, dir).attach()
	if s := r.Status(); r.get(0, config, sriov) != 0x00050005 || s.Firmware == "28.99.0007" || s.Pending != "28.99.0007" {
		t.Errorf("VFs %#x, %+v", r.get(0, config, sriov), s)
	}
}

// The card file may allow less than it did when a setting was made, and a file on a disk may be damaged.
func TestKeptSettingsThatDoNotFit(t *testing.T) {
	const (
		vfs, addresses, none = 128, 2, 4711
		portType, bootROM    = 1<<24 | 1<<16 | 18, 3<<24 | 405
	)
	dir := t.TempDir()
	r := start(t, dir)
	infiniBand := []byte{0, 0, 0, 1 << 2}
	for setting, v := range map[uint32][]byte{
		vfs: {128, 0, 0, 0, 128, 1, 0, 8, 0, 0, 0, 0}, addresses: make([]byte, 16), none: {},
		portType: infiniBand[:3], bootROM: {0, 0, 0, 1},
	} {
		if err := r.flash.Set(setting, v); err != nil {
			t.Fatal(err)
		}
	}
	r.flash.Close()
	r = start(t, dir, func(c *cardfile.Card) { c.SRIOV.MaxVFs = 4 })
	if r.InfiniBand() || len(r.Functions()) != 5 {
		t.Error("InfiniBand:", r.InfiniBand(), "functions:", len(r.Functions()))
	}
	if got := r.attach().get(0, config, sriov); got != 0x00020002 {
		t.Errorf("VFs %#x", got)
	}
	if n, said := r.Status().Settings, strings.Count(r.said.String(), "level=WARN"); n != 1 || said != 4 {
		t.Errorf("%d settings are left, and the log has\n%s", n, &r.said)
	}
}

// Reading a long image takes its time, and QEMU gives up a card that does not answer for five. Its bytes are damaged here
// after they were read, so whoever reads them again finds no image.
func TestImagesAreReadOnce(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	keep := func(sub uint16) {
		t.Helper()
		i := imagetest.Parsed(image.Info{Version: image.Version{Major: 28, Minor: 99, Sub: sub}}, 4096)
		if err := r.flash.SetPending(i); err != nil {
			t.Fatal(err)
		}
		i.Bytes()[0x4001] ^= 1
	}
	keep(7)
	r.attach()
	keep(8)
	look := func(when, running, pending string) {
		t.Helper()
		b := make([]byte, 80)
		r.adapters[1].place.Access(0x9020, false, b)
		s := r.Status()
		if s.Firmware != running || s.Pending != pending || !bytes.Equal(b[76:80], []byte{0, 0, 0, running[9] - '0'}) {
			t.Errorf("%s: %+v, and the register has % x", when, s, b[68:80])
		}
	}
	look("pending", "28.99.0007", "28.99.0008")
	r.Functions()[0].Reset()
	r.Functions()[1].Attach(&vfiouser.Host{})
	look("reset", "28.99.0007", "28.99.0008")
	r.attach()
	look("started", "28.99.0008", "")
	if got := r.adapters[1].boot.Firmware.Sub; got != 8 {
		t.Error("a function starts with", got)
	}
}

func TestLinkFault(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	if err := r.SetLink(pcitext.Link{Speed: 3, Width: 8}); err != nil {
		t.Fatal(err)
	}
	r.PowerCycle() // which mends no slot
	for n := range 2 {
		if got := r.get(n, config, link) >> 16; got != 0x1083 {
			t.Errorf("function %d: %#x", n, got)
		}
	}
	for _, c := range []pcitext.Link{{Speed: 6}, {Width: 3}, {Width: 32}, {Speed: -1}} {
		if err := r.SetLink(c); !errors.Is(err, pcitext.ErrFault) {
			t.Error(c, err)
		}
	}
	if s := r.Status(); s.Link != (pcitext.Link{Speed: 3, Width: 8}) || s.Degraded != s.Link {
		t.Errorf("%+v", s)
	}
	if err := r.SetLink(pcitext.Link{Speed: 5, Width: 4}); err != nil {
		t.Fatal(err)
	}
	if s := r.Status(); s.Link != (pcitext.Link{Speed: 5, Width: 4}) || s.Degraded != (pcitext.Link{Width: 4}) {
		t.Errorf("with the best speed: %+v", s)
	}
}

// A power cycle that is under way when the card falls off brings it back whole.
func TestFallOffDuringAPowerCycle(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	last := r.functions[len(r.functions)-1]
	last.run.Lock() // as while it is saved, so that the power cycle waits
	var both sync.WaitGroup
	both.Go(r.PowerCycle)
	for r.functions[0].run.TryLock() {
		r.functions[0].run.Unlock()
		time.Sleep(time.Millisecond)
	}
	both.Go(r.FallOff)
	for !r.Status().OffBus {
		time.Sleep(time.Millisecond)
	}
	last.run.Unlock()
	both.Wait()
	if did := r.adapters[0].did; r.Status().OffBus || did[len(did)-1] == "quiesce" {
		t.Errorf("off the bus: %v, and the adapter was told %q last", r.Status().OffBus, did[len(did)-1])
	}
}

func TestFallOff(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	r.adapters[0].did = nil
	r.FallOff()
	r.put(0, config, 4, 6)
	r.Functions()[0].Reset()
	r.Functions()[0].Resume()
	for n := range 2 {
		if a, b := r.get(n, config, 0), r.get(n, 0, 0); a != 1<<32-1 || b != 1<<32-1 {
			t.Errorf("function %d: %#x %#x", n, a, b)
		}
	}
	if !slices.Equal(r.adapters[0].did, []string{"quiesce"}) || !r.Status().OffBus {
		t.Error("the adapter goes on", r.adapters[0].did)
	}
	r.PowerCycle()
	if a, b := r.get(0, config, 0), r.get(0, config, 4)&0xffff; a != 0x102115b3 || b != 0 {
		t.Errorf("%#x %#x", a, b)
	}
}

func TestRegistersOfADriver(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	const identity, settings, armed = 0x9020, 0x9024, 0x9028
	for function, want := range []byte{0, 4} {
		b := make([]byte, 80)
		access := r.adapters[function].place.Access
		if s := access(identity, false, b); s != 0 || be.Uint16(b[2:]) != 0x1021 {
			t.Errorf("function %d is told %x, status %d", function, b[:4], s)
		}
		if s := access(identity, true, b); function > 0 && s != 4 {
			t.Errorf("function %d sets who the card is: status %d", function, s)
		}
		for _, id := range []uint16{settings, armed} {
			if s := access(id, false, append([]byte{0, 0, 0, 12, 0, 0, 0, 128}, make([]byte, 24)...)); s != want {
				t.Errorf("function %d, register %#x: status %d", function, id, s)
			}
		}
	}
}

// Whoever has the power go while the machine stands still, as for a snapshot, does not have the adapter go on before the machine.
func TestPowerCycleOfAMachineThatIsStopped(t *testing.T) {
	r := start(t, t.TempDir()).attach()
	pf, a := r.Functions()[0], r.adapters[0]
	did := func(want ...string) {
		t.Helper()
		if !slices.Equal(a.did, want) {
			t.Errorf("%v, want %v", a.did, want)
		}
		a.did = nil
	}
	a.did = nil
	pf.Quiesce()
	r.PowerCycle()
	did("quiesce", "quiesce", "start")
	if got := r.adapters[1].did; got[len(got)-1] != "resume" {
		t.Error("another function, whose machine goes on, stands still:", got)
	}
	r.FallOff()
	r.PowerCycle()
	did("quiesce", "quiesce", "start")
	pf.Resume()
	did("resume")
	r.PowerCycle()
	did("quiesce", "start", "resume")

	pf.Stop()
	pf.Detach()
	a.did = nil
	r.attach()
	did("quiesce", "start", "resume", "quiesce", "reset", "resume")
}

// A driver learns no more than that a register was refused, so the log has which.
func TestTheLogNamesARefusedRegister(t *testing.T) {
	r := start(t, t.TempDir())
	r.log = slog.New(slog.NewTextHandler(&r.said, &slog.HandlerOptions{Level: slog.LevelDebug}))
	for _, c := range []struct {
		function int
		id       uint16
		want     string
	}{
		{0, 0x9020, ""},
		{0, 0x9024, `function=0 register="0x9024 MNVDA" status=0x7`}, // for its length
		{0, 0x5031, "function=0 register=0x5031 status=0x4"},
		{1, 0x9024, `function=1 register="0x9024 MNVDA" status=0x4`},
	} {
		r.said.Reset()
		size := map[uint16]int{0x9020: 80}[c.id]
		r.adapters[c.function].place.Access(c.id, false, make([]byte, size))
		if said := r.said.String(); (said == "") != (c.want == "") || !strings.Contains(said, c.want) {
			t.Errorf("register %#x of function %d: want %q, and the log has %q", c.id, c.function, c.want, said)
		}
	}
}
