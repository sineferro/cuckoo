// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"log/slog"
	"reflect"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/sineferro/cuckoo/internal/infiniband"
)

// counterGroup reads a group of the port's counters.
func (d *driver) counterGroup(group byte) []byte {
	d.t.Helper()
	return d.register(0x5008, false, append([]byte{0, 1, 0, group}, make([]byte, 252)...))[8:]
}

// Nothing goes by a port that is down, in either direction, whoever has it down. It is counted, and lost.
func TestFramesAtAPortThatIsDown(t *testing.T) {
	const in, out = 2, 7 // discarded
	off := append([]byte{0, 1, 2, 0}, make([]byte, 12)...)
	on := append([]byte{0, 1, 1, 0}, make([]byte, 12)...)
	for name, way := range map[string]struct{ down, up func(l *lab, d *driver) }{
		"broken": {func(l *lab, _ *driver) { l.nic.BreakPort(true) }, func(l *lab, _ *driver) { l.nic.BreakPort(false) }},
		"unplugged": {func(l *lab, _ *driver) { l.cable.plug(false); l.round() },
			func(l *lab, _ *driver) { l.cable.plug(true); l.round() }},
		"disabled": {func(_ *lab, d *driver) { d.register(0x5006, true, off) },
			func(_ *lab, d *driver) { d.register(0x5006, true, on) }},
	} {
		t.Run(name, func(t *testing.T) {
			l, d, queues := joined(t)
			both := func() {
				l.nic.mu.Lock()
				l.nic.arrive(frame(cardMAC+2, 9, 99))
				l.nic.mu.Unlock()
				d[1].submit(queues[1], d[1].request(frame(9, cardMAC+1, 77)))
				d[1].settle()
			}
			want := func(arrived uint32, left int, lost, unsent uint64) {
				t.Helper()
				d[2].look(func(s *state) {
					if got := s.CQs[d[2].cq].Produced; got != arrived {
						t.Errorf("%d frames have arrived, not %d", got, arrived)
					}
				})
				if got := len(l.cable.out); got != left {
					t.Errorf("%d frames have left, not %d", got, left)
				}
				b := d[0].counterGroup(1)
				if a, b := be.Uint64(b[8*in:]), be.Uint64(b[8*out:]); a != lost || b != unsent {
					t.Errorf("%d and %d were discarded, not %d and %d", a, b, lost, unsent)
				}
			}
			l.round()
			way.down(l, d[0])
			both()
			want(0, 0, 1, 1)
			way.up(l, d[0])
			both()
			want(1, 1, 1, 1)
		})
	}
}

func TestOnlyThePhysicalFunctionSetsTheMTU(t *testing.T) {
	l := newLab(t)
	pf, vf := l.driver(t, 0).open(), l.driver(t, 1).open()
	mtu := func(d *driver, set uint32) uint16 {
		return be.Uint16(d.register(0x5003, set != 0, with(make([]byte, 16), 8, set<<16))[12:])
	}
	if got := mtu(vf, 1522); got != 9022 {
		t.Errorf("a virtual function is told %d", got)
	}
	if got := mtu(pf, 0); got != 9022 {
		t.Errorf("a virtual function has set it to %d", got)
	}
	if mtu(pf, 1522); mtu(vf, 0) != 1522 {
		t.Errorf("the physical one has it %d", mtu(vf, 0))
	}
}

// The counters that a manager reads stay at their end.
func TestShortCountersDoNotGoRound(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	l.nic.AddErrors(1<<16 + 1)
	l.cable.dropped = 1<<16 + 2
	d.look(func(*state) { l.nic.port.Downs = 1<<8 + 3 })
	b := d.counterGroup(0x20)
	if be.Uint16(b) != 0xffff || b[3] != 0xff || be.Uint16(b[4:]) != 0xffff || be.Uint16(b[10:]) != 0xffff {
		t.Errorf("% x", b[:12])
	}
}

// What has not left is of the port, whatever its kind is now, and whichever of its cables has dropped it.
func TestUnsentOfAPortThatChangesItsKind(t *testing.T) {
	l := newLab(t)
	d := l.infiniband(t)
	want := func(want uint64) {
		t.Helper()
		if got := be.Uint64(d.counterGroup(1)[8*7:]); got != want {
			t.Errorf("%d frames, not %d", got, want)
		}
	}
	l.fabric.dropped = 5
	want(5)
	d.agent(mad(classPerformance, methodSet, 0x12, 0, 0, 1, 0xff, 0xff))
	want(0)
	l.fabric.dropped = 6
	d.f.Reset(firmware)
	d.start()
	want(1)
	l.cable.dropped = 2
	want(3)
	b := firmware
	b.InfiniBand = true
	d.f.Reset(b)
	d.start()
	want(3)
}

// What the port has counted goes on over resets, of the function and of the firmware, until the power goes. What somebody has
// broken outlasts that too.
func TestThePortCountsAnewWithThePower(t *testing.T) {
	l := newLab(t)
	d, vf := l.driver(t, 0).open(), l.driver(t, 1)
	w := d.sender()
	l.round() // which finds the link up
	d.submit(w, d.request(frame(1, 2, 60)))
	d.settle()
	l.nic.AddErrors(1)
	l.nic.BreakPort(true)
	d.submit(w, d.request(frame(1, 2, 60)))
	d.settle()
	l.nic.LoseFrames(4, 5)
	l.nic.FailSends(3)
	if err := l.nic.DelayFrames(time.Millisecond); err != nil {
		t.Fatal(err)
	}
	broken := l.nic.Faults()
	counted := func() (p port, unsent uint64) {
		d.look(func(*state) { p, unsent = l.nic.port, l.nic.unsent() })
		p.Link = link{}
		return p, unsent
	}
	d.look(func(*state) {
		l.cable.dropped, l.fabric.dropped = 3, 4
		p := &l.nic.port
		p.Received, p.Sizes, p.Lost, p.TooLong, p.Unfinished = traffic{{1, 60}}, [10]uint64{1}, 1, 1, 1
	})
	before, unsent := counted()
	if before.Sent == (traffic{}) || before.Errors != 1 || before.Downs != 1 || unsent != 1+3+4 {
		t.Fatalf("%+v, and %d have not left", before, unsent)
	}
	for name, reset := range map[string]func(){
		"a reset":                         func() { d.f.Reset(firmware) },
		"the start of a virtual function": func() { vf.f.Start(firmware) },
		"a restart of the firmware": func() {
			d.put(queueLow, interfaceRestart<<interfaceShift)
			d.settle()
		},
	} {
		reset()
		if after, n := counted(); n != unsent || !reflect.DeepEqual(after, before) {
			t.Errorf("after %s the port has %+v, not %+v", name, after, before)
		}
	}
	d.f.Start(firmware)
	after, n := counted()
	after.Excused = 0
	want := port{
		MTU: maxMTU, Broken: true, LoseAfter: 4, LoseFrames: 5, Delay: uint64(time.Millisecond),
	}
	if n != 0 || !reflect.DeepEqual(after, want) || l.nic.Faults() != broken {
		t.Errorf("with new power the port has %+v, not %+v, and %d have not left", after, want, n)
	}
	d.f.Reset(firmware)
	if _, n := counted(); n != 0 {
		t.Errorf("%d are back after a reset", n)
	}
}

// Whether there is somebody at the other end is known before the first tick.
func TestPortThatWasJustMade(t *testing.T) {
	l := newLab(t)
	c := l.nic.Config
	c.Wire = &cable{unplugged: true}
	n := New(c)
	defer n.Close()
	if got := n.Port(); got != (Port{}) {
		t.Errorf("without a cable: %+v", got)
	}
	if got := l.nic.Port(); got != (Port{Up: true, Connected: true}) {
		t.Errorf("with one: %+v", got)
	}
	if l.infiniband(t); l.nic.Port() != (Port{}) {
		t.Errorf("of the other kind, without a switch: %+v", l.nic.Port())
	}
}

// The log has each state that the link of an InfiniBand port comes to, but of one that flaps no more than one in a second.
func TestLogOfTheLink(t *testing.T) {
	l := newLab(t)
	var log bytes.Buffer
	l.nic.Log = slog.New(slog.NewTextHandler(&log, nil))
	d := l.infiniband(t)
	want := func(states ...string) {
		t.Helper()
		var got []string
		for _, m := range regexp.MustCompile(`level=INFO msg="the InfiniBand port has another state" state=(\S+)`).
			FindAllStringSubmatch(log.String(), -1) {
			got = append(got, m[1])
		}
		if !slices.Equal(got, states) {
			t.Errorf("the log has %q, not %q", got, states)
		}
		log.Reset()
	}
	d.tick(0)
	want("down")
	d.left()
	d.tick(2)
	want()
	d.left()
	d.active()
	want("initializing")
	d.tick(0.5)
	want()
	d.tick(0.6)
	want("active")
	d.tick(1)
	for range 100 {
		d.comes(command(infiniband.Shutdown))
		d.comes(command(infiniband.Connected))
	}
	want("down")
	d.tick(1.1)
	want("initializing")
	d.f.Reset(l.nic.functions[0].boot)
	d.tick(1.1)
	want("down")
	d.tick(9)
	want()
}

// Frames that the cable has dropped are counted once, and those that somebody wants to forget never, whatever cable is next.
func TestDroppedFramesAfterASnapshot(t *testing.T) {
	d := newLab(t).infiniband(t).active()
	d.lab.fabric.dropped = 5
	d.agent(mad(classPerformance, methodSet, 0x12, 0, 0, 1, 0xff, 0xff))
	d.lab.fabric.dropped = 8
	d.f.Quiesce()
	b, err := d.f.Save()
	if err != nil {
		t.Fatal(err)
	}
	for _, already := range []uint64{0, 100} {
		l := newLab(t)
		l.fabric.dropped = already
		other := l.driver(t, 0)
		other.f.Quiesce()
		if err := other.f.Load(b); err != nil {
			t.Fatal(err)
		}
		l.fabric.dropped++
		if got := l.nic.unsent(); got != 4 {
			t.Errorf("%d frames, not 4", got)
		}
	}
	if got := d.f.nic.unsent(); got != 3 {
		t.Errorf("%d frames where it was saved", got)
	}
}

func TestLink(t *testing.T) {
	l := newLab(t)
	pf, vf := l.driver(t, 0).open(), l.driver(t, 1).open()
	up := func(d *driver) bool { return d.ask(message(0x750, 16), 16)[15]&1 == 1 }
	l.round()
	if e := pf.event(0); e[1] != eventPort || e[3] != 4 || e[40] != 1<<4 || !up(pf) {
		t.Errorf("link up: event %x", e)
	}
	force := with(message(0x751, 16), 4, ofSwitch)
	with(force, 8, 1<<31|1)
	force[15] = adminUp << 4
	pf.must(force)
	vf.wants(force, badParameter)
	l.cable.plug(false)
	l.round()
	if e := pf.event(1); e[1] != eventPort || e[3] != 1 || up(pf) || !up(vf) {
		t.Errorf("unplugged: event %x, link %v and %v", e, up(pf), up(vf))
	}
	l.cable.plug(true)
	l.round()
	force[15] = adminDown << 4
	if pf.must(force); !up(pf) || up(vf) {
		t.Error("a virtual link that was forced down is up")
	}
	l.nic.BreakPort(true)
	if up(pf) || l.nic.Port() != (Port{Connected: true}) {
		t.Error("a broken port is up")
	}
	l.nic.BreakPort(false)
	off := append([]byte{0, 1, 2, 0}, make([]byte, 12)...)
	vf.register(0x5006, true, off)
	if !up(pf) {
		t.Error("a virtual function has switched the port off")
	}
	pf.register(0x5006, true, off)
	if up(pf) {
		t.Error("a port that was switched off is up")
	}
}

func TestPortRegisters(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	l.nic.mu.Lock()
	l.nic.port.Unplugged = false
	l.nic.mu.Unlock()
	if b := d.register(0x5004, false, append([]byte{0, 1, 0, 4}, make([]byte, 60)...)); be.Uint32(b[8:]) != 1<<16 ||
		be.Uint32(b[32:]) != 1<<16 {
		t.Errorf("speed %x", b)
	}
	if b := d.register(0x5002, false, make([]byte, 64)); b[3] != 4 || b[17] != 3 {
		t.Errorf("lanes %x", b)
	}
	d.register(0x5003, true, with(make([]byte, 16), 8, (1500+22)<<16))
	if b := d.register(0x5003, false, make([]byte, 16)); be.Uint16(b[4:]) != 9022 || be.Uint16(b[12:]) != 1522 {
		t.Errorf("MTU %x", b)
	}
	l.nic.mu.Lock()
	l.nic.arrive(frame(cardMAC, 2, 1518))
	l.nic.arrive(frame(cardMAC, 2, 1519))
	l.nic.mu.Unlock()
	l.nic.AddErrors(7)
	d.submit(d.sender(), d.request(frame(0xffffffffffff, 2, 60)))
	d.settle()
	b := d.register(0x5008, false, append([]byte{0, 1, 0, 0}, make([]byte, 252)...))
	for at, want := range map[int]uint64{0: 1, 1: 1, 2: 7, 4: 64, 5: 1518 + 4, 7: 1, 12: 1} {
		if got := be.Uint64(b[8+8*at:]); got != want {
			t.Errorf("counter %d is %d, not %d", at, got, want)
		}
	}
	l.nic.mu.Lock()
	for _, size := range []int{42, 60, 61, 123, 124, 1514} {
		l.nic.arrive(frame(cardMAC, 2, size))
	}
	l.nic.mu.Unlock()
	b = d.register(0x5008, false, append([]byte{0, 1, 0, 2}, make([]byte, 252)...))
	for at, want := range map[int]uint64{1: 1522 + 46 + 64 + 65 + 127 + 128 + 1518, 11: 2, 12: 2, 13: 1, 16: 1, 17: 1} {
		if got := be.Uint64(b[8+8*at:]); got != want {
			t.Errorf("counter %d of sizes is %d, not %d", at, got, want)
		}
	}
	l.cable.dropped = 3
	if b := d.register(0x5008, false, append([]byte{0, 1, 0, 1}, make([]byte, 252)...)); be.Uint64(b[8+8*7:]) != 3 {
		t.Errorf("%d frames have not left", be.Uint64(b[8+8*7:]))
	}
	in := message(0x805, 16+80)
	d.wants(with(in, 8, 0x9061), badParameter) // is refused by what is behind it
}

func TestNames(t *testing.T) {
	d := newLab(t).driver(t, 0)
	register := func(set uint16, text string) []byte {
		in := with(message(0x805, 16+64), 8, 0x6001)
		be.PutUint16(in[6:], set)
		copy(in[16:], text)
		return d.ask(in, 16+64)[16:]
	}
	register(0, "a machine")
	if got := register(1, ""); string(got[:10]) != "a machine\x00" {
		t.Errorf("%q", got)
	}
	if out := d.ask(message(0x765, 16), 20); be.Uint16(out[18:]) != everyone {
		t.Errorf("partition %x", out[16:])
	}
}
