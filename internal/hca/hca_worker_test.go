// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// The worker goes on by itself when the time has come that a pair waits for.
func TestTimeIsUp(t *testing.T) {
	for name, comes := range map[string]func(l *lab, a alarm){
		"by the alarm": func(_ *lab, a alarm) { a.ring <- time.Time{} },
		"by a tick":    func(l *lab, _ alarm) { l.ticks <- time.Time{} },
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			d := l.driver(t, 0).open().speak()
			q := d.pair(kindReliable)
			q.open(5, peerIP, peerMAC)
			q.ask(opSend, 0, d.segment(d.m.page(), 4))
			first := <-l.cable.out
			a := <-l.alarms
			if a.after != 2*4096<<14 {
				t.Errorf("the alarm is to come after %v", a.after)
			}
			l.pass(l.nic.timer() + uint64(a.after))
			comes(l, a)
			if again := <-l.cable.out; !bytes.Equal(again, first) {
				t.Errorf("sent %x\nand then %x", first, again)
			}
		})
	}
}

// Of many that something happens to at once the lowest number is first, each time.
func TestOrderRepeats(t *testing.T) {
	const many = 16
	d := newLab(t).driver(t, 0).open().speak()
	for range many {
		d.pair(kindReliable).open(5, peerIP, peerMAC)
	}
	d.look(func(s *state) {
		for i := range uint32(many) {
			s.EQs[20+i] = &eventQueue{Events: [4]uint64{1 << eventLimit}}
		}
		if got := d.f.listeners(eventLimit); len(got) != many || !slices.IsSorted(got) {
			t.Error("an event goes to the queues", got)
		}
	})
	due := func(when string) {
		t.Helper()
		var got []uint32
		for _, q := range d.f.due {
			got, q.due = append(got, q.Number), false
		}
		if d.f.due = nil; len(got) != many || !slices.IsSorted(got) {
			t.Errorf("after %s the pairs have their turn in the order %d", when, got)
		}
	}
	d.f.Quiesce()
	d.look(func(s *state) {
		for _, q := range s.Pairs {
			q.State, q.due = pairFailed, false // which each tick looks at
		}
		d.f.due = nil
		d.f.expire()
		due("a tick")
	})
	d.f.nic.mu.Lock()
	d.f.resume()
	due("a stop")
	d.f.nic.mu.Unlock()
}

// What wakes the worker is a frame like the others.
func TestFramesThatWake(t *testing.T) {
	l := newLab(t)
	l.driver(t, 0)
	const frames = 32
	for range frames {
		l.cable.in <- frame(cardMAC, 1, 60)
		l.round()
	}
	l.nic.mu.Lock()
	defer l.nic.mu.Unlock()
	if got := l.nic.functions[0].state.Vport.Dropped; got != frames { // for want of a table
		t.Errorf("%d of %d frames", got, frames)
	}
}

func TestStillFunctions(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	d.f.Quiesce()
	l.round()
	d.submit(w, d.request(frame(1, 2, 60)))
	l.cable.in <- frame(cardMAC, 1, 60)
	l.round()
	if sent, waiting := len(l.cable.out), len(l.cable.in); sent != 0 || waiting != 1 {
		t.Errorf("a function that is still has sent %d frames, and left %d on the wire", sent, waiting)
	}
	d.f.Resume()
	<-l.cable.out
}

// endless posts faster than the card sends: whenever the card looks there is more than it does in a turn, up to a limit.
type endless struct {
	*machine
	record uint64
	posted uint32
	looks  atomic.Int32
	begun  chan struct{}
}

const manyLooks = 1 << 16

func (e *endless) ReadMemory(address uint64, p []byte) error {
	if address != e.record {
		return e.machine.ReadMemory(address, p)
	}
	switch looks := e.looks.Add(1); {
	case looks == 3:
		close(e.begun)
		fallthrough
	case looks < manyLooks:
		e.posted += batch
	}
	be.PutUint32(p, e.posted)
	return nil
}

// flood has a function send without an end. What it sends are requests to do nothing.
func (d *driver) flood() *endless {
	d.t.Helper()
	const logSize = 7
	in, w := d.workCommand(0x904, logBlock)
	in[workContext+48+35] = logSize
	w.number = d.must(be.AppendUint64(in, d.m.page()))
	in = with(message(0x905, pageList), 8, w.number)
	in[workContext+1] = stateReady << 4
	d.must(in)
	e := &endless{machine: d.m, record: w.bell + sendIndex, posted: 1, begun: make(chan struct{})}
	d.f.Attach(e)
	d.put(firstUserPage+0x800, 0, w.number<<8)
	<-e.begun
	return e
}

// Whatever one function's driver asks for, time goes on, and the others have their turn.
func TestBesideAFlood(t *testing.T) {
	for name, happens := range map[string]func(l *lab, q *testPair){
		"a tick": func(l *lab, _ *testPair) { l.round() },
		"an alarm": func(l *lab, q *testPair) {
			q.ask(opSend, 0, q.d.segment(q.d.m.page(), 4))
			<-l.cable.out
			a := <-l.alarms
			l.pass(l.nic.timer() + uint64(a.after))
			a.ring <- time.Time{}
			<-l.cable.out
		},
		"the end": func(l *lab, _ *testPair) { l.close() },
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			d, other := l.driver(t, 0).open(), l.driver(t, 1).open().speak()
			q := other.pair(kindReliable)
			q.open(5, peerIP, peerMAC)
			e := d.flood()
			happens(l, q)
			if e.looks.Load() >= manyLooks {
				t.Error("only when the flood was over")
			}
		})
	}
}

func TestCloseWaits(t *testing.T) {
	for range 64 { // since the worker may be quicker
		l := newLab(t)
		l.nic.wake()
		l.close()
		select {
		case <-l.nic.done:
		default:
			t.Fatal("the worker is not waited for")
		}
	}
}

// Who has filled the cable is behind the others when there is room again.
func TestFunctionsShareTheCable(t *testing.T) {
	l := newLab(t)
	drivers := []*driver{l.driver(t, 0).open(), l.driver(t, 1).open()}
	senders := []*work{drivers[0].sender(), drivers[1].sender()}
	l.cable.single = true
	l.nic.mu.Lock() // so that both are there from the start
	for i, d := range drivers {
		for range 3 {
			d.submit(senders[i], d.request(frame(1, uint64(i), 60)))
		}
	}
	l.nic.mu.Unlock()
	last := byte(1)
	for i := range 6 {
		from := (<-l.cable.out)[11]
		if from == last {
			t.Errorf("frame %d is of function %d again", i, from)
		}
		last = from
		l.nic.mu.Lock() // when the turn is over
		l.cable.setBusy(false)
		l.nic.mu.Unlock()
		l.cable.ready <- struct{}{}
	}
}
