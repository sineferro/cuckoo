// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"github.com/sineferro/cuckoo/internal/steering"
)

// changes is the command by which a function sets the list of its unicast addresses to one.
func changes(to uint64) []byte {
	in := message(0x755, 512+8)
	with(in, 12, 1<<2)
	in[vportContext+243] = 1
	be.PutUint64(in[512:], to)
	return in
}

// The physical function hears of a change once it can, and once only.
func TestChangeWhileNobodyListens(t *testing.T) {
	for name, c := range map[string]struct{ stop, goOn func(pf, vf *driver) }{
		"still": {
			func(pf, _ *driver) { pf.f.Quiesce() },
			func(pf, _ *driver) { pf.f.Resume() },
		},
		"saved": {
			func(pf, _ *driver) { pf.f.Quiesce() },
			func(pf, vf *driver) {
				vf.f.Quiesce()
				first, err := pf.f.Save()
				second, err2 := vf.f.Save()
				if err := errors.Join(err, err2); err != nil {
					t.Fatal(err)
				}
				pf.f.Reset(firmware)
				if err := errors.Join(pf.f.Load(first), vf.f.Load(second)); err != nil {
					t.Fatal(err)
				}
				vf.f.Resume()
				pf.f.Resume()
			},
		},
		"not the bus's master": {
			func(pf, _ *driver) { pf.f.Master(false) },
			func(pf, _ *driver) { pf.f.Master(true) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			pf, vf := l.driver(t, 0).open(), l.driver(t, 1).open()
			in := with(with(message(0x755, 512), 8, 1<<31|1), 12, 1<<5)
			pf.must(with(in, vportContext+4, 1<<31|1))
			c.stop(pf, vf)
			vf.must(changes(cardMAC + 1))
			vf.must(changes(cardMAC + 2))
			if e := pf.event(0); e[1] != 0 {
				t.Errorf("its memory is written to: %x", e)
			}
			c.goOn(pf, vf)
			pf.settle()
			if e, next := pf.event(0), pf.event(1); e[1] != eventVport || e[35] != 1 || next[1] != 0 {
				t.Errorf("events %x and %x", e, next)
			}
		})
	}
}

// Linux's driver hears of a change, reads the lists, and then asks for the next event. One that comes in between is told then.
func TestChangeBeforeTheNextArming(t *testing.T) {
	l := newLab(t)
	pf, vf := l.driver(t, 0).open(), l.driver(t, 1).open()
	arm := func() {
		in := with(with(message(0x755, 512), 8, 1<<31|1), 12, 1<<5)
		pf.must(with(in, vportContext+4, 1<<31|1))
	}
	events := func() (n int) {
		pf.settle()
		for i := range 4 {
			if pf.event(i)[1] == eventVport {
				n++
			}
		}
		return n
	}
	vf.must(changes(cardMAC + 1)) // nobody has asked yet
	arm()
	if n := events(); n != 0 {
		t.Errorf("%d events of what was before the first arming", n)
	}
	vf.must(changes(cardMAC + 2))
	vf.must(changes(cardMAC + 3))
	if n := events(); n != 1 {
		t.Errorf("%d events of one arming", n)
	}
	arm()
	if n := events(); n != 2 {
		t.Errorf("%d events after the second arming, not 2", n)
	}
	arm()
	if n := events(); n != 2 {
		t.Errorf("%d events though nothing has changed since", n)
	}
}

// With only one of the two GUIDs asked for, that one counts.
func TestGUIDs(t *testing.T) {
	l := newLab(t)
	pf, vf := l.driver(t, 0), l.driver(t, 1)
	for which, want := range map[uint32]uint64{1 << 8: 0x11, 1 << 9: 0x22, 1<<8 | 1<<9: 0x22} {
		in := with(with(message(0x755, 512), 8, 1<<31|1), 12, which)
		be.PutUint64(in[vportContext+48:], 0x11) // of the port
		be.PutUint64(in[vportContext+56:], 0x22) // of the node
		pf.must(in)
		if out := vf.ask(message(0x754, 16), 16+256); be.Uint64(out[16+56:]) != want {
			t.Errorf("asked for %#x it has %x", which, out[16+48:][:16])
		}
	}
}

// Where one rule leads to a function and to a table that drops, the function has its frame.
func TestDropsBesideAFunction(t *testing.T) {
	l := newLab(t)
	pf, vf := l.driver(t, 0).open(), l.driver(t, 1).open()
	in := vf.receiver()
	vf.steer(in, 0)
	vf.buffers(in, 1, 100)
	drops := pf.table(steering.Switch)
	drop := message(0x936, entryDestinations)
	drop[16], drop[79] = steering.Switch, steering.Drop
	pf.must(with(with(drop, 20, drops), 68, pf.group(steering.Switch, drops, 0, nil)))
	w := pf.sender()
	pf.submit(w, pf.request(frame(1, cardMAC, 60)))
	pf.settle()
	if n := len(l.cable.out); n != 0 {
		t.Errorf("%d frames that were to be dropped went out", n)
	}
	both := pf.table(steering.Switch)
	pf.rule(steering.Switch, both, pf.group(steering.Switch, both, 0, nil), 0, 0, nil,
		to(steering.ToPort, 1), to(steering.ToTable, drops))
	pf.submit(w, pf.request(frame(1, cardMAC, 61)))
	pf.settle()
	if c := vf.completion(0); be.Uint32(c[44:]) != 61 || len(l.cable.out) != 0 {
		t.Errorf("%d went out, completion %x", len(l.cable.out), c)
	}
}

// What cannot leave or come in is lost and counted, and a function whose link is forced down hears nobody.
func TestTrafficWithoutALink(t *testing.T) {
	l, d, out := joined(t)
	vf := d[1]
	sends := func(to uint64) {
		d[0].submit(out[0], d[0].request(frame(to, cardMAC, 60)))
		d[0].settle()
	}
	received := func() (n uint64) {
		vf.look(func(s *state) { n, _ = s.Vport.Received.all() })
		return n
	}
	force := with(with(message(0x751, 16), 4, ofSwitch), 8, 1<<31|1)
	for _, c := range []struct {
		admin byte
		want  uint64
	}{{adminDown, 0}, {adminUp, 1}, {adminDown, 1}, {adminAuto, 2}} {
		force[15] = c.admin << 4
		d[0].must(force)
		if sends(cardMAC + 1); received() != c.want {
			t.Errorf("with its link set to %d the function has %d frames, not %d", c.admin, received(), c.want)
		}
	}
	l.nic.BreakPort(true)
	sends(9)
	l.nic.mu.Lock()
	l.nic.arrive(frame(cardMAC+1, 9, 60))
	l.nic.mu.Unlock()
	if n := len(l.cable.out); n != 0 || received() != 2 {
		t.Errorf("through a port that is down %d frames went out, and %d came in", n, received()-2)
	}
	b := d[0].register(0x5008, false, append([]byte{0, 1, 0, 1}, make([]byte, 252)...))
	if lost, unsent := be.Uint64(b[8+8*2:]), be.Uint64(b[8+8*7:]); lost != 1 || unsent != 1 {
		t.Errorf("%d are counted as lost, and %d as not sent", lost, unsent)
	}
	l.nic.BreakPort(false)
	if sends(9); len(l.cable.out) != 1 {
		t.Error("nothing goes out once the port is up again")
	}
}

func TestPortIsOnlyOneFunctions(t *testing.T) {
	l := newLab(t)
	pf, vf := l.driver(t, 0), l.driver(t, 1)
	off := with(message(0x751, 16), 4, ofUplink)
	vf.wants(off, badParameter)
	if !l.nic.Port().Up {
		t.Error("a virtual function has switched the port off")
	}
	if pf.must(off); l.nic.Port().Up {
		t.Error("the physical one has not")
	}
}

func TestSwitch(t *testing.T) {
	l, d, out := joined(t)
	got := func(i int) []uint16 { // the lengths of what it has received
		var sizes []uint16
		for j := range 1 << logRing {
			if c := d[i].completion(j); c[63]>>4 == completeReceive && be.Uint16(c[46:]) != 0 {
				sizes = append(sizes, be.Uint16(c[46:]))
			}
		}
		return sizes
	}
	send := func(from int, to uint64, size int) {
		d[from].submit(out[from], d[from].request(frame(to, uint64(cardMAC+from), size)))
		d[from].settle()
	}
	send(1, cardMAC+2, 61)
	send(2, cardMAC, 62)
	send(0, cardMAC+1, 63)
	if n := len(l.cable.out); n != 0 {
		t.Errorf("%d frames between functions went out", n)
	}
	send(1, 0xffffffffffff, 64)
	if f := <-l.cable.out; len(f) != 64 {
		t.Errorf("went out: %x", f)
	}
	send(1, 0x020000000099, 65)
	if f := <-l.cable.out; len(f) != 65 {
		t.Errorf("went out: %x", f)
	}
	for i, want := range [][]uint16{{62, 64}, {63}, {61, 64}} {
		if g := got(i); !slices.Equal(g, want) {
			t.Errorf("function %d received %v, not %v", i, g, want)
		}
	}
	c := d[0].ask(with(message(0x770, 32), 8, 1<<31|1), 528)
	if received, sent := be.Uint64(c[144:]), be.Uint64(c[128:]); received != 1 || sent != 1 {
		t.Errorf("function 1 received %d and sent %d", received, sent) // of which one is a broadcast and two are not
	}
}

func TestVirtualPort(t *testing.T) {
	l := newLab(t)
	pf, vf := l.driver(t, 0).open(), l.driver(t, 1).open()
	in := message(0x755, 512)
	with(with(in, 8, 1<<31|1), 12, 1<<3|1<<5)
	c := in[vportContext:]
	with(c, 4, 1<<31|1) // one event, of a change of unicast addresses
	be.PutUint64(c[244:], 0x02000000aa01)
	pf.must(in)
	if out := vf.ask(message(0x754, 16), 16+256+64); be.Uint64(out[16+244:]) != 0x02000000aa01 {
		t.Errorf("the function finds the address %x", out[16+244:][:8])
	}
	vf.wants(in, badParameter)
	own := bytes.Clone(in)
	vf.wants(with(own, 8, 0), badParameter) // nor may it choose its own address
	list := message(0x755, 512+8)
	with(list, 12, 1<<2)
	list[vportContext+243] = 1
	be.PutUint64(list[512:], 0x02000000aa02)
	vf.must(list)
	vf.must(list)
	if e, next := pf.event(0), pf.event(1); e[1] != eventVport || e[35] != 1 || next[1] != 0 {
		t.Errorf("events %x and %x", e, next)
	}
	out := pf.ask(with(message(0x754, 16), 8, 1<<31|1), 16+256+64)
	if be.Uint64(out[16+256:]) != 0x02000000aa02 || out[16+243] != 1 {
		t.Errorf("the list has %d: %x", out[16+243], out[16+256:])
	}
	vf.f.Reset(firmware)
	if v := peek(vf, func(s *state) vport { return s.Vport }); v.MAC != 0x02000000aa01 || v.Lists[0] != nil {
		t.Error("a reset of the function changes what the other has set, or keeps its own")
	}
	vf.start()
	vf.open()
	pf.f.Reset(firmware)
	if peek(vf, func(s *state) uint64 { return s.Vport.MAC }) != 0 {
		t.Error("a reset of the physical function does not change it")
	}
	queues := peek(vf, func(s *state) int { return len(s.EQs) })
	if got := vf.word(queueLow) >> interfaceShift & interfaceMask; got != interfaceDisabled || queues != 0 {
		t.Errorf("the driver of the virtual one does not find out: its interface is %d", got)
	}
}
