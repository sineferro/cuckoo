// SPDX-License-Identifier: Apache-2.0

// Package dpu joins the adapters of a card that has a computer of its own: one for the server, and two for that computer, of
// which one has the cable and the other the server. In the mode in which that computer rules the port, a frame of the server's
// gets to the cable only if a program there passes it on. In the other the server's adapter has the cable itself.
package dpu

import (
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/sineferro/cuckoo/internal/clock"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/wire"
)

// Adapters are the three, and what joins them.
type Adapters struct {
	nics     [hca.Sides]*hca.NIC
	ends     [hca.Sides]*end
	attached [hca.Sides]atomic.Bool
	outside  *shared
	inside   [2]*wire.Wire // the server's end, and the computer's
	nothing  [2]*wire.Wire // for each of the computer's, as each counts what it drops
	log      *slog.Logger

	mu     sync.Mutex
	direct bool // the server has the cable
}

// New makes them for a card whose cable is given. The computer has the port until Cross says otherwise. Each adapter has a clock
// of its own, as a tick that three wait for comes to one.
func New(c hca.Config, clocks func() clock.Clock, outside *wire.Wire) (*Adapters, error) {
	server, inner, err := wire.Pair()
	if err != nil {
		return nil, err
	}
	a := &Adapters{
		outside: &shared{Wire: outside}, inside: [2]*wire.Wire{server, inner},
		nothing: [2]*wire.Wire{wire.None(), wire.None()}, log: c.Log,
	}
	for side, c := range a.cables(false) {
		a.ends[side] = &end{}
		a.ends[side].plug(c)
	}
	for side := range a.nics {
		own := c
		own.Wire, own.Clock = a.ends[side], clocks()
		own.MAC, own.GUID = hca.Side(side).Addresses(c.MAC, c.GUID)
		if hca.Side(side) != hca.Server {
			own.VFs = 0
		}
		a.nics[side] = hca.New(own)
	}
	return a, nil
}

// Close ends all but the cable, which is the caller's.
func (a *Adapters) Close() {
	for _, n := range a.nics {
		n.Close()
	}
	for _, w := range a.inside {
		w.Close()
	}
}

// Function makes a function of its side's adapter.
func (a *Adapters) Function(p hca.Place) hca.HCA { return a.nics[p.Side].Function(p) }

// Server is the adapter that the server has.
func (a *Adapters) Server() *hca.NIC { return a.nics[hca.Server] }

// AtPort does something with the adapter that has the cable, which stays the one until that is done.
func (a *Adapters) AtPort(do func(*hca.NIC)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	do(a.nics[ruler(a.direct)])
}

func ruler(direct bool) hca.Side {
	if direct {
		return hca.Server
	}
	return hca.InsidePort
}

// Attached says whether a machine has a side's function. The link between the server and the computer is up while both are there.
func (a *Adapters) Attached(s hca.Side, is bool) { a.attached[s].Store(is) }

// Cross has the server's adapter at the cable itself, or the computer between them. What is broken at the cable stays with it,
// unless loaded says that each adapter gets that from a snapshot.
func (a *Adapters) Cross(direct, loaded bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if direct == a.direct {
		return
	}
	cables := a.cables(direct)
	for side, n := range a.nics {
		n.Recable(func() { a.ends[side].plug(cables[side]) })
	}
	if !loaded {
		a.nics[ruler(a.direct)].GiveCable(a.nics[ruler(direct)])
	}
	if a.direct = direct; direct {
		a.renew()
	}
}

// renew puts a new cable in the place of the one inside, which nobody uses now, as frames may still be in that.
func (a *Adapters) renew() {
	server, inner, err := wire.Pair()
	if err != nil {
		a.log.Error("the card keeps the cable inside, with the frames that are in it", "why", err)
		return
	}
	for _, w := range a.inside {
		w.Close()
	}
	a.inside = [2]*wire.Wire{server, inner}
}

// cables are what each side's adapter has in it.
func (a *Adapters) cables(direct bool) [hca.Sides]cable {
	has := func(s hca.Side) func() bool { return a.attached[s].Load }
	if direct {
		nobody := func() bool { return false }
		return [hca.Sides]cable{
			hca.Server:     {a.outside.Wire, a.outside.Connected},
			hca.InsidePort: {a.nothing[0], nobody}, hca.InsideHost: {a.nothing[1], nobody},
		}
	}
	return [hca.Sides]cable{
		hca.Server:     {a.inside[0], has(hca.InsideHost)},
		hca.InsideHost: {a.inside[1], has(hca.Server)},
		hca.InsidePort: {a.outside.Wire, a.outside.Connected},
	}
}

// shared is a cable that two adapters may ask about at once, while one hands it to the other.
type shared struct {
	*wire.Wire
	mu sync.Mutex
}

// Connected implements [hca.Wire].
func (s *shared) Connected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Wire.Connected()
}

// end is what an adapter takes for its cable, whatever is plugged in there.
type end struct {
	now atomic.Pointer[plugged]
}

type cable struct {
	wire      *wire.Wire
	connected func() bool
}

type plugged struct {
	cable
	before uint64 // frames that were dropped by those that were plugged in earlier, less what this one had dropped by then
}

func (e *end) plug(c cable) {
	p := &plugged{cable: c}
	if e.now.Load() != nil {
		p.before = e.Dropped()
	}
	p.before -= c.wire.Dropped()
	e.now.Store(p)
}

func (e *end) Frames() <-chan []byte  { return e.now.Load().wire.Frames() }
func (e *end) Send(frame []byte)      { e.now.Load().wire.Send(frame) }
func (e *end) Signal(word []byte)     { e.now.Load().wire.Signal(word) }
func (e *end) Busy() bool             { return e.now.Load().wire.Busy() }
func (e *end) Ready() <-chan struct{} { return e.now.Load().wire.Ready() }
func (e *end) Flush()                 { e.now.Load().wire.Flush() }
func (e *end) Connected() bool        { return e.now.Load().connected() }

func (e *end) Dropped() uint64 {
	p := e.now.Load()
	return p.before + p.wire.Dropped()
}
