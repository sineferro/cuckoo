// SPDX-License-Identifier: Apache-2.0

package rshim

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestNext(t *testing.T) {
	r := start(t)
	type answer struct {
		Order
		is bool
	}
	ask := func(after uint64) (<-chan answer, chan time.Time) {
		got := make(chan answer, 1)
		go func() {
			o, is := r.Next(t.Context(), after, time.Minute)
			got <- answer{o, is}
		}()
		return got, <-r.alarms
	}
	got, _ := ask(7) // which is of an earlier start: the asker hears of the new one, and of no order
	if a := <-got; !a.is || a.Order != (Order{}) {
		t.Errorf("%+v", a)
	}
	got, alarm := ask(0)
	alarm <- time.Time{}
	if a := <-got; a.is {
		t.Errorf("before the first: %+v", a)
	}
	got, _ = ask(0)
	r.resets()
	if a := <-got; !a.is || a.Order != (Order{1, Reset, ""}) {
		t.Errorf("%+v", a)
	}
	got, _ = ask(9)
	if a := <-got; !a.is || a.Number != 1 {
		t.Errorf("%+v", a)
	}
	got, alarm = ask(1)
	alarm <- time.Time{}
	if a := <-got; a.is {
		t.Errorf("%+v", a)
	}
}

// Nobody waits on for an asker that has gone.
func TestNextOfAnAskerThatGoes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		ctx, goes := context.WithCancel(t.Context())
		ended := make(chan bool)
		go func() {
			_, is := r.Next(ctx, 0, time.Minute)
			ended <- is
		}()
		synctest.Wait()
		goes()
		if <-ended {
			t.Error("there is an order")
		}
		r.Close()
	})
}

// Each start of the program has numbers of its own.
func TestNumbersBeginWhereTheyAreTold(t *testing.T) {
	r := start(t)
	r.First = 1000
	d := New(r.Config)
	t.Cleanup(d.Close)
	if n, held := d.Last(); n != 1000 || held {
		t.Error(n, held)
	}
	d.Write(0, resetControl, le.AppendUint64(nil, resetKey))
	if n, _ := d.Last(); n != 1001 {
		t.Error(n)
	}
}

// The computer is held from a reset for a stream until it starts, whatever becomes of the stream.
func TestHeld(t *testing.T) {
	r := start(t)
	is := func(when string, want bool) {
		t.Helper()
		if _, held := r.Last(); held != want {
			t.Errorf("%s: %t", when, held)
		}
	}
	is("new", false)
	r.resets()
	is("reset", false)
	r.open()
	is("in a push", true)
	pushing := r.save()
	r.words(bootData, stream())
	r.shut(nil)
	is("before the last word", true)
	r.rings()
	is("to be started", true) // so that an asker which has just begun does not start it from its disk
	waiting := r.save()
	r.takesPart(3)
	is("in the midst of that", true)
	part := r.save()
	r.takes(3)
	is("started", false)
	taken := r.save()
	r.fails()
	is("refused", true)
	refused := r.save()
	r.resets()
	is("reset again", false)

	for name, c := range map[string]struct {
		state       []byte
		held, tells bool // that a stream was lost
	}{
		"a push": {pushing, true, true}, "a start": {waiting, true, true}, "a start on its way": {part, true, true},
		"a start that was taken": {taken, false, false}, "a refused stream": {refused, true, false},
	} {
		r = start(t)
		r.must(r.Restore(c.state))
		if is("a snapshot of "+name, c.held); (r.last() == Order{1, Hold, ""}) != c.held || r.Status().Pushing {
			t.Errorf("a snapshot of %s: %+v", name, r.last())
		}
		if why := r.Status().Refused; strings.Contains(why, "snapshot") != c.tells || !c.tells && why != "" {
			t.Errorf("a snapshot of %s: %q", name, why)
		}
	}

	r = start(t)
	r.boots()
	b := r.save()
	r.changes()
	r.must(r.Restore(b))
	r.wants(Hold, 3)
}

// The computer is held for the card to be another, until that is done or the time is up. Whatever else happens to it ends that.
func TestLetGo(t *testing.T) {
	held := func(r *rig, want bool) {
		r.t.Helper()
		if _, held := r.Last(); held != want {
			r.t.Errorf("held %t", held)
		}
	}
	for name, c := range map[string]struct {
		does   func(r *rig, time chan time.Time)
		order  string
		number uint64
	}{
		"nothing yet":   {func(r *rig, _ chan time.Time) { r.LetGo() }, Hold, 1},
		"done":          {func(r *rig, _ chan time.Time) { r.GoOn(); r.GoOn() }, Reset, 2},
		"a power cycle": {func(r *rig, _ chan time.Time) { r.PowerCycle() }, Reset, 2},
		"a reset":       {func(r *rig, _ chan time.Time) { r.resets() }, Reset, 2},
		"a push":        {func(r *rig, _ chan time.Time) { r.open(); r.GoOn() }, Hold, 2},
		"a snapshot": {func(r *rig, _ chan time.Time) {
			o := start(r.t)
			o.open()
			r.must(r.Restore(o.save()))
			r.GoOn()
		}, Hold, 2},
		"one of before":         {func(r *rig, _ chan time.Time) { r.must(r.Restore(start(r.t).save())) }, Reset, 2},
		"one of this very time": {func(r *rig, _ chan time.Time) { r.must(r.Restore(r.save())) }, Reset, 2},
		"the end of the time": {func(r *rig, over chan time.Time) {
			changed := r.next()
			over <- time.Time{}
			<-changed
			r.LetGo()
		}, Reset, 2},
		"another try after that": {func(r *rig, over chan time.Time) {
			changed := r.next()
			over <- time.Time{}
			<-changed
			r.GoOn()
			r.LetGo()
		}, Hold, 3},
	} {
		t.Run(name, func(t *testing.T) {
			r := start(t)
			r.LetGo()
			r.wants(Hold, 1)
			if held(r, true); !r.Goes() || r.Status().Pushing {
				t.Error("it is held for something else")
			}
			c.does(r, <-r.alarms)
			r.wants(c.order, c.number)
			if held(r, c.order == Hold); r.Goes() != (name == "nothing yet" || name == "another try after that") {
				t.Errorf("held for that: %t", r.Goes())
			}
		})
	}
}

// The time of one that is over ends at the moment of another order, which stands.
func TestLetGoAtTheEndOfItsTime(t *testing.T) {
	r := start(t)
	r.LetGo()
	another := r.next()
	r.open()
	r.keeps(another)
	r.wants(Hold, 2)
	if r.stays {
		t.Error("the computer is taken for one that did not let go")
	}
}

// Who waits already is not told to, and the hold for a push does not end by the card's being another.
func TestLetGoOfAComputerThatWaits(t *testing.T) {
	for name, c := range map[string]struct {
		before func(*rig)
		order  string
		number uint64
	}{
		"for a push":  {(*rig).open, Hold, 1},
		"for another": {(*rig).fails, Hold, 1},
		"for files":   {(*rig).boots, Boot, 2},
	} {
		r := start(t)
		c.before(r)
		r.LetGo()
		if r.Goes() {
			t.Error(name)
		}
		r.GoOn()
		r.wants(c.order, c.number)
		if _, held := r.Last(); !held {
			t.Errorf("%s: it is not held", name)
		}
	}
	r := newRig(t)
	r.Close()
	if r.LetGo(); r.last().Number != 0 {
		t.Error("there is an order after the end")
	}
}

// Pushes, power cycles, snapshots and the card's being another at once leave a computer that is held for a push or not at all.
func TestLetGoAmongOthers(t *testing.T) {
	r := start(t)
	saved := r.save()
	var all sync.WaitGroup
	for _, does := range []func(){
		r.LetGo, r.GoOn, r.PowerCycle, r.boots, func() { _ = r.Restore(saved) },
		func() { r.Goes(); r.Last() }, func() { r.Detach(); r.Attach(nil) },
		func() {
			select {
			case over := <-r.alarms:
				select {
				case over <- time.Time{}:
				default:
				}
			default:
			}
		},
	} {
		all.Go(func() {
			for range 200 {
				does()
			}
		})
	}
	ended := make(chan struct{})
	go func() { all.Wait(); close(ended) }()
	for on := true; on; { // whoever asks for an alarm waits for room
		select {
		case <-r.alarms:
		case <-ended:
			on = false
		}
	}
	r.GoOn()
	if o := r.last(); r.Goes() {
		t.Errorf("%+v is for ever", o)
	}
}
