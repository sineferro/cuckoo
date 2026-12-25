// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"slices"
	"testing"

	"github.com/sineferro/cuckoo/internal/transport"
)

// The driver's own pair changes keys, and whoever posts to it may name memory by any key.
func TestChangingKeys(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	q := d.pair(kindKeys, func(c []byte) { pairSource.Put(c, 3) })
	d.must(q.move(0x502))
	d.must(q.move(0x503, func(c []byte) { pairMTU.Put(c, testMTU) }))
	d.must(q.move(0x504))
	in := message(0x200, pageList)
	c := in[queueContext:]
	keyFree.Put(c, 1)
	keyMode.Put(c, modePages)
	keyRoom.Put(c, 2)
	keyDomain.Put(c, 1)
	name := d.must(in) << 8
	pages := []uint64{d.m.page(), d.m.page(), d.m.page()}
	list := d.m.page()
	for i, p := range pages {
		_ = d.m.WriteMemory(p, bytes.Repeat([]byte{byte(i + 1)}, 4096))
		_ = d.m.WriteMemory(list+uint64(8*i), be.AppendUint64(nil, p|3))
	}
	key := func(flags byte, units uint16, mask uint64, change pairOption) []byte {
		b := make([]byte, 48+64)
		b[0] = flags
		be.PutUint16(b[4:], units)
		be.PutUint64(b[8:], mask)
		change(b[48:])
		return b
	}
	const start = 0x7000_0123
	all := uint64(changesLength | changesShift | changesStart | changesDomain | changesTag | changesFree |
		changesRights<<0 | changesRights<<1 | changesRights<<3)
	made := key(1<<5, 4, all, func(c []byte) { // it says one unit more than there is room for, as Linux does
		keyLength.Put(c, 0x2800)
		keyShift.Put(c, 12)
		keyStart.Put(c, start)
		keyDomain.Put(c, uint64(d.domain))
		keyTag.Put(c, 0x3c)
		keyRights.Put(c, 0x1f)
	})
	q.ask(opKey, name, made, d.segment(list, 64))
	d.wantEnds(end{q.number, 0, completeSend, 0, 0, 0})
	name |= 0x3c
	read := func(address uint64, size int, right byte) []byte {
		b := make([]byte, size)
		d.f.nic.mu.Lock()
		defer d.f.nic.mu.Unlock()
		if !d.f.move(d.domain, name, address, b, right, false) {
			return nil
		}
		return b
	}
	b := read(start, 0x2800, localRead)
	if b == nil || b[0] != 1 || b[4096-0x123-1] != 1 || b[4096-0x123] != 2 || b[8192-0x123] != 3 {
		t.Errorf("pages in another order: %d bytes", len(b))
	}
	if read(start, 1, remoteWrite) == nil || read(start, 1, remoteRead) != nil || read(start, 1, remoteSwap) != nil {
		t.Error("rights are not those that were asked for")
	}
	if read(start-1, 1, localRead) != nil || read(start+0x2800, 1, localRead) != nil {
		t.Error("it reaches past its ends")
	}
	second := key(1<<4, 1, 0, func([]byte) {}) // the last page is now the first as well
	second[7] = 1
	q.ask(opKey, name, second, d.segment(list, 16))
	q.ask(opKey, name, key(1<<7, 0, changesRevocable, func(c []byte) { keyRevocable.Put(c, 1) }))
	d.ends(3)
	if b := read(start, 0x2800, localRead); b == nil || b[0] != 1 || b[8192-0x123] != 1 {
		t.Errorf("after another request: %d bytes", len(b))
	}
	d.look(func(s *state) {
		if !s.Keys[name>>8].Revocable {
			t.Error("it cannot be revoked")
		}
	})
	q.ask(opKey, name, key(1<<7, 0, changesFree, func(c []byte) { keyFree.Put(c, 1) }))
	d.ends(4)
	if read(start, 1, localRead) != nil {
		t.Error("a key that is free is of use")
	}
	q.ask(opKey, name, key(1<<6|1<<7, 0, 0, func([]byte) {}))
	if got, want := fields(d.ends(5)[4]), (end{q.number, 10, failedSend, 0, 0, byte(transport.WrongKey)}); got != want {
		t.Errorf("%+v, not %+v", got, want)
	}
}

// Keys can be made of others, in pieces of any size or of one.
func TestKeysOfKeys(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	pages := []uint64{d.m.page(), d.m.page()}
	_ = d.m.WriteMemory(pages[0], []byte("abcdefgh"))
	_ = d.m.WriteMemory(pages[1], []byte("ABCDEFGH"))
	for _, c := range []struct {
		mode  byte
		sizes [2]uint32
		at    uint64
		want  string
	}{{modeParts, [2]uint32{3, 5}, 1, "bcABCD"}, {modeBlocks, [2]uint32{}, 1<<12 - 2, "\x00\x00ABCD"}} {
		in := message(0x200, pageList+32)
		m := in[queueContext:]
		keyMode.Put(m, uint64(c.mode))
		keyRights.Put(m, 0x1f)
		keyLength.Put(m, 1<<13)
		keyShift.Put(m, 12)
		keyRoom.Put(m, 2)
		keyDomain.Put(m, uint64(d.domain))
		with(in, 96, 2)
		for i, p := range pages {
			copy(in[pageList+16*i:], d.segment(p, int(c.sizes[i])))
		}
		name := d.must(in) << 8
		b := make([]byte, 6)
		d.look(func(s *state) {
			if !d.f.move(d.domain, name, c.at, b, localRead, false) || string(b) != c.want {
				t.Errorf("mode %d: %q", c.mode, b)
			}
			itself := s.Keys[name>>8]
			itself.Parts[0].Key, itself.Parts[0].Address = name, 0
			if d.f.move(d.domain, name, 0, b[:1], localRead, false) {
				t.Error("a key of itself has an end")
			}
		})
		with(in, 96, 3)
		d.wants(in, badInputLength)
	}
}

// made gives a function a key of its own domain, as if a driver had made it.
func (d *driver) made(name uint32, k *key) {
	k.Domain, k.Length = d.domain, 1<<40
	d.look(func(s *state) { s.Keys[name>>8] = k })
}

// The way through keys of keys has as many steps as the card tells its driver, and an end.
func TestDepthOfKeys(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	at := d.m.page()
	const first, all = 0x5000, 0x1f
	d.made(first<<8, &key{Rights: all})
	for i := uint32(1); i <= 4; i++ {
		d.made((first+i)<<8, &key{Rights: all, Mode: modeParts, Room: 1, Parts: []part{{100, (first + i - 1) << 8, 0}}})
	}
	d.look(func(s *state) { s.Keys[first+1].Parts[0].Address = at })
	b := []byte("deep")
	if !d.f.move(d.domain, (first+3)<<8, 0, b, localWrite, true) || string(d.m.get(at, 4)) != "deep" {
		t.Error("three keys above the one that is of memory are too many")
	}
	if d.f.move(d.domain, (first+4)<<8, 0, b, localWrite, true) {
		t.Error("four are not")
	}
}

// Who writes by a key of keys needs a right for that in the key below, and who reads one to read.
func TestRightsBelow(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	at := d.m.page()
	const below, above = 0x5000 << 8, 0x5001 << 8
	for _, mode := range []byte{modeParts, modeBlocks} {
		d.made(above, &key{Rights: remoteRead | remoteWrite, Mode: mode, Shift: 12, Room: 1, Parts: []part{{100, below, at}}})
		for rights, want := range map[byte][2]bool{
			localRead: {true, false}, localWrite: {false, true}, remoteRead | remoteWrite: {false, false},
		} {
			d.made(below, &key{Rights: rights})
			reads := d.f.move(d.domain, above, 0, make([]byte, 4), remoteRead, false)
			writes := d.f.move(d.domain, above, 0, make([]byte, 4), remoteWrite, true)
			if reads != want[0] || writes != want[1] {
				t.Errorf("mode %d, rights %#x: reads %v, writes %v", mode, rights, reads, writes)
			}
		}
	}
}

// Many small parts that each lead through a long list do not hold up the adapter: that ends as a wrong key does.
func TestStepsThroughKeys(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	const memory, long, small = 0x5000 << 8, 0x5001 << 8, 0x5002 << 8
	d.made(memory, &key{Rights: localRead})
	list := make([]part, 1<<20)
	list[len(list)-1] = part{100, memory, 0}
	d.made(long, &key{Rights: localRead, Mode: modeParts, Room: uint32(len(list)), Parts: list})
	d.made(small, &key{Rights: localRead, Mode: modeParts, Room: 32, Parts: slices.Repeat([]part{{1, long, 0}}, 32)})
	if !d.f.move(d.domain, small, 0, make([]byte, 8), localRead, false) {
		t.Error("eight parts are too many")
	}
	if d.f.move(d.domain, small, 0, make([]byte, 32), localRead, false) {
		t.Error("it has gone through more parts than all keys can have")
	}
}

// A peer revokes only the key that it names, tag and all, and only in the domain of the pair that hears of it.
func TestRevokingNamesTheKey(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	a := d.pair(kindReliable)
	const name = 0x5000 << 8
	d.made(name, &key{Rights: localRead, Tag: 7, Revocable: true})
	d.look(func(s *state) {
		h, k := s.Pairs[a.number].at(d.f), s.Keys[name>>8]
		if h.Invalidate(name|8) || k.Free {
			t.Error("another tag will do")
		}
		k.Domain++
		if h.Invalidate(name|7) || k.Free {
			t.Error("another domain will do")
		}
		k.Domain--
		if !h.Invalidate(name|7) || !k.Free {
			t.Error("the key itself is not revoked")
		}
	})
}

func TestKeys(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	in := message(0x200, pageList)
	in[queueContext+2], in[queueContext+7] = 1<<2, 0x11 // to be read from this side
	c := in[queueContext:]
	with(c, 12, d.domain)
	be.PutUint64(c[16:], 0x1000)
	be.PutUint64(c[24:], 0x100)
	name := d.must(in)<<8 | 0x11
	for _, c := range []struct {
		domain, name  uint32
		address, size uint64
		want          bool
	}{
		{d.domain, name, 0x1000, 0x100, true}, {d.domain, name, 0x10ff, 1, true}, {d.domain, name, 0x1001, 0x100, false},
		{d.domain, name, 0xfff, 1, false}, {d.domain, name, 0x1200, 0, false}, {d.domain, name, 0x1000, 1<<64 - 1, false},
		{d.domain + 1, name, 0x1000, 1, false}, {d.domain, name + 1, 0x1000, 1, false},
		{d.domain, d.key, 1 << 40, 1 << 20, true}, {d.domain + 1, d.key, 0, 1, false},
	} {
		got := peek(d, func(*state) bool { return d.f.find(c.domain, c.name, c.address, c.size, localRead) != nil })
		if got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

// The lists of all keys together have a limit, which a key that is gone gives back and which holds after a load too.
func TestKeysTogether(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	in := message(0x200, pageList+2*unit)
	c := in[queueContext:]
	keyMode.Put(c, modePages)
	keyRoom.Put(c, 3)
	be.PutUint32(in[96:], 2)
	first := d.must(in)
	d.look(func(s *state) {
		if s.listed != 2 {
			t.Fatalf("%d units, not 2", s.listed)
		}
		s.listed = maxUnits - 2
	})
	second := d.must(in)
	d.wants(in, noResources)
	d.look(func(s *state) {
		if k := s.Keys[second]; s.list(k, 2, make([]byte, unit)) || !s.list(k, 1, make([]byte, 2*unit)[:unit]) {
			t.Error("a key grows past the limit, or cannot be written again")
		}
	})
	d.must(with(message(0x202, inline), 8, first))
	d.must(in)
	d.wants(in, noResources)
	b, err := d.f.Save()
	if err != nil {
		t.Fatal(err)
	}
	err = d.f.Load(b)
	if listed := peek(d, func(s *state) uint64 { return s.listed }); err != nil || listed != 4 {
		t.Errorf("after a load %d units, not 4: %v", listed, err)
	}
}
