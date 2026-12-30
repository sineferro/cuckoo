// SPDX-License-Identifier: Apache-2.0

package rshim

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/pcie/configspace"
	"github.com/sineferro/libhootl/pcie/vfiouser"

	"github.com/sineferro/cuckoo/internal/tmfifo"
)

func TestIdentity(t *testing.T) {
	r := start(t)
	b := make([]byte, 0x40)
	r.Read(config, 0, b)
	if le.Uint32(b) != 0xc2d415b3 || le.Uint32(b[8:]) != 0x08010001 || le.Uint32(b[0x2c:]) != 0x000715b3 {
		t.Errorf("% x", b)
	}
	if at := r.Regions(); at[0] != 8<<20 || at[1] != 0 || at[config] != configspace.Size || r.Vectors() != 0 {
		t.Error(at)
	}
	var name []byte
	for i := range uint64(4) {
		name = binary.BigEndian.AppendUint32(name, uint32(r.read(partNumberAt+4*i, 4)))
	}
	if string(name) != "SIM-BF3-1E\x00\x00\x00\x00\x00\x00" {
		t.Errorf("%q", name)
	}
	if v := r.get(partNumberAt + 4); v != 0 {
		t.Errorf("8 bytes of it at a time: %#x", v)
	}
	if r.get(fabric) == 0 || r.get(bootControl) != bootDisk {
		t.Error("a driver takes the function for one that is broken, or in the midst of a push")
	}
}

func TestMode(t *testing.T) {
	r := start(t)
	r.put(scratch2, 0xf0f)
	if v := r.get(scratch2); v != 0xf1f&^0x20 {
		t.Errorf("DPU: %#x", v)
	}
	if r.direct = true; r.get(scratch2) != 0xf2f {
		t.Errorf("NIC: %#x", r.get(scratch2))
	}
}

func TestUptime(t *testing.T) {
	r := start(t)
	for name, again := range map[string]func(){
		"a power cycle": r.PowerCycle, "a reset of the computer": r.resets,
	} {
		if r.clock.Advance(3 * time.Second); r.get(uptime) != 3*ticksPerSec {
			t.Error(r.get(uptime))
		}
		if r.Reset(); r.get(uptime) != 3*ticksPerSec {
			t.Error("a reset of the function is one of the computer")
		}
		if again(); r.get(uptime) != 0 {
			t.Error("it goes on over", name)
		}
	}
}

func TestBootMode(t *testing.T) {
	r := start(t)
	for in, want := range map[uint64]uint64{0: 0, 1: 1, 4: 0, 1<<40 | 7: 3} {
		if r.put(bootControl, in); r.get(bootControl) != want {
			t.Errorf("%#x becomes %#x", in, r.get(bootControl))
		}
	}
}

func TestScratch(t *testing.T) {
	r := start(t)
	for i, at := range []uint64{scratch1, scratch3, scratch6} {
		r.put(at, uint64(i)+0x5089836482)
	}
	r.Reset()
	for i, at := range []uint64{scratch1, scratch3, scratch6} {
		if v := r.get(at); v != uint64(i)+0x5089836482 {
			t.Errorf("%#x has %#x", at, v)
		}
	}
	r.Write(0, scratch1+4, []byte{1, 2, 3, 4})
	if a, b := r.read(scratch1, 4), r.read(scratch1+4, 4); a != 0x89836482 || b != 0x04030201 {
		t.Errorf("by halves: %#x, %#x", a, b)
	}
}

func TestAccessesThatAreNotTaken(t *testing.T) {
	r := start(t)
	r.put(scratch1, 1<<64-1)
	r.Type([]byte("text"))
	for _, c := range []struct {
		at   uint64
		size int
	}{{scratch1, 1}, {scratch1, 2}, {scratch1 + 2, 4}, {scratch1 + 4, 8}, {toServer, 4}, {0x700000, 8}} {
		if r.log.Reset(); r.read(c.at, c.size) != 0 || !strings.Contains(r.log.String(), "level=DEBUG") {
			t.Errorf("a read of %d at %#x: %s", c.size, c.at, r.log)
		}
		r.log.Reset()
		if r.Write(0, c.at, make([]byte, c.size)); !strings.Contains(r.log.String(), "level=DEBUG") && c.at != toServer {
			t.Errorf("a write of %d at %#x: %s", c.size, c.at, r.log)
		}
	}
	if r.get(scratch1) != 1<<64-1 || r.get(toServerIs) != 2 {
		t.Error("they have done something")
	}
	if r.Write(0, bootControl+4, make([]byte, 4)); r.get(bootControl) != bootDisk {
		t.Error("the high half is taken for the low one")
	}
	r.Write(0, resetControl, le.AppendUint32(nil, resetKey+1))
	if r.last().Number != 0 {
		t.Error("a reset without the key")
	}
}

func TestConsoleAndNetwork(t *testing.T) {
	r := start(t)
	r.words(toComputer, tmfifo.Append(tmfifo.Append(nil, tmfifo.Net, nil), tmfifo.Console, []byte("ls\n")))
	r.words(toComputer, tmfifo.Append(nil, tmfifo.Net, []byte("a frame")))
	if r.screen.String() != "ls\n" || len(r.cable.sent) != 1 || r.cable.sent[0] != "a frame" || r.get(toComputerIs) != 0 {
		t.Errorf("%q, %q", r.screen, r.cable.sent)
	}

	r.Type([]byte("login: "))
	r.cable.frames <- []byte("another")
	for range 2 { // too long, and by the second all before it has been dealt with
		r.cable.frames <- make([]byte, tmfifo.MaxFrame+1)
	}
	want := tmfifo.Append(nil, tmfifo.Console, []byte("login: "))
	want = tmfifo.Append(want, tmfifo.Net, []byte("another"))
	var got []byte
	for n := r.get(toServerIs); n > 0; n = r.get(toServerIs) {
		got = le.AppendUint64(got, r.get(toServer))
	}
	if !bytes.Equal(got, want) || r.get(toServer) != 0 {
		t.Errorf("%q", got)
	}
}

// What the driver does not read is kept up to a bound, and shown up to the size of the FIFO.
func TestNobodyReads(t *testing.T) {
	r := start(t)
	r.Type(bytes.Repeat([]byte("x"), 2*maxWaiting))
	if n := r.get(toServerIs); n != fifoWords || len(r.out) > maxWaiting || len(r.out) < maxWaiting-tmfifo.Size(tmfifo.MaxText) {
		t.Errorf("%d words, and %d bytes wait", n, len(r.out))
	}
	r.get(toServer)
	if r.get(toServerIs) != fifoWords {
		t.Error("the FIFO is not filled again")
	}
	r.resets()
	if r.get(toServerIs) != 0 {
		t.Error("it is there after a reset")
	}
}

// The other end of the network is looked for again and again.
func TestTheCableIsAskedFor(t *testing.T) {
	r := start(t)
	for range 3 {
		<-r.cable.asked
		r.ticks <- time.Time{}
	}
}

func TestReset(t *testing.T) {
	r := start(t)
	r.put(resetControl, resetKey|1<<33)
	r.wants(Reset, 1)
	if r.Status().Pushing {
		t.Error("it waits for a stream")
	}
	r.put(bootControl, bootStream)
	r.resets()
	r.wants(Hold, 2)
	if !r.Status().Pushing {
		t.Error("it waits for no stream")
	}
	r.put(bootControl, bootDisk)
	r.resets()
	if r.wants(Reset, 3); r.Status().Pushing {
		t.Error("it waits for a stream still")
	}
}

// What the computer had before a reset is gone with it.
func TestAResetBeginsAnew(t *testing.T) {
	for name, mode := range map[string]uint64{"from the disk": bootDisk, "for a stream": bootStream} {
		r := start(t)
		r.fails()
		r.put(bootData, 1)
		if s := r.Status(); s.Pushed == 0 || s.Refused == "" || r.get(logIndex) == 0 || r.get(bootCount) == 0 {
			t.Fatalf("%+v", s)
		}
		r.get(semaphore)
		r.say(info, "while the driver reads")
		r.put(bootControl, mode)
		r.resets()
		if s := r.Status(); s.Pushed != 0 || s.Refused != "" || r.get(logIndex) != 0 || r.get(bootCount) != 0 {
			t.Errorf("%s: %+v, %d, %d", name, s, r.get(logIndex), r.get(bootCount))
		}
		if r.put(semaphore, 0); r.get(logIndex) != 0 {
			t.Errorf("%s: what was to be said before it is said", name)
		}

		r.open()
		r.put(bootData, 1)
		r.PowerCycle() // since which the rest of the stream is dropped
		r.resets()
		if r.put(bootData, 1); r.get(bootCount) != 1 {
			t.Errorf("%s: words are dropped still", name)
		}
	}
}

// A reset of the server takes what was halfway between it and the computer, as who sent or read it is gone.
func TestHalfAMessageOfADriverThatIsGone(t *testing.T) {
	message := tmfifo.Append(nil, tmfifo.Console, []byte("a longer text"))
	for name, again := range map[string]func(*rig){
		"a reset": func(r *rig) { r.Reset() }, "another machine": (*rig).changes,
	} {
		r := start(t)
		r.words(toComputer, message[:16])
		r.Type([]byte("for the last one"))
		r.get(toServer)
		if again(r); r.get(toServerIs) != 0 {
			t.Errorf("%s: the next driver finds half of a message", name)
		}
		if r.words(toComputer, message); r.screen.String() != "a longer text" {
			t.Errorf("%s: %q", name, r.screen)
		}
	}
}

func TestFallOff(t *testing.T) {
	r := start(t)
	r.FallOff()
	r.resets()
	b := make([]byte, 4)
	if r.Read(config, 0, b); r.get(scratch1) != 1<<64-1 || le.Uint32(b) != 1<<32-1 || r.last().Number != 0 {
		t.Errorf("%#x, % x, %d", r.get(scratch1), b, r.last().Number)
	}
	if r.PowerCycle(); r.get(scratch1) != 0 {
		t.Error("it has not come back")
	}
}

func TestLink(t *testing.T) {
	r := start(t)
	runs := func() uint16 {
		b := make([]byte, 2)
		r.Read(config, 0x72, b)
		return le.Uint16(b) & 0x3ff
	}
	if runs() != 16<<4|5 {
		t.Errorf("%#x", runs())
	}
	r.SetLink(3, 8)
	for name, again := range map[string]func(){"at once": func() {}, "after a reset": r.Reset, "a power cycle": r.PowerCycle} {
		if again(); runs() != 8<<4|3 {
			t.Errorf("%s: %#x", name, runs())
		}
	}
}

func TestAnotherMachine(t *testing.T) {
	r := start(t)
	r.put(scratch1, 1)
	r.Stop()
	if r.Detach(); r.Attached() || r.Status().Attached {
		t.Error("a machine has it still")
	}
	r.clock.Advance(time.Second)
	if r.Attach(&vfiouser.Host{}); !r.Attached() || r.get(scratch1) != 1 || r.get(uptime) != ticksPerSec {
		t.Error("it is not on the bus as it was")
	}
	r.pushes(stream())
	r.rings()
	r.wants(Boot, 2)
}

// A card that is off the bus stays off it for the server's next machine, until it has a power cycle.
func TestAnotherMachineOffTheBus(t *testing.T) {
	for name, off := range map[string]func(*rig){
		"while a machine has it": func(r *rig) { r.FallOff(); r.Detach() },
		"while none has it":      func(r *rig) { r.Detach(); r.FallOff() },
	} {
		r := start(t)
		off(r)
		if r.Attach(&vfiouser.Host{}); !r.Off() {
			t.Errorf("%s: it is on the bus", name)
		}
		r.Detach()
		r.PowerCycle()
		if r.Attach(&vfiouser.Host{}); r.Off() {
			t.Errorf("%s: it is off after a power cycle", name)
		}
	}
}

// FuzzAccess has a driver that writes and reads whatever it wants. The function goes on, and is as good as new after a reset.
func FuzzAccess(f *testing.F) {
	r := start(f)
	places := []uint64{
		resetControl, bootControl, logIndex, logData, scratch2, semaphore, bootCount, bootData, toComputer, toServer, 0,
	}
	f.Add([]byte{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0xca, 0x71, 0, 1})
	f.Fuzz(func(t *testing.T, b []byte) {
		for ; len(b) >= 10; b = b[10:] {
			at, size := places[int(b[0])%len(places)]+uint64(b[1]>>4), 1<<(b[1]&3)
			r.Write(0, at, b[2:][:size])
			r.read(at, size)
		}
		for r.PowerCycle(); len(r.alarms) > 0; {
			<-r.alarms
		}
		r.log.Reset()
		if r.boots(); r.last().Name != Boot {
			t.Fatalf("%+v", r.Status())
		}
	})
}
