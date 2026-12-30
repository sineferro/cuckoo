// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"slices"

	"github.com/sineferro/cuckoo/internal/bits"
	"github.com/sineferro/cuckoo/internal/infiniband"
	"github.com/sineferro/cuckoo/internal/roce"
	"github.com/sineferro/cuckoo/internal/transport"
)

// pair is a queue pair.
type pair struct {
	Number      uint32
	Kind, State byte
	Domain      uint32
	Requests    ring
	Buffers     ring
	NoRequests  bool   // it has no queue of them
	NoBuffers   bool   // nor of these
	Shared      uint32 // the queue that it takes its buffers from, or 0
	SendCQ      uint32
	ReceiveCQ   uint32
	Doorbell    uint64
	Index       uint32 // the name that the driver has for it
	QKey        uint32
	Set         uint32 // of counters
	Sent        uint16 // the next request
	Posted      uint16 // as last read
	Taken       uint16 // the next buffer
	Given       uint16
	Look        uint64 // when to look for requests that nobody rings for, once it has failed
	Context     []byte
	Route       roce.Route // on Ethernet
	Path        path       // on InfiniBand
	Link        transport.Connection

	host pairHost
	due  bool   // it is in the function's list
	held bool   // the link did not take its next packet, so there it stays
	turn [2]int // packets that it has sent since its turn began, by what they are: answers and requests
	part int    // which of these it is at
}

const (
	itsAnswers = iota
	itsRequests
)

// Kinds of pairs. The one for keys is a driver's own, and sends nothing.
const (
	kindReliable   = 0
	kindDatagram   = 2
	kindSubnet     = 7
	kindManagement = 8
	kindKeys       = 0xc
)

// The states of a pair.
const (
	pairInit     = 1
	pairReceives = 2
	pairSends    = 3
	pairFailed   = 6
)

const (
	pairContext     = 24
	pairContextSize = 232
	pairPath        = 192 // in the context, in bits, as all of these
	ownIndex        = 1<<24 - 1
)

var (
	pairState      = bits.Field{At: 0, Size: 4}
	pairKind       = bits.Field{At: 8, Size: 8}
	pairDomain     = bits.Field{At: 40, Size: 24}
	pairMTU        = bits.Field{At: 64, Size: 3}
	pairBuffers    = bits.Field{At: 73, Size: 4}
	pairStride     = bits.Field{At: 77, Size: 3}
	pairNoRequests = bits.Field{At: 80, Size: 1}
	pairRequests   = bits.Field{At: 81, Size: 4}
	pairCounters   = bits.Field{At: 96, Size: 8}
	pairIndex      = bits.Field{At: 136, Size: 24}
	pairLogPage    = bits.Field{At: 163, Size: 5}
	pairRemote     = bits.Field{At: 168, Size: 24}
	pairNamed      = bits.Field{At: 1032, Size: 24} // the number that others are to see
	pairReads      = bits.Field{At: 904, Size: 3}
	pairRetries    = bits.Field{At: 909, Size: 3}
	pairNotReady   = bits.Field{At: 912, Size: 3}
	pairNextSend   = bits.Field{At: 968, Size: 24}
	pairSendCQ     = bits.Field{At: 1000, Size: 24}
	pairAcked      = bits.Field{At: 1096, Size: 24}
	pairServed     = bits.Field{At: 1160, Size: 3}
	pairRights     = bits.Field{At: 1168, Size: 3} // to read, write and swap
	pairOffset     = bits.Field{At: 1172, Size: 6}
	pairWait       = bits.Field{At: 1187, Size: 5}
	pairExpected   = bits.Field{At: 1192, Size: 24}
	pairReceiveCQ  = bits.Field{At: 1256, Size: 24}
	pairDoorbell   = bits.Field{At: 1280, Size: 64}
	pairQKey       = bits.Field{At: 1344, Size: 32}
	pairSource     = bits.Field{At: 1381, Size: 3} // of buffers
	pairShared     = bits.Field{At: 1384, Size: 24}

	wholePath     = [2]int{pairPath, 352}
	pathPartition = bits.Field{At: 16, Size: 16}.In(pairPath)
	pathGlobal    = bits.Field{At: 40, Size: 1}.In(pairPath)
	pathBits      = bits.Field{At: 41, Size: 7}.In(pairPath)
	pathLID       = bits.Field{At: 48, Size: 16}.In(pairPath)
	pathClass     = bits.Field{At: 100, Size: 8}.In(pairPath)
	pathLevel     = bits.Field{At: 292, Size: 4}.In(pairPath)
	pathTimeout   = bits.Field{At: 64, Size: 5}.In(pairPath)
	pathAddress   = bits.Field{At: 72, Size: 8}.In(pairPath)
	pathHops      = bits.Field{At: 88, Size: 8}.In(pairPath)
	pathFlow      = bits.Field{At: 108, Size: 20}.In(pairPath)
	pathDSCP      = bits.Field{At: 266, Size: 6}.In(pairPath)
	pathPort      = bits.Field{At: 272, Size: 16}.In(pairPath)
	pathPriority  = bits.Field{At: 289, Size: 3}.In(pairPath)
	pathOwner     = bits.Field{At: 296, Size: 8}.In(pairPath)
)

const (
	pathTo    = (pairPath + 128) / 8
	pathToMAC = (pairPath + 304) / 8
)

func (f *Function) createPair(in, out []byte) status {
	const own, shared, none = 0, 1, 3 // where buffers come from
	c := in[pairContext:][:pairContextSize]
	q := &pair{
		Kind: byte(pairKind.Get(c)), Domain: uint32(pairDomain.Get(c)), Context: slices.Clone(c), Doorbell: pairDoorbell.Get(c),
		SendCQ: uint32(pairSendCQ.Get(c)), ReceiveCQ: uint32(pairReceiveCQ.Get(c)), Index: uint32(pairIndex.Get(c)),
		NoRequests: pairNoRequests.Get(c) != 0, NoBuffers: pairSource.Get(c) != own,
	}
	switch q.Kind {
	case kindReliable, kindDatagram, kindManagement, kindKeys:
	case kindSubnet:
		if !f.nic.port.InfiniBand {
			return badParameter
		}
	default:
		return badParameter
	}
	if pairSource.Get(c) == shared {
		q.Shared = uint32(pairShared.Get(c))
	}
	if f.state.CQs[q.SendCQ] == nil || (!q.NoBuffers || q.Shared != 0) && f.state.CQs[q.ReceiveCQ] == nil ||
		q.Shared != 0 && f.state.Shared[q.Shared] == nil {
		return badResource
	}
	q.Buffers = ring{LogStride: uint8(4 + pairStride.Get(c)), LogSize: uint8(pairBuffers.Get(c))}
	q.Requests = ring{LogStride: logBlock, LogSize: uint8(pairRequests.Get(c))}
	size := uint64(0)
	for _, x := range []struct {
		r    *ring
		none bool
	}{{&q.Buffers, q.NoBuffers}, {&q.Requests, q.NoRequests}} {
		x.r.PageShift = uint8(12 + pairLogPage.Get(c))
		x.r.Offset = pairOffset.Get(c)<<(x.r.PageShift-6) + size
		if !x.none {
			size += 1 << (x.r.LogSize + x.r.LogStride)
		}
	}
	if q.Buffers.PageShift > 30 {
		return badParameter
	}
	pages, s := readPages(in, pairOffset.Get(c)<<(q.Buffers.PageShift-6)+size, q.Buffers.PageShift)
	if s != ok {
		return s
	}
	q.Buffers.Pages, q.Requests.Pages = pages, pages
	if q.Number, s = add(&f.state, f.state.Pairs, pairNumbers, q); s != ok {
		return s
	}
	switch q.Kind {
	case kindSubnet:
		f.state.Special[0] = q.Number
	case kindManagement:
		f.state.Special[1] = q.Number
	}
	be.PutUint32(out[8:], q.Number)
	return ok
}

// pages counts them once, as both rings have the same.
func (q *pair) pages() int { return len(q.Buffers.Pages) }

func (q *pair) sound() bool {
	for _, x := range []struct {
		r    *ring
		none bool
	}{{&q.Requests, q.NoRequests}, {&q.Buffers, q.NoBuffers}} {
		if !x.none && !x.r.sound(q.Context, pairContextSize) || x.r.LogSize > logWorkSize {
			return false
		}
	}
	works := q.State == pairReceives || q.State == pairSends
	return len(q.Context) == pairContextSize && q.Link.Sound() && q.State <= pairFailed && q.Requests.LogStride == logBlock &&
		(!works || q.Link.MTU >= 128)
}

func (f *Function) destroyPair(in, _ []byte) status {
	n := numberIn(in)
	for i, special := range f.state.Special {
		if special == n {
			f.state.Special[i] = 0
		}
	}
	for group := range f.state.Groups {
		f.state.leave(group, n)
	}
	return destroy(f.state.Pairs, n)
}

// optional are the fields that a driver may change beside those that a change of the state is for, by the bits that say so.
var optional = map[int][]bits.Field{
	1 << 1:  {{At: 1168, Size: 1}},
	1 << 2:  {{At: 1170, Size: 1}, {At: 1164, Size: 4}},
	1 << 3:  {{At: 1169, Size: 1}},
	1 << 4:  {pathPartition},
	1 << 5:  {pairQKey},
	1 << 6:  {pairWait},
	1 << 8:  {pairReads},
	1 << 9:  {pairServed},
	1 << 12: {pairRetries},
	1 << 13: {pairNotReady},
	1 << 14: {pathTimeout},
	1 << 16: {pathOwner},
	1 << 25: {pairCounters},
}

// change takes a pair from one state to another.
func change(from, to byte) func(f *Function, in, out []byte) status {
	var required []bits.Field
	rights := bits.Field{At: 1164, Size: 7}
	switch {
	case from == stateReset:
		required = []bits.Field{rights, pairQKey, pathPartition, pathOwner, pairCounters}
	case to == pairReceives:
		required = []bits.Field{pairRemote, pairMTU, pairServed, pairExpected, pairWait}
	case to == pairSends && from == pairReceives:
		required = []bits.Field{pairNextSend, pathTimeout, pairRetries, pairNotReady, pairReads}
	}
	return func(f *Function, in, _ []byte) status {
		q := f.state.Pairs[numberIn(in)]
		switch {
		case q == nil:
			return badIndex
		case q.State != from:
			return badState
		}
		c := in[pairContext:][:pairContextSize]
		for _, x := range required {
			x.Put(q.Context, x.Get(c))
		}
		if to == pairReceives {
			partition, owner := pathPartition.Get(q.Context), pathOwner.Get(q.Context) // it has them since it was initialized
			copy(q.Context[wholePath[0]/8:][:wholePath[1]/8], c[wholePath[0]/8:])
			pathPartition.Put(q.Context, partition)
			pathOwner.Put(q.Context, owner)
		}
		mask := int(be.Uint32(in[16:]))
		for bit, fields := range optional {
			if mask&bit != 0 {
				for _, x := range fields {
					x.Put(q.Context, x.Get(c))
				}
			}
		}
		return f.apply(q, to)
	}
}

// apply has a pair work as its context says.
func (f *Function) apply(q *pair, to byte) status {
	c := q.Context
	q.QKey, q.Set = uint32(pairQKey.Get(c)), uint32(pairCounters.Get(c))
	rights, reliable := pairRights.Get(c), q.Kind == kindReliable
	l := &q.Link
	l.Rights = [3]bool{rights>>2&1 != 0, rights>>1&1 != 0, rights&1 != 0}
	l.Timeout, l.Retries, l.NotReady = byte(pathTimeout.Get(c)), byte(pairRetries.Get(c)), byte(pairNotReady.Get(c))
	l.WaitCode, l.Reads = byte(pairWait.Get(c)), 1<<pairReads.Get(c)
	switch {
	case to == pairReceives:
		mtu := pairMTU.Get(c)
		if reliable && (mtu < 1 || mtu > 5) {
			return badParameter
		}
		l.MTU, l.Pair, l.Remote = 128<<min(mtu, 5), q.Number, uint32(pairRemote.Get(c))
		l.SetExpected(uint32(pairExpected.Get(c)))
		if reliable && f.nic.port.InfiniBand {
			q.Path = connectionPath(c)
		} else if reliable {
			from, there := f.state.Addresses[uint32(pathAddress.Get(c))]
			if !there {
				return badParameter
			}
			q.Route = from.route(uint16(pathPriority.Get(c)))
			q.Route.Class, q.Route.Hops = byte(pathDSCP.Get(c))<<2, byte(pathHops.Get(c))
			q.Route.Flow, q.Route.SourcePort = uint32(pathFlow.Get(c)), uint16(pathPort.Get(c))
			copy(q.Route.To[:], c[pathTo:])
			copy(q.Route.ToMAC[:], c[pathToMAC:])
		}
	case to == pairSends && q.State == pairReceives:
		l.Start(uint32(pairNextSend.Get(c)))
	}
	q.State = to
	f.wants(q)
	return ok
}

// connectionPath reads the way of a connection.
func connectionPath(c []byte) path {
	w := path{
		To: uint16(pathLID.Get(c)), Bits: uint16(pathBits.Get(c)), Level: byte(pathLevel.Get(c)),
		Address: byte(pathAddress.Get(c)),
	}
	if pathGlobal.Get(c) != 0 {
		w.Global = &infiniband.Global{
			To: infiniband.Address(c[pathTo:]), Class: byte(pathClass.Get(c)), Hops: byte(pathHops.Get(c)),
			Flow: uint32(pathFlow.Get(c)),
		}
	}
	return w
}

func (f *Function) stopPair(in, _ []byte) status {
	q := f.state.Pairs[numberIn(in)]
	if q == nil {
		return badIndex
	}
	f.stop(q)
	return ok
}

func (f *Function) resetPair(in, _ []byte) status {
	q := f.state.Pairs[numberIn(in)]
	if q == nil {
		return badIndex
	}
	q.State, q.Link, q.Look = stateReset, transport.Connection{}, 0
	q.Sent, q.Posted, q.Taken, q.Given = 0, 0, 0, 0
	return ok
}

func (f *Function) queryPair(in, out []byte) status {
	q := f.state.Pairs[numberIn(in)]
	if q == nil {
		return badIndex
	}
	c := out[min(pairContext, len(out)):]
	copy(c, q.Context)
	pairState.Put(c, uint64(q.State))
	pairNextSend.Put(c, uint64(q.Link.Next))
	pairAcked.Put(c, uint64(q.Link.Acked))
	pairExpected.Put(c, uint64(q.Link.Expected))
	return ok
}

// stop is the end of a pair, but for the requests that it still gives back.
func (f *Function) stop(q *pair) {
	if q.State == pairFailed {
		return
	}
	h := q.at(f)
	q.Link.Drain(h)
	q.State = pairFailed
	f.flush(q)
	if q.Shared != 0 {
		f.raise(eventLast, 0, aboutPair(q.Number))
	}
	const soon = 1_000_000 // a driver may add a last request to receive, for which it does not ring; later each tick will do
	q.Look = f.nic.timer() + soon
	f.nic.alert(q.Look)
}

// flush gives back what a driver has posted.
func (f *Function) flush(q *pair) {
	h := q.at(f)
	for {
		r, there := h.Next()
		if !there {
			break
		}
		h.Done(&r, transport.Flushed)
	}
	if q.Shared != 0 {
		return // the others go on with them
	}
	for {
		r, there := h.Take()
		if !there {
			break
		}
		h.Received(&r, transport.Arrival{Status: transport.Flushed})
	}
}

// aboutPair is what an event says of a pair or a shared queue.
func aboutPair(n uint32) []byte { return be.AppendUint32(make([]byte, 24, 28), n) }

// wants has the worker look at a pair.
func (f *Function) wants(q *pair) {
	if !q.due {
		q.due, f.due = true, append(f.due, q)
	}
}

const burst = 16 // packets of a pair before others have their turn

// serve goes on with the pairs that have something to do, and tells if there is more that can be done now. Those that the link
// holds back stay before the others, in their order and with what is left of their turn, so that however credits come they are
// shared.
func (f *Function) serve() bool {
	var held []*pair
	for n := len(f.due); n > 0 && !f.busy(); n-- {
		q := f.due[0]
		f.due, q.due, q.held = f.due[1:], false, false
		more := f.state.Pairs[q.Number] == q && f.serveOne(q)
		if q.held {
			q.due, held = true, append(held, q)
			continue
		}
		if q.turn = [2]int{}; more {
			f.wants(q)
		}
	}
	if len(held) > 0 {
		f.due = append(held, f.due...)
	}
	return f.ready()
}

// ready tells if a pair has something to do that can be done now.
func (f *Function) ready() bool {
	return !f.busy() && slices.ContainsFunc(f.due, func(q *pair) bool { return !q.held })
}

func (f *Function) serveOne(q *pair) (more bool) {
	switch {
	case q.State == pairFailed:
		f.flush(q)
		return false
	case q.State < pairReceives:
		return false
	case q.Kind == kindDatagram || q.Kind == kindManagement || q.Kind == kindSubnet:
		return q.State == pairSends && f.sendDatagrams(q)
	}
	h, l := q.at(f), &q.Link
	q.part = itsAnswers
	owes := l.Respond(h, burst-q.turn[itsAnswers])
	if q.part = itsRequests; q.State == pairSends && !l.Dead {
		more = l.Transmit(h, burst-q.turn[itsRequests])
	}
	if owes {
		return true
	}
	if l.Dead {
		reason := l.Reason
		f.stop(q)
		switch reason {
		case transport.RemoteAccess:
			f.raise(eventAccess, 0, aboutPair(q.Number))
		case transport.RemoteInvalid:
			f.raise(eventInvalid, 0, aboutPair(q.Number))
		}
		return false
	}
	f.nic.alert(l.Wake())
	return more
}

// expire is called when the time has come that some pair waits for.
func (f *Function) expire() {
	now := f.nic.timer()
	for _, n := range inOrder(f.state.Pairs) {
		q := f.state.Pairs[n]
		h := q.at(f)
		if q.Look != 0 && now >= q.Look {
			q.Look = 0
		}
		if q.Link.Expire(h) || q.State == pairFailed {
			f.wants(q)
		}
		f.nic.alert(q.Look)
		f.nic.alert(q.Link.Wake())
	}
}

// expire has every function do what is due.
func (n *NIC) expire() {
	n.next = 0
	for _, f := range n.functions {
		if !f.quiet {
			f.expire()
		}
	}
	n.release()
	n.askAgain()
}

// alert sets the alarm if there is one to be earlier than the last. 0 is never.
func (n *NIC) alert(at uint64) {
	if at != 0 && (n.next == 0 || at < n.next) {
		n.next = at
	}
}
