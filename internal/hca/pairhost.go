// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"github.com/sineferro/cuckoo/internal/roce"
	"github.com/sineferro/cuckoo/internal/transport"
)

// pairHost is a pair as the transport sees it.
type pairHost struct {
	f *Function
	q *pair
}

func (q *pair) at(f *Function) *pairHost {
	q.host = pairHost{f, q}
	return &q.host
}

// Opcodes of the requests of a pair.
const (
	opSendInvalidate  = 1
	opWrite           = 8
	opWriteImmediate  = 9
	opSendImmediate   = 0xb
	opRead            = 0x10
	opCompareSwap     = 0x11
	opFetchAdd        = 0x12
	opKey             = 0x25
	wantsCompletion   = 1 << 24 // in a request's cookie, above its opcode and its index
	completeWritten   = 1
	completeImmediate = 3
	completeRevoked   = 4
)

var operations = map[byte]transport.Operation{
	opNothing: transport.Local, opKey: transport.Local, opSend: transport.Send, opSendImmediate: transport.SendImmediate,
	opSendInvalidate: transport.SendInvalidate, opWrite: transport.Write, opWriteImmediate: transport.WriteImmediate,
	opRead: transport.Read, opCompareSwap: transport.CompareSwap, opFetchAdd: transport.FetchAdd,
}

// request reads the next one of the send queue. Its status tells if that could be done.
func (h *pairHost) request() (b []byte, r transport.Request, there bool) {
	q := h.q
	if q.NoRequests {
		return nil, r, false
	}
	if q.Sent == q.Posted {
		posted, sane := h.f.posted(q.Doorbell+sendIndex, q.Sent, &q.Requests)
		if !sane && q.State != pairFailed {
			return nil, transport.Request{Cookie: uint64(q.Sent), Status: transport.LocalOperation}, true
		}
		if q.Posted = posted; q.Sent == q.Posted {
			return nil, r, false
		}
	}
	index := q.Sent
	b, blocks, wrong := h.f.request(&q.Requests, index, q.Posted-index, make([]byte, 0, 4<<logBlock))
	q.Sent += blocks
	return b, transport.Request{Cookie: cookie(b, index), Status: transport.Status(wrong)}, true
}

func cookie(b []byte, index uint16) uint64 {
	c := uint64(b[atOpcode])<<16 | uint64(index)
	if b[atFlags]&completes != 0 {
		c |= wantsCompletion
	}
	return c
}

// Next implements [transport.Host].
func (h *pairHost) Next() (r transport.Request, there bool) {
	const fence = 2 << 5
	b, r, there := h.request()
	if !there || r.Status != transport.Fine {
		r.Operation = transport.Local
		return r, there
	}
	operation, known := operations[b[atOpcode]]
	r = transport.Request{
		Operation: operation, Solicited: b[atFlags]&solicits != 0, Fence: b[atFlags] >= fence, Immediate: be.Uint32(b[12:]),
		Cookie: r.Cookie,
	}
	if keys := h.q.Kind == kindKeys; !known || keys && operation != transport.Local ||
		!keys && h.q.State != pairFailed && h.f.nic.takeSendFault() {
		r.Operation, r.Status = transport.Local, transport.LocalOperation
		return r, true
	}
	at := 16
	switch operation {
	case transport.Local:
		if b[atOpcode] == opKey {
			r.Segments = []transport.Segment{{Inline: b}}
		}
		return r, true
	case transport.Write, transport.WriteImmediate, transport.Read, transport.CompareSwap, transport.FetchAdd:
		if len(b) < at+32 && operation > transport.Read || len(b) < at+16 {
			r.Status = transport.LocalOperation
			return r, true
		}
		r.Address, r.Key = be.Uint64(b[at:]), be.Uint32(b[at+8:])
		at += 16
	}
	if operation == transport.CompareSwap || operation == transport.FetchAdd {
		r.Swap, r.Compare = be.Uint64(b[at:]), be.Uint64(b[at+8:])
		at += 16
	}
	r.Segments, r.Size, r.Status = gathered(b[at:])
	return r, true
}

// gathered reads the pieces that a request sends, some of which may be in it.
func gathered(b []byte) (list []transport.Segment, size uint32, s transport.Status) {
	const here, sizeMask = 1 << 31, 0x3ff
	for len(b) >= segmentSize {
		x, next := segmentAt(b), segmentSize
		n := x.Size
		if n&here != 0 {
			n &= sizeMask
			if next = (4 + int(n) + 15) &^ 15; next > len(b) {
				return nil, 0, transport.LocalLength
			}
			x = transport.Segment{Size: n, Inline: b[4:][:n]}
		}
		if n > transport.MaxMessage || size+n > transport.MaxMessage {
			return nil, 0, transport.LocalLength
		}
		if n > 0 {
			list, size = append(list, x), size+n
		}
		b = b[next:]
	}
	return list, size, transport.Fine
}

// Gather implements [transport.Host].
func (h *pairHost) Gather(from []transport.Segment, offset uint32, p []byte) transport.Status {
	return h.each(h.q.Domain, from, offset, p, false)
}

// Scatter implements [transport.Host].
func (h *pairHost) Scatter(to []transport.Segment, offset uint32, p []byte) transport.Status {
	return h.each(h.q.Domain, to, offset, p, true)
}

// Fill implements [transport.Host]. Buffers are of the protection domain of the queue that they were given to.
func (h *pairHost) Fill(r *transport.Receive, offset uint32, p []byte) transport.Status {
	domain := h.q.Domain
	if s := h.f.state.Shared[h.q.Shared]; s != nil {
		domain = s.Domain
	}
	return h.each(domain, r.Segments, offset, p, true)
}

func (h *pairHost) each(domain uint32, list []transport.Segment, offset uint32, p []byte, write bool) transport.Status {
	right := byte(localRead)
	if write {
		right = localWrite
	}
	for i := range list {
		if len(p) == 0 {
			break
		}
		x := &list[i]
		if offset >= x.Size {
			offset -= x.Size
			continue
		}
		n := min(int(x.Size-offset), len(p))
		if x.Inline != nil {
			copy(p[:n], x.Inline[offset:])
		} else if !h.f.move(domain, x.Key, x.Address+uint64(offset), p[:n], right, write) {
			return transport.LocalProtection
		}
		p, offset = p[n:], 0
	}
	if len(p) > 0 {
		return transport.LocalLength
	}
	return transport.Fine
}

// Local implements [transport.Host].
func (h *pairHost) Local(r *transport.Request) transport.Status {
	if len(r.Segments) == 0 {
		return transport.Fine
	}
	return h.f.remake(h.q, r.Segments[0].Inline)
}

// owner writes whose completion it is.
func (q *pair) owner(e *completion) {
	if q.Index != ownIndex {
		be.PutUint32(e[atOwner:], q.Index)
	} else {
		be.PutUint32(e[atOwner:], q.Shared)
	}
}

// Done implements [transport.Host].
func (h *pairHost) Done(r *transport.Request, s transport.Status) {
	if s == transport.Fine && r.Cookie&wantsCompletion == 0 {
		return
	}
	var e completion
	h.q.owner(&e)
	e.isFor(uint32(byte(r.Cookie>>16))<<24|h.q.Number, uint16(r.Cookie))
	if s != transport.Fine {
		e[atSyndrome] = byte(s)
		h.f.complete(h.q.SendCQ, &e, failedSend, false)
		return
	}
	be.PutUint32(e[atSize:], r.Size)
	h.f.complete(h.q.SendCQ, &e, completeSend, false)
}

// Take implements [transport.Host].
func (h *pairHost) Take() (r transport.Receive, there bool) {
	q := h.q
	switch {
	case q.Shared != 0:
		r, there = h.f.takeShared(q.Shared)
	case !q.NoBuffers:
		r, there = h.takeOwn()
	}
	if !there && q.State != pairFailed { // where nothing wants one, but what is left is given back
		h.f.count(q.Set, noBuffer)
	}
	return r, there
}

func (h *pairHost) takeOwn() (r transport.Receive, there bool) {
	q := h.q
	index := q.Taken
	if q.Given == q.Taken {
		given, sane := h.f.posted(q.Doorbell+receiveIndex, q.Taken, &q.Buffers)
		if !sane && q.State != pairFailed {
			return transport.Receive{Cookie: uint64(index), Status: transport.LocalOperation}, true
		}
		if q.Given = given; q.Given == q.Taken {
			return r, false
		}
	}
	q.Taken++
	var room [1 << maxStride]byte
	b := room[:1<<q.Buffers.LogStride]
	if h.f.read(q.Buffers.at(uint32(index)), b) != nil {
		return transport.Receive{Cookie: uint64(index), Status: transport.LocalProtection}, true
	}
	r = segments(b)
	r.Cookie = uint64(index)
	return r, true
}

// giveBack has what was taken last be the next again.
func (h *pairHost) giveBack(r *transport.Receive) {
	if s := h.f.state.Shared[h.q.Shared]; s != nil {
		s.Head = uint16(r.Cookie)
		s.Taken--
		return
	}
	h.q.Taken--
}

var completeKinds = [...]byte{
	transport.Send: completeReceive, transport.SendImmediate: completeImmediate, transport.SendInvalidate: completeRevoked,
	transport.WriteImmediate: completeWritten,
}

// Received implements [transport.Host].
func (h *pairHost) Received(r *transport.Receive, a transport.Arrival) {
	var e completion
	be.PutUint32(e[atSource:], h.q.Link.Remote)
	h.received(r, a, &e)
}

func (h *pairHost) received(r *transport.Receive, a transport.Arrival, e *completion) {
	h.q.owner(e)
	e.isFor(h.q.Number, uint16(r.Cookie))
	if a.Status != transport.Fine {
		e[atSyndrome] = byte(a.Status)
		h.f.complete(h.q.ReceiveCQ, e, failedReceive, false)
		return
	}
	if a.Operation != transport.Send {
		be.PutUint32(e[atImmediate:], a.Immediate)
	}
	be.PutUint32(e[atSize:], a.Size)
	h.f.complete(h.q.ReceiveCQ, e, completeKinds[a.Operation], a.Solicited)
}

var remoteRights = [...]byte{transport.MayRead: remoteRead, transport.MayWrite: remoteWrite, transport.MaySwap: remoteSwap}

// Remote implements [transport.Host].
func (h *pairHost) Remote(right transport.Right, name uint32, address uint64, size uint32) bool {
	return h.f.find(h.q.Domain, name, address, uint64(size), remoteRights[right]) != nil
}

// Load implements [transport.Host].
func (h *pairHost) Load(name uint32, address uint64, p []byte) bool {
	return h.f.move(h.q.Domain, name, address, p, remoteRead, false)
}

// Store implements [transport.Host].
func (h *pairHost) Store(name uint32, address uint64, p []byte) bool {
	return h.f.move(h.q.Domain, name, address, p, remoteWrite, true)
}

// Swap implements [transport.Host]. The value is in the machine's own order.
func (h *pairHost) Swap(name uint32, address uint64, next func(before uint64) uint64) (before uint64, fits bool) {
	var b [8]byte
	if !h.f.move(h.q.Domain, name, address, b[:], remoteSwap, false) {
		return 0, false
	}
	before = le.Uint64(b[:])
	after := next(before)
	if after == before {
		return before, true
	}
	le.PutUint64(b[:], after)
	return before, h.f.move(h.q.Domain, name, address, b[:], remoteSwap, true)
}

// Invalidate implements [transport.Host].
func (h *pairHost) Invalidate(name uint32) bool {
	k := h.f.state.Keys[name>>8]
	if k == nil || k.Tag != byte(name) || k.Domain != h.q.Domain || !k.Revocable {
		return false
	}
	k.Free = true
	return true
}

// buffer is room for a packet, with what goes before it. One room does for all functions, also while a packet of Ethernet goes
// from one to others: who takes that builds none, but notes what it owes until serve comes to it. On InfiniBand an answer may be
// built at once, but there nobody is given this room: hold and the cable have copies.
func (f *Function) buffer() []byte { return f.nic.frame[roce.Room:roce.Room] }

// Buffer implements [transport.Host].
func (h *pairHost) Buffer() []byte { return h.f.buffer() }

// Fits implements [transport.Host].
func (h *pairHost) Fits(size int) bool {
	fits := h.f.nic.fits(&h.q.Path, size)
	h.q.held = h.q.held || !fits
	return fits
}

// Emit implements [transport.Host].
func (h *pairHost) Emit(packet []byte) {
	h.q.turn[h.q.part]++
	be.PutUint16(packet[transport.PartitionAt:], h.f.partition(h.q)) // a manager may have changed it
	if h.f.nic.port.InfiniBand {
		h.f.launch(&h.q.Path, false, len(packet))
	} else {
		h.f.radiate(&h.q.Route, len(packet))
	}
}

// Busy implements [transport.Host].
func (h *pairHost) Busy() bool { return h.f.busy() }

// Now implements [transport.Host].
func (h *pairHost) Now() uint64 { return h.f.nic.timer() }

// Count implements [transport.Host].
func (h *pairHost) Count(e transport.Event) { h.f.count(h.q.Set, e) }
