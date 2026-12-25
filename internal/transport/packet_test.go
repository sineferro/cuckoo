// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"bytes"
	"testing"
)

func TestPackets(t *testing.T) {
	base := Header{Partition: 0xffff, Pair: 0x123456, PSN: 0xabcdef}
	with := func(opcode byte, more func(*Header)) Header {
		h := base
		h.Opcode = opcode
		more(&h)
		return h
	}
	write := func(opcode byte, word uint32) Header {
		return with(opcode, func(h *Header) { h.Address, h.Key, h.Size, h.Immediate, h.WantsAck = 1<<40, 7, 9000, word, true })
	}
	for name, c := range map[string]struct {
		h       Header
		payload int
		size    int
	}{
		"send":              {with(sendMiddle, func(*Header) {}), 256, 12},
		"immediate":         {with(sendOnlyImmediate, func(h *Header) { h.Immediate, h.Solicited = 0xfeed, true }), 5, 16},
		"write":             {write(writeFirst, 0), 256, 28},
		"write with a word": {write(writeOnlyImmediate, 4), 3, 32},
		"read":              {with(readRequest, func(h *Header) { h.Address, h.Key, h.Size = 1<<63, 1<<31, 1<<30 }), 0, 28},
		"first answer":      {with(answerFirst, func(h *Header) { h.Syndrome, h.Count = 0x1f, 77 }), 256, 16},
		"answer":            {with(answerMiddle, func(*Header) {}), 256, 12},
		"swap":              {with(compareSwap, func(h *Header) { h.Address, h.Key, h.Swap, h.Compare = 8, 1, 2, 3 }), 0, 40},
		"atomic answer":     {with(atomicAnswer, func(h *Header) { h.Syndrome, h.Count, h.Swap = 1, 2, 1<<60 }), 0, 24},
		"key to revoke":     {with(sendLastInvalidate, func(h *Header) { h.Immediate = 0x11 }), 2, 16},
		"datagram":          {with(DatagramImmediate, func(h *Header) { h.QKey, h.Source, h.Immediate = 1<<31, 99, 5 }), 7, 24},
	} {
		t.Run(name, func(t *testing.T) {
			b := c.h.Append(nil, c.payload)
			if len(b) != c.size {
				t.Fatalf("%d bytes of headers, not %d", len(b), c.size)
			}
			want := bytes.Repeat([]byte{0xa5}, c.payload)
			b = append(append(b, want...), make([]byte, -c.payload&3)...)
			h, payload, known := Parse(b)
			if !known || h != c.h || !bytes.Equal(payload, want) {
				t.Errorf("%v %+v with %d bytes, not %+v", known, h, len(payload), c.h)
			}
			if _, _, known := Parse(b[:c.size-1]); known {
				t.Error("a short one was taken")
			}
		})
	}
	if _, _, known := Parse(append([]byte{0x15}, make([]byte, 50)...)); known {
		t.Error("an opcode that there is none of was taken")
	}
	later := append([]byte{sendOnly, 1}, make([]byte, 50)...)
	if _, _, known := Parse(later); known {
		t.Error("another version of the header was taken")
	}
}

// The first bytes of a packet, as the specification draws them.
func TestBaseHeader(t *testing.T) {
	h := Header{Opcode: sendOnly, Partition: 0xffff, Pair: 0x11, PSN: 0x223344, WantsAck: true, Solicited: true}
	want := []byte{0x04, 0x80 | 0x40 | 3<<4, 0xff, 0xff, 0, 0, 0, 0x11, 0x80, 0x22, 0x33, 0x44}
	if b := h.Append(nil, 1); !bytes.Equal(b, want) {
		t.Errorf("% x, not % x", b, want)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte{sendOnly, 0x40, 0xff, 0xff, 0, 0, 0, 1, 0, 0, 0, 1, 1, 2, 3, 4})
	h := Header{Opcode: writeOnlyImmediate, Size: 3}
	f.Add(append(h.Append(nil, 3), 1, 2, 3, 0))
	f.Fuzz(func(t *testing.T, b []byte) {
		h, payload, known := Parse(b)
		if !known {
			return
		}
		again := append(append(h.Append(nil, len(payload)), payload...), make([]byte, -len(payload)&3)...)
		if h2, p2, known := Parse(again); !known || h2 != h || !bytes.Equal(payload, p2) {
			t.Errorf("%+v became %+v", h, h2)
		}
	})
}
