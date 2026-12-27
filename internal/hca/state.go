// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"time"
)

// version changes with the form of what is saved, to which TestSavedForm holds it, and with its meaning, which no test sees: some
// numbers that are saved count the constants of a list.
const version = 9

// oldest is the first that can be read still. What it lacks is right as zeros: a port without a limit.
const oldest = 8

type saved struct {
	Version  int
	Number   uint16
	Segment  segment
	Half     half
	Bells    [][3]uint32 // that nobody could hear, as the function was not the bus's master
	Boot     Boot
	State    state
	Physical *common // by the physical function
}

// common is what the functions share.
type common struct {
	Port   port
	Faults faults
	Health health
	Time   uint64
}

func (f *Function) encode() ([]byte, error) {
	n := f.nic
	n.front.Lock()
	s := saved{Version: version, Number: f.number, Segment: f.segment, Half: f.half, Boot: f.boot, State: f.state}
	for _, b := range f.bells {
		s.Bells = append(s.Bells, [3]uint32{uint32(b.kind), b.number, b.value})
	}
	if f.physical() {
		s.Physical = &common{Port: n.port, Faults: n.faults, Health: n.health, Time: n.timer()}
		s.Physical.Port.Unsent, s.Physical.Port.Excused = n.unsent(), 0 // another cable counts anew
	}
	n.front.Unlock()
	var b bytes.Buffer
	err := gob.NewEncoder(&b).Encode(s)
	return b.Bytes(), err
}

// Save implements [HCA].
func (f *Function) Save() ([]byte, error) {
	n := f.nic
	n.mu.Lock()
	defer n.mu.Unlock()
	for f.physical() && room(n.port.Arrived) {
		select {
		case frame := <-n.cable().Frames():
			n.port.Arrived = append(n.port.Arrived, frame)
			continue
		default:
		}
		break
	}
	return f.encode()
}

// room tells if another frame may wait with those that do.
func room(waiting [][]byte) bool {
	size := 0
	for _, frame := range waiting {
		size += len(frame)
	}
	return len(waiting) < maxHeld && size < maxHeldBytes
}

// StateSize implements [HCA]: what it would be now, and room for what comes until the machine stands still.
func (f *Function) StateSize() uint64 {
	const (
		held = 2 * maxHeldBytes // which may wait for the function, and for the port
		each = 400 << 10        // of a pair: as many requests as it can have under way, each with all of its data in itself
	)
	f.nic.mu.Lock()
	defer f.nic.mu.Unlock()
	b, _ := f.encode()
	size := uint64(len(b)+len(f.state.Pairs)*each) + held + 1<<20
	if f.physical() && f.nic.port.Delay != 0 {
		size += maxLateBytes
	}
	return size
}

// ErrState is a saved state that this cannot have written.
var ErrState = errors.New("not a state of this adapter")

func (f *Function) decode(b []byte) (s saved, err error) {
	s.State.reset()
	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(&s); err != nil {
		return s, fmt.Errorf("%w: %w", ErrState, err)
	}
	for _, k := range s.State.Keys {
		s.State.listed += k.units()
	}
	switch {
	case s.Version < oldest || s.Version > version:
		return s, fmt.Errorf("%w: it has version %d, and not %d to %d", ErrState, s.Version, oldest, version)
	case s.Number != f.number:
		return s, fmt.Errorf("%w: it is of function %d, and not %d", ErrState, s.Number, f.number)
	case f.physical() != (s.Physical != nil) || s.Physical != nil && !s.Physical.sound() || !s.State.sound():
		return s, fmt.Errorf("%w: it is damaged", ErrState)
	}
	return s, nil
}

// Check implements [HCA].
func (f *Function) Check(b []byte) error {
	_, err := f.decode(b)
	return err
}

// Load implements [HCA].
func (f *Function) Load(b []byte) error {
	s, err := f.decode(b)
	if err != nil {
		return err
	}
	n := f.nic
	n.mu.Lock()
	defer n.mu.Unlock()
	n.front.Lock()
	defer n.front.Unlock()
	f.segment, f.half, f.bells, f.boot, f.state, f.due = s.Segment, s.Half, nil, s.Boot, s.State, nil
	for _, b := range s.Bells {
		f.bells = append(f.bells, bell{byte(b[0]), b[1], b[2]})
	}
	if p := s.Physical; p != nil {
		n.port, n.faults, n.health = p.Port, p.Faults, p.Health
		n.port.Excused = n.dropped()
		n.base = p.Time - uint64(n.Clock.Now()/time.Nanosecond)
		if n.port.Link.State != linkDown {
			n.port.Link.Asked, n.port.Link.Next = true, 0 // the switch has to hear from where the port is now
		}
	}
	return nil
}

func (r *ring) sound(context []byte, size int) bool {
	return r.LogSize <= logQueueSize && r.LogStride <= maxStride && r.PageShift >= 12 && r.PageShift <= 30 &&
		uint64(len(r.Pages))<<r.PageShift >= r.Offset+1<<(r.LogSize+r.LogStride) && len(context) == size
}

// sound tells if what would end the process, or have a fault never end, is as it can have been set.
func (c *common) sound() bool {
	p, mtu := &c.Port, c.Port.Link.Info[infoMTU]>>4
	return p.MTU <= maxMTU && mtu >= 1 && mtu <= 5 && p.LoseFrames >= 0 && c.Faults.FailSends >= 0
}

// sound tells if all is as long as what works with it takes for granted.
func (s *state) sound() bool {
	if s.listed > maxUnits {
		return false
	}
	for _, q := range s.EQs {
		if !q.Ring.sound(q.Context, contextSize) || q.Ring.LogStride != 6 {
			return false
		}
	}
	for _, q := range s.CQs {
		if !q.Ring.sound(q.Context, contextSize) || uint64(q.Ring.LogStride) != logComplete+cqEntry.Get(q.Context) {
			return false
		}
	}
	for _, queues := range []map[uint32]*workQueue{s.SQs, s.RQs} {
		for _, q := range queues {
			if !q.Ring.sound(q.Context, workContextSize) || q.Ring.LogSize > logWorkSize {
				return false
			}
		}
	}
	for _, q := range s.Pairs {
		for _, x := range []struct {
			r    *ring
			none bool
		}{{&q.Requests, q.NoRequests}, {&q.Buffers, q.NoBuffers}} {
			if !x.none && !x.r.sound(q.Context, pairContextSize) || x.r.LogSize > logWorkSize {
				return false
			}
		}
		if len(q.Context) != pairContextSize || !q.Link.Sound() || q.State > pairFailed || q.Requests.LogStride != logBlock {
			return false
		}
		if (q.State == pairReceives || q.State == pairSends) && q.Link.MTU < 128 {
			return false
		}
	}
	for _, q := range s.Shared {
		if !q.Ring.sound(q.Context, sharedKinds[q.Extended].size) || q.Ring.LogStride < minSharedStride {
			return false
		}
	}
	for _, k := range s.Keys {
		if k.Shift > maxShift {
			return false
		}
	}
	for _, c := range s.TIRs {
		if len(c) != tirSize {
			return false
		}
	}
	return true
}
