// SPDX-License-Identifier: Apache-2.0

package roce

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

// Frames that Linux's own software has sent: a SEND of four bytes with a word over IPv4, and a datagram of seven over IPv6.
const (
	overIPv4 = "0200 0000 7101 0200 0000 7201 0800 4500 0030 4a6c 4000 4011 dc40 0a07 0002 0a07 0001 d789 12b7 001c 0000" +
		" 0500 ffff 0000 1b40 80ff fff6 0000 0002 0a69 87b4"
	overIPv6 = "0200 0000 7101 0200 0000 7201 86dd 6000 0000 0028 1140 fd07 0000 0000 0000 0000 0000 0000 0002 fd07 0000" +
		" 0000 0000 0000 0000 0000 0001 cb38 12b7 0028 0000 6410" +
		" ffff 0000 1ab7 005d 211e 1111 1111 0000 004f 7b7b 7b7b 7b7b 7b00 4d9b a517"
)

func frame(t testing.TB, s string) []byte {
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const macsAndType = 14

func TestFramesOfAnother(t *testing.T) {
	for _, c := range []struct {
		frame string
		first byte // of the packet
		size  int
	}{{overIPv4, 0x05, 16}, {overIPv6, 0x64, 28}} {
		b := frame(t, c.frame)
		packet, right := Unwrap(b[macsAndType:])
		if !right || len(packet) != c.size || packet[0] != c.first {
			t.Fatalf("%v: % x", right, packet)
		}
		for i := macsAndType; i < len(b); i++ {
			b[i] ^= 0x10
			_, right := Unwrap(b[macsAndType:])
			if may := changes(b[macsAndType-2:], i-macsAndType); right != may {
				t.Errorf("another byte %d: %v", i-macsAndType, right)
			}
			b[i] ^= 0x10
		}
	}
}

// changes tells which bytes a frame may arrive with that it did not leave with.
func changes(b []byte, i int) bool {
	if b[0] == 0x08 {
		return i == 1 || i == 8 || i == 10 || i == 11 || i == 26 || i == 27 || i == 32
	}
	return i >= 1 && i <= 3 || i == 7 || i == 46 || i == 47 || i == 52
}

// A frame made here is, but for what identifies a datagram of IPv4, the one that the other software has made.
func TestWrap(t *testing.T) {
	four := frame(t, overIPv4)
	six := frame(t, overIPv6)
	mapped := func(b []byte) (a Address) {
		a[10], a[11] = 0xff, 0xff
		copy(a[12:], b)
		return a
	}
	for _, c := range []struct {
		want []byte
		r    Route
		at   int // of the packet
	}{
		{four, Route{From: mapped(four[26:30]), To: mapped(four[30:34]), Hops: four[22]}, 42},
		{six, Route{From: Address(six[22:38]), To: Address(six[38:54]), Hops: six[21]}, 62},
	} {
		c.r.SourcePort = uint16(c.want[c.at-8])<<8 | uint16(c.want[c.at-7])
		copy(c.r.ToMAC[:], c.want)
		copy(c.r.FromMAC[:], c.want[6:])
		packet := c.want[c.at : len(c.want)-4]
		b := append(make([]byte, Room, 200), packet...)
		got := bytes.Clone(c.r.Wrap(b))
		if len(got) == len(four) { // the other software gives it a number, and flags as it likes
			if sum(got[14:34]) != 0xffff {
				t.Error("the header's checksum is wrong")
			}
			copy(got[18:20], c.want[18:20])
			copy(got[24:26], c.want[24:26])
			copy(got[len(got)-4:], c.want[len(got)-4:])
		}
		if !bytes.Equal(got, c.want) {
			t.Errorf("% x\nnot\n% x", got, c.want)
		}
		c.r.Tagged, c.r.Tag, c.r.Class, c.r.Flow = true, 0x6005, 0x68, 0x12345
		tagged := c.r.Wrap(append(make([]byte, Room, 200), packet...))
		if !bytes.Equal(tagged[12:16], []byte{0x81, 0, 0x60, 5}) || !bytes.Equal(tagged[16:18], c.want[12:14]) {
			t.Errorf("tagged % x", tagged[12:18])
		}
		if got, right := Unwrap(tagged[macsAndType+4:]); !right || !bytes.Equal(got, packet) {
			t.Errorf("%v: % x", right, got)
		}
		if ip := tagged[18:]; ip[0] == 0x45 && ip[1] != 0x68 ||
			ip[0]>>4 == 6 && !bytes.Equal(ip[:4], []byte{0x66, 0x81, 0x23, 0x45}) {
			t.Errorf("class and flow: % x", ip[:4])
		}
	}
}

func TestShort(t *testing.T) {
	for _, c := range []string{overIPv4, overIPv6} {
		b := frame(t, c)[macsAndType:]
		for n := range len(b) {
			if _, right := Unwrap(b[:n]); right {
				t.Errorf("%d bytes were taken", n)
			}
		}
	}
}

func FuzzUnwrap(f *testing.F) {
	f.Add(frame(f, overIPv4)[macsAndType:])
	f.Add(frame(f, overIPv6)[macsAndType:])
	f.Fuzz(func(t *testing.T, b []byte) {
		if packet, _ := Unwrap(b); len(packet) > len(b) {
			t.Error("longer than the whole")
		}
	})
}
