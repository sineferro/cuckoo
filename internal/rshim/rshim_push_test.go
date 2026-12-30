// SPDX-License-Identifier: Apache-2.0

package rshim

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
)

// The files of a stream have no name, so that nobody would see one that stays open.
func TestFilesAreClosed(t *testing.T) {
	for name, c := range map[string]struct {
		whole bool
		ends  func(*rig)
	}{
		"another reset":           {false, (*rig).resets},
		"a mistake":               {false, func(r *rig) { r.words(bootData, make([]byte, 24)) }},
		"the end of the program":  {false, func(r *rig) { r.Close() }},
		"another order":           {true, (*rig).resets},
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
	r.resets()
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
	r.boots()
	r.wants(Boot, 2)
}

func TestAPushThatIsCutOff(t *testing.T) {
	for name, cut := range map[string]func(*rig){
		"the server's machine has gone": func(r *rig) { r.Detach() },
		"the card fell off the bus":     func(r *rig) { r.FallOff() },
	} {
		r := start(t)
		r.begins()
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
		"after a reset": {(*rig).resets, Order{1, Reset, ""}, Order{1, Reset, ""}, false, false},
		"in a push": {(*rig).begins,
			Order{2, Reset, ""}, Order{1, Hold, ""}, true, false},
		"after a refused stream": {(*rig).fails,
			Order{2, Reset, ""}, Order{1, Hold, ""}, true, false},
		"before the last word": {func(r *rig) { r.pushes(stream()) }, Order{2, Reset, ""}, Order{2, Boot, "quiet"}, true, true},
		"before the files went": {func(r *rig) { r.boots(); r.takesPart(2) },
			Order{3, Reset, ""}, Order{2, Boot, "quiet"}, true, true},
		"after they did": {func(r *rig) { r.boots(); r.takes(2) },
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
				r.changes()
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
			r.boots()
			if r.last().Name != Boot {
				t.Errorf("the next push: %+v", r.last())
			}
		})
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
	r.clock.Advance(lateWordIn)
	for range 2 {
		r.put(bootData, 1)
	}
	if log, card := said(r); log != 1 || card != 1 {
		t.Errorf("%d and %d warnings: %s", log, card, r.log)
	}
	r.wants(Boot, 2)
	for name, does := range map[string]func(*rig){
		"long after":     func(r *rig) { r.clock.Advance(lateWordIn + 1) },
		"after a reset":  (*rig).resets,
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
	r.boots()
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
				r.changes()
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
	r.boots()
	r.wants(Hold, 1)
	if s := r.Status(); s.Pushing || !strings.Contains(s.Refused, "cannot keep it") || strings.Contains(s.Refused, r.Dir) {
		t.Errorf("%+v", s)
	}
}

// Whoever is late with an order's files has not got those of the next.
func TestFilesOfAnOlderOrder(t *testing.T) {
	r := start(t)
	r.boots()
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
	r.boots()
	for _, f := range old {
		if n, err := f.Read(make([]byte, 1)); n != 0 || err == nil {
			t.Error(n, err)
		}
	}
	r.PowerCycle()
	r.wants(Reset, 5)
}
