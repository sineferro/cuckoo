// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"time"

	"github.com/sineferro/cuckoo/internal/infiniband"
)

// credits are how an InfiniBand port keeps to what its switch has room for. Both sides count all bytes since some moment, and not
// what is new, so that nothing is off for good when a word is lost.
type credits struct {
	Sent, May uint64 // the second only with a limit
	Limited   bool

	told  bool   // the switch knows Sent of this link, so that a credit is an answer to it
	held  bool   // a packet waits, and all that comes behind it
	again uint64 // time to ask, while one does
	until uint64 // and to go on without credits
}

// free ends the limit, until there is a credit again.
func (c *credits) free() { c.Limited, c.held = false, false }

func (c *credits) take(total uint64) {
	if c.told {
		c.Limited, c.May, c.held = total != infiniband.NoLimit, total, false
	}
}

const (
	askEvery  = uint64(10 * time.Millisecond)
	noCredits = uint64(3 * time.Second) // after which the switch is taken for one that gives none
)

// fits tells if a packet that is not for a manager, with its bytes from the base header on, may be sent now. If not, whoever has
// it keeps it, and is asked again once there are more credits. What does not leave the port needs none.
func (n *NIC) fits(r *path, size int) bool {
	l, c := &n.port.Link, &n.port.Link.Credits
	if !c.Limited || l.State != linkActive || l.ownsLID(r.To) {
		return true
	}
	if c.held {
		return false
	}
	//nolint:gosec // it is less than 0 after a credit that is lower than the last
	if left := int64(c.May - c.Sent); left >= int64(infiniband.Size(r.Global != nil, size)) {
		return true
	}
	now := n.timer()
	c.held, c.again, c.until = true, now+askEvery, now+noCredits
	n.alert(c.again)
	return false
}

// tellSent says how much has left the port, for which the switch gives a credit. What a fault keeps on its way has not left.
func (n *NIC) tellSent() {
	c := &n.port.Link.Credits
	total := c.Sent
	for _, frame := range n.port.Late {
		total -= infiniband.Counted(frame.Frame)
	}
	c.told = true
	n.cable().Signal(infiniband.Total(infiniband.Waits, total, n.GUID))
}

// askAgain asks for credits while something waits for them, as one may have been lost.
func (n *NIC) askAgain() {
	c, now := &n.port.Link.Credits, n.timer()
	switch {
	case !c.held || n.functions[0].quiet:
		return
	case now >= c.until:
		c.free()
		n.Log.Warn("the switch does not say how much may be sent, so the card goes on without a limit until it does, and " +
			"packets may be lost")
		return
	case now >= c.again:
		c.again = now + askEvery
		n.tellSent()
	}
	n.alert(min(c.again, c.until))
}
