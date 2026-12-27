// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/cuckoo/internal/infiniband"
	"github.com/sineferro/cuckoo/internal/transport"
)

const (
	ownLID  = 6
	peerLID = 9
	ownGUID = 0x0200000300000001
)

var firstGID = infiniband.Address{0: 0xfe, 1: 0x80, 8: 2, 11: 3, 15: 1}

// infiniband gives a driver whose port is of the InfiniBand kind, and has no switch yet.
func (l *lab) infiniband(t testing.TB) *driver {
	d := l.driver(t, 0)
	b := firmware
	b.InfiniBand = true
	d.f.Reset(b)
	d.start()
	return d.open()
}

// tick has the adapter do what each tick does, after so many seconds.
func (d *driver) tick(seconds float64) {
	n := d.f.nic
	n.mu.Lock()
	defer n.mu.Unlock()
	d.lab.pass(n.timer() + uint64(seconds*float64(time.Second)))
	n.watch()
}

// comes has a datagram come from the switch.
func (d *driver) comes(b []byte) {
	d.f.nic.mu.Lock()
	defer d.f.nic.mu.Unlock()
	d.f.nic.arrive(bytes.Clone(b))
}

// left gives what has left the card since the last time. How much it says that it has sent goes to told.
func (d *driver) left() (all []infiniband.Packet) {
	d.t.Helper()
	for len(d.lab.fabric.out) > 0 {
		p, known := infiniband.Parse(<-d.lab.fabric.out)
		if !known {
			d.t.Error("what leaves is no packet")
		}
		if p.Command == infiniband.Waits {
			d.told = append(d.told, p.Total)
			continue
		}
		all = append(all, p)
	}
	return all
}

func command(c infiniband.Command) []byte { return infiniband.Link(c, ownGUID) }

// news are the events of the port since some event.
func (d *driver) news(from int) (kinds []byte) {
	d.settle()
	for i := from; ; i++ {
		e := d.event(i)
		if e[1] != eventPort || e[40] != 1<<4 {
			return kinds
		}
		kinds = append(kinds, e[3])
	}
}

func (d *driver) wantNews(from int, want ...byte) {
	d.t.Helper()
	if got := d.news(from); !bytes.Equal(got, want) {
		d.t.Errorf("events %d, not %d", got, want)
	}
}

func TestJoining(t *testing.T) {
	d, words := newLab(t).infiniband(t), 0
	asks := func(seconds float64, want bool) {
		t.Helper()
		d.tick(seconds)
		got := d.left()
		words += len(got)
		if (len(got) == 1 && got[0].Command == infiniband.Connect) != want || !want && len(got) > 0 {
			t.Errorf("%+v", got)
		}
	}
	asks(0, true)
	asks(0.5, false)
	asks(0.6, true)
	if d.word(initializing)>>31 != 0 {
		t.Error("the firmware is still starting")
	}
	d.comes(command(infiniband.Connected))
	d.wantNews(0, saysInit)
	asks(9, false) // the switch has only answered, so it may be one that does not repeat itself
	d.comes(command(infiniband.Connected))
	d.comes(command(infiniband.Connected))
	asks(2.9, false)
	asks(0.2, true)
	asks(1.1, true)
	d.comes(command(infiniband.Connected))
	asks(1.1, false)
	d.wantNews(1)
	d.comes(command(infiniband.Shutdown))
	d.wantNews(1, saysDown)
	asks(0.5, false)
	asks(0.6, true)
	d.comes(command(infiniband.Connected))
	d.wantNews(2, saysInit)
	d.lab.nic.BreakPort(true)
	d.wantNews(3, saysDown)
	d.comes(command(infiniband.Connected))
	asks(5, false)
	d.lab.nic.BreakPort(false)
	asks(0, true)
	d.comes(command(infiniband.Connected))
	d.f.Detach()
	if got := d.left(); len(got) != 1 || got[0].Command != infiniband.Disconnect {
		t.Errorf("at the end: %+v", got)
	}
	asks(5, false)
	if words += 1 + len(d.told); d.lab.fabric.words != words {
		t.Errorf("%d of %d went out as what is not counted if it is lost", d.lab.fabric.words, words)
	}
}

// What is of another version of the format may mean anything, so nothing is done but to tell of it, once.
func TestAnotherVersion(t *testing.T) {
	l := newLab(t)
	var log bytes.Buffer
	l.nic.Log = slog.New(slog.NewTextHandler(&log, nil))
	d := l.infiniband(t)
	for _, version := range []byte{1, 1, 8, 1} {
		b := command(infiniband.Connected)
		b[2] |= version
		d.comes(b)
	}
	d.comes([]byte("noise"))
	d.wantNews(0)
	if got := l.nic.port.Errors; got != 5 {
		t.Errorf("%d errors", got)
	}
	for version, want := range map[string]int{"number=1\n": 1, "number=8\n": 1, "another version": 2} {
		if got := strings.Count(log.String(), version); got != want {
			t.Errorf("%q is there %d times, not %d:\n%s", version, got, want, &log)
		}
	}
}

func mad(class, method byte, kind uint16, which uint32, content ...byte) []byte {
	b := make([]byte, madSize)
	b[0], b[1], b[2], b[3] = 1, class, 1, method
	be.PutUint16(b[16:], kind)
	be.PutUint32(b[20:], which)
	copy(b[attributeAt:], content)
	return b
}

// agent asks the card's agents by the driver's command.
func (d *driver) agent(mad []byte) []byte {
	d.t.Helper()
	out := d.ask(append(message(0x50d, inline), mad...), inline+madSize)
	if out[0] != 0 {
		d.t.Fatalf("status %#x", out[0])
	}
	return out[inline:]
}

func (d *driver) info() []byte {
	d.t.Helper()
	return d.agent(mad(classSubnet, methodGet, 0x15, 1))[attributeAt:][:attributeSize]
}

// managed has a manager set something, by a packet from the switch, and gives the answer.
func (d *driver) managed(m []byte) []byte {
	d.t.Helper()
	m[6], m[7] = 1, 1
	d.comes(around(infiniband.Route{To: infiniband.Permissive, From: infiniband.Permissive, Managed: true},
		transport.Header{Opcode: transport.Datagram, Partition: everyone}, m))
	got := d.left()
	if len(got) != 1 {
		d.t.Fatalf("%d answers", len(got))
	}
	h, answer, known := transport.Parse(got[0].Payload)
	if !known || h.Pair != 0 || h.Source != 0 || got[0].To != infiniband.Permissive || got[0].From != infiniband.Permissive ||
		!got[0].Managed {
		d.t.Errorf("%+v in %+v", h, got[0].Route)
	}
	return answer
}

// around makes a datagram.
func around(r infiniband.Route, h transport.Header, payload []byte) []byte {
	b := make([]byte, infiniband.Room, infiniband.Room+transport.MaxHeaders+len(payload)+infiniband.Behind+4)
	b = append(h.Append(b, len(payload)), payload...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return r.Wrap(b, 5)
}

// settings are what a manager wants of the port.
func (d *driver) settings(state byte) []byte {
	b := bytes.Clone(d.info())
	be.PutUint16(b[infoLID:], ownLID)
	be.PutUint16(b[infoManager:], 1)
	b[infoState] = state
	return b
}

// active brings the port up.
func (d *driver) active() *driver {
	d.t.Helper()
	d.comes(command(infiniband.Connected))
	for _, state := range []byte{linkArmed, linkActive} {
		d.managed(mad(classDirected, methodSet, 0x15, 1, d.settings(state)...))
	}
	if got := d.info()[infoState] & 0xf; got != linkActive {
		d.t.Fatalf("state %d", got)
	}
	return d
}

func TestStates(t *testing.T) {
	d := newLab(t).infiniband(t)
	is := func(state, physical byte) {
		t.Helper()
		if b := d.info(); b[infoState]&0xf != state || b[33]>>4 != physical {
			t.Errorf("state %d, physical %d", b[infoState]&0xf, b[33]>>4)
		}
	}
	set := func(b []byte) []byte { return d.managed(mad(classDirected, methodSet, 0x15, 1, b...)) }
	is(linkDown, 2)
	d.comes(command(infiniband.Connected))
	is(linkInit, 5)
	set(d.settings(linkActive))
	is(linkInit, 5) // not without Armed
	d.wantNews(0, saysInit, saysLID)
	a := set(d.settings(linkArmed))
	if a[3] != methodAnswer || be.Uint16(a[4:]) != 1<<15 || a[attributeAt+infoState]&0xf != linkArmed || a[193] != 1 ||
		a[6] != 1 {
		t.Errorf("answer % x", a[:200])
	}
	is(linkArmed, 5)
	d.wantNews(2)
	set(d.settings(linkActive))
	is(linkActive, 5)
	d.wantNews(2, saysActive)
	if !d.lab.nic.Port().Up || !d.lab.nic.Port().Connected {
		t.Error("the port is not up")
	}
	b := d.settings(0)
	b[infoAgain] |= 1 << 7
	b[infoPrefix+7] = 5
	be.PutUint16(b[infoManager:], 2)
	if a := set(b); a[attributeAt+infoAgain]>>7 != 0 {
		t.Error("the wish to register again stays")
	}
	d.wantNews(3, saysLID, saysGUIDs, saysReregister)
	set(d.settings(linkDown))
	is(linkInit, 5)
	d.wantNews(6, saysLID, saysInit)
	for _, x := range []struct {
		at int
		v  byte
	}{{infoLID, 0xc0}, {infoState, 5}, {infoMTU, 0}, {infoMTU, 6 << 4}} {
		b := d.settings(0)
		b[x.at] = x.v
		if got := be.Uint16(set(b)[4:]) &^ (1 << 15); got != madInvalid {
			t.Errorf("%d at %d: status %#x", x.v, x.at, got)
		}
	}
}

func TestPortInfo(t *testing.T) {
	d := newLab(t).infiniband(t)
	b := d.info()
	if be.Uint64(b[infoPrefix:]) != 0xfe80<<48 || b[30] != 2 || b[31] != 2 || b[infoFaster] != 0x88 || b[41] != 5 ||
		be.Uint16(b[60:]) != 1<<10 || be.Uint32(b[20:])&(1<<14|1<<15) != 1<<14|1<<15 {
		t.Errorf("% x", b)
	}
	d.comes(command(infiniband.Connected))
	want := bytes.Clone(b)
	set := bytes.Repeat([]byte{0xff}, attributeSize) // what cannot be set has to stay
	set[infoLID], set[infoState], set[infoMTU], set[infoAgain] = 0, 0, 4<<4|3, 0x12
	clear(set[:infoPrefix]) // no key, which would be asked for
	d.managed(mad(classDirected, methodSet, 0x15, 1, set...))
	got := d.info()
	for i, mask := range map[int]byte{ // what of the rest a manager has no say in
		20: 0xff, 21: 0xff, 22: 0xff, 23: 0xff, 24: 0xff, 25: 0xff, 28: 0xff, 30: 0xff, 31: 0xff, 34: 0x38, 37: 0xf0, 39: 0xff,
		40: 0xff, 41: 0x0f, 42: 0xff, 50: 0xff, 51: 0x80, 52: 0xff, 54: 0xff, 55: 0xff, 56: 0xff, 57: 0xff, 58: 0xff, 59: 0xff,
		60: 0xff, 61: 0xff, 62: 0xff, 63: 0x07,
	} {
		if got[i]&mask != want[i]&mask {
			t.Errorf("byte %d is %#x, not %#x", i, got[i], want[i])
		}
	}
	for _, i := range []int{8, 15, 17, 18, 19, 26, 27, 38, 44, 45, 46, 47, 48, 49, 53} {
		if got[i] != 0xff {
			t.Errorf("byte %d is %#x, though a manager has set it", i, got[i])
		}
	}
	if got[33]&0xf != 0xf {
		t.Errorf("when it is down it is in state %d", got[33]&0xf)
	}
	if got[infoWidth] != 2 || got[infoSpeed] != 0x47 || got[63] != 8<<3 || got[infoVirtualLanes]>>4 != 4 || got[infoMTU] != 0x43 {
		t.Errorf("% x", got)
	}
	set[infoWidth], set[infoSpeed], set[63], set[infoVirtualLanes], set[33] = 0, 0, 0, 0, 0
	d.managed(mad(classDirected, methodSet, 0x15, 1, set...))
	if again := d.info(); !bytes.Equal(again, got) {
		t.Errorf("% x\nis not\n% x", again, got)
	}
}

func TestAgents(t *testing.T) {
	d := newLab(t).infiniband(t)
	d.register(0x6001, true, append([]byte("a machine"), make([]byte, 64-9)...))
	guid := []byte{2, 0, 0, 3, 0, 0, 0, 1}
	other := []byte{2, 0, 0, 3, 0, 0, 0, 9}
	keys := bytes.Repeat([]byte{0x80, 7}, 32)
	weights := bytes.Repeat([]byte{1, 2}, 32)
	for _, c := range []struct {
		name         string
		class, how   byte
		kind         uint16
		which        uint32
		content      []byte
		status       uint16
		want         []byte
		event        byte
		wantedBehind int
	}{
		{name: "description", kind: 0x10, want: []byte("a machine\x00")},
		{name: "node", kind: 0x11, want: bytes.Join([][]byte{{1, 1, 1, 1}, guid, guid, guid, {0, 128, 0x10, 0x21}}, nil)},
		{name: "vendor", kind: 0x11, want: []byte{1, 0, 2, 0xc9}, wantedBehind: 36},
		{name: "a node that is set", kind: 0x11, how: methodSet, status: madUnsupported},
		{name: "GUIDs", kind: 0x14, how: methodSet, content: append(bytes.Clone(other), other...),
			want:  append(bytes.Clone(guid), other...),
			event: saysGUIDs},
		{name: "more GUIDs", kind: 0x14, which: 1, status: madInvalid},
		{name: "partitions", kind: 0x16, want: []byte{0xff, 0xff, 0, 0}},
		{name: "partitions set", kind: 0x16, which: 3, how: methodSet, content: keys, want: keys, event: saysPartitions},
		{name: "partitions beyond", kind: 0x16, which: 4, how: methodSet, status: madInvalid},
		{name: "lanes", kind: 0x17, how: methodSet, content: []byte{0x01, 0x23}, want: []byte{0x01, 0x23, 0}},
		{name: "weights", kind: 0x18, which: 4 << 16, how: methodSet, content: weights, want: weights},
		{name: "no weights", kind: 0x18, which: 5 << 16, how: methodSet, status: madInvalid},
		{name: "no such port", kind: 0x15, which: 2, status: madInvalid},
		{name: "more about ports", kind: 0x15, which: 1 << 31, want: []byte{0}},
		{name: "none", kind: 0xff90, status: madUnsupported},
		{name: "what is counted", class: classPerformance, kind: 1, want: []byte{1, 1, 2, 0}},
		{name: "counters", class: classPerformance, kind: 0x12, content: []byte{0, 1}, want: []byte{0, 1, 0}},
		{name: "counters of no port", class: classPerformance, kind: 0x12, content: []byte{0, 2}, status: madInvalid},
		{name: "samples", class: classPerformance, kind: 0x10, content: []byte{0, 1}, status: madUnsupported},
		{name: "congestion", class: 0x21, kind: 1, status: madUnsupported},
	} {
		class, how := max(c.class, classSubnet), max(c.how, methodGet)
		before := len(d.news(0))
		a := d.agent(mad(class, how, c.kind, c.which, c.content...))
		if a[3] != methodAnswer || be.Uint16(a[4:]) != c.status || !bytes.HasPrefix(a[attributeAt+c.wantedBehind:], c.want) {
			t.Errorf("%s: % x", c.name, a[:attributeAt+attributeSize])
		}
		if got := d.news(before); c.event != 0 && !bytes.Equal(got, []byte{c.event}) || c.event == 0 && len(got) > 0 {
			t.Errorf("%s: events %d", c.name, got)
		}
	}
	newLab(t).driver(t, 0).wants(append(message(0x50d, inline), make([]byte, madSize)...), badParameter) // Ethernet has none
}

// Without the port's key nothing is set, and by its protection nothing is told. The driver may do all.
func TestManagersKey(t *testing.T) {
	d := newLab(t).infiniband(t).active()
	b := d.settings(0)
	b[7], b[infoLMC] = 5, 2<<6
	d.managed(mad(classDirected, methodSet, 0x15, 1, b...))
	r := infiniband.Route{To: ownLID, From: peerLID, Managed: true}
	h := transport.Header{Opcode: transport.Datagram, Partition: everyone}
	for _, method := range []byte{methodGet, methodSet} {
		m := mad(classSubnet, method, 0x15, 1, b...)
		if d.comes(around(r, h, m)); len(d.left()) != 0 {
			t.Errorf("method %d is answered without the key", method)
		}
		m[31] = 5
		d.comes(around(r, h, m))
		if got := d.left(); len(got) != 1 || got[0].To != peerLID || got[0].From != ownLID {
			t.Errorf("method %d with the key: %+v", method, got)
		}
	}
	d.wants(append(message(0x50d, inline), mad(classSubnet, methodGet, 0x15, 1)...), badParameter)
	d.agent(func() []byte { m := mad(classSubnet, methodGet, 0x15, 1); m[31] = 5; return m }())
	in := append(message(0x50d, inline), mad(classSubnet, methodGet, 0x15, 1)...)
	in[7] = 1
	if out := d.ask(in, inline+madSize); out[0] != 0 {
		t.Errorf("the driver: status %#x", out[0])
	}
}

// How far the manager's key protects the port is up to the manager. What is refused is counted.
func TestHowFarTheKeyProtects(t *testing.T) {
	const key, violations = 7, 44
	for level, want := range []struct{ told, violations, key byte }{{1, 1, 5}, {1, 1, 0}, {0, 2, 0}, {0, 2, 0}} {
		d := newLab(t).infiniband(t).active()
		b := d.settings(0)
		b[key], b[infoLMC] = 5, byte(level)<<6
		d.managed(mad(classDirected, methodSet, 0x15, 1, b...))
		ask := func(method, with byte) []infiniband.Packet {
			m := mad(classSubnet, method, 0x15, 1, b...)
			m[31] = with
			d.comes(around(infiniband.Route{To: ownLID, From: peerLID, Managed: true},
				transport.Header{Opcode: transport.Datagram, Partition: everyone}, m))
			return d.left()
		}
		shown := func(p infiniband.Packet) byte {
			_, answer, _ := transport.Parse(p.Payload)
			return answer[attributeAt+key]
		}
		got := ask(methodGet, 0)
		if len(got) != int(want.told) || len(got) > 0 && shown(got[0]) != want.key {
			t.Errorf("level %d: %+v without the key", level, got)
		}
		if got := ask(methodSet, 0); len(got) != 0 {
			t.Errorf("level %d: something is set without the key", level)
		}
		if got := ask(methodGet, 5); len(got) != 1 || shown(got[0]) != 5 {
			t.Errorf("level %d: %+v with the key", level, got)
		}
		in := append(message(0x50d, inline), mad(classSubnet, methodGet, 0x15, 1)...)
		in[7] = 1 // the driver needs none
		out := d.ask(in, inline+madSize)[inline+attributeAt:]
		if got := be.Uint16(out[violations:]); out[key] != 5 || got != uint16(want.violations) {
			t.Errorf("level %d: %d violations, not %d", level, got, want.violations)
		}
		d.look(func(*state) { be.PutUint16(d.lab.nic.port.Link.Info[violations:], 0xffff) })
		ask(methodSet, 0)
		if got := be.Uint16(d.ask(in, inline+madSize)[inline+attributeAt+violations:]); got != 0xffff {
			t.Errorf("level %d: %d violations, though they do not go round", level, got)
		}
	}
}

// Queue pair 0 has datagrams only.
func TestRequestThatIsNoDatagram(t *testing.T) {
	d := newLab(t).infiniband(t).active()
	r := infiniband.Route{To: ownLID, From: peerLID, Managed: true}
	d.comes(around(r, transport.Header{Opcode: 4, Partition: everyone}, mad(classSubnet, methodGet, 0x15, 1)))
	if got := d.left(); len(got) != 0 {
		t.Errorf("it is answered: %+v", got)
	}
}

// onFabric is where a datagram on InfiniBand is to go.
func onFabric(key, pair uint32, lid uint16, to *infiniband.Address) []byte {
	b := make([]byte, 48)
	with(b, 0, key)
	with(b, 8, 1<<31|pair)
	b[12] = 3 // level
	be.PutUint16(b[14:], lid)
	if to != nil {
		b[27] = 8
		with(b, 28, 1<<30|0xabc)
		copy(b[32:], to[:])
	}
	return b
}

// over has a pair send to another by LIDs.
func (q *testPair) over(remote uint32, options ...pairOption) *testPair {
	d := q.d
	d.t.Helper()
	d.must(q.move(0x502, func(c []byte) {
		pairRights.Put(c, 7)
		pairQKey.Put(c, 0x1234)
		for _, o := range options {
			o(c)
		}
	}))
	d.must(q.move(0x503, func(c []byte) {
		pairRemote.Put(c, uint64(remote))
		pairMTU.Put(c, testMTU)
		pairExpected.Put(c, 100)
		for _, o := range options {
			o(c)
		}
		pathPartition.Put(c, 0) // mlx5_ib gives it with the first command only
	}))
	d.must(q.move(0x504, func(c []byte) {
		pairNextSend.Put(c, 100)
		pathTimeout.Put(c, 14)
		pairRetries.Put(c, 7)
		pairNotReady.Put(c, 7)
		pairReads.Put(c, 2)
	}))
	return q
}

func lidOption(lid uint16) pairOption {
	return func(c []byte) { pathLID.Put(c, uint64(lid)); pathLevel.Put(c, 2) }
}

func TestConnectionsOnTheFabric(t *testing.T) {
	d := newLab(t).infiniband(t).active()
	a, b := d.pair(kindReliable), d.pair(kindReliable)
	a.over(b.number, lidOption(ownLID))
	b.over(a.number, lidOption(ownLID))
	data := bytes.Repeat([]byte("0123456"), 100)
	from := d.m.page()
	_ = d.m.WriteMemory(from, data)
	at := b.take(1000)
	a.ask(opSend, 0, d.segment(from, 700))
	d.wantEnds(end{a.number, 0, completeSend, 700, 0, 0}, end{b.number, 0, completeReceive, 700, 0, 0})
	if !bytes.Equal(d.m.get(at, 700), data) || len(d.left()) != 0 {
		t.Error("with itself")
	}

	c := d.pair(kindReliable).over(0x4242, lidOption(peerLID), func(c []byte) {
		pathGlobal.Put(c, 1)
		pathHops.Put(c, 9)
		pathClass.Put(c, 0x81)
		pathFlow.Put(c, 0xabc)
		copy(c[pathTo:], firstGID[:])
	})
	c.ask(opSend, 0, d.segment(from, 5))
	d.wait(func() bool { return len(d.lab.fabric.out) > 0 })
	p := d.left()[0]
	h, payload, known := transport.Parse(p.Payload)
	if !known || h.Pair != 0x4242 || h.Partition != everyone || string(payload) != "01234" || p.To != peerLID ||
		p.From != ownLID ||
		p.Level != 2 || p.Managed || *p.Global != (infiniband.Global{From: firstGID, To: firstGID,
		Class: 0x81, Hops: 9, Flow: 0xabc}) {
		t.Errorf("%+v %+v %q in %+v", h, p.Route, payload, p.Global)
	}
	ack := transport.Header{Opcode: 0x11, Pair: c.number, PSN: 100, Partition: 0x7fff, Syndrome: 0x1f}
	d.comes(around(infiniband.Route{To: ownLID + 1, From: peerLID}, ack, nil)) // for another port
	ack.Partition = 0x8001
	d.comes(around(infiniband.Route{To: ownLID, From: peerLID}, ack, nil)) // of another partition
	d.settle()
	if n := len(d.ends(2)); n != 2 {
		t.Error("it was taken")
	}
	if got := be.Uint16(d.info()[infoPartitionErrors:]); got != 1 {
		t.Errorf("%d errors of partitions", got)
	}
	d.look(func(*state) { d.lab.nic.port.Link.PartitionErrors = 0xffff })
	d.comes(around(infiniband.Route{To: ownLID, From: peerLID}, ack, nil))
	if got := be.Uint16(d.info()[infoPartitionErrors:]); got != 0xffff {
		t.Errorf("%d errors of partitions, though they do not go round", got)
	}
	ack.Partition = 0x7fff
	d.comes(around(infiniband.Route{To: ownLID, From: peerLID}, ack, nil))
	d.ends(3)
}

func TestDatagramsOnTheFabric(t *testing.T) {
	d := newLab(t).infiniband(t)
	early := d.pair(kindDatagram).over(0)
	early.ask(opSend, 0, onFabric(1<<31, 5, peerLID, nil), d.segment(d.m.page(), 9))
	d.ends(1)
	d.active()
	if len(d.left()) != 0 {
		t.Error("something leaves before the port is active")
	}
	general := func(c []byte) { pairQKey.Put(c, 0x80010000) }
	second := func(c []byte) { pathPartition.Put(c, 1) }
	a, b, special, subnet := d.pair(kindDatagram), d.pair(kindDatagram), d.pair(kindManagement), d.pair(kindSubnet)
	for _, q := range []*testPair{a, b, special, subnet} {
		q.over(0)
	}
	named := d.pair(kindDatagram, func(c []byte) { pairNamed.Put(c, management) }).over(0, general, second)
	d.managed(mad(classDirected, methodSet, 0x16, 0, 0x7f, 0xff, 0x80, 5))
	from := d.m.page()
	_ = d.m.WriteMemory(from, []byte("a datagram"))
	first, other := b.take(100), special.take(100)
	b.take(100)
	d.comes(around(infiniband.Route{To: ownLID, From: peerLID}, transport.Header{Opcode: transport.Datagram, Partition: 0x7fff,
		Pair: b.number, QKey: 0x1234, Source: 5}, []byte("two limited ones")))
	d.comes(around(infiniband.Route{To: ownLID, From: peerLID, Level: 4, Global: &infiniband.Global{From: firstGID}},
		transport.Header{Opcode: transport.Datagram, Partition: everyone, Pair: b.number, QKey: 0x1234, Source: 5},
		[]byte("full")))
	named.ask(opSend, 0, onFabric(1<<31, management, ownLID, nil), d.segment(from, 10))
	d.wantEnds(end{early.number, 0, completeSend, 0, 0, 0}, end{named.number, 0, completeSend, 0, 0, 0},
		end{b.number, 0, completeReceive, 44, everyone, 0}, end{special.number, 0, completeReceive, 50, 0x8005, 0})
	for _, e := range d.ends(4) {
		switch from, lid := be.Uint32(e[24:]), be.Uint16(e[22:]); {
		case e[63]>>4 == completeSend:
		case be.Uint32(e[56:]) == b.number && (from != 1<<28|4<<24|5 || lid != peerLID),
			be.Uint32(e[56:]) == special.number && (from != 3<<24|management || lid != ownLID):
			t.Errorf("from %#x at %d", from, lid)
		}
	}
	if got := d.m.get(first, 44); got[0] != 6<<4 || !bytes.Equal(got[8:24], firstGID[:]) || string(got[40:]) != "full" {
		t.Errorf("% x", got)
	}
	if got := d.m.get(other, 50); string(got[40:]) != "a datagram" {
		t.Errorf("% x", got)
	}

	// What the card does not answer itself is for the pair of the subnet's management, as an answer to a program here.
	at := subnet.take(400)
	reply := mad(classDirected, methodAnswer, 0x15, 1, 1, 2, 3)
	h := transport.Header{Opcode: transport.Datagram, Partition: everyone}
	d.comes(around(infiniband.Route{To: infiniband.Permissive, From: infiniband.Permissive, Managed: true}, h, reply))
	_ = d.m.WriteMemory(from, reply)
	subnet.ask(opSend, 0, onFabric(0, 0, infiniband.Permissive, nil), d.segment(from, madSize))
	d.ends(6)
	if got := d.m.get(at+networkRoom, madSize); !bytes.Equal(got, reply) {
		t.Errorf("% x", got[:80])
	}
	out := d.left()
	if len(out) != 1 || !out[0].Managed || out[0].To != infiniband.Permissive || out[0].From != infiniband.Permissive {
		t.Fatalf("%+v", out)
	}
	if h, payload, _ := transport.Parse(out[0].Payload); h.Pair != 0 || h.Source != 0 || h.QKey != 0 || h.Partition != everyone ||
		!bytes.Equal(payload, reply) {
		t.Errorf("%+v", h)
	}
}

func TestGroupsOnTheFabric(t *testing.T) {
	d := newLab(t).infiniband(t).active()
	group := infiniband.Address{0: 0xff, 15: 9}
	var pairs []*testPair
	for range 2 {
		q := d.pair(kindDatagram).over(0)
		q.take(100)
		pairs = append(pairs, q)
		in := with(message(0x806, 32), 8, q.number)
		copy(in[16:], group[:])
		d.must(in)
	}
	pairs[0].ask(opSend, 0, onFabric(0x1234, indexMask, 0xc003, &group), d.segment(d.m.page(), 1))
	d.wantEnds(end{pairs[0].number, 0, completeSend, 0, 0, 0}, end{pairs[1].number, 0, completeReceive, 41, everyone, 0})
	out := d.left()
	if len(out) != 1 || out[0].To != 0xc003 || out[0].Global == nil || out[0].Global.To != group {
		t.Errorf("%+v", out)
	}
	h := transport.Header{Opcode: transport.Datagram, Partition: everyone, Pair: indexMask, QKey: 0x1234, Source: pairs[0].number}
	d.comes(around(infiniband.Route{To: 0xc003, From: peerLID, Global: &infiniband.Global{To: group}}, h, []byte{1}))
	d.comes(around(infiniband.Route{To: 0xc003, From: peerLID}, h, []byte{1})) // says of no group
	d.ends(3)
	b := d.ask(message(0x770, 16), 512)
	for i, want := range []uint64{2, 2, 2, 1} { // to one, which the manager did, and to many, received and sent
		if got := be.Uint64(b[48+16*i:]); got != want {
			t.Errorf("counter %d is %d, not %d", i, got, want)
		}
	}
}

// A pair keeps its partition from the time that it is initialized, until the driver names another one.
func TestPartitionOfAPair(t *testing.T) {
	d := newLab(t).infiniband(t).active()
	d.managed(mad(classDirected, methodSet, 0x16, 0, 0xff, 0xff, 0x80, 5, 0x80, 6))
	q := d.pair(kindReliable).over(0x4242, lidOption(peerLID), func(c []byte) { pathPartition.Put(c, 1) })
	sends := func(want uint16) {
		t.Helper()
		d.left() // some may have been sent again
		q.ask(opSend, 0, d.segment(d.m.page(), 5))
		d.wait(func() bool { return len(d.lab.fabric.out) > 0 })
		if h, _, _ := transport.Parse(d.left()[0].Payload); h.Partition != want {
			t.Errorf("partition %#x", h.Partition)
		}
	}
	sends(0x8005)
	other := func(c []byte) { pathPartition.Put(c, 2) }
	d.must(with(q.move(0x505, other), 16, 1<<4))
	sends(0x8006)
	d.must(with(message(0x501, 16), 8, q.number))
	q = d.pair(kindReliable)
	d.must(q.move(0x502, func(c []byte) { pathPartition.Put(c, 1); pathOwner.Put(c, 1) }))
	d.must(with(q.move(0x503, lidOption(peerLID), other, func(c []byte) { pairMTU.Put(c, testMTU) }), 16, 1<<4))
	d.must(q.move(0x504))
	sends(0x8006)
	out := d.ask(with(message(0x50b, 16), 8, q.number), pairContext+pairContextSize)
	if got := pathOwner.Get(out[pairContext:]); got != 1 {
		t.Errorf("port %d", got)
	}
}

func TestDatagramOverTheMTU(t *testing.T) {
	d := newLab(t).infiniband(t).active()
	b := d.settings(0)
	b[infoMTU] = 1 << 4
	d.managed(mad(classDirected, methodSet, 0x15, 1, b...))
	q := d.pair(kindDatagram).over(0)
	from := d.m.page()
	q.ask(opSend, 0, onFabric(0x1234, 5, peerLID, nil), d.segment(from, 256))
	q.ask(opSend, 0, onFabric(0x1234, 5, peerLID, nil), d.segment(from, 257))
	d.wantEnds(end{q.number, 0, completeSend, 0, 0, 0}, end{q.number, 2, failedSend, 0, 0, byte(transport.LocalLength)})
}

func TestCountersOfTheFabric(t *testing.T) {
	d := newLab(t).infiniband(t).active()
	d.lab.nic.AddErrors(7)
	q := d.pair(kindDatagram).over(0)
	q.ask(opSend, 0, onFabric(0x1234, 5, peerLID, nil), d.segment(d.m.page(), 8))
	d.ends(1)
	d.comes(command(infiniband.Shutdown))
	q.ask(opSend, 0, onFabric(0x1234, 5, peerLID, nil), d.segment(d.m.page(), 8))
	d.ends(2)
	counted := func() [4]uint64 {
		b := d.register(0x5008, false, append([]byte{0, 1, 0, 0x20}, make([]byte, 252)...))[8:]
		return [4]uint64{uint64(be.Uint16(b)), uint64(b[3]), uint64(be.Uint16(b[10:])),
			be.Uint64(d.ask(message(0x770, 16), 512)[64:])}
	}
	if got := counted(); got != [4]uint64{7, 1, 1, 3} {
		t.Errorf("%d", got)
	}
	for _, x := range []struct {
		which byte // of those that are here
		want  [4]uint64
	}{
		{1 << 1, [4]uint64{7, 1, 1, 3}}, {1 << 2, [4]uint64{7, 0, 1, 3}}, {1 << 6, [4]uint64{7, 0, 0, 3}},
		{1 << 3, [4]uint64{0, 0, 0, 3}},
	} {
		d.agent(mad(classPerformance, methodSet, 0x12, 0, 0, 1, 0, x.which))
		if got := counted(); got != x.want {
			t.Errorf("without %#x: %d, not %d", x.which, got, x.want)
		}
	}
	if a := d.agent(mad(classPerformance, methodSet, 0x12, 0, 0, 1, 0xff, 0xff)); be.Uint16(a[4:]) != 0 || a[3] != methodAnswer {
		t.Errorf("% x", a[:8])
	}
	if got := counted(); got != [4]uint64{} {
		t.Errorf("afterwards %d", got)
	}
}

// Whoever asks queue pair 1 for the counters gets them from the card, as the driver leaves it to that.
func TestAskingForCounters(t *testing.T) {
	d := newLab(t).infiniband(t).active()
	special := d.pair(kindManagement).over(0)
	special.take(400)
	d.lab.nic.AddErrors(7)
	d.look(func(s *state) {
		s.Vport.SentRDMA, s.Vport.ReceivedRDMA = [2]load{{10, 4000}, {1, 400}}, [2]load{{20, 8000}, {2, 1 << 40}}
	})
	h := transport.Header{Opcode: transport.Datagram, Partition: 0x7fff, Pair: management, QKey: managementQKey, Source: 5}
	ask := func(kind uint16) []byte {
		t.Helper()
		d.comes(around(infiniband.Route{To: ownLID, From: peerLID, Level: 3}, h, mad(classPerformance, methodGet, kind, 0, 0, 1)))
		out := d.left()
		if len(out) != 1 {
			t.Fatalf("%d answers", len(out))
		}
		a, answer, _ := transport.Parse(out[0].Payload)
		if out[0].To != peerLID || out[0].Level != 3 || out[0].Managed || a.Pair != 5 || a.Source != management ||
			a.QKey != managementQKey || a.Partition != everyone || answer[3] != methodAnswer || be.Uint16(answer[4:]) != 0 {
			t.Errorf("%+v in %+v: % x", a, out[0].Route, answer[:8])
		}
		return answer[attributeAt:]
	}
	b := ask(0x12)
	if be.Uint16(b[4:]) != 7 || be.Uint16(b[8:]) != 7 || be.Uint32(b[24:]) != 1100 || be.Uint32(b[28:]) != 1<<32-1 ||
		be.Uint32(b[32:]) != 11 || be.Uint32(b[36:]) != 23 { // with this request
		t.Errorf("% x", b[:40])
	}
	b = ask(0x1d)
	for i, want := range []uint64{12, 24, 11, 22, 1, 2} { // with two requests and one answer
		if got := be.Uint64(b[24+8*i:]); got != want {
			t.Errorf("counter %d is %d, not %d", i, got, want)
		}
	}
	h.Partition = 5 // of others
	d.comes(around(infiniband.Route{To: ownLID, From: peerLID}, h, mad(classPerformance, methodGet, 0x12, 0, 0, 1)))
	h.Partition, h.QKey = everyone, 1
	d.comes(around(infiniband.Route{To: ownLID, From: peerLID}, h, mad(classPerformance, methodGet, 0x12, 0, 0, 1)))
	taken := peek(d, func(s *state) uint16 { return s.Pairs[special.number].Taken })
	if got := len(d.left()); got != 0 || taken != 0 {
		t.Errorf("%d answers to those who may not ask", got)
	}
	h.QKey = managementQKey
	d.comes(around(infiniband.Route{To: ownLID, From: peerLID}, h, mad(classPerformance, methodAnswer, 0x12, 0)))
	d.wantEnds(end{special.number, 0, completeReceive, networkRoom + madSize, everyone, 0})
}

// The longer counters are cleared by bits of their own.
func TestClearingLongCounters(t *testing.T) {
	d := newLab(t).infiniband(t)
	counted := func() (c [4]uint64) {
		b := d.agent(mad(classPerformance, methodGet, 0x1d, 0, 0, 1))[attributeAt+8:]
		for i := range c {
			c[i] = be.Uint64(b[8*i:])
		}
		return c
	}
	d.look(func(s *state) {
		s.Vport.SentRDMA, s.Vport.ReceivedRDMA = [2]load{{1, 40}, {2, 80}}, [2]load{{3, 120}, {4, 160}}
	})
	for _, x := range []struct {
		which byte
		want  [4]uint64
	}{{0, [4]uint64{30, 70, 3, 7}}, {1 << 0, [4]uint64{0, 70, 3, 7}}, {1 << 3, [4]uint64{0, 70, 3, 0}},
		{1 << 1, [4]uint64{0, 0, 3, 0}}, {1 << 2, [4]uint64{}}} {
		d.agent(mad(classPerformance, methodSet, 0x1d, 0, 0, 1, 0, x.which))
		if got := counted(); got != x.want {
			t.Errorf("without %#x: %d, not %d", x.which, got, x.want)
		}
	}
}

// Of a port that is not there nothing is cleared.
func TestClearingCountersOfNoPort(t *testing.T) {
	d := newLab(t).infiniband(t)
	d.lab.nic.AddErrors(7)
	d.look(func(s *state) { s.Vport.SentRDMA[0].Frames = 5 })
	for _, kind := range []uint16{0x12, 0x1d} {
		if a := d.agent(mad(classPerformance, methodSet, kind, 0, 0, 2, 0xff, 0xff)); be.Uint16(a[4:]) != madInvalid {
			t.Errorf("%#x: status %#x", kind, be.Uint16(a[4:]))
		}
	}
	d.look(func(s *state) {
		if d.lab.nic.port.Errors != 7 || s.Vport.SentRDMA[0].Frames != 5 {
			t.Error("the counters of the port are cleared")
		}
	})
}

// A port has as many LIDs as its mask says.
func TestLIDsOfAPort(t *testing.T) {
	const base, last, outside = 8, 11, 5
	d := newLab(t).infiniband(t).active()
	b := d.settings(0)
	be.PutUint16(b[infoLID:], base)
	b[infoLMC] = 2
	d.managed(mad(classDirected, methodSet, 0x15, 1, b...))
	a, other := d.pair(kindDatagram).over(0), d.pair(kindDatagram).over(0)
	other.take(100)
	h := transport.Header{Opcode: transport.Datagram, Partition: everyone, Pair: other.number, QKey: 0x1234, Source: 5}
	for _, lid := range []uint16{base - 1, last + 1} {
		d.comes(around(infiniband.Route{To: lid, From: outside}, h, []byte("of others")))
	}
	a.ask(opSend, 0, onFabric(0x1234, other.number, last, nil), d.segment(d.m.page(), 3))
	d.wantEnds(end{a.number, 0, completeSend, 0, 0, 0}, end{other.number, 0, completeReceive, networkRoom + 3, everyone, 0})
	for _, e := range d.ends(2) {
		if e[63]>>4 == completeReceive && e[17] != last-base {
			t.Errorf("it came to the LID %d of the port's", e[17])
		}
	}
	if got := d.left(); len(got) != 0 {
		t.Errorf("%+v has left", got)
	}

	h.Pair, h.QKey = management, managementQKey
	d.comes(around(infiniband.Route{To: base + 2, From: outside}, h, mad(classPerformance, methodGet, 0x12, 0, 0, 1)))
	if got := d.left(); len(got) != 1 || got[0].From != base+2 { // by which who asked knows the answer
		t.Errorf("asked at %d, the answer is %+v", base+2, got)
	}
}

func TestVportOfTheFabric(t *testing.T) {
	d := newLab(t).infiniband(t).active()
	b := d.settings(0)
	b[infoLMC], b[infoMTU] = 2, 5<<4|3
	d.managed(mad(classDirected, methodSet, 0x15, 1, b...))
	d.managed(mad(classDirected, methodSet, 0x16, 0, 0xff, 0xff, 0x80, 5))
	c := d.ask(message(0x762, 16), 16+128)[16:]
	if c[32] != 1<<6 || c[34] != 5<<4 || c[35] != linkActive<<4|linkActive || be.Uint16(c[96:]) != ownLID || c[99] != 2<<5|18 ||
		be.Uint16(c[100:]) != 1 || c[102] != 3<<4 || be.Uint32(c[64:]) != be.Uint32(b[infoAbilities:]) ||
		be.Uint16(c[74:]) != 1<<10 {
		t.Errorf("% x", c)
	}
	for i := range 3 {
		if be.Uint64(c[40+8*i:]) != ownGUID {
			t.Errorf("GUID %d of % x", i, c[40:64])
		}
	}
	ask := message(0x765, 16)
	be.PutUint16(ask[14:], 1)
	if got := d.ask(ask, 20); be.Uint16(got[18:]) != 0x8005 {
		t.Errorf("a key: % x", got)
	}
	be.PutUint16(ask[14:], 0xffff)
	if got := d.ask(ask, 16+4*maxPartitions); be.Uint16(got[18:]) != everyone || be.Uint16(got[22:]) != 0x8005 {
		t.Errorf("all keys: % x", got[:24])
	}
	be.PutUint16(ask[14:], maxPartitions)
	d.wants(ask, badIndex)
	newLab(t).driver(t, 0).wants(message(0x762, 16), badParameter)
}

func TestAbilitiesOfInfiniBand(t *testing.T) {
	d := newLab(t).infiniband(t)
	ask := func(group uint32) []byte { return d.ask(with(message(0x100, 16), 4, group<<1|1), 16+4096)[16:] }
	for _, list := range [][]ability{ofEthernet, manager} {
		for _, a := range list {
			if v := a.field.Get(ask(groupGeneral)); v != 0 {
				t.Errorf("%s is %d", a.what, v)
			}
		}
	}
	for _, group := range []uint32{groupEthernet, groupRoCE, groupTables, groupSwitch} {
		if !bytes.Equal(ask(group), make([]byte, 4096)) {
			t.Errorf("group %d has something", group)
		}
	}
	d.wants(d.address(0, [16]byte{1}, cardMAC, 2), badParameter)
	in, _ := newLab(t).driver(t, 0).open().pairCommand(kindSubnet)
	newLab(t).driver(t, 0).open().wants(in, badParameter)
}

// A port that was saved is up where it is loaded, and its switch hears at once where that is.
func TestSavingAFabricPort(t *testing.T) {
	d := newLab(t).infiniband(t)
	d.tick(0.5) // it asks, and would again a second later
	d.left()
	d.active()
	d.f.Quiesce()
	b, err := d.f.Save()
	if err != nil {
		t.Fatal(err)
	}
	other := newLab(t).driver(t, 0)
	other.f.Quiesce()
	if err := other.f.Load(b); err != nil {
		t.Fatal(err)
	}
	other.f.Resume()
	other.tick(0)
	if got := other.left(); len(got) != 1 || got[0].Command != infiniband.Connect {
		t.Errorf("%+v", got)
	}
	if got := other.f.nic.port.Link; got.State != linkActive || got.lid() != ownLID {
		t.Errorf("state %d, LID %d", got.State, got.lid())
	}
}
