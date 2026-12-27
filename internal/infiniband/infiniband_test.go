// SPDX-License-Identifier: Apache-2.0

package infiniband

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"reflect"
	"strings"
	"testing"
)

const guid = 0x0200000300000001

func wrap(r *Route, packet string) []byte {
	b := append(make([]byte, Room, Room+len(packet)+Behind), packet...)
	return r.Wrap(b, guid)
}

const packet = "\x64\x40\xff\xffbase-hdrdata"

func TestLocal(t *testing.T) {
	r := Route{To: 0x1234, From: 0x5678, Level: 5}
	b := wrap(&r, packet)
	want := "1234" + "00" + "52" + "5678" + "0007" + hex.EncodeToString([]byte(packet)) + "00000000" + "0200000300000001"
	if got := hex.EncodeToString(b); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	p, known := Parse(b)
	if !known || !reflect.DeepEqual(p.Route, r) || string(p.Payload) != packet || p.Header != nil || p.Command != 0 {
		t.Errorf("%v %+v", known, p)
	}
	r = Route{To: Permissive, From: Permissive, Managed: true}
	if b = wrap(&r, packet); b[2] != 0xf0 {
		t.Errorf("the lane is %#x", b[2])
	}
	if p, _ := Parse(b); !p.Managed {
		t.Error("the lane is not seen")
	}
}

func TestGlobal(t *testing.T) {
	g := Global{From: Address{0: 0xfe, 15: 1}, To: Address{0: 0xff, 15: 2}, Class: 0x81, Hops: 7, Flow: 0xabcde}
	r := Route{To: 0xc001, From: 3, Global: &g}
	b := wrap(&r, packet)
	if want := "c001000300030011" + "681abcde" + "00141b07"; !strings.HasPrefix(hex.EncodeToString(b), want) {
		t.Errorf("got  %x\nwant %s", b[:16], want)
	}
	p, known := Parse(b)
	if !known || !reflect.DeepEqual(p.Route, r) || string(p.Payload) != packet || !bytes.Equal(p.Header, b[8:48]) {
		t.Errorf("%v %+v", known, p)
	}
}

func TestLink(t *testing.T) {
	b := Link(Shutdown, guid)
	if got := hex.EncodeToString(b); got != "ffff0000ffff000300000005"+"0200000300000001" {
		t.Error(got)
	}
	if p, known := Parse(b); !known || p.Command != Shutdown {
		t.Errorf("%v %+v", known, p)
	}
}

func TestWhatIsNone(t *testing.T) {
	good := wrap(&Route{To: 1, From: 2}, packet)
	change := func(at int, v byte) []byte {
		b := bytes.Clone(good)
		b[at] = v
		return b
	}
	none := append(bytes.Clone(good[:8]), good[len(good)-8:]...)
	none[3], none[7] = 0, 2
	short := append(bytes.Clone(good[:20]), good[len(good)-8:]...)
	short[7] = 5
	for name, b := range map[string][]byte{
		"nothing": nil, "less than it says": good[1:], "another version": change(2, 1), "raw": change(3, 1),
		"a part of the global header": change(3, 3), "a long command": change(3, 0), "no command": none,
		"no such command": Link(6, guid), "command 0": Link(0, guid), "no base header": short,
	} {
		if p, known := Parse(b); known {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

// The switch's side of the format has the same file, and the sum is to have who changes it here think of the one there.
func TestDatagramsThatBothSidesHave(t *testing.T) {
	const sum = "6186d3331f18a525c9f7d1aa354ab20b82037924ecf6b9e3a81e44c490e02684"
	file, err := os.ReadFile("testdata/datagrams.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(file)); got != sum {
		t.Errorf("the file has the sum %s: it needs to be the same on both sides", got)
	}
	kinds := map[string]int{}
	for record := range strings.SplitSeq(string(file), "\n\n") {
		of := map[string]string{}
		for line := range strings.Lines(record) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), ": ")
			of[key] += value
		}
		name, is := of["name"], of["is"]
		if name == "" {
			continue // the comment at the top
		}
		b, err := hex.DecodeString(of["hex"])
		if err != nil {
			t.Fatal(name, err)
		}
		kind, _, _ := strings.Cut(is, " ")
		kinds[kind]++
		p, known := Parse(b)
		sender := be.Uint64(b[len(b)-guidSize:])
		got, again := "none", b
		switch {
		case p.Version != Version:
			got = "another version"
		case !known:
		case p.Command == Waits || p.Command == Credit:
			got = fmt.Sprintf("command %x bytes %016x guid %016x", uint32(p.Command), p.Total, sender)
			again = Total(p.Command, p.Total, sender)
		case p.Command != 0:
			got = fmt.Sprintf("command %x guid %016x", uint32(p.Command), sender)
			again = Link(p.Command, sender)
		default:
			got = fmt.Sprintf("packet to %04x from %04x key %04x pair %06x guid %016x", p.To, p.From, be.Uint16(p.Payload[2:]),
				be.Uint32(p.Payload[4:]), sender)
			room := append(make([]byte, Room, Room+len(p.Payload)+Behind), p.Payload...)
			again = p.Wrap(room, sender)
			want := uint64(len(b) - guidSize)
			if be.Uint32(p.Payload[4:])&(1<<24-1) <= 1 {
				want = 0
			}
			if got := Counted(b); got != want {
				t.Errorf("%s: it counts %d bytes, not %d", name, got, want)
			}
			if got := Size(p.Global != nil, len(p.Payload)); got != uint64(len(b)-guidSize) {
				t.Errorf("%s: it has %d bytes, not %d", name, got, len(b)-guidSize)
			}
		}
		if got != is {
			t.Errorf("%s: it is %q, want %q", name, got, is)
		}
		if !bytes.Equal(again, b) {
			t.Errorf("%s: it is written as\n%x, want\n%x", name, again, b)
		}
	}
	if want := map[string]int{"command": 8, "packet": 5, "another": 2, "none": 8}; !maps.Equal(kinds, want) {
		t.Errorf("the file has %v, want %v", kinds, want)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(Link(Connect, guid))
	f.Add(wrap(&Route{To: 1}, packet))
	f.Add(wrap(&Route{To: 1, Global: &Global{}}, packet))
	f.Add(Total(Waits, 1<<40, guid))
	f.Add(Total(Credit, NoLimit, guid))
	f.Add(Link(Credit, guid))
	f.Fuzz(func(t *testing.T, b []byte) {
		p, known := Parse(b)
		if !known {
			return
		}
		if p.Command != 0 {
			again, sender := Link(p.Command, be.Uint64(b[len(b)-guidSize:])), b[len(b)-guidSize:]
			if p.Command >= Waits {
				again = Total(p.Command, p.Total, be.Uint64(sender))
			}
			if q, known := Parse(again); !known || q.Command != p.Command || q.Total != p.Total || len(again) != len(b) {
				t.Errorf("%+v is %+v", p, q)
			}
			return
		}
		again, known := Parse(wrap(&p.Route, string(p.Payload)))
		if !known || !reflect.DeepEqual(again.Route, p.Route) || !bytes.Equal(again.Payload, p.Payload) {
			t.Errorf("%+v is %+v", p, again)
		}
	})
}
