// SPDX-License-Identifier: Apache-2.0

package rshim

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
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
	t.Cleanup(r.Close)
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
	r.put(watchdog, 0)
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
	return string(b)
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
	if r.now += 3 * time.Second; r.get(uptime) != 3*ticksPerSec {
		t.Error(r.get(uptime))
	}
	if r.PowerCycle(); r.get(uptime) != 0 {
		t.Error("it goes on over a power cycle")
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
		if got := r.shown(); !strings.Contains(got, "2[0]: the stream is refused: ") || !strings.Contains(got, c.why) {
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

// Where nobody waits for a stream the boot FIFO fills up, and shows it.
func TestTheBootFIFOIsFull(t *testing.T) {
	r := start(t)
	for n := range uint64(bootWords + 8) {
		if got := r.get(bootCount); got != min(n, bootWords) {
			t.Fatalf("%d words, and %d wait", n, got)
		}
		r.put(bootData, n)
	}
	r.pushes(append(stream(), 'x'))
	r.wants(Boot, 2)
}

func TestAPushThatIsCutOff(t *testing.T) {
	for name, cut := range map[string]func(*rig){
		"the server's machine has gone": func(r *rig) { r.Detach() },
		"the card's power was gone":     func(r *rig) { r.PowerCycle() },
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

func TestADirectoryThatIsGone(t *testing.T) {
	r := start(t)
	r.must(os.Remove(r.Dir))
	r.pushes(append(stream(), 'x'))
	r.wants(Hold, 1)
	if s := r.Status(); s.Pushing || !strings.Contains(s.Refused, "no room") || strings.Contains(s.Refused, r.Dir) {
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
	is("started", false)
	started := r.save()
	r.pushes([]byte("no such stream at all...."))
	is("refused", true)
	refused := r.save()
	r.put(resetControl, resetKey)
	is("reset again", false)

	for name, c := range map[string]struct {
		state []byte
		held  bool
	}{"a push": {pushing, true}, "a start": {started, false}, "a refused stream": {refused, true}} {
		r = start(t)
		r.must(r.Load(c.state))
		if is("a snapshot of "+name, c.held); (r.last() == Order{1, Hold, ""}) != c.held || r.Status().Pushing {
			t.Errorf("a snapshot of %s: %+v", name, r.last())
		}
	}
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
	if r.Attach(&vfiouser.Host{}); !r.Attached() || r.get(scratch1) != 0 {
		t.Error("it has not come back with its power")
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

	before := r.save()
	r.open()
	r.must(r.Load(before))
	if r.wants(Hold, 5); r.Status().Pushing || !strings.Contains(r.Status().Refused, "snapshot") {
		t.Error("the stream goes on in a machine that knows of none")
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
