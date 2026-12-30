// SPDX-License-Identifier: Apache-2.0

// Package registers is the management side of the firmware: the registers through which tools ask for a card's identity, change
// its settings and write its flash.
package registers

import (
	"encoding/binary"
	"fmt"
	"log/slog"
	"maps"

	"github.com/sineferro/cuckoo/internal/flash"
	"github.com/sineferro/cuckoo/internal/image"
)

var be = binary.BigEndian

// Identity is what a card tells of itself. Firmware is the one it was made with.
type Identity struct {
	Device, Hardware, Revision uint16
	MAC, GUID                  uint64
	Name, Description          string
	Firmware                   image.Info
	InfiniBand                 bool // by default
	VFs, MaxVFs                int  // VFs is the default, and 0 is SR-IOV switched off
	Computer                   bool // the card has one of its own
	Direct                     bool // by default the server has the port itself, and not that computer
}

// Status is a register's answer.
type Status byte

// The answers in use.
const (
	OK            Status = 0
	Busy          Status = 1
	NoRegister    Status = 4
	BadParameter  Status = 7
	InternalError Status = 0x70
)

// State is what the firmware knows until it starts anew.
type State struct {
	Burn    Burn
	Armed   bool              // the next warm reset starts the firmware anew
	Current map[uint32][]byte // the settings that it runs with, where they differ from the defaults
}

// Registers are those of one card.
type Registers struct {
	State
	id    Identity
	flash *flash.Flash
	log   *slog.Logger
	full  bool // the disk, or what else keeps the flash from being written: it was said
}

// New gives the registers of a card whose firmware has just started.
func New(id Identity, f *flash.Flash, log *slog.Logger) *Registers {
	return &Registers{id: id, flash: f, log: log}
}

// Identify gives the port other addresses.
func (r *Registers) Identify(mac, guid uint64) { r.id.MAC, r.id.GUID = mac, guid }

// Restart is the firmware's start. The settings that were made are in force from then on, whether or not a new image can be.
func (r *Registers) Restart() error {
	r.State = State{Current: maps.Clone(r.flash.Settings)}
	return r.flash.Start()
}

// Firmware tells what the card runs.
func (r *Registers) Firmware() image.Info { return r.info(r.flash.Running) }

// Pending tells what the card will run after its next start, or false if that is what it runs.
func (r *Registers) Pending() (image.Info, bool) {
	return r.info(r.flash.Pending), r.flash.Pending != nil
}

func (r *Registers) info(i *image.Image) image.Info {
	if i == nil {
		return r.id.Firmware
	}
	return i.Info()
}

// Commands of the mailbox.
const (
	accessRegister  = 0x9001
	queryAbilities  = 0x8400
	getMultiHost    = 0x8402
	setMultiHost    = 0x8403
	operationHeader = 16
	registerHeader  = 4
)

// Execute runs a command on the mailbox, and gives 0 or what is wrong with it.
func (r *Registers) Execute(opcode uint16, mailbox []byte) byte {
	const badOpcode, badSize = 1, 3
	switch opcode {
	case accessRegister:
	case queryAbilities, getMultiHost, setMultiHost:
		return 0 // no abilities but this, and one host, which need not agree with another
	default:
		return badOpcode
	}
	const set, reply = 2, 0x80
	words := int(be.Uint16(mailbox[operationHeader:]) & 0x7ff)
	if words < 1 || operationHeader+4*words > len(mailbox) {
		return badSize
	}
	data := mailbox[operationHeader:][registerHeader : 4*words]
	status := r.Access(be.Uint16(mailbox[4:]), mailbox[6]&0x7f == set, data)
	mailbox[2] = mailbox[2]&0x80 | byte(status)
	mailbox[6] |= reply
	return 0
}

type register struct {
	name   string // that mstflint has for it
	size   int    // the least that its fields take
	access func(r *Registers, set bool, b []byte) Status
}

const abilityRegister = 0x907f // which tells of the others, and so is not among them

var registers = map[uint16]register{
	0x9020: {"MGIR", 80, (*Registers).identity},
	0x9060: {"MCQS", 12, (*Registers).component},
	0x9061: {"MCQI", 24, (*Registers).componentInfo},
	0x9062: {"MCC", 20, (*Registers).control},
	0x9063: {"MCDA", 16, (*Registers).download},
	0x9064: {"MQIS", 16, (*Registers).description},
	0x9024: {"MNVDA", 12, (*Registers).setting},
	0x9025: {"MNVDI", 12, (*Registers).forgetSetting},
	0x9030: {"MNVQC", 8, (*Registers).settingAbility},
	0x9033: {"MNVIA", 4, (*Registers).forgetSettings},
	0x9034: {"MNVGC", 4, (*Registers).settingsAbility},
	0x9028: {"MFRL", 8, (*Registers).reset},
	0x902c: {"MVTS", 20, (*Registers).timestamp},
}

// Access reads or writes a register, whose fields are in b both before and after.
func (r *Registers) Access(id uint16, set bool, b []byte) Status {
	if id == abilityRegister && len(b) >= 24 {
		return abilities(b)
	}
	if at, known := registers[id]; !known {
		return NoRegister
	} else if len(b) < at.size {
		return BadParameter
	} else {
		return at.access(r, set, b)
	}
}

// Name is what a log says of a register: its number, and its name if it is known.
func Name(id uint16) string {
	if at, known := registers[id]; known {
		return fmt.Sprintf("%#x %s", id, at.name)
	}
	return fmt.Sprintf("%#x", id)
}

func (r *Registers) identity(_ bool, b []byte) Status {
	clear(b)
	be.PutUint16(b, r.id.Revision)
	be.PutUint16(b[2:], r.id.Device)
	b[5] = 1 // port
	be.PutUint16(b[10:], r.id.Hardware)
	be.PutUint16(b[18:], uint16(r.id.MAC>>32))
	be.PutUint32(b[20:], uint32(r.id.MAC))
	f, fw := r.Firmware(), b[32:]
	const secured, signed = 1, 2 // as every card of the family, so that tools burn it by its firmware and not by themselves
	fw[0] = secured | signed
	fw[1], fw[2], fw[3] = byte(f.Version.Major), byte(f.Version.Minor), byte(f.Version.Sub)
	fw[8], fw[9] = image.BCD(int(f.Built.Month())), image.BCD(f.Built.Day())
	fw[10], fw[11] = image.BCD(f.Built.Year()/100), image.BCD(f.Built.Year())
	fw[14], fw[15] = image.BCD(f.Built.Hour()), image.BCD(f.Built.Minute())
	copy(fw[16:32], f.PSID)
	be.PutUint32(fw[36:], uint32(f.Version.Major))
	be.PutUint32(fw[40:], uint32(f.Version.Minor))
	be.PutUint32(fw[44:], uint32(f.Version.Sub))
	return OK
}

// abilities has a bit for each register of a group, counted from the end of the group's mask.
func abilities(b []byte) Status {
	group := b[3]
	clear(b[8:])
	if group != 0 {
		return OK
	}
	for id := range registers {
		switch bit := int(id) & 0x1f; {
		case id >= 0x9060 && id < 0x9080:
			be.PutUint32(b[8:], be.Uint32(b[8:])|1<<bit)
		case id >= 0x9020 && id < 0x9040:
			be.PutUint32(b[16:], be.Uint32(b[16:])|1<<bit)
		}
	}
	return OK
}

func (r *Registers) description(_ bool, b []byte) Status {
	const name, description = 1, 2
	s := map[byte]string{name: r.id.Name, description: r.id.Description}[b[3]]
	offset := min(int(be.Uint16(b[8:])), len(s))
	be.PutUint16(b[6:], uint16(len(s)))
	clear(b[16:])
	copy(b[16:], s[offset:])
	return OK
}

// reset has a tool choose what the next reset of the machine does.
func (r *Registers) reset(set bool, b []byte) Status {
	const triggers = 1 << 6 // a warm reboot, and not one that drivers do together with the card, 1 << 3
	const full, withoutPowerCycle = 1 << 0, 1 << 3
	const types = full | withoutPowerCycle
	if set {
		if b[7]&^triggers != 0 {
			return BadParameter
		}
		r.Armed = b[7]&triggers != 0
		return OK
	}
	clear(b)
	b[6], b[7] = types, triggers
	return OK
}

// timestamp would refuse firmware older than a time that was set. None ever is, which tools want to be told before they burn.
func (r *Registers) timestamp(set bool, b []byte) Status {
	if set {
		return BadParameter
	}
	clear(b[4:])
	return OK
}
