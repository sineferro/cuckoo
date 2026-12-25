// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"testing"

	"github.com/sineferro/cuckoo/internal/transport"
)

const elsewhere = 1 << 40 // where the machine has no memory

func (d *driver) says(at uint64, v uint32) { _ = d.m.WriteMemory(at, be.AppendUint32(nil, v)) }

// What a driver says of a queue and cannot be so ends that queue, or the pair that it is of, with one completion that tells.
func TestNonsense(t *testing.T) {
	const tooMany = 1<<logRing + 1
	operation, protection := byte(transport.LocalOperation), byte(transport.LocalProtection)
	for name, c := range map[string]struct {
		kind  uint32
		does  func(d *driver, q *testPair) end
		peers bool // the other one of two is told of it too
	}{
		"too many requests": {kindReliable, func(d *driver, q *testPair) end {
			q.asked = tooMany - 1
			q.ask(opSend, 0, d.segment(0, 1))
			return end{q.number, 0, failedSend, 0, 0, operation}
		}, false},
		"too many datagrams": {kindDatagram, func(d *driver, q *testPair) end {
			q.asked = tooMany - 1
			q.ask(opSend, 0, d.segment(0, 1))
			return end{q.number, 0, failedSend, 0, 0, operation}
		}, false},
		"more in a request than was posted": {kindReliable, func(d *driver, q *testPair) end {
			d.look(func(*state) { // so that the worker sees both
				q.ask(opSend, 0, d.segment(0, 1), d.segment(0, 1), d.segment(0, 1), d.segment(0, 1))
				d.says(q.bell+sendIndex, 1)
			})
			return end{q.number, 0, failedSend, 0, 0, operation}
		}, false},
		"too many buffers": {kindReliable, func(d *driver, q *testPair) end {
			d.says(q.bell, tooMany)
			return end{q.number, 0, failedReceive, 0, 0, operation}
		}, true},
		"too many buffers for datagrams": {kindDatagram, func(d *driver, q *testPair) end {
			d.says(q.bell, tooMany)
			return end{q.number, 0, failedReceive, 0, 0, operation}
		}, true},
		"too many buffers for management": {kindManagement, func(d *driver, q *testPair) end {
			d.says(q.bell, tooMany)
			return end{q.number, 0, failedReceive, 0, 0, operation}
		}, true},
		"buffers that are nowhere": {kindReliable, func(d *driver, q *testPair) end {
			d.says(q.bell, 1)
			d.look(func(s *state) { s.Pairs[q.number].Buffers.Pages = []uint64{elsewhere, elsewhere} })
			return end{q.number, 0, failedReceive, 0, 0, protection}
		}, true},
		"requests that are nowhere": {kindReliable, func(d *driver, q *testPair) end {
			d.look(func(s *state) {
				s.Pairs[q.number].Requests.Pages = []uint64{elsewhere, elsewhere}
				q.ask(opSend, 0, d.segment(0, 1))
				q.ask(opSend, 0, d.segment(0, 1)) // of which nobody knows where it starts
			})
			return end{q.number, 0, failedSend, 0, 0, protection}
		}, false},
		"a request that is there in part": {kindReliable, func(d *driver, q *testPair) end {
			d.look(func(s *state) {
				r := &s.Pairs[q.number].Requests
				r.Pages, r.Offset, r.PageShift = []uint64{q.requests, elsewhere, elsewhere}, 0, logBlock
				q.ask(opSend, 0, d.segment(0, 1), d.segment(0, 1), d.segment(0, 1), d.segment(0, 1))
			})
			return end{q.number, 0, failedSend, 0, 0, protection}
		}, false},
		"too many shared buffers": {kindReliable, func(d *driver, q *testPair) end {
			n, _, bell := d.shared(0x90c, 0)
			d.look(func(s *state) { s.Pairs[q.number].Shared = n })
			d.says(bell, tooMany)
			return end{q.number, 0, failedReceive, 0, 0, operation}
		}, true},
		"shared buffers that are nowhere": {kindReliable, func(d *driver, q *testPair) end {
			n, _, bell := d.shared(0x90c, 0)
			d.look(func(s *state) { s.Pairs[q.number].Shared, s.Shared[n].Ring.Pages[0] = n, elsewhere })
			d.says(bell, 1)
			return end{q.number, 0, failedReceive, 0, 0, protection}
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			d := newLab(t).driver(t, 0).open().speak()
			a, b := d.pair(kindReliable), d.pair(c.kind)
			if c.kind != kindReliable {
				a = d.pair(kindDatagram)
			}
			a.open(b.number, ownIP, cardMAC)
			b.open(a.number, ownIP, cardMAC)
			want := []end{c.does(d, b)}
			at := d.m.page()
			switch {
			case c.peers && c.kind == kindReliable:
				a.ask(opSend, 0, d.segment(at, 1))
				want = append(want, end{a.number, 0, failedSend, 0, 0, byte(transport.RemoteOperation)})
			case c.peers:
				to, key := b.number, uint32(0x1234)
				if c.kind == kindManagement {
					to, key = management, 1<<31 // the pair's own
					d.look(func(s *state) { s.Pairs[a.number].QKey = managementQKey })
				}
				a.ask(opSend, 0, onEthernet(key, to, ownIP, cardMAC), d.segment(at, 1))
				want = append(want, end{a.number, 0, completeSend, 0, 0, 0})
			}
			d.wantEnds(want...)
			d.put(firstUserPage+0x800, 0, b.number<<8) // it is not told again
			d.ends(len(want))
			d.look(func(s *state) {
				if got := s.Pairs[b.number].State; got != pairFailed {
					t.Errorf("the pair is in state %d", got)
				}
			})
		})
	}
}

// The queues of Ethernet do the same.
func TestNonsenseInWorkQueues(t *testing.T) {
	for name, says := range map[string]func(d *driver, w *work){
		"too many": func(d *driver, w *work) {
			d.says(w.bell+receiveIndex, 1<<logRing+1)
			d.says(w.bell+sendIndex, 1<<logRing+1)
		},
		"nowhere": func(d *driver, w *work) {
			d.look(func(s *state) {
				for _, q := range []*workQueue{s.RQs[w.number], s.SQs[w.number]} {
					if q != nil {
						q.Doorbell = elsewhere
					}
				}
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newLab(t).driver(t, 0).open()
			in, out := d.receiver(), d.sender()
			d.steer(in, 0)
			says(d, in)
			says(d, out)
			for range 2 {
				d.look(func(*state) { d.f.deliver(frame(cardMAC, 9, 60)) })
				d.put(firstUserPage+0x800, 0, out.number<<8)
				d.settle()
			}
			wrong := byte(wrongOperation)
			d.wantEnds(end{in.number, 0, failedReceive, 0, 0, wrong}, end{out.number, 0, failedSend, 0, 0, wrong})
			d.look(func(s *state) {
				if a, b := s.RQs[in.number].State, s.SQs[out.number].State; a != stateError || b != stateError {
					t.Errorf("the queues are in states %d and %d", a, b)
				}
			})
		})
	}
}

// Nonsense that is found while there are still buffers does no harm to those.
func TestNonsenseBehindSharedBuffers(t *testing.T) {
	d := newLab(t).driver(t, 0).open()
	n, _, bell := d.shared(0x90c, 9)
	d.says(bell, 2)
	d.look(func(s *state) {
		s.Shared[n].Given = 2
		d.says(bell, 1<<logRing+3)
		for i, want := range []transport.Status{transport.Fine, transport.Fine, transport.LocalOperation} {
			if r, there := d.f.takeShared(n); !there || r.Status != want {
				t.Errorf("buffer %d: %v with status %d", i, there, r.Status)
			}
		}
	})
}

// A buffer that was too short for a datagram waits for the next one, whoever it was taken from.
func TestSharedBufferThatWasTooShort(t *testing.T) {
	d := newLab(t).driver(t, 0).open().speak()
	n, page, bell := d.shared(0x90c, 0)
	q := d.pair(kindManagement, func(c []byte) { pairSource.Put(c, 1); pairShared.Put(c, uint64(n)) })
	q.open(0, ownIP, cardMAC)
	at := d.m.page()
	_ = d.m.WriteMemory(page+16, d.segment(at, networkRoom+4))
	d.says(bell, 1)
	from := d.m.page()
	_ = d.m.WriteMemory(from, []byte("much"))
	for _, size := range []int{5, 4} {
		q.ask(opSend, 0, onEthernet(1<<31, management, ownIP, cardMAC), d.segment(from, size))
	}
	d.wantEnds(end{q.number, 0, completeSend, 0, 0, 0}, end{q.number, 2, completeSend, 0, 0, 0},
		end{q.number, 0, completeReceive, networkRoom + 4, everyone, 0})
	if got := d.m.get(at+networkRoom, 4); string(got) != "much" {
		t.Errorf("%q", got)
	}
}
