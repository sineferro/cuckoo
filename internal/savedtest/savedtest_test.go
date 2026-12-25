// SPDX-License-Identifier: Apache-2.0

package savedtest

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type inner struct {
	Next   *inner
	Hidden func()
	Any    []any
	small  int
}

type outer struct {
	Of   map[uint8][]inner
	When time.Time
	Rows [3][2]*inner
	Wait *chan int
}

// heard is a test that keeps what fails it.
type heard struct {
	testing.TB
	said []string
}

func (*heard) Helper()                       {}
func (h *heard) Errorf(f string, all ...any) { h.said = append(h.said, fmt.Sprintf(f, all...)) }

func TestIs(t *testing.T) {
	type value struct{ A, B int }
	type holed struct {
		A, B int
		hole func()
	}
	const (
		form    = "savedtest.value.A int\nsavedtest.value.B int\n"
		written = "version 7\n" + form
		changed = "version 7\nsavedtest.value.A int\nsavedtest.value.C int\n"
		hole    = "savedtest.holed.hole"
	)
	defer func(was bool) { *update = was }(*update)
	for _, c := range []struct {
		name    string
		file    string
		update  bool
		version int
		says    string // or nothing
		after   string // in the file, if it is another
	}{
		{name: "as it was", file: written, version: 7},
		{name: "another field", file: changed, version: 7, says: "- savedtest.value.C int\n  + savedtest.value.B int\n"},
		{name: "another version", file: written, version: 8, says: "is of version 7, and the code has version 8"},
		{name: "another field, to be written", file: changed, update: true, version: 7, says: "its version has not"},
		{name: "another version, to be written", file: changed, update: true, version: 8, after: "version 8\n" + form},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := errors.Join(os.Mkdir("testdata", 0o700), os.WriteFile(file, []byte(c.file), 0o600)); err != nil {
				t.Fatal(err)
			}
			h := &heard{TB: t}
			*update = c.update
			Is(h, c.version, value{}, nil)
			if said := strings.Join(h.said, ""); (said == "") != (c.says == "") || !strings.Contains(said, c.says) {
				t.Errorf("%q", h.said)
			}
			if b, err := os.ReadFile(file); err != nil || string(b) != cmp.Or(c.after, c.file) {
				t.Errorf("%q, %v", b, err)
			}
		})
	}
	t.Run("fields that are not saved", func(t *testing.T) {
		t.Chdir(t.TempDir())
		const text = "version 7\nsavedtest.holed.A int\nsavedtest.holed.B int\n"
		if err := errors.Join(os.Mkdir("testdata", 0o700), os.WriteFile(file, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
		*update = false
		for says, left := range map[string]map[string]string{
			"":                              {hole: "it needs none"},
			hole + " is not saved":          {hole: ""},
			"other is not among the fields": {hole: "it needs none", "other": "gone"},
		} {
			h := &heard{TB: t}
			Is(h, 7, holed{hole: nil}, left)
			if (len(h.said) == 0) != (says == "") || len(h.said) > 1 || !strings.Contains(strings.Join(h.said, ""), says) {
				t.Errorf("want %q: %q", says, h.said)
			}
		}
	})
}

func TestForm(t *testing.T) {
	form, lost := Form(reflect.TypeFor[outer]())
	const want = `savedtest.inner.Next *savedtest.inner
savedtest.outer.Of map[uint8][]savedtest.inner
savedtest.outer.Rows [3][2]*savedtest.inner
savedtest.outer.When time.Time, which encodes itself
`
	if form != want {
		t.Error(form)
	}
	if !slices.Equal(lost, []string{
		"savedtest.inner.Any", "savedtest.inner.Hidden", "savedtest.inner.small", "savedtest.outer.Wait",
	}) {
		t.Error(lost, inner{}.small)
	}
}
