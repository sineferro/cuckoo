// SPDX-License-Identifier: Apache-2.0

package rshim

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/files/sealed/sealedtest"

	"github.com/sineferro/cuckoo/internal/savedtest"
	"github.com/sineferro/cuckoo/internal/state"
	"github.com/sineferro/cuckoo/internal/tmfifo"
)

func TestSavedForm(t *testing.T) { sealedtest.Gob[saved](t, "testdata/saved.txt", stateVersion, nil) }

func (r *rig) save() []byte {
	r.t.Helper()
	b, err := r.Snapshot()
	r.must(err)
	return b
}

// saveOwn has nothing of the function's space.
func (r *rig) saveOwn() []byte {
	r.t.Helper()
	r.Lock()
	defer r.Unlock()
	b, err := r.Save()
	r.must(err)
	if size := r.StateSize(); size < uint64(len(b)) {
		r.t.Errorf("%d bytes were announced, and %d came", size, len(b))
	}
	return b
}

func (r *rig) loadOwn(b []byte) error {
	r.Lock()
	defer r.Unlock()
	return r.Load(b)
}

func TestSnapshot(t *testing.T) {
	r, o := start(t), start(t)
	r.Write(config, 4, []byte{2, 0})
	r.put(scratch1, 5)
	r.put(bootData, 1)
	r.clock.Advance(time.Minute)
	message := tmfifo.Append(nil, tmfifo.Console, []byte("half of it"))
	r.words(toComputer, message[:16])
	r.Type(bytes.Repeat([]byte("x"), 2*maxWaiting))
	r.SetLink(3, 0)
	r.must(o.Restore(r.save()))
	b := make([]byte, 2)
	o.Read(config, 4, b)
	speed, _ := o.Link()
	if b[0] != 2 || o.get(scratch1) != 5 || o.get(bootCount) != 1 || o.get(uptime) != 60*ticksPerSec || speed != 3 ||
		!bytes.Equal(o.out, r.out) {
		t.Error("another function is there")
	}
	if o.words(toComputer, message[16:]); o.screen.String() != "half of it" {
		t.Errorf("%q", o.screen)
	}
	if o.last().Number != 0 {
		t.Error("there is an order")
	}
	r.FallOff()
	if r.must(o.Restore(r.save())); o.get(scratch1) != 1<<64-1 {
		t.Error("it is on the bus")
	}
}

// Words are dropped after a snapshot in a push only while its driver has not ended it.
func TestSnapshotAtTheEndOfAPush(t *testing.T) {
	for closed, want := range map[bool]uint64{false: 0, true: 1} {
		r, o := start(t), start(t)
		r.open()
		r.words(bootData, stream())
		if closed {
			r.shut(nil)
		}
		r.must(o.Restore(r.save()))
		if o.put(bootData, 1); o.get(bootCount) != want {
			t.Errorf("ended %t, and %d words wait", closed, o.get(bootCount))
		}
	}
}

// A stream that was on its way does not survive, whatever its machine still writes of it, and the computer is held.
func TestSnapshotInAPush(t *testing.T) {
	r, o := start(t), start(t)
	r.begins()
	b := r.save()
	r.must(o.Restore(b))
	o.shut(o.words(bootData, stream()[64:]))
	o.wants(Hold, 1)
	if s := o.Status(); s.Pushing || !strings.Contains(s.Refused, "snapshot") || !strings.Contains(o.log.String(), s.Refused) {
		t.Errorf("%+v", s)
	}
	r.must(r.Restore(b)) // while its own is on its way too
	if r.wants(Hold, 2); r.Status().Pushing {
		t.Error("the stream goes on")
	}
	r.boots()
	r.wants(Boot, 4)

	r.takes(4)
	before := r.save()
	r.open()
	r.must(r.Restore(before))
	if r.wants(Reset, 6); r.Status().Pushing || !strings.Contains(r.Status().Refused, "snapshot") {
		t.Error("the stream goes on in a machine that knows of none")
	}
}

// A snapshot that knows of no hold ends one, as nobody in that machine would.
func TestSnapshotOfBeforeAPush(t *testing.T) {
	for name, c := range map[string]struct {
		since  func(*rig)
		order  string
		number uint64
	}{
		"nothing":            {func(*rig) {}, "", 0},
		"a push on its way":  {(*rig).open, Reset, 2},
		"a refused one":      {(*rig).fails, Reset, 2},
		"one at its end":     {func(r *rig) { r.pushes(stream()) }, Reset, 3},
		"files that wait":    {(*rig).boots, Reset, 3},
		"files that went":    {func(r *rig) { r.boots(); r.takes(2) }, Boot, 2},
		"a reset of its own": {(*rig).resets, Reset, 1},
	} {
		r := start(t)
		before := r.save()
		c.since(r)
		r.must(r.Restore(before))
		r.wants(c.order, c.number)
		if _, held := r.Last(); held || r.Status().Pushing || r.get(bootControl) != bootDisk {
			t.Errorf("%s: it is held", name)
		}
	}
}

func TestStatesThatDoNotFit(t *testing.T) {
	r := start(t)
	r.put(scratch1, 5)
	b := r.saveOwn()
	of := func(change func(*saved)) []byte {
		var s saved
		r.must(state.Decode(b, &s))
		change(&s)
		b, err := state.Encode(s)
		r.must(err)
		return b
	}
	for name, b := range map[string][]byte{
		"cut short":             b[:len(b)/2],
		"too much waits":        of(func(s *saved) { s.Out = make([]byte, maxWaiting+8) }),
		"half a word waits":     of(func(s *saved) { s.Out = make([]byte, 4) }),
		"no message is halfway": of(func(s *saved) { s.In = make([]byte, 8) }),
		"half a word came":      of(func(s *saved) { s.In = make([]byte, 4) }),
		"no such place":         of(func(s *saved) { s.Registers.LogIndex = logWords }),
		"a FIFO too long":       of(func(s *saved) { s.Registers.Fifo = make([]uint64, bootWords+1) }),
		"a message too long":    of(func(s *saved) { s.Registers.Said = make([]uint64, logWords) }),
	} {
		if err := r.loadOwn(b); !errors.Is(err, state.Err) || r.get(scratch1) != 5 {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// FuzzLoad has a state that somebody made up.
func FuzzLoad(f *testing.F) {
	r := start(f)
	f.Add(r.saveOwn())
	r.open()
	r.Type([]byte("text"))
	f.Add(r.saveOwn())
	f.Fuzz(func(t *testing.T, b []byte) {
		_ = r.loadOwn(b)
		r.get(toServer)
		r.shown()
		r.put(bootData, 1)
		r.Lock()
		defer r.Unlock()
		if _, err := r.Save(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSnapshotsThatAreRefused(t *testing.T) {
	r := start(t)
	savedtest.Refused(t, r.Function, r.Device)
}
