// SPDX-License-Identifier: Apache-2.0

// Package transport is what InfiniBand's transport layer does in an adapter: packets from the base header on, and reliable
// connections. It knows nothing of how a packet travels, nor of how a driver asks for things.
package transport

import "encoding/binary"

var be = binary.BigEndian

// Opcodes of packets. Those of a reliable connection are the lowest.
const (
	sendFirst = iota
	sendMiddle
	sendLast
	sendLastImmediate
	sendOnly
	sendOnlyImmediate
	writeFirst
	writeMiddle
	writeLast
	writeLastImmediate
	writeOnly
	writeOnlyImmediate
	readRequest
	answerFirst
	answerMiddle
	answerLast
	answerOnly
	acknowledge
	atomicAnswer
	compareSwap
	fetchAdd
	_
	sendLastInvalidate
	sendOnlyInvalidate

	// Datagram and DatagramImmediate are the only ones of unreliable datagrams.
	Datagram          = 0x64
	DatagramImmediate = 0x65
)

// Sizes of headers.
const (
	baseSize      = 12
	remoteSize    = 16
	atomicSize    = 28
	syndromeSize  = 4
	immediateSize = 4
	datagramSize  = 8
	atomicData    = 8

	// MaxHeaders is that of all headers of a packet.
	MaxHeaders = baseSize + atomicSize
	// MaxMTU is the most that a packet carries.
	MaxMTU = 4096
	// MaxMessage is the most that a message has.
	MaxMessage = 1 << 30
)

// PartitionAt is where the partition is in a packet, which is the host's to write: a connection knows of none.
const PartitionAt = 2

// Header is what the headers of a packet say. What its opcode has no place for is 0.
type Header struct {
	Opcode    byte
	Solicited bool
	WantsAck  bool
	Partition uint16
	Pair      uint32 // that it goes to
	PSN       uint32

	Address   uint64 // these three are of READ, WRITE and atomics
	Key       uint32
	Size      uint32
	Swap      uint64 // or what to add
	Compare   uint64
	Syndrome  byte
	Count     uint32 // of messages
	Immediate uint32 // or the key to invalidate

	QKey, Source uint32 // of datagrams
}

type extension struct{ remote, atomic, syndrome, immediate, datagram bool }

func (x *extension) size() (n int) {
	for _, part := range [...]struct {
		there bool
		size  int
	}{
		{x.remote, remoteSize}, {x.atomic, atomicSize}, {x.syndrome, syndromeSize}, {x.immediate, immediateSize},
		{x.datagram, datagramSize},
	} {
		if part.there {
			n += part.size
		}
	}
	return n
}

// extensions tells the headers that follow the base header, by opcode. An opcode that nobody knows has none.
var extensions = [256]*extension{
	sendFirst: {}, sendMiddle: {}, sendLast: {}, sendLastImmediate: {immediate: true}, sendOnly: {},
	sendOnlyImmediate: {immediate: true}, writeFirst: {remote: true}, writeMiddle: {}, writeLast: {},
	writeLastImmediate: {immediate: true}, writeOnly: {remote: true}, writeOnlyImmediate: {remote: true, immediate: true},
	readRequest: {remote: true}, answerFirst: {syndrome: true}, answerMiddle: {}, answerLast: {syndrome: true},
	answerOnly: {syndrome: true}, acknowledge: {syndrome: true}, atomicAnswer: {syndrome: true},
	compareSwap: {atomic: true}, fetchAdd: {atomic: true},
	sendLastInvalidate: {immediate: true}, sendOnlyInvalidate: {immediate: true},
	Datagram: {datagram: true}, DatagramImmediate: {datagram: true, immediate: true},
}

const pairMask = 1<<24 - 1

// Append writes the headers behind b, for so many bytes of payload.
func (h *Header) Append(b []byte, payload int) []byte {
	const solicited, migrated, wantsAck = 1 << 7, 1 << 6, 1 << 31
	flags := byte(migrated) | byte(-payload&3)<<4
	if h.Solicited {
		flags |= solicited
	}
	psn := h.PSN & pairMask
	if h.WantsAck {
		psn |= wantsAck
	}
	b = append(b, h.Opcode, flags)
	b = be.AppendUint16(b, h.Partition)
	b = be.AppendUint32(b, h.Pair&pairMask)
	b = be.AppendUint32(b, psn)
	x := extensions[h.Opcode]
	if x.datagram {
		b = be.AppendUint32(be.AppendUint32(b, h.QKey), h.Source&pairMask)
	}
	if x.remote || x.atomic {
		b = be.AppendUint32(be.AppendUint64(b, h.Address), h.Key)
	}
	if x.remote {
		b = be.AppendUint32(b, h.Size)
	}
	if x.atomic {
		b = be.AppendUint64(be.AppendUint64(b, h.Swap), h.Compare)
	}
	if x.syndrome {
		b = be.AppendUint32(b, uint32(h.Syndrome)<<24|h.Count&pairMask)
	}
	if h.Opcode == atomicAnswer {
		b = be.AppendUint64(b, h.Swap)
	}
	if x.immediate {
		b = be.AppendUint32(b, h.Immediate)
	}
	return b
}

// Parse takes a packet apart. It is false for one that is too short or of no known kind.
func Parse(b []byte) (h Header, payload []byte, known bool) {
	if len(b) < baseSize || b[1]&0xf != 0 {
		return h, nil, false
	}
	x := extensions[b[0]]
	if x == nil {
		return h, nil, false
	}
	size := x.size()
	if b[0] == atomicAnswer {
		size += atomicData
	}
	padding := int(b[1] >> 4 & 3)
	if len(b) < baseSize+size+padding {
		return h, nil, false
	}
	h = Header{
		Opcode: b[0], Solicited: b[1]>>7 != 0, WantsAck: b[8]>>7 != 0, Partition: be.Uint16(b[2:]),
		Pair: be.Uint32(b[4:]) & pairMask, PSN: be.Uint32(b[8:]) & pairMask,
	}
	at := b[baseSize:]
	if x.datagram {
		h.QKey, h.Source, at = be.Uint32(at), be.Uint32(at[4:])&pairMask, at[datagramSize:]
	}
	if x.remote || x.atomic {
		h.Address, h.Key, at = be.Uint64(at), be.Uint32(at[8:]), at[12:]
	}
	if x.remote {
		h.Size, at = be.Uint32(at), at[4:]
	}
	if x.atomic {
		h.Swap, h.Compare, at = be.Uint64(at), be.Uint64(at[8:]), at[16:]
	}
	if x.syndrome {
		h.Syndrome, h.Count, at = at[0], be.Uint32(at)&pairMask, at[syndromeSize:]
	}
	if h.Opcode == atomicAnswer {
		h.Swap, at = be.Uint64(at), at[atomicData:]
	}
	if x.immediate {
		h.Immediate, at = be.Uint32(at), at[immediateSize:]
	}
	return h, at[:len(at)-padding], true
}

// after is how far one sequence number is behind another. They go round.
func after(a, b uint32) int32 { return int32((a-b)<<8) >> 8 }
