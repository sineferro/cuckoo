// SPDX-License-Identifier: Apache-2.0

package device

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/pcie/vfiouser"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/flash"
	"github.com/sineferro/cuckoo/internal/gateway"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/pcitext"
	"github.com/sineferro/cuckoo/internal/state"
)

// The functions of a card with two virtual ones and a computer of its own.
const (
	bluefield = 0xa2dc15b3 // the device and the vendor

	ofServer  = 0
	ofVirtual = 1
	atPort    = 3
	atServer  = 4
)

func dpu(t *testing.T) *rig {
	t.Helper()
	return start(t, t.TempDir(), func(c *cardfile.Card) {
		var err error
		if *c, _, err = cardfile.Read("../../examples/bluefield-3-dpu.yaml", cardfile.Unit{}); err != nil {
			t.Fatal(err)
		}
		c.SRIOV.MaxVFs = 2
	})
}

func (r *rig) plug(functions ...int) *rig {
	for _, n := range functions {
		r.Functions()[n].Attach(&vfiouser.Host{})
	}
	r.quiet()
	return r
}

func (r *rig) quiet() {
	for _, a := range r.adapters {
		a.did = nil
	}
}

// restarted has the functions whose adapter was reset or started since quiet.
func (r *rig) restarted() (all []int) {
	for n, a := range r.adapters {
		if slices.Contains(a.did, "reset") || slices.Contains(a.did, "start") {
			all = append(all, n)
		}
	}
	return all
}

func (r *rig) wantDirect(when string, now, next bool) {
	r.t.Helper()
	is := r.Status().Computer
	if is.Direct != now || is.NextDirect != next || r.joined.direct != now {
		r.t.Errorf("%s: %+v, and the adapters are joined with %v; not %v and next %v", when, *is, r.joined.direct, now, next)
	}
}

func (r *rig) setDirect(is bool) {
	r.t.Helper()
	if err := r.SetDirect(is); err != nil {
		r.t.Fatal(err)
	}
}

func TestFunctionsOfTheComputer(t *testing.T) {
	r := dpu(t).plug(ofServer, atPort, atServer)
	var places []hca.Place
	for _, a := range r.adapters {
		places = append(places, hca.Place{Side: a.place.Side, Number: a.place.Number})
	}
	if want := []hca.Place{{}, {Number: 1}, {Number: 2}, {Side: hca.InsidePort}, {Side: hca.InsideHost}}; !slices.EqualFunc(
		places, want, func(a, b hca.Place) bool { return a.Side == b.Side && a.Number == b.Number }) {
		t.Errorf("%+v", places)
	}
	for _, n := range []int{atPort, atServer} {
		if r.get(n, config, 0) != bluefield || r.get(n, config, sriov) != 0 || r.get(n, config, vendor) == 0 {
			t.Errorf("function %d is none like the server's, but for virtual ones", n)
		}
	}
	if start(t, t.TempDir()).Status().Computer != nil {
		t.Error("a card has a computer that its file has not")
	}
}

// Neither machine's start or reset is the other's, and a loss of the card's power is both's.
func TestEachMachineHasItsResets(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(r *rig)
		want []int
	}{
		{"the server starts", func(r *rig) { r.Functions()[ofServer].Detach(); r.quiet(); r.attach() }, []int{0, 1, 2}},
		{"the server is reset", func(r *rig) { r.Functions()[ofServer].Reset() }, []int{ofServer}},
		{"the computer starts", func(r *rig) {
			r.Functions()[atPort].Detach()
			r.quiet()
			r.Functions()[atPort].Attach(&vfiouser.Host{})
		}, []int{atPort}},
		{"the computer is reset", func(r *rig) { r.Functions()[atPort].Reset(); r.Functions()[atServer].Reset() },
			[]int{atPort, atServer}},
		{"a power cycle", func(r *rig) { r.PowerCycle() }, []int{0, 1, 2, 3, 4}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := dpu(t).plug(ofServer, atPort, atServer)
			if c.do(r); !slices.Equal(r.restarted(), c.want) {
				t.Errorf("%v were reset, and not %v", r.restarted(), c.want)
			}
		})
	}
}

// The firmware starts with the server. The computer starts it only where no server has the card.
func TestWhenTheModeChanges(t *testing.T) {
	for _, c := range []struct {
		name    string
		plugged []int
		armed   bool
		do      func(r *rig)
		changes bool
	}{
		{"nothing", []int{ofServer, atPort, atServer}, true, func(*rig) {}, false},
		{"the server starts", []int{atPort, atServer}, false, func(r *rig) { r.attach() }, true},
		{"the server is reset", []int{ofServer, atPort}, true, func(r *rig) { r.Functions()[ofServer].Reset() }, true},
		{"it is, and no tool asked", []int{ofServer, atPort}, false, func(r *rig) { r.Functions()[ofServer].Reset() }, false},
		{"the computer starts beside a server", []int{ofServer}, true, func(r *rig) { r.plug(atPort, atServer) }, false},
		{"the computer is reset beside one", []int{ofServer, atPort}, true,
			func(r *rig) { r.Functions()[atPort].Reset() }, false},
		{"the computer starts alone", nil, false, func(r *rig) { r.plug(atPort) }, true},
		{"its other function does", nil, false, func(r *rig) { r.plug(atServer) }, false},
		{"the computer is reset alone", []int{atPort}, true, func(r *rig) { r.Functions()[atPort].Reset() }, true},
		{"a power cycle", []int{ofServer, atPort}, false, func(r *rig) { r.PowerCycle() }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := dpu(t).plug(c.plugged...)
			r.setDirect(true)
			r.registers.Armed = c.armed
			r.wantDirect("set", false, true)
			c.do(r)
			r.wantDirect("then", c.changes, true)
		})
	}
}

// What a machine had sent before is not to take the way of the new mode.
func TestNothingIsSentWhileTheModeChanges(t *testing.T) {
	for name, do := range map[string]func(*rig){
		"a power cycle":       func(r *rig) { r.PowerCycle() },
		"the server is reset": func(r *rig) { r.Functions()[ofServer].Reset() },
	} {
		r, crossed := dpu(t).plug(ofServer, ofVirtual, atPort, atServer), false
		r.setDirect(true)
		r.registers.Armed = true
		r.joined.crossing = func() {
			crossed = true
			for _, n := range []int{ofServer, ofVirtual} {
				if did := slices.Compact(r.adapters[n].did); !slices.Equal(did, []string{"quiesce"}) {
					t.Errorf("%s: function %d did %v before", name, n, did)
				}
			}
		}
		if do(r); !crossed {
			t.Errorf("%s: no change", name)
		}
		if did := r.adapters[ofVirtual].did; did[len(did)-1] != "resume" {
			t.Errorf("%s: the virtual function did %v, and stands still", name, did)
		}
	}
}

func TestModeOfACardWithout(t *testing.T) {
	r := start(t, t.TempDir())
	if err := r.SetDirect(true); !errors.Is(err, ErrNoComputer) || len(r.flash.Settings) != 0 {
		t.Error(err, r.flash.Settings)
	}
}

func TestModeThatIsNotWritten(t *testing.T) {
	r := dpu(t)
	r.FailFlash(0)
	if err := r.SetDirect(true); !errors.Is(err, flash.ErrWrite) {
		t.Error(err)
	}
	r.wantDirect("the flash fails", false, false)
}

func TestWhoIsThere(t *testing.T) {
	r := dpu(t)
	want := func(when string, server, port, inner bool) {
		t.Helper()
		if is := r.Status(); r.joined.attached != [hca.Sides]bool{server, port, inner} || is.Attached != server ||
			is.Computer.Attached != (port || inner) {
			t.Errorf("%s: %v, %+v, %+v", when, r.joined.attached, is, is.Computer)
		}
	}
	want("nobody", false, false, false)
	r.plug(ofServer, ofVirtual)
	want("the server", true, false, false)
	r.plug(atPort, atServer)
	r.Functions()[ofVirtual].Detach()
	want("both", true, true, true)
	r.Functions()[ofServer].Detach()
	r.Functions()[atPort].Detach()
	want("one of the computer's", false, false, true)
}

// The card leaves the server's bus, and its link gets slower there. The computer's is another.
func TestFaultsOfTheServersBus(t *testing.T) {
	r := dpu(t).plug(ofServer, atPort, atServer)
	if err := r.SetLink(pcitext.Link{Speed: 3, Width: 4}); err != nil {
		t.Fatal(err)
	}
	const state = 0x3ff
	slow, own := r.get(ofServer, config, link)>>16&state, r.get(atPort, config, link)>>16&state
	if slow != 3|4<<4 || own == slow {
		t.Errorf("the links are %#x and %#x", slow, own)
	}
	r.FallOff()
	if r.get(ofServer, config, 0) != 0xffffffff || r.get(atPort, config, 0) != bluefield {
		t.Error("the wrong bus has lost the card")
	}
	if r.PowerCycle(); r.get(ofServer, config, 0) != bluefield {
		t.Error("it does not come back")
	}
}

func TestIdentityOfTheComputer(t *testing.T) {
	r := dpu(t).plug(atServer)
	other := cardfile.Unit{MAC: 0x020000009901, GUID: 0x0200000300009901, NodeGUID: 0x0200000300009900}
	if err := r.Identify("", other); !errors.Is(err, pcitext.ErrAttached) {
		t.Error("the computer has the card:", err)
	}
	r.Functions()[atServer].Detach()
	if err := r.Identify("", other); err != nil {
		t.Fatal(err)
	}
	for n, after := range map[int]uint64{ofServer: 0, atPort: 1, atServer: 2} {
		if a := r.adapters[n]; a.mac != uint64(other.MAC)+after || a.guid != uint64(other.GUID)+after {
			t.Errorf("function %d is told %#x and %#x", n, a.mac, a.guid)
		}
		if a := r.adapters[n]; (a.node == uint64(other.NodeGUID)) != (n == ofServer) {
			t.Errorf("function %d is told the node %#x", n, a.node)
		}
	}
}

// The card is another once its own computer has let go of both functions, which starts again only then.
func TestIdentityWhileTheComputerHasTheCard(t *testing.T) {
	other := cardfile.Unit{SerialNumber: "ANOTHER", MAC: 0x020000009901}
	begin := func(t *testing.T) (*rig, *beside) {
		r, b := dpu(t), &beside{}
		r.Join(b)
		r.plug(atPort, atServer)
		return r, b
	}
	detach := func(r *rig, all ...int) {
		for _, n := range all {
			r.Functions()[n].Detach()
		}
	}
	asks := func(r *rig, unit cardfile.Unit, want error) {
		r.t.Helper()
		if err := r.Identify("", unit); !errors.Is(err, want) {
			r.t.Errorf("%v, not %v", err, want)
		}
	}
	const was, waiting = "", "let go"
	for name, c := range map[string]struct {
		does   func(r *rig, b *beside)
		did    string
		serial string
	}{
		"asked again and again": {func(r *rig, b *beside) {
			asks(r, other, pcitext.ErrAttached)
			detach(r, atPort)
			asks(r, other, pcitext.ErrAttached)
		}, waiting, was},
		"let go of both": {func(r *rig, b *beside) {
			b.acting = func() {
				if a := r.adapters[atPort]; a.mac != uint64(other.MAC)+1 {
					r.t.Errorf("the computer starts, and its function has %#x", a.mac)
				}
			}
			detach(r, atPort, atServer)
			r.plug(atPort, atServer)
			asks(r, other, nil)
		}, "let go, go on", "ANOTHER"},
		"asked for a third": {func(r *rig, b *beside) {
			asks(r, cardfile.Unit{SerialNumber: "THIRD"}, pcitext.ErrAttached)
			detach(r, atPort, atServer)
		}, "let go, go on", "THIRD"},
		"asked for the first one": {func(r *rig, b *beside) {
			asks(r, cardfile.Unit{SerialNumber: r.Status().SerialNumber}, nil)
			detach(r, atPort, atServer)
		}, "let go, go on", was},
		"asked for nonsense": {func(r *rig, b *beside) {
			if err := r.Identify("", cardfile.Unit{MAC: 1 << 40}); err == nil || errors.Is(err, pcitext.ErrAttached) {
				r.t.Error(err)
			}
		}, waiting, was},
		"the server comes": {func(r *rig, b *beside) {
			r.plug(ofServer)
			detach(r, atPort, atServer)
		}, "let go, go on", was},
		"its rshim comes": {func(r *rig, b *beside) {
			b.attached = true
			detach(r, atPort, atServer)
		}, "let go, go on", was},
		"told something else": {func(r *rig, b *beside) {
			b.goes = false
			detach(r, atPort, atServer)
		}, waiting, was},
	} {
		t.Run(name, func(t *testing.T) {
			r, b := begin(t)
			first := r.Status().SerialNumber
			asks(r, cardfile.Unit{SerialNumber: first}, nil)
			if len(b.did) != 0 {
				t.Error("the same card:", b.did)
			}
			asks(r, other, pcitext.ErrAttached)
			c.does(r, b)
			if got := strings.Join(b.did, ", "); got != c.did {
				t.Errorf("the computer is told: %s, and not: %s", got, c.did)
			}
			if got := r.Status().SerialNumber; got != cmp.Or(c.serial, first) {
				t.Errorf("the card is %s", got)
			}
		})
	}

	r, b := begin(t)
	r.plug(ofServer)
	if asks(r, other, pcitext.ErrAttached); len(b.did) != 0 {
		t.Error("the server has the card:", b.did)
	}
}

// A snapshot of the server's function has what both share, and so the mode. One of the computer's leaves that alone.
func TestSnapshotsOfBothMachines(t *testing.T) {
	r := dpu(t).plug(ofServer, atPort, atServer)
	save := func(n int) []byte {
		b, err := r.Functions()[n].Save()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	r.put(atPort, config, vendor+0xc, 77) // a tool has the semaphore there
	server, port, inner := save(ofServer), save(atPort), save(atServer)
	r.setDirect(true)
	r.PowerCycle()
	r.wantDirect("later", true, true)
	if err := r.Functions()[atPort].Load(port); err != nil {
		t.Fatal(err)
	}
	r.wantDirect("the computer is loaded", true, true)
	if r.get(atPort, config, vendor+0xc) != 77 || r.get(atServer, config, vendor+0xc) != 0 {
		t.Error("the gateway is not the function's own")
	}
	if err := r.Functions()[ofServer].Load(server); err != nil {
		t.Fatal(err)
	}
	r.wantDirect("the server is", false, false)
	if !r.joined.loaded {
		t.Error("the mode of a snapshot is taken for a change of the cable's end")
	}
	if r.PowerCycle(); r.joined.loaded || r.get(atPort, config, vendor+0xc) != 0 {
		t.Error("a loss of power is a snapshot, or a tool has the semaphore after it")
	}
	for name, c := range map[string]struct {
		function int
		of       saved
	}{
		"without what all share": {ofServer, saved{Gateway: &gateway.State{}}},
		"without its bus":        {atPort, saved{Side: hca.InsidePort}},
		"with what is not its":   {atPort, saved{Side: hca.InsidePort, Gateway: &gateway.State{}, Shared: &shared{}}},
	} {
		c.of.Card = r.name()
		b, err := state.Encode(c.of)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Functions()[c.function].Load(b); !errors.Is(err, state.Err) {
			t.Errorf("a state %s: %v", name, err)
		}
	}
	if err := r.Functions()[atPort].Load(inner); err == nil {
		t.Error("the state of the other function was loaded")
	}
	if err := r.Functions()[atPort].Load(server); err == nil {
		t.Error("the state of the server's function was loaded")
	}
}

// beside is a function that is no adapter's.
type beside struct {
	attached bool
	did      []string
	goes     bool
	acting   func() // what happens while the bus does something to it, if anything does
}

func (b *beside) Attached() bool { return b.attached }
func (b *beside) PowerCycle()    { b.did = append(b.did, "power"); then(b.acting) }
func (b *beside) FallOff()       { b.did = append(b.did, "off"); then(b.acting) }
func (b *beside) SetLink(speed, width int) {
	b.did = append(b.did, fmt.Sprintf("link %d x%d", speed, width))
}
func (b *beside) LetGo() {
	if !b.goes {
		b.did, b.goes = append(b.did, "let go"), true
	}
}
func (b *beside) Goes() bool { return b.goes }
func (b *beside) GoOn() {
	if b.goes {
		b.did, b.goes = append(b.did, "go on"), false
		then(b.acting)
	}
}

// The function beside is on the bus or off it with the card, whatever comes at the same moment.
func TestActsOnTheCardAreWhole(t *testing.T) {
	r, b := dpu(t), &beside{}
	r.Join(b)
	b.acting = func() {
		if r.mu.TryLock() {
			r.mu.Unlock()
			t.Errorf("something may come between the card and its %q", b.did[len(b.did)-1])
		}
	}
	r.FallOff()
	r.PowerCycle()
	if len(b.did) != 2 {
		t.Errorf("%q", b.did)
	}
}

func TestAFunctionBeside(t *testing.T) {
	r, b := dpu(t), &beside{}
	r.Join(b)
	r.plug(ofServer)
	if len(b.did) != 0 {
		t.Error("the machine of another function has done", b.did)
	}
	r.FallOff()
	if err := r.SetLink(pcitext.Link{Speed: 3}); err != nil {
		t.Fatal(err)
	}
	r.PowerCycle()
	if want := []string{"off", "link 3 x0", "power"}; !slices.Equal(b.did, want) {
		t.Errorf("%q, not %q", b.did, want)
	}

	part, direct := r.Shown()
	r.setDirect(true)
	if now, still := r.Shown(); part != "SIM-BF3-1D" || direct || now != part || still {
		t.Errorf("%s %v, %s %v", part, direct, now, still)
	}
	r.PowerCycle()
	if _, direct := r.Shown(); !direct {
		t.Error("the mode is not shown")
	}

	r.Functions()[ofServer].Detach()
	b.attached = true
	if err := r.Identify("ANOTHER", cardfile.Unit{}); !errors.Is(err, pcitext.ErrAttached) {
		t.Error("a machine has the function, and the card is another:", err)
	}
	b.attached = false
	r.identify("ANOTHER", cardfile.Unit{})
	if part, _ := r.Shown(); part != "ANOTHER" {
		t.Error(part)
	}
}
