// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"encoding/gob"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/cuckoo/internal/savedtest"
)

func TestSavedForm(t *testing.T) {
	savedtest.Is(t, version, saved{}, map[string]string{
		"hca.state.listed":          "it is counted anew of the keys",
		"hca.pair.host":             "it is made anew at each use",
		"hca.port.logged":           "a process that loads a state has a log of its own",
		"hca.port.quiet":            "the same",
		"hca.pair.due":              "the list that it tells of is made anew by Resume",
		"hca.pair.held":             "each turn finds it out anew",
		"hca.pair.turn":             "a turn is no longer than the machine is at work",
		"hca.pair.part":             "the same",
		"hca.credits.held":          "a pair that is still held back finds it out anew",
		"hca.credits.again":         "it is of what is held",
		"hca.credits.until":         "the same",
		"hca.credits.told":          "a process that loads a state has a cable of its own",
		"transport.Connection.held": "the next packet finds it out anew",
	})
}

// What somebody has broken is so until a word to the contrary, for the machine that is loaded too.
func TestFaultsStay(t *testing.T) {
	l, o := newLab(t), newLab(t)
	d, e := l.driver(t, 0), o.driver(t, 0)
	l.nic.LoseCommands(2)
	l.nic.FailSends(3)
	l.nic.LoseFrames(4, 5)
	l.nic.BreakPort(true)
	if err := l.nic.DelayFrames(time.Millisecond); err != nil {
		t.Fatal(err)
	}
	d.f.Reset(firmware)
	l.nic.Hang() // which alone a reset mends
	want := Faults{Broken: true, LoseAfter: 4, LoseFrames: 5, Delay: time.Millisecond, FailSends: 3, LoseCommands: 2, Hung: true}
	if got := l.nic.Faults(); got != want {
		t.Errorf("after a reset %+v", got)
	}
	d.f.Quiesce()
	b, err := d.f.Save()
	if err != nil {
		t.Fatal(err)
	}
	e.f.Quiesce()
	if err := e.f.Load(b); err != nil || o.nic.Faults() != want {
		t.Errorf("after a load %+v, %v", o.nic.Faults(), err)
	}
}

// The firmware starts anew with what it had where it was saved.
func TestRestartAfterALoad(t *testing.T) {
	d := newLab(t).infiniband(t)
	d.f.Quiesce()
	b, err := d.f.Save()
	if err != nil {
		t.Fatal(err)
	}
	l := newLab(t)
	other := l.driver(t, 0)
	other.f.Quiesce()
	if err := other.f.Load(b); err != nil {
		t.Fatal(err)
	}
	other.f.Resume()
	version := other.word(0)
	l.nic.Hang()
	other.put(queueLow, interfaceRestart<<interfaceShift)
	other.settle()
	other.look(func(*state) {
		if !l.nic.port.InfiniBand {
			t.Error("the port is of another kind")
		}
	})
	if got := other.word(0); version == 0 || got != version {
		t.Errorf("version %#x, not %#x", got, version)
	}
}

// What a state says of sizes and places is held to what the adapter takes for granted.
func TestStatesThatDoNotFitTogether(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	pair := d.pair(kindReliable).number
	ready := d.pair(kindReliable)
	ready.open(5, peerIP, peerMAC)
	shared, _, _ := d.shared(0x90c, 0)
	d.f.Quiesce()
	good, err := d.f.Save()
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(s *saved){
		"a pair's requests":     func(s *saved) { s.State.Pairs[pair].Requests.Pages = nil },
		"a pair's buffers":      func(s *saved) { s.State.Pairs[pair].Buffers.Pages = nil },
		"a pair's connection":   func(s *saved) { s.State.Pairs[pair].Link.At = 1 },
		"a shared queue":        func(s *saved) { s.State.Shared[shared].Ring.Pages = nil },
		"a shared queue's step": func(s *saved) { s.State.Shared[shared].Ring.LogStride = 3 },
		"a key's pages":         func(s *saved) { s.State.Keys[d.key>>8].Shift = 64 },
		"no MTU of a pair":      func(s *saved) { s.State.Pairs[ready.number].Link.MTU = 0 },
		"the port's MTU":        func(s *saved) { s.Physical.Port.MTU = maxMTU + 1 },
		"no MTU on InfiniBand":  func(s *saved) { s.Physical.Port.Link.Info[36] = 0 },
		"an MTU on InfiniBand":  func(s *saved) { s.Physical.Port.Link.Info[36] = 6 << 4 },
		"frames to lose":        func(s *saved) { s.Physical.Port.LoseFrames = -1 },
		"sends to fail":         func(s *saved) { s.Physical.Faults.FailSends = -1 },
	} {
		var s saved
		if err := gob.NewDecoder(bytes.NewReader(good)).Decode(&s); err != nil {
			t.Fatal(err)
		}
		change(&s)
		var b bytes.Buffer
		if err := gob.NewEncoder(&b).Encode(s); err != nil {
			t.Fatal(err)
		}
		if err := d.f.Check(b.Bytes()); !errors.Is(err, ErrState) || !strings.HasSuffix(err.Error(), ": it is damaged") {
			t.Errorf("%s: %v", name, err)
		}
	}
	another := newLab(t).nic.Function(Place{Number: 1})
	if err := another.Check(good); !errors.Is(err, ErrState) || !strings.HasSuffix(err.Error(), "of function 0, and not 1") {
		t.Errorf("at another function: %v", err)
	}
	if err := d.f.Check(good); err != nil {
		t.Error(err)
	}
	var s state
	s.reset()
	if s.listed = maxUnits; !s.sound() {
		t.Error("the keys may not have all that they may")
	}
	if s.listed++; s.sound() {
		t.Error("the keys have more than they may")
	}
}

// While frames are to be late, there may be more of them by the time that a machine stands still.
func TestStateSizeWithLateFrames(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0)
	if err := l.nic.DelayFrames(time.Second); err != nil {
		t.Fatal(err)
	}
	told := d.f.StateSize()
	d.look(func(*state) {
		for range 4 {
			l.nic.put(bytes.Repeat([]byte{0xff}, 8<<20))
		}
	})
	d.f.Quiesce()
	b, err := d.f.Save()
	if err != nil || uint64(len(b)) > told || len(b) < 32<<20 {
		t.Errorf("%d bytes came, and %d were told: %v", len(b), told, err)
	}
}

func TestSaving(t *testing.T) {
	l, d, out := joined(t)
	l.now.Store(int64(7 * time.Second))
	d[1].put(firstUserPage+0x20, 0) // half a doorbell
	for i := range d {
		d[i].f.Quiesce()
	}
	d[0].submit(out[0], d[0].request(frame(cardMAC+1, 0, 77))) // nobody is there to send it
	l.nic.mu.Lock()
	d[1].f.deliver(frame(cardMAC+1, 0, 88))
	l.nic.port.Arrived = append(l.nic.port.Arrived, frame(cardMAC+2, 0, 99))
	l.nic.mu.Unlock()
	if l.cable.flushes < len(d) {
		t.Error("frames may still be on their way")
	}
	other := newLab(t)
	other.now.Store(int64(3 * time.Second)) // its machine has run for another time
	for i := range d {
		b, err := d[i].f.Save()
		if err != nil || uint64(len(b)) > d[i].f.StateSize() {
			t.Fatalf("%d bytes of %d: %v", len(b), d[i].f.StateSize(), err)
		}
		f := other.nic.Function(Place{Number: i})
		f.Attach(d[i].m)
		f.Quiesce()
		if err := f.Load(b); err != nil {
			t.Fatal(err)
		}
		if err := f.Load(b[:len(b)/2]); !errors.Is(err, ErrState) {
			t.Errorf("half a state: %v", err)
		}
		d[i].f = f
	}
	if got := d[0].word(healthCounter); got != 70 {
		t.Errorf("health goes on at %d", got)
	}
	for i := range d {
		d[i].f.Resume()
	}
	d[1].put(firstUserPage+0x24, d[1].cq) // the other half
	d[0].put(firstUserPage+0x800, 0, out[0].number<<8)
	d[0].settle()
	d[1].settle()
	if a, b := d[1].completion(0), d[1].completion(1); be.Uint32(a[44:])+be.Uint32(b[44:]) != 77+88 {
		t.Errorf("after loading: %x and %x", a, b)
	}
	d[2].waits(0, 0)
	<-d[2].m.interrupts
	if c := d[2].completion(0); be.Uint32(c[44:]) != 99 {
		t.Errorf("what had arrived is lost: %x", c)
	}
	if e := d[1].event(0); be.Uint32(e[56:]) != d[1].cq {
		t.Errorf("the wish for an event is lost: %x", e)
	}
}

// All that may come between the word on the size and the state itself has room there.
func TestStateSize(t *testing.T) {
	l, d, _ := joined(t)
	told := d[0].f.StateSize()
	d[0].f.Quiesce()
	jumbo := frame(cardMAC, 9, maxMTU-checksum)
	l.nic.mu.Lock()
	for range maxHeld {
		d[0].f.deliver(jumbo)
	}
	l.nic.mu.Unlock()
	l.cable.in = make(chan []byte, maxHeld)
	for range maxHeld {
		l.cable.in <- jumbo
	}
	b, err := d[0].f.Save()
	if err != nil || uint64(len(b)) > told {
		t.Errorf("%d bytes came, and %d were told: %v", len(b), told, err)
	}
	d[0].look(func(s *state) {
		if held, arrived := len(s.Held), len(l.nic.port.Arrived); held < 100 || arrived < 100 {
			t.Errorf("only %d and %d frames were kept", held, arrived)
		}
	})
}

func TestStatesThatAreNotSound(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	w := d.sender()
	d.steer(d.receiver(), 0)
	pair := d.pair(kindReliable).number
	d.f.Quiesce()
	good, err := d.f.Save()
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(s *saved){
		"version":         func(s *saved) { s.Version++ },
		"function":        func(s *saved) { s.Number++ },
		"no port":         func(s *saved) { s.Physical = nil },
		"events' pages":   func(s *saved) { s.State.EQs[d.eq].Ring.Pages = nil },
		"completions":     func(s *saved) { s.State.CQs[d.cq].Ring.LogSize = 40 },
		"entry's size":    func(s *saved) { s.State.CQs[d.cq].Ring.LogStride = 4 },
		"longer entry":    func(s *saved) { s.State.CQs[d.cq].Ring.LogStride = 7; s.State.CQs[d.cq].Ring.LogSize = 2 },
		"requests":        func(s *saved) { s.State.SQs[w.number].Ring.LogSize = 16 },
		"queue's context": func(s *saved) { s.State.SQs[w.number].Context = nil },
		"pair's context": func(s *saved) {
			q := s.State.Pairs[pair]
			q.Context, q.NoRequests, q.NoBuffers = nil, true, true
		},
		"receiver's words": func(s *saved) { s.State.TIRs[1<<19] = []byte{1} },
	} {
		s := saved{}
		if err := gob.NewDecoder(bytes.NewReader(good)).Decode(&s); err != nil {
			t.Fatal(err)
		}
		change(&s)
		var b bytes.Buffer
		if err := gob.NewEncoder(&b).Encode(s); err != nil {
			t.Fatal(err)
		}
		if err := d.f.Load(b.Bytes()); !errors.Is(err, ErrState) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := d.f.Load(good); err != nil {
		t.Error(err)
	}
}
