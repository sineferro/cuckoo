// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"slices"

	"github.com/sineferro/cuckoo/internal/bits"
	"github.com/sineferro/cuckoo/internal/steering"
)

// vport is a function's end of the switch. The physical function sets some of it for the others.
type vport struct {
	MAC   uint64 // of a virtual function, or 0 for one that is to choose its own
	Admin byte
	GUID  uint64

	Lists   [2][]byte // of unicast and multicast addresses, as the driver has written them
	Promisc byte
	MTU     uint16
	Events  byte // the changes that the physical function wants to hear of, and changed
	Armed   bool // for one of them
	RDMA    bool

	Sent, Received         traffic
	SentRDMA, ReceivedRDMA [2]load // these, to one and to many
	Dropped                uint64
	TooLong                uint32 // for the buffers of the queue that they went to
}

// reset leaves what the physical function has set, and what it hears of.
func (v *vport) reset() {
	v.Lists, v.Promisc, v.MTU, v.RDMA = [2][]byte{}, 0, 0, false
}

// What an administrator can say of a port.
const (
	adminDown = 0
	adminUp   = 1
	adminAuto = 2
)

// changed is beside the kinds of changes: there was one, and the physical function could not hear of it yet.
const changed = 1 << 7

// linked tells if a function finds its link up.
func (f *Function) linked() bool {
	switch {
	case f.physical():
		return f.nic.port.up()
	case f.state.Vport.Admin == adminAuto:
		return f.nic.port.up()
	}
	return f.state.Vport.Admin == adminUp
}

const (
	vportContext   = 256 // where it is in what goes in; it comes out behind the header
	vportAddresses = 256 // where the list is in the context
)

var (
	vportEvents  = bits.Field{At: 59, Size: 5}
	vportArmed   = bits.Field{At: 32, Size: 1}
	vportRDMA    = bits.Field{At: 31, Size: 1}
	vportMTU     = bits.Field{At: 304, Size: 16}
	vportSystem  = bits.Field{At: 320, Size: 64}
	vportPort    = bits.Field{At: 384, Size: 64}
	vportNode    = bits.Field{At: 448, Size: 64}
	vportPromisc = bits.Field{At: 1920, Size: 3}
	vportList    = bits.Field{At: 1925, Size: 3}
	vportCount   = bits.Field{At: 1940, Size: 12}
	vportMAC     = bits.Field{At: 1952, Size: 64}
)

// target finds the function that a command is about: its own, or another if it may.
func (f *Function) target(in []byte) (*Function, status) {
	if in[8]>>7 == 0 {
		return f, ok
	}
	n := int(be.Uint16(in[10:]))
	if !f.physical() || n >= len(f.nic.functions) {
		return nil, badParameter
	}
	return f.nic.functions[n], ok
}

// What the commands about a port's state can be about.
const (
	ofItself = 0
	ofSwitch = 1
	ofUplink = 2
)

func (f *Function) queryVportState(in, out []byte) status {
	of, s := f.target(in)
	if s != ok {
		return s
	}
	admin, up := byte(adminUp), of.linked()
	switch {
	case operation(in) == ofUplink:
		up = f.nic.port.up()
	case operation(in) == ofSwitch && !of.physical():
		admin = of.state.Vport.Admin
	}
	out[15] = admin << 4
	if up {
		out[15] |= 1
	}
	return ok
}

func (f *Function) setVportState(in, _ []byte) status {
	of, s := f.target(in)
	if s != ok {
		return s
	}
	admin := in[15] >> 4
	switch operation(in) {
	case ofItself:
	case ofSwitch:
		if !f.physical() || admin > adminAuto {
			return badParameter
		}
		of.state.Vport.Admin = admin
	case ofUplink:
		if !f.physical() {
			return badParameter
		}
		f.nic.port.Chosen.Disabled = admin == adminDown
	default:
		return badParameter
	}
	f.nic.tell()
	return ok
}

func (f *Function) queryVport(in, out []byte) status {
	of, s := f.target(in)
	if s != ok {
		return s
	}
	v, c := &of.state.Vport, out[inline:]
	mac, port, node := v.MAC, v.GUID, v.GUID
	if of.physical() {
		mac, port, node = f.nic.MAC, f.nic.GUID, f.nic.nodeGUID()
	}
	vportEvents.Put(c, uint64(v.Events))
	if v.Armed {
		vportArmed.Put(c, 1)
	}
	vportMTU.Put(c, uint64(v.MTU))
	if v.RDMA {
		vportRDMA.Put(c, 1)
	}
	vportSystem.Put(c, f.nic.nodeGUID())
	vportPort.Put(c, port)
	vportNode.Put(c, node)
	vportPromisc.Put(c, uint64(v.Promisc))
	vportMAC.Put(c, mac)
	if kind := int(in[12] & 7); kind < len(v.Lists) && len(c) > vportAddresses {
		n := copy(c[vportAddresses:], v.Lists[kind])
		vportList.Put(c, uint64(kind))
		vportCount.Put(c, uint64(n/8))
	}
	return ok
}

func (f *Function) modifyVport(in, _ []byte) status {
	const (
		list, address, promisc, events, mtu, node, port = 1 << 2, 1 << 3, 1 << 4, 1 << 5, 1 << 6, 1 << 9, 1 << 8

		rdma, ownMulticast, own = 1 << 1, 1 << 10, 1 << 11 // the last two are of what comes back to a function

		vlans = 2 // of the list, which nothing needs: tags are matched by the flow tables
	)
	of, s := f.target(in)
	if s != ok {
		return s
	}
	v, c, which := &of.state.Vport, in[vportContext:], be.Uint32(in[12:])
	if which&^(list|address|promisc|events|mtu|node|port|rdma|ownMulticast|own) != 0 ||
		which&(address|node|port) != 0 && !f.physical() {
		return badParameter
	}
	before := byte(0) // kinds of events
	if which&list != 0 {
		const size = 8
		switch kind, n := int(vportList.Get(c)), int(vportCount.Get(c)); {
		case kind == vlans:
		case kind >= len(v.Lists) || n > 1<<logUnicast:
			return badParameter
		case len(c) < vportAddresses+size*n:
			return badInputLength
		default:
			v.Lists[kind] = slices.Clone(c[vportAddresses:][:size*n])
			before |= 1 << kind
		}
	}
	if which&address != 0 {
		v.MAC = vportMAC.Get(c)
	}
	switch {
	case which&node != 0:
		v.GUID = vportNode.Get(c)
	case which&port != 0:
		v.GUID = vportPort.Get(c)
	}
	if which&promisc != 0 {
		v.Promisc = byte(vportPromisc.Get(c))
		before |= 1 << 3
	}
	if which&rdma != 0 {
		v.RDMA = vportRDMA.Get(c) != 0
	}
	if which&mtu != 0 {
		v.MTU = uint16(vportMTU.Get(c))
		before |= 1 << 4
	}
	if which&events != 0 {
		v.Events, v.Armed = byte(vportEvents.Get(c))|v.Events&changed, vportArmed.Get(c) != 0
	}
	if v.Events&before != 0 {
		v.Events |= changed
	}
	f.nic.tellChanges()
	return ok
}

// tellChanges raises the events of what functions have changed, each once for each time that the physical one asks. While that is
// still or not the bus's master they wait until it is at work again.
func (n *NIC) tellChanges() {
	pf := n.functions[0]
	if pf.quiet || pf.off.Load() {
		return
	}
	for _, f := range n.functions {
		if v := &f.state.Vport; v.Armed && v.Events&changed != 0 {
			v.Events, v.Armed = v.Events&^changed, false
			pf.raise(eventVport, 0, []byte{2: byte(f.number >> 8), 3: byte(f.number)})
		}
	}
}

func (f *Function) queryPartitions(in, out []byte) status {
	const all = 0xffff
	keys := f.nic.port.Link.Partitions[:]
	if at := int(be.Uint16(in[14:])); at < len(keys) {
		keys = keys[at : at+1]
	} else if at != all {
		return badIndex
	}
	for i, k := range keys[:min(len(keys), (len(out)-inline)/4)] {
		be.PutUint16(out[inline+4*i+2:], k)
	}
	return ok
}

func (f *Function) queryLosses(in, out []byte) status {
	of, s := f.target(in)
	if s != ok {
		return s
	}
	tooLong := bits.Field{At: 8*inline + 544, Size: 32}
	tooLong.Put(out, uint64(of.state.Vport.TooLong))
	return ok
}

func (f *Function) queryVportCounters(in, out []byte) status {
	of, s := f.target(in)
	if s != ok {
		return s
	}
	const first, size = 112, 16
	v := &of.state.Vport
	if len(out) < first+6*size {
		return ok
	}
	for i, t := range []*load{&v.ReceivedRDMA[0], &v.SentRDMA[0], &v.ReceivedRDMA[1], &v.SentRDMA[1]} {
		const ofRDMA = 48
		be.PutUint64(out[ofRDMA+size*i:], t.Frames)
		be.PutUint64(out[ofRDMA+size*i+8:], t.Bytes)
	}
	for i, kind := range []int{broadcast, unicast, multicast} {
		for j, t := range []*traffic{&v.Received, &v.Sent} {
			at := first + size*(2*i+j)
			be.PutUint64(out[at:], t[kind].Frames)
			be.PutUint64(out[at+8:], t[kind].Bytes)
		}
	}
	return ok
}

const uplink = 0xffff // as a virtual port

// leave is how a frame gets out of a function.
func (f *Function) leave(p *steering.Packet) {
	f.state.Vport.Sent.count(p.Frame)
	if f.hearsItself(p.Frame) {
		f.deliver(p.Frame)
		return
	}
	f.nic.route(f.number, p)
}

// route passes a frame on from one virtual port to others, as the physical function's tables say.
func (n *NIC) route(from uint16, p *steering.Packet) {
	r, switched := n.functions[0].state.Steering.Run(steering.Switch, p.Key(from))
	switch {
	case len(r.To) > 0:
		for _, to := range r.To {
			switch to.Kind {
			case steering.ToPort:
				n.pass(from, uint16(to.ID), p.Frame)
			case steering.ToUplink:
				n.pass(from, uplink, p.Frame)
			}
		}
	case r.Dropped:
	case from != uplink:
		n.pass(from, uplink, p.Frame)
	case !switched:
		n.pass(from, 0, p.Frame)
	}
}

func (n *NIC) pass(from, to uint16, frame []byte) {
	switch {
	case to == from: // a port never hears itself
	case to == uplink:
		switch p := &n.port; {
		case !p.up():
			p.Counts.Unsent++
		default:
			n.put(frame)
			p.Counts.Sent.count(frame)
		}
	case int(to) < len(n.functions):
		if f := n.functions[to]; f.linked() {
			f.deliver(frame)
		}
	}
}
