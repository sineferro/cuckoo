// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"testing"
	"time"
)

func TestNotMaster(t *testing.T) {
	l, d, out := joined(t)
	before := len(l.cable.out)
	d[0].f.Master(false)
	d[0].put(firstUserPage+0x40, d[0].eq<<24)
	d[0].put(firstUserPage+0x20, 0, d[0].cq)
	d[0].submit(out[0], d[0].request(frame(cardMAC+1, cardMAC, 77)))
	d[0].submit(out[0], d[0].request(frame(9, cardMAC, 78)))
	memory := bytes.Clone(d[0].m.memory)
	d[1].submit(out[1], d[1].request(frame(cardMAC, cardMAC+1, 79)))
	for i := range d {
		d[i].settle()
	}
	l.nic.BreakPort(true)
	l.nic.BreakPort(false)
	if !bytes.Equal(d[0].m.memory, memory) || len(d[0].m.interrupts) != 0 || len(l.cable.out) != before {
		t.Error("it was at work")
	}
	if got := d[0].dropped(); got != 1 {
		t.Errorf("%d frames for it were lost", got)
	}
	d[0].f.Quiesce()
	b, err := d[0].f.Save()
	if err != nil {
		t.Fatal(err)
	}
	if err := d[0].f.Load(b); err != nil {
		t.Fatal(err)
	}
	d[0].f.Resume()
	for range 3 {
		l.ticks <- time.Time{} // after which only a wake has it work
	}
	d[0].f.Master(true)
	<-d[0].m.interrupts
	d[0].settle()
	if c := d[1].completion(1); be.Uint32(c[44:]) != 77 {
		t.Errorf("function 1 has got %x", c)
	}
	if f := <-l.cable.out; len(f) != 78 {
		t.Errorf("sent %x", f)
	}
}

// halting stops being the bus's master when a request is read, as a machine may at any time.
type halting struct {
	*machine
	f  *Function
	at uint64
}

func (h halting) ReadMemory(address uint64, p []byte) error {
	if address == h.at {
		h.f.Master(false)
	}
	return h.machine.ReadMemory(address, p)
}

func TestNotMasterAmidWork(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	d.f.Attach(halting{d.m, d.f, w.ring})
	l.nic.mu.Lock()
	for size := range 3 {
		d.submit(w, d.request(frame(1, 2, 60+size)))
	}
	l.nic.mu.Unlock()
	d.settle()
	if n := len(l.cable.out); n != 1 {
		t.Errorf("%d frames were sent, not the one that was under way", n)
	}
	d.f.Master(true)
	d.settle()
	if n := len(l.cable.out); n != 3 {
		t.Errorf("then %d", n)
	}
}
