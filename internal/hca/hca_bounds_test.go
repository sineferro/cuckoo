// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"reflect"
	"testing"
	"time"

	"github.com/sineferro/cuckoo/internal/infiniband"
	"github.com/sineferro/cuckoo/internal/steering"
	"github.com/sineferro/cuckoo/internal/transport"
)

func TestBoundsOfWhatWaits(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0)
	n := l.nic
	n.mu.Lock()
	defer n.mu.Unlock()
	bells := func() int {
		n.front.Lock()
		defer n.front.Unlock()
		return len(d.f.bells)
	}
	for i := range uint32(1024 + 4096) { // send queues and pairs
		d.put(firstUserPage+0x800, 0, i<<8)
	}
	for i := range uint32(2048) {
		d.put(firstUserPage+0x20, 0, i)
	}
	for i := range uint32(63) {
		d.put(firstUserPage+0x40, i<<24)
	}
	if got := bells(); got != 1024+4096+2048+63 {
		t.Errorf("of one bell for all that a function can have %d are heard", got)
	}
	for i := range uint32(maxBells) {
		d.put(firstUserPage+0x20, 0, i)
	}
	if got := bells(); got != maxBells {
		t.Errorf("%d bells", got)
	}
	d.put(commandBell, 1)
	d.put(queueLow, uint32(d.queue)|interfaceRestart<<interfaceShift)
	if got := bells(); got != maxBells+2 {
		t.Errorf("no room is left for commands and a restart: %d bells", got)
	}
	n.port.Cable.Delay = 1
	for range 3 {
		n.put(make([]byte, 16<<20))
	}
	if got := len(n.port.Late); got != 2 {
		t.Errorf("%d frames of 16 MiB are on their way", got)
	}
}

func TestDoorbellsThatAreNone(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	_ = d.m.WriteMemory(w.ring, d.request(frame(1, 2, 60)))
	d.says(w.bell+sendIndex, 1)
	d.put(firstUserPage+0xa00, 0)
	d.put(firstUserPage+0x804, w.number<<8) // the second word of another
	d.settle()
	if len(l.cable.out) != 0 {
		t.Error("half a doorbell was enough")
	}

	d.f.Reset(firmware)
	l.nic.mu.Lock()
	d.post(3, message(0x102, 16), 16)
	d.start()
	l.nic.mu.Unlock()
	d.settle()
	if owner := d.m.get(d.queue+3*entrySize+63, 1)[0]; owner&1 == 0 {
		t.Error("a command was done that was rung for before there was a queue")
	}
}

func TestHalfADoorbellBeforeAReset(t *testing.T) {
	d := newLab(t).driver(t, 0)
	d.put(firstUserPage+0x20, 0)
	d.f.Reset(firmware)
	d.look(func(*state) {
		d.put(firstUserPage+0x24, 5)
		d.f.nic.front.Lock()
		defer d.f.nic.front.Unlock()
		if len(d.f.bells) != 0 {
			t.Error("the other half after it rings")
		}
	})
}

// A queue of events that the driver does not empty keeps the old ones, and tells new ones from them the next time round.
func TestEventQueueGoesRound(t *testing.T) {
	const size = 1 << logRing
	d := newLab(t).driver(t, 0).open()
	raise := func(which byte) {
		d.look(func(s *state) { d.f.event(s.EQs[d.eq], eventPort, which, nil) })
	}
	for i := range byte(size + 1) {
		raise(i)
	}
	if e := d.event(0); e[3] != 0 || e[63]&1 != 0 {
		t.Errorf("the first was written over: %x", e)
	}
	d.put(firstUserPage+0x48, d.eq<<24|1)
	d.settle()
	raise(99)
	if e := d.event(size); e[3] != 99 || e[63]&1 != 1 {
		t.Errorf("the first of the next round: %x", e)
	}
}

func TestPagesAreGivenBackOnce(t *testing.T) {
	d := newLab(t).driver(t, 0)
	give := message(0x108, 32)
	give[7] = 1
	with(give, 12, 2)
	d.must(append(give[:16], 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0))
	take := message(0x108, 16)
	take[7] = 2
	with(take, 12, 1)
	for _, want := range []uint64{1 << 16, 2 << 16} {
		if out := d.ask(take, 24); be.Uint32(out[8:]) != 1 || be.Uint64(out[16:]) != want {
			t.Errorf("%x, not the page at %#x", out, want)
		}
	}
	if out := d.ask(take, 24); be.Uint32(out[8:]) != 0 {
		t.Errorf("one more: %x", out)
	}
}

func TestDestroyedPairIsLeftAlone(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open().speak()
	a := d.pair(kindReliable)
	a.open(5, peerIP, peerMAC)
	d.look(func(s *state) {
		_ = d.m.WriteMemory(a.requests+7, []byte{1})
		_ = d.m.WriteMemory(a.requests+3, []byte{opSend})
		d.says(a.bell+sendIndex, 1)
		d.f.wants(s.Pairs[a.number])
		d.f.destroyPair(q(a, 0x501), nil)
		d.f.serve()
	})
	if len(l.cable.out) != 0 {
		t.Error("it sends")
	}
}

func TestDetachLeavesNothing(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	d.f.Quiesce()
	d.submit(w, d.request(frame(1, 2, 60))) // so its doorbell is noted
	d.look(func(*state) { l.nic.port.Arrived = [][]byte{frame(cardMAC, 2, 60)} })
	d.f.Detach()
	d.look(func(s *state) {
		var none state
		none.reset()
		none.Vport.Admin = adminAuto
		if !reflect.DeepEqual(*s, none) {
			t.Errorf("the next machine finds what the driver of the last has made: %+v", *s)
		}
		if len(d.f.bells) != 0 || len(l.nic.port.Arrived) != 0 {
			t.Errorf("it is rung for %v, and gets %d frames", d.f.bells, len(l.nic.port.Arrived))
		}
	})
}

// The other pairs go on with what a shared queue has.
func TestFailedPairLeavesSharedBuffers(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	n, _, bell := d.shared(0x90c, 0)
	a := d.pair(kindReliable, func(c []byte) { pairSource.Put(c, 1); pairShared.Put(c, uint64(n)) })
	a.open(5, peerIP, peerMAC)
	d.says(bell, 1)
	d.must(q(a, 0x507))
	d.look(func(s *state) {
		if s.Shared[n].Taken != 0 || s.CQs[d.cq].Produced != 0 {
			t.Error("it has taken a buffer to give it back")
		}
	})
}

func TestResumeLooksAtTheTime(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open().speak()
	a := d.pair(kindReliable)
	a.open(5, peerIP, peerMAC)
	a.ask(opSend, 0, d.segment(d.m.page(), 4))
	<-l.cable.out
	d.f.Quiesce()
	d.look(func(*state) {
		l.pass(l.nic.next)
		l.nic.expire() // which leaves those alone that are still
	})
	d.f.Resume()
	<-l.cable.out
}

func TestResumeLetsGoWhatIsLate(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	if err := l.nic.DelayFrames(time.Microsecond); err != nil {
		t.Fatal(err)
	}
	d.submit(d.sender(), d.request(frame(1, 2, 60)))
	d.f.Quiesce()
	d.look(func(*state) {
		l.pass(l.nic.next)
		l.nic.expire() // which lets nothing go while the function is still
	})
	if len(l.cable.out) != 0 {
		t.Fatal("a function that is still sends")
	}
	if d.f.Resume(); len(l.cable.out) != 1 {
		t.Error("the frame waits for a tick")
	}
}

func TestCloseFlushesTheFabric(t *testing.T) {
	l := newLab(t)
	l.infiniband(t)
	before := l.fabric.flushes
	if l.close(); l.fabric.flushes != before+1 {
		t.Error("the word to the switch may never leave")
	}
}

func TestDataBeforeThePortIsActive(t *testing.T) {
	d := newLab(t).infiniband(t)
	d.comes(command(infiniband.Connected))
	d.managed(mad(classDirected, methodSet, 0x15, 1, d.settings(linkArmed)...))
	b := d.pair(kindDatagram).over(0)
	b.take(100)
	d.comes(around(infiniband.Route{To: ownLID, From: peerLID}, transport.Header{Opcode: transport.Datagram, Partition: everyone,
		Pair: b.number, QKey: 0x1234, Source: 5}, []byte("early")))
	d.look(func(s *state) {
		if s.Vport.Dropped != 1 || s.CQs[d.cq].Produced != 0 {
			t.Errorf("%d were dropped", s.Vport.Dropped)
		}
	})
}

func TestWhatAPairCannotBe(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	in, _ := d.pairCommand(kindReliable, func(c []byte) { pairLogPage.Put(c, 19) })
	d.wants(in, badParameter)
	a := d.pair(kindReliable)
	d.must(a.move(0x502))
	for _, mtu := range []uint64{0, 6} {
		d.wants(a.move(0x503, func(c []byte) { pairMTU.Put(c, mtu); pathAddress.Put(c, addressIndex) }), badParameter)
	}
	keys := d.pair(kindKeys, func(c []byte) { pairSource.Put(c, 3) })
	keys.open(0, ownIP, cardMAC)
	keys.ask(opSend, 0, d.segment(d.m.page(), 4))
	d.wantEnds(end{keys.number, 0, failedSend, 0, 0, byte(transport.LocalOperation)})
}

func TestOnlyWhatIsRevocableIsRevoked(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	a := d.pair(kindReliable)
	d.look(func(s *state) {
		h, k := s.Pairs[a.number].at(d.f), s.Keys[d.key>>8]
		if h.Invalidate(d.key) || k.Free {
			t.Error("a key that is not")
		}
		if k.Revocable = true; !h.Invalidate(d.key) || !k.Free {
			t.Error("one that is stays")
		}
	})
}

func TestTooManyDestinations(t *testing.T) {
	d := newLab(t).driver(t, 0)
	table := d.table(steering.Receive)
	group := d.group(steering.Receive, table, 0, make([]byte, 64))
	for count, want := range map[int]status{1 << logDestinations: ok, 1<<logDestinations + 1: badParameter} {
		in := message(0x936, entryDestinations+8*count)
		in[16], in[79] = steering.Receive, steering.Forward
		with(with(in, 20, table), 68, group)
		d.wants(with(in, 80, uint32(count)), want)
	}
}
