// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"encoding/gob"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/cuckoo/internal/infiniband"
	"github.com/sineferro/cuckoo/internal/transport"
)

const (
	whole = 280 // bytes that a packet of a SEND counts, with all of the MTU in it
	ms    = uint64(time.Millisecond)
)

// may has the switch say how much the port may have sent.
func (d *driver) may(total uint64) { d.comes(infiniband.Total(infiniband.Credit, total, ownGUID)) }

// works has the adapter do all that it can do now, and gives the packets that have left.
func (d *driver) works() []infiniband.Packet {
	d.t.Helper()
	for range 1 << 12 {
		if !d.lab.nic.turn() {
			return d.left()
		}
	}
	d.t.Fatal("its work has no end")
	return nil
}

func (d *driver) wantSent(packets int, total uint64) {
	d.t.Helper()
	all := d.works()
	bytes := uint64(0)
	for _, p := range all {
		bytes += infiniband.Size(p.Global != nil, len(p.Payload))
	}
	if len(all) != packets || bytes != total {
		d.t.Errorf("%d packets of %d bytes have left, not %d of %d", len(all), bytes, packets, total)
	}
}

func (d *driver) wantTold(want ...uint64) {
	d.t.Helper()
	d.left()
	if !slices.Equal(d.told, want) {
		d.t.Errorf("it says that it has sent %d, not %d", d.told, want)
	}
	d.told = nil
}

// after has so much time pass, and the alarm go off if it was set for then.
func (d *driver) after(ns uint64) {
	n := d.lab.nic
	n.mu.Lock()
	defer n.mu.Unlock()
	if d.lab.pass(n.timer() + ns); n.next != 0 && n.next <= n.timer() {
		n.expire()
	}
}

// limited gives a driver whose port is active and may send so much, and a connection of it to another card.
func (l *lab) limited(t testing.TB, may uint64) (*driver, *testPair) {
	d := l.infiniband(t).active()
	d.may(may)
	q := d.pair(kindReliable).over(0x4242, lidOption(peerLID))
	d.works()
	d.told = nil
	return d, q
}

// sends has a pair send a message of so many whole packets.
func (q *testPair) sends(packets int) { q.ask(opSend, 0, q.d.segment(0, packets*256)) }

// datagram has one send a datagram to another card, of 32 bytes and what it carries.
func (q *testPair) datagram(pair uint32, size int) {
	q.ask(opSend, 0, onFabric(0x1234, pair, peerLID, nil), q.d.segment(0, size))
}

func TestSaysWhatItHasSent(t *testing.T) {
	d := newLab(t).infiniband(t)
	d.wantTold()
	d.active()
	d.wantTold(0)
	d.comes(command(infiniband.Connected))
	d.wantTold(0)
	q := d.pair(kindReliable).over(0x4242, lidOption(peerLID))
	datagrams := d.pair(kindDatagram).over(0)
	q.ask(opSend, 0, d.segment(0, 300)) // of two packets
	datagrams.ask(opSend, 0, onFabric(0x1234, indexMask, 0xc003, &firstGID), d.segment(0, 1))
	datagrams.datagram(management, 100)
	datagrams.ask(opSend, 0, onFabric(0x1234, 5, ownLID, nil), d.segment(0, 100)) // which does not leave
	d.wantSent(4, whole+68+76+132)
	d.comes(command(infiniband.Connected))
	d.wantTold(whole + 68 + 76)
}

// What does not fit waits where its program sees it, and all behind it on the link too.
func TestHoldsBackWhatDoesNotFit(t *testing.T) {
	d, q := newLab(t).limited(t, 3*whole)
	datagrams := d.pair(kindDatagram).over(0)
	q.sends(10)
	d.wantSent(3, 3*whole)
	d.may(4*whole - 1)
	d.wantSent(0, 0)
	datagrams.datagram(5, 4) // which would fit
	d.wantSent(0, 0)
	d.may(4 * whole)
	d.wantSent(1, whole)
	d.may(whole) // lower than what was sent
	d.wantSent(0, 0)
	if got := peek(d, func(s *state) uint32 { return s.CQs[d.cq].Produced }); got != 0 {
		t.Errorf("%d requests have ended, and nothing was sent of them", got)
	}
	d.may(10*whole + 36)
	d.wantSent(7, 6*whole+36)
	d.wantEnds(end{datagrams.number, 0, completeSend, 0, 0, 0})
	q.sends(100)
	d.may(infiniband.NoLimit)
	d.wantSent(100, 100*whole)
}

// Nothing is lost, there twice or out of order for having waited.
func TestOrderOfWhatWaited(t *testing.T) {
	d, q := newLab(t).limited(t, 0)
	datagrams := d.pair(kindDatagram).over(0)
	next := map[uint32]uint32{0x4242: 100, 5: peek(d, func(s *state) uint32 { return s.Pairs[datagrams.number].Link.Next })}
	q.sends(9)
	for range 9 {
		datagrams.datagram(5, 256-8)
	}
	for total := range uint64(20) {
		d.may(total * whole)
		for _, p := range d.works() {
			h, _, _ := transport.Parse(p.Payload)
			if h.PSN != next[h.Pair] {
				t.Errorf("packet %d for %#x, not %d", h.PSN, h.Pair, next[h.Pair])
			}
			next[h.Pair]++
		}
	}
	if next[0x4242] != 109 || next[5] < 9 || len(d.ends(9)) != 9 {
		t.Errorf("the next would be %d", next)
	}
}

// What is for a manager, or for the port itself, does not go by credits.
func TestGoesWithoutCredits(t *testing.T) {
	d, q := newLab(t).limited(t, 0)
	a, b := d.pair(kindReliable), d.pair(kindReliable)
	a.over(b.number, lidOption(ownLID))
	b.over(a.number, lidOption(ownLID))
	datagrams := d.pair(kindDatagram).over(0)
	q.sends(1)
	d.wantSent(0, 0)
	datagrams.datagram(management, 100)
	d.wantSent(1, 132)
	b.take(1000)
	a.ask(opSend, 0, d.segment(0, 700))
	d.wantSent(0, 0)
	d.wantEnds(end{datagrams.number, 0, completeSend, 0, 0, 0}, end{a.number, 0, completeSend, 700, 0, 0},
		end{b.number, 0, completeReceive, 700, 0, 0})
	if d.managed(mad(classDirected, methodGet, 0x15, 1)) == nil {
		t.Error("a manager has no answer")
	}
	// The answer to one who asks by a pair that is no manager's counts, and cannot wait.
	h := transport.Header{Opcode: transport.Datagram, Partition: everyone, Pair: management, QKey: managementQKey, Source: 5}
	ask := around(infiniband.Route{To: ownLID, From: peerLID}, h, mad(classPerformance, methodGet, 0x12, 0, 0, 1))
	before := d.dropped()
	d.comes(ask)
	d.wantSent(0, 0)
	d.may(whole + 288)
	d.wantSent(1, whole)
	d.comes(ask)
	d.wantSent(1, 288)
	if got := d.dropped() - before; got != 1 {
		t.Errorf("%d answers count as dropped", got)
	}
}

func TestCreditThatIsLost(t *testing.T) {
	d, q := newLab(t).limited(t, whole)
	d.after(9000 * ms) // in which there was nothing to hold back, so nothing is missed
	q.sends(3)
	d.wantSent(1, whole)
	d.wantTold()
	d.after(10*ms - 1)
	d.wantTold()
	for range 3 {
		d.after(1)
		d.wantTold(whole)
		d.after(10*ms - 1)
		d.wantTold()
	}
	d.may(2 * whole)
	d.wantSent(1, whole)
	d.after(10 * ms)
	d.wantTold(2 * whole)
	d.may(3 * whole)
	d.wantSent(1, whole)
	d.after(100 * ms)
	d.wantTold()
}

// Who gives no credits any more has no limit, until there is one again.
func TestCreditsThatEnd(t *testing.T) {
	l := newLab(t)
	d, q := l.limited(t, 0)
	var log bytes.Buffer
	l.nic.Log = slog.New(slog.NewTextHandler(&log, nil))
	warned := func(want int) {
		t.Helper()
		if got := strings.Count(log.String(), "level=WARN msg=\"the switch does not say"); got != want {
			t.Errorf("it warned %d times, not %d: %s", got, want, &log)
		}
	}
	q.sends(1)
	d.wantSent(0, 0)
	wait := func(ns uint64) {
		for ; ns > 10*ms; ns -= 10 * ms {
			d.after(10 * ms)
		}
		d.after(ns)
	}
	wait(2999 * ms)
	d.may(whole - 1)
	d.wantSent(0, 0)
	wait(3000*ms - 1)
	d.wantSent(0, 0)
	warned(0)
	d.after(1)
	d.wantSent(1, whole)
	warned(1)
	q.sends(1)
	d.wantSent(1, whole)
	d.told = nil
	d.after(1000 * ms)
	d.wantSent(2, 2*whole) // again, as nobody has answered
	d.wantTold()
	warned(1)
	d.may(4 * whole)
	q.sends(1)
	d.wantSent(0, 0)
	wait(3000 * ms)
	warned(2)
}

// With the link goes the limit, and what waited is lost as all is on a link that is down.
func TestLimitGoesWithTheLink(t *testing.T) {
	for name, falls := range map[string]func(d *driver){
		"shutdown":     func(d *driver) { d.comes(command(infiniband.Shutdown)) },
		"disconnected": func(d *driver) { d.comes(command(infiniband.Disconnected)) },
		"broken":       func(d *driver) { d.lab.nic.BreakPort(true); d.lab.nic.BreakPort(false) },
	} {
		t.Run(name, func(t *testing.T) {
			d, _ := newLab(t).limited(t, 35)
			datagrams := d.pair(kindDatagram).over(0)
			datagrams.datagram(5, 4)
			d.wantSent(0, 0)
			falls(d)
			d.wantSent(0, 0)
			d.wantEnds(end{datagrams.number, 0, completeSend, 0, 0, 0})
			d.look(func(*state) {
				if got := d.lab.nic.port.Unsent; got != 1 {
					t.Errorf("%d packets are lost", got)
				}
			})
			d.may(0) // which was on its way
			d.active()
			d.wantTold(0)
			datagrams.datagram(5, 4)
			d.wantSent(1, 36)
			d.may(0)
			datagrams.datagram(5, 4)
			d.wantSent(0, 0)
		})
	}
}

// On a link that is there and not active a packet is lost at once, and no credit would help it.
func TestNoWaitWhereTheLinkIsNotActive(t *testing.T) {
	d, _ := newLab(t).limited(t, 0)
	d.pair(kindDatagram).over(0).datagram(5, 4)
	d.wantSent(0, 0)
	d.managed(mad(classDirected, methodSet, 0x15, 1, d.settings(linkDown)...)) // it trains again, and keeps its limit
	d.wantSent(0, 0)
	d.look(func(s *state) {
		if lost, ended := d.lab.nic.port.Unsent, s.CQs[d.cq].Produced; lost != 1 || ended != 1 {
			t.Errorf("%d packets are lost, and %d requests have ended", lost, ended)
		}
	})
}

// A port that starts anew counts anew, and waits for nothing.
func TestResetWhileItWaits(t *testing.T) {
	l := newLab(t)
	d, q := l.limited(t, whole)
	q.sends(2)
	d.wantSent(1, whole)
	b := firmware
	b.InfiniBand = true
	d.f.Reset(b)
	d.after(100 * ms)
	d.wantTold()
	d.start()
	d.open().active()
	d.wantTold(0)
	d.pair(kindReliable).over(0x4242, lidOption(peerLID)).sends(2)
	d.wantSent(2, 2*whole)
}

// However the credits come, those who send share them.
func TestShareOfTheCredits(t *testing.T) {
	const packets, to = 96, 0x1000
	type sender func(d *driver, to uint32) (more func()) // more is for what its queue had no room for
	requests := func(d *driver, to uint32) func() {
		d.pair(kindReliable).over(to, lidOption(peerLID)).sends(packets)
		return func() {}
	}
	answers := func(d *driver, to uint32) func() {
		q := d.pair(kindReliable).over(to, lidOption(peerLID))
		d.comes(around(infiniband.Route{To: ownLID, From: peerLID}, transport.Header{Opcode: 0xc, Partition: everyone,
			Pair: q.number, PSN: 100, Key: d.key, Size: packets * 256}, nil))
		return func() {}
	}
	datagrams := func(d *driver, to uint32) func() {
		q := d.pair(kindDatagram).over(0)
		more := func() {
			sent := peek(d, func(s *state) uint32 { return uint32(s.Pairs[q.number].Sent) })
			for q.asked-sent < 1<<logRing {
				q.datagram(to, 256-8)
			}
		}
		more()
		return more
	}
	for name, senders := range map[string][2]sender{
		"requests":  {requests, requests},
		"answers":   {answers, answers},
		"datagrams": {datagrams, requests},
	} {
		for _, each := range []uint64{1, 7, 24, 31} { // packets that the switch allows at a time
			t.Run(name, func(t *testing.T) {
				d, _ := newLab(t).limited(t, 0)
				first, second := senders[0](d, to), senders[1](d, to+1)
				var sent [2]int
				for i := uint64(1); i*each <= 48; i++ {
					d.may(i * each * 284)
					for _, p := range d.works() {
						h, _, _ := transport.Parse(p.Payload)
						sent[h.Pair-to]++
					}
					if apart := sent[0] - sent[1]; apart > burst || apart < -burst {
						t.Fatalf("%d and %d packets have left, of %d at a time", sent[0], sent[1], each)
					}
					first()
					second()
				}
				if sent[0]+sent[1] < 24 {
					t.Errorf("%d and %d packets have left", sent[0], sent[1])
				}
			})
		}
	}
}

// A pair that ends while it waits holds up nobody.
func TestEndOfAPairThatWaits(t *testing.T) {
	for name, ends := range map[string]uint16{"destroyed": 0x501, "reset": 0x50a, "failed": 0x507} {
		t.Run(name, func(t *testing.T) {
			d, q := newLab(t).limited(t, 0)
			other := d.pair(kindReliable).over(0x4343, lidOption(peerLID))
			q.sends(1)
			d.wantSent(0, 0)
			other.sends(1)
			d.wantSent(0, 0)
			d.must(with(message(ends, 16), 8, q.number))
			d.may(whole)
			if all := d.works(); len(all) != 1 || be.Uint32(all[0].Payload[4:]) != 0x4343 {
				t.Errorf("%+v", all)
			}
			d.after(10 * ms)
			d.wantTold()
		})
	}
}

// A card that waits goes on where it is loaded: it holds back what it may not send, and asks its switch.
func TestSnapshotWhileItWaits(t *testing.T) {
	l := newLab(t)
	d, q := l.limited(t, 2*whole)
	q.sends(5)
	d.wantSent(2, 2*whole)
	d.f.Quiesce()
	d.after(5000 * ms) // which is no time that the switch was silent
	d.wantTold()
	b, err := d.f.Save()
	if err != nil {
		t.Fatal(err)
	}
	d.f.Resume()
	other := newLab(t).driver(t, 0)
	other.f.Attach(d.m)
	other.f.Quiesce()
	if err := other.f.Load(b); err != nil {
		t.Fatal(err)
	}
	other.f.Resume()
	for name, d := range map[string]*driver{"the same": d, "another": other} {
		d.wantSent(0, 0)
		d.after(10 * ms)
		d.wantTold(2 * whole)
		d.may(3 * whole)
		if all := d.works(); len(all) != 1 || be.Uint32(all[0].Payload[8:])&indexMask != 102 {
			t.Errorf("%s: %+v", name, all)
		}
	}
}

// A state from before there were credits has no limit in it.
func TestStateOfTheVersionBefore(t *testing.T) {
	d, q := newLab(t).limited(t, 0)
	q.sends(1)
	d.wantSent(0, 0)
	d.f.Quiesce()
	good, err := d.f.Save()
	if err != nil {
		t.Fatal(err)
	}
	of := func(version int) []byte {
		var s saved
		if err := gob.NewDecoder(bytes.NewReader(good)).Decode(&s); err != nil {
			t.Fatal(err)
		}
		s.Version, s.Physical.Port.Link.Credits = version, credits{}
		var b bytes.Buffer
		if err := gob.NewEncoder(&b).Encode(s); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	if err := d.f.Check(of(7)); !errors.Is(err, ErrState) {
		t.Errorf("one before that: %v", err)
	}
	if err := d.f.Load(of(8)); err != nil {
		t.Fatal(err)
	}
	d.f.Resume()
	d.wantSent(1, whole)
}

// What is late by a fault has not left yet, and has its credits all the same.
func TestCreditsOfLateFrames(t *testing.T) {
	d, q := newLab(t).limited(t, 3*whole)
	if err := d.lab.nic.DelayFrames(time.Millisecond); err != nil {
		t.Fatal(err)
	}
	q.sends(5)
	d.wantSent(0, 0)
	d.comes(command(infiniband.Connected))
	d.wantTold(0)
	d.after(1 * ms)
	d.wantSent(3, 3*whole)
	d.comes(command(infiniband.Connected))
	d.wantTold(3 * whole)
}
