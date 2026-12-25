// SPDX-License-Identifier: Apache-2.0

package steering

import (
	"encoding/hex"
	"errors"
	"net/netip"
	"slices"
	"testing"
)

// segment is a frame with TCP or UDP over IPv4 or IPv6.
func segment(from, to string, protocol byte, tags ...uint16) []byte {
	a, b := netip.MustParseAddrPort(from), netip.MustParseAddrPort(to)
	f := []byte{2, 0, 0, 0, 0, 2, 2, 0, 0, 0, 0, 1}
	for _, tag := range tags {
		f = be.AppendUint16(be.AppendUint16(f, TypeCTag), tag)
	}
	l4 := make([]byte, 24)
	be.PutUint16(l4, a.Port())
	be.PutUint16(l4[2:], b.Port())
	l4[12], l4[13] = 5<<4, 0x12
	if a.Addr().Is4() {
		f = append(f, 8, 0, 0x45, 0x68, 0, byte(20+len(l4)), 0, 1, 0x40, 0, 64, protocol, 0, 0)
	} else {
		f = append(f, 0x86, 0xdd, 0x66, 0x80, 0, 0, 0, byte(len(l4)), protocol, 64)
	}
	f = append(append(f, a.Addr().AsSlice()...), b.Addr().AsSlice()...)
	return append(f, l4...)
}

func TestParse(t *testing.T) {
	v4 := segment("10.0.0.1:100", "10.0.0.2:200", TCP)
	v6 := segment("[fd00::1]:100", "[fd00::2]:200", UDP, 5)
	type want struct{ version, network, l4, end int }
	for name, c := range map[string]struct {
		frame []byte
		want  want
	}{
		"IPv4":             {v4, want{4, 14, 34, 58}},
		"with padding":     {append(slices.Clone(v4), 0, 0), want{4, 14, 34, 58}},
		"IPv6 with a tag":  {v6, want{6, 18, 58, 82}},
		"two tags":         {segment("1.0.0.1:1", "1.0.0.2:2", TCP, 5, 6), want{4, 22, 42, 66}},
		"cut short":        {v4[:40], want{0, 14, 0, 40}},
		"cut in a tag":     {v6[:15], want{0, 0, 0, 15}},
		"no frame":         {v4[:5], want{0, 0, 0, 5}},
		"another protocol": {segment("1.0.0.1:1", "1.0.0.2:2", 47), want{4, 14, 0, 58}},
	} {
		p := Parse(c.frame)
		if got := (want{p.Version, p.Network, p.L4, p.End}); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
	const hops, routing, fragment, authentication, destination = 0, 43, 44, 51, 60
	for name, c := range map[string]struct {
		headers  []byte // but for their first bytes
		first    byte
		l4       int
		protocol byte
		fragment bool
	}{
		"options of hops": {[]byte{UDP, 0, 1, 4, 0, 0, 0, 0}, hops, 62, UDP, false},
		"three": {slices.Concat([]byte{destination, 1}, make([]byte, 14),
			[]byte{routing, 0, 1, 4, 0, 0, 0, 0, UDP, 0, 2, 0, 0, 0, 0, 0}), hops, 86, UDP, false},
		"on the way":             {append([]byte{UDP, 2, 2, 1}, make([]byte, 20)...), routing, 0, routing, false},
		"longer than the packet": {[]byte{UDP, 9, 1, 4, 0, 0, 0, 0}, destination, 0, UDP, false},
		"a fragment": {[]byte{fragment, 0, 1, 4, 0, 0, 0, 0,
			UDP, 0, 0, 1, 0, 0, 0, 1}, destination, 0, fragment, true},
		"another": {[]byte{UDP, 0, 0, 0, 0, 0, 0, 0}, authentication, 0, authentication, false},
	} {
		f := slices.Insert(segment("[fd00::1]:100", "[fd00::2]:200", UDP), 54, c.headers...)
		f[20] = c.first
		be.PutUint16(f[18:], uint16(len(f)-54))
		if p := Parse(f); p.L4 != c.l4 || p.Protocol != c.protocol || p.Fragment != c.fragment || p.End != len(f) {
			t.Errorf("%s: %+v", name, p)
		}
	}
	short := slices.Clone(segment("[fd00::1]:100", "[fd00::2]:200", UDP)[:56]) // with two bytes of a header of options
	short[19], short[20] = 2, destination
	if p := Parse(short); p.L4 != 0 || p.End != 56 {
		t.Errorf("a header that is cut short: %+v", p)
	}
	later := slices.Clone(v4)
	later[21] = 3
	if p := Parse(later); !p.Fragment || p.L4 != 0 || Parse(v4).Fragment {
		t.Error("a fragment", p)
	}
}

func TestKey(t *testing.T) {
	bytes := func(k Key) (b []byte) {
		for _, v := range k {
			b = be.AppendUint64(b, v)
		}
		return b
	}
	p := Parse(segment("10.0.0.1:100", "10.0.0.2:200", TCP, 0x6005))
	want := make([]byte, keySize)
	copy(want, []byte{2, 0, 0, 0, 0, 1, 8, 0, 2, 0, 0, 0, 0, 2, 0x60, 5, TCP, 0x68, 0x88, 0x12, 0, 100, 0, 200})
	copy(want[44:], []byte{10, 0, 0, 1})
	copy(want[60:], []byte{10, 0, 0, 2})
	want[71] = 3
	if got := bytes(p.Key(3)); !slices.Equal(got, want) {
		t.Errorf("TCP over IPv4\n%x\n%x", got, want)
	}
	p = Parse(segment("[fd00::1]:100", "[fd00::2]:200", UDP))
	want = make([]byte, keySize)
	copy(want, []byte{2, 0, 0, 0, 0, 1, 0x86, 0xdd, 2, 0, 0, 0, 0, 2, 0, 0, UDP, 0x68, 0xc})
	copy(want[28:], []byte{0, 100, 0, 200, 0xfd})
	want[47], want[48], want[63] = 1, 0xfd, 2
	if got := bytes(p.Key(0)); !slices.Equal(got, want) {
		t.Errorf("UDP over IPv6\n%x\n%x", got, want)
	}
	p = Parse(segment("10.0.0.1:100", "10.0.0.2:200", TCP, 5, 6))
	if got := bytes(p.Key(0))[14:16]; !slices.Equal(got, []byte{0, 5}) {
		t.Errorf("the first of two tags is %x", got)
	}
}

func TestKnownFields(t *testing.T) {
	filled := Key{}
	for _, f := range [][]byte{
		segment("255.255.255.255:65535", "255.255.255.255:65535", TCP, 0xffff),
		segment("[ffff::1]:65535", "[fd00::2]:65535", UDP),
	} {
		p := Parse(f)
		for i, v := range p.Key(0xffff) {
			filled[i] |= v
		}
	}
	if !filled.Within(&Known) {
		t.Errorf("fills in %x", filled)
	}
	for at, want := range map[int]bool{23: true, 24: false, 27: false, 28: true, 63: true, 67: false, 71: true, 72: false} {
		b := make([]byte, keySize)
		b[at] = 1
		if k := MakeKey(b); k.Within(&Known) != want {
			t.Errorf("byte %d", at)
		}
	}
}

// The numbers are those of the verification suite that Microsoft gives for receive side scaling.
func TestHash(t *testing.T) {
	var secret [HashKeySize]byte
	known := "6d5a56da255b0ec24167253d43a38fb0d0ca2bcbae7b30b477cb2da38030f20c6a42b73bbeac01fa"
	if _, err := hex.Decode(secret[:], []byte(known)); err != nil {
		t.Fatal(err)
	}
	const addresses = SourceAddress | DestinationAddress
	const all = addresses | SourcePort | DestinationPort
	four := Parse(segment("66.9.149.187:2794", "161.142.100.80:1766", TCP))
	six := Parse(segment("[3ffe:2501:200:1fff::7]:2794", "[3ffe:2501:200:3::1]:1766", TCP))
	for i, c := range []struct {
		p      Packet
		fields int
		want   uint32
	}{{four, all, 0x51ccc178}, {four, addresses, 0x323e8fc2}, {six, all, 0x40207d3d}, {six, addresses, 0x2cc18cd5}} {
		if got := c.p.Hash(&secret, c.fields, false); got != c.want {
			t.Errorf("%d: %#x, want %#x", i, got, c.want)
		}
	}
	back := Parse(segment("161.142.100.80:1766", "66.9.149.187:2794", TCP))
	if four.Hash(&secret, all, true) != back.Hash(&secret, all, true) ||
		four.Hash(&secret, all, false) == back.Hash(&secret, all, false) {
		t.Error("a symmetric hash is the same both ways, and another is not")
	}
	there, back := Parse(segment("1.0.0.1:5", "1.0.0.1:6", TCP)), Parse(segment("1.0.0.1:6", "1.0.0.1:5", TCP))
	if there.Hash(&secret, all, true) != back.Hash(&secret, all, true) {
		t.Error("a symmetric hash goes by the ports where the addresses are the same")
	}
	if arp := Parse(make([]byte, 60)); arp.Hash(&secret, all, true) != 0 {
		t.Error("no IP, no hash")
	}
}

func mask(set ...int) (k Key) {
	b := make([]byte, keySize)
	for _, i := range set {
		b[i] = 0xff
	}
	return MakeKey(b)
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func TestTables(t *testing.T) {
	var s Tables
	key := func(protocol byte) Key { p := Parse(segment("1.0.0.1:1", "1.0.0.2:2", protocol)); return p.Key(0) }
	tcp, other := key(TCP), key(UDP)
	if _, there := s.Run(Receive, tcp); there {
		t.Error("a frame ran through no table")
	}
	first, a, _ := s.Create(Receive, 8)
	second, b, _ := s.Create(Receive, 4)
	protocols := must[uint32](t)(s.AddGroup(a, Group{From: 2, To: 5, Mask: mask(16)}))
	all := must[uint32](t)(s.AddGroup(a, Group{From: 6, To: 7}))
	rest := must[uint32](t)(s.AddGroup(b, Group{From: 0, To: 3}))
	tir := func(n uint32) Destination { return Destination{ToTIR, n} }
	set := func(table *Table, e Entry, want error) {
		t.Helper()
		if err := s.Set(table, e); !errors.Is(err, want) {
			t.Errorf("%+v: %v, want %v", e, err, want)
		}
	}
	run := func(k Key, want ...Destination) Result {
		t.Helper()
		r, there := s.Run(Receive, k)
		if !there || !slices.Equal(r.To, want) {
			t.Errorf("%+v, want %+v", r, want)
		}
		return r
	}
	if err := s.SetRoot(Switch, first); !errors.Is(err, ErrUnknown) {
		t.Error("a table is the root of another kind", err)
	}
	if err := s.SetRoot(Receive, first); err != nil {
		t.Fatal(err)
	}
	run(tcp)
	set(a, Entry{Index: 2, Group: protocols, Value: tcp, Action: Forward, Tag: 9, To: []Destination{tir(1), tir(2)}}, nil)
	set(a, Entry{Index: 6, Group: all, Action: Forward, Tag: 7, To: []Destination{{ToTable, second}, tir(3)}}, nil)
	set(a, Entry{Index: 6, Group: protocols}, ErrRange)
	set(a, Entry{Index: 1, Group: protocols}, ErrRange)
	set(a, Entry{Index: 2, Group: rest}, ErrUnknown)
	set(b, Entry{Index: 0, Group: rest, Action: Forward, To: []Destination{tir(4), tir(3)}}, nil)
	if r := run(tcp, tir(1), tir(2)); r.Tag != 9 {
		t.Error("tag", r.Tag)
	}
	if r := run(other, tir(4), tir(3)); r.Tag != 7 {
		t.Error("a rule without a tag has changed it to", r.Tag)
	}

	set(a, Entry{Index: 2, Group: protocols, Value: tcp, Action: Drop}, nil)
	if r := run(tcp); !r.Dropped {
		t.Error("not dropped")
	}
	if err := a.Remove(2); err != nil || !errors.Is(a.Remove(2), ErrUnknown) {
		t.Error("removing an entry", err)
	}
	run(tcp, tir(4), tir(3))
	if err := a.RemoveGroup(all); err != nil || !errors.Is(a.RemoveGroup(all), ErrUnknown) {
		t.Error("removing a group", err)
	}
	run(tcp)
	a.HasMiss, a.Miss = true, second
	run(tcp, tir(4), tir(3))
	b.HasMiss, b.Miss = true, first
	if err := b.Remove(0); err != nil {
		t.Fatal(err)
	}
	run(tcp) // in circles
	if s.Destroy(Receive, second) != nil || !errors.Is(s.Destroy(Receive, second), ErrUnknown) {
		t.Error("destroying")
	}
	run(tcp) // to a table that is not there
	if s.Destroy(Receive, first) != nil {
		t.Error("destroying the root")
	}
	if _, there := s.Run(Receive, tcp); there {
		t.Error("the root is gone, and frames still run")
	}
}

func TestLimits(t *testing.T) {
	var s Tables
	if _, _, err := s.Create(Receive, maxEntries+1); !errors.Is(err, ErrLimit) {
		t.Error("too large a table", err)
	}
	_, table, _ := s.Create(Receive, 4)
	for _, g := range []Group{{From: 2, To: 1}, {From: 0, To: 4}} {
		if _, err := s.AddGroup(table, g); !errors.Is(err, ErrRange) {
			t.Error(g, err)
		}
	}
	for range maxTables - 1 {
		if _, _, err := s.Create(Receive, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.Create(Receive, 1); !errors.Is(err, ErrLimit) {
		t.Error("too many tables", err)
	}
}

func TestGroupsOfOneTable(t *testing.T) {
	var s Tables
	_, table, _ := s.Create(Receive, 1)
	for range 1024 {
		must[uint32](t)(s.AddGroup(table, Group{}))
	}
	if _, err := s.AddGroup(table, Group{}); !errors.Is(err, ErrLimit) {
		t.Error("too many groups", err)
	}
}

// What all tables have together has limits too, and what is gone gives its room back.
func TestLimitsTogether(t *testing.T) {
	var s Tables
	var tables []*Table
	for range 17 {
		_, table, err := s.Create(Receive, 1<<16)
		if err != nil {
			t.Fatal(err)
		}
		tables = append(tables, table)
	}
	last := tables[16]
	for _, table := range tables[:16] {
		table.Groups = map[uint32]Group{}
		for i := range uint32(1024) {
			table.Groups[1000+i] = Group{}
		}
	}
	add := func(table *Table) error {
		_, err := s.AddGroup(table, Group{To: 1<<16 - 1})
		return err
	}
	if err := add(last); !errors.Is(err, ErrLimit) {
		t.Error("too many groups", err)
	}
	for _, table := range tables[:2] {
		if err := table.RemoveGroup(1000); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(add(last), add(tables[0])); err != nil {
		t.Error("no room for groups after some are gone", err)
	}
	group := func(table *Table) (id uint32) {
		for id = range table.Groups {
			if table.Groups[id].To != 0 {
				break
			}
		}
		return id
	}
	set := func(table *Table, index uint32, destinations int, want error) {
		t.Helper()
		e := Entry{Index: index, Group: group(table), Action: Forward, To: make([]Destination, destinations)}
		if err := s.Set(table, e); !errors.Is(err, want) {
			t.Errorf("entry %d with %d destinations: %v, not %v", index, destinations, err, want)
		}
	}

	for i, table := range tables[:2] {
		table.Entries = make([]Entry, 1<<16-i)
		for j := range table.Entries {
			table.Entries[j].Index = uint32(j)
		}
	}
	set(last, 0, 1, nil)
	set(last, 1, 1, ErrLimit)
	set(last, 0, 2, nil) // in the place of the other
	if err := tables[1].Remove(5); err != nil {
		t.Fatal(err)
	}
	set(last, 1, 1, nil)

	tables[1].Entries = nil
	set(tables[0], 7, 1<<18-3, nil)
	set(last, 2, 1, ErrLimit)
	set(last, 2, 0, nil)
	set(last, 0, 1, nil)
	set(last, 2, 1, nil)
	set(tables[0], 7, 1<<18-2, ErrLimit)
	set(tables[0], 7, 0, nil)
}

// Commands have 24 bits for a number, and one that is in use is not given again.
func TestNumbersGoRound(t *testing.T) {
	var s Tables
	first, table, _ := s.Create(Receive, 1)
	group := must[uint32](t)(s.AddGroup(table, Group{}))
	s.Next = 1<<24 - 2
	last, _, _ := s.Create(Receive, 1)
	next, _, _ := s.Create(Receive, 1)
	if first != 1 || last != 1<<24-1 || next != 2 {
		t.Errorf("tables %d, %d and %d", first, last, next)
	}
	s.Next = group - 1
	if again := must[uint32](t)(s.AddGroup(table, Group{})); again == group || again == 0 {
		t.Errorf("group %d has the number of another", again)
	}
}
