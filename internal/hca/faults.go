// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"errors"
	"time"
)

// faults are those that are not of the port.
type faults struct {
	LoseCommands, FailSends int // how many of the next
}

// BreakPort has the link go down whatever is at the other end, or lets it come back.
func (n *NIC) BreakPort(broken bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.port.Broken = broken; broken && n.port.InfiniBand {
		n.port.Link.fall()
	}
	n.tell()
}

// AddErrors counts errors on the wire that nobody made.
func (n *NIC) AddErrors(count int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.port.Errors += uint64(max(count, 0))
}

// LoseCommands has the next commands never end.
func (n *NIC) LoseCommands(count int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.faults.LoseCommands = max(count, 0)
}

// FailSends has the next requests to send end in an error.
func (n *NIC) FailSends(count int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.faults.FailSends = max(count, 0)
}

// takeSendFault tells if the next request is one of those, and uses one up if it is.
func (n *NIC) takeSendFault() bool {
	if n.faults.FailSends == 0 {
		return false
	}
	n.faults.FailSends--
	return true
}

// late is a frame that is on its way for longer than others.
type late struct {
	Frame []byte
	Due   uint64
}

// put gives a frame to the cable. What becomes of it there the card does not know.
func (n *NIC) put(frame []byte) {
	p := &n.port
	switch {
	case p.takeLoss():
	case p.Delay == 0 && len(p.Late) == 0:
		n.cable().Send(frame)
	case p.LateBytes+len(frame) <= maxLateBytes:
		p.LateBytes += len(frame)
		p.Late = append(p.Late, late{bytes.Clone(frame), n.timer() + p.Delay})
		n.alert(p.Late[0].Due)
	}
}

// release lets go the frames that have been on their way for long enough. None overtakes another.
func (n *NIC) release() {
	const soon = 100_000
	p, now := &n.port, n.timer()
	if len(p.Late) == 0 || n.functions[0].quiet {
		return
	}
	for len(p.Late) > 0 && p.Late[0].Due <= now && !n.cable().Busy() {
		n.cable().Send(p.Late[0].Frame)
		p.LateBytes -= len(p.Late[0].Frame)
		p.Late = p.Late[1:]
	}
	if len(p.Late) > 0 {
		n.alert(max(p.Late[0].Due, now+soon))
	}
}

const (
	maxDelay     = time.Second
	maxLateBytes = 32 << 20 // on their way
)

// errDelay is of a time that no frame can be late by.
var errDelay = errors.New("a delay is of 0s to 1s")

// DelayFrames has the frames that leave arrive later than they would, by up to a second.
func (n *NIC) DelayFrames(by time.Duration) error {
	if by < 0 || by > maxDelay {
		return errDelay
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.port.Delay = uint64(by)
	return nil
}

// takeLoss tells if a frame that leaves is to be lost, and uses up one of those that are, or of those that go before them.
func (p *port) takeLoss() bool {
	switch {
	case p.LoseFrames == 0:
		return false
	case p.LoseAfter > 0:
		p.LoseAfter--
		return false
	}
	p.LoseFrames--
	return true
}

// LoseFrames has some frames that leave never arrive, after a number that do.
func (n *NIC) LoseFrames(after, count int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.port.LoseAfter, n.port.LoseFrames = max(after, 0), max(count, 0)
}

// Hang has the firmware stop, until a driver or a power cycle starts it again.
func (n *NIC) Hang() {
	n.front.Lock()
	defer n.front.Unlock()
	n.health = health{Failed: true, Frozen: n.beat()}
}

// Faults are those that are in force. Of a number it is what is left.
type Faults struct {
	Broken                  bool // the port's link
	LoseAfter, LoseFrames   int  // the first counts only with the second
	Delay                   time.Duration
	FailSends, LoseCommands int
	Hung                    bool
}

// Faults tells them.
func (n *NIC) Faults() Faults {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.front.Lock()
	defer n.front.Unlock()
	return Faults{
		Broken: n.port.Broken, LoseAfter: n.port.LoseAfter, LoseFrames: n.port.LoseFrames, Delay: time.Duration(n.port.Delay),
		FailSends: n.faults.FailSends, LoseCommands: n.faults.LoseCommands, Hung: n.health.Failed,
	}
}

// Recable has somebody put another cable in, while the adapter uses none. So nothing uses the one before any more.
func (n *NIC) Recable(plug func()) {
	n.mu.Lock()
	plug()
	n.mu.Unlock()
	n.wake()
}

// GiveCable hands over to another adapter what somebody has broken at the cable, for when that has the cable from now on.
func (n *NIC) GiveCable(to *NIC) {
	n.mu.Lock()
	p := &n.port
	broken, after, lost, delay := p.Broken, p.LoseAfter, p.LoseFrames, p.Delay
	p.Broken, p.LoseAfter, p.LoseFrames, p.Delay, p.Late, p.LateBytes = false, 0, 0, 0, nil, 0
	n.mu.Unlock()
	to.mu.Lock()
	to.port.Broken, to.port.LoseAfter, to.port.LoseFrames, to.port.Delay = broken, after, lost, delay
	to.mu.Unlock()
	n.wake()
	to.wake()
}
