// SPDX-License-Identifier: Apache-2.0

package tmfifo

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// feed gives a decoder whole words, and has each message as its kind and its text.
func feed(d *Decoder, b []byte) (all []string) {
	for word := range slices.Chunk(b, Word) {
		if kind, payload, ends := d.Word([Word]byte(word)); ends {
			all = append(all, fmt.Sprintf("%d %s", kind, payload))
		}
	}
	return all
}

func TestAppend(t *testing.T) {
	for _, c := range []struct {
		kind       Kind
		text, want string
	}{
		{Console, "hi", "03000200000000fb 6869000000000000"},
		{Net, "12345678", "01000800000000f7 3132333435363738"},
		{Net, "", "01000000000000ff"},
	} {
		got := Append([]byte{0xaa}, c.kind, []byte(c.text))
		if want := "aa" + strings.ReplaceAll(c.want, " ", ""); hex.EncodeToString(got) != want {
			t.Errorf("%q: %x, not %s", c.text, got, want)
		}
		if len(got) != 1+Size(len(c.text)) {
			t.Errorf("%q has %d bytes", c.text, len(got))
		}
	}
}

func TestDecoder(t *testing.T) {
	long := strings.Repeat("x", 300)
	head := func(all ...byte) []byte { return append(all, make([]byte, Word-len(all))...) }
	text := Append(nil, Console, []byte("text"))
	for name, c := range map[string]struct {
		in   []byte
		want []string
	}{
		"two":              {append(Append(nil, Net, []byte("a frame")), text...), []string{"1 a frame", "3 text"}},
		"a whole word":     {Append(nil, Net, []byte("12345678")), []string{"1 12345678"}},
		"a long one":       {Append(nil, Net, []byte(long)), []string{"1 " + long}},
		"without a sum":    {append(head(3, 0, 2), head('o', 'k')...), []string{"3 ok"}},
		"a wrong sum":      {append([]byte{3, 0, 8, 0, 0, 0, 0, 1}, text...), []string{"3 text"}},
		"nothing in it":    {append(bytes.Repeat(Append(nil, Net, nil), 253), text...), []string{"3 text"}},
		"of the link":      {append(head(0xfd, 0, 0, 0, 0, 0, 0, 3), text...), []string{"3 text"}},
		"no such kind":     {append(head(2, 0, 4), text...), []string{"3 text"}},
		"the longest":      {Append(nil, Console, make([]byte, MaxText)), []string{"3 " + string(make([]byte, MaxText))}},
		"a frame too long": {append(head(1, (MaxFrame+1)>>8, (MaxFrame+1)&0xff), text...), []string{"3 text"}},
		"text too long":    {append(head(3, 0x10, 1), text...), []string{"3 text"}},
	} {
		if got := feed(&Decoder{}, c.in); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestPartial(t *testing.T) {
	message := Append(nil, Console, []byte("a text of three words"))
	var one, other Decoder
	if got := feed(&one, message[:2*Word]); got != nil || !bytes.Equal(one.Partial(), message[:2*Word]) {
		t.Errorf("%q, %x", got, one.Partial())
	}
	feed(&other, one.Partial())
	if got := feed(&other, message[2*Word:]); len(got) != 1 || got[0] != "3 a text of three words" || len(other.Partial()) != 0 {
		t.Errorf("%q, %x", got, other.Partial())
	}
}

// Whatever comes, no more is kept than one message, and what goes out next to it is understood.
func FuzzDecoder(f *testing.F) {
	f.Add(Append(Append(nil, Net, []byte("a frame")), Console, []byte("text")))
	f.Add([]byte{3, 0xff, 0xff, 0, 0, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8})
	f.Fuzz(func(t *testing.T, b []byte) {
		var d Decoder
		b = b[:len(b)/Word*Word]
		for word := range slices.Chunk(b, Word) {
			kind, payload, ends := d.Word([Word]byte(word))
			if ends && (len(payload) == 0 || len(payload) > kind.longest()) {
				t.Fatalf("a message of %d with %d bytes", kind, len(payload))
			}
			if len(d.Partial()) > Size(MaxText)-Word {
				t.Fatalf("%d bytes are kept", len(d.Partial()))
			}
		}
		if len(d.Partial()) > 0 {
			d = Decoder{}
		}
		if got := feed(&d, Append(nil, Net, []byte("next"))); len(got) != 1 || got[0] != "1 next" {
			t.Fatalf("%q", got)
		}
	})
}
