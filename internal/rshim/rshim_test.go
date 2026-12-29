// SPDX-License-Identifier: Apache-2.0

package rshim

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/cuckoo/internal/clock"
	"github.com/sineferro/cuckoo/internal/pci"
	"github.com/sineferro/cuckoo/internal/savedtest"
	"github.com/sineferro/cuckoo/internal/state"
	"github.com/sineferro/cuckoo/internal/tmfifo"
	"github.com/sineferro/cuckoo/internal/vfiouser"
)

const config = vfiouser.RegionConfig

// cable is the computer's end of the network.
type cable struct {
	frames chan []byte
	sent   []string
	asked  chan bool
}

func (c *cable) Frames() <-chan []byte { return c.frames }
func (c *cable) Send(frame []byte)     { c.sent = append(c.sent, string(frame)) }
func (c *cable) Connected() bool {
	select {
	case c.asked <- true:
	default:
	}
	return true
}

type screen struct{ strings.Builder }

func (s *screen) Write(p []byte) { s.WriteString(string(p)) }

type rig struct {
	*Device
	t      testing.TB
	cable  *cable
	screen *screen
	log    *bytes.Buffer
	now    time.Duration
	ticks  chan time.Time
	alarms chan chan time.Time // each that was asked for
	direct bool
}

// start gives a machine the function.
func start(t testing.TB) *rig {
	t.Helper()
	r := newRig(t)
	t.Cleanup(r.Close)
	return r
}

// newRig is for a test that closes the function by itself.
func newRig(t testing.TB) *rig {
	t.Helper()
	r := &rig{t: t, cable: &cable{frames: make(chan []byte), asked: make(chan bool, 1)}, screen: &screen{}, log: &bytes.Buffer{},
		ticks: make(chan time.Time), alarms: make(chan chan time.Time, 16)}
	r.Device = New(Config{
		PCI:  pci.Function{SubsystemVendor: 0x15b3, Subsystem: 7, Revision: 1, Speed: 5, Width: 16},
		Card: func() (string, bool) { return "SIM-BF3-1E", r.direct },
		Dir:  t.TempDir(), Wire: r.cable, Console: r.screen,
		Clock: clock.Clock{Now: func() time.Duration { return r.now }, Ticks: r.ticks,
			Alarm: func(time.Duration) <-chan time.Time {
				c := make(chan time.Time) // whoever rings knows that it was heard
				r.alarms <- c
				return c
			}},
		Log: slog.New(slog.NewTextHandler(r.log, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	r.Attach(&vfiouser.Host{})
	return r
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) read(at uint64, size int) uint64 {
	b := bytes.Repeat([]byte{0xa5}, 8) // no reader is to rely on zeros there
	r.Read(0, at, b[:size])
	clear(b[size:])
	return le.Uint64(b)
}

func (r *rig) get(at uint64) uint64    { return r.read(at, 8) }
func (r *rig) put(at uint64, v uint64) { r.Write(0, at, le.AppendUint64(nil, v)) }

// push does what the driver does with what is written to its boot device.
func (r *rig) open() {
	r.put(bootControl, bootStream)
	r.put(resetControl, r.get(resetControl)|resetKey)
}

func (r *rig) words(at uint64, b []byte) (rest []byte) {
	for ; len(b) >= 8; b = b[8:] {
		r.Write(0, at, b[:8])
	}
	return b
}

func (r *rig) shut(rest []byte) {
	r.put(bootControl, bootDisk)
	if len(rest) > 0 {
		r.Write(0, bootData, append(bytes.Clone(rest), make([]byte, 8-len(rest))...))
	}
}

func (r *rig) pushes(b []byte) {
	r.open()
	r.shut(r.words(bootData, b))
}

// rings lets the time of the last word be over, and waits until the function has seen it.
func (r *rig) rings() {
	(<-r.alarms) <- time.Time{}
	r.cable.frames <- nil
}

func (r *rig) last() Order {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.order
}

func (r *rig) next() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changed
}

func (r *rig) wants(name string, number uint64) {
	r.t.Helper()
	if got := r.last(); got.Name != name || got.Number != number {
		r.t.Errorf("the last order is %+v, not %d, %s", got, number, name)
	}
}

func (r *rig) file(number uint64, name string) string {
	r.t.Helper()
	f, is := r.File(number, name)
	if !is {
		return "none"
	}
	b, err := io.ReadAll(f)
	r.must(err)
	if f.Size() != int64(len(b)) {
		r.t.Errorf("%s has %d bytes, and is said to have %d", name, len(b), f.Size())
	}
	return string(b)
}

// takes has the asker get both files of an order.
func (r *rig) takes(number uint64) {
	r.t.Helper()
	if r.file(number, Kernel) == "none" || r.file(number, Initramfs) == "none" {
		r.t.Fatal("no files of order", number)
	}
}

// takesPart has it get the kernel, and the beginning of the initramfs.
func (r *rig) takesPart(number uint64) {
	r.t.Helper()
	r.file(number, Kernel)
	f, is := r.File(number, Initramfs)
	if !is {
		r.t.Fatal("no file")
	}
	_, err := io.ReadFull(f, make([]byte, f.Size()-1))
	r.must(err)
}

func image(id byte, data string, follow uint64) []byte {
	padded := append([]byte(data), make([]byte, -len(data)&7)...)
	b := le.AppendUint64(nil, 0x13026642|1<<32|2<<36|3<<52|uint64(id)<<56)
	b = le.AppendUint64(b, uint64(len(data))|uint64(crc32.ChecksumIEEE(padded))<<32)
	return append(le.AppendUint64(b, follow), padded...)
}

// stream is one with a kernel, an initramfs and arguments.
func stream() []byte {
	return bytes.Join([][]byte{image(59, "quiet", 1<<62|1<<63), image(62, "a kernel", 1<<63), image(63, "an initramfs", 0)}, nil)
}

func TestIdentity(t *testing.T) {
	r := start(t)
	b := make([]byte, 0x40)
	r.Read(config, 0, b)
	if le.Uint32(b) != 0xc2d415b3 || le.Uint32(b[8:]) != 0x08010001 || le.Uint32(b[0x2c:]) != 0x000715b3 {
		t.Errorf("% x", b)
	}
	if at := r.Regions(); at[0] != 8<<20 || at[1] != 0 || at[config] != pci.Size || r.Vectors() != 0 {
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
		"a power cycle": r.PowerCycle, "a reset of the computer": func() { r.put(resetControl, resetKey) },
	} {
		if r.now += 3 * time.Second; r.get(uptime) != 3*ticksPerSec {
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
	r.put(resetControl, resetKey)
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
	r.put(resetControl, resetKey)
	r.wants(Hold, 2)
	if !r.Status().Pushing {
		t.Error("it waits for no stream")
	}
	r.put(bootControl, bootDisk)
	r.put(resetControl, resetKey)
	if r.wants(Reset, 3); r.Status().Pushing {
		t.Error("it waits for a stream still")
	}
}

// What the computer had before a reset is gone with it.
func TestAResetBeginsAnew(t *testing.T) {
	for name, mode := range map[string]uint64{"from the disk": bootDisk, "for a stream": bootStream} {
		r := start(t)
		r.pushes([]byte("no such stream at all...."))
		r.put(bootData, 1)
		if s := r.Status(); s.Pushed == 0 || s.Refused == "" || r.get(logIndex) == 0 || r.get(bootCount) == 0 {
			t.Fatalf("%+v", s)
		}
		r.get(semaphore)
		r.say(info, "while the driver reads")
		r.put(bootControl, mode)
		r.put(resetControl, resetKey)
		if s := r.Status(); s.Pushed != 0 || s.Refused != "" || r.get(logIndex) != 0 || r.get(bootCount) != 0 {
			t.Errorf("%s: %+v, %d, %d", name, s, r.get(logIndex), r.get(bootCount))
		}
		if r.put(semaphore, 0); r.get(logIndex) != 0 {
			t.Errorf("%s: what was to be said before it is said", name)
		}

		r.open()
		r.put(bootData, 1)
		r.PowerCycle() // since which the rest of the stream is dropped
		r.put(resetControl, resetKey)
		if r.put(bootData, 1); r.get(bootCount) != 1 {
			t.Errorf("%s: words are dropped still", name)
		}
	}
}

// The files of a stream have no name, so that nobody would see one that stays open.
func TestFilesAreClosed(t *testing.T) {
	for name, c := range map[string]struct {
		whole bool
		ends  func(*rig)
	}{
		"another reset":           {false, func(r *rig) { r.put(resetControl, resetKey) }},
		"a mistake":               {false, func(r *rig) { r.words(bootData, make([]byte, 24)) }},
		"the end of the program":  {false, func(r *rig) { r.Close() }},
		"another order":           {true, func(r *rig) { r.put(resetControl, resetKey) }},
		"the end, with the order": {true, func(r *rig) { r.Close() }},
	} {
		synctest.Test(t, func(t *testing.T) {
			r := newRig(t)
			r.open()
			had := r.push.files
			if c.whole {
				r.words(bootData, stream())
				r.shut([]byte("x"))
				had = r.files
			}
			c.ends(r)
			for _, f := range []*os.File{had.kernel, had.initramfs} {
				if _, err := f.Stat(); !errors.Is(err, os.ErrClosed) {
					t.Errorf("%s: %v", name, err)
				}
			}
			if !strings.HasPrefix(name, "the end") {
				r.Close()
			}
		})
	}
}

func TestPush(t *testing.T) {
	r := start(t)
	r.open()
	r.wants(Hold, 1)
	b := stream()
	r.words(bootData, b)
	if s := r.Status(); !s.Pushing || s.Pushed != uint64(len(b)) || r.get(bootCount) != 0 {
		t.Errorf("%+v", s)
	}
	r.shut(nil)
	r.wants(Hold, 1) // as a word may still come
	r.rings()
	r.wants(Boot, 2)
	if s := r.Status(); s.Pushing || s.Refused != "" || s.Pushed != uint64(len(b)) {
		t.Errorf("%+v", s)
	}
	if got := r.shown(); got != "0[0]: the stream is whole\n" {
		t.Errorf("the driver shows %q", got)
	}
	a, k, i := r.last().Arguments, r.file(2, Kernel), r.file(2, Initramfs)
	if a != "quiet" || k != "a kernel" || i != "an initramfs" {
		t.Errorf("%q, %q, %q", a, k, i)
	}
	if r.file(1, Kernel) != "none" || r.file(3, Kernel) != "none" {
		t.Error("the files are of any order")
	}
	if left, err := os.ReadDir(r.Dir); err != nil || len(left) != 0 {
		t.Errorf("%v %v", left, err)
	}
	r.put(resetControl, resetKey)
	r.wants(Reset, 3)
	if r.file(2, Kernel) != "none" || r.file(3, Kernel) != "none" {
		t.Error("the files outlive their order")
	}
}

// The driver writes a last word that is not whole behind the end, and the stream ends with it.
func TestALastWord(t *testing.T) {
	r := start(t)
	r.pushes(append(stream(), "NAME=value\n"...))
	r.wants(Boot, 2)
	if i := r.file(2, Initramfs); !strings.Contains(i, "etc/bf.cfg\x00") || !strings.Contains(i, "NAME=value\n") {
		t.Errorf("%q", i)
	}
	r.rings()
	r.wants(Boot, 2)
}

// The time of a last word does not run while the machine stands still.
func TestALastWordOfAMachineThatStandsStill(t *testing.T) {
	r := start(t)
	r.open()
	r.words(bootData, stream())
	r.put(bootControl, bootDisk)
	r.Quiesce()
	r.rings()
	r.wants(Hold, 1)
	r.Resume()
	r.Write(0, bootData, []byte("N=1\n\x00\x00\x00\x00"))
	if r.wants(Boot, 2); !strings.Contains(r.file(2, Initramfs), "N=1\n") {
		t.Error("it is not there")
	}
}

func TestRefused(t *testing.T) {
	good := stream()
	for name, c := range map[string]struct {
		in  []byte
		why string
	}{
		"a wrong sum": {append(bytes.Clone(good[:len(good)-8]), "12345678and more"...), "checksum"},
		"cut":         {good[:len(good)-8], "ends before"},
		"nothing":     {nil, "nothing"},
	} {
		r := start(t)
		r.pushes(c.in)
		if len(c.in)%8 == 0 && !strings.Contains(r.Status().Refused, c.why) {
			r.rings()
		}
		r.wants(Hold, 1)
		if s := r.Status(); s.Pushing || !strings.Contains(s.Refused, c.why) || !strings.Contains(r.log.String(), s.Refused) {
			t.Errorf("%s: %+v", name, s)
		}
		if r.get(bootCount) != 0 {
			t.Errorf("%s: the driver cannot write the rest", name)
		}
		if got := r.shown(); !strings.HasPrefix(got, "0[0]: the stream is over\n2[0]: CRITICAL ERROR: the stream is refused: ") ||
			!strings.Contains(got, c.why) {
			t.Errorf("%s: the driver shows %q", name, got)
		}
		if r.put(bootData, 0); r.get(bootCount) != 1 {
			t.Errorf("%s: somebody reads the FIFO after the end", name)
		}
		if r.pushes(append(bytes.Clone(good), 'x')); r.Status().Refused != "" {
			t.Errorf("%s: the next is refused too", name)
		}
		r.wants(Boot, 3)
	}
}

// shown is what the driver makes of the log.
func (r *rig) shown() string {
	if r.get(semaphore) != 0 {
		return "taken"
	}
	n := r.get(logIndex)
	r.put(logIndex, 0)
	var all strings.Builder
	for i := uint64(0); i < n; {
		head := r.get(logData)
		all.WriteString(string(rune('0'+head&0xff)) + "[" + string(rune('0'+head>>60)) + "]: ")
		for range head >> 48 & 0x7f {
			all.Write(bytes.TrimRight(le.AppendUint64(nil, r.get(logData)), "\x00"))
			i++
		}
		all.WriteString("\n")
		i++
	}
	r.put(logIndex, n)
	r.put(semaphore, 0)
	return all.String()
}

func TestLog(t *testing.T) {
	r := start(t)
	r.say(info, "one")
	if r.get(semaphore) != 0 || r.get(semaphore) != 1 {
		t.Error("two have the semaphore")
	}
	r.say(info, "while the driver reads, %d", 2)
	if r.get(logIndex) != 2 {
		t.Error("the log changes while the driver has it")
	}
	r.put(semaphore, 0)
	if got := r.shown(); got != "0[0]: one\n0[0]: while the driver reads, 2\n" {
		t.Errorf("%q", got)
	}
	for range 100 {
		r.say(failure, "and so on until it is full")
	}
	if got := r.shown(); !strings.HasSuffix(got, "2[0]: and so on until it is full\n") {
		t.Errorf("%q", got)
	}
}

// What the computer writes into the log is there as the driver shows it, a line a message.
func TestLinesOfTheComputer(t *testing.T) {
	const most = 1008 // of the 128 words one is a head, and one always stays free
	for in, want := range map[string]string{
		"INFO one":                               "0[0]: one\n",
		"WARN two words":                         "1[0]: two words\n",
		"ERR three":                              "2[0]: three\n",
		"DPU is ready":                           "0[0]: DPU is ready\n",
		"ERRATA are none":                        "0[0]: ERRATA are none\n",
		"info: 100%s":                            "0[0]: info: 100%s\n",
		"INFO":                                   "0[0]: INFO\n",
		"":                                       "", // the driver takes a message without text for a failure
		"WARN ":                                  "",
		"a\tb\x00c\x7f\xc3\xa9":                  "0[0]: a?b?c???\n",
		"ERR " + strings.Repeat("x", most):       "2[0]: " + strings.Repeat("x", most) + "\n",
		"ERR " + strings.Repeat("x", most) + "y": "2[0]: " + strings.Repeat("x", most) + "\n",
	} {
		r := start(t)
		if r.Report([]byte(in)); r.shown() != want {
			t.Errorf("%.20q: the driver shows %.80q", in, r.shown())
		}
	}
}

func TestALineStaysItsReaders(t *testing.T) {
	r := start(t)
	b := []byte("a\tb and the next")
	if r.Report(b[:3]); string(b) != "a\tb and the next" {
		t.Errorf("%q", b)
	}
}

// Whoever has the log for long holds nobody up, and finds the last lines after it.
func TestLinesWhileTheDriverReads(t *testing.T) {
	r := start(t)
	r.Report([]byte("before"))
	r.get(semaphore)
	r.Report([]byte("WARN one"))
	r.say(failure, "of the card")
	r.Report([]byte("two"))
	if r.get(logIndex) != 2 {
		t.Error("the log changes while the driver has it")
	}
	r.put(semaphore, 0)
	if got := r.shown(); got != "0[0]: before\n1[0]: one\n2[0]: of the card\n0[0]: two\n" {
		t.Errorf("%q", got)
	}
	r.get(semaphore)
	for n := range 1000 {
		r.Report(fmt.Appendf(nil, "line %d", n))
		if size := len(r.Said); size >= logWords {
			t.Fatalf("%d words wait", size)
		}
	}
	r.put(semaphore, 0)
	if got := r.shown(); !strings.HasSuffix(got, "0[0]: line 998\n0[0]: line 999\n") {
		t.Errorf("%q", got)
	}
}

// Where nobody waits for a stream the boot FIFO fills up, and shows it.
func TestTheBootFIFOIsFull(t *testing.T) {
	r := start(t)
	for n := range uint64(bootWords + 8) {
		if got := r.get(bootCount); got != min(n, bootWords) {
			t.Fatalf("%d words, and %d wait", n, got)
		}
		r.put(bootData, n)
	}
	for n := uint64(bootWords); n > 0; n-- { // as a tool empties it that pushes without a reset
		if got := r.get(bootCount); got != n || r.get(bootData) != bootWords-n {
			t.Fatalf("%d wait, not %d", got, n)
		}
	}
	if r.get(bootData) != 0 || r.get(bootCount) != 0 {
		t.Error("there is more than was written")
	}
	r.pushes(append(stream(), 'x'))
	r.wants(Boot, 2)
}

func TestAPushThatIsCutOff(t *testing.T) {
	for name, cut := range map[string]func(*rig){
		"the server's machine has gone": func(r *rig) { r.Detach() },
		"the card fell off the bus":     func(r *rig) { r.FallOff() },
	} {
		r := start(t)
		r.open()
		r.words(bootData, stream()[:64])
		cut(r)
		r.wants(Hold, 1)
		if s := r.Status(); s.Pushing || s.Refused != name {
			t.Errorf("%s: %+v", name, s)
		}

		r = start(t)
		r.pushes(stream())
		cut(r)
		r.wants(Boot, 2)
	}
}

// The computer loses its power with the card, and starts from its disk. That is an order where it would not do so by itself.
// Another machine of the server's takes the power of nothing, and what it finds is as it was.
func TestPowerIsLost(t *testing.T) {
	for name, c := range map[string]struct {
		before        func(r *rig)
		cycled, moved Order // the last one after a power cycle, and with another machine
		held, files   bool  // with another machine
	}{
		"with nothing":  {func(*rig) {}, Order{}, Order{}, false, false},
		"after a reset": {func(r *rig) { r.put(resetControl, resetKey) }, Order{1, Reset, ""}, Order{1, Reset, ""}, false, false},
		"in a push": {func(r *rig) { r.open(); r.words(bootData, stream()[:64]) },
			Order{2, Reset, ""}, Order{1, Hold, ""}, true, false},
		"after a refused stream": {func(r *rig) { r.pushes([]byte("no such stream at all....")) },
			Order{2, Reset, ""}, Order{1, Hold, ""}, true, false},
		"before the last word": {func(r *rig) { r.pushes(stream()) }, Order{2, Reset, ""}, Order{2, Boot, "quiet"}, true, true},
		"before the files went": {func(r *rig) { r.pushes(append(stream(), 'x')); r.takesPart(2) },
			Order{3, Reset, ""}, Order{2, Boot, "quiet"}, true, true},
		"after they did": {func(r *rig) { r.pushes(append(stream(), 'x')); r.takes(2) },
			Order{2, Boot, "quiet"}, Order{2, Boot, "quiet"}, false, true},
	} {
		t.Run(name+", a power cycle", func(t *testing.T) {
			r := start(t)
			c.before(r)
			for range 2 {
				r.PowerCycle()
				if _, held := r.Last(); r.last() != c.cycled || held || r.Status().Pushing {
					t.Errorf("%+v, held %t", r.last(), held)
				}
			}
			if c.cycled.Name == Reset && r.file(2, Kernel) != "none" {
				t.Error("the files are there still")
			}
		})
		t.Run(name+", another machine", func(t *testing.T) {
			r := start(t)
			c.before(r)
			for range 2 {
				r.Detach()
				r.Attach(&vfiouser.Host{})
				if _, held := r.Last(); r.last() != c.moved || held != c.held || r.Status().Pushing {
					t.Errorf("%+v, held %t", r.last(), held)
				}
			}
			if (r.file(2, Kernel) == "a kernel") != c.files {
				t.Error("the files are not as they were")
			}
			r.PowerCycle()
			if _, held := r.Last(); held {
				t.Error("it is held without power")
			}
			r.pushes(append(stream(), 'x'))
			if r.last().Name != Boot {
				t.Errorf("the next push: %+v", r.last())
			}
		})
	}
}

// A script that waits for the end of its push finds the reason in the log of a card that has new power.
func TestPowerIsLostInTheLog(t *testing.T) {
	r := start(t)
	r.open()
	r.words(bootData, stream()[:64])
	r.PowerCycle()
	const refusal = "0[0]: the stream is over\n2[0]: CRITICAL ERROR: the stream is refused: the card's power was gone\n"
	if got := r.shown(); got != refusal {
		t.Errorf("%q", got)
	}
	if r.PowerCycle(); r.shown() != "" {
		t.Error("the log outlasts the power")
	}
}

// The two lines of a refusal come together: the driver's script shows the log from its first line of INFO on, and clears it.
func TestARefusalIsOneInTheLog(t *testing.T) {
	const refusal = "0[0]: the stream is over\n2[0]: CRITICAL ERROR: the stream is refused: the card fell off the bus\n"
	for size := range maxSaid / 8 {
		for _, taken := range []bool{false, true} {
			r := start(t)
			r.open()
			if taken {
				r.get(semaphore)
			}
			r.Report(bytes.Repeat([]byte("x"), 8*size+1))
			r.mu.Lock()
			r.abandon("the card fell off the bus")
			r.mu.Unlock()
			if taken {
				r.put(semaphore, 0)
			}
			if got := r.shown(); !strings.HasSuffix(got, refusal) {
				t.Fatalf("behind %d words, taken %t: %q", size, taken, got)
			}
		}
	}
}

// Whoever had the log's semaphore is gone after a reset, and what was said meanwhile is there.
func TestTheSemaphoreIsFreeAfterAReset(t *testing.T) {
	for name, c := range map[string]struct {
		again func(*rig)
		shows string
	}{
		"of the machine":  {func(r *rig) { r.Reset() }, "0[0]: before\n0[0]: meanwhile\n"},
		"of the function": {func(r *rig) { r.Write(config, 0x69, []byte{0x80}) }, "0[0]: before\n0[0]: meanwhile\n"},
		"another machine": {func(r *rig) { r.Detach(); r.Attach(&vfiouser.Host{}) }, "0[0]: before\n0[0]: meanwhile\n"},
		"of the computer": {func(r *rig) { r.put(resetControl, resetKey) }, ""},
	} {
		r := start(t)
		r.Report([]byte("before"))
		r.get(semaphore)
		r.Report([]byte("meanwhile"))
		if c.again(r); r.shown() != c.shows {
			t.Errorf("%s: %q", name, r.shown())
		}
	}
}

// A reset of the server takes what was halfway between it and the computer, as who sent or read it is gone.
func TestHalfAMessageOfADriverThatIsGone(t *testing.T) {
	message := tmfifo.Append(nil, tmfifo.Console, []byte("a longer text"))
	for name, again := range map[string]func(*rig){
		"a reset": func(r *rig) { r.Reset() }, "another machine": func(r *rig) { r.Detach(); r.Attach(&vfiouser.Host{}) },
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

// The end of a stream that comes after its time is told, once, as the computer starts without it.
func TestLastWordTooLate(t *testing.T) {
	const late = "the last word"
	push := func(t *testing.T) *rig {
		r := start(t)
		r.open()
		r.words(bootData, stream())
		r.put(bootControl, bootDisk)
		r.rings()
		r.wants(Boot, 2)
		r.log.Reset()
		return r
	}
	said := func(r *rig) (log, card int) {
		return strings.Count(r.log.String(), "level=WARN"), strings.Count(r.shown(), "\n1[0]: "+late)
	}
	r := push(t)
	r.now += lateWordIn
	for range 2 {
		r.put(bootData, 1)
	}
	if log, card := said(r); log != 1 || card != 1 {
		t.Errorf("%d and %d warnings: %s", log, card, r.log)
	}
	r.wants(Boot, 2)
	for name, does := range map[string]func(*rig){
		"long after":     func(r *rig) { r.now += lateWordIn + 1 },
		"after a reset":  func(r *rig) { r.put(resetControl, resetKey) },
		"with its power": func(r *rig) { r.PowerCycle() },
	} {
		r := push(t)
		does(r)
		r.log.Reset()
		r.put(bootData, 1)
		if log, card := said(r); log != 0 || card != 0 {
			t.Errorf("%s: %s", name, r.log)
		}
	}
	r = start(t)
	r.pushes(append(stream(), 'x'))
	r.log.Reset()
	r.put(bootData, 1)
	if log, card := said(r); log != 0 || card != 0 {
		t.Errorf("after one that came in time: %s", r.log)
	}
}

// A driver that is in the midst of a push gets to its end, though the card has lost its power, and finds a FIFO behind it.
func TestPowerIsLostUnderTheDriver(t *testing.T) {
	for name, begins := range map[string][]byte{"a stream": stream()[:64], "a refused one": make([]byte, 64)} {
		for _, ends := range []bool{true, false} {
			r := start(t)
			r.open()
			r.words(bootData, begins)
			r.PowerCycle()
			for range bootWords + 1 {
				r.put(bootData, 1)
			}
			if n := r.get(bootCount); n != 0 {
				t.Fatalf("%s: %d words wait", name, n)
			}
			if ends {
				r.shut(nil)
			} else {
				r.Detach()
				r.Attach(&vfiouser.Host{})
			}
			if r.put(bootData, 1); r.get(bootCount) != 1 {
				t.Errorf("%s: words are dropped after its end", name)
			}
		}
	}
}

func TestADirectoryThatIsGone(t *testing.T) {
	r := start(t)
	r.must(os.Remove(r.Dir))
	r.pushes(append(stream(), 'x'))
	r.wants(Hold, 1)
	if s := r.Status(); s.Pushing || !strings.Contains(s.Refused, "cannot keep it") || strings.Contains(s.Refused, r.Dir) {
		t.Errorf("%+v", s)
	}
}

func TestNext(t *testing.T) {
	r := start(t)
	type answer struct {
		Order
		is bool
	}
	ask := func(after uint64) (<-chan answer, chan time.Time) {
		got := make(chan answer, 1)
		go func() {
			o, is := r.Next(t.Context(), after, time.Minute)
			got <- answer{o, is}
		}()
		return got, <-r.alarms
	}
	got, _ := ask(7) // which is of an earlier start: the asker hears of the new one, and of no order
	if a := <-got; !a.is || a.Order != (Order{}) {
		t.Errorf("%+v", a)
	}
	got, alarm := ask(0)
	alarm <- time.Time{}
	if a := <-got; a.is {
		t.Errorf("before the first: %+v", a)
	}
	got, _ = ask(0)
	r.put(resetControl, resetKey)
	if a := <-got; !a.is || a.Order != (Order{1, Reset, ""}) {
		t.Errorf("%+v", a)
	}
	got, _ = ask(9)
	if a := <-got; !a.is || a.Number != 1 {
		t.Errorf("%+v", a)
	}
	got, alarm = ask(1)
	alarm <- time.Time{}
	if a := <-got; a.is {
		t.Errorf("%+v", a)
	}
}

// Nobody waits on for an asker that has gone.
func TestNextOfAnAskerThatGoes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		ctx, goes := context.WithCancel(t.Context())
		ended := make(chan bool)
		go func() {
			_, is := r.Next(ctx, 0, time.Minute)
			ended <- is
		}()
		synctest.Wait()
		goes()
		if <-ended {
			t.Error("there is an order")
		}
		r.Close()
	})
}

// Each start of the program has numbers of its own.
func TestNumbersBeginWhereTheyAreTold(t *testing.T) {
	r := start(t)
	r.First = 1000
	d := New(r.Config)
	t.Cleanup(d.Close)
	if n, held := d.Last(); n != 1000 || held {
		t.Error(n, held)
	}
	d.Write(0, resetControl, le.AppendUint64(nil, resetKey))
	if n, _ := d.Last(); n != 1001 {
		t.Error(n)
	}
}

// The computer is held from a reset for a stream until it starts, whatever becomes of the stream.
func TestHeld(t *testing.T) {
	r := start(t)
	is := func(when string, want bool) {
		t.Helper()
		if _, held := r.Last(); held != want {
			t.Errorf("%s: %t", when, held)
		}
	}
	is("new", false)
	r.put(resetControl, resetKey)
	is("reset", false)
	r.open()
	is("in a push", true)
	pushing := r.save()
	r.words(bootData, stream())
	r.shut(nil)
	is("before the last word", true)
	r.rings()
	is("to be started", true) // so that an asker which has just begun does not start it from its disk
	waiting := r.save()
	r.takesPart(3)
	is("in the midst of that", true)
	part := r.save()
	r.takes(3)
	is("started", false)
	taken := r.save()
	r.pushes([]byte("no such stream at all...."))
	is("refused", true)
	refused := r.save()
	r.put(resetControl, resetKey)
	is("reset again", false)

	for name, c := range map[string]struct {
		state       []byte
		held, tells bool // that a stream was lost
	}{
		"a push": {pushing, true, true}, "a start": {waiting, true, true}, "a start on its way": {part, true, true},
		"a start that was taken": {taken, false, false}, "a refused stream": {refused, true, false},
	} {
		r = start(t)
		r.must(r.Load(c.state))
		if is("a snapshot of "+name, c.held); (r.last() == Order{1, Hold, ""}) != c.held || r.Status().Pushing {
			t.Errorf("a snapshot of %s: %+v", name, r.last())
		}
		if why := r.Status().Refused; strings.Contains(why, "snapshot") != c.tells || !c.tells && why != "" {
			t.Errorf("a snapshot of %s: %q", name, why)
		}
	}

	r = start(t)
	r.pushes(append(stream(), 'x'))
	b := r.save()
	r.Detach()
	r.Attach(&vfiouser.Host{})
	r.must(r.Load(b))
	r.wants(Hold, 3)
}

// The computer is held for the card to be another, until that is done or the time is up. Whatever else happens to it ends that.
func TestLetGo(t *testing.T) {
	held := func(r *rig, want bool) {
		r.t.Helper()
		if _, held := r.Last(); held != want {
			r.t.Errorf("held %t", held)
		}
	}
	for name, c := range map[string]struct {
		does   func(r *rig, time chan time.Time)
		order  string
		number uint64
	}{
		"nothing yet":   {func(r *rig, _ chan time.Time) { r.LetGo() }, Hold, 1},
		"done":          {func(r *rig, _ chan time.Time) { r.GoOn(); r.GoOn() }, Reset, 2},
		"a power cycle": {func(r *rig, _ chan time.Time) { r.PowerCycle() }, Reset, 2},
		"a reset":       {func(r *rig, _ chan time.Time) { r.put(resetControl, resetKey) }, Reset, 2},
		"a push":        {func(r *rig, _ chan time.Time) { r.open(); r.GoOn() }, Hold, 2},
		"a snapshot": {func(r *rig, _ chan time.Time) {
			o := start(r.t)
			o.open()
			r.must(r.Load(o.save()))
			r.GoOn()
		}, Hold, 2},
		"one of before":         {func(r *rig, _ chan time.Time) { r.must(r.Load(start(r.t).save())) }, Reset, 2},
		"one of this very time": {func(r *rig, _ chan time.Time) { r.must(r.Load(r.save())) }, Reset, 2},
		"the end of the time": {func(r *rig, over chan time.Time) {
			changed := r.next()
			over <- time.Time{}
			<-changed
			r.LetGo()
		}, Reset, 2},
		"another try after that": {func(r *rig, over chan time.Time) {
			changed := r.next()
			over <- time.Time{}
			<-changed
			r.GoOn()
			r.LetGo()
		}, Hold, 3},
	} {
		t.Run(name, func(t *testing.T) {
			r := start(t)
			r.LetGo()
			r.wants(Hold, 1)
			if held(r, true); !r.Goes() || r.Status().Pushing {
				t.Error("it is held for something else")
			}
			c.does(r, <-r.alarms)
			r.wants(c.order, c.number)
			if held(r, c.order == Hold); r.Goes() != (name == "nothing yet" || name == "another try after that") {
				t.Errorf("held for that: %t", r.Goes())
			}
		})
	}
}

// The time of one that is over ends at the moment of another order, which stands.
func TestLetGoAtTheEndOfItsTime(t *testing.T) {
	r := start(t)
	r.LetGo()
	another := r.next()
	r.open()
	r.keeps(another)
	r.wants(Hold, 2)
	if r.stays {
		t.Error("the computer is taken for one that did not let go")
	}
}

// Who waits already is not told to, and the hold for a push does not end by the card's being another.
func TestLetGoOfAComputerThatWaits(t *testing.T) {
	for name, c := range map[string]struct {
		before func(*rig)
		order  string
		number uint64
	}{
		"for a push":  {func(r *rig) { r.open() }, Hold, 1},
		"for another": {func(r *rig) { r.pushes([]byte("no such stream at all....")) }, Hold, 1},
		"for files":   {func(r *rig) { r.pushes(append(stream(), 'x')) }, Boot, 2},
	} {
		r := start(t)
		c.before(r)
		r.LetGo()
		if r.Goes() {
			t.Error(name)
		}
		r.GoOn()
		r.wants(c.order, c.number)
		if _, held := r.Last(); !held {
			t.Errorf("%s: it is not held", name)
		}
	}
	r := newRig(t)
	r.Close()
	if r.LetGo(); r.last().Number != 0 {
		t.Error("there is an order after the end")
	}
}

// Pushes, power cycles, snapshots and the card's being another at once leave a computer that is held for a push or not at all.
func TestLetGoAmongOthers(t *testing.T) {
	r := start(t)
	saved := r.save()
	var all sync.WaitGroup
	for _, does := range []func(){
		r.LetGo, r.GoOn, r.PowerCycle, func() { r.pushes(append(stream(), 'x')) }, func() { _ = r.Load(saved) },
		func() { r.Goes(); r.Last() }, func() { r.Detach(); r.Attach(nil) },
		func() {
			select {
			case over := <-r.alarms:
				select {
				case over <- time.Time{}:
				default:
				}
			default:
			}
		},
	} {
		all.Go(func() {
			for range 200 {
				does()
			}
		})
	}
	ended := make(chan struct{})
	go func() { all.Wait(); close(ended) }()
	for on := true; on; { // whoever asks for an alarm waits for room
		select {
		case <-r.alarms:
		case <-ended:
			on = false
		}
	}
	r.GoOn()
	if o := r.last(); r.Goes() {
		t.Errorf("%+v is for ever", o)
	}
}

// Whoever is late with an order's files has not got those of the next.
func TestFilesOfAnOlderOrder(t *testing.T) {
	r := start(t)
	r.pushes(append(stream(), 'x'))
	var old []*File
	for _, name := range []string{Kernel, Initramfs} {
		f, is := r.File(2, name)
		if !is {
			t.Fatal("no file")
		}
		_, err := io.ReadFull(f, make([]byte, f.Size()))
		r.must(err)
		old = append(old, f)
	}
	r.pushes(append(stream(), 'x'))
	for _, f := range old {
		if n, err := f.Read(make([]byte, 1)); n != 0 || err == nil {
			t.Error(n, err)
		}
	}
	r.PowerCycle()
	r.wants(Reset, 5)
}

func TestFallOff(t *testing.T) {
	r := start(t)
	r.FallOff()
	r.put(resetControl, resetKey)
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
	r.Quiesce()
	r.FallOff()
	if r.Detach(); r.Attached() || r.Status().Attached {
		t.Error("a machine has it still")
	}
	r.now += time.Second
	if r.Attach(&vfiouser.Host{}); !r.Attached() || r.get(scratch1) != 1 || r.get(uptime) != ticksPerSec {
		t.Error("it is not on the bus as it was")
	}
	r.pushes(stream())
	r.rings()
	r.wants(Boot, 2)
}

func TestSavedForm(t *testing.T) { savedtest.Is(t, stateVersion, saved{}, nil) }

func (r *rig) save() []byte {
	r.t.Helper()
	b, err := r.Save()
	r.must(err)
	if size := r.StateSize(); size < uint64(len(b)) {
		r.t.Errorf("%d bytes were announced, and %d came", size, len(b))
	}
	return b
}

func TestSnapshot(t *testing.T) {
	r, o := start(t), start(t)
	r.Write(config, 4, []byte{2, 0})
	r.put(scratch1, 5)
	r.put(bootData, 1)
	r.now += time.Minute
	message := tmfifo.Append(nil, tmfifo.Console, []byte("half of it"))
	r.words(toComputer, message[:16])
	r.Type(bytes.Repeat([]byte("x"), 2*maxWaiting))
	r.SetLink(3, 0)
	r.must(o.Load(r.save()))
	b := make([]byte, 2)
	o.Read(config, 4, b)
	if b[0] != 2 || o.get(scratch1) != 5 || o.get(bootCount) != 1 || o.get(uptime) != 60*ticksPerSec || o.speed != 3 ||
		!bytes.Equal(o.out, r.out) {
		t.Error("another function is there")
	}
	if o.words(toComputer, message[16:]); o.screen.String() != "half of it" {
		t.Errorf("%q", o.screen)
	}
	if o.last().Number != 0 {
		t.Error("there is an order")
	}
	r.FallOff()
	if r.must(o.Load(r.save())); o.get(scratch1) != 1<<64-1 {
		t.Error("it is on the bus")
	}
}

// Words are dropped after a snapshot in a push only while its driver has not ended it.
func TestSnapshotAtTheEndOfAPush(t *testing.T) {
	for closed, want := range map[bool]uint64{false: 0, true: 1} {
		r, o := start(t), start(t)
		r.open()
		r.words(bootData, stream())
		if closed {
			r.shut(nil)
		}
		r.must(o.Load(r.save()))
		if o.put(bootData, 1); o.get(bootCount) != want {
			t.Errorf("ended %t, and %d words wait", closed, o.get(bootCount))
		}
	}
}

// A stream that was on its way does not survive, whatever its machine still writes of it, and the computer is held.
func TestSnapshotInAPush(t *testing.T) {
	r, o := start(t), start(t)
	r.open()
	r.words(bootData, stream()[:64])
	b := r.save()
	r.must(o.Load(b))
	o.shut(o.words(bootData, stream()[64:]))
	o.wants(Hold, 1)
	if s := o.Status(); s.Pushing || !strings.Contains(s.Refused, "snapshot") || !strings.Contains(o.log.String(), s.Refused) {
		t.Errorf("%+v", s)
	}
	r.must(r.Load(b)) // while its own is on its way too
	if r.wants(Hold, 2); r.Status().Pushing {
		t.Error("the stream goes on")
	}
	r.pushes(append(stream(), 'x'))
	r.wants(Boot, 4)

	r.takes(4)
	before := r.save()
	r.open()
	r.must(r.Load(before))
	if r.wants(Reset, 6); r.Status().Pushing || !strings.Contains(r.Status().Refused, "snapshot") {
		t.Error("the stream goes on in a machine that knows of none")
	}
}

// A snapshot that knows of no hold ends one, as nobody in that machine would.
func TestSnapshotOfBeforeAPush(t *testing.T) {
	for name, c := range map[string]struct {
		since  func(*rig)
		order  string
		number uint64
	}{
		"nothing":            {func(*rig) {}, "", 0},
		"a push on its way":  {func(r *rig) { r.open() }, Reset, 2},
		"a refused one":      {func(r *rig) { r.pushes([]byte("no such stream at all....")) }, Reset, 2},
		"one at its end":     {func(r *rig) { r.pushes(stream()) }, Reset, 3},
		"files that wait":    {func(r *rig) { r.pushes(append(stream(), 'x')) }, Reset, 3},
		"files that went":    {func(r *rig) { r.pushes(append(stream(), 'x')); r.takes(2) }, Boot, 2},
		"a reset of its own": {func(r *rig) { r.put(resetControl, resetKey) }, Reset, 1},
	} {
		r := start(t)
		before := r.save()
		c.since(r)
		r.must(r.Load(before))
		r.wants(c.order, c.number)
		if _, held := r.Last(); held || r.Status().Pushing || r.get(bootControl) != bootDisk {
			t.Errorf("%s: it is held", name)
		}
	}
}

func TestStatesThatDoNotFit(t *testing.T) {
	r := start(t)
	r.put(scratch1, 5)
	b := r.save()
	of := func(change func(*saved)) []byte {
		var s saved
		r.must(state.Decode(b, stateVersion, &s))
		change(&s)
		b, err := state.Encode(stateVersion, s)
		r.must(err)
		return b
	}
	older := bytes.Clone(b)
	state.Seal(older, stateVersion+1)
	for name, b := range map[string][]byte{
		"cut short":             b[:len(b)/2],
		"another version":       older,
		"too much waits":        of(func(s *saved) { s.Out = make([]byte, maxWaiting+8) }),
		"half a word waits":     of(func(s *saved) { s.Out = make([]byte, 4) }),
		"no message is halfway": of(func(s *saved) { s.In = make([]byte, 8) }),
		"half a word came":      of(func(s *saved) { s.In = make([]byte, 4) }),
		"no such place":         of(func(s *saved) { s.Registers.LogIndex = logWords }),
		"a FIFO too long":       of(func(s *saved) { s.Registers.Fifo = make([]uint64, bootWords+1) }),
		"a message too long":    of(func(s *saved) { s.Registers.Said = make([]uint64, logWords) }),
		"a link too fast":       of(func(s *saved) { s.Speed = 6 }),
		"a link too wide":       of(func(s *saved) { s.Width = 32 }),
	} {
		if err := r.Load(b); !errors.Is(err, state.Err) || r.get(scratch1) != 5 {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// FuzzLoad has a state as it may be on a disk, and then one whose checksum fits whatever is in it.
func FuzzLoad(f *testing.F) {
	r := start(f)
	f.Add(r.save())
	r.open()
	r.Type([]byte("text"))
	f.Add(r.save())
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < state.Head {
			b = make([]byte, state.Head)
		}
		_ = r.Load(b)
		state.Seal(b, stateVersion)
		_ = r.Load(b)
		r.get(toServer)
		r.shown()
		r.put(bootData, 1)
		if _, err := r.Save(); err != nil {
			t.Fatal(err)
		}
	})
}

// FuzzReport has the computer write whatever it wants. The driver finds plain text, and something if there was any.
func FuzzReport(f *testing.F) {
	r := start(f)
	f.Add([]byte("INFO one\nERR two\n\nthree"), false)
	f.Add(bytes.Repeat([]byte("WARN \xff"), 300), true)
	f.Fuzz(func(t *testing.T, b []byte, taken bool) {
		r.put(resetControl, resetKey)
		if taken {
			r.get(semaphore)
		}
		some := false
		for line := range bytes.SplitSeq(b, []byte("\n")) {
			r.Report(line)
			if s := string(line); s != "" && s != "INFO " && s != "WARN " && s != "ERR " {
				some = true
			}
		}
		r.put(semaphore, 0)
		got := r.shown()
		odd := func(c rune) bool { return (c < ' ' || c > '~') && c != '\n' }
		if some == (got == "") || strings.ContainsFunc(got, odd) {
			t.Fatalf("%q ends as %q", b, got)
		}
		if n := r.get(logIndex); n >= logWords {
			t.Fatal(n)
		}
	})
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
		if r.pushes(append(stream(), 'x')); r.last().Name != Boot {
			t.Fatalf("%+v", r.Status())
		}
	})
}
