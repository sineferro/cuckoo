// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"slices"
	"testing"
)

// The answer to a READ of nothing is lost. No key was needed for the first one, and none is for the next.
func TestRepeatedReadOfNothing(t *testing.T) {
	a, b := couple(usual)
	b.lose = func(n int, _ *Header) bool { return n == 1 }
	a.requests = []Request{{Operation: Read}}
	run(t, a, b)
	if !slices.Equal(a.done, []outcome{{0, Fine}}) {
		t.Errorf("ended: %v", a.done)
	}
}

// What a new READ may not do, one that says that it is an old one may not either.
func TestRepeatedReadIsHeldToTheRules(t *testing.T) {
	for name, c := range map[string]struct {
		rights [3]bool
		key    uint32
		size   uint32
		served int
	}{
		"allowed":      {usual.Rights, theKey, 8, 1},
		"not allowed":  {[3]bool{MayWrite: true, MaySwap: true}, theKey, 8, 0},
		"a wrong key":  {usual.Rights, theKey + 1, 8, 0},
		"past the end": {usual.Rights, theKey, 1<<18 + 1, 0},
		"too long":     {usual.Rights, theKey, MaxMessage + 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			_, b := couple(usual)
			b.c.Rights = c.rights
			if c.size > MaxMessage {
				b.limit = 1 << 40
			}
			b.c.Handle(b, &Header{Opcode: readRequest, PSN: 0xfffffd, Key: c.key, Size: c.size}, nil)
			if len(b.c.Answers) != c.served || b.c.Dead {
				t.Errorf("%d answers, dead %v", len(b.c.Answers), b.c.Dead)
			}
		})
	}
}

// The answer to an atomic is lost while those to a READ behind it are being sent. One more try has to do for both.
func TestRepeatedAtomicBeforeARead(t *testing.T) {
	settings := usual
	settings.Retries = 1
	a, b := couple(settings)
	b.lose = func(n int, _ *Header) bool { return n == 1 }
	const size = 32 * 256
	a.requests = []Request{
		{Operation: FetchAdd, Size: 8, Address: cell, Key: theKey, Swap: 1, Segments: at(cell, 8)},
		{Operation: Read, Size: size, Address: place, Key: theKey, Segments: at(back, size), Cookie: 1},
	}
	run(t, a, b)
	if !slices.Equal(a.done, []outcome{{0, Fine}, {1, Fine}}) || b.memory[cell] != 1 {
		t.Errorf("ended: %v, and the sum is %d", a.done, b.memory[cell])
	}
}
