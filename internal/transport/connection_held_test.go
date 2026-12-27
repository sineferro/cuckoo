// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"slices"
	"testing"
	"time"
)

// Whatever packets the link does not take at first, all goes on in order, and nothing is there twice.
func TestHeld(t *testing.T) {
	a, b := couple(usual)
	everything(a, b)
	for _, s := range []*side{a, b} {
		tries := 0
		s.fits = func(int) bool { tries++; return tries%3 == 0 }
	}
	run(t, a, b)
	checkEverything(t, a, b)
	if want := [Events]int{SawWrite: 2, SawRead: 2, SawAtomic: 3}; b.counts != want || a.counts != [Events]int{} {
		t.Errorf("counted %v and %v", b.counts, a.counts)
	}
}

// The time for an answer runs from when a packet is sent, and not while the connection cannot send: neither from what was sent
// before, nor from an answer to that.
func TestTimeWhileHeld(t *testing.T) {
	const packets = 40
	a, b := couple(usual)
	a.requests = []Request{{Operation: Write, Size: packets * 256, Address: place, Key: theKey, Segments: at(from, packets*256)}}
	left := 5
	a.fits = func(int) bool { left--; return left >= 0 }
	pass := func(by time.Duration) {
		t.Helper()
		*a.now += uint64(by)
		if a.c.Wake() != 0 || a.c.Expire(a) {
			t.Fatal("time runs while it cannot send")
		}
	}
	a.c.Transmit(a, 1)
	if a.c.Wake() == 0 {
		t.Fatal("no time runs for what is sent")
	}
	if !a.c.Transmit(a, packets) || a.sent != 5 {
		t.Fatalf("%d packets are sent", a.sent)
	}
	pass(time.Second)
	b.hear()
	b.c.Respond(b, 1)
	a.hear()
	if got := after(a.c.Acked, 0xfffffd); got != 5 {
		t.Fatalf("%d are acknowledged", got)
	}
	pass(time.Second)
	left = 2
	if !a.c.Transmit(a, packets) || a.sent != 7 { // while no time runs from before
		t.Fatalf("%d packets are sent", a.sent)
	}
	pass(time.Second)
	left = packets
	a.c.Transmit(a, packets)
	if want := *a.now + 2*4096<<usual.Timeout; a.c.Wake() != want || a.sent != packets {
		t.Errorf("after %d packets the time is up at %d, not %d", a.sent, a.c.Wake(), want)
	}
	run(t, a, b)
	if !slices.Equal(a.done, []outcome{{0, Fine}}) || a.sent != packets || a.counts != [Events]int{} {
		t.Errorf("%v after %d packets, counted %v", a.done, a.sent, a.counts)
	}
}

// What is owed to the other side stays owed, a refusal of the dead too.
func TestAnswersHeld(t *testing.T) {
	for name, c := range map[string]struct {
		h    Header
		want byte
	}{
		"an acknowledgement": {Header{Opcode: writeOnly, PSN: 0xfffffe, Key: theKey}, acked},
		"a refusal":          {Header{Opcode: writeOnly, PSN: 0xfffffe, Key: theKey + 1, Size: 4}, nakAccess},
	} {
		t.Run(name, func(t *testing.T) {
			a, b := couple(usual)
			fits := false
			b.fits = func(int) bool { return fits }
			b.c.Handle(b, &c.h, make([]byte, c.h.Size))
			if !b.c.Respond(b, 1) || b.sent != 0 {
				t.Fatalf("%d packets, and nothing is left to send", b.sent)
			}
			fits = true
			if b.c.Respond(b, 1) || len(a.link) != 1 {
				t.Fatalf("%d packets, and more to send", len(a.link))
			}
			if h, _, _ := Parse(a.link[0]); h.Syndrome != c.want {
				t.Errorf("syndrome %#x", h.Syndrome)
			}
		})
	}
}
