// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"encoding/hex"
	"net/netip"
	"slices"
	"testing"

	"github.com/sineferro/cuckoo/internal/steering"
)

func TestReceiveFillsItsBuffer(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	w := d.receiver()
	d.steer(w, 0)
	d.buffers(w, 1, 100)
	d.look(func(*state) { d.f.deliver(frame(cardMAC, 9, 100)) })
	if c := d.completion(0); c[63] != completeReceive<<4 || be.Uint32(c[44:]) != 100 {
		t.Errorf("completion %x", c)
	}
}

// packet is a frame of TCP or UDP with right checksums, but for what is changed before each is made.
func packet(from, to string, protocol byte, change func(network, transport []byte)) []byte {
	a, b := netip.MustParseAddrPort(from), netip.MustParseAddrPort(to)
	transport := make([]byte, 26)
	be.PutUint16(transport, a.Port())
	be.PutUint16(transport[2:], b.Port())
	at := 16
	if protocol == steering.TCP {
		transport[12] = 5 << 4
	} else {
		be.PutUint16(transport[4:], uint16(len(transport)))
		at = 6
	}
	network := []byte{0x45, 0, 0, byte(20 + len(transport)), 0, 0, 0, 0, 64, protocol, 0, 0}
	kind := []byte{8, 0}
	if a.Addr().Is6() {
		network, kind = []byte{0x60, 0, 0, 0, 0, byte(len(transport)), protocol, 64}, []byte{0x86, 0xdd}
	}
	addresses := append(a.Addr().AsSlice(), b.Addr().AsSlice()...)
	network = append(network, addresses...)
	pseudo := append(slices.Clone(addresses), 0, protocol, 0, byte(len(transport)))
	be.PutUint16(transport[at:], ^plain(append(pseudo, transport...)))
	if a.Addr().Is4() {
		be.PutUint16(network[10:], ^plain(network))
	}
	if change != nil {
		change(network, transport)
	}
	return slices.Concat(frame(cardMAC, 9, 14)[:12], kind, network, transport)
}

// plain sums words one by one, as the definition of the checksum has it.
func plain(b []byte) uint16 {
	var s uint32
	for i, v := range b {
		s += uint32(v) << (8 * (1 - i&1))
		s = s>>16 + s&0xffff
	}
	return uint16(s)
}

// What a completion tells of the headers of a packet, in the places and by the numbers that Linux's driver has for them. The
// hashes are those of the verification suite that Microsoft gives for receive side scaling.
func TestWhatIsToldOfAPacket(t *testing.T) {
	const (
		four, fourTo = "66.9.149.187:2794", "161.142.100.80:1766"
		six, sixTo   = "[3ffe:2501:200:1fff::7]:2794", "[3ffe:2501:200:3::1]:1766"

		networkRight, transportRight = 1 << 1, 1 << 2
	)
	d := newLab(t).driver(t, 0).open()
	w := d.receiver()
	rqt := with(message(0x916, pageList+4), workContext+24, 1)
	tir := message(0x900, pageList)
	c := tir[workContext:]
	c[4] = 1 << 4
	with(c, 32, d.must(with(rqt, pageList, w.number)))
	c[36] = 2 << 4
	secret := "6d5a56da255b0ec24167253d43a38fb0d0ca2bcbae7b30b477cb2da38030f20c6a42b73bbeac01fa"
	if _, err := hex.Decode(c[40:], []byte(secret)); err != nil {
		t.Fatal(err)
	}
	with(c, 80, 0b1111)
	table := d.table(steering.Receive)
	group := d.group(steering.Receive, table, 0, nil)
	hashed := to(steering.ToTIR, d.must(tir))
	direct := to(steering.ToTIR, d.must(with(message(0x900, pageList), workContext+28, w.number)))
	n := 0
	for name, c := range map[string]struct {
		frame                 []byte
		right, kind, hashedBy byte
		hash                  uint32
	}{
		"TCP over IPv4": {packet(four, fourTo, 6, nil), networkRight | transportRight, 2<<2 | 1<<4, 1<<2 | 1<<6, 0x51ccc178},
		"UDP over IPv4": {packet(four, fourTo, 17, nil), networkRight | transportRight, 2<<2 | 2<<4, 1<<2 | 2<<6, 0x51ccc178},
		"TCP over IPv6": {packet(six, sixTo, 6, nil), networkRight | transportRight, 1<<2 | 1<<4, 2<<2 | 1<<6, 0x40207d3d},
		"UDP over IPv6": {packet(six, sixTo, 17, nil), networkRight | transportRight, 1<<2 | 2<<4, 2<<2 | 2<<6, 0x40207d3d},
		"damaged data": {packet(four, fourTo, 6, func(_, b []byte) { b[25] ^= 1 }),
			networkRight, 2<<2 | 1<<4, 1<<2 | 1<<6, 0x51ccc178},
		"a damaged header": {packet(four, fourTo, 17, func(b, _ []byte) { b[1] ^= 1 }),
			transportRight, 2<<2 | 2<<4, 1<<2 | 2<<6, 0x51ccc178},
		"a fragment": {packet(four, fourTo, 6, func(b, _ []byte) {
			b[6], b[10], b[11] = 0x20, 0, 0
			be.PutUint16(b[10:], ^plain(b))
		}), networkRight, 2 << 2, 1 << 2, 0x323e8fc2},
		"another protocol": {frame(cardMAC, 9, 60), 0, 0, 0, 0},
	} {
		var sum uint16
		if c.kind != 0 {
			sum = plain(c.frame[14:])
		}
		for _, by := range []uint32{hashed, direct} {
			if by == direct {
				c.hash, c.hashedBy = 0, 0
			}
			d.rule(steering.Receive, table, group, 0, 0, nil, by)
			d.buffers(w, 1, 200)
			d.look(func(*state) { d.f.deliver(c.frame) })
			e := d.completion(n)
			n++
			if be.Uint32(e[12:]) != c.hash || e[16] != c.hashedBy || be.Uint16(e[20:]) != sum ||
				e[28] != c.right || e[29] != c.kind {
				t.Errorf("%s: hash %x of %#x, sum %x, right %#x, kind %#x; not %x of %#x, %x, %#x, %#x", name, e[12:16], e[16],
					e[20:22], e[28], e[29], c.hash, c.hashedBy, sum, c.right, c.kind)
			}
		}
	}
}

// A driver can have the tags left where they are, from the start or later.
func TestTagsThatStay(t *testing.T) {
	const keep = 1 << 4 // in the first byte of a queue's context
	d := newLab(t).driver(t, 0).open()
	in, w := d.workCommand(0x908, minRQStride)
	in[workContext] = keep
	w.number = d.must(in)
	set := func(was uint32, mask, first byte) {
		in := with(message(0x909, pageList), 8, was<<28|w.number)
		in[23], in[workContext], in[workContext+1] = mask, first, stateReady<<4
		d.must(in)
	}
	set(stateReset, 0, 0)
	d.steer(w, 0)
	tagged := slices.Insert(frame(cardMAC, 9, 60), 12, 0x81, 0, 0x20, 0x64)
	for i, stays := range []bool{true, false, true} {
		switch i {
		case 1:
			set(stateReady, 1<<1, 0)
		case 2:
			set(stateReady, 1<<1, keep)
		}
		at := d.buffers(w, 1, 100)[0]
		d.look(func(*state) { d.f.deliver(tagged) })
		want, there := frame(cardMAC, 9, 60), byte(1)
		if stays {
			want, there = tagged, 0
		}
		c, got := d.completion(i), d.m.get(at, len(want))
		if be.Uint32(c[44:]) != uint32(len(want)) || c[29]&1 != there || !bytes.Equal(got, want) {
			t.Errorf("frame %d, whose tag is to stay %v: %x, completion %x", i, stays, got, c)
		}
	}
}

func TestSendWithAServiceTag(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	want := frame(1, 2, 60)
	r := d.request(want)
	be.PutUint16(r[28:], 1<<15|1<<0)
	be.PutUint16(r[30:], 0x2064)
	d.submit(d.sender(), r)
	if got := <-l.cable.out; !bytes.Equal(got, slices.Insert(want, 12, 0x88, 0xa8, 0x20, 0x64)) {
		t.Errorf("sent %x", got)
	}
}

func TestSend(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	want := frame(0x020000000009, cardMAC, 100)
	d.submit(w, d.request(want))
	if got := <-l.cable.out; !bytes.Equal(got, want) {
		t.Errorf("sent %x", got)
	}
	r := d.request(want[14:])
	r[7], r[3] = 4, opSend // the first bytes in the request itself
	copy(r[48:], r[32:48])
	r[29] = 14
	copy(r[30:], want[:14])
	d.submit(w, r)
	if got := <-l.cable.out; !bytes.Equal(got, want) {
		t.Errorf("sent from two places %x", got)
	}
	r = d.request(want)
	be.PutUint16(r[28:], 1<<15)
	be.PutUint16(r[30:], 0x2064)
	d.submit(w, r)
	tagged := append(append(bytes.Clone(want[:12]), 0x81, 0, 0x20, 0x64), want[12:]...)
	if got := <-l.cable.out; !bytes.Equal(got, tagged) {
		t.Errorf("sent with a tag %x", got)
	}
	d.settle()
	c := d.completion(2)
	if c[63] != completeSend<<4 || be.Uint16(c[60:]) != 2 || be.Uint32(c[56:]) != opSend<<24|w.number {
		t.Errorf("completion %x", c)
	}
}

func TestSendErrors(t *testing.T) {
	for name, c := range map[string]struct {
		change func(d *driver, r []byte)
		want   syndrome
	}{
		"operation":     {func(_ *driver, r []byte) { r[3] = 0x55 }, wrongOperation},
		"key":           {func(d *driver, r []byte) { with(r, 36, d.key+1) }, wrongProtection},
		"address":       {func(_ *driver, r []byte) { r[40] = 1 }, wrongProtection},
		"huge":          {func(_ *driver, r []byte) { with(r, 32, 1<<30) }, wrongLength},
		"tiny":          {func(_ *driver, r []byte) { with(r, 32, 3) }, wrongLength},
		"inline":        {func(_ *driver, r []byte) { r[28], r[29] = 3, 0xff }, wrongLength},
		"inline by one": {func(_ *driver, r []byte) { r[29] = 19 }, wrongLength},
		"past end":      {func(_ *driver, r []byte) { r[7] = 63 }, wrongOperation},
		"no pieces":     {func(_ *driver, r []byte) { r[3], r[22], r[23] = opSegment, 0, 0 }, wrongLength},
		"no headers":    {func(_ *driver, r []byte) { r[7] = 1 }, wrongOperation},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			d := l.driver(t, 0).open()
			w := d.sender()
			r := d.request(frame(1, 2, 60))
			c.change(d, r)
			d.submit(w, r)
			d.settle()
			if e := d.completion(0); e[63] != failedSend<<4 || syndrome(e[55]) != c.want {
				t.Errorf("completion %x", e)
			}
			d.submit(w, d.request(frame(1, 2, 60)))
			d.settle()
			if e := d.completion(1); e[63] != failedSend<<4 || syndrome(e[55]) != flushed {
				t.Errorf("then %x", e)
			}
			if out := d.ask(with(message(0x907, 16), 8, w.number), 272); out[workContext+1]>>4 != stateError {
				t.Errorf("the queue's state is %#x", out[workContext+1])
			}
			in := message(0x905, pageList)
			d.must(with(in, 8, stateError<<28|w.number)) // back to the start
			in[workContext+1] = stateReady << 4
			d.must(with(in, 8, w.number))
			w.posted = 0
			d.submit(w, d.request(frame(1, 2, 60)))
			d.settle()
			if len(l.cable.out) != 1 {
				t.Error("sends nothing after it was set right")
			}
		})
	}
}

func TestReceive(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.receiver()
	d.steer(w, 0x1234)
	at := d.buffers(w, 2, 2048)
	d.waits(0, 0)
	want := frame(cardMAC, 9, 100)
	l.cable.in <- want
	<-d.m.interrupts
	c := d.completion(0)
	if c[63] != completeReceive<<4 || be.Uint32(c[44:]) != 100 || be.Uint32(c[56:]) != 0x1234 || c[29] != 0 {
		t.Errorf("completion %x", c)
	}
	if got := d.m.get(at[0], 100); !bytes.Equal(got, want) {
		t.Errorf("received %x", got)
	}
	d.waits(1, 1)
	l.cable.in <- append(append(bytes.Clone(want[:12]), 0x81, 0, 0x20, 0x64), want[12:]...)
	<-d.m.interrupts
	c = d.completion(1)
	if c[29] != 1 || be.Uint16(c[30:]) != 0x2064 || be.Uint32(c[44:]) != 100 {
		t.Errorf("with a tag: completion %x", c)
	}
	if got := d.m.get(at[1], 100); !bytes.Equal(got, want) {
		t.Errorf("received without its tag %x", got)
	}
}

func TestReceiveErrors(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	w := d.receiver()
	d.steer(w, 0)
	give := func(size int) {
		d.f.nic.mu.Lock()
		defer d.f.nic.mu.Unlock()
		d.f.deliver(frame(cardMAC, 9, size))
	}
	in := message(0x771, 16)
	set := d.ask(in, 16)[11]
	in = message(0x909, pageList) // the queue counts there from now on
	in[8], in[23] = stateReady<<4, 1<<3
	in[workContext+1], in[workContext+12] = stateReady<<4, set
	with(in, 8, stateReady<<28|w.number)
	d.must(in)
	give(60) // no buffer
	out := d.ask(with(message(0x773, 32), 28, uint32(set)), 272)
	if got := be.Uint32(out[48:]); got != 1 {
		t.Errorf("%d frames found no buffer", got)
	}
	at := d.buffers(w, 1, 64)
	give(100) // too long for its buffer, which waits for the next
	give(61)
	if c := d.completion(0); c[63] != completeReceive<<4 || be.Uint32(c[44:]) != 61 || be.Uint16(c[60:]) != 0 {
		t.Errorf("after one that was too long: %x", c)
	}
	if got := d.m.get(at[0], 61); !bytes.Equal(got, frame(cardMAC, 9, 61)) {
		t.Errorf("received %x", got)
	}
	if out := d.ask(message(0x76f, 16), 528); be.Uint32(out[16+68:]) != 1 {
		t.Errorf("%d were too long", be.Uint32(out[16+68:]))
	}
	d.buffers(w, 1, 64)
	_ = d.m.WriteMemory(w.ring+16+4, be.AppendUint32(nil, d.key+1))
	give(60)
	give(60)
	if got := d.dropped(); got != 1 {
		t.Errorf("a queue in error took a frame, or %d were lost", got)
	}
}

func TestLongSegments(t *testing.T) {
	const most, headers, size = 524280, 54, 1448 // the most is Linux's GSO_MAX_SIZE
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	b := frame(1, 2, headers+most)
	copy(b[12:], []byte{8, 0, 0x45, 0, 0, 0, 0, 0, 0, 0, 64, steering.TCP, 0, 0, 10, 0, 0, 1, 10, 0, 0, 2})
	b[46] = 5 << 4
	r := d.request(nil)
	_ = d.m.WriteMemory(1<<18, b)
	be.PutUint64(r[40:], 1<<18+headers)
	with(r, 32, most)
	r = append(r, make([]byte, 64)...) // the headers are in the request, and so a piece is behind them
	at := headerEnd(headers)
	copy(r[at:], r[32:48])
	copy(r[30:], b[:headers])
	r[3], r[7], r[20] = opSegment, byte((at+16)/16), 0xc0
	be.PutUint16(r[22:], size)
	be.PutUint16(r[28:], headers)
	d.submit(w, r)
	d.settle()
	if c := d.completion(0); c[63] != completeSend<<4 {
		t.Fatalf("completion %x", c)
	}
	var got []byte
	for range (most + size - 1) / size {
		got = append(got, (<-l.cable.out)[headers:]...)
	}
	if !bytes.Equal(got, b[headers:]) || len(l.cable.out) != 0 {
		t.Errorf("%d bytes came, and %d frames too many", len(got), len(l.cable.out))
	}
}

// headerEnd is where the pieces of a request start that has so many bytes of a frame in itself.
func headerEnd(inlined int) int { return 32 + (inlined-2+15)&^15 }

func TestWhatCannotBeFinished(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	want := frame(1, 2, 100) // of no protocol that has a checksum
	r := d.request(want)
	r[20] = 0xc0
	d.submit(w, r)
	if got := <-l.cable.out; !bytes.Equal(got, want) {
		t.Errorf("sent %x", got)
	}
	r = d.request(want[14:])
	r[7], r[3], r[29], r[23] = 4, opSegment, 14, 20
	copy(r[48:], r[32:48])
	copy(r[30:], want[:14])
	d.submit(w, r)
	d.submit(w, d.request(want))
	<-l.cable.out
	d.settle()
	if c := d.completion(2); c[63] != completeSend<<4 || l.nic.Port().Unfinished != 2 || len(l.cable.out) != 0 {
		t.Errorf("completion %x, %+v", c, l.nic.Port())
	}
}

func TestBusyWire(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0).open()
	w := d.sender()
	l.cable.setBusy(true)
	d.submit(w, d.request(frame(1, 2, 60)))
	d.settle() // whatever the wire says
	if len(l.cable.out) != 1 {
		t.Fatalf("%d frames out of a function that was made quiet", len(l.cable.out))
	}
	d.submit(w, d.request(frame(1, 2, 61)))
	l.round()
	if len(l.cable.out) != 1 {
		t.Error("sent on a busy wire")
	}
	l.cable.setBusy(false)
	l.cable.ready <- struct{}{}
	<-l.cable.out
	if got := <-l.cable.out; len(got) != 61 {
		t.Errorf("then sent %d bytes", len(got))
	}
}

func TestScatter(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	w := d.work(0x908, 5) // of two pieces each
	d.steer(w, 0)
	first, second := d.m.page(), d.m.page()
	var b []byte
	for _, at := range []uint64{first, second} {
		b = be.AppendUint32(b, 1<<31|64)
		b = be.AppendUint64(be.AppendUint32(b, d.key), at)
	}
	_ = d.m.WriteMemory(w.ring, b)
	_ = d.m.WriteMemory(w.bell, be.AppendUint32(nil, 1))
	want := frame(cardMAC, 9, 100)
	d.f.nic.mu.Lock()
	d.f.deliver(want)
	d.f.nic.mu.Unlock()
	a, b := d.m.get(first, 65), d.m.get(second, 36)
	if !bytes.Equal(a[:64], want[:64]) || a[64] != 0 || !bytes.Equal(b, want[64:]) {
		t.Errorf("in two pieces %x, %x", a, b)
	}
}

func TestReceiveWithAnotherKey(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	w := d.receiver()
	d.steer(w, 0)
	d.key++
	d.buffers(w, 1, 2048)
	d.f.nic.mu.Lock()
	d.f.deliver(frame(cardMAC, 9, 60))
	d.f.nic.mu.Unlock()
	if c := d.completion(0); c[63] != failedReceive<<4 || syndrome(c[55]) != wrongProtection {
		t.Errorf("completion %x", c)
	}
}
