// SPDX-License-Identifier: Apache-2.0

// Package savedtest has tests hold the form of what a snapshot saves to the number of its version. encoding/gob says nothing
// where a field is new, is gone or is one that it leaves out, and a state is loaded with zeros there.
//
// It sees names and types and no meaning. Where a number that is saved comes to mean something else, or a type that encodes
// itself does so in another way, the version has to be changed without its help. Nor does it know what nobody puts into it.
package savedtest

import (
	"encoding"
	"encoding/gob"
	"flag"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write the form of what is saved anew, for a version that has changed")

const file = "testdata/saved.txt"

// Is fails where the form of a value is not the one in testdata/saved.txt, or the version is another. It also fails for a field
// that gob does not save, unless that is in left, by its type and name, with the reason.
func Is(t testing.TB, version int, value any, left map[string]string) {
	t.Helper()
	form, lost := Form(reflect.TypeOf(value))
	for _, f := range lost {
		if left[f] == "" {
			t.Errorf("%s is not saved, as gob leaves out such a field: export it and give it a type that gob has, "+
				"or tell the test why it needs no saving", f)
		}
	}
	for f := range left {
		if !slices.Contains(lost, f) {
			t.Errorf("%s is not among the fields that gob leaves out: take it out of the test's list", f)
		}
	}
	text := fmt.Sprintf("version %d\n%s", version, form)
	b, err := os.ReadFile(file)
	if err != nil && !*update {
		t.Fatal(err)
	}
	const again = "go test -run '^TestSavedForm$' . -update"
	was, before, _ := strings.Cut(string(b), "\n")
	switch same := was == fmt.Sprintf("version %d", version); {
	case same && before == form:
	case same:
		t.Errorf("what is saved has changed, and its version has not:\n%sChange the version, and then run in this package: %s",
			difference(before, form), again)
	case *update:
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil { //nolint:gosec // it is for all to read
			t.Fatal(err)
		}
	default:
		t.Errorf("%s is of %s, and the code has version %d. Run in this package: %s", file, was, version, again)
	}
}

func difference(before, after string) string {
	was, is := strings.Split(before, "\n"), strings.Split(after, "\n")
	var b strings.Builder
	for _, line := range was {
		if !slices.Contains(is, line) {
			fmt.Fprintln(&b, "  -", line)
		}
	}
	for _, line := range is {
		if !slices.Contains(was, line) {
			fmt.Fprintln(&b, "  +", line)
		}
	}
	return b.String()
}

// Form has a line for each field that gob saves of a type and of all that it holds, and gives the fields that gob leaves out.
func Form(t reflect.Type) (form string, lost []string) {
	w := walker{seen: map[reflect.Type]bool{}, lines: map[string]bool{}}
	w.name(t)
	slices.Sort(w.lost)
	return strings.Join(slices.Sorted(maps.Keys(w.lines)), ""), w.lost
}

type walker struct {
	seen  map[reflect.Type]bool
	lines map[string]bool
	lost  []string
}

var (
	gobEncoder    = reflect.TypeFor[gob.GobEncoder]()
	binaryEncoder = reflect.TypeFor[encoding.BinaryMarshaler]()
)

// name says what a type is to gob, and goes into the structs that it is made of.
func (w *walker) name(t reflect.Type) string {
	if p := reflect.PointerTo(t); p.Implements(gobEncoder) || p.Implements(binaryEncoder) {
		return t.String() + ", which encodes itself"
	}
	switch t.Kind() {
	case reflect.Pointer:
		return "*" + w.name(t.Elem())
	case reflect.Slice:
		return "[]" + w.name(t.Elem())
	case reflect.Array:
		return fmt.Sprintf("[%d]%s", t.Len(), w.name(t.Elem()))
	case reflect.Map:
		return fmt.Sprintf("map[%s]%s", w.name(t.Key()), w.name(t.Elem()))
	case reflect.Struct:
		w.fields(t)
		return t.String()
	default:
		return t.Kind().String()
	}
}

func (w *walker) fields(t reflect.Type) {
	if w.seen[t] {
		return
	}
	w.seen[t] = true
	for i := range t.NumField() {
		f := t.Field(i)
		name := t.String() + "." + f.Name
		if !f.IsExported() || unsaved(f.Type) {
			w.lost = append(w.lost, name)
			continue
		}
		w.lines[name+" "+w.name(f.Type)+"\n"] = true
	}
}

// unsaved tells if gob leaves out a field of a type, or saves of it what no form can tell, as of an interface.
func unsaved(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return unsaved(t.Elem())
	case reflect.Chan, reflect.Func, reflect.Interface:
		return true
	default:
		return false
	}
}
