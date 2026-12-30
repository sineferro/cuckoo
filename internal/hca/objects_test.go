// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"testing"
)

// A program may look for completions by itself for as long as it likes before it asks for an event.
func TestEventAfterALongTime(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	w := d.sender()
	d.put(firstUserPage+0x40, d.eq<<24)
	d.look(func(s *state) { s.CQs[d.cq].Produced = 1<<31 + 1<<logRing })
	d.says(d.cqBell, 1<<logRing)
	d.submit(w, d.request(frame(1, 2, 60)))
	d.settle()
	d.put(firstUserPage+0x20, 1<<logRing, d.cq)
	d.settle()
	if n := len(d.m.interrupts); n != 1 {
		t.Errorf("%d interrupts for a completion that waits", n)
	}
}

// What there is only so many of is refused past that, and room is given back.
func TestTooManyObjects(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	sq, _ := d.workCommand(0x904, logBlock)
	rq, _ := d.workCommand(0x908, minRQStride)
	pair, _ := d.pairCommand(kindReliable)
	cq := d.another(0, 0, d.m.page())
	eq := d.queueCommand(0x301, d.m.page())
	rqt := with(message(0x916, pageList+4), workContext+24, 1)
	shared := d.queueCommand(0x90c, d.m.page())
	shared[workContext+48+33], shared[workContext+48+35] = 5, logRing
	for _, c := range []struct {
		what         string
		in           []byte
		destroy      uint16
		there, limit int // open has made some
	}{
		{"send queues", sq, 0x906, 0, 1024},
		{"receive queues", rq, 0x90a, 0, 1024},
		{"completion queues", cq, 0x401, 1, 2048},
		{"event queues", eq, 0x302, 1, 63},
		{"pairs", pair, 0x501, 0, 4096},
		{"receivers", message(0x900, pageList), 0x902, 0, 1024},
		{"tables of receive queues", rqt, 0x918, 0, 1024},
		{"domains", message(0x800, 16), 0x801, 1, 4096},
		{"sets of counters", message(0x771, 16), 0x772, 0, 255},
		{"pages of doorbells", message(0x802, 16), 0x803, 0, endUAR - firstUAR},
		{"shared queues", shared, 0x90e, 0, 1024},
	} {
		var last uint32
		d.look(func(*state) {
			made, out := c.there, make([]byte, 16)
			s := d.f.execute(c.in, out)
			for ; s == ok && made < c.limit; s = d.f.execute(c.in, out) {
				made, last = made+1, be.Uint32(out[8:])
			}
			if s != noResources || made != c.limit {
				t.Errorf("%s: after %d the status is %#x", c.what, made, s)
			}
		})
		d.must(with(message(c.destroy, 16), 8, last))
		if last = d.must(c.in); last == 0 {
			t.Errorf("%s: number 0", c.what)
		}
	}
}

func TestTooManyKeys(t *testing.T) {
	d := newLab(t).driver(t, 0)
	d.look(func(s *state) {
		for n := range uint32(1<<logKeys - 1) {
			s.Keys[endUAR+n] = &key{}
		}
	})
	in := message(0x200, pageList)
	d.must(in)
	d.wants(in, noResources)
}

func TestTooManyInGroups(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	in, _ := d.pairCommand(kindDatagram)
	pairs := make([]uint32, 257)
	for i := range pairs {
		pairs[i] = d.must(in)
	}
	join := func(pair, group uint32) []byte { return with(with(message(0x806, 32), 8, pair), 28, group) }
	for i := range uint32(256) {
		d.must(join(pairs[i], 0))
	}
	d.wants(join(pairs[256], 0), noResources)
	for i := range uint32(255) {
		d.must(join(pairs[0], 1+i))
	}
	d.wants(join(pairs[0], 256), noResources)
}

// The pages of all queues together are kept here, and have a limit. What has none is made all the same.
func TestTooManyPages(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	d.look(func(s *state) { s.CQs[d.cq].Ring.Pages = make([]uint64, 1<<20-3) }) // the event queue has one too
	sq, _ := d.workCommand(0x904, logBlock)
	rq, _ := d.workCommand(0x908, minRQStride)
	pair, _ := d.pairCommand(kindReliable)
	shared := d.queueCommand(0x90c, d.m.page())
	shared[workContext+48+33], shared[workContext+48+35] = 5, logRing
	all := map[string][]byte{
		"send queue": sq, "receive queue": rq, "completion queue": d.another(0, 0, d.m.page()),
		"event queue": d.queueCommand(0x301, d.m.page()), "shared queue": shared, "pair": pair,
	}
	first := d.must(sq)
	last := d.must(sq)
	for what, in := range all {
		t.Run(what, func(t *testing.T) { d.wants(in, noResources) })
	}
	d.must(message(0x800, 16))
	d.must(with(message(0x906, 16), 8, last))
	d.wants(d.another(longEntries, 1, 0, 0), noResources) // which has two
	d.must(pair)
	d.wants(sq, noResources)
	d.must(with(message(0x906, 16), 8, first))
	d.must(shared)
}

func TestQueuesThatCannotBe(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	in, _ := d.workCommand(0x904, logBlock)
	in[workContext+48+34], in[workContext+48+35] = 10, 16 // pages that are large enough for more requests than there may be
	d.wants(in, badParameter)
	in[workContext+48+35] = 15
	d.must(in)
	d.wants(with(in, workContext+8, d.cq+1), badResource)
	cq := d.another(0, 0, d.m.page())
	d.wants(with(cq, queueContext+20, d.eq+1), badResource)

	sq, w := d.workCommand(0x904, logBlock)
	w.number = d.must(sq)
	ready := with(message(0x905, pageList), 8, stateReady<<28|w.number) // it is not ready yet
	ready[workContext+1] = stateReady << 4
	d.wants(ready, badState)
	d.must(with(ready, 8, w.number))
}

func TestCompletionsRaiseOneInterrupt(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	w := d.sender()
	const wantsEvent = firstUserPage + 0x40
	d.put(wantsEvent, d.eq<<24)
	d.put(firstUserPage+0x20, 0, d.cq)
	send := func() {
		d.submit(w, d.request(frame(1, 2, 60)))
		d.settle()
	}
	send()
	send()
	if got := len(d.m.interrupts); got != 1 {
		t.Fatalf("%d interrupts", got)
	}
	if e := d.event(0); e[1] != eventCompletion || be.Uint32(e[56:]) != d.cq || e[63] != 0 {
		t.Errorf("event %x", e)
	}
	d.put(wantsEvent, d.eq<<24|1)
	d.put(firstUserPage+0x20, 1<<28|1, d.cq) // one of the two was seen, so there is one to tell of
	d.settle()
	if got := len(d.m.interrupts); got != 2 {
		t.Errorf("%d interrupts after a late wish", got)
	}
	d.put(firstUserPage+0x20, 2<<28|2, d.cq)
	d.settle()
	if e := d.event(2); e[1] != 0 || be.Uint32(e[56:]) != 0 {
		t.Errorf("an event of nothing new: %x", e)
	}
	d.put(firstUserPage+0x20, 0, 999)
	d.put(wantsEvent, 77<<24) // of no queue
	d.settle()
}

func TestDoorbellRecordElsewhere(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	in, w := d.workCommand(0x904, logBlock)
	be.PutUint64(in[workContext+48+16:], 1<<40)
	w.number = d.must(in)
	in = message(0x905, pageList)
	in[workContext+1] = stateReady << 4
	d.must(with(in, 8, w.number))
	d.submit(w, d.request(frame(1, 2, 60)))
	d.settle()
	if e := d.completion(0); e[63] != failedSend<<4 {
		t.Errorf("completion %x", e)
	}
}

func TestCompletionQueueOverrun(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	w := d.sender()
	for range 1<<logRing + 1 {
		d.submit(w, d.request(frame(1, 2, 60)))
		d.settle()
	}
	if e := d.event(0); e[1] != eventCQError || be.Uint32(e[32:]) != d.cq {
		t.Errorf("event %x", e)
	}
	if out := d.ask(with(message(0x402, 16), 8, d.cq), 80); out[queueContext]>>4 != 9 {
		t.Errorf("the queue's state is %#x", out[queueContext])
	}
	d.says(d.cqBell, 1<<logRing) // it does not come back by being emptied
	d.submit(w, d.request(frame(1, 2, 60)))
	d.settle()
	d.look(func(s *state) {
		if got := s.CQs[d.cq].Produced; got != 1<<logRing {
			t.Errorf("%d completions", got)
		}
	})
}

// another is the command for a completion queue of a kind, which starts at so many 64ths of its first page.
func (d *driver) another(kind byte, offset uint64, pages ...uint64) []byte {
	in := message(0x400, pageList+8*len(pages))
	for i, p := range pages {
		be.PutUint64(in[pageList+8*i:], p)
	}
	c := in[queueContext:]
	c[1], c[12] = kind, logRing
	queueOffset.Put(c, offset)
	with(c, 20, d.eq)
	be.PutUint64(c[56:], d.cqBell)
	return in
}

const (
	longEntries, paddedEntries = 1 << 5, 2 << 5 // of 128 bytes, in the second byte of a completion queue's context
	mayOverrun                 = 1 << 1
)

func TestLongCompletions(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	first, _, second := d.m.page(), d.m.page(), d.m.page()
	untouched := bytes.Repeat([]byte{0xaa}, 1<<12)
	_, _ = d.m.WriteMemory(first, untouched), d.m.WriteMemory(second, untouched)
	d.wants(d.another(paddedEntries, 1, first, second), badParameter)
	d.wants(d.another(longEntries, 1, first), badInputLength)
	d.cq = d.must(d.another(longEntries, 1, first, second))
	w := d.sender()
	const entries = 1 << logRing
	for i := range entries + 1 {
		if i == entries/2 {
			if err := d.f.Load(d.saved()); err != nil {
				t.Fatal(err)
			}
			d.f.Resume()
		}
		_ = d.m.WriteMemory(d.cqBell, be.AppendUint32(nil, uint32(i)))
		d.submit(w, d.request(frame(1, 2, 60)))
		d.settle()
	}
	all := append(d.m.get(first, 1<<12), d.m.get(second, 1<<12)...)[64:]
	for i := range entries {
		e, index, owner := all[i*128:][:128], i, byte(0)
		if i == 0 {
			index, owner = entries, 1
		}
		if !bytes.Equal(e[:64], untouched[:64]) {
			t.Errorf("before entry %d: %x", i, e[:64])
		}
		if got := be.Uint16(e[64+60:]); int(got) != index || e[127] != owner {
			t.Errorf("entry %d is of request %d, and its owner %d", i, got, e[127])
		}
	}
}

// A driver that knows that there is room does not say how far it has read.
func TestOverrunIgnored(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	d.cq = d.must(d.another(mayOverrun, 0, d.done))
	w := d.sender()
	const count = 3<<logRing + 5
	for range count {
		d.submit(w, d.request(frame(1, 2, 60)))
		d.settle()
	}
	if e := d.event(0); e[1] == eventCQError {
		t.Errorf("event %x", e)
	}
	if e := d.completion(count - 1); be.Uint16(e[60:]) != count-1 || e[63]&1 != 1 {
		t.Errorf("the last completion is %x", e)
	}
	if out := d.ask(with(message(0x402, 16), 8, d.cq), 80); out[queueContext]>>4 != 0 {
		t.Errorf("the queue's state is %#x", out[queueContext])
	}
}

func TestDoorbellTooFar(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	w.posted = 1 << logRing
	d.submit(w, d.request(frame(1, 2, 60)))
	d.settle()
	if e := d.completion(0); e[63] != failedSend<<4 || syndrome(e[55]) != wrongOperation || len(l.cable.out) != 0 {
		t.Errorf("%d sent, completion %x", len(l.cable.out), e)
	}
	in := with(message(0x905, pageList), 8, stateError<<28|w.number)
	in[workContext+1] = stateReady << 4
	d.wants(in, badState)
}
