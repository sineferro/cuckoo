// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"testing"

	"github.com/sineferro/cuckoo/internal/steering"
)

// tabled is a command about a flow table of the receiving side.
func tabled(opcode uint16, table uint32) []byte { return with(message(opcode, 64), 20, table) }

// Each command for flow tables does what its frames then show: they carry the mark of the entry that they met, or are lost.
func TestTablesByCommand(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	w := d.receiver()
	d.buffers(w, 16, 100)
	tir := to(steering.ToTIR, d.must(with(message(0x900, pageList), workContext+28, w.number)))
	first := d.table(steering.Receive)
	group := d.group(steering.Receive, first, 3, nil)
	d.rule(steering.Receive, first, d.group(steering.Receive, first, 7, nil), 7, 7, nil, tir)
	d.rule(steering.Receive, first, group, 3, 1, nil, tir)
	got := 0
	wants := func(after string, mark uint32) {
		t.Helper()
		var lost uint64
		d.look(func(s *state) {
			before := s.Vport.Dropped
			d.f.deliver(frame(cardMAC, 9, 60))
			lost = s.Vport.Dropped - before
		})
		if mark == 0 {
			if lost != 1 {
				t.Errorf("after %s a frame is not lost", after)
			}
			return
		}
		if c := d.completion(got); c[63] != completeReceive<<4 || be.Uint32(c[56:]) != mark {
			t.Errorf("after %s the completion is %x, not of mark %d", after, c, mark)
		}
		got++
	}
	wants("two rules", 1)
	remove := with(tabled(0x938, first), 32, 3)
	d.must(remove)
	wants("the removal of the first", 7)
	d.wants(remove, badIndex)
	d.must(with(remove, 32, 7))
	wants("the removal of both", 0)

	second := d.must(with(tabled(0x930, 0), 24, 1))
	other := d.group(steering.Receive, second, 0, nil)
	d.rule(steering.Receive, second, other, 0, 2, nil, tir)
	miss := tabled(0x93c, first)
	miss[15], miss[24] = 1, 1
	d.must(with(miss, 28, second))
	wants("a way on for what fits nothing", 2)
	d.wants(with(miss, 12, 2), badParameter)
	miss[24] = 0
	d.must(with(miss, 12, 1))
	wants("its end", 0)
	third := tabled(0x930, 0)
	third[24] = 1
	d.must(with(tabled(0x92f, 0), 20, d.must(with(third, 28, second))))
	wants("another first table, which is made with a way on", 2)

	d.must(with(tabled(0x934, second), 24, other))
	wants("the end of the group", 0)
	d.wants(with(tabled(0x934, second), 24, other), badIndex)
	d.must(tabled(0x931, second))
	d.wants(tabled(0x931, second), badIndex)
	d.wants(with(tabled(0x934, second), 24, other), badParameter)
}

func TestTablesOfTheSwitchAreForOne(t *testing.T) {
	l := newLab(t)
	pf, vf := l.driver(t, 0), l.driver(t, 1)
	in := message(0x930, 64)
	in[16] = steering.Switch
	pf.must(in)
	vf.wants(in, badParameter)
}

func TestTooManyTables(t *testing.T) {
	d := newLab(t).driver(t, 0)
	in := tabled(0x930, 0)
	in[27] = 17
	d.wants(in, badParameter)
	in[27] = 16
	for range 1024 {
		d.must(in)
	}
	d.wants(in, noResources)
}

func TestSizeOfWhatAHashChoosesAmong(t *testing.T) {
	d := newLab(t).driver(t, 0)
	for size, want := range map[uint32]status{0: badParameter, 256: ok, 257: badParameter} {
		d.wants(with(message(0x916, pageList+4*257), workContext+24, size), want)
	}
}

// flowFrom is a frame of UDP from a port of its own.
func flowFrom(port byte) []byte {
	b := make([]byte, 60)
	copy(b[12:], []byte{8, 0, 0x45, 0, 0, 46, 0, 0, 0, 0, 64, steering.UDP, 0, 0, 10, 0, 0, 1, 10, 0, 0, 2, port, 0, 0, 9})
	return b
}

// A receiver with a table spreads flows over its queues by their hash. Without a hash all go to the first.
func TestSpread(t *testing.T) {
	const flows = 24 // which fit into the completion queue with the frames after them
	d := newLab(t).driver(t, 0).open()
	var queues [4]uint32
	for i := range queues {
		in, w := d.workCommand(0x908, minRQStride)
		with(in, workContext+4, uint32(100+i)) // by which the driver knows it in a completion
		w.number = d.must(in)
		in = with(message(0x909, pageList), 8, w.number)
		in[workContext+1] = stateReady << 4
		d.must(in)
		d.buffers(w, flows, 128)
		queues[i] = w.number
	}
	in := message(0x916, pageList+4*4)
	with(in, workContext+24, 4)
	for i, n := range queues {
		with(in, pageList+4*i, n)
	}
	table := d.must(in)
	tir := message(0x900, pageList)
	c := tir[workContext:]
	c[4] = indirect << 4
	with(c, 32, table)
	c[36] = toeplitz << 4
	for i := range tirChosen - tirSecret {
		c[tirSecret+i] = byte(i * 37)
	}
	with(c, tirChosen, 0b1111)
	steers := func() {
		first := d.table(steering.Receive)
		d.rule(steering.Receive, first, d.group(steering.Receive, first, 0, nil), 0, 0, nil, to(steering.ToTIR, d.must(tir)))
	}
	steers()
	got := 0
	goes := func(b []byte) (queue, hash uint32) {
		t.Helper()
		d.look(func(*state) { d.f.deliver(b) })
		e := d.completion(got)
		if got++; e[63] != completeReceive<<4 {
			t.Fatalf("completion %x", e)
		}
		return be.Uint32(e[32:]), be.Uint32(e[12:])
	}
	seen := map[uint32]bool{}
	for port := range flows {
		queue, hash := goes(flowFrom(byte(port)))
		if hash == 0 || queue < 100 || queue > 103 {
			t.Fatalf("port %d goes to %d, hash %#x", port, queue, hash)
		}
		seen[queue] = true
	}
	if len(seen) != 4 {
		t.Errorf("%d flows went to %d queues", flows, len(seen))
	}
	c[36] = 1 << 4
	d.wants(tir, badParameter) // a hash that is not known
	with(c, tirChosen, 0)
	steers()
	for port := range byte(4) {
		if queue, hash := goes(flowFrom(port)); queue != 100 || hash != 0 {
			t.Errorf("without a hash port %d goes to %d, %#x", port, queue, hash)
		}
	}
	with(c, 32, table+1)
	d.wants(tir, badParameter)
	in = message(0x917, pageList+4)
	with(in, 8, table)
	with(in, workContext+24, 1)
	with(in, pageList, queues[2])
	d.must(in)
	if queue, _ := goes(flowFrom(0)); queue != 102 {
		t.Errorf("a table that was changed leads to %d", queue)
	}
	d.must(with(message(0x918, 16), 8, table))
	before := d.dropped()
	d.look(func(*state) { d.f.deliver(flowFrom(0)) })
	if n := d.dropped() - before; n != 1 {
		t.Errorf("%d frames were lost for want of a table", n)
	}
}

func TestLoopback(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	in, out := d.receiver(), d.sender()
	d.steer(in, 0)
	d.buffers(in, 2, 2048)
	list := with(message(0x755, 512+8), 12, 1<<2)
	list[vportContext+243] = 1
	be.PutUint64(list[512:], cardMAC)
	d.must(list)
	send := func(to uint64) int {
		d.submit(out, d.request(frame(to, cardMAC, 60)))
		d.settle()
		return len(l.cable.out)
	}
	loops := func(on byte) {
		tir := peek(d, func(s *state) uint32 { return inOrder(s.TIRs)[0] })
		modify := with(message(0x901, pageList), 8, tir)
		modify[23] = 1 << 4
		modify[workContext+36] = on
		d.must(modify)
	}
	if n := send(cardMAC); n != 1 {
		t.Errorf("%d frames went out", n)
	}
	loops(1)
	if a, b := send(cardMAC), send(cardMAC+1); a != 1 || b != 2 {
		t.Errorf("%d frames went out, and then %d", a, b)
	}
	if c := d.completion(1); c[63] != completeReceive<<4 {
		t.Errorf("completion %x", c)
	}
	loops(0)
	if n := send(cardMAC); n != 3 {
		t.Errorf("%d frames went out in the end", n)
	}
}

func TestRulesThatWouldNeverFit(t *testing.T) {
	d := newLab(t).driver(t, 0)
	table := d.table(steering.Switch)
	const hops, sendQueue, sourcePort = 27, 64 + 3, 64 + 7
	for at, want := range map[int]status{hops: badParameter, sendQueue: badParameter, sourcePort: ok} {
		in := message(0x933, 1024)
		in[16], in[63], in[64+at] = steering.Switch, 3, 0xff
		d.wants(with(in, 20, table), want)
	}
}
