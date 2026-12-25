// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"testing"

	"github.com/sineferro/cuckoo/internal/roce"
	"github.com/sineferro/cuckoo/internal/steering"
	"github.com/sineferro/cuckoo/internal/transport"
)

// What leaves the card is a frame of RoCE, and what is answered comes back as one.
func TestPairOnTheWire(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	a := d.pair(kindReliable)
	a.open(0x4242, peerIP, peerMAC)
	from := d.m.page()
	_ = d.m.WriteMemory(from, []byte("hello"))
	a.ask(opSend, 0, d.segment(from, 5))
	d.settle()
	d.wait(func() bool { return len(d.lab.cable.out) > 0 })
	f := <-d.lab.cable.out
	packet, right := roce.Unwrap(f[14:])
	h, payload, known := transport.Parse(packet)
	if !right || !known || h.Pair != 0x4242 || h.PSN != 100 || string(payload) != "hello" || !h.WantsAck {
		t.Fatalf("%v %v %+v %q", right, known, h, payload)
	}
	p := steering.Parse(f)
	if string(p.Addresses()) != "\x0a\x00\x00\x01\x0a\x00\x00\x02" || f[22] != 9 || f[15] != 5<<2 || be.Uint64(f)>>16 != peerMAC {
		t.Errorf("header % x", f[:34])
	}
	second := roce.Address{10: 0xff, 11: 0xff, 12: 10, 15: 3} // of the port, but not of the pair
	d.must(d.address(addressIndex+1, second, cardMAC, 2))
	for _, c := range []struct {
		from, to roce.Address
		pair     uint32
		spoiled  bool
		taken    bool
	}{
		{peerIP, ownIP, a.number, true, false}, {peerIP, ownIP, a.number + 5, false, false},
		{peerIP, peerIP, a.number, false, false}, {peerIP, second, a.number, false, false},
		{second, ownIP, a.number, false, false}, {peerIP, ownIP, a.number, false, true},
	} {
		b := wrap(c.from, c.to, transport.Header{Opcode: 0x11, Pair: c.pair, PSN: 100, Partition: everyone, Syndrome: 0x1f}, nil)
		if c.spoiled {
			b[len(b)-1]++
		}
		d.f.nic.mu.Lock()
		d.f.nic.arrive(b)
		left := len(d.f.state.Pairs[a.number].Link.Queue)
		d.f.nic.mu.Unlock()
		if (left == 0) != c.taken {
			t.Errorf("%+v: %d requests left", c, left)
		}
	}
	d.wantEnds(end{a.number, 0, completeSend, 5, 0, 0})
}

func wrap(from, to roce.Address, h transport.Header, payload []byte) []byte {
	b := h.Append(make([]byte, roce.Room, 1<<13), len(payload))
	b = append(append(b, payload...), make([]byte, -len(payload)&3)...)
	r := roce.Route{ToMAC: [6]byte{2, 5: 1}, FromMAC: [6]byte{2, 5: 0x99}, From: from, To: to, Hops: 64, SourcePort: 0xc001}
	return r.Wrap(b)
}

// What a driver does not turn on, or has turned off, is left to the Ethernet port.
func TestRoCEOff(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	r := d.receiver()
	d.steer(r, 0)
	d.buffers(r, 3, 2048)
	d.speak()
	arrive := func() {
		d.f.nic.mu.Lock()
		defer d.f.nic.mu.Unlock()
		d.f.nic.arrive(wrap(peerIP, ownIP, transport.Header{Opcode: 0x11, Pair: 1}, nil))
	}
	arrive()
	d.must(d.address(addressIndex, roce.Address{}, 0, 0))
	arrive()
	d.speak()
	in := message(0x755, vportContext+vportAddresses)
	d.must(with(in, 12, 1<<1))
	arrive()
	d.look(func(s *state) {
		if got := s.RQs[r.number].Consumed; got != 2 {
			t.Errorf("%d frames came to the port, not 2", got)
		}
	})
	d.wants(d.address(0, ownIP, cardMAC, 0), badParameter) // the first version of RoCE
	d.wants(d.address(maxAddresses, ownIP, cardMAC, 2), badIndex)
}

// onEthernet is where a datagram is to go, as a request has it.
func onEthernet(key, pair uint32, ip roce.Address, mac uint64) []byte {
	b := make([]byte, 48)
	with(b, 0, key)
	with(b, 8, 1<<31|pair)
	be.PutUint16(b[20:], uint16(mac>>32))
	with(b, 22, uint32(mac))
	with(b, 28, 1<<30|addressIndex<<20)
	copy(b[32:], ip[:])
	return b
}

func TestDatagrams(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	a, b := d.pair(kindDatagram), d.pair(kindDatagram)
	special := d.pair(kindManagement)
	for _, q := range []*testPair{a, b, special} {
		q.open(0, ownIP, cardMAC)
	}
	from := d.m.page()
	_ = d.m.WriteMemory(from, []byte("a datagram"))
	at := b.take(100)
	a.ask(opSendImmediate, 0xbeef, onEthernet(0x1234, b.number, ownIP, cardMAC), d.segment(from, 10))
	b.take(100)
	a.ask(opSend, 0, onEthernet(0x1235, b.number, ownIP, cardMAC), d.segment(from, 10)) // another key
	a.ask(opSend, 0, onEthernet(1<<31, b.number, ownIP, cardMAC), d.segment(from, 11))  // that of the pair
	a.ask(opSend, 0, onEthernet(1<<31, b.number, ownIP, cardMAC), d.segment(from, 12))  // and no buffer
	managed := special.take(100)
	special.ask(opSend, 0, onEthernet(1<<31, management, ownIP, cardMAC), d.segment(from, 9))
	d.wantEnds(
		end{a.number, 0, completeSend, 0, 0, 0}, end{a.number, 2, completeSend, 0, 0, 0},
		end{a.number, 4, completeSend, 0, 0, 0}, end{a.number, 6, completeSend, 0, 0, 0},
		end{b.number, 0, completeImmediate, 50, 0xbeef, 0}, end{b.number, 1, completeReceive, 51, everyone, 0},
		end{special.number, 0, completeSend, 0, 0, 0}, end{special.number, 0, completeReceive, 49, everyone, 0},
	)
	for _, e := range d.ends(8) {
		if k := e[63] >> 4; k == completeImmediate && be.Uint32(e[24:]) != 1<<28|2<<24|a.number ||
			k == completeReceive && be.Uint32(e[56:]) == special.number && be.Uint32(e[24:]) != 1<<28|2<<24|management {
			t.Errorf("from %#x", be.Uint32(e[24:]))
		}
	}
	got := d.m.get(at, 50)
	if string(got[40:]) != "a datagram" || got[20] != 0x45 ||
		!bytes.Equal(got[32:36], ownIP[12:]) || !bytes.Equal(got[:20], make([]byte, 20)) {
		t.Errorf("% x", got)
	}
	if got := d.m.get(managed+40, 9); string(got) != "a datagra" {
		t.Errorf("management: %q", got)
	}
}

// A datagram to many comes to all who have joined, on this machine as well, but not to who has sent it.
func TestGroups(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	group := roce.Address{10: 0xff, 11: 0xff, 12: 224, 15: 9}
	const groupMAC = 0x01005e000009
	var pairs []*testPair
	join := func(q *testPair, opcode uint16) []byte {
		in := message(opcode, 32)
		copy(in[16:], group[:])
		return with(in, 8, q.number)
	}
	for range 3 {
		q := d.pair(kindDatagram)
		q.open(0, ownIP, cardMAC)
		q.take(100)
		q.take(100)
		pairs = append(pairs, q)
		d.must(join(q, 0x806))
	}
	d.must(join(pairs[2], 0x807))
	d.wants(join(pairs[2], 0x807), badIndex)
	from := d.m.page()
	pairs[0].ask(opSend, 0, onEthernet(0x1234, indexMask, group, groupMAC), d.segment(from, 1))
	d.wantEnds(end{pairs[0].number, 0, completeSend, 0, 0, 0}, end{pairs[1].number, 0, completeReceive, 41, everyone, 0})
	if len(d.lab.cable.out) != 1 {
		t.Errorf("%d frames left the card", len(d.lab.cable.out))
	}
	d.f.nic.mu.Lock()
	h := transport.Header{Opcode: transport.Datagram, Partition: everyone, Pair: indexMask, QKey: 0x1234, Source: 5}
	d.f.nic.arrive(wrap(peerIP, group, h, []byte{1}))
	d.f.nic.mu.Unlock()
	d.wantEnds(
		end{pairs[0].number, 0, completeReceive, 41, everyone, 0}, end{pairs[1].number, 1, completeReceive, 41, everyone, 0},
		end{pairs[0].number, 0, completeSend, 0, 0, 0}, end{pairs[1].number, 0, completeReceive, 41, everyone, 0})
	for _, q := range pairs[:2] {
		d.must(with(message(0x501, 16), 8, q.number))
	}
	d.look(func(s *state) {
		if members, there := s.Groups[group]; there {
			t.Errorf("the group is left, with %d members", len(members))
		}
	})
}

// Nobody sets the pair for management right, if it ends.
func TestDatagramTooLong(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	q := d.pair(kindManagement)
	q.open(0, ownIP, cardMAC)
	at := q.take(networkRoom + 4)
	from := d.m.page()
	_ = d.m.WriteMemory(from, []byte("much"))
	for _, size := range []int{5, 4} {
		q.ask(opSend, 0, onEthernet(1<<31, management, ownIP, cardMAC), d.segment(from, size))
	}
	d.wantEnds(end{q.number, 0, completeSend, 0, 0, 0}, end{q.number, 2, completeSend, 0, 0, 0},
		end{q.number, 0, completeReceive, networkRoom + 4, everyone, 0})
	tooLong := peek(d, func(s *state) uint32 { return s.Vport.TooLong })
	if got := d.m.get(at+networkRoom, 4); string(got) != "much" || tooLong != 1 {
		t.Errorf("%q, and %d were too long", got, tooLong)
	}
}

// Who has joined a group has none of its datagrams before it receives, or after it has failed, and takes no buffer of others.
func TestGroupsOfPairsThatDoNotReceive(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	n, page, bell := d.shared(0x90c, 0)
	group := roce.Address{10: 0xff, 11: 0xff, 12: 224, 15: 9}
	from := func(c []byte) { pairSource.Put(c, 1); pairShared.Put(c, uint64(n)) }
	failed, early, well := d.pair(kindDatagram, from), d.pair(kindDatagram, from), d.pair(kindDatagram, from)
	for _, p := range []*testPair{failed, early, well} {
		in := message(0x806, 32)
		copy(in[16:], group[:])
		d.must(with(in, 8, p.number))
	}
	failed.open(0, ownIP, cardMAC)
	well.open(0, ownIP, cardMAC)
	d.must(early.move(0x502, func(c []byte) { pairQKey.Put(c, 0x1234) }))
	d.must(q(failed, 0x507))
	_ = d.m.WriteMemory(page+16, d.segment(d.m.page(), 100))
	_ = d.m.WriteMemory(page+5*32+16, d.segment(d.m.page(), 100))
	d.says(bell, 2)
	h := transport.Header{Opcode: transport.Datagram, Partition: everyone, Pair: indexMask, QKey: 0x1234, Source: 5}
	d.look(func(s *state) {
		d.f.nic.arrive(wrap(peerIP, group, h, []byte{1}))
		if s.Shared[n].Taken != 1 {
			t.Errorf("%d buffers were taken for one pair", s.Shared[n].Taken)
		}
	})
	d.wantEnds(end{well.number, 0, completeReceive, 41, everyone, 0})
}

func TestTooManyGroups(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	a := d.pair(kindDatagram)
	join := func(group int) []byte {
		in := message(0x806, 32)
		be.PutUint32(in[28:], uint32(group))
		return with(in, 8, a.number)
	}
	for i := range 256 {
		d.must(join(i))
	}
	d.wants(join(256), noResources)
	d.must(join(5)) // it is there
	d.look(func(s *state) {
		members := s.Groups[roce.Address{15: 7}]
		for i := range uint32(255) {
			members = append(members, 1<<20+i)
		}
		s.Groups[roce.Address{15: 7}] = members
	})
	b := d.pair(kindDatagram)
	d.wants(with(join(7), 8, b.number), noResources)
}

// What the driver leaves out of the way of a datagram has a value that packets of RoCE have.
func TestWayOfDatagrams(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	a := d.pair(kindDatagram)
	a.open(0, ownIP, cardMAC)
	for _, c := range []struct {
		port     uint16
		hops     byte
		wantPort uint16
		wantHops byte
	}{{0, 0, 0xc000, 64}, {0x0123, 3, 0xc123, 3}, {0xe001, 255, 0xe001, 255}} {
		way := onEthernet(0x1234, 9, peerIP, peerMAC)
		be.PutUint16(way[14:], c.port)
		way[27] = c.hops
		a.ask(opSend, 0, way, d.segment(0, 1))
		f := <-d.lab.cable.out
		if port, hops := be.Uint16(f[34:]), f[22]; port != c.wantPort || hops != c.wantHops {
			t.Errorf("port %#x and hops %d became %#x and %d", c.port, c.hops, port, hops)
		}
	}
}

// An address may be of a VLAN, which is then in what is sent from it.
func TestAddressOfAVLAN(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	in := d.address(addressIndex, ownIP, cardMAC, 2)
	be.PutUint16(in[addressAt+16:], 1<<12|0x234)
	d.must(in)
	a := d.pair(kindDatagram)
	a.open(0, ownIP, cardMAC)
	way := onEthernet(0x1234, 9, peerIP, peerMAC)
	way[12] = 5 << 1
	a.ask(opSend, 0, way, d.segment(0, 1))
	if f := <-d.lab.cable.out; be.Uint32(f[12:]) != 0x8100<<16|5<<13|0x234 {
		t.Errorf("header % x", f[:18])
	}
}
