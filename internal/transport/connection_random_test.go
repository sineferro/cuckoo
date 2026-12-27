// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"bytes"
	"encoding/binary"
	"math/rand"
	"testing"
)

// Where a side has what.
const (
	source   = 0       // never changes
	written  = 1 << 16 // by the other side
	fetched  = 2 << 16
	received = 3 << 16
	counted  = received + 1<<15 // by the other side's atomics
	results  = counted + 1<<12
)

// load is what one side is to do.
type load struct {
	all   int       // requests
	later []Receive // that the other side gives in time
	right []func() bool
}

// loaded gives a side requests of all kinds.
func loaded(r *rand.Rand, s *side) *load {
	l := &load{all: 5 + r.Intn(30)}
	copy(s.memory[source:], pattern(1<<16, byte(s.c.Pair)))
	free := map[Operation]uint64{Write: written, Read: fetched, Send: received, FetchAdd: results}
	for i := range l.all {
		q := Request{Cookie: uint64(i), Fence: r.Intn(8) == 0, Key: theKey}
		q.Operation = []Operation{Write, Read, Read, FetchAdd, Send, Local}[r.Intn(6)]
		q.Size = []uint32{0, 1, 255, 256, 257, 511, 1024, 3000, 9000}[r.Intn(9)]
		if q.Operation == FetchAdd {
			q.Size = 8
		}
		from, to := uint64(source+r.Intn(1<<16-9000)), free[q.Operation]
		if q.Operation == Local || to&(1<<15-1)+uint64(q.Size) >= 1<<15 {
			s.requests = append(s.requests, Request{Operation: Local, Cookie: q.Cookie, Fence: q.Fence})
			continue
		}
		free[q.Operation] += uint64(q.Size)
		here, there := s.memory, s.other.memory
		same := func(a, b []byte) func() bool { return func() bool { return bytes.Equal(a, b) } }
		switch q.Operation {
		case Write:
			q.Address, q.Segments = to, at(from, q.Size)
			l.right = append(l.right, same(here[from:][:q.Size], there[to:][:q.Size]))
		case Read:
			q.Address, q.Segments = from, at(to, q.Size)
			l.right = append(l.right, same(there[from:][:q.Size], here[to:][:q.Size]))
		case Send:
			q.Segments = at(from, q.Size)
			l.later = append(l.later, Receive{Segments: at(to, q.Size), Size: q.Size})
			l.right = append(l.right, same(here[from:][:q.Size], there[to:][:q.Size]))
		case FetchAdd:
			q.Address, q.Swap, q.Segments = counted, 1, at(to, q.Size)
			l.right = append(l.right, func() bool { return binary.LittleEndian.Uint64(here[to:]) == (to-results)/8 })
		}
		s.requests = append(s.requests, q)
	}
	return l
}

type flying struct {
	due    uint64
	packet []byte
}

// Two sides ask each other for anything at once, over a line that loses, delays and stalls, and refuses some packets at first.
func TestAnything(t *testing.T) {
	for seed := range int64(400) {
		if anything(t, seed); t.Failed() {
			t.Fatalf("with seed %d", seed)
		}
	}
}

func anything(t *testing.T, seed int64) {
	const tick, latest, longest = 20_000, 100_000, 400_000_000 // ns
	r := rand.New(rand.NewSource(seed))
	settings := usual
	settings.Reads, settings.WaitCode = 1<<r.Intn(5), byte(r.Intn(20)+1)
	a, b := couple(settings)
	sides, loads := []*side{a, b}, []*load{loaded(r, a), loaded(r, b)}
	for _, s := range sides {
		s.fits = func(int) bool { return r.Intn(8) != 0 }
	}
	lost, stalls := r.Float64()*0.03, r.Float64()*0.0002
	var lines [2][]flying
	var stalled [2]uint64
	for steps := 0; len(a.done) < loads[0].all || len(b.done) < loads[1].all; steps++ {
		if *a.now += tick; steps > 1_500_000 {
			t.Errorf("%d and %d are done of %d and %d", len(a.done), len(b.done), loads[0].all, loads[1].all)
			return
		}
		for i, s := range sides {
			if l := loads[1-i]; len(l.later) > 0 && r.Intn(50) == 0 {
				s.buffers, l.later = append(s.buffers, l.later[0]), l.later[1:]
			}
			for len(lines[i]) > 0 && lines[i][0].due <= *a.now {
				s.link, lines[i] = append(s.link, lines[i][0].packet), lines[i][1:]
			}
			s.hear()
			s.busy = r.Intn(10) == 0
			s.c.Expire(s)
			more := s.c.Respond(s, 1+r.Intn(16))
			more = s.c.Transmit(s, 1+r.Intn(16)) || more
			if s.c.Dead || !more && len(s.c.Queue) > 0 && s.c.Wake() == 0 {
				t.Errorf("side %d: dead %v for %d, %d under way until %d", i, s.c.Dead, s.c.Reason, len(s.c.Queue), s.c.Wake())
				return
			}
			to := 1 - i
			if r.Float64() < stalls {
				stalled[to] = *a.now + uint64(r.Intn(longest))
			}
			for _, p := range s.other.link {
				if r.Float64() < lost {
					continue
				}
				due := max(*a.now+uint64(r.Intn(latest)), stalled[to])
				if n := len(lines[to]); n > 0 {
					due = max(due, lines[to][n-1].due)
				}
				lines[to] = append(lines[to], flying{due, p})
			}
			s.other.link = nil
		}
	}
	for i, s := range sides {
		for k, d := range s.done {
			if d != (outcome{uint64(k), Fine}) {
				t.Errorf("side %d: %v", i, s.done)
				return
			}
		}
		for k, right := range loads[i].right {
			if !right() {
				t.Errorf("side %d: the outcome of transfer %d", i, k)
			}
		}
	}
}
