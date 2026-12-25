// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"maps"
	"slices"

	"github.com/sineferro/cuckoo/internal/bits"
	"github.com/sineferro/cuckoo/internal/roce"
	"github.com/sineferro/cuckoo/internal/steering"
)

// state is what a driver has made of a function. All of it is saved but what has a small letter.
type state struct {
	Interface uint16   // the revision of the command interface's meaning
	Pages     []uint64 // given by the machine, and used for nothing
	Next      uint32   // number of an object
	Simple    map[uint32]byte
	Counters  map[uint32]*counters
	EQs       map[uint32]*eventQueue
	CQs       map[uint32]*completionQueue
	SQs, RQs  map[uint32]*workQueue
	Keys      map[uint32]*key
	Pairs     map[uint32]*pair
	Special   [2]uint32 // the pairs for datagrams of management, which others know as 0 and 1
	Shared    map[uint32]*sharedQueue
	Addresses map[uint32]address
	Groups    map[roce.Address][]uint32 // pairs that listen to one
	TIRs      map[uint32][]byte         // as the driver has written them
	RQTs      map[uint32][]uint32
	Steering  steering.Tables
	Held      [][]byte // frames that came while the function was still
	Vport     vport
	Name      [64]byte
	PortSaid  byte   // how the port is, as the driver knows
	listed    uint64 // units of all keys together, which are counted anew after a load
}

// reset leaves what the switch has set for a function.
func (s *state) reset() {
	kept := s.Vport
	kept.reset()
	*s = state{
		Simple: map[uint32]byte{}, Counters: map[uint32]*counters{},
		EQs: map[uint32]*eventQueue{}, CQs: map[uint32]*completionQueue{},
		SQs: map[uint32]*workQueue{}, RQs: map[uint32]*workQueue{}, Keys: map[uint32]*key{}, TIRs: map[uint32][]byte{},
		Pairs: map[uint32]*pair{}, Shared: map[uint32]*sharedQueue{}, Addresses: map[uint32]address{},
		Groups: map[roce.Address][]uint32{},
		RQTs:   map[uint32][]uint32{}, Vport: kept, PortSaid: saysDown,
	}
}

// What a function can have at most, as logarithms where a driver is told them so.
const (
	logQueues    = 10
	logEQs       = 6
	logQueueSize = 22 // of events and completions
	logWorkSize  = 15 // of requests
	logTable     = 8  // of receive queues that a hash chooses among
	maxStride    = 11
	maxCounters  = 1 << 8
	logKeys      = 17
	logUnits     = 24 // of the lists of a key
	logPairs     = 12
	logGroups    = 8
	maxPages     = 1 << 20 // of all queues together, whose places are kept here
	maxMembers   = 1 << 8
	maxAddresses = 1 << 8
	logMessage   = 30 // of bytes
	logReads     = 4  // of a pair that are under way at once
	firstUAR     = firstUserPage >> 12
	endUAR       = BARSize >> 12
	maxHeld      = 1 << 10 // of frames, and
	maxHeldBytes = 2 << 20
	eventSize    = 64
	logComplete  = 6
	completeSize = 1 << logComplete
	logBlock     = 6 // of a send queue's units
)

// number puts a new object into the map of its kind, by a number that is free, and gives that.
func number[T any](s *state, m map[uint32]T, most int, v T) (uint32, status) {
	if len(m) >= most || s.crowded(v) {
		return 0, noResources
	}
	for {
		if s.Next++; s.Next < endUAR || s.Next >= 1<<20 { // the lowest are for pages of the BAR
			s.Next = endUAR
		}
		// Requests to send are rung for by a number only, whatever the kind of queue.
		if _, taken := m[s.Next]; !taken && s.SQs[s.Next] == nil && s.Pairs[s.Next] == nil {
			m[s.Next] = v
			return s.Next, ok
		}
	}
}

// low puts a new object into the map of its kind, by the lowest number of a range that is free there, and gives that.
func low[T any](m map[uint32]T, from, to uint32, v T) (uint32, status) {
	for i := from; i < to; i++ {
		if _, taken := m[i]; !taken {
			m[i] = v
			return i, ok
		}
	}
	return 0, noResources
}

// pagesOf counts the pages of a queue. What is none has no pages, and both rings of a pair have the same.
func pagesOf(object any) int {
	switch q := object.(type) {
	case *eventQueue:
		return len(q.Ring.Pages)
	case *completionQueue:
		return len(q.Ring.Pages)
	case *workQueue:
		return len(q.Ring.Pages)
	case *sharedQueue:
		return len(q.Ring.Pages)
	case *pair:
		return len(q.Buffers.Pages)
	}
	return 0
}

func pagesIn[T any](m map[uint32]T) (n int) {
	for _, q := range m {
		n += pagesOf(q)
	}
	return n
}

// crowded tells if a new object has pages, and too many beside those of the queues that there are.
func (s *state) crowded(object any) bool {
	n := pagesOf(object)
	return n > 0 && n+pagesIn(s.EQs)+pagesIn(s.CQs)+pagesIn(s.SQs)+pagesIn(s.RQs)+pagesIn(s.Shared)+pagesIn(s.Pairs) > maxPages
}

// inOrder gives the numbers of objects for when their order can be seen. That of a map is another each time.
func inOrder[T any](m map[uint32]T) []uint32 { return slices.Sorted(maps.Keys(m)) }

// ring is a queue in the machine's memory.
type ring struct {
	Pages                         []uint64
	PageShift, LogStride, LogSize uint8
	Offset                        uint64 // of the first entry in the first page
}

func (r *ring) at(i uint32) uint64 {
	offset := r.Offset + uint64(i&(1<<r.LogSize-1))<<r.LogStride
	return r.Pages[offset>>r.PageShift] + offset&(1<<r.PageShift-1)
}

func (r *ring) size() uint32 { return 1 << r.LogSize }

const pageList = 272 // in every command that has one

// makeRing reads the pages of one. Where it starts in the first is told in 64ths of a page.
func makeRing(in []byte, logSize, logStride, logPage, offset uint64) (r ring, s status) {
	if logSize > logQueueSize || logStride > maxStride || logPage > 18 {
		return r, badParameter
	}
	r = ring{PageShift: uint8(12 + logPage), LogStride: uint8(logStride), LogSize: uint8(logSize)}
	r.Offset = offset << (r.PageShift - 6)
	r.Pages, s = readPages(in, r.Offset+1<<(logSize+logStride), r.PageShift)
	return r, s
}

func readPages(in []byte, size uint64, shift uint8) (pages []uint64, s status) {
	n := int((size + 1<<shift - 1) >> shift)
	if len(in) < pageList+8*n {
		return nil, badInputLength
	}
	pages = make([]uint64, n)
	for i := range pages {
		pages[i] = be.Uint64(in[pageList+8*i:])
	}
	return pages, ok
}

// eventQueue is one whose entries raise an interrupt.
type eventQueue struct {
	Ring     ring
	Vector   uint32
	Events   [4]uint64 // the kinds that it wants
	Produced uint32
	Consumed uint32
	Armed    bool
	Context  []byte
}

// Fields of the contexts of event and completion queues, which are alike there.
var (
	queueOffset  = bits.Field{At: 84, Size: 6}
	queueLogSize = bits.Field{At: 99, Size: 5}
	eventVector  = bits.Field{At: 180, Size: 12}
	queueLogPage = bits.Field{At: 195, Size: 5}
	cqEQ         = bits.Field{At: 160, Size: 32}
	cqDoorbell   = bits.Field{At: 448, Size: 64}
	queueStatus  = bits.Field{At: 0, Size: 4}
	cqEntry      = bits.Field{At: 8, Size: 3} // the size of a completion: 64 bytes, or 128
	cqMayOverrun = bits.Field{At: 14, Size: 1}
)

const (
	queueContext = 16 // where it is in the commands that have one
	contextSize  = 64
	eventMask    = 88
)

func (f *Function) createEQ(in, out []byte) status {
	c := in[queueContext:][:contextSize]
	r, s := makeRing(in, queueLogSize.Get(c), 6, queueLogPage.Get(c), queueOffset.Get(c))
	if s != ok {
		return s
	}
	q := &eventQueue{Ring: r, Vector: uint32(eventVector.Get(c)), Context: slices.Clone(c)}
	for i := range q.Events {
		q.Events[i] = be.Uint64(in[eventMask+8*i:])
	}
	if f.state.crowded(q) {
		return noResources
	}
	n, s := low(f.state.EQs, 1, 1<<logEQs, q)
	be.PutUint32(out[8:], n)
	return s
}

// The kinds of events in use.
const (
	eventCompletion = 0
	eventCQError    = 4
	eventInvalid    = 0x10 // these four are of a queue pair or a shared queue
	eventAccess     = 0x11
	eventLast       = 0x13
	eventLimit      = 0x14
	eventPort       = 9
	eventCommand    = 0xa
	eventVport      = 0xd
)

// listeners are the queues that want a kind of event.
func (f *Function) listeners(kind byte) (numbers []uint32) {
	for _, n := range inOrder(f.state.EQs) {
		if q := f.state.EQs[n]; q.Events[kind>>6]>>(kind&63)&1 != 0 && kind != eventCompletion {
			numbers = append(numbers, n)
		}
	}
	return numbers
}

func (f *Function) raise(kind, sub byte, data []byte) {
	for _, n := range f.listeners(kind) {
		f.event(f.state.EQs[n], kind, sub, data)
	}
}

func (f *Function) event(q *eventQueue, kind, sub byte, data []byte) {
	if (q.Produced-q.Consumed)&indexMask >= q.Ring.size() {
		f.nic.complain("event queue full", uint32(kind))
		return
	}
	var e [eventSize]byte
	e[1], e[3] = kind, sub
	copy(e[32:60], data)
	e[63] = byte(q.Produced >> q.Ring.LogSize & 1)
	f.publish(q.Ring.at(q.Produced), &e)
	q.Produced++
	if q.Armed {
		q.Armed = false
		f.interrupt(q)
	}
}

// publish writes an entry whose last byte tells the driver that all of it is there.
func (f *Function) publish(at uint64, e *[eventSize]byte) {
	const last = 60
	if f.write(at, e[:last]) != nil || f.write(at+last, e[last:]) != nil {
		f.nic.complain("a queue is not in the machine's memory", 0)
	}
}

func (f *Function) interrupt(q *eventQueue) {
	if f.host != nil {
		f.host.Interrupt(q.Vector)
	}
}

// consumed is a driver's word that it has seen events up to an index, and that it wants an interrupt for the next.
func (f *Function) consumed(number, value uint32) {
	q := f.state.EQs[number]
	if q == nil {
		f.nic.complain("a doorbell for no event queue", number)
		return
	}
	q.Consumed = value & indexMask
	if value&armed != 0 {
		q.Armed = true
	}
	if q.Armed && q.Produced&indexMask != q.Consumed {
		q.Armed = false
		f.interrupt(q)
	}
}

type completionQueue struct {
	Ring      ring
	EQ        uint32
	Doorbell  uint64 // where the driver writes how far it is
	Produced  uint32
	Consumed  uint32 // as last read
	Armed     bool
	Solicited bool   // it is armed for such ones only
	Asked     uint32 // the end of the last of them
	Notified  uint32 // the end of those that the driver has heard of
	Failed    bool
	Context   []byte
}

func (f *Function) createCQ(in, out []byte) status {
	const longest = 1
	c := in[queueContext:][:contextSize]
	if cqEntry.Get(c) > longest {
		return badParameter
	}
	r, s := makeRing(in, queueLogSize.Get(c), logComplete+cqEntry.Get(c), queueLogPage.Get(c), queueOffset.Get(c))
	if s != ok {
		return s
	}
	q := &completionQueue{Ring: r, EQ: uint32(cqEQ.Get(c)), Doorbell: cqDoorbell.Get(c), Context: slices.Clone(c)}
	if f.state.EQs[q.EQ] == nil {
		return badResource
	}
	n, s := number(&f.state, f.state.CQs, 2<<logQueues, q)
	be.PutUint32(out[8:], n)
	return s
}

// completion is an entry of a completion queue.
type completion [completeSize]byte

// Where things are in one.
const (
	atHash      = 12
	atHashed    = 16 // what the hash is of
	atPathBits  = 17 // what of the LID that it came to is not the port's own
	atSum       = 20
	atFromLID   = 22
	atSource    = 24 // the pair that it is from, below what is told of its network
	atRight     = 28 // which checksums are
	atKind      = 29 // of the headers, and if a tag was taken off
	atTag       = 30
	atOwner     = 32 // the driver's name for the queue
	atImmediate = 36 // or a datagram's partition
	atSize      = 44
	atTime      = 48
	atSyndrome  = 55
	atNumber    = 56 // of the queue, below the request's opcode; or what a flow is marked with
	atIndex     = 60 // of the request
	atOutcome   = 63 // and whose turn it is, which is written last
)

// isFor writes which request of which queue it is for.
func (e *completion) isFor(number uint32, index uint16) {
	be.PutUint32(e[atNumber:], number)
	be.PutUint16(e[atIndex:], index)
}

// untag tells of a tag that was taken off.
func (e *completion) untag(tag uint16) {
	const there = 1
	e[atKind] |= there
	be.PutUint16(e[atTag:], tag)
}

// complete puts an entry into a completion queue, and an event into its event queue if the driver waits for one.
// One that the driver waits for only if the other side has asked for that is solicited; so are all failures.
func (f *Function) complete(cq uint32, e *completion, opcode byte, solicited bool) {
	q := f.state.CQs[cq]
	if q == nil || q.Failed {
		return
	}
	if cqMayOverrun.Get(q.Context) == 0 && (q.Produced-q.Consumed)&indexMask >= q.Ring.size() {
		var seen [4]byte
		if err := f.read(q.Doorbell, seen[:]); err == nil {
			q.Consumed = be.Uint32(seen[:]) & indexMask
		}
		if (q.Produced-q.Consumed)&indexMask >= q.Ring.size() {
			const overrun = 1
			q.Failed = true
			f.raise(eventCQError, 0, append(be.AppendUint32(nil, cq), 0, 0, 0, 0, 0, 0, 0, overrun))
			return
		}
	}
	if opcode < failedSend { // the others have what went wrong there
		be.PutUint64(e[atTime:], f.nic.timer())
	}
	e[atOutcome] = opcode<<4 | byte(q.Produced>>q.Ring.LogSize&1)
	r := q.Ring
	r.Offset += 1<<r.LogStride - completeSize // of a long entry it is the end, and what is before that is for data
	f.publish(r.at(q.Produced), (*[eventSize]byte)(e))
	q.Produced++
	const far = 1 << 30
	if q.Produced-q.Notified > far { // these go round, and one that is too far ahead of the other would seem to be behind it
		q.Notified = q.Produced - far
	}
	solicited = solicited || opcode >= failedSend
	if solicited {
		q.Asked = q.Produced
	}
	if q.Armed && (!q.Solicited || solicited) {
		f.notify(cq, q)
	}
}

func (f *Function) notify(cq uint32, q *completionQueue) {
	q.Armed, q.Notified = false, q.Produced
	if eq := f.state.EQs[q.EQ]; eq != nil {
		f.event(eq, eventCompletion, 0, be.AppendUint32(make([]byte, 24, 28), cq))
	}
}

// arm is a driver's wish to hear of the first completion from an index on.
func (f *Function) arm(cq, value uint32) {
	index := value & indexMask
	q := f.state.CQs[cq]
	if q == nil {
		f.nic.front.Lock()
		started := f.segment.Queue
		f.nic.front.Unlock()
		if started { // a driver that has just found out about a reset looks through all its queues once more, and rings for them
			f.nic.complain("a doorbell for no completion queue", cq)
		}
		return
	}
	q.Consumed, q.Armed, q.Solicited = index, true, value&armed != 0
	seen := q.Produced
	if q.Solicited {
		seen = q.Asked
	}
	// Programs wish for the next event before they look at what the last one was for, which is no reason for another.
	if int32((seen-index)<<8) > 0 && int32(seen-q.Notified) > 0 {
		f.notify(cq, q)
	}
}

func (f *Function) queryCQ(in, out []byte) status {
	q := f.state.CQs[numberIn(in)]
	if q == nil {
		return badIndex
	}
	c := out[min(queueContext, len(out)):]
	copy(c, q.Context)
	if q.Failed {
		const overflow = 9
		queueStatus.Put(c, overflow)
	}
	producer := bits.Field{At: 360, Size: 24}
	producer.Put(c, uint64(q.Produced))
	return ok
}

func (f *Function) queryEQ(in, out []byte) status {
	q := f.state.EQs[uint32(in[11])]
	if q == nil {
		return badIndex
	}
	copy(out[min(queueContext, len(out)):], q.Context)
	return ok
}

// workQueue is one of requests, to send or to receive.
type workQueue struct {
	Ring     ring
	CQ       uint32
	Domain   uint32
	Doorbell uint64 // where the driver writes how far it is
	State    byte
	Index    uint32
	Consumed uint16
	Posted   uint16 // as last read
	Context  []byte
}

// The states of a work queue.
const (
	stateReset = 0
	stateReady = 1
	stateError = 3
)

const (
	workContext     = 32
	workContextSize = 240
	workRing        = 384 // in the context, in bits
)

var (
	workCQ       = bits.Field{At: 72, Size: 24}
	workState    = bits.Field{At: 8, Size: 4}
	keepsTags    = bits.Field{At: 3, Size: 1} // of a receive queue
	counterSet   = bits.Field{At: 96, Size: 8}
	workType     = bits.Field{At: 0, Size: 4}.In(workRing)
	workDomain   = bits.Field{At: 72, Size: 24}.In(workRing)
	workDoorbell = bits.Field{At: 128, Size: 64}.In(workRing)
	workOffset   = bits.Field{At: 43, Size: 5}.In(workRing)
	workLimit    = bits.Field{At: 48, Size: 16}.In(workRing)
	workIndex    = bits.Field{At: 40, Size: 24} // the name that the driver has for it
	workStride   = bits.Field{At: 268, Size: 4}.In(workRing)
	workLogPage  = bits.Field{At: 275, Size: 5}.In(workRing)
	workLogSize  = bits.Field{At: 283, Size: 5}.In(workRing)
)

func (f *Function) createWork(in, out []byte, queues map[uint32]*workQueue, kind, minStride, most uint64) status {
	c := in[workContext:][:workContextSize]
	if workType.Get(c) != kind || workLogSize.Get(c) > logWorkSize || workStride.Get(c) < minStride || workStride.Get(c) > most {
		return badParameter
	}
	r, s := makeRing(in, workLogSize.Get(c), workStride.Get(c), workLogPage.Get(c), workOffset.Get(c))
	if s != ok {
		return s
	}
	q := &workQueue{
		Ring: r, CQ: uint32(workCQ.Get(c)), Domain: uint32(workDomain.Get(c)), Doorbell: workDoorbell.Get(c),
		Index: uint32(workIndex.Get(c)), Context: slices.Clone(c),
	}
	if f.state.CQs[q.CQ] == nil {
		return badResource
	}
	n, s := number(&f.state, queues, 1<<logQueues, q)
	be.PutUint32(out[8:], n)
	return s
}

const (
	cyclic       = 1
	minRQStride  = 4
	receiveIndex = 0 // in a work queue's doorbell record
	sendIndex    = 4
)

func (f *Function) createSQ(in, out []byte) status {
	return f.createWork(in, out, f.state.SQs, cyclic, logBlock, logBlock)
}

func (f *Function) createRQ(in, out []byte) status {
	return f.createWork(in, out, f.state.RQs, cyclic, minRQStride, maxStride)
}

func (f *Function) modifyWork(in []byte, q *workQueue) status {
	if q == nil {
		return badIndex
	}
	was, c := in[8]>>4, in[workContext:][:workContextSize]
	next := byte(workState.Get(c))
	known := next == stateReset || next == stateReady || next == stateError
	if was != q.State || !known || q.State == stateError && next == stateReady {
		return badState
	}
	const keepTags, counter = 1 << 1, 1 << 3
	mask := be.Uint64(in[16:])
	if mask&keepTags != 0 {
		keepsTags.Put(q.Context, keepsTags.Get(c))
	}
	if mask&counter != 0 {
		counterSet.Put(q.Context, counterSet.Get(c))
	}
	if next == stateReset {
		q.Consumed, q.Posted = 0, 0
	}
	q.State = next
	return ok
}

func queryWork(out []byte, q *workQueue) status {
	if q == nil {
		return badIndex
	}
	c := out[min(workContext, len(out)):]
	copy(c, q.Context)
	workState.Put(c, uint64(q.State))
	return ok
}

// posted reads how far a driver has filled a ring of which some is done. It is false if that cannot be: the driver's word is
// nowhere in memory, or it is for more than there is room for. Then no more is there.
func (f *Function) posted(record uint64, done uint16, r *ring) (upTo uint16, sane bool) {
	var b [4]byte
	if f.read(record, b[:]) != nil {
		return done, false
	}
	if upTo = uint16(be.Uint32(b[:])); uint32(upTo-done) > r.size() {
		return done, false
	}
	return upTo, true
}

// noKey stands where a request to receive has no more pieces of memory.
const noKey = 0x100

// Where the opcode and the flags of a request to send are, and the flags.
const (
	atOpcode  = 3
	atFlags   = 11
	solicits  = 1 << 1 // an event at the other side
	completes = 1 << 3 // even if nothing goes wrong
)

func numberIn(in []byte) uint32 { return be.Uint32(in[8:]) & indexMask }

func destroy[T any](m map[uint32]T, n uint32) status {
	if _, there := m[n]; !there {
		return badIndex
	}
	delete(m, n)
	return ok
}
