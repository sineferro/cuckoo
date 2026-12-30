// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"cmp"
	"slices"

	"github.com/sineferro/cuckoo/internal/infiniband"
	"github.com/sineferro/cuckoo/internal/transport"
)

const (
	maxPartitions     = 128
	maxGUIDs          = 8
	partitionsInBlock = 32

	madSize       = 256
	attributeSize = 64
	attributeAt   = 64 // of the management of the subnet and of performance alike

	classSubnet      = 0x01
	classDirected    = 0x81
	classPerformance = 0x04
	methodGet        = 1
	methodSet        = 2
	methodAnswer     = 0x81
	portInfo         = 0x15
	attributeManager = 0x20 // about managers, of which the card is none
)

// What is wrong with a datagram of management, as its answer says.
const (
	madFine        = 0
	madUnsupported = 3 << 2
	madInvalid     = 7 << 2
)

// Where things are in a PortInfo, whose start is the manager's key.
const (
	infoPrefix          = 8
	infoLID             = 16
	infoManager         = 18
	infoAbilities       = 20
	infoLease           = 26 // of the key
	infoPort            = 28
	infoWidth           = 29 // that is wished for
	infoWidths          = 30 // that there are
	infoWidthNow        = 31
	infoState           = 32 // behind the speeds that there are
	infoPhysical        = 33 // the state, and the one to be in when it is down
	infoLMC             = 34 // behind how far the key protects
	infoSpeed           = 35 // that there is now, and that is wished for
	infoMTU             = 36
	infoLanes           = 37 // for data, that there are
	infoHighLimit       = 38
	infoHighWeights     = 39
	infoLowWeights      = 40
	infoLongest         = 41 // the MTU that it can have, in the last four bits
	infoVirtualLanes    = 43
	infoKeyErrors       = 44
	infoPartitionErrors = 46
	infoQKeyErrors      = 48
	infoGUIDs           = 50
	infoAgain           = 51 // its first bit is a wish that programs register anew
	infoAnswerTime      = 52
	infoThresholds      = 53
	infoMoreAbilities   = 60
	infoFaster          = 62 // the speeds above 10 Gbit/s: that there is now, and that there are
	infoFasterWish      = 63
)

// linkWidths are the codes of a number of lanes. rates are those of the speed of a lane in Gbit/s: that in PortInfo's place for
// speeds above 10, and the bit in its second word of abilities, if it has one.
var (
	linkWidths = map[int]byte{1: 1, 2: 1 << 4, 4: 1 << 1, 8: 1 << 2}
	rates      = map[int]struct {
		code byte
		able uint16
	}{25: {1 << 1, 0}, 50: {1 << 2, 1 << 5}, 100: {1 << 3, 1 << 10}}
)

// reset is for a port that has just got its power, or whose firmware has started anew.
func (l *link) reset(guid uint64, speed, lanes int) {
	const levelsToLanes, systemGUID, faster, more, reregisters = 1 << 6, 1 << 11, 1 << 14, 1 << 15, 1 << 25
	const twoLanes = 1 << 4
	width, rate := linkWidths[lanes], rates[speed/lanes]
	*l = link{State: linkDown, Partitions: [maxPartitions]uint16{everyone}, GUIDs: [maxGUIDs]uint64{guid}}
	b := &l.Info
	be.PutUint64(b[infoPrefix:], 0xfe80<<48)
	be.PutUint32(b[infoAbilities:], levelsToLanes|systemGUID|faster|more|reregisters)
	b[infoPort] = 1
	b[infoWidth], b[infoWidths], b[infoWidthNow] = width, width, width
	b[infoState], b[infoPhysical] = 7<<4, 2 // up to 10 Gbit/s; polling when it is down
	b[infoSpeed] = 4<<4 | 7
	b[infoMTU] = 5 << 4
	b[infoLanes] = 4 << 4                          // eight
	b[infoHighWeights], b[infoLowWeights] = 32, 32 // places in their tables
	b[infoLongest] = 5                             // 4096 bytes
	b[infoVirtualLanes] = 4 << 4                   // all of them
	b[infoGUIDs] = maxGUIDs
	b[infoAgain], b[infoAnswerTime] = 18, 16
	able := rate.able
	if lanes == 2 {
		able |= twoLanes
	}
	be.PutUint16(b[infoMoreAbilities:], able)
	b[infoFaster], b[infoFasterWish] = rate.code<<4|rate.code, rate.code<<3
}

// settable are the bits of a PortInfo that a manager sets as it likes, by their places. The state and what may be 0 to mean no
// change is apart.
var settable = func() (m [attributeSize]byte) {
	for _, x := range []struct {
		from, to int
		mask     byte
	}{
		{0, infoAbilities - 1, 0xff}, {infoLease, infoLease + 1, 0xff},
		{infoLMC, infoLMC, 0xc7}, {infoMTU, infoMTU, 0xff},
		{infoLanes, infoLanes, 0x0f}, {infoHighLimit, infoHighLimit, 0xff}, {infoLongest, infoLongest, 0xf0},
		{infoKeyErrors, infoQKeyErrors + 1, 0xff}, {infoAgain, infoAgain, 0x7f}, {infoThresholds, infoThresholds, 0xff},
	} {
		for i := x.from; i <= x.to; i++ {
			m[i] = x.mask
		}
	}
	return m
}()

// info is the port as a manager sees it.
func (n *NIC) info() (b [attributeSize]byte) {
	const polling, up = 2 << 4, 5 << 4
	l := &n.port.Link
	b = l.Info
	b[infoState] |= l.State
	if b[infoPhysical] |= up; l.State == linkDown {
		b[infoPhysical] = b[infoPhysical]&0xf | polling
	}
	be.PutUint16(b[infoPartitionErrors:], l.PartitionErrors)
	return b
}

func (n *NIC) setInfo(b []byte) uint16 {
	l := &n.port.Link
	lid, state, mtu := be.Uint16(b[infoLID:]), b[infoState]&0xf, b[infoMTU]>>4
	if lid >= infiniband.Multicast || state > linkActive || mtu < 1 || mtu > 5 {
		return madInvalid
	}
	before := l.Info
	for i, mask := range settable {
		l.Info[i] = l.Info[i]&^mask | b[i]&mask
	}
	wish := func(now, v, all, able byte) byte { // 0 is no change, and all ones what the port can
		switch v {
		case 0:
			return now
		case all:
			return able
		}
		return v
	}
	width, speed, faster := &l.Info[infoWidth], &l.Info[infoSpeed], &l.Info[infoFasterWish]
	*width = wish(*width, b[infoWidth], 0xff, l.Info[infoWidths])
	*speed = *speed&0xf0 | wish(*speed&0xf, b[infoSpeed]&0xf, 0xf, l.Info[infoState]>>4)
	*faster = *faster&7 | wish(*faster>>3, b[infoFasterWish]>>3, 0x1f, l.Info[infoFaster]&0xf)<<3
	if v := b[infoPhysical] & 0xf; v != 0 {
		l.Info[infoPhysical] = v
	}
	if v := b[infoVirtualLanes] >> 4; v != 0 {
		l.Info[infoVirtualLanes] = min(v, 4) << 4
	}
	l.PartitionErrors = be.Uint16(b[infoPartitionErrors:])
	differ := func(from, to int) bool { return !slices.Equal(before[from:to], l.Info[from:to]) }
	if differ(infoLID, infoAbilities) || (before[infoLMC]^l.Info[infoLMC])&7 != 0 || (before[infoMTU]^l.Info[infoMTU])&0xf != 0 {
		l.change(saysLID) // or of the manager's, which nothing else tells
	}
	if differ(infoPrefix, infoLID) {
		l.change(saysGUIDs)
	}
	if b[infoAgain]>>7 != 0 {
		l.change(saysReregister)
	}
	switch {
	case l.State == linkDown:
	case state == linkDown:
		l.State = linkInit // it trains again, at once
	case state == linkArmed && l.State == linkInit, state == linkActive && l.State == linkArmed:
		l.State = state
	}
	return madFine
}

// attribute reads or sets one of the subnet's management.
type attribute struct {
	get func(n *NIC, which uint32, b []byte) (status uint16)
	set func(n *NIC, which uint32, b []byte) (status uint16) // nil if it cannot be; only after get, which checks what it is of
}

var attributes = map[uint16]attribute{
	0x10: {get: func(n *NIC, _ uint32, b []byte) uint16 { copy(b, n.name()); return madFine }},
	0x11: {get: (*NIC).nodeInfo},
	0x14: {get: func(n *NIC, which uint32, b []byte) uint16 {
		if which != 0 {
			return madInvalid
		}
		for i, g := range n.port.Link.GUIDs {
			be.PutUint64(b[8*i:], g)
		}
		return madFine
	}, set: (*NIC).setGUIDs},
	portInfo: {get: func(n *NIC, which uint32, b []byte) uint16 {
		const extended = 1 << 31 // a wish to be told more than fits, which there is not
		if which&^extended > 1 {
			return madInvalid
		}
		info := n.info()
		copy(b, info[:])
		return madFine
	}, set: func(n *NIC, _ uint32, b []byte) uint16 { return n.setInfo(b) }},
	0x16: {get: func(n *NIC, which uint32, b []byte) uint16 {
		if which >= maxPartitions/partitionsInBlock {
			return madInvalid
		}
		for i, k := range n.port.Link.Partitions[which*partitionsInBlock:][:partitionsInBlock] {
			be.PutUint16(b[2*i:], k)
		}
		return madFine
	}, set: (*NIC).setPartitions},
	0x17: {get: func(n *NIC, _ uint32, b []byte) uint16 { copy(b, n.port.Link.VirtualLanes[:]); return madFine },
		set: func(n *NIC, _ uint32, b []byte) uint16 { copy(n.port.Link.VirtualLanes[:], b); return madFine }},
	0x18: {get: func(n *NIC, which uint32, b []byte) uint16 {
		if which>>16 < 1 || which>>16 > 4 {
			return madInvalid
		}
		copy(b, n.port.Link.Weights[which>>16-1][:])
		return madFine
	}, set: func(n *NIC, which uint32, b []byte) uint16 {
		copy(n.port.Link.Weights[which>>16-1][:], b)
		return madFine
	}},
}

// name is what others are told that the machine is called.
func (n *NIC) name() []byte {
	if s := &n.functions[0].state; s.Name != [64]byte{} {
		return s.Name[:]
	}
	return []byte(n.PSID)
}

// nodeGUID is the card's, and that of the system that it is in.
func (n *NIC) nodeGUID() uint64 { return cmp.Or(n.node, n.GUID) }

func (n *NIC) nodeInfo(_ uint32, b []byte) uint16 {
	const adapter = 1
	b[0], b[1], b[2], b[3] = 1, 1, adapter, 1
	for i, guid := range []uint64{n.nodeGUID(), n.nodeGUID(), n.GUID} { // of the system, the node and the port
		be.PutUint64(b[4+8*i:], guid)
	}
	be.PutUint16(b[28:], maxPartitions)
	be.PutUint16(b[30:], n.Device)
	be.PutUint32(b[36:], 1<<24|vendorOUI)
	return madFine
}

func (n *NIC) setGUIDs(_ uint32, b []byte) uint16 {
	l := &n.port.Link
	for i := 1; i < maxGUIDs; i++ {
		if g := be.Uint64(b[8*i:]); g != l.GUIDs[i] {
			l.GUIDs[i] = g
			l.change(saysGUIDs)
		}
	}
	return madFine
}

func (n *NIC) setPartitions(which uint32, b []byte) uint16 {
	l := &n.port.Link
	for i := range partitionsInBlock {
		if at, k := int(which)*partitionsInBlock+i, be.Uint16(b[2*i:]); k != l.Partitions[at] {
			l.Partitions[at] = k
			l.change(saysPartitions)
		}
	}
	return madFine
}

// subnet answers a request to the agent of the subnet's management, or gives nil if it has not the port's key.
func (n *NIC) subnet(in []byte, trusted bool) []byte {
	const keyAt, protects, hides, both = 24, 6, 1, 2
	out := slices.Clone(in)
	l, key := &n.port.Link, be.Uint64(in[keyAt:])
	set, protection := in[3] == methodSet, l.Info[infoLMC]>>protects
	own := be.Uint64(l.Info[:])
	stranger := own != 0 && !trusted && key != own
	if stranger && (set || protection >= both) {
		errors := be.Uint16(l.Info[infoKeyErrors:])
		be.PutUint16(l.Info[infoKeyErrors:], max(errors, errors+1))
		return nil
	}
	kind, which := be.Uint16(in[16:]), be.Uint32(in[20:])
	a := attributes[kind]
	data := out[attributeAt:][:attributeSize]
	clear(data)
	s := uint16(madUnsupported)
	if a.get != nil && (!set || a.set != nil) {
		if s = a.get(n, which, data); s == madFine && set {
			if s = a.set(n, which, in[attributeAt:][:attributeSize]); s == madFine {
				clear(data)
				a.get(n, which, data)
			}
		}
	}
	if kind == portInfo && stranger && protection == hides {
		clear(data[:infoPrefix])
	}
	answer(out, s)
	n.tell()
	return out
}

func answer(mad []byte, status uint16) {
	mad[3] = methodAnswer
	be.PutUint16(mad[4:], status)
}

// performance is the agent for the port's counters.
func (n *NIC) performance(in []byte) []byte {
	const about, counters, longer = 0x01, 0x12, 0x1d
	const longerThere, port = 1 << 9, 1
	out, s := slices.Clone(in), uint16(madFine)
	data, v := out[attributeAt:], &n.functions[0].state.Vport
	kind, set := be.Uint16(in[16:]), in[3] == methodSet
	both := func(l *[2]load) (frames, words uint64) {
		return l[0].Frames + l[1].Frames, (l[0].Bytes + l[1].Bytes) / 4
	}
	sent, sentWords := both(&v.SentRDMA)
	heard, heardWords := both(&v.ReceivedRDMA)
	switch {
	case in[1] != classPerformance || kind != counters && kind != longer && (kind != about || set):
		s = madUnsupported
	case kind == about:
		clear(data)
		data[0], data[1] = 1, 1
		be.PutUint16(data[2:], longerThere)
	case data[1] != port:
		s = madInvalid
	case set:
		n.clearCounters(kind == longer, be.Uint16(data[2:]))
	case kind == counters:
		clear(data[4:])
		n.brief(data[4:])
		for i, x := range []uint64{sentWords, heardWords, sent, heard} {
			be.PutUint32(data[24+4*i:], uint32(min(x, 1<<32-1)))
		}
	default:
		clear(data[4:])
		for i, x := range []uint64{
			sentWords, heardWords, sent, heard,
			v.SentRDMA[0].Frames, v.ReceivedRDMA[0].Frames, v.SentRDMA[1].Frames, v.ReceivedRDMA[1].Frames,
		} {
			be.PutUint64(data[8+8*i:], x)
		}
	}
	answer(out, s)
	return out
}

// clearCounters sets counters back, by the bits of either kind.
func (n *NIC) clearCounters(longer bool, which uint16) {
	const symbols, downs, received, discards = 1 << 0, 1 << 2, 1 << 3, 1 << 6
	p, v := &n.port, &n.functions[0].state.Vport
	if !longer {
		if which&(symbols|received) != 0 {
			p.Counts.Errors = 0
		}
		if which&downs != 0 {
			p.Counts.Downs = 0
		}
		if which&discards != 0 {
			p.Counts.Unsent, p.Counts.Excused = 0, n.dropped()
		}
		which >>= 12 // the last four are the first of the other kind
	}
	for i := range v.SentRDMA { // to one, and to many
		to, from := &v.SentRDMA[i], &v.ReceivedRDMA[i]
		for bit, x := range []*uint64{&to.Bytes, &from.Bytes, &to.Frames, &from.Frames} {
			if which>>bit&1 != 0 {
				*x = 0
			}
		}
	}
}

// managementCommand is a driver's way to ask the agents of its own card.
func (f *Function) managementCommand(in, out []byte) status {
	const ignoresKey = 1
	if !f.nic.port.InfiniBand || len(out) < inline+madSize {
		return badParameter
	}
	mad := in[inline:][:madSize]
	var answer []byte
	switch mad[1] {
	case classSubnet, classDirected:
		answer = f.nic.subnet(mad, operation(in)&ignoresKey != 0)
	default:
		answer = f.nic.performance(mad)
	}
	if answer == nil {
		return badParameter
	}
	copy(out[inline:], answer)
	return ok
}

// managed answers a packet for queue pair 0 or 1, if it is a request to one of the card's own agents. mlx5_ib leaves the one for
// counters to the card: to such a request it gives an answer without a header.
func (n *NIC) managed(a *infiniband.Packet, h *transport.Header, mad []byte) bool {
	if len(mad) != madSize || mad[3] != methodGet && mad[3] != methodSet {
		return false
	}
	var out []byte
	to, subnet := transport.Header{Opcode: transport.Datagram, Partition: everyone}, h.Pair == 0
	switch class := mad[1]; {
	case h.Opcode != transport.Datagram:
		return false
	case subnet && (class == classSubnet || class == classDirected) && be.Uint16(mad[16:]) != attributeManager:
		out = n.subnet(mad, false)
	case !subnet && class == classPerformance && h.QKey == managementQKey:
		if to.Partition = n.port.Link.member(h.Partition); to.Partition != 0 {
			out = n.performance(mad)
			to.Pair, to.Source, to.QKey = h.Source, management, managementQKey
		}
	default:
		return false
	}
	if out == nil {
		return true
	}
	if mad[1] == classDirected {
		const back, returnPath = 1 << 7, 192
		out[4] |= back
		out[returnPath+int(mad[6]&0x3f)] = 1
	}
	way := path{To: a.From, Level: a.Level}
	if l := &n.port.Link; l.ownsLID(a.To) {
		way.Bits = a.To ^ l.lid() // whoever asked one of the port's LIDs hears from that
	}
	f := n.functions[0]
	packet := append(to.Append(f.buffer(), madSize), out...)
	if to.Pair > management && !n.fits(&way, len(packet)) { // it has no queue to wait in, and who asked will ask again
		f.state.Vport.Dropped++
		return true
	}
	f.launch(&way, subnet, len(packet))
	return true
}
