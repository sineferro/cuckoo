// SPDX-License-Identifier: Apache-2.0

// Package steering decides where a frame goes: it takes frames apart, and runs them through the flow tables that a driver
// has made. Tables of a function's receiving side and those of the switch between functions are of one kind.
package steering

import (
	"bytes"
	"encoding/binary"
	"math/bits"
)

var be = binary.BigEndian

// EtherTypes and protocols that are taken apart.
const (
	typeIPv4 = 0x0800
	typeIPv6 = 0x86dd

	// TypeCTag and TypeSTag are those of the tags of a customer and of a provider.
	TypeCTag = 0x8100
	TypeSTag = 0x88a8

	TCP = 6
	UDP = 17
)

// Packet is a frame taken apart.
type Packet struct {
	Frame    []byte
	Version  int // of IP, 4 or 6, or 0
	Network  int // where the IP header starts, or what follows the tags
	Protocol byte
	L4       int // where the transport's header starts, or 0 if it is not there or not known
	End      int // of the IP packet, without the frame's padding
	Fragment bool

	etherType uint16
	tag       uint16
	tagged    uint16 // the EtherType of the first tag, or 0
}

const macs = 12

// Parse takes a frame apart, as far as it can be trusted to be what it says.
func Parse(frame []byte) Packet {
	p := Packet{Frame: frame, End: len(frame)}
	if len(frame) < macs+2 {
		return p
	}
	at := macs
	for p.etherType = be.Uint16(frame[at:]); p.etherType == TypeCTag || p.etherType == TypeSTag; {
		if len(frame) < at+6 {
			return p
		}
		if p.tagged == 0 {
			p.tagged, p.tag = p.etherType, be.Uint16(frame[at+2:])
		}
		at += 4
		p.etherType = be.Uint16(frame[at:])
	}
	p.Network = at + 2
	switch ip := frame[p.Network:]; {
	case p.etherType == typeIPv4 && len(ip) >= 20 && ip[0]>>4 == 4:
		header, size := int(ip[0]&0xf)*4, int(be.Uint16(ip[2:]))
		if header < 20 || size < header || size > len(ip) {
			return p
		}
		p.Version, p.Protocol, p.End = 4, ip[9], p.Network+size
		p.Fragment = be.Uint16(ip[6:])&0x3fff != 0
		p.transport(p.Network + header)
	case p.etherType == typeIPv6 && len(ip) >= 40 && ip[0]>>4 == 6:
		size := 40 + int(be.Uint16(ip[4:]))
		if size > len(ip) {
			return p
		}
		p.Version, p.Protocol, p.End = 6, ip[6], p.Network+size
		p.transport(p.extended(p.Network + 40))
	}
	return p
}

// extended goes over the headers between that of IPv6 and the transport's, and gives where they end. It stops at one that sends
// the packet on to another address, for with that the transport's checksum is made.
func (p *Packet) extended(at int) int {
	const hops, routing, fragment, destination = 0, 43, 44, 60
	for at+8 <= p.End {
		header := p.Frame[at:]
		switch on := header[3] != 0; {
		case p.Protocol == hops, p.Protocol == destination, p.Protocol == routing && !on:
		default:
			p.Fragment = p.Protocol == fragment
			return at
		}
		p.Protocol = header[0]
		at += 8 * (1 + int(header[1]))
	}
	return at
}

// TransportSize is the least that the header of a transport takes, or 0 for one that is not taken apart.
func TransportSize(protocol byte) int {
	switch protocol {
	case TCP:
		return 20
	case UDP:
		return 8
	}
	return 0
}

func (p *Packet) transport(at int) {
	size := TransportSize(p.Protocol)
	if size != 0 && !p.Fragment && at+size <= p.End {
		p.L4 = at
	}
}

// Addresses gives the source and the destination address of IP, one behind the other.
func (p *Packet) Addresses() []byte {
	switch p.Version {
	case 4:
		return p.Frame[p.Network+12 : p.Network+20]
	case 6:
		return p.Frame[p.Network+8 : p.Network+40]
	}
	return nil
}

// Multicast tells if a frame is for more than one, broadcasts among them.
func Multicast(frame []byte) bool { return len(frame) > 0 && frame[0]&1 != 0 }

// Key is what flow tables compare: the outer headers and the first miscellaneous fields, in the driver's layout.
type Key [keySize / 8]uint64

const (
	keySize    = 128
	headerSize = 64 // of the outer headers, before the others
)

// MakeKey reads one from its bytes.
func MakeKey(b []byte) (k Key) {
	for i := range k {
		if len(b) >= 8*(i+1) {
			k[i] = be.Uint64(b[8*i:])
		}
	}
	return k
}

// Known are the fields that Key gives. A rule that looks at others would never fit.
var Known = func() Key {
	b := bytes.Repeat([]byte{0xff}, headerSize+8)
	clear(b[24:28])           // the kind of transport, the header's length and the hops that are left
	clear(b[headerSize:][:6]) // all but the source port
	return MakeKey(b)
}()

// Within tells if a mask has only fields of another.
func (k *Key) Within(mask *Key) bool { return k.within(mask) == *k }

func (k *Key) within(mask *Key) (out Key) {
	for i := range k {
		out[i] = k[i] & mask[i]
	}
	return out
}

// Key gives what there is to compare of a packet that comes from a virtual port.
func (p *Packet) Key(source uint16) Key {
	var b [keySize]byte
	be.PutUint16(b[headerSize+6:], source)
	if len(p.Frame) < macs+2 {
		return MakeKey(b[:])
	}
	copy(b[8:14], p.Frame)
	copy(b[0:6], p.Frame[6:])
	be.PutUint16(b[6:], p.etherType)
	const cTag, sTag, fragment = 0x80, 0x40, 0x20
	switch p.tagged {
	case TypeCTag:
		b[18] |= cTag
	case TypeSTag:
		b[18] |= sTag
	}
	be.PutUint16(b[14:], p.tag)
	if p.Version == 0 {
		return MakeKey(b[:])
	}
	b[16] = p.Protocol
	b[18] |= byte(p.Version) << 1
	if p.Fragment {
		b[18] |= fragment
	}
	ip := p.Frame[p.Network:]
	if p.Version == 4 {
		b[17] = ip[1]
		copy(b[44:48], ip[12:])
		copy(b[60:64], ip[16:])
	} else {
		b[17] = byte(be.Uint16(ip) >> 4)
		copy(b[32:64], ip[8:])
	}
	if p.L4 == 0 {
		return MakeKey(b[:])
	}
	if l4 := p.Frame[p.L4:]; p.Protocol == TCP {
		copy(b[20:24], l4)
		b[18] |= l4[12] & 1
		b[19] = l4[13]
	} else {
		copy(b[28:32], l4)
	}
	return MakeKey(b[:])
}

// Fields of a packet that a hash can go over: the bits of a driver's choice, which is passed on as it is.
const (
	SourceAddress = 1 << iota
	DestinationAddress
	SourcePort
	DestinationPort
)

// HashKeySize is that of the secret of a hash.
const HashKeySize = 40

// Hash is that of Toeplitz over the chosen fields. A symmetric one is the same for both directions of a flow.
func (p *Packet) Hash(secret *[HashKeySize]byte, fields int, symmetric bool) uint32 {
	addresses := p.Addresses()
	half := len(addresses) / 2
	source, destination := addresses[:half], addresses[half:]
	var from, to []byte
	if p.L4 != 0 {
		from, to = p.Frame[p.L4:][:2], p.Frame[p.L4+2:][:2]
	}
	if symmetric && (string(source) > string(destination) || string(source) == string(destination) && string(from) > string(to)) {
		source, destination, from, to = destination, source, to, from
	}
	var in [36]byte
	n := 0
	for i, part := range [][]byte{source, destination, from, to} {
		if fields>>i&1 != 0 {
			n += copy(in[n:], part)
		}
	}
	return toeplitz(secret, in[:n])
}

func toeplitz(secret *[HashKeySize]byte, in []byte) (hash uint32) {
	for i, b := range in {
		window := uint64(be.Uint32(secret[i:]))<<8 | uint64(secret[i+4])
		for b != 0 {
			bit := bits.LeadingZeros8(b)
			hash ^= uint32(window >> (8 - bit))
			b &^= 0x80 >> bit
		}
	}
	return hash
}

// CustomerTag gives the first tag if it is one that a card takes off.
func (p *Packet) CustomerTag() (uint16, bool) { return p.tag, p.tagged == TypeCTag }
