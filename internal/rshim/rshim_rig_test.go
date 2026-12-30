// SPDX-License-Identifier: Apache-2.0

package rshim

import (
	"bytes"
	"hash/crc32"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/pcie/configspace"
	"github.com/sineferro/libhootl/pcie/vfiouser"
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
	clock  *clock.Driven
	ticks  chan time.Time
	alarms chan chan time.Time // each that was asked for
	direct bool
}

// byHand is a clock whose timers the test rings, on channels without room, so that whoever rings knows that it was heard.
type byHand struct {
	*clock.Driven
	ticks  chan time.Time
	alarms chan chan time.Time
}

func (c byHand) After(d time.Duration) <-chan time.Time {
	if d == lookEvery {
		return c.ticks
	}
	ring := make(chan time.Time)
	c.alarms <- ring
	return ring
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
		ticks: make(chan time.Time), alarms: make(chan chan time.Time, 16),
		clock: clock.NewDriven(time.Unix(0, 0))}
	r.Device = New(Config{
		PCI:  configspace.Description{SubsystemVendor: 0x15b3, Subsystem: 7, Revision: 1, Speed: 5, Width: 16},
		Card: func() (string, bool) { return "SIM-BF3-1E", r.direct },
		Dir:  t.TempDir(), Wire: r.cable, Console: r.screen,
		Clock: byHand{r.clock, r.ticks, r.alarms},
		Log:   slog.New(slog.NewTextHandler(r.log, &slog.HandlerOptions{Level: slog.LevelDebug})),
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

// open begins a push as the driver does, with a reset of the computer.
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

// begins has the driver in the midst of a push.
func (r *rig) begins() {
	r.open()
	r.words(bootData, stream()[:64])
}

// boots pushes a whole stream with a last word behind it, so that the computer starts from it at once.
func (r *rig) boots() { r.pushes(append(stream(), 'x')) }

// fails pushes what is refused.
func (r *rig) fails() { r.pushes([]byte("no such stream at all....")) }

// resets has the driver reset the computer.
func (r *rig) resets() { r.put(resetControl, resetKey) }

// changes gives the function to another machine.
func (r *rig) changes() {
	r.Detach()
	r.Attach(&vfiouser.Host{})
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
