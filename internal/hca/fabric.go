// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"time"

	"github.com/sineferro/cuckoo/internal/infiniband"
	"github.com/sineferro/cuckoo/internal/roce"
	"github.com/sineferro/cuckoo/internal/transport"
)

// link is a port of the InfiniBand kind, as its switch and the manager of its subnet have set it.
type link struct {
	State        byte
	Info         [attributeSize]byte // PortInfo, but for the state
	Partitions   [maxPartitions]uint16
	GUIDs        [maxGUIDs]uint64 // of which a manager may add to the first
	VirtualLanes [8]byte          // of the service levels, two in a byte
	Weights      [4][attributeSize]byte
	Changes      uint16 // that the driver has not been told of, by the kinds of its events

	PartitionErrors uint16
	Next            uint64 // time to ask for the switch
	Heard           uint64 // from it
	Asked           bool   // it owes an answer
	Repeats         bool   // it says without being asked that it is there, so that it can be missed

	Credits credits
}

// fall has the link go down, and with it all that was agreed on.
func (l *link) fall() {
	l.State, l.Asked = linkDown, false
	l.Credits.free()
	l.Credits.told = false
}

// The states of a link, as a manager knows them.
const (
	linkDown   = 1
	linkInit   = 2
	linkArmed  = 3
	linkActive = 4
)

var linkStates = map[byte]string{linkDown: "down", linkInit: "initializing", linkArmed: "armed", linkActive: "active"}

// What a driver is told of a port.
const (
	saysDown       = 1
	saysActive     = 4
	saysInit       = 5
	saysLID        = 6
	saysPartitions = 7
	saysGUIDs      = 8
	saysReregister = 9
)

func (l *link) lid() uint16        { return be.Uint16(l.Info[infoLID:]) }
func (l *link) mtu() int           { return 128 << (l.Info[infoMTU] >> 4) }
func (l *link) change(kind uint16) { l.Changes |= 1 << kind }

// ownsLID tells if a LID is one of the port's.
func (l *link) ownsLID(lid uint16) bool {
	own := l.lid()
	return own != 0 && lid>>(l.Info[infoLMC]&7) == own>>(l.Info[infoLMC]&7)
}

// address gives one of the port's GIDs.
func (l *link) address(i byte) (a infiniband.Address) {
	copy(a[:], l.Info[infoPrefix:][:8])
	be.PutUint64(a[8:], l.GUIDs[i%maxGUIDs])
	return a
}

// join asks for the switch while the link is down, or while a switch that used to say that it is there is silent.
func (n *NIC) join() {
	const again, silence = uint64(time.Second), uint64(3 * time.Second)
	l, now := &n.port.Link, n.timer()
	if !n.port.InfiniBand || n.port.Cable.Broken || len(n.functions) == 0 || n.functions[0].host == nil || n.functions[0].quiet {
		return
	}
	if (l.State == linkDown || l.Asked || l.Repeats && now-l.Heard >= silence) && now >= l.Next {
		l.Asked, l.Next, n.known = true, now+again, true
		n.cable().Signal(infiniband.Link(infiniband.Connect, n.GUID))
	}
}

// disconnect is for a port that goes. Its switch is told.
func (n *NIC) disconnect() {
	n.port.Late, n.port.LateBytes = nil, 0
	if n.port.InfiniBand && n.port.Link.State != linkDown {
		n.leave()
	}
}

func (n *NIC) leave() {
	n.known = false
	n.Fabric.Signal(infiniband.Link(infiniband.Disconnect, n.GUID))
}

// linkCommand takes a command of the switch.
func (n *NIC) linkCommand(c infiniband.Command, total uint64) {
	l := &n.port.Link
	switch c {
	case infiniband.Connected:
		l.Repeats, l.Asked, l.Heard = !l.Asked, false, n.timer()
		if l.State == linkDown {
			l.State = linkInit
		}
		n.tellSent()
	case infiniband.Credit:
		l.Credits.take(total)
	case infiniband.Shutdown, infiniband.Disconnected:
		if l.State != linkDown {
			l.fall()
			l.Next = n.timer() + uint64(time.Second)
		}
	}
	n.tell()
}

// path is how a pair's packets go over such a port.
type path struct {
	To, Bits uint16 // the LID, and what to add to the port's own
	Level    byte
	Address  byte // which of the port's own, if there is a global header
	Global   *infiniband.Global
}

// launch sends the packet of so many bytes that is in the adapter's buffer.
func (f *Function) launch(r *path, managed bool, size int) {
	n := f.nic
	p, l := &n.port, &n.port.Link
	route := infiniband.Route{To: r.To, From: infiniband.Permissive, Level: r.Level, Managed: managed}
	if r.To != infiniband.Permissive {
		route.From = l.lid() | r.Bits
	}
	if g := r.Global; g != nil {
		with := *g
		with.From, route.Global = l.address(r.Address), &with
	}
	frame := route.Wrap(n.frame[roce.Room-infiniband.Room:][:infiniband.Room+size], n.GUID)
	if !managed && l.State != linkActive || l.State == linkDown || p.Cable.Broken {
		p.Counts.Unsent++
		return
	}
	group := infiniband.IsGroup(r.To)
	f.state.Vport.SentRDMA[index(group)].add(frame)
	own := l.ownsLID(r.To)
	if own || group {
		f.hold(frame) // no switch gives it back
	}
	if !own {
		l.Credits.Sent += infiniband.Counted(frame)
		n.put(frame)
	}
}

func index(is bool) int {
	if is {
		return 1
	}
	return 0
}

// hear takes a datagram off a cable of the InfiniBand kind, or one of the function's own.
func (f *Function) hear(frame []byte) {
	n := f.nic
	l, v := &n.port.Link, &f.state.Vport
	a, known := infiniband.Parse(frame)
	switch {
	case !known:
		n.port.Counts.Errors++
		if a.Version != infiniband.Version { // the cable has one sender, the switch
			n.complain("a datagram is dropped, as the switch has another version of the format", uint32(a.Version))
		}
		return
	case a.Command != 0:
		n.linkCommand(a.Command, a.Total)
		return
	}
	h, payload, known := transport.Parse(a.Payload)
	group := infiniband.IsGroup(a.To)
	if !known || l.State == linkDown || h.Pair != 0 && l.State != linkActive || !group && !l.ownsLID(a.To) &&
		(h.Pair != 0 || a.To != infiniband.Permissive) {
		v.Dropped++
		return
	}
	if group && a.Global == nil {
		v.Dropped++
		return
	}
	v.ReceivedRDMA[index(group)].add(frame)
	if h.Pair <= management && n.managed(&a, &h, payload) {
		return
	}
	if f.off.Load() {
		v.Dropped++
		return
	}
	f.arrived(&h, payload, group, &a)
}

// arrived gives a packet to the pairs that it is for.
func (f *Function) arrived(h *transport.Header, payload []byte, group bool, a *infiniband.Packet) {
	about := func(e *completion, room []byte) {
		const global = 1 << 28
		bits := uint16(1)<<(f.nic.port.Link.Info[infoLMC]&7) - 1
		word := h.Source | uint32(a.Level)<<24
		if a.Header != nil {
			word |= global
			copy(room, a.Header)
		}
		be.PutUint32(e[atSource:], word)
		e[atPathBits] = byte(a.To & bits)
		be.PutUint16(e[atFromLID:], a.From)
	}
	if !group {
		f.give(h, payload, nil, about)
		return
	}
	for _, n := range f.state.Groups[a.Global.To] {
		if q := f.state.Pairs[n]; q != nil && (n != h.Source || !f.nic.port.Link.ownsLID(a.From)) {
			f.receiveDatagram(q, h, payload, about)
		}
	}
}

// partition is the P_Key that a pair sends with, or 0.
func (f *Function) partition(q *pair) uint16 {
	if q.Kind == kindSubnet {
		return everyone
	}
	return f.nic.port.Link.Partitions[pathPartition.Get(q.Context)%maxPartitions]
}

// admits tells if a pair may have a packet with a P_Key. That for general management has all partitions of the port.
func (f *Function) admits(q *pair, key uint16) bool {
	l := &f.nic.port.Link
	switch q.Kind {
	case kindSubnet:
		return true
	case kindManagement:
		if l.member(key) != 0 {
			return true
		}
	default:
		if agree(f.partition(q), key) {
			return true
		}
	}
	l.PartitionErrors = max(l.PartitionErrors, l.PartitionErrors+1)
	return false
}

// member gives the port's own P_Key for a partition, or 0.
func (l *link) member(key uint16) uint16 {
	for _, own := range l.Partitions {
		if agree(own, key) {
			return own
		}
	}
	return 0
}

// agree tells if two P_Keys are of one partition, and not both of limited members.
func agree(a, b uint16) bool {
	const full, number = 0x8000, 0x7fff
	return a&number != 0 && a&number == b&number && (a|b)&full != 0
}

// queryFabric tells a function how its port is on InfiniBand.
func (f *Function) queryFabric(_, out []byte) status {
	const subnet, size = 1 << 6, 108
	n := f.nic
	if !n.port.InfiniBand || len(out) < inline+size {
		return badParameter
	}
	b, info := out[inline:], n.info()
	b[32] = subnet // it has a pair 0
	b[34], b[35] = info[infoPhysical]&0xf0, info[infoState]<<4|info[infoState]&0xf
	for i, guid := range []uint64{n.nodeGUID(), n.GUID, n.nodeGUID()} { // of the system, the port and the node
		be.PutUint64(b[40+8*i:], guid)
	}
	copy(b[64:], info[infoAbilities:][:4])
	copy(b[74:], info[infoMoreAbilities:][:2])
	copy(b[96:], info[infoLID:][:2])
	b[98] = info[infoLongest] >> 4
	b[99] = info[infoLMC]<<5 | info[infoAgain]&0x1f
	copy(b[100:], info[infoManager:][:2])
	b[102] = info[infoMTU] << 4
	copy(b[104:], info[infoQKeyErrors:][:2])
	copy(b[106:], info[infoPartitionErrors:][:2])
	return ok
}
