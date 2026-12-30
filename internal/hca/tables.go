// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"maps"
	"slices"
)

// table has a driver's objects of one kind by their numbers. A kind whose objects have pages of their own or can be saved
// damaged has the methods of paged and checked.
type table[T any] map[uint32]T

type paged interface{ pages() int }

// checked tells if an object that was loaded is as what works with it takes for granted.
type checked interface{ sound() bool }

// anyTable is a table of any kind.
type anyTable interface {
	empty()
	paged
	checked
}

func (t *table[T]) empty() { *t = table[T]{} }

func (t *table[T]) pages() (n int) {
	if _, has := any(*new(T)).(paged); !has {
		return 0
	}
	for _, v := range *t {
		n += pagesOf(v)
	}
	return n
}

func (t *table[T]) sound() bool {
	for _, v := range *t {
		if c, is := any(v).(checked); is && !c.sound() {
			return false
		}
	}
	return true
}

func pagesOf(object any) int {
	if p, has := object.(paged); has {
		return p.pages()
	}
	return 0
}

// numbers are those that the objects of a kind can have. With an end they are the lowest that are free from the first on. Else
// they count on from the last object of any such kind, and there are so many at most.
type numbers struct {
	first, end uint32
	most       int
}

var (
	eventQueues      = numbers{first: 1, end: 1 << logEQs}
	counterSets      = numbers{first: 1, end: maxCounters}
	doorbellPages    = numbers{first: firstUAR, end: endUAR}
	simpleObjects    = numbers{most: 4 << logQueues}
	completionQueues = numbers{most: 2 << logQueues}
	queuesOfAKind    = numbers{most: 1 << logQueues} // and receivers, and tables of queues
	pairNumbers      = numbers{most: 1 << logPairs}
	keyNumbers       = numbers{most: 1 << logKeys}
)

// add puts a new object into the table of its kind, and gives its number.
func add[T any](s *state, t table[T], in numbers, v T) (uint32, status) {
	if s.crowded(v) {
		return 0, noResources
	}
	if in.end > 0 {
		for n := in.first; n < in.end; n++ {
			if _, taken := t[n]; !taken {
				t[n] = v
				return n, ok
			}
		}
		return 0, noResources
	}
	if len(t) >= in.most {
		return 0, noResources
	}
	for {
		if s.Next++; s.Next < endUAR || s.Next >= 1<<20 { // the lowest are for pages of the BAR
			s.Next = endUAR
		}
		// Requests to send are rung for by a number only, whatever the kind of queue.
		if _, taken := t[s.Next]; !taken && s.SQs[s.Next] == nil && s.Pairs[s.Next] == nil {
			t[s.Next] = v
			return s.Next, ok
		}
	}
}

// crowded tells if a new object has pages, and too many beside those of all that there are.
func (s *state) crowded(object any) bool {
	n := pagesOf(object)
	if n == 0 {
		return false
	}
	for _, t := range s.tables() {
		n += t.pages()
	}
	return n > maxPages
}

// inOrder gives the numbers of objects for when their order can be seen. That of a map is another each time.
func inOrder[T any](t table[T]) []uint32 { return slices.Sorted(maps.Keys(t)) }

func destroy[T any](t table[T], n uint32) status {
	if _, there := t[n]; !there {
		return badIndex
	}
	delete(t, n)
	return ok
}
