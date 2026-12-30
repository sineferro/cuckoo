// SPDX-License-Identifier: Apache-2.0

package rshim

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/sineferro/cuckoo/internal/tmfifo"
)

// Where the registers of a BlueField-3 are. All have 8 bytes but those of the part number.
const (
	fabric       = 0x110 // how many cores there are, which a driver takes for a sign of life
	resetControl = 0x500
	bootControl  = 0x528
	logIndex     = 0x600
	logData      = 0x610
	uptime       = 0x630
	uptimeSince  = 0x638
	scratch1     = 0xc40 // who has the function
	scratch2     = 0xc48 // the card's mode, among others
	scratch3     = 0xc50
	scratch6     = 0xc68 // a reset of the card that is agreed upon
	semaphore    = 0xf10 // of the log
	bootCount    = 0x1000
	bootData     = 0x2000
	toComputer   = 0x4000
	toServer     = 0x5000
	toComputerIs = 0x6000 // how many words wait there
	toServerIs   = 0x6100
	partNumberAt = 0x409bdc
)

const (
	resetKey = 0xca710001 // the low half of what is written to resetControl

	bootStream = 0 // the values of bootControl
	bootDisk   = 1

	modeShift = 4 // in scratch2
	modeMask  = 3 << modeShift
	modeDPU   = 1 << modeShift
	modeNIC   = 2 << modeShift

	cores       = 0x101
	ticksPerSec = 200_000_000
)

// The sizes of the FIFOs, in words.
const (
	bootWords = 512
	fifoWords = 256
	logWords  = 128
)

const partNumberSize = 16

// registers are those that hold something, and what waits in the boot FIFO.
type registers struct {
	Boot     uint64
	Scratch  [4]uint64 // 1, 2, 3 and 6
	LogTaken bool
	LogIndex int
	Lines    [logWords]uint64
	Said     []uint64 // for the log, once the driver has let go of it
	Fifo     []uint64 // of the boot, while nobody reads it
	Spills   bool     // what comes into that is dropped, as it is the rest of a stream that was refused
}

func (r *registers) fit() bool {
	return r.LogIndex >= 0 && r.LogIndex < logWords && len(r.Said) < logWords && len(r.Fifo) <= bootWords
}

// scratch is the register of a place that does no more than to hold what is written.
func (r *registers) scratch(at uint64) *uint64 {
	switch at {
	case scratch1:
		return &r.Scratch[0]
	case scratch2:
		return &r.Scratch[1]
	case scratch3:
		return &r.Scratch[2]
	case scratch6:
		return &r.Scratch[3]
	}
	return nil
}

var le = binary.LittleEndian

// whole tells of an access that the registers take: of 8 bytes, or of either half of them.
func whole(at uint64, size int) bool { return (size == 4 || size == 8) && at%uint64(size) == 0 }

// moves tells of a place where each access is a word that goes in or out, which half of one cannot be.
func moves(at uint64) bool {
	return at == bootData || at == toComputer || at == toServer || at == logData
}

// readRegister gives what an access reads, which is nothing where there is no register.
func (d *Device) readRegister(at uint64, p []byte, partNumber string, direct bool) {
	word := at &^ 7
	if !whole(at, len(p)) || moves(word) && len(p) != 8 {
		d.Log.Debug("a read of the rshim that is not taken", "at", at, "size", len(p))
		return
	}
	if at >= partNumberAt && at < partNumberAt+partNumberSize && len(p) == 4 {
		var name [partNumberSize]byte
		copy(name[:], partNumber)
		le.PutUint32(p, binary.BigEndian.Uint32(name[at-partNumberAt:]))
		return
	}
	var b [8]byte
	le.PutUint64(b[:], d.register(word, direct))
	copy(p, b[at-word:])
}

func (d *Device) register(at uint64, direct bool) (v uint64) {
	switch at {
	case fabric:
		return cores
	case bootControl:
		return d.Boot
	case uptime:
		return uint64(d.Clock.Now().Sub(d.started) / (1e9 / ticksPerSec))
	case logIndex:
		return uint64(d.LogIndex)
	case logData:
		v = d.Lines[d.LogIndex]
		d.LogIndex = (d.LogIndex + 1) % logWords
	case semaphore: // whoever reads 0 has it
		if d.LogTaken {
			return 1
		}
		d.LogTaken = true
	case bootCount:
		return uint64(len(d.Fifo))
	case bootData:
		if len(d.Fifo) > 0 {
			v = d.Fifo[0]
			d.Fifo = d.Fifo[1:]
		}
	case toServer:
		if len(d.out) > 0 {
			v = le.Uint64(d.out)
			d.out = d.out[tmfifo.Word:]
		}
	case toServerIs:
		return uint64(min(len(d.out)/tmfifo.Word, fifoWords))
	case scratch2:
		if direct {
			return d.Scratch[1]&^modeMask | modeNIC
		}
		return d.Scratch[1]&^modeMask | modeDPU
	case resetControl, uptimeSince, toComputerIs: // the computer takes each word as it comes
	default:
		if held := d.scratch(at); held != nil {
			return *held
		}
		d.Log.Debug("a read of the rshim where there is nothing", "at", at)
	}
	return v
}

// writeRegister takes what an access writes.
func (d *Device) writeRegister(at uint64, p []byte) {
	word := at &^ 7
	if !whole(at, len(p)) || moves(word) && len(p) != 8 {
		d.Log.Debug("a write to the rshim that is not taken", "at", at, "size", len(p))
		return
	}
	var b [8]byte
	if held := d.scratch(word); held != nil {
		le.PutUint64(b[:], *held)
		copy(b[at-word:], p)
		*held = le.Uint64(b[:])
		return
	}
	copy(b[at-word:], p)
	v := le.Uint64(b[:])
	switch at {
	case resetControl:
		if uint32(v) == resetKey {
			d.resetComputer()
		}
	case bootControl:
		if d.Boot = v & 3; d.Boot != bootStream {
			d.driverHasClosed()
		}
	case bootData:
		d.pushedWord(b)
	case toComputer:
		d.received(b)
	case logIndex:
		d.LogIndex = int(v % logWords)
	case logData:
		d.Lines[d.LogIndex] = v
		d.LogIndex = (d.LogIndex + 1) % logWords
	case semaphore:
		if v != 0 {
			d.LogTaken = true
		} else {
			d.freeLog()
		}
	default:
		d.Log.Debug("a write to the rshim where there is nothing", "at", at)
	}
}

// The levels of the log that the driver shows.
const (
	info    = 0
	warning = 1
	failure = 2
)

// maxSaid is the longest text of a message, in bytes: it has a word before it, and one of the log stays free.
const maxSaid = 8 * (logWords - 2)

// Report has the computer put a line into the log, whose first word may be a level. Without text there is no message, which the
// driver would take for a failure.
func (d *Device) Report(line []byte) {
	level := uint64(info)
	for name, is := range map[string]uint64{"INFO ": info, "WARN ": warning, "ERR ": failure} {
		if text, has := bytes.CutPrefix(line, []byte(name)); has {
			level, line = is, text
			break
		}
	}
	if len(line) == 0 {
		return
	}
	text := bytes.Clone(line[:min(len(line), maxSaid)])
	for i, c := range text {
		if c < ' ' || c > '~' {
			text[i] = '?'
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.put(message(level, text))
}

// say puts a message of the card's own into the log.
func (d *Device) say(level uint64, format string, a ...any) {
	d.put(message(level, fmt.Appendf(nil, format, a...)))
}

// message is one of the log, in the name of no part of the firmware.
func message(level uint64, text []byte) []uint64 {
	text = append(text, make([]byte, -len(text)&7)...)
	const message = 4
	words := []uint64{message<<56 | uint64(len(text)/8)<<48 | level}
	for ; len(text) > 0; text = text[8:] {
		words = append(words, le.Uint64(text))
	}
	return words
}

// put adds messages to the log, all of them or none.
func (d *Device) put(words []uint64) {
	if d.LogTaken {
		if len(d.Said)+len(words) >= logWords {
			d.Said = nil // as the log itself starts anew
		}
		d.Said = append(d.Said, words...)
		return
	}
	d.log(words)
}

// freeLog takes the semaphore from whoever has it, and what was said meanwhile is in the log.
func (d *Device) freeLog() {
	said := d.Said
	d.LogTaken, d.Said = false, nil
	d.log(said)
}

// log starts anew where there is no room.
func (d *Device) log(words []uint64) {
	if d.LogIndex+len(words) >= logWords {
		d.LogIndex = 0
	}
	d.LogIndex += copy(d.Lines[d.LogIndex:], words)
}
