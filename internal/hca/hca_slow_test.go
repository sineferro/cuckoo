// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"slices"
	"testing"
	"time"

	"github.com/sineferro/libhootl/testing/await"

	"github.com/sineferro/cuckoo/internal/steering"
)

// slow is a cable whose other end takes its time for each frame.
type slow struct {
	*cable
	l    *lab
	each time.Duration
}

func (s slow) Send(frame []byte) {
	s.l.clock.Advance(s.each)
	s.cable.Send(frame)
}

func (l *lab) slows(each time.Duration) {
	l.nic.mu.Lock()
	defer l.nic.mu.Unlock()
	l.nic.Wire = slow{l.cable, l, each}
}

// QEMU gives up a card that takes 5 seconds to stand still. What is not sent by then is sent later, and nothing is lost.
func TestStopOnASlowCable(t *testing.T) {
	const requests, each = 24, stopIn / 8
	for name, goesOn := range map[string]func(d *driver) *driver{
		"the machine goes on":    func(d *driver) *driver { return d },
		"it is loaded elsewhere": func(d *driver) *driver { return d.moves(newLab(d.t)) },
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			d := l.driver(t, 0).open()
			w := d.sender()
			l.slows(each)
			l.cable.setBusy(true) // so that all is left to the stop
			for i := range requests {
				d.submit(w, d.request(frame(1, 2, 60+i)))
			}
			began := l.clock.Now()
			d.f.Quiesce()
			if took := l.clock.Now().Sub(began); took < stopIn || took > stopIn+each {
				t.Errorf("it took %v", took)
			}
			var got []int
			for range len(l.cable.out) {
				got = append(got, len(<-l.cable.out))
			}
			if len(got) == 0 || len(got) == requests {
				t.Fatalf("%d of %d frames were sent before", len(got), requests)
			}
			l.cable.setBusy(false)
			d = goesOn(d)
			d.f.Resume()
			for len(got) < requests {
				got = append(got, len(await.Within(t, d.lab.cable.out, "what was left")))
			}
			for i, size := range got {
				if size != 60+i {
					t.Fatalf("frames of %d bytes, not each once and in order", got)
				}
			}
		})
	}
}

// Whoever has the adapter first may take all the time that there is.
func TestStopWaitsForItsTurn(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	l.cable.setBusy(true) // so that all is left to the stop
	d.submit(w, d.request(frame(1, 2, 60)))
	l.round()
	stopped := make(chan struct{})
	d.look(func(*state) {
		select {
		case <-l.asked: // before
		default:
		}
		go func() {
			d.f.Quiesce()
			close(stopped)
		}()
		await.Within(t, l.asked, "the stop")
		l.clock.Advance(stopIn)
	})
	await.Within(t, stopped, "its end")
	if n := len(l.cable.out); n != 0 {
		t.Errorf("%d frames were sent after the time was up", n)
	}
}

// One request can ask for so many pieces that it alone would hold everybody up.
func TestARequestOnASlowCable(t *testing.T) {
	const headers, pieces, each = 54, 200, requestIn / 50
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	l.slows(each)
	head := packet("10.0.0.1:1", "10.0.0.2:2", steering.TCP, nil)[:headers]
	r := d.request(make([]byte, pieces))
	r = append(r, make([]byte, 64)...)
	at := headerEnd(headers)
	copy(r[at:], r[32:48])
	copy(r[30:], head)
	r[3], r[7] = opSegment, byte((at+16)/16)
	be.PutUint16(r[22:], 1)
	be.PutUint16(r[28:], headers)
	began := l.clock.Now()
	d.submit(w, r)
	d.submit(w, d.request(frame(1, 2, 99)))
	d.settle()
	if took := l.clock.Now().Sub(began); took < requestIn || took > requestIn+2*each {
		t.Errorf("it took %v", took)
	}
	var sent []int
	for !slices.Contains(sent, 99) { // the worker sends the last one, where the stop had no time for it
		sent = append(sent, len(<-l.cable.out))
	}
	d.settle()
	lost := peek(d, func(*state) uint64 { return l.nic.unsent() })
	if len(sent) < 2 || len(sent)-1+int(lost) != pieces {
		t.Errorf("frames of %d bytes were sent, and %d were lost", sent, lost)
	}
	if a, b := d.completion(0), d.completion(1); a[63] != completeSend<<4 || b[63] != completeSend<<4 {
		t.Errorf("completions %x and %x", a, b)
	}
}
