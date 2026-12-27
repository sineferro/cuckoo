// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"slices"
	"time"
)

// Status is how a request ended, by the numbers that an adapter's completions have for it.
type Status byte

// The ways to end.
const (
	Fine            Status = 0
	LocalLength     Status = 1
	LocalOperation  Status = 2
	LocalProtection Status = 4
	Flushed         Status = 5
	WrongKey        Status = 6
	BadAnswer       Status = 0x10
	RemoteInvalid   Status = 0x12
	RemoteAccess    Status = 0x13
	RemoteOperation Status = 0x14
	NoAnswer        Status = 0x15
	NeverReady      Status = 0x16
)

// Operation is what a request asks for.
type Operation byte

// The operations. Local ones send nothing. Snapshots have them, so a change here changes the version in internal/hca/state.go.
const (
	Send Operation = iota
	SendImmediate
	SendInvalidate
	Write
	WriteImmediate
	Read
	CompareSwap
	FetchAdd
	Local
)

func (o Operation) answered() bool { return o == Read || o == CompareSwap || o == FetchAdd }

// Segment is a piece of memory on this side. One without a key is of the request itself.
type Segment struct {
	Key     uint32
	Size    uint32
	Address uint64
	Inline  []byte
}

// Request is one of a send queue.
type Request struct {
	Operation Operation
	Solicited bool
	Fence     bool // it waits until all before it are done
	Size      uint32
	Address   uint64 // these are on the other side
	Key       uint32
	Swap      uint64 // or what to add
	Compare   uint64
	Immediate uint32
	Segments  []Segment
	Status    Status // other than Fine if it cannot be done
	Cookie    uint64 // is the caller's

	First, Packets uint32 // of its sequence numbers
	Got            uint32 // packets of an answer that have come
	Finished       bool
}

// Receive is a request of a receive queue.
type Receive struct {
	Segments []Segment
	Size     uint32
	Cookie   uint64
	Status   Status // other than Fine if it cannot be used
}

// Arrival is what fills one.
type Arrival struct {
	Operation Operation // of the other side
	Size      uint32
	Immediate uint32
	Solicited bool
	Status    Status
}

// Right is what a key may be used for by the other side.
type Right byte

// The rights. Snapshots have them, so a change here changes the version in internal/hca/state.go.
const (
	MayRead Right = iota
	MayWrite
	MaySwap
)

// Event is something to count.
type Event byte

// The events. Snapshots have them, so a change here changes the version in internal/hca/state.go.
const (
	SawWrite Event = iota
	SawRead
	SawAtomic
	SawGap
	SawAgain
	WasNotReady
	ToldGap
	MissedAnswer
	TimedOut
	Events // is their number
)

// Host is the adapter that a connection works in.
type Host interface {
	// Next gives the next request of the send queue, if there is one.
	Next() (Request, bool)
	// Gather and Scatter move data at an offset of what the segments are together.
	Gather(from []Segment, offset uint32, p []byte) Status
	Scatter(to []Segment, offset uint32, p []byte) Status
	// Local does a request that sends nothing.
	Local(r *Request) Status
	Done(r *Request, s Status)
	// Take gives the next request to receive, if there is one.
	Take() (Receive, bool)
	// Fill is Scatter for what one of these is to receive.
	Fill(r *Receive, offset uint32, p []byte) Status
	Received(r *Receive, a Arrival)
	// Remote looks at a key that the other side has named.
	Remote(right Right, key uint32, address uint64, size uint32) bool
	Load(key uint32, address uint64, p []byte) bool
	Store(key uint32, address uint64, p []byte) bool
	// Swap has the 8 bytes at an address be what next makes of them, and gives what they were.
	Swap(key uint32, address uint64, next func(before uint64) uint64) (before uint64, fits bool)
	Invalidate(key uint32) bool
	// Buffer is room for a packet, which Emit sends. Busy is true when it is better not to.
	Buffer() []byte
	// Fits tells if the link takes a packet now, of so many bytes from the base header on. If not, the connection keeps it, and
	// is to be called again when more may be sent.
	Fits(size int) bool
	Emit(packet []byte)
	Busy() bool
	Now() uint64 // in nanoseconds
	Count(e Event)
}

// Settings are what a driver chooses.
type Settings struct {
	Pair, Remote uint32
	MTU          uint32
	Timeout      byte // the exponent of 4096 ns, or 0 to wait forever
	Retries      byte
	NotReady     byte // retries if the other side has no request to receive. 7 is without end.
	WaitCode     byte // what to tell the other side then
	Reads        int  // under way at once
	Rights       [3]bool
}

// answer is one that this side owes: of a READ, or an atomic with its result.
type answer struct {
	First, Packets, Sent uint32
	Key, Size            uint32
	Address              uint64
	Atomic               bool
	Before               uint64
}

// Connection is a reliable one. All of it can be saved.
type Connection struct {
	Settings

	// The side that asks.
	Queue        []Request // not done
	At           int       // the request to go on with
	Offset       uint32    // and its packet
	Next, Acked  uint32    // the number of the next new packet, and the last that is acknowledged
	Tries, Waits byte      // since something went on
	Deadline     uint64    // 0 while nothing is waited for
	Until        uint64    // not before this
	AskedAgain   bool      // answers are missing, and asked for again
	held         bool      // the link takes no more for now, so no time runs

	// The side that answers.
	Expected uint32
	Count    uint32 // messages
	NakSent  bool   // the packet that is expected was not taken, and those behind it are ignored
	OwesNak  byte   // its syndrome, or 0
	OwesAck  bool
	Answers  []answer
	Atomics  []answer // done, for one that is asked for again
	Mode     byte     // of the message that is under way
	Into     *Receive
	Filled   uint32 // of it
	Total    uint32 // of a WRITE
	Address  uint64
	Key      uint32
	Left     uint32

	// Dead tells that it is over: the caller has to see to it that all is flushed.
	Dead   bool
	Reason Status // of a failure of the side that answers
}

const (
	window     = 128 // packets that are not acknowledged
	maxQueue   = 256
	maxAnswers = 64
	ackEvery   = 32

	// A READ is asked for in parts, since nothing else holds back who answers.
	packetsInPart = 32
	partsWindow   = 2 * packetsInPart

	modeNone  = 0
	modeSend  = 1
	modeWrite = 2
)

// Syndromes of an answer. The naks refuse a packet.
const (
	acked        = 0x1f // without a word on credits
	notReady     = 1 << 5
	nak          = 3 << 5
	nakSequence  = nak // one before it is missing
	nakInvalid   = nak | 1
	nakAccess    = nak | 2
	nakFailed    = nak | 3
	syndromeKind = 3 << 5
)

// notReadyWaits are what the codes mean, in units of 10 microseconds.
var notReadyWaits = [32]uint32{
	65536, 1, 2, 3, 4, 6, 8, 12, 16, 24, 32, 48, 64, 96, 128, 192, 256, 384, 512, 768, 1024, 1536, 2048, 3072, 4096, 6144, 8192,
	12288, 16384, 24576, 32768, 49152,
}

// Start sets the first number to send, SetExpected that to receive.
func (c *Connection) Start(psn uint32) { c.Next, c.Acked = psn&pairMask, (psn-1)&pairMask }

// SetExpected sets the number of the first packet to come.
func (c *Connection) SetExpected(psn uint32) { c.Expected = psn & pairMask }

// Sound tells if a connection that was saved is one that this can have made.
func (c *Connection) Sound() bool {
	return c.At >= 0 && c.At <= len(c.Queue) && c.MTU <= MaxMTU && (c.MTU > 0 || len(c.Queue) == 0 && len(c.Answers) == 0) &&
		(c.Dead || c.Mode != modeSend || c.Into != nil)
}

func (c *Connection) packets(size uint32) uint32 {
	return max(1, uint32((uint64(size)+uint64(c.MTU)-1)/uint64(c.MTU)))
}

func (c *Connection) patience() uint64 {
	const least = uint64(16 * time.Millisecond) // for a machine whose processors have other work
	return max(least, 2*4096<<c.Timeout)
}

func (c *Connection) watch(h Host) {
	c.Deadline = 0
	if c.Timeout != 0 && !c.held && after(c.position(), c.Acked) > 1 {
		c.Deadline = h.Now() + c.patience()
	}
}

// position is the number of the packet to send next.
func (c *Connection) position() uint32 {
	if c.At < len(c.Queue) {
		return (c.Queue[c.At].First + c.Offset) & pairMask
	}
	return c.Next
}

// Wake is when Expire wants to be called, or 0.
func (c *Connection) Wake() uint64 {
	switch {
	case c.Dead:
		return 0
	case c.Until != 0:
		return c.Until
	}
	return c.Deadline
}

// Expire does what is due by now, and tells if there is something to send.
func (c *Connection) Expire(h Host) bool {
	now := h.Now()
	switch {
	case c.Dead:
	case c.Until != 0 && now >= c.Until:
		c.Until = 0
		return true
	case c.Until == 0 && c.Deadline != 0 && now >= c.Deadline && h.Busy():
		c.watch(h) // what is to be answered may not even have left
	case c.Until == 0 && c.Deadline != 0 && now >= c.Deadline:
		h.Count(TimedOut)
		c.Deadline, c.AskedAgain = 0, false
		c.again()
		return true
	}
	return false
}

// oldest is the first request that is not finished, or -1.
func (c *Connection) oldest() int {
	return slices.IndexFunc(c.Queue, func(r Request) bool { return !r.Finished })
}

// again goes back to the first packet that is not acknowledged.
func (c *Connection) again() {
	i := c.oldest()
	if i < 0 {
		return
	}
	if c.Tries++; c.Tries > c.Retries {
		c.Queue[i].Status, c.At = NoAnswer, i
		return
	}
	c.back(i)
}

func (c *Connection) back(i int) {
	r := &c.Queue[i]
	c.At, c.Offset = i, 0
	switch {
	case r.Operation == Read:
		c.Offset = r.Got
	case !r.Operation.answered() && r.Operation != Local:
		c.Offset = uint32(max(0, after(c.Acked, r.First)+1))
	}
}

// Transmit sends up to so many packets, and tells if it could go on at once.
func (c *Connection) Transmit(h Host, most int) bool {
	defer c.settle(h)
	if c.held = false; c.Deadline == 0 {
		defer c.watch(h)
	}
	for ; most > 0; most-- {
		if c.Dead || c.Until != 0 {
			return false
		}
		if c.At == len(c.Queue) {
			if len(c.Queue) >= maxQueue {
				return false
			}
			r, there := h.Next()
			if !there {
				return false
			}
			r.First, r.Packets = c.Next, 0
			if r.Operation != Local {
				if r.Packets = c.packets(r.Size); r.Operation == CompareSwap || r.Operation == FetchAdd {
					r.Packets = 1
				}
			}
			c.Next = (c.Next + r.Packets) & pairMask
			c.Queue = append(c.Queue, r)
		}
		r := &c.Queue[c.At]
		if r.Status != Fine || r.Fence && c.At > 0 || !c.room(r) {
			return false // until those before it are done
		}
		if h.Busy() {
			return true
		}
		switch {
		case r.Operation == Local:
			r.Status = h.Local(r)
			r.Finished = r.Status == Fine
			if r.Finished {
				c.step()
			}
		case r.Finished:
			c.step()
		default:
			next := c.Offset + 1
			if r.Operation == Read {
				next = partEnd(c.Offset, r.Packets)
			}
			if r.Status, c.held = c.send(h, r); c.held {
				c.Deadline = 0
				return true
			}
			if r.Status == Fine {
				c.Offset = next
			}
			if r.Status == Fine && next == r.Packets {
				c.step()
			}
		}
		c.settle(h)
	}
	return true
}

func (c *Connection) step() { c.At, c.Offset = c.At+1, 0 }

// partEnd is where the part of a READ ends that has a packet. It is the same when a packet is asked for again, since the other
// side may have seen some parts only.
func partEnd(packet, all uint32) uint32 { return min(all, packet-packet%packetsInPart+packetsInPart) }

// parts is the number of those that are under way of a READ, whose packets have been asked for up to some.
func parts(r *Request, asked uint32) int {
	if asked == r.Got {
		return 0
	}
	return int((asked-1)/packetsInPart - r.Got/packetsInPart + 1)
}

// room tells if a request may go on, as to the packets and the answers that are under way.
func (c *Connection) room(r *Request) bool {
	if r.Operation == Local {
		return true
	}
	reads, numbers := 0, uint32(0) // numbers that a READ has taken for its answers are no packets of this side
	for i := range c.Queue[:c.At] {
		if q := &c.Queue[i]; q.Operation.answered() && !q.Finished {
			reads, numbers = reads+parts(q, q.Packets), numbers+q.Packets-q.Got
		}
	}
	switch most := max(1, c.Reads); {
	case r.Operation == Read:
		ends := partEnd(c.Offset, r.Packets)
		return reads+parts(r, c.Offset) < most && numbers+ends-r.Got <= partsWindow
	case r.Operation.answered():
		return reads < most
	}
	return after(c.position()-numbers, c.Acked) <= window
}

func (c *Connection) send(h Host, r *Request) (s Status, held bool) {
	k, first, last := c.Offset, c.Offset == 0, c.Offset+1 == r.Packets
	p := Header{
		Pair: c.Remote, PSN: r.First + k, Immediate: r.Immediate, Address: r.Address, Key: r.Key, Size: r.Size,
		Swap: r.Swap, Compare: r.Compare, WantsAck: last || (r.First+k)%ackEvery == 0, Solicited: r.Solicited && last,
	}
	var payload uint32
	switch r.Operation {
	case Read:
		p.Opcode, p.WantsAck = readRequest, true
		start := k * c.MTU
		p.Address, p.Size = r.Address+uint64(start), r.Size-start
		if ends := partEnd(k, r.Packets); ends < r.Packets {
			p.Size = ends*c.MTU - start
		}
	case CompareSwap:
		p.Opcode = compareSwap
	case FetchAdd:
		p.Opcode = fetchAdd
	default:
		payload = min(c.MTU, r.Size-k*c.MTU)
		p.Opcode = opcodeOf(r.Operation, first, last)
	}
	b := p.Append(h.Buffer(), int(payload))
	start := len(b)
	b = b[:start+int(payload+3)&^3]
	if !h.Fits(len(b)) {
		return Fine, true
	}
	clear(b[start+int(payload):])
	if s := h.Gather(r.Segments, k*c.MTU, b[start:][:payload]); payload > 0 && s != Fine {
		return s, false
	}
	h.Emit(b)
	return Fine, false
}

func opcodeOf(o Operation, first, last bool) byte {
	kind := byte(sendFirst)
	if o == Write || o == WriteImmediate {
		kind = writeFirst
	}
	switch {
	case !last && first:
		return kind
	case !last:
		return kind + sendMiddle
	case o == SendInvalidate && first:
		return sendOnlyInvalidate
	case o == SendInvalidate:
		return sendLastInvalidate
	}
	kind += sendLast
	if first {
		kind += sendOnly - sendLast
	}
	if o == SendImmediate || o == WriteImmediate {
		kind++
	}
	return kind
}

// settle hands back what is done, in order.
func (c *Connection) settle(h Host) {
	n := 0
	for i := range c.Queue {
		r := &c.Queue[i]
		if r.Status != Fine {
			h.Done(r, r.Status)
			c.Dead = true
			n++
			break
		}
		if !r.Finished {
			break
		}
		h.Done(r, Fine)
		n++
	}
	if n == 0 {
		return
	}
	c.Queue = c.Queue[n:]
	if c.At -= n; c.At < 0 {
		if c.At, c.Offset = 0, 0; len(c.Queue) > 0 {
			c.back(0) // some answers to it may have come
		}
	}
}

// Drain gives up what is under way: the message that is coming, and all requests to send that are not done.
func (c *Connection) Drain(h Host) {
	if c.Into != nil {
		h.Received(c.Into, Arrival{Status: Flushed})
		c.Into = nil
	}
	for i := range c.Queue {
		h.Done(&c.Queue[i], Flushed)
	}
	c.Queue, c.At, c.Offset, c.Deadline, c.Until = nil, 0, 0, 0, 0
	c.Answers, c.OwesAck, c.OwesNak, c.Dead = nil, false, 0, true
}

// answered takes what the other side says to requests of this one.
func (c *Connection) answered(h Host, p *Header, payload []byte) {
	if after(p.PSN, c.Next) >= 0 || after(p.PSN, c.Acked) <= 0 && p.Opcode != acknowledge {
		return // of long ago
	}
	switch p.Opcode {
	case acknowledge:
		c.acknowledged(h, p)
	case atomicAnswer:
		c.acknowledgeTo(h, p.PSN-1)
		r := c.waiting(p.PSN)
		if r == nil || r.Operation == Read {
			return
		}
		// The value is in the machine's own order.
		var b [atomicData]byte
		for i := range b {
			b[i] = byte(p.Swap >> (8 * i))
		}
		if r.Status = h.Scatter(r.Segments, 0, b[:]); r.Status == Fine {
			r.Finished = true
			c.progress(h, p.PSN)
		}
	default:
		c.acknowledgeTo(h, p.PSN-1)
		r := c.waiting(p.PSN)
		if r == nil || r.Operation != Read {
			return
		}
		size := min(c.MTU, r.Size-r.Got*c.MTU)
		if uint32(len(payload)) != size {
			r.Status = BadAnswer
			break
		}
		if r.Status = h.Scatter(r.Segments, r.Got*c.MTU, payload); r.Status != Fine {
			break
		}
		r.Got++
		if r.Finished = r.Got == r.Packets; c.At < len(c.Queue) && r == &c.Queue[c.At] {
			c.Offset = max(c.Offset, r.Got) // it was to be asked for again
		}
		c.progress(h, p.PSN)
	}
	c.settle(h)
}

// waiting finds the request whose next answer has a number. If answers before it are missing they are asked for again.
func (c *Connection) waiting(psn uint32) *Request {
	for i := range c.Queue {
		r := &c.Queue[i]
		if !r.Operation.answered() || r.Finished {
			continue
		}
		switch d := after(psn, r.First+r.Got); {
		case d == 0:
			return r
		case d > 0 && !c.AskedAgain && (i < c.At || i == c.At && c.Offset > r.Got):
			c.AskedAgain = true
			c.again()
		}
		return nil
	}
	return nil
}

func (c *Connection) progress(h Host, psn uint32) {
	c.Acked = psn & pairMask
	c.Tries, c.Waits, c.AskedAgain = 0, 0, false
	c.watch(h)
}

// acknowledgeTo notes that all up to a number has arrived, and tells if answers that must have come before are missing.
func (c *Connection) acknowledgeTo(h Host, psn uint32) (missing bool) {
	if after(psn, c.Acked) <= 0 {
		return false
	}
	for i := range c.Queue {
		r := &c.Queue[i]
		if after(psn, r.First) < 0 {
			break
		}
		if r.Finished || r.Operation == Local {
			continue
		}
		if r.Operation.answered() {
			if last := (r.First + r.Got - 1) & pairMask; after(last, c.Acked) > 0 {
				c.progress(h, last)
			}
			return true
		}
		if after(psn, r.First+r.Packets-1) < 0 {
			break
		}
		r.Finished = true
	}
	c.progress(h, psn)
	if c.At < len(c.Queue) { // what is acknowledged late needs no sending again
		if r := &c.Queue[c.At]; !r.Operation.answered() && !r.Finished && r.Operation != Local {
			c.Offset = max(c.Offset, uint32(max(0, after(psn, r.First)+1)))
		}
	}
	return false
}

func (c *Connection) acknowledged(h Host, p *Header) {
	defer c.settle(h)
	if p.Syndrome&syndromeKind == 0 {
		if c.acknowledgeTo(h, p.PSN) && !c.AskedAgain {
			h.Count(MissedAnswer)
			c.AskedAgain = true
			c.again()
		}
		return
	}
	if after(p.PSN, c.Acked) <= 0 {
		return
	}
	c.acknowledgeTo(h, p.PSN-1)
	switch {
	case p.Syndrome&syndromeKind == notReady:
		h.Count(WasNotReady)
		if c.Waits++; c.Waits > c.NotReady && c.NotReady < 7 {
			c.blame(NeverReady)
			return
		}
		if i := c.oldest(); i >= 0 {
			c.back(i)
		}
		c.Deadline, c.Tries = 0, 0
		c.Until = h.Now() + uint64(notReadyWaits[p.Syndrome&0x1f])*uint64(10*time.Microsecond)
	case p.Syndrome == nakSequence:
		h.Count(ToldGap)
		c.again()
	case p.Syndrome == nakAccess:
		c.blame(RemoteAccess)
	case p.Syndrome == nakFailed:
		c.blame(RemoteOperation)
	default:
		c.blame(RemoteInvalid)
	}
}

// blame has the oldest request fail that is not done.
func (c *Connection) blame(s Status) {
	if i := c.oldest(); i >= 0 {
		c.Queue[i].Status = s
	}
}
