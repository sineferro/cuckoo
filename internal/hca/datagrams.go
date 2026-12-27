// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"slices"

	"github.com/sineferro/cuckoo/internal/bits"
	"github.com/sineferro/cuckoo/internal/infiniband"
	"github.com/sineferro/cuckoo/internal/roce"
	"github.com/sineferro/cuckoo/internal/steering"
	"github.com/sineferro/cuckoo/internal/transport"
)

// address is one of a function's own, as its driver has set it.
type address struct {
	IP     roce.Address
	MAC    [6]byte
	Tagged bool
	VLAN   uint16
}

func (a *address) route(priority uint16) roce.Route {
	return roce.Route{FromMAC: a.MAC, From: a.IP, Tagged: a.Tagged, Tag: priority<<13 | a.VLAN}
}

func (f *Function) setAddress(in, _ []byte) status {
	const overUDP = 2
	version, tagged, vlan := bits.Field{At: 216, Size: 8}, bits.Field{At: 131, Size: 1}, bits.Field{At: 132, Size: 12}
	n, c := uint32(be.Uint16(in[8:])), in[16:][:32]
	switch {
	case f.nic.port.InfiniBand:
		return badParameter
	case n >= maxAddresses:
		return badIndex
	}
	a := address{IP: roce.Address(c[:16]), MAC: [6]byte(c[18:24]), Tagged: tagged.Get(c) != 0, VLAN: uint16(vlan.Get(c))}
	switch {
	case a.IP == roce.Address{}:
		delete(f.state.Addresses, n)
	case version.Get(c) != overUDP:
		return badParameter
	default:
		f.state.Addresses[n] = a
	}
	return ok
}

const maxGroups = 1 << logGroups

func (f *Function) joinGroup(in, _ []byte) status {
	n, group := numberIn(in), roce.Address(in[16:32])
	members, known := f.state.Groups[group]
	switch {
	case f.state.Pairs[n] == nil:
		return badIndex
	case !known && len(f.state.Groups) >= maxGroups || len(members) >= maxMembers:
		return noResources
	case !slices.Contains(members, n):
		f.state.Groups[group] = append(members, n)
	}
	return ok
}

func (f *Function) leaveGroup(in, _ []byte) status {
	n, group := numberIn(in), roce.Address(in[16:32])
	if !slices.Contains(f.state.Groups[group], n) {
		return badIndex
	}
	f.state.leave(group, n)
	return ok
}

// leave takes a pair out of a group, which ends with its last one.
func (s *state) leave(group roce.Address, n uint32) {
	s.Groups[group] = slices.DeleteFunc(s.Groups[group], func(m uint32) bool { return m == n })
	if len(s.Groups[group]) == 0 {
		delete(s.Groups, group)
	}
}

const (
	management  = 1 // the number by which others know a function's special pair
	networkRoom = 40
	everyone    = 0xffff // the partition that a port starts with, and the only one on Ethernet
)

// sendDatagrams does what waits in the queue of a pair for datagrams, and tells if there is more.
func (f *Function) sendDatagrams(q *pair) bool {
	h := q.at(f)
	for ; q.turn[itsRequests] < burst; q.turn[itsRequests]++ {
		if h.Busy() {
			return true
		}
		before := q.Sent
		b, r, there := h.request()
		if !there {
			return false
		}
		s := r.Status
		switch {
		case s != transport.Fine:
		case f.nic.takeSendFault():
			s = transport.LocalOperation
		default:
			s = f.sendDatagram(h, b)
		}
		if q.held {
			q.Sent = before
			return true
		}
		h.Done(&r, s)
		if s != transport.Fine {
			f.stop(q)
			return false
		}
	}
	return true
}

// sendDatagram sends one, unless the link holds the pair back.
func (f *Function) sendDatagram(h *pairHost, b []byte) transport.Status {
	const (
		pathAt = 16
		data   = pathAt + 48

		ownKey = 1 << 31 // to use the pair's
	)
	q := h.q
	p := transport.Header{Opcode: transport.Datagram, Partition: f.partition(q), PSN: q.Link.Next, Source: q.Number}
	switch b[atOpcode] {
	case opNothing:
		return transport.Fine
	case opSendImmediate:
		p.Opcode, p.Immediate = transport.DatagramImmediate, be.Uint32(b[12:])
	case opSend:
	default:
		return transport.LocalOperation
	}
	if len(b) < data {
		return transport.LocalOperation
	}
	most := transport.MaxMTU
	if f.nic.port.InfiniBand {
		most = f.nic.port.Link.mtu()
	}
	list, size, s := gathered(b[data:])
	if s != transport.Fine || int(size) > most {
		return transport.LocalLength
	}
	x := b[pathAt:data]
	var way path
	var send func(size int)
	if f.nic.port.InfiniBand {
		way = datagramPath(x)
		send = func(size int) { f.launch(&way, q.Kind == kindSubnet, size) }
	} else {
		route, there := f.routeTo(x)
		if !there {
			return transport.LocalOperation
		}
		send = func(size int) { f.radiate(&route, size) }
	}
	p.QKey, p.Pair, p.Solicited = be.Uint32(x), be.Uint32(x[8:]), b[atFlags]&solicits != 0
	if p.QKey&ownKey != 0 {
		p.QKey = q.qkey()
	}
	switch named := uint32(pairNamed.Get(q.Context)); {
	case q.Kind == kindSubnet:
		p.Source, p.QKey = 0, 0
	case q.Kind == kindManagement:
		p.Source = management
	case named != 0:
		p.Source = named
	}
	packet := p.Append(h.Buffer(), int(size))
	start := len(packet)
	packet = packet[:start+int(size+3)&^3]
	if q.held = p.Pair&indexMask > management && !f.nic.fits(&way, len(packet)); q.held {
		return transport.Fine
	}
	clear(packet[start+int(size):])
	if s := h.Gather(list, 0, packet[start:][:size]); s != transport.Fine {
		return s
	}
	q.Link.Next = (q.Link.Next + 1) & indexMask
	send(len(packet))
	return transport.Fine
}

// routeTo reads the way of a datagram on Ethernet. It is false if it is to come from an address that there is not.
func (f *Function) routeTo(x []byte) (route roce.Route, there bool) {
	word := be.Uint32(x[28:])
	from, there := f.state.Addresses[word>>20&0xff]
	route = from.route(uint16(x[12] >> 1 & 7))
	route.SourcePort, route.Class, route.Hops, route.Flow = be.Uint16(x[14:]), x[26], x[27], word&(1<<20-1)
	copy(route.ToMAC[:], x[20:])
	copy(route.To[:], x[32:])
	return route, there
}

// datagramPath reads that of one on InfiniBand.
func datagramPath(x []byte) path {
	const global = 1 << 30
	word := be.Uint32(x[28:])
	w := path{To: be.Uint16(x[14:]), Bits: uint16(x[13] & 0x7f), Level: x[12] & 0xf, Address: byte(word >> 20)}
	if word&global != 0 {
		w.Global = &infiniband.Global{To: infiniband.Address(x[32:]), Class: x[26], Hops: x[27], Flow: word & (1<<20 - 1)}
	}
	return w
}

const leastPort = 0xc000 // that a packet of RoCE may come from

// radiate sends the packet of so many bytes that is in the adapter's buffer.
func (f *Function) radiate(r *roce.Route, size int) {
	const usualHops = 64
	n := f.nic
	route := *r
	route.SourcePort |= leastPort
	if route.Hops == 0 {
		route.Hops = usualHops
	}
	frame := route.Wrap(n.frame[:roce.Room+size])
	v := &f.state.Vport
	v.SentRDMA[index(steering.Multicast(frame))].add(frame)
	if route.ToMAC == route.FromMAC || steering.Multicast(frame) {
		f.hold(frame) // no switch gives it back
	}
	if route.ToMAC != route.FromMAC {
		p := steering.Parse(frame)
		n.route(f.number, &p)
	}
}

// arriveRDMA takes a frame if it is one of RoCE for an address of this function's, and tells if it was.
func (f *Function) arriveRDMA(p *steering.Packet) bool {
	if !f.state.Vport.RDMA || p.L4 == 0 || p.Protocol != steering.UDP || be.Uint16(p.Frame[p.L4+2:]) != roce.Port {
		return false
	}
	from, to := ends(p)
	members, group := f.state.Groups[to]
	if !group && !f.ownsAddress(&to) {
		return false
	}
	v := &f.state.Vport
	ip := p.Frame[p.Network:p.End]
	packet, right := roce.Unwrap(ip)
	h, payload, known := transport.Parse(packet)
	if !right || !known {
		v.Dropped++
		return true
	}
	v.ReceivedRDMA[index(group)].add(p.Frame)
	// The header of the network comes before the data. One of version 4 is in the second half of its room.
	about := func(e *completion, room []byte) {
		const inBuffer, isIPv6, isIPv4 = 1 << 28, 1 << 24, 2 << 24
		kind, ip := uint32(isIPv6), p.Frame[p.Network:p.L4]
		if p.Version == 4 {
			kind, room = isIPv4, room[networkRoom-len(ip):]
		}
		copy(room, ip)
		be.PutUint32(e[atSource:], h.Source|inBuffer|kind)
		if tci, tagged := p.CustomerTag(); tagged {
			e.untag(tci)
		}
	}
	if group {
		for _, n := range members {
			if q := f.state.Pairs[n]; q != nil && (n != h.Source || !f.ownsAddress(&from)) {
				f.receiveDatagram(q, &h, payload, about)
			}
		}
		return true
	}
	f.give(&h, payload, &roce.Route{From: to, To: from}, about)
	return true
}

// receives tells if a pair is in a state to take a packet.
func (q *pair) receives() bool { return q.State >= pairReceives && q.State != pairFailed }

// give has a pair take a packet. On Ethernet there is a way back to who sent it, and a connection knows only one.
func (f *Function) give(h *transport.Header, payload []byte, back *roce.Route, about description) {
	number, v := h.Pair, &f.state.Vport
	if number <= management {
		number = f.state.Special[number]
	}
	q := f.state.Pairs[number]
	switch {
	case q == nil || !q.receives():
		v.Dropped++
	case q.Kind == kindReliable:
		if (back == nil || back.From == q.Route.From && back.To == q.Route.To) && f.admits(q, h.Partition) {
			q.Link.Handle(q.at(f), h, payload)
			f.wants(q)
		}
	default:
		f.receiveDatagram(q, h, payload, about)
	}
}

// description tells in a completion where a datagram is from, and writes the header of its network into the room for that.
type description func(e *completion, room []byte)

// ends are the addresses that a packet is from and to.
func ends(p *steering.Packet) (from, to roce.Address) {
	if p.Version == 4 {
		from = roce.Address{10: 0xff, 11: 0xff}
		to = from
	}
	both := p.Addresses()
	half := len(both) / 2
	copy(from[16-half:], both[:half])
	copy(to[16-half:], both[half:])
	return from, to
}

func (f *Function) ownsAddress(ip *roce.Address) bool {
	for _, a := range f.state.Addresses {
		if a.IP == *ip {
			return true
		}
	}
	return false
}

const managementQKey = 0x80010000

// qkey is what a datagram has to bring for a pair to take it.
func (q *pair) qkey() uint32 {
	switch q.Kind {
	case kindManagement:
		return managementQKey
	case kindSubnet:
		return 0
	}
	return q.QKey
}

func (f *Function) receiveDatagram(q *pair, h *transport.Header, payload []byte, about description) {
	if !q.receives() || h.Opcode != transport.Datagram && h.Opcode != transport.DatagramImmediate || h.QKey != q.qkey() ||
		q.Kind == kindReliable || !f.admits(q, h.Partition) {
		f.state.Vport.Dropped++
		return
	}
	size := uint32(networkRoom + len(payload))
	host := q.at(f)
	r, there := host.Take()
	if !there {
		return
	}
	if r.Status == transport.Fine && size > r.Size && q.Kind != kindDatagram { // only this is lost: nobody sets that pair right
		host.giveBack(&r)
		f.state.Vport.TooLong++
		return
	}
	var e completion
	room := make([]byte, networkRoom, networkRoom+len(payload))
	about(&e, room)
	be.PutUint32(e[atImmediate:], uint32(h.Partition))
	a := transport.Arrival{Size: size, Immediate: h.Immediate, Solicited: h.Solicited, Status: r.Status}
	if h.Opcode == transport.DatagramImmediate {
		a.Operation = transport.SendImmediate
	}
	switch {
	case a.Status != transport.Fine:
	case a.Size > r.Size:
		a.Status = transport.LocalLength
	default:
		a.Status = host.Fill(&r, 0, append(room, payload...))
	}
	host.received(&r, a, &e)
	if a.Status != transport.Fine {
		f.stop(q)
	}
}
