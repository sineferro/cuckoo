// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"slices"
	"testing"
	"time"
)

// A fault that is for a number of things is over after them, and Faults tells what is left of it.
func TestFaultsAreUsedUp(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	left := func(want Faults) {
		t.Helper()
		if got := l.nic.Faults(); got != want {
			t.Errorf("%+v is left, not %+v", got, want)
		}
	}

	l.nic.LoseCommands(2)
	for i, lost := range []byte{1, 1, 0} {
		d.post(i, message(0x102, 16), 16)
		d.settle()
		if got := d.m.get(d.queue+uint64(i)*entrySize+63, 1)[0]; got != lost {
			t.Errorf("command %d: %d, not %d", i, got, lost)
		}
		left(Faults{LoseCommands: max(1-i, 0)})
	}

	var kinds []byte
	senders := []*work{d.sender(), d.sender(), d.sender()} // each ends with its error
	l.nic.FailSends(2)
	for i, w := range senders {
		d.submit(w, d.request(frame(1, 2, 60)))
		d.settle()
		kinds = append(kinds, d.completion(i)[63]>>4)
		left(Faults{FailSends: max(1-i, 0)})
	}
	if want := []byte{failedSend, failedSend, completeSend}; !slices.Equal(kinds, want) || len(l.cable.out) != 1 {
		t.Fatalf("completions %d, not %d, and %d frames", kinds, want, len(l.cable.out))
	}
	<-l.cable.out

	l.nic.LoseFrames(1, 2)
	for i, want := range []Faults{{LoseFrames: 2}, {LoseFrames: 1}, {}, {}} {
		d.submit(senders[2], d.request(frame(1, 2, 61+i)))
		d.settle()
		left(want)
	}
	if len(l.cable.out) != 2 {
		t.Fatalf("%d frames have left, not 2", len(l.cable.out))
	}
	if first, last := len(<-l.cable.out), len(<-l.cable.out); first != 61 || last != 64 {
		t.Errorf("frames of %d and %d bytes have left", first, last)
	}
}

func TestLateFrames(t *testing.T) {
	const us = uint64(time.Microsecond)
	for name, start := range map[string]func(l *lab) (*driver, *cable, func(size int)){
		"Ethernet": func(l *lab) (*driver, *cable, func(int)) {
			d := l.driver(t, 0).open().speak()
			q := d.pair(kindDatagram)
			q.open(0, peerIP, peerMAC)
			return d, l.cable, func(size int) {
				q.ask(opSend, 0, onEthernet(1, 1, peerIP, peerMAC), d.segment(d.m.page(), size))
			}
		},
		"InfiniBand": func(l *lab) (*driver, *cable, func(int)) {
			d := l.infiniband(t).active()
			q := d.pair(kindDatagram).over(0)
			return d, l.fabric, func(size int) {
				q.ask(opSend, 0, onFabric(1, 5, peerLID, nil), d.segment(d.m.page(), size))
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			d, cable, send := start(l)
			n := l.nic
			expire := func(at uint64) int {
				n.mu.Lock()
				defer n.mu.Unlock()
				l.pass(at)
				n.expire()
				return len(cable.out)
			}
			work := func() {
				n.mu.Lock()
				defer n.mu.Unlock()
				for d.f.work(true) {
				}
			}
			if n.DelayFrames(-1) == nil || n.DelayFrames(time.Second+1) == nil || n.DelayFrames(100*time.Microsecond) != nil {
				t.Error("what a delay can be")
			}
			began := n.timer()
			send(100)
			work()
			if got := expire(began + 99*us); got != 0 {
				t.Errorf("%d frames are early", got)
			}
			if n.next == 0 || n.next > n.timer()+100*us {
				t.Errorf("the alarm is at %d", n.next)
			}
			if n.DelayFrames(0) != nil {
				t.Error("no delay")
			}
			send(200)
			work()
			if len(cable.out) != 0 {
				t.Error("one overtakes another")
			}
			d.f.Quiesce()
			saved, err := d.f.Save()
			if got := expire(n.timer() + 1000*us); err != nil || got != 0 {
				t.Errorf("%v, and %d frames leave a machine that is still", err, got)
			}
			d.f.Resume()
			if got := expire(n.timer()); got != 2 {
				t.Fatalf("%d frames, not 2", got)
			}
			if first, second := <-cable.out, <-cable.out; len(first) >= len(second) {
				t.Error("not in order")
			}
			send(300)
			work()
			if len(cable.out) != 1 {
				t.Error("still late")
			}

			other := newLab(t)
			e := other.driver(t, 0)
			e.f.Quiesce()
			if err := e.f.Load(saved); err != nil {
				t.Fatal(err)
			}
			if got := len(other.nic.port.Late); got != 2 {
				t.Errorf("%d were saved", got)
			}
			e.f.Detach()
			if got := len(other.nic.port.Late); got != 0 {
				t.Errorf("%d stay when the power goes", got)
			}
		})
	}
}

func TestHang(t *testing.T) {
	l := newLab(t)
	d, vf := l.driver(t, 0).open(), l.driver(t, 1)
	l.now.Store(int64(time.Second))
	l.nic.Hang()
	l.now.Store(int64(time.Minute))
	for _, f := range []*driver{d, vf} {
		if f.word(healthCounter) != 10 || f.word(healthSyndrome)>>16 != 1 || f.word(healthSeverity)>>31 != 1 {
			t.Error("firmware that hangs shows nothing of it")
		}
		f.post(0, message(0x102, 16), 16)
		f.settle()
		if owner := f.m.get(f.queue+63, 1)[0]; owner != 1 {
			t.Error("it answers all the same")
		}
	}
	d.put(queueLow, uint32(d.queue)|interfaceRestart<<interfaceShift)
	d.settle()
	if got := d.word(queueLow) >> interfaceShift & interfaceMask; got != interfaceDisabled {
		t.Errorf("after the restart the interface is %d", got)
	}
	if d.word(healthCounter) != 600 || d.word(healthSeverity) != 0 {
		t.Error("still not well")
	}
	d.start()
	if got := d.word(queueLow) >> interfaceShift & interfaceMask; got != 0 {
		t.Errorf("with a queue it is %d", got)
	}
	if peek(d, func(s *state) int { return len(s.EQs) }) != 0 {
		t.Error("queues outlive the firmware")
	}
}

func TestFaults(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	l.nic.LoseCommands(1)
	d.post(0, message(0x102, 16), 16)
	d.settle()
	if d.m.get(d.queue+63, 1)[0] != 1 {
		t.Error("a command that was lost has ended")
	}
	d.must(message(0x102, 16))
	l.nic.FailSends(1)
	w := d.sender()
	d.submit(w, d.request(frame(1, 2, 60)))
	d.settle()
	if e := d.completion(0); e[63] != failedSend<<4 || len(l.cable.out) != 0 {
		t.Errorf("completion %x", e)
	}
}

// Who gives the cable away keeps nothing of what was broken there, and frames that were on their way are lost with it.
func TestGiveCable(t *testing.T) {
	from, to := newLab(t), newLab(t)
	d := from.driver(t, 0).open()
	if err := from.nic.DelayFrames(time.Second); err != nil {
		t.Fatal(err)
	}
	d.submit(d.sender(), d.request(frame(1, 2, 60)))
	d.settle()
	from.nic.LoseFrames(1, 2)
	from.nic.BreakPort(true)
	want := from.nic.Faults()
	from.nic.GiveCable(to.nic)
	if got, left := to.nic.Faults(), from.nic.Faults(); got != want || left != (Faults{}) {
		t.Errorf("given %+v, and left %+v", got, left)
	}
	from.pass(uint64(time.Hour))
	from.round()
	if len(from.cable.out) != 0 {
		t.Error("a frame has left by a cable that was given away")
	}
}
