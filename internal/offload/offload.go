// SPDX-License-Identifier: Apache-2.0

// Package offload does to frames what a driver leaves to the card: checksums, and cutting what is too long for the wire.
package offload

import (
	"encoding/binary"
	"math/bits"
	"slices"

	"github.com/sineferro/cuckoo/internal/steering"
)

var be = binary.BigEndian

// sum adds to a ones' complement sum of 16-bit words. What it adds has to start at an even place of the whole.
func sum(s uint64, b []byte) uint64 {
	var carry uint64
	for ; len(b) >= 8; b = b[8:] {
		s, carry = bits.Add64(s, be.Uint64(b), carry)
	}
	s, carry = bits.Add64(s, 0, carry)
	var rest [8]byte
	copy(rest[:], b)
	s, carry = bits.Add64(s, be.Uint64(rest[:]), carry)
	return s + carry
}

func fold(s uint64) uint16 {
	for s>>16 != 0 {
		s = s>>16 + s&0xffff
	}
	return uint16(s)
}

// Where the checksums are in their headers.
const (
	ofIPv4 = 10
	ofTCP  = 16
	ofUDP  = 6
)

// ipHeader is that of IPv4, or nothing.
func ipHeader(p *steering.Packet) []byte {
	if p.Version != 4 {
		return nil
	}
	return p.Frame[p.Network:][:int(p.Frame[p.Network]&0xf)*4]
}

// pseudo is the sum of what a transport's checksum has beside the transport's own bytes.
func pseudo(p *steering.Packet) uint64 {
	return sum(uint64(p.Protocol)+uint64(p.End-p.L4), p.Addresses())
}

// Fill writes the checksums of the IP header and of the transport, as asked for, into the frame. It is false if it does not find
// where.
func Fill(p *steering.Packet, network, transport bool) bool {
	if header := ipHeader(p); network && header != nil {
		be.PutUint16(header[ofIPv4:], 0)
		be.PutUint16(header[ofIPv4:], ^fold(sum(0, header)))
	}
	if !transport || p.L4 == 0 {
		return !transport
	}
	at := p.L4 + ofTCP
	if p.Protocol == steering.UDP {
		at = p.L4 + ofUDP
	}
	be.PutUint16(p.Frame[at:], 0)
	c := ^fold(sum(pseudo(p), p.Frame[p.L4:p.End]))
	if c == 0 && p.Protocol == steering.UDP {
		c = 0xffff // for 0 says that there is none
	}
	be.PutUint16(p.Frame[at:], c)
	return true
}

// Checked is what a card finds out about the checksums of a frame.
type Checked struct {
	Sum                uint16 // of the IP packet, headers and all
	Network, Transport bool   // these are right
}

// Check goes over a frame that has come in.
func Check(p *steering.Packet) (c Checked) {
	if p.Version == 0 {
		return c
	}
	header := ipHeader(p)
	own := sum(0, header)
	c.Network = header == nil || fold(own) == 0xffff
	if p.L4 == 0 {
		c.Sum = fold(sum(0, p.Frame[p.Network:p.End]))
		return c
	}
	if header == nil {
		own = sum(0, p.Frame[p.Network:p.L4])
	}
	rest := sum(0, p.Frame[p.L4:p.End])
	c.Sum = fold(uint64(fold(own)) + uint64(fold(rest)))
	none := p.Protocol == steering.UDP && p.Version == 4 && be.Uint16(p.Frame[p.L4+ofUDP:]) == 0
	c.Transport = none || fold(uint64(fold(pseudo(p)))+uint64(fold(rest))) == 0xffff
	return c
}

// MaxSegments is the most that Linux ever wants of one frame.
const MaxSegments = 1 << 16

// Segment cuts a frame whose first header bytes go before each piece. It gives each to the callback in the same buffer, with
// lengths, numbers, flags and the checksums asked for as they have to be. It is false if the frame cannot be cut.
func Segment(frame []byte, header, size int, network, transport bool, each func([]byte)) bool {
	if size <= 0 || header <= 0 || header >= len(frame) || (len(frame)-header+size-1)/size > MaxSegments {
		return false
	}
	// The lengths in the headers are of the whole, or 0 if that does not fit, so they tell nothing.
	first := append(make([]byte, 0, header+size), frame[:min(len(frame), header+size)]...)
	if p := steering.Parse(first); !resize(first, p.Network) {
		return false
	}
	p := steering.Parse(first)
	if p.L4 == 0 || p.L4+steering.TransportSize(p.Protocol) > header {
		return false
	}
	const fin, push, congestionReduced = 1 << 0, 1 << 3, 1 << 7
	l4, ip, tcp := p.L4, p.Network, p.Protocol == steering.TCP
	var sequence uint32
	var flags byte
	if tcp {
		sequence, flags = be.Uint32(first[l4+4:]), first[l4+13]
	}
	identification := be.Uint16(first[ip+4:])
	for n, at := 0, header; at < len(frame); n, at = n+1, at+size {
		piece := slices.Concat(first[:header], frame[at:min(len(frame), at+size)])
		resize(piece, ip)
		if p.Version == 4 {
			be.PutUint16(piece[ip+4:], identification+uint16(n))
		}
		if tcp {
			be.PutUint32(piece[l4+4:], sequence+uint32(at-header))
			now := flags
			if at+size < len(frame) {
				now &^= fin | push
			}
			if n > 0 {
				now &^= congestionReduced
			}
			piece[l4+13] = now
		} else {
			be.PutUint16(piece[l4+4:], uint16(len(piece)-l4))
		}
		p := steering.Parse(piece)
		Fill(&p, network, transport)
		each(piece)
	}
	return true
}

// resize writes the length of a frame into its IP header, which starts at a place. It is false if there is no room for one, or if
// the frame is longer than one can say.
func resize(frame []byte, at int) bool {
	const four, six, most = 20, 40, 1<<16 - 1
	if at == 0 || len(frame) < at+four {
		return false
	}
	switch ip := frame[at:]; {
	case ip[0]>>4 == 4 && len(ip) <= most:
		be.PutUint16(ip[2:], uint16(len(ip)))
	case ip[0]>>4 == 6 && len(ip) >= six && len(ip) <= six+most:
		be.PutUint16(ip[4:], uint16(len(ip)-six))
	default:
		return false
	}
	return true
}
