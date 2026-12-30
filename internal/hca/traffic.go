// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"

	"github.com/sineferro/cuckoo/internal/offload"
	"github.com/sineferro/cuckoo/internal/steering"
	"github.com/sineferro/cuckoo/internal/transport"
)

const (
	maxRequest = 1024
	maxPacket  = 1<<logLongest + 1024 // before it is cut, headers and all
	tagSize    = 4
	macsSize   = 12
)

// Opcodes of requests and completions.
const (
	opNothing = 0
	opSend    = 0xa
	opSegment = 0xe

	completeSend    = 0
	completeReceive = 2
	failedSend      = 0xd
	failedReceive   = 0xe
)

// syndrome is what is wrong with a request.
type syndrome byte

const (
	fine            syndrome = 0
	wrongLength     syndrome = 1
	wrongOperation  syndrome = 2
	wrongProtection syndrome = 4
	flushed         syndrome = 5
)

// transmit works on a send queue until it is empty, which it tells. Patient, it stops before that to give others their turn, and
// else only where a stop leaves no time.
func (f *Function) transmit(n uint32, q *workQueue, patient bool) bool {
	if q.State == stateReset {
		return true
	}
	posted, sane := f.posted(q.Doorbell+sendIndex, q.Consumed, &q.Ring)
	if !sane {
		if q.State != stateError {
			f.failSend(n, q, q.Consumed, 0, wrongOperation)
		}
		return true
	}
	q.Posted = posted
	var room [maxRequest]byte
	for done := 0; q.Consumed != q.Posted; done++ {
		if f.off.Load() || f.nic.overdue() || patient && (done == batch || f.nic.cable().Busy()) {
			return false
		}
		index := q.Consumed
		request, blocks, wrong := f.request(&q.Ring, index, q.Posted-index, room[:0])
		q.Consumed += blocks
		switch {
		case q.State == stateError:
			wrong = flushed
		case f.nic.takeSendFault():
			wrong = wrongOperation
		case wrong == fine:
			wrong = f.send(q, request)
		}
		if wrong != fine {
			f.failSend(n, q, index, request[atOpcode], wrong)
		} else if request[atFlags]&completes != 0 {
			var e completion
			be.PutUint32(e[atOwner:], q.Index)
			e.isFor(uint32(request[atOpcode])<<24|n, index)
			f.complete(q.CQ, &e, completeSend, false)
		}
	}
	return true
}

// request reads one of a send queue into the room of b, whole, and tells how many blocks it has. If that cannot be told it has
// all that wait, for nobody knows where the next one starts.
func (f *Function) request(r *ring, index, waiting uint16, b []byte) (request []byte, blocks uint16, wrong syndrome) {
	b = append(b, make([]byte, 1<<logBlock)...)
	if f.read(r.at(uint32(index)), b) != nil {
		return b, waiting, wrongProtection
	}
	size := max(16, int(b[7]&0x3f)*16)
	if blocks = uint16((size + 1<<logBlock - 1) >> logBlock); blocks > waiting {
		return b, waiting, wrongOperation
	}
	for i := uint16(1); i < blocks; i++ {
		b = append(b, make([]byte, 1<<logBlock)...)
		if f.read(r.at(uint32(index+i)), b[int(i)<<logBlock:]) != nil {
			wrong = wrongProtection
		}
	}
	return b[:size], blocks, wrong
}

func (f *Function) failSend(n uint32, q *workQueue, index uint16, opcode byte, s syndrome) {
	q.State = stateError
	var e completion
	be.PutUint32(e[atOwner:], q.Index)
	e[atSyndrome] = byte(s)
	e.isFor(uint32(opcode)<<24|n, index)
	f.complete(q.CQ, &e, failedSend, false)
}

// send does one request.
func (f *Function) send(q *workQueue, request []byte) syndrome {
	const headers = 32
	opcode := request[atOpcode]
	switch {
	case opcode == opNothing:
		return fine
	case f.nic.port.InfiniBand || opcode != opSend && opcode != opSegment || len(request) < headers:
		return wrongOperation
	}
	const insertTag, serviceTag, sizeMask = 1 << 15, 1 << 0, 0x3ff
	inlined := be.Uint16(request[28:])
	tagged := inlined&insertTag != 0
	size := int(inlined & sizeMask)
	if tagged {
		size = 0
	}
	at := headers + (max(size-2, 0)+15)&^15
	if at > len(request) {
		return wrongLength
	}
	n := f.nic
	n.packet = append(n.packet[:0], make([]byte, tagSize)...) // room for a tag before all
	n.packet = append(n.packet, request[30:][:size]...)
	for ; at+segmentSize <= len(request); at += segmentSize {
		s, start := segmentAt(request[at:]), len(n.packet)
		if s.Size > maxPacket || start+int(s.Size) > maxPacket {
			return wrongLength
		}
		n.packet = append(n.packet, make([]byte, s.Size)...)
		if !f.move(q.Domain, s.Key, s.Address, n.packet[start:], localRead, false) {
			return wrongProtection
		}
	}
	frame := n.packet[tagSize:]
	if len(frame) < macsSize+2 {
		return wrongLength
	}
	if tagged {
		frame = n.packet
		copy(frame, frame[tagSize:][:macsSize])
		be.PutUint16(frame[macsSize:], steering.TypeCTag)
		if inlined&serviceTag != 0 {
			be.PutUint16(frame[macsSize:], steering.TypeSTag)
		}
		copy(frame[macsSize+2:], request[30:32])
	}
	const headerSum, dataSum = 1 << 6, 1 << 7 // checksums that are asked for
	flags := request[20]
	if opcode == opSegment {
		most := int(be.Uint16(request[22:]))
		if most == 0 || size == 0 || size > len(frame) {
			return wrongLength
		}
		began := n.Clock.Now()
		cut := offload.Segment(frame, size, most, flags&headerSum != 0, flags&dataSum != 0, func(piece []byte) {
			if n.Clock.Now().Sub(began) >= requestIn {
				n.port.Counts.Unsent++
				return
			}
			p := steering.Parse(piece)
			f.leave(&p)
		})
		if !cut {
			n.port.Counts.Unfinished++
		}
		return fine
	}
	p := steering.Parse(frame)
	if !offload.Fill(&p, flags&headerSum != 0, flags&dataSum != 0) {
		n.port.Counts.Unfinished++
	}
	f.leave(&p)
	return fine
}

const segmentSize = 16

// segmentAt reads a piece of memory in a request.
func segmentAt(b []byte) transport.Segment {
	return transport.Segment{Size: be.Uint32(b), Key: be.Uint32(b[4:]), Address: be.Uint64(b[8:])}
}

// hold keeps a frame until there is time for it.
func (f *Function) hold(frame []byte) {
	if !room(f.state.Held) {
		f.state.Vport.Dropped++
		return
	}
	f.state.Held = append(f.state.Held, bytes.Clone(frame))
}

// deliver gives a function a frame that is for it, or keeps it for later while the function is still.
func (f *Function) deliver(frame []byte) {
	if f.nic.port.InfiniBand {
		f.hear(frame)
		return
	}
	v := &f.state.Vport
	if f.off.Load() {
		v.Dropped++
		return
	}
	if f.quiet {
		f.hold(frame)
		return
	}
	p := steering.Parse(frame)
	if f.arriveRDMA(&p) {
		return
	}
	v.Received.count(frame)
	r, _ := f.state.Steering.Run(steering.Receive, p.Key(0))
	if len(r.To) == 0 {
		v.Dropped++
	}
	for _, to := range r.To {
		if n, hash, known := f.queue(to.ID, &p); to.Kind == steering.ToTIR && known {
			f.fill(n, &p, hash, r.Tag)
		} else {
			v.Dropped++
		}
	}
}

// fill puts a frame into the buffers of the next request of a receive queue.
func (f *Function) fill(n uint32, p *steering.Packet, hash, tag uint32) {
	q := f.state.RQs[n]
	if q == nil || q.State != stateReady {
		f.state.Vport.Dropped++
		return
	}
	if q.Posted == q.Consumed {
		posted, sane := f.posted(q.Doorbell+receiveIndex, q.Consumed, &q.Ring)
		if !sane {
			f.state.Vport.Dropped++
			f.failReceive(n, q, q.Consumed, wrongOperation)
			return
		}
		if q.Posted = posted; q.Posted == q.Consumed {
			if set := uint32(counterSet.Get(q.Context)); set != 0 {
				f.count(set, noBuffer)
			}
			return
		}
	}
	var e completion
	parts := [2][]byte{p.Frame}
	if keepsTags.Get(q.Context) == 0 {
		if tci, tagged := p.CustomerTag(); tagged {
			parts = [2][]byte{p.Frame[:macsSize], p.Frame[macsSize+tagSize:]}
			e.untag(tci)
		}
	}
	index := q.Consumed
	q.Consumed++
	be.PutUint16(e[atIndex:], index)
	s := f.scatter(q, index, parts)
	if s == wrongLength { // only the frame is lost: no driver sets a queue right that ends for this
		q.Consumed--
		f.state.Vport.TooLong++
		return
	}
	if s != fine {
		f.failReceive(n, q, index, s)
		return
	}
	be.PutUint32(e[atOwner:], q.Index)
	be.PutUint32(e[atSize:], uint32(len(parts[0])+len(parts[1])))
	describe(&e, p, hash)
	be.PutUint32(e[atNumber:], tag)
	f.complete(q.CQ, &e, completeReceive, false)
}

func (f *Function) failReceive(n uint32, q *workQueue, index uint16, s syndrome) {
	q.State = stateError
	var e completion
	be.PutUint32(e[atOwner:], q.Index)
	e[atSyndrome] = byte(s)
	e.isFor(n, index)
	f.complete(q.CQ, &e, failedReceive, false)
}

// describe tells in a completion what the card has found out about a packet.
func describe(e *completion, p *steering.Packet, hash uint32) {
	const (
		hashIPv4, hashIPv6, hashTCP, hashUDP = 1 << 2, 2 << 2, 1 << 6, 2 << 6
		isIPv6, isIPv4, isTCP, isUDP         = 1 << 2, 2 << 2, 1 << 4, 2 << 4
		networkRight, transportRight         = 1 << 1, 1 << 2
	)
	c := offload.Check(p)
	be.PutUint16(e[atSum:], c.Sum)
	if c.Network {
		e[atRight] |= networkRight
	}
	if c.Transport {
		e[atRight] |= transportRight
	}
	kind, hashed := byte(0), byte(0)
	switch p.Version {
	case 4:
		kind, hashed = isIPv4, hashIPv4
	case 6:
		kind, hashed = isIPv6, hashIPv6
	}
	switch {
	case p.L4 == 0:
	case p.Protocol == steering.TCP:
		kind, hashed = kind|isTCP, hashed|hashTCP
	default:
		kind, hashed = kind|isUDP, hashed|hashUDP
	}
	e[atKind] |= kind
	if hash != 0 {
		be.PutUint32(e[atHash:], hash)
		e[atHashed] = hashed
	}
}

func (f *Function) scatter(q *workQueue, index uint16, parts [2][]byte) syndrome {
	const startPadding = 1 << 31 // a wish about how the bus is used
	var room [1 << maxStride]byte
	request := room[:1<<q.Ring.LogStride]
	if f.read(q.Ring.at(uint32(index)), request) != nil {
		return wrongProtection
	}
	part := 0
	for ; len(request) >= segmentSize; request = request[segmentSize:] {
		s := segmentAt(request)
		if s.Key == noKey {
			break
		}
		left, address := int(s.Size&^startPadding), s.Address
		for left > 0 && part < len(parts) {
			b := parts[part][:min(left, len(parts[part]))]
			if len(b) > 0 && !f.move(q.Domain, s.Key, address, b, localWrite, true) {
				return wrongProtection
			}
			address, left, parts[part] = address+uint64(len(b)), left-len(b), parts[part][len(b):]
			if len(parts[part]) == 0 {
				part++
			}
		}
	}
	if len(parts[0])+len(parts[1]) > 0 {
		return wrongLength
	}
	return fine
}
