// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/sineferro/cuckoo/internal/bits"
	"github.com/sineferro/cuckoo/internal/steering"
	"github.com/sineferro/cuckoo/internal/transport"
)

func TestPairsWithEachOther(t *testing.T) {
	d, a, b := loop(t, func(c []byte) { pairOffset.Put(c, 8) })
	data := bytes.Repeat([]byte("0123456"), 100)
	from, to, back := d.m.page(), d.m.page(), d.m.page()
	_ = d.m.WriteMemory(from, data)
	_ = d.m.WriteMemory(to+0x800, []byte{5})
	at := b.take(1000)
	b.take(0)
	whole := d.segment(from, 700)
	a.ask(opSendImmediate, 0xfeed, whole[:0], d.segment(from, 300), d.segment(from+300, 400))
	a.ask(opWriteImmediate, 0xcafe, remote(to, d.key), whole)
	a.ask(opRead, 0, remote(to, d.key), d.segment(back, 700))
	a.ask(opFetchAdd, 0, remote(to+0x800, d.key), be.AppendUint64(nil, 2), make([]byte, 8), d.segment(back+0x800, 8))
	a.ask(opCompareSwap, 0, remote(to+0x800, d.key), be.AppendUint64(nil, 99), be.AppendUint64(nil, 7), d.segment(back+0x808, 8))
	a.ask(opSend, 0, append([]byte{0x80, 0, 0, 5}, "short"...))
	last := b.take(5)
	d.wantEnds(
		end{b.number, 0, completeImmediate, 700, 0xfeed, 0}, end{b.number, 1, completeWritten, 700, 0xcafe, 0},
		end{b.number, 2, completeReceive, 5, 0, 0},
		end{a.number, 0, completeSend, 700, 0, 0}, end{a.number, 1, completeSend, 700, 0, 0},
		end{a.number, 2, completeSend, 700, 0, 0}, end{a.number, 3, completeSend, 8, 0, 0},
		end{a.number, 4, completeSend, 8, 0, 0}, end{a.number, 5, completeSend, 5, 0, 0},
	)
	for _, where := range []uint64{at, to, back} {
		if !bytes.Equal(d.m.get(where, 700), data) {
			t.Errorf("%#x has % x...", where, d.m.get(where, 20))
		}
	}
	if x, y, z := d.m.get(back+0x800, 1)[0], d.m.get(back+0x808, 1)[0], d.m.get(to+0x800, 1)[0]; x != 5 || y != 7 || z != 99 {
		t.Errorf("atomics: %d, %d and %d", x, y, z)
	}
	if got := d.m.get(last, 5); string(got) != "short" {
		t.Errorf("%q", got)
	}
	for _, e := range d.ends(9) {
		if e := be.Uint32(e[32:]); e != 0x777 {
			t.Errorf("the driver's own name is %#x", e)
		}
	}
	if len(d.lab.cable.out) != 0 {
		t.Error("something left the card")
	}
	out := d.ask(q(a, 0x50b), pairContext+pairContextSize)
	c := out[pairContext:]
	if s, next := pairState.Get(c), pairNextSend.Get(c); s != pairSends || next != 100+3+3+3+1+1+1 {
		t.Errorf("state %d, next %d", s, next)
	}
}

// A pair that has died of a refusal goes on until it has answered all that came before, in as many turns as that takes.
func TestDeadPairStillAnswers(t *testing.T) {
	d, a, _ := loop(t)
	const size = 4 * burst * 256
	from := d.m.page()
	to := from + size
	d.m.free = to + size
	_ = d.m.WriteMemory(from+size-1, []byte{5})
	a.ask(opRead, 0, remote(from, d.key), d.segment(to, size))
	a.ask(opWrite, 0, remote(from, d.key+1), d.segment(from, 8))
	d.wantEnds(end{a.number, 0, completeSend, size, 0, 0},
		end{a.number, 1, failedSend, 0, 0, byte(transport.RemoteAccess)})
	if got := d.m.get(to+size-1, 1)[0]; got != 5 {
		t.Errorf("the last byte is %d", got)
	}
}

// A pair that ends gives back all that was asked of it, and what is asked later.
func TestEnd(t *testing.T) {
	d, a, b := loop(t)
	d.listen(1<<eventAccess | 1<<eventInvalid)
	b.take(10)
	a.take(10)
	data := d.m.page()
	a.ask(opWrite, 0, remote(data, d.key+1), d.segment(data, 4))
	a.ask(opSend, 0, d.segment(data, 4))
	flush := byte(transport.Flushed)
	want := []end{
		{a.number, 0, failedSend, 0, 0, byte(transport.RemoteAccess)}, {a.number, 1, failedSend, 0, 0, flush},
		{a.number, 0, failedReceive, 0, 0, flush}, {b.number, 0, failedReceive, 0, 0, flush},
	}
	d.wantEnds(want...)
	if got := d.interesting(); !slices.Equal(got, [][2]uint32{{eventAccess, b.number}}) {
		t.Errorf("events %x", got)
	}
	a.take(10) // for which nobody rings
	b.ask(opSend, 0, d.segment(data, 4))
	d.wantEnds(append(want, end{a.number, 1, failedReceive, 0, 0, flush}, end{b.number, 0, failedSend, 0, 0, flush})...)
	a.take(10)
	d.f.nic.mu.Lock()
	d.f.nic.expire()
	d.f.nic.mu.Unlock()
	d.settle()
	if got, last := fields(d.ends(7)[6]), (end{a.number, 2, failedReceive, 0, 0, flush}); got != last {
		t.Errorf("much later: %+v", got)
	}
	d.wants(a.move(0x505), badState)
	d.must(q(a, 0x50a))
	a.asked, a.given = 0, 0
	_ = d.m.WriteMemory(a.bell, make([]byte, 8)) // as a driver does
	a.open(b.number, ownIP, cardMAC)
	d.look(func(s *state) {
		a := s.Pairs[a.number]
		if a.State != pairSends || a.Sent != 0 || a.Link.Dead {
			t.Errorf("after a reset: %+v", a)
		}
		d.f.nic.next = 0
		if d.f.stop(a); a.Look == 0 || d.f.nic.next != a.Look {
			t.Error("nobody looks soon for what is asked of it still")
		}
	})
}

func TestSilentRequests(t *testing.T) {
	d, a, b := loop(t)
	from := d.m.page()
	b.take(10)
	b.take(10)
	a.flags = 1 << 3
	a.ask(opSend, 0, d.segment(from, 1))
	a.flags = 0
	a.ask(opSend, 0, d.segment(from, 2))
	d.wantEnds(end{a.number, 1, completeSend, 2, 0, 0},
		end{b.number, 0, completeReceive, 1, 0, 0}, end{b.number, 1, completeReceive, 2, 0, 0})
}

// Both kinds of queues that send are rung for by their number alone.
func TestNumbersOfSenders(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	w := d.sender()
	d.look(func(s *state) { s.Next = w.number - 1 })
	if q := d.pair(kindReliable); q.number == w.number {
		t.Error("a pair has the number of a queue")
	}
}

func TestPairsThatThereAreNot(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	for name, o := range map[string]pairOption{
		"unreliable":     func(c []byte) { pairKind.Put(c, 1) },
		"no completions": func(c []byte) { pairSendCQ.Put(c, 5) },
		"nothing shared": func(c []byte) { pairSource.Put(c, 1); pairShared.Put(c, 5) },
		"more pages":     func(c []byte) { pairRequests.Put(c, 8) },
	} {
		in, _ := d.pairCommand(kindReliable, o)
		if out := d.ask(in, 16); out[0] == 0 {
			t.Errorf("%s: it was made", name)
		}
	}
	q := d.pair(kindReliable)
	d.must(q.move(0x502))
	d.wants(q.move(0x503, func(c []byte) { pairMTU.Put(c, 3) }), badParameter) // from no address
	for _, opcode := range []uint16{0x501, 0x502, 0x507, 0x50a, 0x50b} {
		d.wants(with(message(opcode, pageList), 8, q.number+99), badIndex)
	}
}

// Only what the driver has let change does.
func TestOptions(t *testing.T) {
	d, a, _ := loop(t)
	in := a.move(0x505, func(c []byte) {
		pairRights.Put(c, 0)
		pairWait.Put(c, 9)
		pathTimeout.Put(c, 20)
	})
	d.must(with(in, 16, 1<<1|1<<6))
	d.look(func(s *state) {
		l := &s.Pairs[a.number].Link
		if l.Rights != [3]bool{false, true, true} || l.WaitCode != 9 || l.Timeout != 14 {
			t.Errorf("%+v", l.Settings)
		}
	})
}

// Counters are of the set that a pair names.
func TestCountersOfPairs(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	set := d.ask(message(0x771, 16), 16)[11]
	of := func(c []byte) { pairCounters.Put(c, uint64(set)) }
	a, b := d.pair(kindReliable), d.pair(kindReliable, of)
	a.open(b.number, ownIP, cardMAC)
	d.must(b.move(0x502, func(c []byte) { of(c); pairRights.Put(c, 7) }))
	d.must(b.move(0x503, func(c []byte) {
		pairMTU.Put(c, testMTU)
		pairExpected.Put(c, 100)
		pathAddress.Put(c, addressIndex)
		pairRemote.Put(c, uint64(a.number))
		pairWait.Put(c, 1)
		copy(c[pathTo:], ownIP[:])
		be.PutUint16(c[pathToMAC:], 0x0200)
		c[pathToMAC+5] = 1
	}))
	at := d.m.page()
	a.ask(opWrite, 0, remote(at, d.key), d.segment(at, 4))
	a.ask(opRead, 0, remote(at, d.key), d.segment(at, 4))
	d.ends(2)
	in := message(0x773, 32)
	in[31] = set
	out := d.ask(in, 112)
	if w, r := be.Uint32(out[16:]), be.Uint32(out[24:]); w != 1 || r != 1 {
		t.Errorf("%d WRITEs and %d READs", w, r)
	}
	in[24] = 1 << 7 // to begin anew
	d.ask(in, 112)
	if out := d.ask(in, 112); be.Uint32(out[16:]) != 0 {
		t.Error("the counters go on")
	}
	v := d.ask(message(0x770, 16), 256)
	if in, out := be.Uint64(v[48:]), be.Uint64(v[64:]); in != out || in < 4 {
		t.Errorf("%d frames in, %d out", in, out)
	}
}

// A program that wishes for solicited events only hears of no others, and one that wishes early of nothing twice.
func TestSolicited(t *testing.T) {
	d, a, b := loop(t)
	const wish, only = firstUserPage + 0x20, 1 << 24
	count := func() (n int) {
		for i := range 8 {
			if e := d.event(i); e[1] == eventCompletion && be.Uint32(e[56:]) == d.cq {
				n++
			}
		}
		return n
	}
	d.put(wish, only, d.cq)
	at := d.m.page()
	b.take(8)
	b.take(8)
	a.ask(opSend, 0, d.segment(at, 1))
	d.ends(2)
	if n := count(); n != 0 {
		t.Fatalf("%d events", n)
	}
	a.flags = 2
	a.ask(opSend, 0, d.segment(at, 1))
	d.ends(4)
	if n := count(); n != 1 {
		t.Fatalf("%d events of a solicited one", n)
	}
	for range 2 { // before it has looked: the first is for the other side's completion, which came after the event
		d.put(wish, 0, d.cq)
		d.settle()
		if n := count(); n != 2 {
			t.Errorf("%d events of two completions", n)
		}
	}
	b.take(8)
	a.ask(opSend, 0, d.segment(at, 1))
	d.ends(6)
	if n := count(); n != 3 {
		t.Errorf("%d events with a later one", n)
	}
}

// Two functions reach each other through the card's own switch.
// between is a pair of the physical function and one of a virtual function, which reach each other in the card's own switch.
func between(t *testing.T) (*driver, *driver, *testPair, *testPair) {
	l := newLab(t)
	d, v := l.driver(t, 0).open().speak(), l.driver(t, 1).open().speak()
	const otherMAC = 0x020000000002
	v.must(v.address(addressIndex, peerIP, otherMAC, 2))
	table := d.table(steering.Switch)
	mask := make([]byte, 64)
	copy(mask[macMatch:], "\xff\xff\xff\xff\xff\xff")
	for i, to := range []uint32{to(steering.ToPort, 0), to(steering.ToPort, 1)} {
		value := make([]byte, 64)
		value[macMatch], value[macMatch+5] = 2, byte(i+1)
		d.rule(steering.Switch, table, d.group(steering.Switch, table, uint32(i), mask), uint32(i), 0, value, to)
	}
	a, b := d.pair(kindReliable), v.pair(kindReliable)
	a.open(b.number, peerIP, otherMAC)
	b.open(a.number, ownIP, cardMAC)
	return d, v, a, b
}

func TestPairsOfTwoFunctions(t *testing.T) {
	d, v, a, b := between(t)
	to := v.m.page()
	b.take(8)
	a.ask(opWriteImmediate, 7, remote(to, v.key), []byte{0x80, 0, 0, 3, 'v', 'i', 'a', 0, 0, 0, 0, 0, 0, 0, 0, 0})
	d.wantEnds(end{a.number, 0, completeSend, 3, 0, 0})
	v.wantEnds(end{b.number, 0, completeWritten, 3, 7, 0})
	if got := v.m.get(to, 3); string(got) != "via" {
		t.Errorf("%q", got)
	}
}

// The functions work in turn, and an answer that is owed by one whose turn was before is not to wait for the next tick, which
// does not come here.
func TestAnswerToALaterFunction(t *testing.T) {
	d, v, _, b := between(t)
	ended := func() uint32 { return peek(v, func(s *state) uint32 { return s.CQs[v.cq].Produced }) }
	to := remote(d.m.page(), d.key)
	for before := ended(); ended() < before+10; { // more than one, as the first may meet a worker that is still awake
		now := ended()
		b.ask(opWrite, 0, to, []byte{0x80, 0, 0, 3, 'v', 'i', 'a', 0, 0, 0, 0, 0, 0, 0, 0, 0})
		for ended() == now {
			time.Sleep(time.Millisecond)
		}
	}
}

// To give back what waits is no use of a request that is to fail on purpose.
func TestFlushedRequestsAreNoFaults(t *testing.T) {
	d, a, _ := loop(t)
	d.f.nic.FailSends(2)
	d.look(func(*state) {
		for range 3 {
			a.ask(opSend, 0, d.segment(0, 1))
		}
	})
	flush := byte(transport.Flushed)
	d.wantEnds(end{a.number, 0, failedSend, 0, 0, byte(transport.LocalOperation)}, end{a.number, 1, failedSend, 0, 0, flush},
		end{a.number, 2, failedSend, 0, 0, flush})
	if left := d.f.nic.Faults().FailSends; left != 1 {
		t.Errorf("%d requests are still to fail, not 1", left)
	}
}

// A pair without a buffer is counted when a message wants one, and not each time that it is looked at after its end.
func TestFailedPairMissesNoBuffers(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	set := uint64(d.ask(message(0x771, 16), 16)[11])
	a, b := d.pair(kindReliable), d.pair(kindReliable)
	a.open(b.number, ownIP, cardMAC)
	b.open(a.number, ownIP, cardMAC)
	d.look(func(s *state) { s.Pairs[b.number].Set = uint32(set) })
	a.ask(opSend, 0, d.segment(0, 1))
	d.rounds(1)
	d.look(func(s *state) { // to the end, as the other side asks again
		c := s.Counters[uint32(set)]
		before := c[noBuffer]
		if before == 0 {
			t.Error("a message that found no buffer is not counted")
		}
		d.f.stop(s.Pairs[b.number])
		for range 3 {
			d.f.expire()
			d.f.serve()
		}
		if got := c[noBuffer]; got != before {
			t.Errorf("%d were missed after the end, and %d before", got, before)
		}
	})
}

// The words of a pair's context and of a path in it, a key and a shared queue, as Linux's mlx5_ifc.h has them, in bits.
func TestPlacesOfFields(t *testing.T) {
	const path, ring = 192, 384 // in the contexts of a pair and of a work queue
	for name, c := range map[string]struct {
		f        bits.Field
		at, size int
	}{
		"qpc.state":            {pairState, 0, 4},
		"qpc.st":               {pairKind, 8, 8},
		"qpc.pd":               {pairDomain, 40, 24},
		"qpc.mtu":              {pairMTU, 64, 3},
		"qpc.log_rq_size":      {pairBuffers, 73, 4},
		"qpc.log_rq_stride":    {pairStride, 77, 3},
		"qpc.no_sq":            {pairNoRequests, 80, 1},
		"qpc.log_sq_size":      {pairRequests, 81, 4},
		"qpc.counter_set_id":   {pairCounters, 96, 8},
		"qpc.user_index":       {pairIndex, 136, 24},
		"qpc.log_page_size":    {pairLogPage, 163, 5},
		"qpc.remote_qpn":       {pairRemote, 168, 24},
		"qpc.log_sra_max":      {pairReads, 904, 3},
		"qpc.retry_count":      {pairRetries, 909, 3},
		"qpc.rnr_retry":        {pairNotReady, 912, 3},
		"qpc.next_send_psn":    {pairNextSend, 968, 24},
		"qpc.cqn_snd":          {pairSendCQ, 1000, 24},
		"qpc.deth_sqpn":        {pairNamed, 1032, 24},
		"qpc.last_acked_psn":   {pairAcked, 1096, 24},
		"qpc.log_rra_max":      {pairServed, 1160, 3},
		"qpc.rre, rwe and rae": {pairRights, 1168, 3},
		"qpc.page_offset":      {pairOffset, 1172, 6},
		"qpc.min_rnr_nak":      {pairWait, 1187, 5},
		"qpc.next_rcv_psn":     {pairExpected, 1192, 24},
		"qpc.cqn_rcv":          {pairReceiveCQ, 1256, 24},
		"qpc.dbr_addr":         {pairDoorbell, 1280, 64},
		"qpc.q_key":            {pairQKey, 1344, 32},
		"qpc.rq_type":          {pairSource, 1381, 3},
		"qpc.srqn_rmpn_xrqn":   {pairShared, 1384, 24},

		"ads.pkey_index":     {pathPartition, path + 16, 16},
		"ads.grh":            {pathGlobal, path + 40, 1},
		"ads.mlid":           {pathBits, path + 41, 7},
		"ads.rlid":           {pathLID, path + 48, 16},
		"ads.ack_timeout":    {pathTimeout, path + 64, 5},
		"ads.src_addr_index": {pathAddress, path + 72, 8},
		"ads.hop_limit":      {pathHops, path + 88, 8},
		"ads.tclass":         {pathClass, path + 100, 8},
		"ads.flow_label":     {pathFlow, path + 108, 20},
		"ads.rgid_rip":       {bits.Field{At: 8 * pathTo, Size: 128}, path + 128, 128},
		"ads.dscp":           {pathDSCP, path + 266, 6},
		"ads.udp_sport":      {pathPort, path + 272, 16},
		"ads.eth_prio":       {pathPriority, path + 289, 3},
		"ads.sl":             {pathLevel, path + 292, 4},
		"ads.vhca_port_num":  {pathOwner, path + 296, 8},
		"ads.rmac":           {bits.Field{At: 8 * pathToMAC, Size: 48}, path + 304, 48},

		"mkc.free":                      {keyFree, 1, 1},
		"mkc.access_mode_4_2":           {keyModeUp, 3, 3},
		"mkc.a, rw, rr, lw and lr":      {keyRights, 17, 5},
		"mkc.access_mode_1_0":           {keyMode, 22, 2},
		"mkc.mkey_7_0":                  {keyTag, 56, 8},
		"mkc.length64":                  {keyAll, 96, 1},
		"mkc.en_rinval":                 {keyRevocable, 103, 1},
		"mkc.pd":                        {keyDomain, 104, 24},
		"mkc.start_addr":                {keyStart, 128, 64},
		"mkc.len":                       {keyLength, 192, 64},
		"mkc.translations_octword_size": {keyRoom, 416, 32},
		"mkc.log_page_size":             {keyShift, 474, 6},

		"wq.page_offset":   {sharedKinds[false].offset, ring + 43, 5},
		"wq.lwm":           {sharedKinds[false].limit, ring + 48, 16},
		"wq.pd":            {sharedKinds[false].domain, ring + 72, 24},
		"wq.dbr_addr":      {sharedKinds[false].doorbell, ring + 128, 64},
		"wq.log_wq_stride": {sharedKinds[false].stride, ring + 268, 4},
		"wq.log_wq_pg_sz":  {sharedKinds[false].logPage, ring + 275, 5},
		"wq.log_wq_sz":     {sharedKinds[false].logSize, ring + 283, 5},

		"xrc_srqc.log_xrc_srq_size": {sharedKinds[true].logSize, 4, 4},
		"xrc_srqc.log_rq_stride":    {sharedKinds[true].stride, 37, 3},
		"xrc_srqc.page_offset":      {sharedKinds[true].offset, 64, 6},
		"xrc_srqc.log_page_size":    {sharedKinds[true].logPage, 130, 6},
		"xrc_srqc.pd":               {sharedKinds[true].domain, 200, 24},
		"xrc_srqc.lwm":              {sharedKinds[true].limit, 224, 16},
		"xrc_srqc.db_record_addr":   {sharedKinds[true].doorbell, 320, 64},
	} {
		if c.f != (bits.Field{At: c.at, Size: c.size}) {
			t.Errorf("%s is at %d and has %d bits, not %+v", name, c.at, c.size, c.f)
		}
	}
}
