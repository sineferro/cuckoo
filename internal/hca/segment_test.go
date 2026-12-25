// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"testing"
	"time"
)

func TestSegment(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0)
	for at, want := range map[uint64]uint32{
		0: 99<<16 | 28, 4: 5<<16 | 1000, queueLow: uint32(d.queue) | 0x56, initializing: canRestart, healthHardware: 0x218,
		healthSeverity: 0, timerLow: 0,
	} {
		if got := d.word(at); got != want {
			t.Errorf("%#x: %#x, not %#x", at, got, want)
		}
	}
	l.now.Store(int64(5 * time.Second))
	if got := d.word(healthCounter); got != 50 {
		t.Errorf("health counter %d", got)
	}
	if high, low := d.word(timerHigh), d.word(timerLow); uint64(high)<<32|uint64(low) != 5e9 {
		t.Errorf("timer %d %d", high, low)
	}
	var odd [3]byte
	d.f.Read(1, odd[:])
	if odd != [3]byte{99, 0, 28} {
		t.Errorf("three bytes at an odd place: %v", odd)
	}
}

// Whoever rings twice before he is heard is heard for both.
func TestDoorbellsRungTwice(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	d.put(firstUserPage+0x20, 0, d.cq)
	d.submit(w, d.request(frame(1, 2, 60)))
	d.settle() // an event that nobody was told of
	if n := len(d.m.interrupts); n != 0 {
		t.Fatalf("%d interrupts that nobody wished for", n)
	}
	l.nic.mu.Lock()
	d.post(0, message(0x102, 16), 16)
	d.post(1, message(0x102, 16), 16)
	d.put(firstUserPage+0x40, d.eq<<24) // with a wish for an interrupt, and then without
	d.put(firstUserPage+0x48, d.eq<<24)
	l.nic.mu.Unlock()
	d.settle()
	if a, b := d.m.get(d.queue+63, 1)[0], d.m.get(d.queue+entrySize+63, 1)[0]; a != 0 || b != 0 {
		t.Errorf("the ends of two commands: %#x and %#x", a, b)
	}
	if n := len(d.m.interrupts); n != 1 {
		t.Errorf("%d interrupts", n)
	}
}
