// SPDX-License-Identifier: Apache-2.0

package hca

import "github.com/sineferro/cuckoo/internal/transport"

// counters are a set of a queue's, by events of the transport and the one of the queue itself.
type counters [transport.Events + 1]uint32

const noBuffer = transport.Events

// counterPlaces is where each is in the answer to a driver, in bytes.
var counterPlaces = [transport.Events + 1]int{
	transport.SawWrite: 16, transport.SawRead: 24, transport.SawAtomic: 32, noBuffer: 48, transport.SawGap: 56,
	transport.SawAgain: 64, transport.WasNotReady: 72, transport.ToldGap: 80, transport.MissedAnswer: 88, transport.TimedOut: 96,
}

func (f *Function) count(set uint32, e transport.Event) {
	if c := f.state.Counters[set]; c != nil {
		c[e]++
	}
}

func (f *Function) createCounters(_, out []byte) status {
	n, s := add(&f.state, f.state.Counters, counterSets, new(counters))
	out[11] = byte(n)
	return s
}

func (f *Function) destroyCounters(in, _ []byte) status {
	return destroy(f.state.Counters, uint32(in[11]))
}

func (f *Function) queryCounters(in, out []byte) status {
	c := f.state.Counters[uint32(in[31])]
	if c == nil {
		return badIndex
	}
	for e, at := range counterPlaces {
		if at+4 <= len(out) {
			be.PutUint32(out[at:], c[e])
		}
	}
	if in[24]>>7 != 0 {
		*c = counters{}
	}
	return ok
}
