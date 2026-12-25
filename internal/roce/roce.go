// SPDX-License-Identifier: Apache-2.0

// Package roce carries packets of InfiniBand's transport in UDP over Ethernet, as RoCE v2 does.
package roce

import (
	"encoding/binary"
	"hash/crc32"
)

// Port is that of UDP that they go to.
const Port = 4791

var be = binary.BigEndian

// Address is one of IP. That of version 4 is in the last four bytes, behind ten zeros and two times ff.
type Address [16]byte

// Four tells if it is of version 4.
func (a *Address) Four() bool {
	return string(a[:12]) == "\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\xff\xff"
}

// Route is all that is around a packet.
type Route struct {
	FromMAC, ToMAC [6]byte
	From, To       Address
	Tagged         bool
	Tag            uint16 // with its priority
	Class, Hops    byte
	Flow           uint32
	SourcePort     uint16
}

const (
	macs      = 12
	tagSize   = 4
	typeSize  = 2
	ipv4Size  = 20
	ipv6Size  = 40
	udpSize   = 8
	checkSize = 4

	// Room is what has to be free before a packet, and Behind after it.
	Room   = macs + tagSize + typeSize + ipv6Size + udpSize
	Behind = checkSize
)

// Wrap makes a frame of the packet that starts at Room in b. It needs room for Behind bytes after it.
func (r *Route) Wrap(b []byte) []byte {
	const typeIPv4, typeIPv6, typeTag, udp, dontFragment = 0x0800, 0x86dd, 0x8100, 17, 0x40
	size := len(b) - Room + udpSize + checkSize
	u := b[Room-udpSize:]
	be.PutUint16(u, r.SourcePort)
	be.PutUint16(u[2:], Port)
	be.PutUint16(u[4:], uint16(size))
	be.PutUint16(u[6:], 0)
	at, kind := Room-udpSize-ipv6Size, uint16(typeIPv6)
	if r.To.Four() {
		at, kind = Room-udpSize-ipv4Size, typeIPv4
		ip := b[at:]
		copy(ip, []byte{0x45, r.Class, 0, 0, 0, 0, dontFragment, 0, r.Hops, udp, 0, 0})
		be.PutUint16(ip[2:], uint16(ipv4Size+size))
		copy(ip[12:], r.From[12:])
		copy(ip[16:], r.To[12:])
		be.PutUint16(ip[10:], ^sum(ip[:ipv4Size]))
	} else {
		ip := b[at:]
		be.PutUint32(ip, 6<<28|uint32(r.Class)<<20|r.Flow&(1<<20-1))
		be.PutUint16(ip[4:], uint16(size))
		ip[6], ip[7] = udp, r.Hops
		copy(ip[8:], r.From[:])
		copy(ip[24:], r.To[:])
	}
	b = binary.LittleEndian.AppendUint32(b, check(b[at:]))
	at -= typeSize
	be.PutUint16(b[at:], kind)
	if r.Tagged {
		at -= tagSize
		be.PutUint16(b[at:], typeTag)
		be.PutUint16(b[at+2:], r.Tag)
	}
	at -= macs
	copy(b[at:], r.ToMAC[:])
	copy(b[at+6:], r.FromMAC[:])
	return b[at:]
}

func sum(b []byte) uint16 {
	var s uint32
	for ; len(b) > 1; b = b[2:] {
		s += uint32(be.Uint16(b))
	}
	for s>>16 != 0 {
		s = s&0xffff + s>>16
	}
	return uint16(s)
}

// Unwrap gives the packet in what starts with a header of IP and ends with it, if its check is right.
func Unwrap(ip []byte) (packet []byte, right bool) {
	at := headers(ip)
	if at == 0 || len(ip) < at+base+checkSize {
		return nil, false
	}
	end := len(ip) - checkSize
	return ip[at:end], binary.LittleEndian.Uint32(ip[end:]) == check(ip[:end])
}

func headers(ip []byte) int {
	switch {
	case len(ip) >= ipv4Size && ip[0] == 0x45:
		return ipv4Size + udpSize
	case len(ip) >= ipv6Size && ip[0]>>4 == 6:
		return ipv6Size + udpSize
	}
	return 0 // options are never there
}

// base is as much of the packet's own first header as has a byte that is not covered.
const base = 12

// check is the invariant CRC, over all from the IP header on. What may change on the way counts as ones, and so do the 8 bytes
// of the header that InfiniBand itself would have before.
func check(ip []byte) uint32 {
	var head [8 + ipv6Size + udpSize + base]byte
	at := headers(ip)
	for i := range 8 {
		head[i] = 0xff
	}
	h := head[8:][:at+base]
	copy(h, ip)
	if at == ipv4Size+udpSize {
		h[1], h[8], h[10], h[11] = 0xff, 0xff, 0xff, 0xff
	} else {
		h[0], h[1], h[2], h[3], h[7] = h[0]|0xf, 0xff, 0xff, 0xff, 0xff
	}
	h[at-2], h[at-1] = 0xff, 0xff
	h[at+4] = 0xff
	return crc32.Update(crc32.ChecksumIEEE(head[:8+len(h)]), crc32.IEEETable, ip[at+base:])
}
