// SPDX-License-Identifier: Apache-2.0

package rshim

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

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

// A script that waits for the end of its push finds the reason in the log of a card that has new power.
func TestPowerIsLostInTheLog(t *testing.T) {
	r := start(t)
	r.begins()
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
		"another machine": {(*rig).changes, "0[0]: before\n0[0]: meanwhile\n"},
		"of the computer": {(*rig).resets, ""},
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

// FuzzReport has the computer write whatever it wants. The driver finds plain text, and something if there was any.
func FuzzReport(f *testing.F) {
	r := start(f)
	f.Add([]byte("INFO one\nERR two\n\nthree"), false)
	f.Add(bytes.Repeat([]byte("WARN \xff"), 300), true)
	f.Fuzz(func(t *testing.T, b []byte, taken bool) {
		r.resets()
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
