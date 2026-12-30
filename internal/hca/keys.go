// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"slices"

	"github.com/sineferro/cuckoo/internal/bits"
	"github.com/sineferro/cuckoo/internal/transport"
)

// key is what a driver has to name with every address.
type key struct {
	Domain        uint32
	Start, Length uint64
	All           bool // of the memory, whatever its length
	Tag           byte
	Rights        byte
	Free          bool // to be used again, and good for nothing until then
	Revocable     bool // by the other side of a connection
	Mode          byte
	Shift         uint8 // of its pages
	Room          uint32
	Pages         []uint64 // of the modes with pages of one size
	Parts         []part   // of the others
}

// part is a piece of a key that is made of others.
type part struct {
	Size, Key uint32
	Address   uint64
}

// How a key gets from an address that a driver names to the memory's.
const (
	modeDirect = 0
	modePages  = 1
	modeParts  = 2
	modeBlocks = 3 // parts of one size
)

// Rights, as they stand in a key.
const (
	localRead = 1 << iota
	localWrite
	remoteRead
	remoteWrite
	remoteSwap
)

var (
	keyFree      = bits.Field{At: 1, Size: 1}
	keyModeUp    = bits.Field{At: 3, Size: 3}
	keyRights    = bits.Field{At: 17, Size: 5}
	keyMode      = bits.Field{At: 22, Size: 2}
	keyTag       = bits.Field{At: 56, Size: 8}
	keyAll       = bits.Field{At: 96, Size: 1}
	keyRevocable = bits.Field{At: 103, Size: 1}
	keyDomain    = bits.Field{At: 104, Size: 24}
	keyStart     = bits.Field{At: 128, Size: 64}
	keyLength    = bits.Field{At: 192, Size: 64}
	keyRoom      = bits.Field{At: 416, Size: 32}
	keyShift     = bits.Field{At: 474, Size: 6}
)

const (
	keySize  = 64            // of what describes one
	unit     = 16            // of the lists of pages and parts
	maxUnits = 1 << logUnits // of a key, and of all keys of a function together, as they are kept here
	maxDepth = 4             // of keys that are made of others
	maxShift = 63
)

func (f *Function) createKey(in, out []byte) status {
	const listed = 96
	c := in[queueContext:][:keySize]
	k := &key{
		Domain: uint32(keyDomain.Get(c)), Start: keyStart.Get(c), Length: keyLength.Get(c), All: keyAll.Get(c) != 0,
		Tag: byte(keyTag.Get(c)), Rights: byte(keyRights.Get(c)), Free: keyFree.Get(c) != 0, Revocable: keyRevocable.Get(c) != 0,
		Mode: byte(keyMode.Get(c)), Shift: uint8(keyShift.Get(c)), Room: uint32(keyRoom.Get(c)),
	}
	units := be.Uint32(in[listed:])
	if keyModeUp.Get(c) != 0 || k.Room > maxUnits || units > maxUnits {
		return badParameter
	}
	if len(in) < pageList+int(units)*unit {
		return badInputLength
	}
	if units > 0 && k.Room == 0 {
		return badParameter
	}
	if !f.state.list(k, 0, in[pageList:][:units*unit]) {
		return noResources
	}
	n, s := add(&f.state, f.state.Keys, keyNumbers, k)
	if s != ok {
		f.state.listed -= k.units()
	}
	be.PutUint32(out[8:], n)
	return s
}

func (f *Function) destroyKey(in, _ []byte) status {
	n := numberIn(in)
	if k := f.state.Keys[n]; k != nil {
		f.state.listed -= k.units()
	}
	return destroy(f.state.Keys, n)
}

func (k *key) sound() bool { return k.Shift <= maxShift }

// units is how much of its list a key has so far.
func (k *key) units() uint64 { return uint64(len(k.Pages)+1)/2 + uint64(len(k.Parts)) }

// list sets pages or parts of a key, unless all keys together would then have too many.
func (s *state) list(k *key, from uint64, b []byte) bool {
	had := k.units()
	if end := min(from+uint64(len(b))/unit, uint64(k.Room)); end > had && s.listed+end-had > maxUnits {
		return false
	}
	if !k.list(from, b) {
		return false
	}
	s.listed += k.units() - had
	return true
}

// list sets pages or parts from a unit on.
func (k *key) list(from uint64, b []byte) bool {
	if len(b) > 0 && from >= uint64(k.Room) {
		return false
	}
	b = b[:min(uint64(len(b)), (uint64(k.Room)-from)*unit)] // a driver rounds up what it writes
	switch k.Mode {
	case modePages:
		const each = 2
		k.Pages = slices.Grow(k.Pages, max(0, (int(from)+len(b)/unit)*each-len(k.Pages)))
		for i := int(from) * each; len(b) >= 8; i, b = i+1, b[8:] {
			if i >= len(k.Pages) {
				k.Pages = append(k.Pages, make([]uint64, i+1-len(k.Pages))...)
			}
			k.Pages[i] = be.Uint64(b)
		}
	case modeParts, modeBlocks:
		for i := int(from); len(b) >= unit; i, b = i+1, b[unit:] {
			if i >= len(k.Parts) {
				k.Parts = append(k.Parts, make([]part, i+1-len(k.Parts))...)
			}
			k.Parts[i] = part{be.Uint32(b), be.Uint32(b[4:]), be.Uint64(b[8:])}
		}
	}
	return true
}

// find gives a key if a queue may use it in some way for so many bytes at an address.
func (f *Function) find(domain, name uint32, address, size uint64, right byte) *key {
	k := f.state.Keys[name>>8]
	if k == nil || k.Free || k.Tag != byte(name) || k.Domain != domain || k.Rights&right == 0 ||
		!k.All && (address < k.Start || address-k.Start > k.Length || size > k.Length-(address-k.Start)) {
		return nil
	}
	return k
}

// move copies between the memory that a key is for and p.
func (f *Function) move(domain, name uint32, address uint64, p []byte, right byte, write bool) bool {
	steps := maxUnits // that many parts all keys together can have
	return f.dig(domain, name, address, p, right, write, maxDepth, &steps)
}

// dig goes from a key to those that it is made of. Each part that it passes is a step, as parts may be small, empty and many.
func (f *Function) dig(domain, name uint32, address uint64, p []byte, right byte, write bool, depth int, steps *int) bool {
	k := f.find(domain, name, address, uint64(len(p)), right)
	if k == nil || depth == 0 {
		return false
	}
	if k.Mode == modeDirect {
		return f.copy(address, p, write)
	}
	below := byte(localRead)
	if write {
		below = localWrite
	}
	if k.Mode == modeParts {
		at := address - k.Start
		for _, x := range k.Parts {
			if len(p) == 0 {
				break
			}
			if *steps--; *steps < 0 {
				return false
			}
			if at >= uint64(x.Size) {
				at -= uint64(x.Size)
				continue
			}
			n := min(uint64(len(p)), uint64(x.Size)-at)
			if !f.dig(domain, x.Key, x.Address+at, p[:n], below, write, depth-1, steps) {
				return false
			}
			p, at = p[n:], 0
		}
		return len(p) == 0
	}
	page := uint64(1) << k.Shift
	at := address - k.Start + k.Start&(page-1)
	for len(p) > 0 {
		i, offset := at>>k.Shift, at&(page-1)
		n := min(uint64(len(p)), page-offset)
		if k.Mode == modeBlocks {
			if i >= uint64(len(k.Parts)) ||
				!f.dig(domain, k.Parts[i].Key, k.Parts[i].Address+offset, p[:n], below, write, depth-1, steps) {
				return false
			}
		} else {
			const usable = 3
			if i >= uint64(len(k.Pages)) || k.Pages[i]&usable == 0 || !f.copy(k.Pages[i]&^usable+offset, p[:n], write) {
				return false
			}
		}
		p, at = p[n:], at+n
	}
	return true
}

func (f *Function) copy(address uint64, p []byte, write bool) bool {
	if write {
		return f.write(address, p) == nil
	}
	return f.read(address, p) == nil
}

// What a request about a key changes.
const (
	changesLength    = 1 << 0
	changesShift     = 1 << 1
	changesStart     = 1 << 6
	changesDomain    = 1 << 7
	changesRevocable = 1 << 8
	changesTag       = 1 << 13
	changesRights    = 1 << 17 // the first of five, in the order that they stand in
	changesFree      = 1 << 29
)

// remake does a request that changes a key: which it is, what changes, how it then is, and its pages or parts.
func (f *Function) remake(q *pair, request []byte) transport.Status {
	const (
		change, how, lists = 16, 64, 128

		here, ifUsed, ifFree, somewhere = 1 << 7, 1 << 6, 1 << 5, 1 << 4
	)
	if len(request) < lists {
		return transport.LocalOperation
	}
	k := f.state.Keys[be.Uint32(request[12:])>>8]
	u, c := request[change:how], request[how:lists]
	if k == nil || q.Kind != kindKeys && k.Domain != q.Domain {
		return transport.LocalProtection
	}
	if flags := u[0]; flags&ifFree != 0 && !k.Free || flags&ifUsed != 0 && k.Free {
		return transport.WrongKey
	}
	units, from := uint64(be.Uint16(u[4:])), uint64(0)
	if u[0]&somewhere != 0 {
		from = uint64(be.Uint32(u[16:]))<<16 | uint64(be.Uint16(u[6:]))
	}
	if units > 0 {
		b := request[lists:]
		if u[0]&here == 0 {
			if len(b) < unit {
				return transport.LocalOperation
			}
			name, address := be.Uint32(b[4:]), be.Uint64(b[8:])
			domain := q.Domain
			if l := f.state.Keys[name>>8]; l != nil && q.Kind == kindKeys {
				domain = l.Domain
			}
			b = make([]byte, units*unit)
			if !f.move(domain, name, address, b, localRead, false) {
				return transport.LocalProtection
			}
		}
		if !f.state.list(k, from, b[:min(uint64(len(b)), units*unit)]) {
			return transport.LocalOperation
		}
	}
	mask := be.Uint64(u[8:])
	if mask&changesLength != 0 {
		k.Length, k.All = keyLength.Get(c), keyAll.Get(c) != 0
	}
	if mask&changesShift != 0 {
		k.Shift = uint8(keyShift.Get(c))
	}
	if mask&changesStart != 0 {
		k.Start = keyStart.Get(c)
	}
	if mask&changesDomain != 0 {
		k.Domain = uint32(keyDomain.Get(c))
	}
	if mask&changesRevocable != 0 {
		k.Revocable = keyRevocable.Get(c) != 0
	}
	if mask&changesTag != 0 {
		k.Tag = byte(keyTag.Get(c))
	}
	for i := range 5 {
		if mask&(changesRights<<i) != 0 {
			k.Rights = k.Rights&^(1<<i) | byte(keyRights.Get(c))&(1<<i)
		}
	}
	if mask&changesFree != 0 {
		k.Free = keyFree.Get(c) != 0
	}
	return transport.Fine
}
