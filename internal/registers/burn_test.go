// SPDX-License-Identifier: Apache-2.0

package registers

import (
	"bytes"
	"slices"
	"testing"

	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/image/imagetest"
)

type step struct {
	instruction byte
	size        int
	code, state byte
}

func (r rig) update(handle uint32, s step) {
	r.t.Helper()
	b := r.ask(OK, 0x9062, true, words(uint32(s.instruction), 0, handle, 0, uint32(s.size), 0, 0, 0))
	if b[14] != s.code || b[15] != s.state {
		r.t.Fatalf("instruction %d: error %#x, state %d, want %#x and %d", s.instruction, b[14], b[15], s.code, s.state)
	}
}

func (r rig) handle() uint32 {
	r.t.Helper()
	return be.Uint32(r.ask(OK, 0x9062, false, make([]byte, 32))[8:])
}

// send downloads an image, whose words go the other way round.
func (r rig) send(handle uint32, from int, b []byte) {
	r.t.Helper()
	for i := 0; i < len(b); i += maxDownload {
		r.ask(OK, 0x9063, true, part(handle, from+i, b[i:min(i+maxDownload, len(b))]))
	}
}

func part(handle uint32, offset int, b []byte) []byte {
	out := words(handle, uint32(offset), uint32(len(b)), 0)
	for w := range slices.Chunk(b, 4) {
		out = append(out, w[3], w[2], w[1], w[0])
	}
	return out
}

func (r rig) version(pending uint32) string {
	r.t.Helper()
	b := r.ask(OK, 0x9061, false, append(words(pending<<31, 0, 1, 0, 0, 124), make([]byte, 124)...))
	if b[24] != 1<<5 || !bytes.Equal(b[32:40], []byte{0, 0x30, 0x12, 0, 0x20, 0x26, 1, 0x31}) || be.Uint16(b[28:]) != 28<<8|99 {
		r.t.Fatalf("version % x", b[24:56])
	}
	return string(b[24+32:][:b[27]])
}

func TestBurn(t *testing.T) {
	r := start(t)
	img := imagetest.Build(newer, 8192)
	h := r.handle()
	r.update(h, step{lockHandle, 0, 0, locked})
	r.update(h, step{updateImage, len(img), 0, downloading})
	r.send(h, 0, img)
	r.update(h, step{verifyImage, 0, 0, locked})
	r.ask(BadParameter, 0x9061, false, append(words(1<<31, 0, 1, 0, 0, 124), make([]byte, 124)...)) // not yet
	r.update(h, step{activateAll, 0, 0, locked})
	r.update(h, step{releaseHandle, 0, 0, idle})
	if r.version(0) != "28.99.1000" || r.version(1) != "28.99.2000" || !r.Armed {
		t.Error("pending:", r.version(0), r.version(1), r.Armed)
	}
	if b := r.ask(OK, 0x9060, false, make([]byte, 16)); !bytes.Equal(b[:12], words(0x80000000, 1, 0x24)) {
		t.Errorf("% x", b)
	}
	restart(r)
	if r.version(0) != "28.99.2000" || r.Firmware().Version != newer.Version {
		t.Error("running:", r.version(0))
	}
	if b := r.ask(OK, 0x9060, false, make([]byte, 16)); b[11] != 0x20 || !bytes.Equal(r.flash.Running.Bytes(), img) {
		t.Errorf("% x", b)
	}
	if b := r.ask(OK, 0x9061, false, append(words(1<<31, 0, 0, 0, 0, 0), make([]byte, 20)...)); !bytes.Equal(b[24:],
		words(3, uint32(len(img)), image.MaxSize, 2<<28|128, 0)) {
		t.Errorf("abilities % x", b)
	}
}

// TestInterruptedBurn has a tool die in the middle of a burn over one that had finished.
func TestInterruptedBurn(t *testing.T) {
	r := start(t)
	img := imagetest.Build(newer, 8192)
	if err := r.flash.SetPending(imagetest.Parsed(newer, 8192)); err != nil {
		t.Fatal(err)
	}
	h := r.handle()
	r.update(h, step{lockHandle, 0, 0, locked})
	r.update(h, step{updateImage, len(img), 0, downloading})
	r.send(h, 0, img[:4096])
	if _, pending := r.Pending(); pending {
		t.Error("the image that was overwritten is still there")
	}
	r.ask(Busy, 0x9062, true, words(lockHandle, 0, h, 0, 0))
	r.ask(BadParameter, 0x9062, true, words(verifyImage, 0, h+1, 0, 0))
	r.update(h, step{forceRelease, 0, 0, idle})
	if r.handle() == h {
		t.Error("the handle of the dead tool is still good")
	}
	h = r.handle()
	r.update(h, step{lockHandle, 0, 0, locked})
	r.update(h, step{updateImage, len(img), 0, downloading})
	r.send(h, 0, img)
	r.update(h, step{verifyImage, 0, 0, locked})
	r.update(h, step{activateAll, 0, 0, locked})
}

func TestBurnRefused(t *testing.T) {
	other, foreign := newer, newer
	other.PSID = "SIM0000000002"
	foreign.HardwareIDs = []uint32{0x21e}
	damaged := imagetest.Build(newer, 4096)
	damaged[0x4001] ^= 1
	good := imagetest.Build(newer, 4096)
	for _, c := range []struct {
		name string
		img  []byte
		sent int
		code byte
	}{
		{"not all of it", good, 4096, failed},
		{"damaged", damaged, len(damaged), badFormat},
		{"for another board", imagetest.Build(other, 4096), len(good), notApplicable},
		{"for another chip", imagetest.Build(foreign, 4096), len(good), notApplicable},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := start(t)
			r.update(0, step{lockHandle, 0, 0, locked})
			r.update(0, step{updateImage, len(c.img), 0, downloading})
			r.send(0, 0, c.img[:c.sent])
			r.update(0, step{verifyImage, 0, c.code, idle})
			if _, pending := r.Pending(); pending {
				t.Error("it is pending")
			}
		})
	}
	r := start(t)
	r.ask(BadParameter, 0x9062, true, words(updateImage, 0, 0, 0, 4096))
	r.update(0, step{lockHandle, 0, 0, locked})
	r.update(0, step{activateAll, 0, failed, idle})
	r.update(0, step{lockHandle, 0, 0, locked})
	r.update(0, step{updateImage, image.MaxSize + 4, badFormat, idle})
	r.update(0, step{lockHandle, 0, 0, locked})
	r.update(0, step{updateImage, 6, badFormat, idle})
	r.update(0, step{lockHandle, 0, 0, locked})
	r.ask(BadParameter, 0x9063, true, part(0, 0, good[:4]))
	r.update(0, step{updateImage, 8, 0, downloading})
	r.update(0, step{cancelUpdate, 0, 0, locked})
	r.update(0, step{updateImage, 8, 0, downloading})
	r.ask(BadParameter, 0x9063, true, part(1, 0, good[:4]))
	r.ask(BadParameter, 0x9063, true, part(0, 4, good[:4]))  // a gap
	r.ask(BadParameter, 0x9063, true, part(0, 0, good[:12])) // past the end
	r.ask(BadParameter, 0x9063, true, part(0, 0, good[:8])[:20])
	for _, size := range []uint32{2, 6} { // no whole words
		r.ask(BadParameter, 0x9063, true, append(words(0, 0, size, 0), good[:8]...))
	}
	r.send(0, 0, good[4:8])
	r.send(0, 0, good[:8]) // once more
	r.ask(BadParameter, 0x9063, true, part(0, 2, good[:4]))
	if !bytes.Equal(r.Burn.Incoming, good[:8]) {
		t.Errorf("% x", r.Burn.Incoming)
	}
}

func TestBurnOnFailingFlash(t *testing.T) {
	r := start(t)
	img := imagetest.Build(newer, 4096)
	r.flash.Fail(1000)
	r.update(0, step{lockHandle, 0, 0, locked})
	r.update(0, step{updateImage, len(img), 0, downloading})
	r.send(0, 0, img[:896])
	r.ask(InternalError, 0x9063, true, part(0, 896, img[896:1024]))
	r.update(0, step{lockHandle, 0, 0, locked}) // the handle is free again
	r.update(0, step{updateImage, len(img), flashEraseError, idle})
}
