// SPDX-License-Identifier: Apache-2.0

package dpu

import (
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/sineferro/cuckoo/internal/clock"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/wire"
)

var quiet = slog.New(slog.DiscardHandler)

type rig struct {
	*Adapters
	t      *testing.T
	peer   *wire.Wire // the cable's other end
	unplug func()     // closes it
	ticks  []chan time.Time
}

// clock is one that ticks when a test says so.
func (r *rig) clock() clock.Clock {
	c, ticks := clock.New(time.Hour), make(chan time.Time)
	c.Ticks, r.ticks = ticks, append(r.ticks, ticks)
	return c
}

func start(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	open := func(own, other string) *wire.Wire {
		w, err := wire.Open(dir+"/"+own, dir+"/"+other, quiet)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	cable := open("card", "switch")
	t.Cleanup(cable.Close)
	r := &rig{t: t}
	a, err := New(hca.Config{
		MAC: 0x02000000a201, GUID: 0x020000030000a201, VFs: 2, Speed: 400, Lanes: 4, Fabric: wire.None(),
		Log: quiet,
	}, r.clock, cable)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	r.Adapters, r.peer = a, open("switch", "card")
	if !r.outside.Connected() || !r.peer.Connected() { // by which they are plugged in
		t.Fatal("no cable")
	}
	r.unplug = sync.OnceFunc(r.peer.Close)
	t.Cleanup(r.unplug)
	return r
}

func (r *rig) port() (is *hca.NIC) {
	r.AtPort(func(n *hca.NIC) { is = n })
	return is
}

func (r *rig) goes(what string, from, to interface {
	Send(frame []byte)
	Frames() <-chan []byte
}) {
	r.t.Helper()
	from.Send([]byte(what))
	select {
	case got := <-to.Frames():
		if string(got) != what {
			r.t.Errorf("%q has come, and not %q", got, what)
		}
	case <-time.After(10 * time.Second):
		r.t.Fatalf("%q has not come", what)
	}
}

func (r *rig) linked(when string, server, port, host bool) {
	r.t.Helper()
	got := [hca.Sides]bool{r.ends[hca.Server].Connected(), r.ends[hca.InsidePort].Connected(), r.ends[hca.InsideHost].Connected()}
	if want := [hca.Sides]bool{server, port, host}; got != want {
		r.t.Errorf("%s: the links of the server, the port and the host's side are %v, and not %v", when, got, want)
	}
}

// The adapters' workers take what comes. So the ends are looked at with no function made, when a worker takes nothing.
func TestTheComputerIsBetweenThem(t *testing.T) {
	r := start(t)
	server, port, host := r.ends[hca.Server], r.ends[hca.InsidePort], r.ends[hca.InsideHost]
	r.goes("out of the server", server, host)
	r.goes("to the server", host, server)
	r.goes("to the cable", port, r.peer)
	r.goes("from the cable", r.peer, port)
	if r.port() != r.nics[hca.InsidePort] || r.Server() != r.nics[hca.Server] {
		t.Error("the port is not the computer's")
	}
}

func TestTheServerHasTheCable(t *testing.T) {
	r := start(t)
	r.Cross(true, false)
	r.goes("out of the server", r.ends[hca.Server], r.peer)
	r.goes("to the server", r.peer, r.ends[hca.Server])
	if r.port() != r.Server() {
		t.Error("the port is not the server's")
	}
	r.Cross(false, false)
	r.goes("to the cable", r.ends[hca.InsidePort], r.peer)
	r.goes("out of the server", r.ends[hca.Server], r.ends[hca.InsideHost])
}

func TestLinks(t *testing.T) {
	r := start(t)
	r.linked("nobody is there", false, true, false)
	r.Attached(hca.Server, true)
	r.linked("the server is", false, true, true)
	r.Attached(hca.InsideHost, true)
	r.linked("both are", true, true, true)
	r.Attached(hca.Server, false)
	r.linked("the server has gone", true, true, false)
	r.Attached(hca.InsideHost, false)
	r.Cross(true, false)
	r.linked("the server has the cable", true, false, false)
}

// What a mode's cable has dropped counts on in the next, and what another had dropped before does not.
func TestDroppedOverAChange(t *testing.T) {
	r := start(t)
	r.unplug()
	port, server := r.ends[hca.InsidePort], r.ends[hca.Server]
	port.Send([]byte("lost"))
	port.Flush()
	r.Cross(true, false)
	if port.Dropped() != 1 || server.Dropped() != 0 {
		t.Errorf("dropped %d and %d, and not 1 and 0", port.Dropped(), server.Dropped())
	}
	server.Send([]byte("lost too"))
	server.Flush()
	r.Cross(false, false)
	if port.Dropped() != 1 || server.Dropped() != 1 {
		t.Errorf("dropped %d and %d, and not 1 and 1", port.Dropped(), server.Dropped())
	}
}

// Frames that nobody took before a change are gone, and do not come out when the cable is between them again.
func TestNothingOldComesOut(t *testing.T) {
	r := start(t)
	r.ends[hca.Server].Send([]byte("old"))
	r.ends[hca.InsideHost].Send([]byte("old too"))
	r.Cross(true, false)
	r.Cross(false, false)
	r.goes("out of the server", r.ends[hca.Server], r.ends[hca.InsideHost])
	r.goes("to the server", r.ends[hca.InsideHost], r.ends[hca.Server])
}

func TestEachUnpluggedEndCountsItsOwn(t *testing.T) {
	r := start(t)
	r.Cross(true, false)
	host := r.ends[hca.InsideHost]
	host.Send([]byte("lost"))
	if host.Flush(); host.Dropped() != 1 || r.ends[hca.InsidePort].Dropped() != 0 {
		t.Errorf("dropped %d at the server's side and %d at the port", host.Dropped(), r.ends[hca.InsidePort].Dropped())
	}
}

func TestWhatIsBrokenStaysWithTheCable(t *testing.T) {
	r := start(t)
	r.port().BreakPort(true)
	r.port().LoseFrames(3, 4)
	if err := r.port().DelayFrames(time.Millisecond); err != nil {
		t.Fatal(err)
	}
	want := hca.Faults{Broken: true, LoseAfter: 3, LoseFrames: 4, Delay: time.Millisecond}
	r.Cross(true, false)
	r.Cross(true, false)
	if server, port := r.Server().Faults(), r.nics[hca.InsidePort].Faults(); server != want || port != (hca.Faults{}) {
		t.Errorf("the server has %+v, and the computer %+v", server, port)
	}
}

// Each adapter's state has what was broken at its cable, whichever is loaded first.
func TestALoadedModeMovesNoFaults(t *testing.T) {
	r := start(t)
	r.Cross(true, false)
	r.nics[hca.InsidePort].BreakPort(true) // as the computer's function is loaded
	r.Cross(false, true)
	if got := r.port().Faults(); got != (hca.Faults{Broken: true}) {
		t.Errorf("the port has %+v", got)
	}
}

// What an act does is at the adapter that has the cable, however soon the mode changes.
func TestTheCableStaysForAnAct(t *testing.T) {
	r, changed := start(t), make(chan bool)
	r.AtPort(func(n *hca.NIC) {
		go func() {
			r.Cross(true, false)
			close(changed)
		}()
		select {
		case <-changed:
			t.Error("the mode has changed under the act")
		case <-time.After(50 * time.Millisecond):
		}
		n.LoseFrames(1, 2)
	})
	<-changed
	if got := r.Server().Faults(); got != (hca.Faults{LoseAfter: 1, LoseFrames: 2}) {
		t.Errorf("the server's adapter has %+v", got)
	}
}

// A tick comes to one of those that wait for it, and a busy adapter is never the first: so no two share a clock.
func TestEachAdapterSeesItsOwnLink(t *testing.T) {
	r := start(t)
	if len(r.ticks) != int(hca.Sides) {
		t.Fatalf("%d clocks for %d adapters", len(r.ticks), hca.Sides)
	}
	r.Attached(hca.Server, true)
	r.Attached(hca.InsideHost, true)
	for _, up := range []bool{true, false} {
		r.Attached(hca.InsideHost, up)
		for range 2 { // the second is taken once the first was looked at
			r.ticks[hca.Server] <- time.Time{}
		}
		if got := r.Server().Port(); got.Up != up {
			t.Errorf("the server's link is up: %v, and not %v", got.Up, up)
		}
	}
}

// Both send as fast as they can, and nobody takes anything: neither waits for the other.
func TestNobodyWaitsForTheOther(t *testing.T) {
	r := start(t)
	ended := make(chan bool)
	for _, s := range []hca.Side{hca.Server, hca.InsideHost} {
		go func() {
			for range 5000 {
				r.ends[s].Send(make([]byte, 1500))
			}
			r.ends[s].Flush()
			ended <- true
		}()
	}
	for range 2 {
		select {
		case <-ended:
		case <-time.After(20 * time.Second):
			t.Fatal("one waits for ever")
		}
	}
}

func TestAddresses(t *testing.T) {
	r := start(t)
	for side, want := range [hca.Sides]uint64{0x02000000a201, 0x02000000a202, 0x02000000a203} {
		if n := r.nics[side]; n.MAC != want || n.GUID != want-0x02000000a201+0x020000030000a201 || (n.VFs > 0) != (side == 0) {
			t.Errorf("side %d: %#x, %#x, %d virtual functions", side, n.MAC, n.GUID, n.VFs)
		}
	}
}
