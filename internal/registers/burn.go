// SPDX-License-Identifier: Apache-2.0

package registers

import (
	"slices"

	"github.com/sineferro/cuckoo/internal/image"
)

// The states of an update.
const (
	idle        = 0
	locked      = 1
	downloading = 3
)

// The instructions of an update.
const (
	lockHandle    = 1
	releaseHandle = 2
	updateImage   = 3
	verifyImage   = 4
	activateOne   = 5
	activateAll   = 6
	cancelUpdate  = 8
	forceRelease  = 0xa
)

// What an update can fail with.
const (
	failed          = 0x1
	notApplicable   = 0x3
	badFormat       = 0x8
	flashEraseError = 0x10
)

const (
	maxDownload = 128 // bytes in one register
	handleMask  = 0xffffff
)

// Burn is an update on its way. What came in is an image once it is verified, and no more before that than bytes.
type Burn struct {
	State    byte
	Handle   uint32
	Size     int
	Incoming []byte
	Verified *image.Image
}

func (r *Registers) control(set bool, b []byte) Status {
	instruction, handle := b[3], be.Uint32(b[8:])&handleMask
	size := be.Uint32(b[16:])
	code := byte(0)
	if set {
		var status Status
		if code, status = r.instruct(instruction, handle, size); status != OK {
			return status
		}
	}
	if code != 0 {
		r.Burn = Burn{Handle: r.Burn.Handle} // as the tools have it, a failed update lets go of its handle
	}
	clear(b[8:])
	be.PutUint32(b[8:], r.Burn.Handle)
	b[14], b[15] = code, r.Burn.State
	return OK
}

func (r *Registers) instruct(instruction byte, handle, size uint32) (code byte, status Status) {
	u := &r.Burn
	switch instruction {
	case lockHandle:
		if u.State != idle {
			return 0, Busy
		}
		*u = Burn{State: locked, Handle: handle}
		return 0, OK
	case forceRelease:
		*u = Burn{Handle: (u.Handle + 1) & handleMask}
		return 0, OK
	}
	if u.State == idle || handle != u.Handle {
		return 0, BadParameter
	}
	switch instruction {
	case releaseHandle:
		*u = Burn{Handle: (u.Handle + 1) & handleMask}
	case cancelUpdate:
		*u = Burn{State: locked, Handle: handle}
	case updateImage:
		if size == 0 || size > image.MaxSize || size%4 != 0 {
			return badFormat, OK
		}
		// The space of the pending image is what the new one goes to, so from here on there is none.
		if r.kept(r.flash.SetPending(nil)) != OK {
			return flashEraseError, OK
		}
		*u = Burn{State: downloading, Handle: handle, Size: int(size)}
	case verifyImage:
		if code = r.verify(); code == 0 {
			u.State, u.Incoming = locked, nil
		}
	case activateOne, activateAll:
		if u.Verified == nil {
			return failed, OK
		}
		if r.kept(r.flash.SetPending(u.Verified)) != OK {
			return failed, OK
		}
		r.Armed = true
	default:
		return 0, BadParameter
	}
	return code, OK
}

// verify makes an image of what came in, or tells what is wrong with it. Its signature is not looked at: nobody signs an image
// without firmware.
func (r *Registers) verify() byte {
	if r.Burn.State != downloading || len(r.Burn.Incoming) != r.Burn.Size {
		return failed
	}
	i, err := image.Parse(r.Burn.Incoming)
	if err != nil {
		return badFormat
	}
	if says := i.Info(); says.PSID != r.id.Firmware.PSID || !slices.Contains(says.HardwareIDs, uint32(r.id.Hardware)) {
		return notApplicable
	}
	r.Burn.Verified = i
	return 0
}

func (r *Registers) download(set bool, b []byte) Status {
	u := &r.Burn
	offset, size := int(be.Uint32(b[4:])), int(be.Uint16(b[10:]))
	data := b[16:]
	if !set || u.State != downloading || be.Uint32(b)&handleMask != u.Handle {
		return BadParameter
	}
	if size > min(maxDownload, len(data)) || size%4 != 0 || offset%4 != 0 || offset > len(u.Incoming) || offset+size > u.Size {
		return BadParameter
	}
	if err := r.flash.Take(size); err != nil {
		*u = Burn{Handle: u.Handle}
		return InternalError
	}
	u.Incoming = u.Incoming[:offset]
	for word := range slices.Chunk(data[:size], 4) {
		u.Incoming = append(u.Incoming, word[3], word[2], word[1], word[0])
	}
	return OK
}

// component tells of the only one that a tool can write: the firmware.
func (r *Registers) component(_ bool, b []byte) Status {
	if be.Uint16(b[2:]) != 0 {
		return BadParameter
	}
	const last, bootImage = 0x80, 1
	const idle, activePendingReset, inUse = 0, 4, 2 << 4 // a driver takes "active", 3, for something halfway
	b[0] |= last
	be.PutUint16(b[6:], bootImage)
	state := uint32(idle)
	if _, pending := r.Pending(); pending {
		state = activePendingReset
	}
	be.PutUint32(b[8:], inUse|state)
	return OK
}

func (r *Registers) componentInfo(_ bool, b []byte) Status {
	const abilities, version = 0, 1
	const ofPending = 0x80
	const versionSize = 124
	kind := b[11] & 0x1f
	i := r.Firmware()
	if b[0]&ofPending != 0 && kind != abilities { // which a tool asks of the pending image first, whether there is one or not
		var pending bool
		if i, pending = r.Pending(); !pending {
			return BadParameter
		}
	}
	if be.Uint16(b[2:]) != 0 {
		return BadParameter
	}
	var info []byte
	switch kind {
	case abilities:
		const wordsOfFour = 2 << 28
		held := uint32(len(r.flash.Running.Bytes()))
		for _, v := range []uint32{1<<abilities | 1<<version, held, image.MaxSize, wordsOfFour | maxDownload, 0} {
			info = be.AppendUint32(info, v)
		}
	case version:
		const hasBuildTime = 1 << 5
		v, at := i.Version, i.Built
		text := v.String()
		info = []byte{hasBuildTime, 0, 0, byte(len(text)), byte(v.Major), byte(v.Minor), byte(v.Sub >> 8), byte(v.Sub)}
		for _, n := range []int{at.Second(), at.Minute(), at.Hour(), 0, at.Year() / 100, at.Year(), int(at.Month()), at.Day()} {
			info = append(info, image.BCD(n))
		}
		info = append(append(info, make([]byte, 16)...), text...)
		info = append(info, make([]byte, versionSize-len(info))...)
	default:
		return BadParameter
	}
	be.PutUint32(b[12:], uint32(len(info)))
	offset := min(uint64(be.Uint32(b[16:])), uint64(len(info)))
	clear(b[24:])
	copy(b[24:], info[offset:])
	return OK
}
