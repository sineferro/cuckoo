// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"reflect"
	"testing"
)

// A kind of queue whose pages nobody counts would have no limit on them, and one that nobody checks could end the process after a
// load.
func TestEveryTableIsKnown(t *testing.T) {
	var s state
	listed := map[any]bool{}
	for _, one := range s.tables() {
		listed[one] = true
	}
	of, found := reflect.ValueOf(&s).Elem(), 0
	for i := range of.NumField() {
		name, field := of.Type().Field(i), of.Field(i)
		if field.Kind() != reflect.Map || field.Type().Key().Kind() != reflect.Uint32 {
			continue
		}
		if found++; !listed[field.Addr().Interface()] {
			t.Errorf("%s is not among the tables", name.Name)
		}
		kind := field.Type().Elem()
		if kind.Kind() != reflect.Pointer || kind.Elem().Kind() != reflect.Struct {
			continue
		}
		for f := range kind.Elem().Fields() {
			if f.Type == reflect.TypeFor[ring]() &&
				(!kind.Implements(reflect.TypeFor[paged]()) || !kind.Implements(reflect.TypeFor[checked]())) {
				t.Errorf("%s has a ring, and does not tell its pages or whether it is sound", kind)
			}
		}
	}
	if found != len(listed) || found == 0 {
		t.Errorf("%d tables are listed, and there are %d", len(listed), found)
	}
}

// A number has 20 bits in the driver's structures, and the lowest are of the doorbell pages. What can be rung for by number only
// shares none with another that can.
func TestNumbersOfObjects(t *testing.T) {
	var s state
	s.reset()
	wants := func(next, want uint32) {
		t.Helper()
		s.Next = next
		if got, result := add(&s, s.RQs, queuesOfAKind, &workQueue{}); got != want || result != ok {
			t.Errorf("after %#x comes %#x, not %#x: status %#x", next, got, want, result)
		}
	}
	wants(0, endUAR)
	wants(1<<20-2, 1<<20-1)
	wants(1<<20-1, endUAR+1)
	s.SQs[endUAR+2], s.Pairs[endUAR+3] = &workQueue{}, &pair{}
	wants(endUAR+1, endUAR+4)
}
