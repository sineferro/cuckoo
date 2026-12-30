// SPDX-License-Identifier: Apache-2.0

// Package gateway is the way from the vendor's capability in the configuration space to the card's inside: a window of one word
// into a few address spaces, and in one of them the mailbox of the firmware's commands.
package gateway

import "encoding/binary"

// Commands runs what comes through the mailbox. It gives 0, or what is wrong with the command.
type Commands interface {
	Execute(opcode uint16, mailbox []byte) byte
}

// The address spaces.
const (
	spaceMailboxExtended = 1
	spaceRegisters       = 2
	spaceMailbox         = 3
	spaceSemaphores      = 0xa
)

// Registers of the capability, from its start.
const (
	control   = 4
	counter   = 8
	semaphore = 0xc
	address   = 0x10
	data      = 0x14

	// Size is that of the capability.
	Size = 0x18
)

// In the space of the mailbox.
const (
	commandAt  = 0
	sizeAt     = 0x1000
	mailboxAt  = 0x100000
	mailboxLen = 0x340

	busy = 1
)

// hardwareAt is where the chip tells what it is, among the registers.
const hardwareAt = 0xf0014

const semaphores = 64

var (
	le = binary.LittleEndian
	be = binary.BigEndian
)

// State is what a gateway holds between two accesses.
type State struct {
	Space, Counter, Semaphore, Address, Data, Command uint32

	Mailbox    [mailboxLen]byte
	Semaphores [semaphores]uint32
}

// Gateway is the gateway of a card.
type Gateway struct {
	State
	Hardware uint32
	Commands Commands
}

// readWord gives a word of the capability.
func (g *Gateway) readWord(offset int) uint32 {
	switch offset {
	case control:
		const supported = 1 << 29
		if g.spaceKnown() {
			return g.Space | supported
		}
		return g.Space
	case counter:
		g.Counter++ // each reader gets a number of its own, to take the semaphore with
		return g.Counter
	case semaphore:
		return g.Semaphore
	case address:
		return g.Address
	case data:
		return g.Data
	}
	return 0
}

// writeWord writes a word of the capability.
func (g *Gateway) writeWord(offset int, v uint32) {
	switch offset {
	case control:
		g.Space = v & 0xffff
	case semaphore:
		take(&g.Semaphore, v)
	case data:
		g.Data = v
	case address:
		// The flag tells the direction, and turns once the word has moved.
		const flag, mask = 1 << 31, 1<<30 - 1
		if v&flag != 0 {
			g.write(v&mask, g.Data)
		} else {
			g.Data = g.read(v & mask)
		}
		g.Address = v&mask | ^v&flag
	}
}

func take(s *uint32, v uint32) {
	if v == 0 || *s == 0 {
		*s = v
	}
}

func (g *Gateway) spaceKnown() bool {
	switch g.Space {
	case spaceMailboxExtended, spaceRegisters, spaceMailbox, spaceSemaphores:
		return true
	}
	return false
}

func (g *Gateway) read(at uint32) uint32 {
	switch g.Space {
	case spaceRegisters:
		if at == hardwareAt {
			return g.Hardware
		}
	case spaceMailbox, spaceMailboxExtended:
		switch {
		case at == commandAt:
			return g.Command
		case at == sizeAt:
			return mailboxLen
		case at >= mailboxAt && at-mailboxAt <= mailboxLen-4:
			return be.Uint32(g.Mailbox[at-mailboxAt:])
		}
	case spaceSemaphores:
		if at/4 < semaphores {
			return g.Semaphores[at/4]
		}
	}
	return 0
}

func (g *Gateway) write(at, v uint32) {
	switch g.Space {
	case spaceMailbox, spaceMailboxExtended:
		switch {
		case at == commandAt:
			const status = 0xff00
			if g.Command = v; v&busy != 0 {
				g.Command = v&^(busy|status) | uint32(g.Commands.Execute(uint16(v>>16), g.Mailbox[:]))<<8
			}
		case at >= mailboxAt && at-mailboxAt <= mailboxLen-4:
			be.PutUint32(g.Mailbox[at-mailboxAt:], v)
		}
	case spaceSemaphores:
		if at/4 < semaphores {
			take(&g.Semaphores[at/4], v)
		}
	}
}

// Read is a read of the configuration space, which may be of less than a word.
func (g *Gateway) Read(offset int, p []byte) {
	for len(p) > 0 {
		word := le.AppendUint32(nil, g.readWord(offset&^3))
		n := copy(p, word[offset&3:])
		p, offset = p[n:], offset+n
	}
}

// Write writes whole words, and ignores less.
func (g *Gateway) Write(offset int, p []byte) {
	for ; offset&3 == 0 && len(p) >= 4; p, offset = p[4:], offset+4 {
		g.writeWord(offset, le.Uint32(p))
	}
}
