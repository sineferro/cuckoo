// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"slices"
	"testing"
	"time"
)

type outcome struct {
	cookie uint64
	status Status
}

type taken struct {
	outcome
	Arrival
}

// side is an adapter with one connection, whose memory has one key and starts at 0.
type side struct {
	c        Connection
	other    *side
	memory   []byte
	limit    uint64 // of what the other side may touch
	requests []Request
	buffers  []Receive
	done     []outcome
	received []taken
	revoked  []uint32
	counts   [Events]int
	link     [][]byte
	lose     func(n int, h *Header) bool // n counts what has left
	sent     int
	now      *uint64
	busy     bool
	fits     func(size int) bool // nil if the link takes everything
	asked    int                 // the size of the last that it was asked for and took
}

const theKey = 9

func (s *side) Next() (Request, bool) {
	if len(s.requests) == 0 {
		return Request{}, false
	}
	r := s.requests[0]
	s.requests = s.requests[1:]
	return r, true
}

func (s *side) move(list []Segment, offset uint32, p []byte, write bool) Status {
	for _, x := range list {
		if offset >= x.Size {
			offset -= x.Size
			continue
		}
		n := min(int(x.Size-offset), len(p))
		if x.Key != theKey {
			return LocalProtection
		}
		m := s.memory[x.Address+uint64(offset):][:n]
		if write {
			copy(m, p)
		} else {
			copy(p, m)
		}
		p, offset = p[n:], 0
	}
	return Fine
}

func (s *side) Gather(l []Segment, offset uint32, p []byte) Status {
	return s.move(l, offset, p, false)
}
func (s *side) Scatter(l []Segment, offset uint32, p []byte) Status {
	return s.move(l, offset, p, true)
}
func (s *side) Local(r *Request) Status    { return Status(r.Immediate) }
func (s *side) Done(r *Request, st Status) { s.done = append(s.done, outcome{r.Cookie, st}) }
func (s *side) Now() uint64                { return *s.now }
func (s *side) Busy() bool                 { return s.busy }
func (s *side) Fits(size int) bool {
	s.asked = size
	return s.fits == nil || s.fits(size)
}
func (s *side) Buffer() []byte { return make([]byte, 0, MaxHeaders+MaxMTU) }
func (s *side) Count(e Event)  { s.counts[e]++ }

func (s *side) Take() (Receive, bool) {
	if len(s.buffers) == 0 {
		return Receive{}, false
	}
	r := s.buffers[0]
	s.buffers = s.buffers[1:]
	return r, true
}

func (s *side) Fill(r *Receive, offset uint32, p []byte) Status {
	return s.Scatter(r.Segments, offset, p)
}

func (s *side) Received(r *Receive, a Arrival) {
	s.received = append(s.received, taken{outcome{r.Cookie, a.Status}, a})
}

func (s *side) Remote(_ Right, key uint32, address uint64, size uint32) bool {
	return key == theKey && address+uint64(size) <= s.limit
}

func (s *side) Load(key uint32, address uint64, p []byte) bool {
	return s.Remote(MayRead, key, address, uint32(len(p))) && copy(p, s.memory[address:]) == len(p)
}

func (s *side) Store(key uint32, address uint64, p []byte) bool {
	return s.Remote(MayWrite, key, address, uint32(len(p))) && copy(s.memory[address:], p) == len(p)
}

func (s *side) Swap(key uint32, address uint64, next func(uint64) uint64) (uint64, bool) {
	at := s.memory[address:]
	before := binary.LittleEndian.Uint64(at)
	binary.LittleEndian.PutUint64(at, next(before))
	return before, key == theKey
}

func (s *side) Invalidate(key uint32) bool {
	s.revoked = append(s.revoked, key)
	return key != 0
}

func (s *side) Emit(b []byte) {
	h, _, known := Parse(b)
	if !known {
		panic("a packet that nobody knows")
	}
	if s.asked < len(b) { // a refusal takes the place of an answer that is longer
		panic("a packet that the link was not asked for")
	}
	s.asked = 0
	s.sent++
	if s.lose == nil || !s.lose(s.sent, &h) {
		s.other.link = append(s.other.link, bytes.Clone(b))
	}
}

// couple joins two whose numbers are about to go round.
func couple(settings Settings) (a, b *side) {
	now := uint64(1)
	a, b = &side{now: &now}, &side{now: &now}
	a.other, b.other = b, a
	for i, s := range []*side{a, b} {
		s.c.Settings, s.memory, s.limit = settings, make([]byte, 1<<18), 1<<18
		s.c.Pair, s.c.Remote = uint32(i+1), uint32(2-i)
		s.c.Start(0xfffffe)
		s.c.SetExpected(0xfffffe)
	}
	return a, b
}

var usual = Settings{MTU: 256, Timeout: 14, Retries: 7, NotReady: 7, WaitCode: 1, Reads: 2, Rights: [3]bool{true, true, true}}

// hear takes what has come over the link, and gives the number of packets.
func (s *side) hear() int {
	link := s.link
	s.link = nil
	for _, p := range link {
		h, payload, _ := Parse(p)
		s.c.Handle(s, &h, payload)
	}
	return len(link)
}

// run passes packets and time until nothing is to be done any more.
func run(t *testing.T, a, b *side) {
	t.Helper()
	for range 1 << 16 {
		still := true
		for _, s := range []*side{a, b} {
			heard := s.hear()
			more := s.c.Respond(s, 4)
			more = s.c.Transmit(s, 4) || more
			still = still && !more && heard == 0
		}
		if !still || len(a.link)+len(b.link) > 0 {
			continue
		}
		next := uint64(0)
		for _, s := range []*side{a, b} {
			if w := s.c.Wake(); w != 0 && !s.c.Dead && (next == 0 || w < next) {
				next = w
			}
		}
		if next == 0 {
			return
		}
		*a.now = max(*a.now, next)
		a.c.Expire(a)
		b.c.Expire(b)
	}
	t.Fatal("it never ends")
}

func at(address uint64, size uint32) []Segment {
	head := size / 3
	return []Segment{
		{Key: theKey, Address: address, Size: head}, {Key: theKey, Address: address + uint64(head), Size: size - head},
	}
}

func pattern(size uint32, seed byte) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i*7) ^ byte(i>>8) + seed
	}
	return b
}

const from, place, back, cell = 0, 1 << 16, 2 << 16, 3 << 16

// everything has all operations go from a to b, in one order, with 1300 bytes each.
func everything(a, b *side) {
	const size = 1300
	copy(a.memory[from:], pattern(size, 3))
	b.memory[cell] = 5
	for i := range uint64(3) {
		b.buffers = append(b.buffers, Receive{Segments: at(place+0x4000*(i+1), 2000), Size: 2000, Cookie: 100 + i})
	}
	a.requests = []Request{
		{Operation: Write, Size: size, Address: place, Key: theKey, Segments: at(from, size)},
		{Operation: Read, Size: size, Address: place, Key: theKey, Segments: at(back, size)},
		{Operation: FetchAdd, Size: 8, Address: cell, Key: theKey, Swap: 2, Segments: at(cell, 8)},
		{Operation: CompareSwap, Size: 8, Address: cell, Key: theKey, Compare: 7, Swap: 1000, Segments: at(cell+8, 8)},
		{Operation: CompareSwap, Size: 8, Address: cell, Key: theKey, Compare: 7, Swap: 2000, Segments: at(cell+16, 8)},
		{Operation: Send, Size: size, Segments: at(from, size)},
		{Operation: Local, Fence: true},
		{Operation: SendImmediate, Size: 256, Immediate: 0xbeef, Solicited: true, Segments: at(from, 256)},
		{
			Operation: WriteImmediate, Size: size, Address: place + 0x3000, Key: theKey, Immediate: 0xf00d,
			Segments: at(from, size),
		},
		{Operation: Read, Size: 0, Address: place, Key: theKey},
	}
	for i := range a.requests {
		a.requests[i].Cookie = uint64(i)
	}
}

func checkEverything(t *testing.T, a, b *side) {
	t.Helper()
	const size = 1300
	want := pattern(size, 3)
	var done []outcome
	for i := range uint64(10) {
		done = append(done, outcome{i, Fine})
	}
	if !slices.Equal(a.done, done) {
		t.Errorf("ended: %v", a.done)
	}
	received := []taken{
		{outcome{100, Fine}, Arrival{Operation: Send, Size: size}},
		{outcome{101, Fine}, Arrival{Operation: SendImmediate, Size: 256, Immediate: 0xbeef, Solicited: true}},
		{outcome{102, Fine}, Arrival{Operation: WriteImmediate, Size: size, Immediate: 0xf00d}},
	}
	if !slices.Equal(b.received, received) {
		t.Errorf("received: %+v", b.received)
	}
	for name, got := range map[string][]byte{
		"written": b.memory[place:][:size], "read": a.memory[back:][:size], "sent": b.memory[place+0x4000:][:size],
		"written with a word": b.memory[place+0x3000:][:size],
	} {
		if !bytes.Equal(got, want) {
			t.Errorf("what was %s is not the same", name)
		}
	}
	if before := a.memory[cell:][:24]; before[0] != 5 || before[8] != 7 || before[16] != 0xe8 || before[17] != 3 {
		t.Errorf("atomics gave % x", before)
	}
	if v := binary.LittleEndian.Uint64(b.memory[cell:]); v != 1000 {
		t.Errorf("atomics left %d", v)
	}
}

func TestOperations(t *testing.T) {
	a, b := couple(usual)
	everything(a, b)
	run(t, a, b)
	checkEverything(t, a, b)
	if want := [Events]int{SawWrite: 2, SawRead: 2, SawAtomic: 3}; b.counts != want || a.counts != [Events]int{} {
		t.Errorf("counted %v and %v", b.counts, a.counts)
	}
}

// Whatever one packet or two in a row are lost, both ways, all is done once and in order.
func TestLoss(t *testing.T) {
	for _, both := range []int{0, 1} {
		for n := 1; ; n++ {
			a, b := couple(usual)
			loser := []*side{a, b}[both]
			loser.lose = func(i int, _ *Header) bool { return i == n || i == n+2 }
			everything(a, b)
			run(t, a, b)
			checkEverything(t, a, b)
			if t.Failed() {
				t.Fatalf("side %d, packet %d", both, n)
			}
			if loser.sent < n {
				break
			}
		}
	}
}

// Whoever sends without asking for an acknowledgement gets one for a message, and now and then in a long one.
func TestUnaskedAcknowledge(t *testing.T) {
	a, b := couple(usual)
	b.c.SetExpected(0)
	b.buffers = []Receive{{Segments: at(place, 1<<14), Size: 1 << 14}}
	for psn := range uint32(40) {
		h := Header{Opcode: sendMiddle, PSN: psn}
		switch psn {
		case 0:
			h.Opcode = sendFirst
		case 39:
			h.Opcode = sendLast
		}
		b.c.Handle(b, &h, make([]byte, 256))
		b.c.Respond(b, 1)
	}
	var got []uint32
	for _, p := range a.link {
		h, _, _ := Parse(p)
		got = append(got, h.PSN)
	}
	if !slices.Equal(got, []uint32{0, 32, 39}) {
		t.Errorf("acknowledged %d", got)
	}
}

// A long READ goes in parts that stay the same ones, and few of its answers are under way at any time.
func TestLongRead(t *testing.T) {
	const packets, size = 200, 200*256 - 5
	for _, reads := range []int{1, 2, 16} {
		for lost := 0; lost < 420; lost += 7 {
			settings := usual
			settings.Reads = reads
			a, b := couple(settings)
			starts, highest := map[uint32]bool{}, uint32(0)
			a.lose = func(n int, h *Header) bool {
				first := (h.PSN - 0xfffffe) & pairMask
				last := first + (h.Size+255)/256
				if h.Opcode == readRequest {
					if last > highest {
						starts[first] = true
					}
					if highest = max(highest, last); last%packetsInPart != 0 && last != packets && last != packets+1 {
						t.Errorf("a part ends at %d", last)
					}
					if got := a.c.Queue[0].Got; last > got+partsWindow && first < packets {
						t.Errorf("%d are asked for, and %d there", last, got)
					}
				}
				return n == lost
			}
			b.lose = func(n int, _ *Header) bool { return n == lost-10 }
			copy(b.memory[place:], pattern(size, 3))
			a.requests = []Request{
				{Operation: Read, Size: size, Address: place, Key: theKey, Segments: at(back, size)},
				{Operation: Read, Size: 9, Address: place, Key: theKey, Segments: at(cell, 9), Cookie: 1},
			}
			run(t, a, b)
			if !slices.Equal(a.done, []outcome{{0, Fine}, {1, Fine}}) || !bytes.Equal(a.memory[back:][:size], pattern(size, 3)) ||
				!bytes.Equal(a.memory[cell:][:9], pattern(9, 3)) || len(starts) != 8 {
				t.Fatalf("%d at a time, %d lost: %v, %d parts", reads, lost, a.done, len(starts))
			}
		}
	}
}

// A WRITE and a READ are sent again when the first answer to the READ comes, which tells of the WRITE as well.
func TestLateAnswerOfALaterRead(t *testing.T) {
	const size = 512
	a, b := couple(usual)
	copy(b.memory[place:], pattern(size, 3))
	a.requests = []Request{
		{Operation: Write, Size: size, Key: theKey, Segments: at(from, size)},
		{Operation: Read, Size: size, Address: place, Key: theKey, Segments: at(back, size), Cookie: 1},
	}
	a.c.Transmit(a, 100)
	b.hear()
	b.c.Respond(b, 100)
	*a.now = a.c.Wake()
	a.c.Expire(a)
	a.c.Transmit(a, 1)
	a.link, b.link = a.link[:1], nil
	a.hear()
	run(t, a, b)
	if !slices.Equal(a.done, []outcome{{0, Fine}, {1, Fine}}) || !bytes.Equal(a.memory[back:][:size], pattern(size, 3)) {
		t.Errorf("%v, %d under way until %d", a.done, len(a.c.Queue), a.c.Wake())
	}
}

// Some answers come when their READ is about to be asked for again.
func TestLateAnswers(t *testing.T) {
	const size = 40 * 256
	a, b := couple(usual)
	copy(b.memory[place:], pattern(size, 3))
	a.requests = []Request{{Operation: Read, Size: size, Address: place, Key: theKey, Segments: at(back, size)}}
	a.c.Transmit(a, 4)
	b.hear()
	b.c.Respond(b, 100)
	a.link = a.link[:3]
	*a.now = a.c.Wake()
	a.c.Expire(a)
	run(t, a, b)
	if !slices.Equal(a.done, []outcome{{0, Fine}}) || !bytes.Equal(a.memory[back:][:size], pattern(size, 3)) {
		t.Errorf("%v", a.done)
	}
}

// What is lost is asked for again at once if later packets tell of it, and after the time that the driver chose if not.
func TestWhoNotices(t *testing.T) {
	type counts = [Events]int
	write := Request{Operation: Write, Size: 1000, Key: theKey, Segments: at(from, 1000)}
	read, short := write, eight(Read, 0, theKey)
	read.Operation = Read
	for name, c := range map[string]struct {
		requests []Request
		fromA    bool
		lost     byte
		a, b     counts
		waits    bool
	}{
		"a gap":            {[]Request{write}, true, writeMiddle, counts{ToldGap: 1}, counts{SawWrite: 1, SawGap: 1}, false},
		"a missing answer": {[]Request{read}, false, answerMiddle, counts{}, counts{SawRead: 1, SawAgain: 1}, false},
		"a missing answer before an acknowledge": {
			[]Request{short, write}, false, answerOnly, counts{MissedAnswer: 1},
			counts{SawRead: 1, SawWrite: 1, SawAgain: 4}, false,
		},
		"the last packet": {[]Request{write}, true, writeLast, counts{TimedOut: 1}, counts{SawWrite: 1}, true},
		"an acknowledge":  {[]Request{write}, false, acknowledge, counts{TimedOut: 1}, counts{SawWrite: 1, SawAgain: 4}, true},
	} {
		t.Run(name, func(t *testing.T) {
			a, b := couple(usual)
			loser, once := b, true
			if c.fromA {
				loser = a
			}
			loser.lose = func(_ int, h *Header) bool {
				lost := once && h.Opcode == c.lost
				once = once && !lost
				return lost
			}
			a.requests = c.requests
			run(t, a, b)
			fine := !slices.ContainsFunc(a.done, func(o outcome) bool { return o.status != Fine })
			if len(a.done) != len(c.requests) || !fine || once || a.counts != c.a || b.counts != c.b {
				t.Errorf("%v, counted %v and %v", a.done, a.counts, b.counts)
			}
			if c.lost == answerMiddle && b.sent != 4+3 {
				t.Errorf("%d answers: those that had come were asked for again", b.sent)
			}
			passed := *a.now - 1
			if least := uint64(2 * 4096 << 14); c.waits != (passed >= least) || passed > 2*least {
				t.Errorf("%v went by", time.Duration(passed))
			}
		})
	}
}

func TestNobodyAnswers(t *testing.T) {
	a, b := couple(usual)
	a.lose = func(int, *Header) bool { return true }
	a.requests = []Request{{Operation: Send, Cookie: 1}, {Operation: Send, Cookie: 2}}
	run(t, a, b)
	if !a.c.Dead || !slices.Equal(a.done, []outcome{{1, NoAnswer}}) || a.counts[TimedOut] != 8 {
		t.Errorf("%v %v after %d tries", a.c.Dead, a.done, a.counts[TimedOut])
	}
	a.c.Drain(a)
	if !slices.Equal(a.done, []outcome{{1, NoAnswer}, {2, Flushed}}) {
		t.Errorf("ended: %v", a.done)
	}
}

func TestNotReady(t *testing.T) {
	for name, c := range map[string]struct {
		retries byte
		late    int
		status  Status
	}{
		"in time": {2, 2, Fine}, "too late": {2, 3, NeverReady}, "without end": {7, 20, Fine},
	} {
		t.Run(name, func(t *testing.T) {
			settings := usual
			settings.NotReady, settings.WaitCode = c.retries, 14 // 1.28 ms
			a, b := couple(settings)
			b.lose = func(_ int, h *Header) bool {
				if h.Syndrome&syndromeKind == notReady && b.counts[SawAgain] == 0 {
					if c.late--; c.late == 0 {
						b.buffers = []Receive{{Segments: at(place, 600), Size: 600}}
					}
				}
				return false
			}
			a.requests = []Request{{Operation: Send, Size: 600, Segments: at(from, 600)}}
			run(t, a, b)
			if len(a.done) != 1 || a.done[0].status != c.status {
				t.Errorf("ended: %v", a.done)
			}
			if waits := (*a.now - 1) / 1_280_000; int(waits) != a.counts[WasNotReady]-b2i(c.status != Fine) {
				t.Errorf("%d waits for %d refusals", waits, a.counts[WasNotReady])
			}
		})
	}
}

// To be not ready is an answer: it ends the time that runs and the count of tries, however long the wait is.
func TestLongNotReady(t *testing.T) {
	settings := usual
	settings.WaitCode, settings.Retries = 0, 1 // 655 ms, more than the time for an answer
	a, b := couple(settings)
	a.requests = []Request{{Operation: Send, Size: 600, Segments: at(from, 600)}}
	wake := func() {
		*a.now = a.c.Wake()
		a.c.Expire(a)
		a.c.Transmit(a, 16)
	}
	a.c.Transmit(a, 16)
	for i := range 4 {
		b.hear()
		b.c.Respond(b, 1)
		a.hear()
		wake()
		if a.c.Expire(a) || a.c.Dead || a.counts[TimedOut] != i {
			t.Fatalf("round %d: dead %v, and time was up %d times", i, a.c.Dead, a.counts[TimedOut])
		}
		b.link = nil // lost, so that this one does run out
		wake()
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func eight(o Operation, address uint64, key uint32) Request {
	return Request{Operation: o, Size: 8, Address: address, Key: key, Segments: at(0, 8)}
}

// What the other side does not allow ends both, and nothing after it is done.
func TestRefusals(t *testing.T) {
	none := func(s *Settings) { s.Rights = [3]bool{} }
	same := func(*Settings) {}
	for name, c := range map[string]struct {
		change func(*Settings)
		r      Request
		status Status
		reason Status
	}{
		"a wrong key":       {same, eight(Write, 0, 1), RemoteAccess, RemoteAccess},
		"past the end":      {same, eight(Read, 1<<18-7, theKey), RemoteAccess, RemoteAccess},
		"no right to read":  {none, eight(Read, 0, theKey), RemoteInvalid, RemoteInvalid},
		"no right to write": {none, eight(Write, 0, theKey), RemoteInvalid, RemoteInvalid},
		"no right to swap":  {none, eight(FetchAdd, 0, theKey), RemoteInvalid, RemoteInvalid},
		"an odd address":    {same, eight(FetchAdd, 4, theKey), RemoteInvalid, RemoteInvalid},
		"too long":          {same, Request{Operation: Send, Size: 700, Segments: at(0, 700)}, RemoteInvalid, Fine},
		"no such revoking":  {same, Request{Operation: SendInvalidate, Size: 8, Segments: at(0, 8)}, RemoteAccess, RemoteAccess},
	} {
		t.Run(name, func(t *testing.T) {
			settings := usual
			c.change(&settings)
			a, b := couple(settings)
			b.buffers = []Receive{{Segments: at(place, 600), Size: 600}}
			b.memory[0] = 0x77
			a.requests = []Request{c.r, {Operation: Write, Size: 1, Address: 0, Key: theKey, Segments: at(1, 1), Cookie: 1}}
			run(t, a, b)
			if !slices.Equal(a.done, []outcome{{0, c.status}}) || !a.c.Dead || !b.c.Dead || b.c.Reason != c.reason {
				t.Errorf("ended: %v, dead %v %v for %d", a.done, a.c.Dead, b.c.Dead, b.c.Reason)
			}
			if b.memory[0] != 0x77 {
				t.Error("what came after it was done")
			}
			if c.r.Operation == Send && (len(b.received) != 1 || b.received[0].status != LocalLength) {
				t.Errorf("received: %+v", b.received)
			}
		})
	}
}

// The other side may ask for no more in a message than this one does, whatever its key is for.
func TestLongestMessage(t *testing.T) {
	for name, opcode := range map[string]byte{"READ": readRequest, "WRITE": writeFirst} {
		for size, dead := range map[uint32]bool{MaxMessage: false, MaxMessage + 1: true} {
			_, b := couple(usual)
			b.limit = 1 << 40
			var payload []byte
			if opcode == writeFirst {
				payload = make([]byte, usual.MTU)
			}
			b.c.Handle(b, &Header{Opcode: opcode, PSN: 0xfffffe, Key: theKey, Size: size}, payload)
			if b.c.Dead != dead || dead && (b.c.OwesNak != nakInvalid || b.c.Reason != RemoteInvalid) {
				t.Errorf("a %s of %d: dead %v, %#x for %d", name, size, b.c.Dead, b.c.OwesNak, b.c.Reason)
			}
		}
	}
}

// What came before a request that is refused is still answered, and only that one is to blame.
func TestWhoIsToBlame(t *testing.T) {
	const size = 5 * 256 // more than run has a side send at once
	for name, c := range map[string]struct {
		second Request
		gone   bool // the key, once the first answer has left
		sent   int
		want   []outcome
	}{
		"a WRITE behind a READ": {second: eight(Write, place, 1), sent: 6, want: []outcome{{0, Fine}, {1, RemoteAccess}}},
		"both":                  {eight(Write, place, 1), true, 2, []outcome{{0, RemoteAccess}}},
		"a READ under way":      {eight(Read, 0, theKey), true, 2, []outcome{{0, RemoteAccess}}},
	} {
		t.Run(name, func(t *testing.T) {
			a, b := couple(usual)
			b.lose = func(int, *Header) bool {
				if c.gone {
					b.limit = 0
				}
				return false
			}
			c.second.Cookie = 1
			a.requests = []Request{{Operation: Read, Size: size, Address: place, Key: theKey, Segments: at(back, size)}, c.second}
			run(t, a, b)
			if !slices.Equal(a.done, c.want) || a.counts[TimedOut] != 0 || !b.c.Dead || b.c.Reason != RemoteAccess {
				t.Errorf("%v, dead %v for %d, and time was up %d times", a.done, b.c.Dead, b.c.Reason, a.counts[TimedOut])
			}
			if b.sent != c.sent || a.c.Wake() != 0 {
				t.Errorf("%d packets were sent, and time is left until %d", b.sent, a.c.Wake())
			}
		})
	}
}

func TestRevoking(t *testing.T) {
	a, b := couple(usual)
	b.buffers = []Receive{{Segments: at(place, 600), Size: 600}}
	a.requests = []Request{{Operation: SendInvalidate, Immediate: 0x55, Size: 300, Segments: at(0, 300)}}
	run(t, a, b)
	if !slices.Equal(b.revoked, []uint32{0x55}) || len(b.received) != 1 || b.received[0].Immediate != 0x55 {
		t.Errorf("revoked %v, received %+v", b.revoked, b.received)
	}
}

// A request that fails on this side does so in its turn.
func TestLocalFailure(t *testing.T) {
	for name, bad := range map[string]Request{
		"memory":   {Operation: Send, Size: 4, Segments: []Segment{{Key: 1, Size: 4}}, Cookie: 1},
		"local":    {Operation: Local, Immediate: uint32(LocalProtection), Cookie: 1},
		"as given": {Operation: Send, Status: LocalProtection, Cookie: 1},
	} {
		t.Run(name, func(t *testing.T) {
			a, b := couple(usual)
			first := Request{Operation: Read, Size: 900, Key: theKey, Segments: at(back, 900)}
			a.requests = []Request{first, bad, {Operation: Write, Cookie: 2}}
			run(t, a, b)
			if !slices.Equal(a.done, []outcome{{0, Fine}, {1, LocalProtection}}) || !a.c.Dead {
				t.Errorf("ended: %v", a.done)
			}
		})
	}
}

// What is under way at once has bounds: packets that are not acknowledged, and READs.
func TestBounds(t *testing.T) {
	a, _ := couple(usual)
	a.requests = []Request{{Operation: Write, Size: 1 << 17, Key: theKey, Segments: at(0, 1<<17)}}
	for a.c.Transmit(a, 1000) {
	}
	if a.sent != window {
		t.Errorf("%d packets of a WRITE", a.sent)
	}
	a, _ = couple(usual)
	for range 5 {
		a.requests = append(a.requests, Request{Operation: Read, Size: 1000, Key: theKey, Segments: at(back, 1000)})
	}
	if a.c.Transmit(a, 1000) || a.sent != usual.Reads {
		t.Errorf("%d READs", a.sent)
	}
	a, b := couple(usual)
	a.requests = []Request{
		{Operation: Read, Size: 1000, Key: theKey, Segments: at(back, 1000)},
		{Operation: Write, Fence: true, Size: 1, Key: theKey, Segments: at(back, 1), Cookie: 1},
	}
	if a.c.Transmit(a, 1000); a.sent != 1 {
		t.Errorf("a fence let %d through", a.sent)
	}
	run(t, a, b)
	if len(a.done) != 2 {
		t.Errorf("ended: %v", a.done)
	}
}

// What is kept has bounds too, whatever comes: requests that are done here behind one that is not, and answers.
func TestBoundsOfWhatIsKept(t *testing.T) {
	a, b := couple(usual)
	a.requests = append([]Request{{Operation: Send}}, make([]Request, 2*maxQueue)...)
	for i := range a.requests[1:] {
		a.requests[1+i].Operation = Local
	}
	if a.c.Transmit(a, 3*maxQueue); len(a.c.Queue) != maxQueue {
		t.Errorf("%d requests", len(a.c.Queue))
	}
	comes := func(opcode byte, psn uint32) {
		b.c.Handle(b, &Header{Opcode: opcode, PSN: (0xfffffe + psn) & pairMask, Key: theKey, Size: 8}, nil)
	}
	for i := range uint32(2 * maxAnswers) {
		comes(readRequest, i)
	}
	if len(b.c.Answers) != maxAnswers || b.c.Expected != (0xfffffe+maxAnswers)&pairMask {
		t.Errorf("%d answers to READs, up to %#x", len(b.c.Answers), b.c.Expected)
	}
	for i := range uint32(2 * maxAnswers) {
		b.c.Respond(b, 2*maxAnswers)
		comes(fetchAdd, maxAnswers+i)
	}
	if len(b.c.Atomics) != maxAnswers || b.c.Atomics[maxAnswers-1].First != (0xfffffe+3*maxAnswers-1)&pairMask {
		t.Errorf("%d answers to atomics", len(b.c.Atomics))
	}
}

// Answers that belong to nothing under way change nothing.
func TestAnswersToNothing(t *testing.T) {
	const first = 0xfffffe
	for name, h := range map[string]Header{
		"what was not sent yet": {Opcode: acknowledge, PSN: 1, Syndrome: acked},
		"a refusal of long ago": {Opcode: acknowledge, PSN: first, Syndrome: nakAccess},
	} {
		t.Run(name, func(t *testing.T) {
			a, _ := couple(usual)
			a.requests = []Request{{Operation: Send}, {Operation: Send, Cookie: 1}}
			a.c.Transmit(a, 2)
			a.c.Handle(a, &Header{Opcode: acknowledge, PSN: first, Syndrome: acked}, nil)
			a.c.Handle(a, &h, nil)
			if !slices.Equal(a.done, []outcome{{0, Fine}}) || a.c.Dead || len(a.c.Queue) != 1 {
				t.Errorf("%v, dead %v, %d under way", a.done, a.c.Dead, len(a.c.Queue))
			}
		})
	}
}

// While what was sent may still be on this side, no time is up.
func TestBusy(t *testing.T) {
	a, _ := couple(usual)
	a.requests = []Request{{Operation: Send}}
	a.c.Transmit(a, 1)
	a.busy, *a.now = true, a.c.Wake()
	if a.c.Expire(a) || a.c.Wake() <= *a.now || a.counts[TimedOut] != 0 {
		t.Error("it gave up")
	}
	a.busy, *a.now = false, a.c.Wake()
	if !a.c.Expire(a) || a.counts[TimedOut] != 1 {
		t.Error("it waits for ever")
	}
}

// A message that is under way needs the buffer that it goes to, which a state from elsewhere may lack. One that has died in the
// middle has given it back.
func TestSoundMessages(t *testing.T) {
	full := make([]byte, 256)
	_, b := couple(usual)
	b.buffers = []Receive{{Segments: at(place, 300), Size: 300}}
	b.c.Handle(b, &Header{Opcode: sendFirst, PSN: 0xfffffe}, full)
	into := b.c.Into
	if b.c.Into = nil; b.c.Sound() {
		t.Error("a SEND that goes nowhere is sound")
	}
	if b.c.Into = into; !b.c.Sound() {
		t.Error("one under way is not")
	}
	b.c.Handle(b, &Header{Opcode: sendMiddle, PSN: 0xffffff}, full)
	if !b.c.Dead || b.c.Into != nil || !b.c.Sound() {
		t.Errorf("one that was too long: dead %v, sound %v", b.c.Dead, b.c.Sound())
	}
}

// What is given up includes the message that is just coming, which is told of first.
func TestDrain(t *testing.T) {
	a, _ := couple(usual)
	a.buffers = []Receive{{Segments: at(place, 600), Size: 600, Cookie: 7}}
	a.requests = []Request{{Operation: Send, Cookie: 1}}
	a.c.Transmit(a, 1)
	a.c.Handle(a, &Header{Opcode: sendFirst, PSN: 0xfffffe}, make([]byte, 256))
	a.c.Drain(a)
	a.c.Drain(a)
	want := []taken{{outcome{7, Flushed}, Arrival{Status: Flushed}}}
	if !slices.Equal(a.received, want) || !slices.Equal(a.done, []outcome{{1, Flushed}}) || !a.c.Dead || !a.c.Sound() {
		t.Errorf("received %+v, ended %v, dead %v, sound %v", a.received, a.done, a.c.Dead, a.c.Sound())
	}
}

// The times that the codes for "not ready" mean go up by turns of one half and one third. The first code is the longest.
func TestNotReadyWaits(t *testing.T) {
	w := notReadyWaits
	if w[1] != 1 || w[2] != 2 || w[3] != 3 || w[0] != 2*w[30] {
		t.Errorf("it begins with %d", w[:4])
	}
	for i := 4; i < len(w); i++ {
		if w[i] != 2*w[i-2] {
			t.Errorf("code %d is %d, and two before it %d", i, w[i], w[i-2])
		}
	}
}

// Nobody is given up on before a machine that has other work can have answered.
func TestLeastPatience(t *testing.T) {
	settings := usual
	settings.Timeout = 1
	a, _ := couple(settings)
	a.requests = []Request{{Operation: Send}}
	a.c.Transmit(a, 1)
	if got := time.Duration(a.c.Wake() - *a.now); got != 16*time.Millisecond {
		t.Errorf("it waits for %v", got)
	}
}

// What needs no memory needs no key, and every answer says how many messages have come.
func TestNothingAndItsCount(t *testing.T) {
	a, b := couple(usual)
	a.requests = []Request{
		{Operation: Write, Key: theKey + 1}, {Operation: Read, Key: theKey + 1, Cookie: 1}, eight(FetchAdd, cell, theKey),
	}
	a.requests[2].Cookie = 2
	var counts []uint32
	b.lose = func(_ int, h *Header) bool {
		counts = append(counts, h.Count)
		return false
	}
	run(t, a, b)
	if !slices.Equal(a.done, []outcome{{0, Fine}, {1, Fine}, {2, Fine}}) {
		t.Errorf("ended: %v", a.done)
	}
	if !slices.Equal(counts, []uint32{3, 3, 3}) {
		t.Errorf("the answers count %d", counts)
	}
}

// Messages whose packets do not fit together end the connection.
func TestBadSequences(t *testing.T) {
	full := make([]byte, 256)
	for name, c := range map[string][]struct {
		opcode  byte
		payload []byte
	}{
		"middle first":        {{sendMiddle, full}},
		"another kind":        {{sendFirst, full}, {writeMiddle, full}},
		"begun again":         {{sendFirst, full}, {sendOnly, nil}},
		"short in the middle": {{sendFirst, full[:9]}},
		"empty last":          {{sendFirst, full}, {sendLast, nil}},
		"a READ in between":   {{sendFirst, full}, {readRequest, nil}},
		"more than was said":  {{writeFirst, full}, {writeLast, full}},
		"less than was said":  {{writeOnly, full[:1]}},
	} {
		t.Run(name, func(t *testing.T) {
			_, b := couple(usual)
			b.buffers = []Receive{{Segments: at(place, 600), Size: 600}}
			for i, p := range c {
				h := Header{Opcode: p.opcode, PSN: (0xfffffe + uint32(i)) & pairMask, Key: theKey, Size: 300}
				if b.c.Dead {
					t.Fatal("too early")
				}
				b.c.Handle(b, &h, p.payload)
			}
			if !b.c.Dead || b.c.OwesNak != nakInvalid {
				t.Errorf("dead %v, %#x", b.c.Dead, b.c.OwesNak)
			}
		})
	}
}

// FuzzConnection gives a side any packets while it does its own work.
func FuzzConnection(f *testing.F) {
	h := Header{Opcode: sendOnly, PSN: 0xfffffe}
	f.Add(append([]byte{16}, append(h.Append(nil, 4), 1, 2, 3, 4)...))
	h = Header{Opcode: answerOnly, PSN: 1, Syndrome: acked}
	f.Add(append([]byte{16}, h.Append(nil, 0)...))
	f.Fuzz(func(t *testing.T, b []byte) {
		a, other := couple(usual)
		everything(a, other)
		a.buffers = []Receive{{Segments: at(place, 600), Size: 600}}
		a.c.Transmit(a, 30)
		for len(b) > 1 && !a.c.Dead {
			n := min(int(b[0]), len(b)-1)
			if h, payload, known := Parse(b[1:][:n]); known && len(payload) <= MaxMTU && h.Address < 1<<17 {
				a.c.Handle(a, &h, payload)
				a.c.Respond(a, 8)
				if !a.c.Transmit(a, 8) && !a.c.Dead && len(a.c.Queue) > 0 && a.c.Wake() == 0 {
					t.Fatalf("%d are under way, and nobody waits for them", len(a.c.Queue))
				}
				*a.now += 1 << 20
				a.c.Expire(a)
			}
			b = b[1+n:]
		}
		if !a.c.Sound() {
			t.Error(fmt.Sprint("not sound: ", a.c.At, len(a.c.Queue)))
		}
	})
}
