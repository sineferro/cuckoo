// SPDX-License-Identifier: Apache-2.0

// Package infiniband is what goes around a packet between a port and its switch, which are joined by UDP: the local header, the
// global one where there is an address, and the commands of the link. Each packet is a datagram.
package infiniband

import "encoding/binary"

var be = binary.BigEndian

// Version is that of the format, in the low four bits of a datagram's third byte. What an older reader would take for something
// else needs the next one, and testdata/datagrams.txt, which the switch's side has too, needs what is new.
const Version = 0

// Permissive is the LID of whoever is at the other end of the link, and Multicast the first one of a group.
const (
	Permissive = 0xffff
	Multicast  = 0xc000
)

// IsGroup tells if a LID is a group's.
func IsGroup(lid uint16) bool { return lid >= Multicast && lid != Permissive }

// Command is one of the link.
type Command uint32

// The commands. A port connects, disconnects and says that it waits for credits, and the rest is the switch's.
const (
	Connect Command = 1 + iota
	Connected
	Disconnect
	Disconnected
	Shutdown
	Waits  // with how much the port has sent
	Credit // with how much it may have sent
)

// NoLimit is the total of a Credit that sets none.
const NoLimit = 1<<64 - 1

// Address is a GID.
type Address = [16]byte

// Global is what the global header says, if there is one.
type Global struct {
	From, To    Address
	Class, Hops byte
	Flow        uint32
}

// Route is all that is around a packet. The local header's fields are in this order, which is not that of the specification.
type Route struct {
	To, From uint16
	Level    byte // of service
	Managed  bool // on the lane that is for the management of the subnet
	Global   *Global
}

const (
	localSize  = 8
	globalSize = 40
	baseSize   = 12 // of the header that each packet starts with
	checkSize  = 4  // the invariant CRC's place, where nobody has one
	guidSize   = 8  // the sender's, in the place of the variant CRC
	totalSize  = 8  // of the commands about credits

	// Room is what has to be free before a packet, and Behind after it.
	Room   = localSize + globalSize
	Behind = checkSize + guidSize

	noTransport = 0 // what follows the local header
	withoutGRH  = 2
	withGRH     = 3
)

func (r *Route) local(b []byte, next byte) {
	const managementLane = 15 << 4
	be.PutUint16(b, r.To)
	if b[2] = Version; r.Managed {
		b[2] |= managementLane
	}
	b[3] = r.Level<<4 | next
	be.PutUint16(b[4:], r.From)
}

// Wrap makes a datagram of the packet that starts at Room in b. It needs room for Behind bytes after it.
func (r *Route) Wrap(b []byte, guid uint64) []byte {
	const nextIsBase = 0x1b
	at, next := Room-localSize, byte(withoutGRH)
	if g := r.Global; g != nil {
		at, next = 0, withGRH
		h := b[localSize:]
		be.PutUint32(h, 6<<28|uint32(g.Class)<<20|g.Flow&(1<<20-1))
		be.PutUint16(h[4:], uint16(len(b)-Room+checkSize))
		h[6], h[7] = nextIsBase, g.Hops
		copy(h[8:], g.From[:])
		copy(h[24:], g.To[:])
	}
	r.local(b[at:], next)
	b = append(b, 0, 0, 0, 0)
	be.PutUint16(b[at+6:], uint16((len(b)-at)/4))
	return be.AppendUint64(b, guid)[at:]
}

// Link is a datagram with a command.
func Link(c Command, guid uint64) []byte {
	b := make([]byte, localSize, localSize+checkSize+guidSize)
	(&Route{To: Permissive, From: Permissive}).local(b, noTransport)
	b[7] = (localSize + 4) / 4
	return be.AppendUint64(be.AppendUint32(b, uint32(c)), guid)
}

// Total is a datagram with a command about credits.
func Total(c Command, total, guid uint64) []byte {
	b := Link(c, total)
	b[7] += totalSize / 4
	return be.AppendUint64(b, guid)
}

// Size is what a packet counts of the credits, from its base header on: all but the sender's GUID.
func Size(global bool, packet int) uint64 {
	if global {
		packet += globalSize
	}
	return uint64(localSize + packet + checkSize) //nolint:gosec // it is no less than 0
}

// Counted is what one that Wrap has made counts. One for management counts nothing.
func Counted(b []byte) uint64 {
	const lastManager, pairMask = 1, 1<<24 - 1
	base := localSize
	if b[3]&3 == withGRH {
		base += globalSize
	}
	if be.Uint32(b[base+4:])&pairMask <= lastManager {
		return 0
	}
	return uint64(len(b) - guidSize)
}

// Packet is a datagram that has come: a command, or a packet and what was around it.
type Packet struct {
	Version byte // in another than ours nothing else is told
	Command Command
	Total   uint64 // of one about credits
	Route
	Header  []byte // the global one as it came, or nil
	Payload []byte // from the base header on
}

// Parse takes a datagram apart. It is false for one that is none of a link.
func Parse(b []byte) (p Packet, known bool) {
	size := len(b) - guidSize
	if size < localSize+4 {
		return p, false
	}
	if p.Version = b[2] & 0xf; p.Version != Version || int(be.Uint16(b[6:])&0x7ff)*4 != size {
		return p, false
	}
	p.Route = Route{To: be.Uint16(b), From: be.Uint16(b[4:]), Level: b[3] >> 4, Managed: b[2]>>4 == 15}
	rest := b[localSize:size]
	switch b[3] & 3 {
	case noTransport:
		p.Command, rest = Command(be.Uint32(rest)), rest[4:]
		if p.Command == Waits || p.Command == Credit {
			if len(rest) != totalSize {
				return p, false
			}
			p.Total = be.Uint64(rest)
			return p, true
		}
		return p, len(rest) == 0 && p.Command >= Connect && p.Command <= Shutdown
	case withGRH:
		if len(rest) < globalSize {
			return p, false
		}
		h := rest[:globalSize]
		p.Header, rest = h, rest[globalSize:]
		word := be.Uint32(h)
		p.Global = &Global{
			From: Address(h[8:]), To: Address(h[24:]), Class: byte(word >> 20), Hops: h[7], Flow: word & (1<<20 - 1),
		}
	case withoutGRH:
	default:
		return p, false
	}
	if len(rest) < baseSize+checkSize {
		return p, false
	}
	p.Payload = rest[:len(rest)-checkSize]
	return p, true
}
