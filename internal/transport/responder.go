// SPDX-License-Identifier: Apache-2.0

package transport

// Handle takes a packet that has come for a connection. What it has to say to that waits for Respond and Transmit.
func (c *Connection) Handle(h Host, p *Header, payload []byte) {
	switch {
	case c.Dead:
	case p.Opcode >= answerFirst && p.Opcode <= atomicAnswer:
		c.answered(h, p, payload)
	case p.Opcode <= sendOnlyInvalidate:
		c.asked(h, p, payload)
	}
}

func (c *Connection) refuse(syndrome byte, s Status) {
	c.NakSent, c.OwesNak = true, syndrome
	if syndrome&syndromeKind == nak && syndrome != nakSequence {
		c.Dead, c.Reason = true, s
	}
}

func (c *Connection) asked(h Host, p *Header, payload []byte) {
	switch d := after(p.PSN, c.Expected); {
	case d > 0:
		if !c.NakSent {
			h.Count(SawGap)
			c.refuse(nakSequence, Fine)
		}
		return
	case d < 0:
		h.Count(SawAgain)
		c.repeated(h, p)
		return
	}
	c.NakSent = false
	switch p.Opcode {
	case readRequest, compareSwap, fetchAdd:
		c.wanted(h, p)
	default:
		c.given(h, p, payload)
	}
}

// repeated answers a request that was done before: its answer has been lost.
func (c *Connection) repeated(h Host, p *Header) {
	switch p.Opcode {
	case readRequest:
		c.rewind(p.PSN)
		if syndrome, _ := c.forbids(h, p); syndrome == 0 {
			c.owe(answer{First: p.PSN, Packets: c.packets(p.Size), Key: p.Key, Size: p.Size, Address: p.Address})
		}
	case compareSwap, fetchAdd:
		c.rewind(p.PSN)
		for _, a := range c.Atomics {
			if a.First == p.PSN {
				c.owe(a)
			}
		}
	default:
		c.OwesAck = true
	}
}

// rewind forgets the answers from a number on. The other side has gone back to there, and will ask for what comes after as well.
func (c *Connection) rewind(psn uint32) {
	for i, a := range c.Answers {
		if after(a.First+a.Packets-1, psn) >= 0 {
			c.Answers = c.Answers[:i]
			return
		}
	}
}

func (c *Connection) owe(a answer) bool {
	if len(c.Answers) >= maxAnswers {
		return false
	}
	c.Answers = append(c.Answers, a)
	return true
}

func (c *Connection) advance(packets uint32) {
	c.Expected = (c.Expected + packets) & pairMask
}

// forbids tells why a READ or an atomic is not to be done, if it is not: what the other side hears, and what this one.
func (c *Connection) forbids(h Host, p *Header) (syndrome byte, reason Status) {
	right, size := MaySwap, uint32(atomicData)
	if p.Opcode == readRequest {
		right, size = MayRead, p.Size
	}
	switch {
	case !c.Rights[right] || right == MaySwap && p.Address%atomicData != 0 || size > MaxMessage:
		return nakInvalid, RemoteInvalid
	case size > 0 && !h.Remote(right, p.Key, p.Address, size):
		return nakAccess, RemoteAccess
	}
	return 0, Fine
}

// wanted is a READ or an atomic.
func (c *Connection) wanted(h Host, p *Header) {
	if c.Mode != modeNone {
		c.refuse(nakInvalid, RemoteInvalid)
		return
	}
	if syndrome, reason := c.forbids(h, p); syndrome != 0 {
		c.refuse(syndrome, reason)
		return
	}
	if len(c.Answers) >= maxAnswers {
		return // as if it was lost
	}
	a := answer{First: p.PSN, Packets: 1, Atomic: p.Opcode != readRequest}
	if a.Atomic {
		h.Count(SawAtomic)
		fits := false
		if a.Before, fits = h.Swap(p.Key, p.Address, p.swapped); !fits {
			c.refuse(nakAccess, RemoteAccess)
			return
		}
		if len(c.Atomics) >= maxAnswers {
			c.Atomics = append(c.Atomics[:0], c.Atomics[1:]...)
		}
		c.Atomics = append(c.Atomics, a)
	} else {
		h.Count(SawRead)
		a.Packets, a.Key, a.Size, a.Address = c.packets(p.Size), p.Key, p.Size, p.Address
	}
	c.owe(a)
	c.advance(a.Packets)
	c.Count++
}

// swapped is what an atomic makes of a value.
func (h *Header) swapped(before uint64) uint64 {
	switch {
	case h.Opcode == fetchAdd:
		return before + h.Swap
	case before == h.Compare:
		return h.Swap
	}
	return before
}

// given is a packet of a SEND or a WRITE.
func (c *Connection) given(h Host, p *Header, payload []byte) {
	x := shapes[p.Opcode]
	size := uint32(len(payload))
	fits := size == c.MTU
	if x.last {
		fits = size <= c.MTU && (x.first || size > 0)
	}
	if x.first != (c.Mode == modeNone) || !x.first && c.Mode != x.mode || !fits {
		c.refuse(nakInvalid, RemoteInvalid)
		return
	}
	if x.mode == modeWrite && x.first {
		switch {
		case !c.Rights[MayWrite] || p.Size > MaxMessage:
			c.refuse(nakInvalid, RemoteInvalid)
			return
		case p.Size > 0 && !h.Remote(MayWrite, p.Key, p.Address, p.Size):
			c.refuse(nakAccess, RemoteAccess)
			return
		}
		c.Address, c.Key, c.Left = p.Address, p.Key, p.Size
	}
	if x.mode == modeWrite && (size > c.Left || x.last && size != c.Left) {
		c.refuse(nakInvalid, RemoteInvalid)
		return
	}
	if c.Into == nil && (x.mode == modeSend && x.first || x.immediate && x.mode == modeWrite) {
		r, there := h.Take()
		if !there {
			c.refuse(notReady|c.WaitCode&0x1f, Fine)
			return
		}
		if r.Status != Fine {
			h.Received(&r, Arrival{Status: r.Status})
			c.refuse(nakFailed, Fine)
			return
		}
		c.Into, c.Filled = &r, 0
	}
	if x.mode == modeWrite {
		if size > 0 && !h.Store(c.Key, c.Address, payload) {
			c.refuse(nakAccess, RemoteAccess)
			return
		}
		c.Address, c.Left, c.Total = c.Address+uint64(size), c.Left-size, c.Total+size
	} else {
		s := LocalLength
		if c.Filled+size <= c.Into.Size {
			s = h.Fill(c.Into, c.Filled, payload)
		}
		if s != Fine {
			h.Received(c.Into, Arrival{Status: s})
			c.Into = nil
			if s == LocalLength {
				c.refuse(nakInvalid, Fine)
			} else {
				c.refuse(nakFailed, Fine)
			}
			return
		}
		c.Filled += size
	}
	if x.operation == SendInvalidate && x.last && !h.Invalidate(p.Immediate) {
		h.Received(c.Into, Arrival{Status: RemoteAccess})
		c.Into = nil
		c.refuse(nakAccess, RemoteAccess)
		return
	}
	c.Mode = x.mode
	c.advance(1)
	// Some never ask for an acknowledgement, and wait for one all the same.
	c.OwesAck = c.OwesAck || p.WantsAck || x.last || p.PSN%ackEvery == 0
	if !x.last {
		return
	}
	a := Arrival{Operation: x.operation, Size: c.Filled, Immediate: p.Immediate, Solicited: p.Solicited}
	if x.mode == modeWrite {
		h.Count(SawWrite)
		a.Size = c.Total
	}
	if c.Into != nil {
		h.Received(c.Into, a)
	}
	c.Mode, c.Into, c.Total = modeNone, nil, 0
	c.Count++
}

type shape struct {
	mode                   byte
	first, last, immediate bool
	operation              Operation
}

// shapes are those of the opcodes that given takes.
var shapes = [...]shape{
	sendFirst: {modeSend, true, false, false, Send}, sendMiddle: {modeSend, false, false, false, Send},
	sendLast: {modeSend, false, true, false, Send}, sendLastImmediate: {modeSend, false, true, true, SendImmediate},
	sendOnly: {modeSend, true, true, false, Send}, sendOnlyImmediate: {modeSend, true, true, true, SendImmediate},
	sendLastInvalidate: {modeSend, false, true, false, SendInvalidate},
	sendOnlyInvalidate: {modeSend, true, true, false, SendInvalidate},
	writeFirst:         {modeWrite, true, false, false, Write}, writeMiddle: {modeWrite, false, false, false, Write},
	writeLast: {modeWrite, false, true, false, Write}, writeLastImmediate: {modeWrite, false, true, true, WriteImmediate},
	writeOnly: {modeWrite, true, true, false, Write}, writeOnlyImmediate: {modeWrite, true, true, true, WriteImmediate},
}

// Respond sends what is owed to the other side, up to so many packets, and tells if there is more. One that is dead owes still
// what came before the end.
func (c *Connection) Respond(h Host, most int) bool {
	p := Header{Opcode: acknowledge, Pair: c.Remote, Count: c.Count}
	for ; len(c.Answers) > 0; most-- {
		if most <= 0 || h.Busy() {
			return true
		}
		a := &c.Answers[0]
		there, held := c.answer(h, a)
		if held {
			return true
		}
		if !there {
			c.refuse(nakAccess, RemoteAccess)
			p.PSN, p.Syndrome = a.First+a.Sent, nakAccess
			c.Answers, c.OwesNak, c.OwesAck = nil, 0, false
			h.Emit(p.Append(h.Buffer(), 0))
			return false
		}
		if a.Sent++; a.Sent >= a.Packets {
			c.Answers = append(c.Answers[:0], c.Answers[1:]...)
		}
	}
	switch {
	case c.OwesNak != 0:
		p.PSN, p.Syndrome = c.Expected, c.OwesNak
	case c.OwesAck:
		p.PSN, p.Syndrome = c.Expected-1, acked
	default:
		return false
	}
	b := p.Append(h.Buffer(), 0)
	if !h.Fits(len(b)) {
		return true
	}
	c.OwesNak, c.OwesAck = 0, false
	h.Emit(b)
	return false
}

// answer sends the next packet of one, unless the data is no longer there or the link does not take it yet.
func (c *Connection) answer(h Host, a *answer) (there, held bool) {
	p := Header{Pair: c.Remote, PSN: a.First + a.Sent, Syndrome: acked, Count: c.Count}
	if a.Atomic {
		p.Opcode, p.Swap = atomicAnswer, a.Before
		b := p.Append(h.Buffer(), 0)
		if !h.Fits(len(b)) {
			return true, true
		}
		h.Emit(b)
		return true, false
	}
	first, last := a.Sent == 0, a.Sent+1 == a.Packets
	switch {
	case first && last:
		p.Opcode = answerOnly
	case first:
		p.Opcode = answerFirst
	case last:
		p.Opcode = answerLast
	default:
		p.Opcode = answerMiddle
	}
	size := min(c.MTU, a.Size-a.Sent*c.MTU)
	b := p.Append(h.Buffer(), int(size))
	start := len(b)
	b = b[:start+int(size+3)&^3]
	if !h.Fits(len(b)) {
		return true, true
	}
	clear(b[start+int(size):])
	if size > 0 && !h.Load(a.Key, a.Address+uint64(a.Sent)*uint64(c.MTU), b[start:][:size]) {
		return false, false
	}
	h.Emit(b)
	return true, false
}
