// SPDX-License-Identifier: Apache-2.0

package offload

import (
	"bytes"
	"slices"
	"testing"

	"github.com/sineferro/cuckoo/internal/steering"
)

// plain sums words one by one, as the definition has it.
func plain(b []byte) uint16 {
	var s uint32
	for i, v := range b {
		s += uint32(v) << (8 * (1 - i&1))
		s = s>>16 + s&0xffff
	}
	return uint16(s)
}

func TestSum(t *testing.T) {
	b := make([]byte, 67)
	for i := range b {
		b[i] = byte(255 - i*7)
	}
	for n := range b {
		if got := fold(sum(0, b[:n])); got != plain(b[:n]) {
			t.Fatalf("%d bytes: %#x, want %#x", n, got, plain(b[:n]))
		}
	}
	ones := bytes.Repeat([]byte{0xff}, 40)
	if got := fold(sum(1, ones)); got != 1 {
		t.Errorf("carries: %#x", got)
	}
}

func frame(version int, protocol byte, tagged bool, data []byte) []byte {
	f := make([]byte, 12)
	if tagged {
		f = append(f, 0x81, 0, 0, 5)
	}
	l4 := append(make([]byte, map[byte]int{steering.TCP: 20, steering.UDP: 8}[protocol]), data...)
	be.PutUint16(l4, 1000)
	be.PutUint16(l4[2:], 2000)
	if protocol == steering.TCP {
		be.PutUint32(l4[4:], 0xfffffff0)
		l4[12], l4[13] = 5<<4, 0x80|0x10|0x8|0x1
	} else {
		be.PutUint16(l4[4:], uint16(len(l4)))
	}
	if version == 4 {
		f = append(f, 8, 0, 0x45, 0, 0, 0, 0xff, 0xff, 0x40, 0, 64, protocol, 0, 0, 10, 0, 0, 1, 10, 0, 0, 2)
		be.PutUint16(f[len(f)-18:], uint16(20+len(l4)))
	} else {
		f = append(f, 0x86, 0xdd, 0x60, 0, 0, 0, 0, 0, protocol, 64)
		be.PutUint16(f[len(f)-4:], uint16(len(l4)))
		f = append(f, bytes.Repeat([]byte{0xfd}, 32)...)
	}
	return append(f, l4...)
}

func TestFillAndCheck(t *testing.T) {
	for _, version := range []int{4, 6} {
		for _, protocol := range []byte{steering.TCP, steering.UDP} {
			// Padding is not of the packet.
			f := append(frame(version, protocol, version == 6, []byte("some odd data")), 0xaa, 0xaa)
			p := steering.Parse(f)
			none := version == 4 && protocol == steering.UDP // which is right too
			if c := Check(&p); c.Transport != none || c.Network != (version == 6) {
				t.Errorf("IPv%d, %d: right before they are written: %+v", version, protocol, c)
			}
			Fill(&p, true, true)
			c := Check(&p)
			if !c.Network || !c.Transport || c.Sum != plain(f[p.Network:p.End]) {
				t.Errorf("IPv%d, %d: %+v, sum %#x", version, protocol, c, plain(f[p.Network:p.End]))
			}
			f[p.End-1] ^= 1
			if c := Check(&p); !c.Network || c.Transport {
				t.Errorf("IPv%d, %d: damage is not seen: %+v", version, protocol, c)
			}
		}
	}
	// The data are chosen so that the sum is 0, which UDP writes as all ones.
	f := frame(4, steering.UDP, false, []byte{0, 0})
	p := steering.Parse(f)
	Fill(&p, false, true)
	copy(f[p.L4+8:], f[p.L4+6:p.L4+8])
	if Fill(&p, false, true); be.Uint16(f[p.L4+6:]) != 0xffff || be.Uint16(f[p.Network+10:]) != 0 {
		t.Errorf("%x", f[p.Network:])
	}
	be.PutUint16(f[p.L4+6:], 0)
	if !Check(&p).Transport {
		t.Error("UDP without a checksum is right")
	}
	arp := steering.Parse(make([]byte, 60))
	if c := Check(&arp); c != (Checked{}) {
		t.Error("no IP", c)
	}
}

// The headers of options are of 8 and of 16 bytes.
func TestBehindOtherHeaders(t *testing.T) {
	data := make([]byte, 100*48)
	f := frame(6, steering.TCP, false, data)
	f[20] = 0
	f = slices.Insert(f, 54, append([]byte{60, 0, 1, 4, 0, 0, 0, 0, steering.TCP, 1}, make([]byte, 14)...)...)
	be.PutUint16(f[18:], uint16(len(f)-54))
	p := steering.Parse(f)
	if !Fill(&p, true, true) || !Check(&p).Transport {
		t.Error("no checksum")
	}
	pieces := 0
	if !Segment(f, len(f)-len(data), 48, true, true, func(f []byte) {
		p := steering.Parse(f)
		if !Check(&p).Transport || p.End != len(f) {
			t.Errorf("piece %d: %x", pieces, f)
		}
		pieces++
	}) || pieces != 100 {
		t.Errorf("%d pieces", pieces)
	}
	arp := steering.Parse(make([]byte, 60))
	if Fill(&arp, true, true) || !Fill(&arp, true, false) {
		t.Error("tells wrongly what it has done")
	}
}

func TestSegment(t *testing.T) {
	data := make([]byte, 2500)
	for i := range data {
		data[i] = byte(i * 13)
	}
	for _, version := range []int{4, 6} {
		for _, protocol := range []byte{steering.TCP, steering.UDP} {
			whole := frame(version, protocol, version == 4, data)
			header := len(whole) - len(data)
			be.PutUint16(whole[steering.Parse(whole).Network+2:], 0) // for one of IPv4 or none of them
			var got []byte
			var pieces int
			ok := Segment(whole, header, 1000, true, true, func(f []byte) {
				p := steering.Parse(slices.Clone(f))
				if c := Check(&p); !c.Network || !c.Transport || p.End != len(f) {
					t.Errorf("IPv%d, %d, piece %d: %+v", version, protocol, pieces, c)
				}
				if version == 4 && be.Uint16(f[p.Network+4:]) != 0xffff+uint16(pieces) {
					t.Error("identification", f[p.Network+4:][:2])
				}
				l4 := f[p.L4:]
				if protocol == steering.TCP {
					flags := []byte{0x90, 0x10, 0x19}[pieces]
					if be.Uint32(l4[4:]) != 0xfffffff0+uint32(len(got)) || l4[13] != flags {
						t.Errorf("piece %d: %x", pieces, l4[:20])
					}
				} else if int(be.Uint16(l4[4:])) != len(l4) {
					t.Errorf("piece %d: %x", pieces, l4[:8])
				}
				got = append(got, f[header:]...)
				pieces++
			})
			if !ok || pieces != 3 || !bytes.Equal(got, data) {
				t.Errorf("IPv%d, %d: %v, %d pieces", version, protocol, ok, pieces)
			}
		}
	}
	whole := frame(4, steering.TCP, false, data)
	for name, c := range map[string]struct {
		frame        []byte
		header, size int
	}{
		"no size":          {whole, 54, 0},
		"no header":        {whole, 0, 1000},
		"nothing else":     {whole[:54], 54, 1000},
		"too long a one":   {whole, len(whole) + 1, 1000},
		"half a header":    {whole, 34, 1000},
		"TCP's in part":    {whole, 53, 1000},
		"no IP":            {make([]byte, 2000), 54, 1000},
		"cut short":        {whole[:16], 16, 1000},
		"another version":  {slices.Concat(whole[:14], []byte{0x55}, whole[15:]), 54, 1000},
		"too many":         {append(slices.Clone(whole), make([]byte, MaxSegments)...), 54, 1},
		"neither protocol": {frame(4, 47, false, data), 54, 1000},
	} {
		if Segment(c.frame, c.header, c.size, true, true, func([]byte) { t.Error(name, "gives a piece") }) {
			t.Error(name)
		}
	}
}

// The length of a packet has 16 bits, in which IPv4 has its header too.
func TestSegmentsThatAreTooLong(t *testing.T) {
	const most = 1<<16 - 1
	for _, protocol := range []byte{steering.TCP, steering.UDP} {
		for version, ip := range map[int]int{4: 20, 6: 0} {
			whole := frame(version, protocol, false, make([]byte, 2*most))
			header := len(whole) - 2*most
			size := most - ip - steering.TransportSize(protocol)
			for size, fits := range map[int]bool{size: true, size + 1: false, size + 100: false} {
				pieces := 0
				ok := Segment(whole, header, size, true, true, func(f []byte) {
					if p := steering.Parse(f); p.End != len(f) {
						t.Errorf("IPv%d, %d, piece %d of %d bytes: its header says %d", version, protocol, pieces, len(f), p.End)
					}
					pieces++
				})
				if ok != fits || fits != (pieces == 3) {
					t.Errorf("IPv%d, %d, %d bytes in each: %v, %d pieces", version, protocol, size, ok, pieces)
				}
			}
		}
	}
	// Of one that is short enough before it is cut the size alone says nothing.
	short := frame(4, steering.TCP, false, make([]byte, 100))
	if !Segment(short, len(short)-100, most, true, true, func([]byte) {}) {
		t.Error("a short one")
	}
}

// The last piece may have less in it than any header of IPv6 takes.
func TestSegmentWithAShortEnd(t *testing.T) {
	for _, version := range []int{4, 6} {
		for _, c := range []struct{ data, size, want int }{{1005, 1000, 2}, {25, 5, 5}} {
			whole := frame(version, steering.UDP, false, make([]byte, c.data))
			pieces := 0
			ok := Segment(whole, len(whole)-c.data, c.size, true, true, func(f []byte) {
				if p := steering.Parse(f); p.L4 == 0 || p.End != len(f) || !Check(&p).Transport {
					t.Errorf("IPv%d, piece %d: %x", version, pieces, f)
				}
				pieces++
			})
			if !ok || pieces != c.want {
				t.Errorf("IPv%d: %v, %d pieces", version, ok, pieces)
			}
		}
	}
}

// FuzzFrames has any frame finished and cut, which then has to be right.
func FuzzFrames(f *testing.F) {
	for _, version := range []int{4, 6} {
		for _, protocol := range []byte{steering.TCP, steering.UDP} {
			f.Add(frame(version, protocol, version == 4, make([]byte, 100)), 74, 48)
		}
	}
	options := slices.Insert(frame(6, steering.UDP, false, make([]byte, 100)), 54, steering.UDP, 0, 1, 4, 0, 0, 0, 0)
	options[19], options[20] = 116, 0
	f.Add(options, 70, 48)
	f.Fuzz(func(t *testing.T, b []byte, header, size int) {
		right := func(b []byte) {
			if p := steering.Parse(b); p.L4 != 0 && !Check(&p).Transport {
				t.Errorf("a wrong checksum: %x", b)
			}
		}
		if len(b) > 1<<12 {
			return
		}
		Segment(b, header, size, true, true, func(piece []byte) {
			if p := steering.Parse(piece); p.L4 == 0 || p.End != len(piece) {
				t.Errorf("a piece with a wrong length: %x", piece)
			}
			right(piece)
		})
		p := steering.Parse(b)
		p.Key(0)
		if Fill(&p, true, true); p.End <= len(b) {
			right(b)
		}
	})
}
