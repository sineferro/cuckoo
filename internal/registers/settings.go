// SPDX-License-Identifier: Apache-2.0

package registers

import (
	"errors"
	"maps"
	"slices"

	"github.com/sineferro/cuckoo/internal/flash"
)

// The settings that a card has, by the types that tools give them: a class, for some a port, and a number.
const (
	port1 = 1<<24 | 1<<16

	addresses       = 2
	addressAbility  = 3
	computer        = 12 // of the card's own
	computerAbility = 13
	virtualization  = 128
	bootROMAbility  = 257
	virtualAbility  = 129
	linkType        = port1 | 18
	dataCenterLink  = port1 | 398
	linkWithoutHost = port1 | 400

	bootROM = 3 << 24
)

const (
	valid       = 1 << 31
	onePhysical = 1 << 16 // function, beside a number of virtual ones
)

type kind struct {
	fixed bool
	own   bool                       // only a card that has a computer of its own has it
	value func(id Identity) []uint32 // by default
	check func(id Identity, v []uint32) bool
}

const (
	infiniBand = 1 << 2
	ethernet   = 2 << 2
)

// What the setting of the computer has in its first word: that it is one that can rule the port, and that it does not.
const (
	embedded = 1
	direct   = 1 << 8
)

var kinds = map[uint32]kind{
	addresses: {fixed: true, value: func(id Identity) []uint32 {
		return []uint32{uint32(id.MAC >> 32), uint32(id.MAC), uint32(id.GUID >> 32), uint32(id.GUID)}
	}},
	addressAbility: {fixed: true, value: func(Identity) []uint32 { return []uint32{0, 1<<16 | 1} }},
	computer: {own: true, value: func(id Identity) []uint32 {
		if id.Direct {
			return []uint32{embedded | direct, 0, 0, 0}
		}
		return []uint32{embedded, 0, 0, 0}
	}, check: func(_ Identity, v []uint32) bool { return v[0]&^direct == embedded && v[1]|v[2]|v[3] == 0 }},
	computerAbility: {own: true, fixed: true, value: func(Identity) []uint32 {
		const canBeDirect, canBeEmbedded = 1 << 25, 1 << 30
		return []uint32{canBeDirect | canBeEmbedded, 0, 0, 0}
	}},
	virtualization: {value: func(id Identity) []uint32 {
		if id.VFs == 0 {
			return []uint32{valid, onePhysical, 0}
		}
		return []uint32{valid, valid | onePhysical | uint32(id.VFs), 0}
	}, check: func(id Identity, v []uint32) bool { return int(v[1]&0xffff) <= id.MaxVFs }},
	virtualAbility: {fixed: true, value: func(id Identity) []uint32 {
		return []uint32{valid, valid | onePhysical | uint32(id.MaxVFs), 0, 0, 0}
	}},
	linkType: {value: func(id Identity) []uint32 {
		if id.InfiniBand {
			return []uint32{infiniBand}
		}
		return []uint32{ethernet}
	}, check: func(id Identity, v []uint32) bool {
		return v[0]&0xc == infiniBand && !id.Computer || v[0]&0xc == ethernet
	}},
	dataCenterLink:  {value: func(Identity) []uint32 { return []uint32{0} }},
	linkWithoutHost: {value: func(Identity) []uint32 { return []uint32{0} }},
	// What a card keeps for a boot ROM, and has no use for itself. Tools take it for granted that these are there.
	bootROMAbility: {fixed: true, value: func(Identity) []uint32 { return []uint32{0} }}, // no ROM
	bootROM | 405:  {value: func(Identity) []uint32 { return []uint32{0} }},
	bootROM | 406:  {value: func(Identity) []uint32 { return []uint32{0} }},
	bootROM | 514:  {value: func(Identity) []uint32 { return []uint32{0, 0, 0} }},
	bootROM | 518:  {value: func(Identity) []uint32 { return []uint32{0} }},
	bootROM | 545:  {value: func(Identity) []uint32 { return []uint32{0} }},
	bootROM | 546:  {value: func(Identity) []uint32 { return []uint32{0} }},
}

// kind gives a setting that this card has.
func (r *Registers) kind(setting uint32) (kind, bool) {
	k, known := kinds[setting]
	return k, known && (r.id.Computer || !k.own)
}

// fits tells if a tool could set a setting to this. What reads one takes it for granted.
func (r *Registers) fits(setting uint32, value []byte) bool {
	k, known := r.kind(setting)
	return known && !k.fixed && len(value) == 4*len(k.value(r.id)) && (k.check == nil || k.check(r.id, unpack(value)))
}

// Misfits gives those of some settings that this card does not take, as they are damaged or were made when it allowed more.
func (r *Registers) Misfits(settings map[uint32][]byte) (misfits []uint32) {
	for _, setting := range slices.Sorted(maps.Keys(settings)) {
		if !r.fits(setting, settings[setting]) {
			misfits = append(misfits, setting)
		}
	}
	return misfits
}

func unpack(b []byte) []uint32 {
	v := make([]uint32, len(b)/4)
	for i := range v {
		v[i] = be.Uint32(b[4*i:])
	}
	return v
}

// read gives a setting out of those that differ from the defaults.
func (r *Registers) read(from map[uint32][]byte, setting uint32) []uint32 {
	if b, set := from[setting]; set {
		return unpack(b)
	}
	return kinds[setting].value(r.id)
}

// InfiniBand tells what the port is now.
func (r *Registers) InfiniBand() bool { return r.read(r.Current, linkType)[0]&0xc == infiniBand }

// NextInfiniBand tells what the port will be once the firmware starts again, by the settings that were made.
func (r *Registers) NextInfiniBand() bool {
	return r.read(r.flash.Settings, linkType)[0]&0xc == infiniBand
}

// Direct tells if the server has the port itself, and not the card's own computer.
func (r *Registers) Direct() bool { return r.isDirect(r.Current) }

// NextDirect tells the same of the firmware's next start.
func (r *Registers) NextDirect() bool { return r.isDirect(r.flash.Settings) }

func (r *Registers) isDirect(settings map[uint32][]byte) bool {
	return r.read(settings, computer)[0]&direct != 0
}

// SetDirect has it be so from the firmware's next start on.
func (r *Registers) SetDirect(is bool) error {
	v := uint32(embedded)
	if is {
		v |= direct
	}
	return r.flash.Set(computer, append(be.AppendUint32(nil, v), make([]byte, 12)...))
}

// VFs is the number of virtual functions that the card has now. With an InfiniBand port there are none.
func (r *Registers) VFs() int {
	if r.InfiniBand() {
		return 0
	}
	v := r.read(r.Current, virtualization)[1]
	if v&valid == 0 {
		return 0
	}
	return int(v & 0xffff)
}

const (
	settingHeader = 12
	lengthMask    = 0x1ff
	wantCurrent   = 1 << 22
	wantDefault   = 1 << 23
)

func (r *Registers) setting(set bool, b []byte) Status {
	header, setting := be.Uint32(b), be.Uint32(b[4:])
	if _, known := r.kind(setting); !known {
		return BadParameter
	}
	data := b[settingHeader:]
	if set {
		length := int(header & lengthMask)
		if length > len(data) || !r.fits(setting, data[:length]) {
			return BadParameter
		}
		return r.kept(r.flash.Set(setting, append([]byte(nil), data[:length]...)))
	}
	var from map[uint32][]byte
	switch {
	case header&wantDefault != 0:
	case header&wantCurrent != 0:
		from = r.Current
	default:
		from = r.flash.Settings
	}
	var value []byte
	for _, v := range r.read(from, setting) {
		value = be.AppendUint32(value, v)
	}
	if len(data) < len(value) {
		return BadParameter
	}
	clear(data)
	copy(data, value)
	be.PutUint32(b, header&^lengthMask|uint32(len(value)))
	return OK
}

// kept is the answer to a change of the flash. A tool hears no more than that it failed, so the log has the reason: once until a
// change works again, as a tool may try for ever, and not for a fault that was asked for.
func (r *Registers) kept(err error) Status {
	if err == nil {
		r.full = false
		return OK
	}
	if !r.full && !errors.Is(err, flash.ErrWrite) {
		r.full = true
		r.log.Error("the flash could not be written", "error", err)
	}
	return InternalError
}

func (r *Registers) forgetSetting(set bool, b []byte) Status {
	if k, known := r.kind(be.Uint32(b[4:])); !set || !known || k.fixed {
		return BadParameter
	}
	return r.kept(r.flash.Set(be.Uint32(b[4:]), nil))
}

func (r *Registers) forgetSettings(set bool, _ []byte) Status {
	if !set {
		return BadParameter
	}
	return r.kept(r.flash.ResetSettings())
}

func (r *Registers) settingAbility(_ bool, b []byte) Status {
	const readable, writable = 1, 2
	k, known := r.kind(be.Uint32(b))
	switch b[7] = 0; {
	case known && k.fixed:
		b[7] = readable
	case known:
		b[7] = readable | writable
	}
	return OK
}

func (r *Registers) settingsAbility(_ bool, b []byte) Status {
	const defaults, current = 1, 2
	be.PutUint32(b, defaults|current)
	return OK
}
