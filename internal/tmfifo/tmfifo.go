// SPDX-License-Identifier: Apache-2.0

// Package tmfifo is the form of what goes between a server and a BlueField's own computer by the pair of FIFOs in its rshim:
// words of 8 bytes, in which frames of a network and the text of a console follow each other, each behind a head that says what
// it is.
package tmfifo

import "encoding/binary"

// Word is the size of what the FIFOs move at a time.
const Word = 8

// Kind is what a message is.
type Kind uint8

// The kinds that carry something. They are numbers of virtio devices.
const (
	Net     Kind = 1
	Console Kind = 3
)

// The longest that a message is. A driver reads a longer frame's bytes as heads.
const (
	MaxFrame = 1536 // of the network
	MaxText  = 4096 // of the console
)

func (k Kind) longest() int {
	switch k {
	case Net:
		return MaxFrame
	case Console:
		return MaxText
	}
	return 0
}

// Size is that of a message with so much in it.
func Size(payload int) int { return Word + (payload+Word-1)/Word*Word }

// Append adds a message: a head, what it carries, and zeros up to a whole word.
func Append(b []byte, kind Kind, payload []byte) []byte {
	head := [Word]byte{byte(kind)}
	binary.BigEndian.PutUint16(head[1:], uint16(len(payload)))
	head[Word-1] = -sum(head[:])
	b = append(append(b, head[:]...), payload...)
	return append(b, make([]byte, Size(len(payload))-Word-len(payload))...)
}

func sum(b []byte) (s byte) {
	for _, v := range b {
		s += v
	}
	return s
}

// Decoder finds the messages in a stream of words. The zero value is at a head.
type Decoder struct {
	kind Kind
	size int    // of the payload that is on its way
	had  []byte // of the message, its head included, or nothing between two
}

// Word takes the next word, and gives the message that it ends, which holds until the next call. One with nothing in it is none,
// and neither is what only says something of the link. A word that is no head where one is due is passed over.
func (d *Decoder) Word(w [Word]byte) (kind Kind, payload []byte, ends bool) {
	if len(d.had) == 0 {
		kind, size := Kind(w[0]), int(binary.BigEndian.Uint16(w[1:]))
		const unchecked = 0 // from a driver of before there were sums
		if size == 0 || size > kind.longest() || w[Word-1] != unchecked && sum(w[:]) != 0 {
			return 0, nil, false
		}
		d.kind, d.size = kind, size
	}
	if d.had = append(d.had, w[:]...); len(d.had) < Size(d.size) {
		return 0, nil, false
	}
	payload = d.had[Word:][:d.size]
	d.had = d.had[:0]
	return d.kind, payload, true
}

// Partial is what there is of a message that has not ended. The words of it make another decoder stand where this one does.
func (d *Decoder) Partial() []byte { return d.had }
