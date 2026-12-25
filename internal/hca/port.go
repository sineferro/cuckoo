// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"slices"
	"time"

	"github.com/sineferro/cuckoo/internal/bits"
	"github.com/sineferro/cuckoo/internal/steering"
)

// port is the plug that all functions share, and what somebody has broken there.
type port struct {
	InfiniBand bool // its kind
	Link       link // of that kind

	Disabled  bool // by the driver
	Unplugged bool // there is nobody at the other end
	Broken    bool // so somebody wants it
	MTU       uint16
	Downs     uint32 // times that the link went down

	Sent, Received traffic
	Lost, TooLong  uint64     // of those that came in
	Sizes          [10]uint64 // of those that came in, by the longest of each
	Unsent         uint64
	Unfinished     uint64 // checksums and segments that were asked for in vain
	Excused        uint64 // frames that a cable has dropped, and that are in Unsent already or to be forgotten
	Errors         uint64 // of symbols and checksums on the wire

	LoseAfter, LoseFrames int
	Delay                 uint64 // of frames that leave
	Late                  []late // in order
	LateBytes             int

	Arrived [][]byte // frames that the card has, and has not looked at

	logged byte   // the state of the link that the log had last
	quiet  uint64 // time until which it gets no other
}

const (
	overhead = 22 // of a frame over what it carries: addresses, type, one tag, checksum
	maxMTU   = 9000 + overhead
	checksum = 4 // which the wire has behind each frame
)

var longest = []int{64, 127, 255, 511, 1023, 1518, 2047, 4095, 8191, 10239}

// reset is by the physical function. What went by, and what is broken, stays.
func (p *port) reset(n *NIC) {
	p.Disabled, p.MTU, p.Arrived = false, maxMTU, nil
	p.Link.reset(n.GUID, n.Speed, n.Lanes)
	p.Unplugged = n.unplugged()
}

// recount has the port count from nothing again, whose cables have dropped so many frames so far.
func (p *port) recount(dropped uint64) {
	p.Sent, p.Received, p.Sizes = traffic{}, traffic{}, [len(p.Sizes)]uint64{}
	p.Lost, p.TooLong, p.Unfinished, p.Errors, p.Downs = 0, 0, 0, 0, 0
	p.Unsent, p.Excused = 0, dropped
}

func (p *port) up() bool {
	if p.InfiniBand {
		return p.Link.State == linkActive
	}
	return !p.Disabled && !p.Unplugged && !p.Broken
}

// traffic counts frames and their bytes.
type traffic [3]load

type load struct{ Frames, Bytes uint64 }

func (l *load) add(frame []byte) {
	l.Frames++
	l.Bytes += uint64(len(frame))
}

// The places in traffic. Snapshots have them, so a change here changes the version in state.go.
const (
	unicast = iota
	multicast
	broadcast
)

func (t *traffic) count(frame []byte) {
	kind := unicast
	if steering.Multicast(frame) {
		kind = multicast
		if string(frame[:min(6, len(frame))]) == "\xff\xff\xff\xff\xff\xff" {
			kind = broadcast
		}
	}
	t[kind].add(frame)
}

func (t *traffic) all() (frames, octets uint64) {
	for _, k := range t {
		frames, octets = frames+k.Frames, octets+k.Bytes
	}
	return frames, octets
}

// watch looks at the plug, and tells the functions whose link has changed.
func (n *NIC) watch() {
	if n.port.InfiniBand {
		n.join()
	}
	n.tell()
}

// says is what a function is to know of the port, as the events for it have it.
func (f *Function) says() byte {
	switch p := &f.nic.port; {
	case p.InfiniBand && (p.Link.State == linkInit || p.Link.State == linkArmed):
		return saysInit
	case f.linked():
		return saysActive
	}
	return saysDown
}

// unplugged tells if there is nobody at the other end now.
func (n *NIC) unplugged() bool {
	if n.port.InfiniBand {
		return n.port.Link.State == linkDown
	}
	return !n.Wire.Connected()
}

// report writes the state of an InfiniBand port to the log if it is another one. After each it waits a while, as nobody can read
// of a link that flaps as fast as it does, and then has the state that there is.
func (n *NIC) report() {
	const pause = uint64(time.Second)
	p, now := &n.port, n.timer()
	if !p.InfiniBand || p.Link.State == p.logged || now < p.quiet {
		return
	}
	p.logged, p.quiet = p.Link.State, now+pause
	n.Log.Info("the InfiniBand port has another state", "state", linkStates[p.logged])
}

func (n *NIC) tell() {
	const number = 1 << 4
	n.port.Unplugged = n.unplugged()
	n.report()
	for _, f := range n.functions {
		if f.quiet || f.off.Load() {
			continue
		}
		if l := &n.port.Link; f.physical() {
			for kind := byte(saysLID); kind <= saysReregister; kind++ {
				if l.Changes>>kind&1 != 0 {
					f.raise(eventPort, kind, []byte{8: number})
				}
			}
			l.Changes = 0
		}
		if now := f.says(); now != f.state.PortSaid {
			if f.state.PortSaid = now; now == saysDown && f.physical() {
				n.port.Downs++
			}
			f.raise(eventPort, now, []byte{8: number})
		}
	}
}

// arrive takes a frame off the wire.
func (n *NIC) arrive(frame []byte) {
	p := &n.port
	switch {
	case p.InfiniBand && !p.Broken:
		n.functions[0].hear(frame)
		return
	case !p.up():
		p.Lost++
		return
	case len(frame)+checksum > int(p.MTU):
		p.TooLong++
		return
	}
	p.Received.count(frame)
	size, _ := slices.BinarySearch(longest, len(frame)+checksum)
	p.Sizes[size]++
	packet := steering.Parse(frame)
	n.route(uplink, &packet)
}

// The registers of the port, and one of the host's.
var portRegisters map[uint16]func(f *Function, set bool, b []byte) status

func init() {
	portRegisters = map[uint16]func(f *Function, set bool, b []byte) status{
		0x5001: (*Function).abilitiesRegister,
		0x5002: (*Function).lanesRegister,
		0x5003: (*Function).mtuRegister,
		0x5004: (*Function).speedRegister,
		0x5006: (*Function).stateRegister,
		0x5007: (*Function).pauseRegister,
		0x5008: (*Function).countersRegister,
		0x507f: (*Function).portAbilities,
		0x6001: (*Function).nameRegister,
		0x7004: (*Function).endianRegister,
	}
}

// abilitiesRegister is for what the machine's programs can do for the subnet, such as to manage it.
func (f *Function) abilitiesRegister(set bool, b []byte) status {
	const all = 4
	if len(b) < all+16 || !f.nic.port.InfiniBand {
		return badParameter
	}
	abilities := f.nic.port.Link.Info[infoAbilities:][:4]
	if set {
		copy(abilities, b[all:])
	}
	copy(b[all:], abilities)
	return ok
}

func (f *Function) lanesRegister(set bool, b []byte) status {
	if set || len(b) < 4+4*f.nic.Lanes {
		return badParameter
	}
	b[3] = byte(f.nic.Lanes)
	for i := range f.nic.Lanes {
		be.PutUint32(b[4+4*i:], uint32(i)<<24|uint32(i)<<16)
	}
	return ok
}

func (f *Function) mtuRegister(set bool, b []byte) status {
	if len(b) < 16 {
		return badParameter
	}
	const least = 68 + overhead
	p := &f.nic.port
	if set {
		mtu := be.Uint16(b[8:])
		if mtu < least || mtu > maxMTU {
			return badParameter
		}
		if f.physical() { // others may say so, but it is not theirs
			p.MTU = mtu
		}
	}
	be.PutUint16(b[4:], maxMTU)
	be.PutUint16(b[8:], p.MTU)
	be.PutUint16(b[12:], p.MTU)
	return ok
}

// speeds are the extended modes of Ethernet by speed in Gbit/s and lanes.
var speeds = map[[2]int]uint32{
	{25, 1}: 1 << 6, {50, 1}: 1 << 8, {100, 4}: 1 << 9, {100, 2}: 1 << 10, {100, 1}: 1 << 11,
	{200, 4}: 1 << 12, {200, 2}: 1 << 13,
	{400, 8}: 1 << 15, {400, 4}: 1 << 16, {800, 8}: 1 << 19,
}

// KnownSpeed tells if a port can have a speed over so many lanes.
func KnownSpeed(speed, lanes int) bool { return speeds[[2]int{speed, lanes}] != 0 }

func (f *Function) speedRegister(set bool, b []byte) status {
	const extended = 1 << 2 // the modes that are asked for
	mode := speeds[[2]int{f.nic.Speed, f.nic.Lanes}]
	if len(b) < 64 || set && be.Uint32(b[20:]) != mode {
		return badParameter // there is one speed
	}
	if set {
		return ok
	}
	ethernet := b[3]&extended != 0
	clear(b[4:])
	if ethernet {
		be.PutUint32(b[8:], mode)
		be.PutUint32(b[20:], mode)
		if f.nic.port.up() {
			be.PutUint32(b[32:], mode)
		}
	}
	return ok
}

func (f *Function) stateRegister(set bool, b []byte) status {
	const up, down = 1, 2
	if len(b) < 16 {
		return badParameter
	}
	n := f.nic
	if set && f.physical() {
		n.port.Disabled = b[2]&0xf != up
		n.tell()
	}
	say := func(is bool) byte {
		if is {
			return up
		}
		return down
	}
	b[2], b[3] = say(!n.port.Disabled), say(n.port.up())
	return ok
}

// endianRegister is for a host to say that it is big-endian, which none is that this could have.
func (f *Function) endianRegister(_ bool, b []byte) status {
	if len(b) < 1 || b[0] != 0 {
		return badParameter
	}
	return ok
}

// nameRegister is what others are told that the machine is called.
func (f *Function) nameRegister(set bool, b []byte) status {
	if len(b) < len(f.state.Name) {
		return badParameter
	}
	if set {
		copy(f.state.Name[:], b)
	}
	copy(b, f.state.Name[:])
	return ok
}

// pauseRegister has none, for the wire has no way to say it.
func (f *Function) pauseRegister(set bool, b []byte) status {
	if len(b) < 16 || set && (b[8]|b[9]|b[12]|b[13] != 0) {
		return badParameter
	}
	return ok
}

// portAbilities tells that the extended modes of Ethernet are known, and that there are counters.
func (f *Function) portAbilities(set bool, b []byte) status {
	if set || len(b) < 80 {
		return badParameter
	}
	extendedEthernet := bits.Field{At: 320 + 114, Size: 1}
	extendedEthernet.Put(b, 1)
	counters := bits.Field{At: 64 + 119, Size: 1}
	counters.Put(b, 1)
	return ok
}

// countersRegister gives a group of counters, each by its place in the group.
func (f *Function) countersRegister(set bool, b []byte) status {
	const ieee, rfc2863, rfc2819, physical, subnet = 0, 1, 2, 0x12, 0x20
	const first = 8
	if set || len(b) < 256 {
		return badParameter
	}
	p := &f.nic.port
	in, inBytes := p.Received.all()
	out, outBytes := p.Sent.all()
	inBytes, outBytes = inBytes+checksum*in, outBytes+checksum*out
	var group map[int]uint64
	switch b[3] & 0x3f {
	case ieee:
		group = map[int]uint64{
			0: out, 1: in, 2: p.Errors, 4: outBytes, 5: inBytes, 6: p.Sent[multicast].Frames, 7: p.Sent[broadcast].Frames,
			8: p.Received[multicast].Frames, 9: p.Received[broadcast].Frames, 12: p.TooLong, 13: p.Errors,
		}
	case rfc2863:
		group = map[int]uint64{
			0: inBytes, 1: p.Received[unicast].Frames, 2: p.Lost, 3: p.Errors + p.TooLong, 5: outBytes, 6: p.Sent[unicast].Frames,
			7: f.nic.unsent(),
			9: p.Received[multicast].Frames, 10: p.Received[broadcast].Frames, 11: p.Sent[multicast].Frames,
			12: p.Sent[broadcast].Frames,
		}
	case rfc2819:
		group = map[int]uint64{
			0: p.Lost, 1: inBytes, 2: in, 3: p.Received[broadcast].Frames, 4: p.Received[multicast].Frames,
			5: p.Errors, 7: p.TooLong,
		}
		for i, n := range p.Sizes {
			group[11+i] = n
		}
	case physical:
		group = map[int]uint64{1: p.Errors}
		be.PutUint32(b[first+192:], p.Downs)
	case subnet: // short, as a manager's
		f.nic.brief(b[first:])
	}
	for at, v := range group {
		be.PutUint64(b[first+8*at:], v)
	}
	return ok
}

// unsent is how many frames have not left.
func (n *NIC) unsent() uint64 { return n.port.Unsent + n.dropped() - n.port.Excused }

// dropped is of both cables, as the port may have been of the other kind before.
func (n *NIC) dropped() uint64 { return n.Wire.Dropped() + n.Fabric.Dropped() }

// brief writes the counters that do not go round, as a manager has them.
func (n *NIC) brief(b []byte) {
	errors := uint16(min(n.port.Errors, 0xffff))
	be.PutUint16(b, errors)
	b[3] = byte(min(n.port.Downs, 0xff))
	be.PutUint16(b[4:], errors)
	be.PutUint16(b[10:], uint16(min(n.unsent(), 0xffff)))
}

// Port is how the port is, as seen from outside.
type Port struct {
	// Whether the port's link is up.
	Up bool
	// Whether there is somebody at the other end.
	Connected bool
	// How many checksums and segments a driver has left to the card that it could not make.
	Unfinished uint64
}

// Port tells it.
func (n *NIC) Port() Port {
	n.mu.Lock()
	defer n.mu.Unlock()
	return Port{Up: n.port.up(), Connected: !n.port.Unplugged, Unfinished: n.port.Unfinished}
}
