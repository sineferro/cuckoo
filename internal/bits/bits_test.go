// SPDX-License-Identifier: Apache-2.0

package bits

import (
	"bytes"
	"testing"
)

func TestField(t *testing.T) {
	for _, c := range []struct {
		f    Field
		v    uint64
		want []byte
	}{
		{Field{0, 1}, 1, []byte{0x80, 0, 0, 0}},
		{Field{3, 5}, 0x15, []byte{0x15, 0, 0, 0}},
		{Field{6, 4}, 0xf, []byte{3, 0xc0, 0, 0}},
		{Field{4, 24}, 0x123456, []byte{1, 0x23, 0x45, 0x60}},
		{Field{8, 16}, 0x1234, []byte{0, 0x12, 0x34, 0}},
		{Field{2, 3}.In(8), 0x7, []byte{0, 0x38, 0, 0}},
	} {
		b := make([]byte, 4)
		if c.f.Put(b, c.v); !bytes.Equal(b, c.want) || c.f.Get(b) != c.v {
			t.Errorf("%v: %x, read as %#x", c.f, b, c.f.Get(b))
		}
		full := bytes.Repeat([]byte{0xff}, 4)
		c.f.Put(full, 0)
		for i := range full {
			if full[i] != ^onesOf(c.f, i) {
				t.Errorf("%v: clearing it leaves %x", c.f, full)
				break
			}
		}
	}
	wide := make([]byte, 9)
	if (Field{4, 64}).Put(wide, 0x0123456789abcdef); (Field{4, 64}).Get(wide) != 0x0123456789abcdef || wide[0] != 0 {
		t.Errorf("64 bits: %x", wide)
	}
}

func onesOf(f Field, i int) byte {
	b := make([]byte, 4)
	f.Put(b, 1<<f.Size-1)
	return b[i]
}

func TestBeyondTheEnd(t *testing.T) {
	b := []byte{0xff}
	if v := (Field{4, 8}).Get(b); v != 0xf0 {
		t.Errorf("%#x", v)
	}
	if (Field{4, 8}).Put(b, 0x3c); b[0] != 0xf3 {
		t.Errorf("%x", b)
	}
	Field{64, 32}.Put(b, 1)
}
