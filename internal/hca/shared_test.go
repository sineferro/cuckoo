// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"slices"
	"testing"

	"github.com/sineferro/cuckoo/internal/transport"
)

func (d *driver) shared(opcode uint16, limit uint16) (n uint32, page, bell uint64) {
	page, bell = d.m.page(), d.m.page()
	in := d.queueCommand(opcode, page)
	x := sharedKinds[opcode == 0x705]
	c := in[x.at:]
	x.domain.Put(c, uint64(d.domain))
	x.doorbell.Put(c, bell)
	x.stride.Put(c, 5-x.added)
	x.logSize.Put(c, logRing)
	x.limit.Put(c, uint64(limit))
	for i := range uint32(1 << logRing) { // each names another one than its neighbour
		_ = d.m.WriteMemory(page+uint64(i)*32, be.AppendUint32(nil, (i+5)%(1<<logRing)))
	}
	return d.must(in), page, bell
}

func TestSharedQueues(t *testing.T) {
	for _, opcode := range []uint16{0x90c, 0x705} {
		d := newLab(t).driver(t, 0).open().speak()
		d.listen(1<<eventLimit | 1<<eventLast)
		n, page, bell := d.shared(opcode, 2)
		from := func(c []byte) {
			pairSource.Put(c, 1)
			pairShared.Put(c, uint64(n))
		}
		a, b := d.pair(kindReliable, from), d.pair(kindReliable, from)
		a.open(b.number, ownIP, cardMAC)
		b.open(a.number, ownIP, cardMAC)
		at := d.m.page()
		for _, i := range []uint64{0, 5, 10} {
			_ = d.m.WriteMemory(page+i*32+16, d.segment(at+i*100, 100))
		}
		_ = d.m.WriteMemory(bell, be.AppendUint32(nil, 3))
		data := d.m.page()
		a.ask(opSend, 0, d.segment(data, 1))
		d.ends(2)
		if got := d.interesting(); len(got) != 0 {
			t.Errorf("%#x: events %x", opcode, got)
		}
		b.ask(opSend, 0, d.segment(data, 2))
		b.ask(opSend, 0, d.segment(data, 3))
		d.wantEnds(end{b.number, 0, completeReceive, 1, 0, 0}, end{a.number, 5, completeReceive, 2, 0, 0},
			end{a.number, 10, completeReceive, 3, 0, 0}, end{a.number, 0, completeSend, 1, 0, 0},
			end{b.number, 0, completeSend, 2, 0, 0}, end{b.number, 1, completeSend, 3, 0, 0})
		d.must(q(a, 0x507))
		if got := d.interesting(); !slices.Equal(got, [][2]uint32{{eventLimit, n}, {eventLast, a.number}}) {
			t.Errorf("%#x: events %x", opcode, got)
		}
		limit := with(message(0x708, 16), 8, n)
		if opcode == 0x90c {
			limit = with(message(0x90d, workContext+workContextSize), 8, n)
			limit[23] = 1
			workLimit.Put(limit[workContext:], 7)
		} else {
			limit[15] = 7
		}
		d.must(limit)
		d.look(func(s *state) {
			if got := s.Shared[n].Limit; got != 7 {
				t.Errorf("%#x: a limit of %d", opcode, got)
			}
		})
		d.must(with(message(opcode+map[bool]uint16{true: 1, false: 2}[opcode == 0x705], 16), 8, n))
	}
}

// The buffers of a shared queue are of its own protection domain, and what a pair reads is of the pair's.
func TestDomainOfASharedQueue(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	domain, key := d.domain, d.key
	d.domain = d.must(message(0x800, 16))
	n, page, bell := d.shared(0x90c, 0)
	in := message(0x200, pageList)
	c := in[queueContext:]
	keyRights.Put(c, 31)
	keyAll.Put(c, 1)
	keyDomain.Put(c, uint64(d.domain))
	foreign := d.must(in) << 8
	d.domain = domain
	from := func(c []byte) { pairSource.Put(c, 1); pairShared.Put(c, uint64(n)) }
	a, b, data := d.pair(kindReliable), d.pair(kindReliable, from), d.pair(kindDatagram, from)
	a.open(b.number, ownIP, cardMAC)
	b.open(a.number, ownIP, cardMAC)
	data.open(0, ownIP, cardMAC)
	at := d.m.page()
	d.key = foreign
	buffer := d.segment(at, 100)
	d.key = key
	_ = d.m.WriteMemory(page+16, buffer)
	_ = d.m.WriteMemory(page+5*32+16, buffer)
	_ = d.m.WriteMemory(bell, be.AppendUint32(nil, 2))
	a.ask(opSend, 0, d.segment(at, 1))
	d.wantEnds(end{a.number, 0, completeSend, 1, 0, 0}, end{b.number, 0, completeReceive, 1, 0, 0})
	data.ask(opSend, 0, onEthernet(1<<31, data.number, ownIP, cardMAC), d.segment(at, 1))
	b.ask(opRead, 0, remote(at, key), buffer)
	want := []end{{data.number, 0, completeSend, 0, 0, 0}, {data.number, 5, completeReceive, 41, everyone, 0},
		{b.number, 0, failedSend, 0, 0, byte(transport.LocalProtection)}}
	var got []end
	for _, e := range d.ends(5)[2:] {
		got = append(got, fields(e))
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("no %+v in %+v", w, got)
		}
	}
}

// Pieces that together have more than any message are not taken for few.
func TestBufferOfManyPieces(t *testing.T) {
	var b []byte
	for range 2 {
		b = be.AppendUint64(be.AppendUint32(be.AppendUint32(b, 2<<30), 1), 0)
	}
	if r := segments(b); r.Size != transport.MaxMessage || len(r.Segments) != 2 {
		t.Errorf("%d pieces of %d bytes", len(r.Segments), r.Size)
	}
}

// What a driver is told of the longest message is what the transport takes.
func TestLongestMessageAsTold(t *testing.T) {
	if told := uint32(1) << logMessage; told != transport.MaxMessage {
		t.Errorf("%d bytes are told, and %d taken", told, transport.MaxMessage)
	}
}
