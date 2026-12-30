// SPDX-License-Identifier: Apache-2.0

package hca

import "time"

// Where things are in the initialization segment. Its words are big-endian.
const (
	firmwareRevision = 0x0
	commandRevision  = 0x4
	queueHigh        = 0x10
	queueLow         = 0x14 // its low bits tell the queue's shape
	commandBell      = 0x18
	initializing     = 0x1fc
	healthFirmware   = 0x230
	healthHardware   = 0x234
	healthSeverity   = 0x238
	healthSyndrome   = 0x23c
	timerHigh        = 0x1000
	timerLow         = 0x1004
	healthCounter    = 0x1010
)

const (
	logCommands, logCommandSize = 5, 6

	canRestart = 1 << 30

	interfaceShift    = 8
	interfaceMask     = 7
	interfaceDisabled = 1
	interfaceRestart  = 7
)

// segment is what a function's initialization segment depends on.
type segment struct {
	Boot      Boot
	High, Low uint32
	Queue     bool // the driver has given one
	Interface uint32
}

// health is that of the firmware, which all functions see.
type health struct {
	Failed bool
	Frozen uint32 // the counter, since it failed
}

// timer is the adapter's own time in nanoseconds. It goes on where it was after loading.
func (n *NIC) timer() uint64 { return n.base + uint64(n.Clock.Now().Sub(n.made)) }

// beat is called with the front locked.
func (n *NIC) beat() uint32 {
	if n.health.Failed {
		return n.health.Frozen
	}
	return uint32(n.timer() / uint64(100*time.Millisecond))
}

// word is called with the front locked, as are setWord and doorbell.
func (f *Function) word(at uint64) uint32 {
	const revision = 5
	s, n, v := &f.segment, f.nic, f.segment.Boot.Firmware
	switch at {
	case firmwareRevision:
		return uint32(v.Minor)<<16 | uint32(v.Major)
	case commandRevision:
		return revision<<16 | uint32(v.Sub)
	case queueHigh:
		return s.High
	case queueLow:
		return s.Low&^0xfff | s.Interface<<interfaceShift | logCommands<<4 | logCommandSize
	case initializing:
		if f.physical() {
			return canRestart
		}
	case healthFirmware:
		return uint32(v.Major)<<24 | uint32(v.Minor)<<16 | uint32(v.Sub)
	case healthHardware:
		return uint32(n.Hardware)
	case healthSeverity:
		const wantsReset, critical = 1 << 31, (1<<3 | 2) << 24
		if n.health.Failed {
			return wantsReset | critical
		}
	case healthSyndrome:
		const internalError = 1 << 16
		if n.health.Failed {
			return internalError
		}
	case timerHigh:
		return uint32(n.timer() >> 32)
	case timerLow:
		return uint32(n.timer())
	case healthCounter:
		return n.beat()
	}
	return 0
}

// Read implements [HCA]: the segment's words, and 0 elsewhere.
func (f *Function) Read(offset uint64, p []byte) {
	f.nic.front.Lock()
	defer f.nic.front.Unlock()
	for len(p) > 0 {
		word := be.AppendUint32(nil, f.word(offset&^3))
		n := copy(p, word[offset&3:])
		p, offset = p[n:], offset+uint64(n)
	}
}

// Write implements [HCA]: the segment, and the doorbells in the pages behind it.
func (f *Function) Write(offset uint64, p []byte) {
	f.nic.front.Lock()
	defer f.nic.front.Unlock()
	for ; offset&3 == 0 && len(p) >= 4; p, offset = p[4:], offset+4 {
		if v := be.Uint32(p); offset >= firstUserPage {
			f.doorbell(offset, v)
		} else {
			f.setWord(offset, v)
		}
	}
}

func (f *Function) setWord(at uint64, v uint32) {
	s := &f.segment
	switch at {
	case queueHigh:
		s.High = v
	case queueLow:
		s.Low, s.Interface, s.Queue = v&^0xfff, v>>interfaceShift&interfaceMask, true
		if s.Interface == interfaceRestart {
			f.note(bell{kind: bellRestart}, true)
		}
	case commandBell:
		if s.Queue {
			f.note(bell{kind: bellCommands, value: v}, true)
		}
	}
}

// half is the first word of a doorbell that has two, which come one after the other.
type half struct {
	At    uint64
	Value uint32
}

func (f *Function) doorbell(at uint64, v uint32) {
	const arm, eventsArmed, events, send = 0x20, 0x40, 0x48, 0x800
	const solicited = 1 << 24
	first := f.half
	f.half = half{at, v}
	second := first.At+4 == at
	switch in := at & bellPage; {
	case in == eventsArmed:
		f.note(bell{bellConsumed, v >> 24, v&indexMask | armed}, true)
	case in == events:
		f.note(bell{bellConsumed, v >> 24, v & indexMask}, true)
	case in == arm+4 && second:
		value := first.Value & indexMask
		if first.Value&solicited != 0 {
			value |= armed
		}
		f.note(bell{bellArm, v & indexMask, value}, true)
	case in >= send && in&0xff == 4 && second: // what follows is a copy of the request, for a card that would take it from there
		f.note(bell{kind: bellSend, number: v >> 8}, true)
	}
}
