// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"slices"

	"github.com/sineferro/cuckoo/internal/bits"
	"github.com/sineferro/cuckoo/internal/transport"
)

// sharedQueue is a receive queue of many queue pairs: a list whose requests name the next one.
type sharedQueue struct {
	Ring         ring
	Domain       uint32
	Doorbell     uint64
	Head         uint16
	Taken, Given uint16
	Limit        uint16 // to tell the driver when fewer wait, once
	Extended     bool   // of the kind that names a completion queue
	Context      []byte
}

func (q *sharedQueue) pages() int { return len(q.Ring.Pages) }

func (q *sharedQueue) sound() bool {
	return q.Ring.sound(q.Context, sharedKinds[q.Extended].size) && q.Ring.LogStride >= minSharedStride
}

// The two kinds have the same things in different places.
var sharedKinds = map[bool]sharedKind{
	false: {
		at: workContext, size: workContextSize, domain: workDomain, doorbell: workDoorbell, stride: workStride,
		logSize: workLogSize, logPage: workLogPage, offset: workOffset, limit: workLimit,
	},
	true: {
		at: queueContext, size: contextSize, domain: bits.Field{At: 200, Size: 24}, doorbell: bits.Field{At: 320, Size: 64},
		stride: bits.Field{At: 37, Size: 3}, added: 4, logSize: bits.Field{At: 4, Size: 4}, logPage: bits.Field{At: 130, Size: 6},
		offset: bits.Field{At: 64, Size: 6}, limit: bits.Field{At: 224, Size: 16},
	},
}

type sharedKind struct {
	at, size                                                  int
	domain, doorbell, stride, logSize, logPage, offset, limit bits.Field
	added                                                     uint64 // to the stride
}

func createShared(extended bool) func(f *Function, in, out []byte) status {
	return func(f *Function, in, out []byte) status {
		x := sharedKinds[extended]
		c := in[x.at:][:x.size]
		stride := x.stride.Get(c) + x.added
		if x.logSize.Get(c) > logWorkSize || stride < minSharedStride || stride > maxStride {
			return badParameter
		}
		r, s := makeRing(in, x.logSize.Get(c), stride, x.logPage.Get(c), x.offset.Get(c))
		if s != ok {
			return s
		}
		q := &sharedQueue{
			Ring: r, Domain: uint32(x.domain.Get(c)), Doorbell: x.doorbell.Get(c), Limit: uint16(x.limit.Get(c)),
			Extended: extended, Context: slices.Clone(c),
		}
		n, s := add(&f.state, f.state.Shared, queuesOfAKind, q)
		be.PutUint32(out[8:], n)
		return s
	}
}

const minSharedStride = 5

func (f *Function) queryShared(in, out []byte) status {
	q := f.state.Shared[numberIn(in)]
	if q == nil {
		return badIndex
	}
	x := sharedKinds[q.Extended]
	c := out[min(x.at, len(out)):]
	copy(c, q.Context)
	x.limit.Put(c, uint64(q.Limit))
	if !q.Extended {
		workState.Put(c, stateReady)
	}
	return ok
}

// limitShared is a driver's wish to hear when fewer requests than so many wait.
func limitShared(extended bool) func(f *Function, in, out []byte) status {
	return func(f *Function, in, _ []byte) status {
		q := f.state.Shared[numberIn(in)]
		if q == nil {
			return badIndex
		}
		if extended {
			q.Limit = be.Uint16(in[14:])
			return ok
		}
		const limit = 1
		if len(in) < workContext+workContextSize {
			return badInputLength
		}
		if be.Uint64(in[16:])&limit != 0 {
			q.Limit = uint16(workLimit.Get(in[workContext:]))
		}
		return ok
	}
}

// takeShared gives the next request of a shared queue. What a driver says of it that cannot be ends the pair that asks.
func (f *Function) takeShared(n uint32) (r transport.Receive, there bool) {
	const nextIndex, header = 2, 16
	q := f.state.Shared[n]
	if q == nil {
		return r, false
	}
	if q.Given == q.Taken {
		given, sane := f.posted(q.Doorbell, q.Taken, &q.Ring)
		if !sane {
			return transport.Receive{Cookie: uint64(q.Head), Status: transport.LocalOperation}, true
		}
		if q.Given = given; q.Given == q.Taken {
			return r, false
		}
	}
	var room [1 << maxStride]byte
	b := room[:1<<q.Ring.LogStride]
	if f.read(q.Ring.at(uint32(q.Head)), b) != nil {
		return transport.Receive{Cookie: uint64(q.Head), Status: transport.LocalProtection}, true
	}
	r = segments(b[header:])
	r.Cookie = uint64(q.Head)
	q.Head = be.Uint16(b[nextIndex:])
	q.Taken++
	if q.Given-q.Taken < q.Limit { // look again, for the driver may have given more
		if given, sane := f.posted(q.Doorbell, q.Taken, &q.Ring); sane {
			q.Given = given
		}
	}
	if q.Given-q.Taken < q.Limit {
		q.Limit = 0
		f.raise(eventLimit, 0, aboutPair(n))
	}
	return r, true
}

// segments reads the pieces of memory of a request to receive. Together they are for no more than a message can have.
func segments(b []byte) (r transport.Receive) {
	for ; len(b) >= segmentSize; b = b[segmentSize:] {
		s := segmentAt(b)
		if s.Key == noKey {
			break
		}
		if s.Size > 0 {
			r.Segments = append(r.Segments, s)
			r.Size += min(s.Size, transport.MaxMessage-r.Size)
		}
	}
	return r
}
