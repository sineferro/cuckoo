// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"slices"
	"testing"

	"github.com/sineferro/cuckoo/internal/infiniband"
	"github.com/sineferro/cuckoo/internal/roce"
	"github.com/sineferro/cuckoo/internal/steering"
	"github.com/sineferro/cuckoo/internal/transport"
)

// FuzzCommands gives any two commands to a function that is at work, and sees that it answers, and that what it then holds can be
// saved and loaded. Its frames may find no queue any more.
func FuzzCommands(f *testing.F) {
	for opcode, c := range commands {
		in := message(opcode, c.size)
		if c.size > 272 {
			copy(in[workContext:], slices.Repeat([]byte{0x11}, 240))
		}
		f.Add(in, []byte{1, 2, 3}, uint16(64))
	}
	f.Fuzz(func(t *testing.T, first, second []byte, outSize uint16) {
		if len(first) > 4096 || len(second) > 4096 {
			return
		}
		l := newLab(t)
		d := l.driver(t, 0).open()
		vf := l.driver(t, 1).open()
		w, r := d.sender(), d.receiver()
		d.steer(r, 0)
		d.buffers(r, 2, 128)
		for _, from := range []*driver{d, vf, d} {
			for _, in := range [][]byte{first, second} {
				in := append(slices.Clone(in), make([]byte, max(0, inline-len(in)))...)
				from.ask(in, inline+int(outSize))
			}
		}
		d.submit(w, d.request(frame(cardMAC, 1, 60)))
		d.settle()
		l.nic.mu.Lock()
		l.nic.arrive(frame(cardMAC, 1, 90))
		l.nic.mu.Unlock()
		for _, from := range []*driver{d, vf} {
			from.f.Quiesce()
			b, err := from.f.Save()
			if err != nil {
				t.Fatal(err)
			}
			if err := from.f.Load(b); err != nil {
				t.Fatalf("what was saved does not load: %v", err)
			}
		}
	})
}

// FuzzRequests puts anything into the queues.
func FuzzRequests(f *testing.F) {
	d := newLab(f).driver(f, 0).open()
	f.Add(d.request(frame(1, 2, 60)), uint32(1), uint32(1), uint32(7))
	f.Fuzz(func(t *testing.T, ring []byte, posted, given, index uint32) {
		l := newLab(t)
		d := l.driver(t, 0).open()
		w, r := d.sender(), d.receiver()
		d.steer(r, 0)
		for _, at := range []uint64{w.ring, r.ring} {
			_ = d.m.WriteMemory(at, ring[:min(len(ring), 1<<12)])
		}
		_ = d.m.WriteMemory(w.bell+sendIndex, be.AppendUint32(nil, posted))
		_ = d.m.WriteMemory(r.bell, be.AppendUint32(nil, given))
		_ = d.m.WriteMemory(d.cqBell, be.AppendUint32(nil, index))
		d.put(firstUserPage+0x20, index, d.cq)
		d.put(firstUserPage+0x40, d.eq<<24|index&indexMask)
		d.put(firstUserPage+0x800, posted, w.number<<8)
		d.settle()
		d.f.nic.mu.Lock()
		for n := range 3 {
			d.f.deliver(frame(cardMAC, 1, 60+n))
			tagged := slices.Insert(frame(cardMAC, 1, 60+n), macsSize, 0x81, 0, 0, 5)
			d.f.deliver(tagged)
		}
		d.f.nic.mu.Unlock()
		if out := d.ask(with(message(0x907, 16), 8, w.number), 272); out[0] != 0 {
			t.Errorf("status %#x", out[0])
		}
	})
}

// FuzzPairs gives pairs any requests and buffers, one that changes keys among them, and has any packet arrive.
func FuzzPairs(f *testing.F) {
	_, a, _ := loop(f)
	a.ask(opSendImmediate, 1, a.d.segment(a.d.m.page(), 300))
	ack := []byte{0x11, 0x40, 0xff, 0xff, 0, 0, 0, 0, 0, 0, 0, 100, 0x1f, 0, 0, 0}
	f.Add(a.d.m.get(a.requests, 256), a.d.m.get(a.page, 64), ack, uint32(1))
	control := []byte{0, 0, 0, opKey, 0, 0, 0, 9, 12: 0, 2, 1, 0x5a}
	request := bytes.Join([][]byte{control, {5: 4, 14: 0x20, 15: 1, 111: 0}, a.d.segment(0, 64)}, nil)
	f.Add(request, []byte{}, []byte{}, uint32(3))
	f.Fuzz(func(t *testing.T, ring, buffers, packet []byte, posted uint32) {
		d, a, b := loop(t)
		data := d.pair(kindDatagram)
		data.open(0, ownIP, cardMAC)
		keys := d.pair(kindKeys)
		d.must(keys.move(0x502))
		d.must(keys.move(0x503))
		d.must(keys.move(0x504))
		for _, p := range []*testPair{a, b, data, keys} {
			_ = d.m.WriteMemory(p.requests, ring[:min(len(ring), 1<<11)])
			_ = d.m.WriteMemory(p.page, buffers[:min(len(buffers), ringBytes)])
			_ = d.m.WriteMemory(p.bell, be.AppendUint32(be.AppendUint32(nil, posted&31), posted&31))
			d.put(firstUserPage+0x800, 0, p.number<<8)
		}
		n := d.f.nic
		n.mu.Lock()
		defer n.mu.Unlock()
		for i := range 50 {
			if len(packet) >= 12 && i%10 == 0 {
				to := []*testPair{a, b, data, keys}[i/10%4]
				p := append(make([]byte, roce.Room, roce.Room+len(packet)+8), packet[:len(packet)&^3]...)
				be.PutUint32(p[roce.Room+4:], to.number)
				r := roce.Route{ToMAC: [6]byte{2, 5: 1}, From: ownIP, To: ownIP}
				d.f.deliver(r.Wrap(p))
			}
			d.f.work(true)
			for len(d.lab.cable.out) > 0 {
				<-d.lab.cable.out
			}
			d.lab.pass(n.timer() + 1<<26)
			n.expire()
		}
		if !d.f.state.sound() {
			t.Error("its own state is not sound")
		}
	})
}

// FuzzLoad loads anything, and works with what was taken.
func FuzzLoad(f *testing.F) {
	d, a, _ := loop(f)
	a.ask(opSend, 0, d.segment(0, 5000))
	d.settle()
	w, r := d.sender(), d.receiver()
	d.steer(r, 1)
	d.buffers(r, 2, 128)
	d.table(steering.Switch)
	d.f.Quiesce()
	b, err := d.f.Save()
	if err != nil {
		f.Fatal(err)
	}
	f.Add(b)
	f.Fuzz(func(t *testing.T, b []byte) {
		l := newLab(t)
		other := l.driver(t, 0)
		other.f.Quiesce()
		if other.f.Load(b) != nil {
			return
		}
		other.put(firstUserPage+0x800, 0, w.number<<8)
		other.put(firstUserPage+0x20, 5, d.cq)
		other.put(firstUserPage+0x40, d.eq<<24|5)
		other.put(commandBell, 1)
		other.put(firstUserPage+0x800, 0, a.number<<8)
		other.f.Resume()
		l.nic.mu.Lock()
		l.nic.arrive(frame(cardMAC, 1, 90))
		l.nic.tell()
		l.nic.mu.Unlock()
		other.f.Quiesce()
		if _, err := other.f.Save(); err != nil {
			t.Error(err)
		}
	})
}

func FuzzFabric(f *testing.F) {
	d := newLab(f).infiniband(f)
	to := infiniband.Route{To: infiniband.Permissive, From: infiniband.Permissive, Managed: true}
	h := transport.Header{Opcode: transport.Datagram, Partition: everyone}
	for kind := range attributes {
		f.Add(around(to, h, mad(classDirected, methodSet, kind, 1, d.settings(linkArmed)...)))
	}
	h.Pair, h.QKey = 1, management<<16|1<<31
	f.Add(around(infiniband.Route{To: ownLID, Global: &infiniband.Global{}}, h, make([]byte, madSize)))
	f.Add(command(infiniband.Shutdown))
	f.Add(infiniband.Total(infiniband.Credit, 100, ownGUID))
	f.Add(infiniband.Total(infiniband.Waits, 100, ownGUID))
	f.Fuzz(func(t *testing.T, b []byte) {
		d := newLab(t).infiniband(t).active()
		special := d.pair(kindManagement).over(0)
		special.take(300)
		d.comes(b)
		d.ask(append(message(0x50d, inline), append(b, make([]byte, madSize)...)[:madSize]...), inline+madSize)
		if len(d.left()) > 2 {
			t.Error("more than an answer")
		}
		if d.look(func(*state) {}); !d.f.state.sound() {
			t.Error("its own state is not sound")
		}
	})
}
