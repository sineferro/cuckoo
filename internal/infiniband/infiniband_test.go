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
	const sum = "3e94fbf190d53351cf86e35b9199e576cef428795382dd740c8ab7d8d3a59a3e"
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
		case p.Command != 0:
			got = fmt.Sprintf("command %x guid %016x", uint32(p.Command), sender)
			again = Link(p.Command, sender)
		default:
			got = fmt.Sprintf("packet to %04x from %04x key %04x pair %06x guid %016x", p.To, p.From, be.Uint16(p.Payload[2:]),
				be.Uint32(p.Payload[4:]), sender)
			room := append(make([]byte, Room, Room+len(p.Payload)+Behind), p.Payload...)
			again = p.Wrap(room, sender)
		}
		if got != is {
			t.Errorf("%s: it is %q, want %q", name, got, is)
		}
		if !bytes.Equal(again, b) {
			t.Errorf("%s: it is written as\n%x, want\n%x", name, again, b)
		}
	}
	if want := map[string]int{"command": 5, "packet": 5, "another": 2, "none": 5}; !maps.Equal(kinds, want) {
		t.Errorf("the file has %v, want %v", kinds, want)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(Link(Connect, guid))
	f.Add(wrap(&Route{To: 1}, packet))
	f.Add(wrap(&Route{To: 1, Global: &Global{}}, packet))
	f.Fuzz(func(t *testing.T, b []byte) {
		p, known := Parse(b)
		if !known || p.Command != 0 {
			return
		}
		again, known := Parse(wrap(&p.Route, string(p.Payload)))
		if !known || !reflect.DeepEqual(again.Route, p.Route) || !bytes.Equal(again.Payload, p.Payload) {
			t.Errorf("%+v is %+v", p, again)
		}
	})
}
