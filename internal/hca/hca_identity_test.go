// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"slices"
	"testing"

	"github.com/sineferro/cuckoo/internal/infiniband"
	"github.com/sineferro/cuckoo/internal/transport"
)

const (
	newMAC  = 0x020000000009
	newGUID = 0x0200000300000009
	newNode = 0x0200000300000008
)

// comesBack is a machine that has the card anew, after another had it.
func (d *driver) comesBack(infiniBand bool) *driver {
	d.f.Attach(d.m)
	b := firmware
	b.InfiniBand = infiniBand
	d.f.Start(b)
	d.f.Resume()
	d.start()
	return d
}

type signed struct {
	command infiniband.Command
	guid    uint64
}

// words gives the commands that have left the port since the last time, with the GUID that each is signed with.
func (d *driver) words() (all []signed) {
	d.t.Helper()
	for len(d.lab.fabric.out) > 0 {
		b := <-d.lab.fabric.out
		p, known := infiniband.Parse(b)
		if !known {
			d.t.Error("what leaves is no packet")
		}
		all = append(all, signed{p.Command, be.Uint64(b[len(b)-8:])})
	}
	return all
}

func TestIdentityOnEthernet(t *testing.T) {
	l := newLab(t)
	d := []*driver{l.driver(t, 0), l.driver(t, 1)}
	for _, one := range d {
		one.f.Quiesce()
		one.f.Detach()
	}
	d[0].f.Identify(newMAC, newGUID, newNode)
	for n, mac := range []uint64{newMAC, 0} { // a virtual function's is for its driver to choose
		out := d[n].comesBack(false).ask(message(0x754, 16), 16+256)
		if got := vportMAC.Get(out[16:]); got != mac {
			t.Errorf("function %d has the MAC %x", n, got)
		}
		if got := vportSystem.Get(out[16:]); got != newNode {
			t.Errorf("function %d is of the system %x", n, got)
		}
		if node, port := vportNode.Get(out[16:]), vportPort.Get(out[16:]); n == 0 && (node != newNode || port != newGUID) {
			t.Errorf("the node is %x and the port %x", node, port)
		}
	}
	if len(l.fabric.out) != 0 {
		t.Error("an Ethernet port talks to a switch of InfiniBand")
	}
}

// The switch knows the port by its GUID, so it hears that the old one goes before the new one comes, whatever the link was.
func TestIdentityOnAFabric(t *testing.T) {
	const own, other = ownGUID, newGUID
	for name, c := range map[string]struct {
		before func(d *driver)
		want   []signed
	}{
		"never on it": {func(*driver) {}, nil},
		"without an answer": {func(d *driver) { d.tick(0) },
			[]signed{{infiniband.Connect, own}, {infiniband.Disconnect, own}}},
		"joined": {func(d *driver) { d.tick(0); d.comes(command(infiniband.Connected)) },
			[]signed{{infiniband.Connect, own}, {infiniband.Waits, own}, {infiniband.Disconnect, own}}},
		"held down": {func(d *driver) {
			d.tick(0)
			d.comes(command(infiniband.Connected))
			d.lab.nic.BreakPort(true)
		}, []signed{{infiniband.Connect, own}, {infiniband.Waits, own}, {infiniband.Disconnect, own}}},
	} {
		t.Run(name, func(t *testing.T) {
			d := newLab(t).infiniband(t)
			c.before(d)
			d.f.Quiesce()
			d.f.Detach()
			d.lab.round()                                    // after which the worker takes nothing off the cable
			d.lab.fabric.in <- command(infiniband.Connected) // for the old one
			d.f.Identify(newMAC, other, 0)
			if len(d.lab.fabric.in) != 0 {
				t.Error("the new one gets what was for the old one")
			}
			d.f.Identify(newMAC+1, other, 0)
			d.lab.nic.BreakPort(false)
			d.comesBack(true).tick(0) // or the worker did it, and then this asks for nothing
			if got, want := d.words(), slices.Concat(c.want, []signed{{infiniband.Connect, other}}); !slices.Equal(got, want) {
				t.Errorf("%x, not %x", got, want)
			}
			d.comes(command(infiniband.Connected))
			d.words()
			d.f.Quiesce()
			d.f.Detach()
			if got, want := d.words(), []signed{{infiniband.Disconnect, other}}; !slices.Equal(got, want) {
				t.Errorf("at the end %x", got)
			}
		})
	}
}

// All that a manager and the driver are told of the card and its port has their new GUIDs, and each packet has the port's.
func TestWhatAFabricIsTold(t *testing.T) {
	t.Run("a card with a GUID of its own", func(t *testing.T) { fabricIsTold(t, newNode, newNode) })
	t.Run("a card without one has its port's", func(t *testing.T) { fabricIsTold(t, 0, newGUID) })
}

func fabricIsTold(t *testing.T, told, node uint64) {
	d := newLab(t).infiniband(t)
	d.f.Quiesce()
	d.f.Detach()
	d.f.Identify(newMAC, newGUID, told)
	d.comesBack(true)
	is := be.AppendUint64(nil, newGUID)
	three := func(a, b, c uint64) []byte { return be.AppendUint64(be.AppendUint64(be.AppendUint64(nil, a), b), c) }
	if got := d.agent(mad(classSubnet, methodGet, 0x11, 0))[attributeAt+4:][:24]; !bytes.Equal(got, three(node, node, newGUID)) {
		t.Errorf("the system, the node and the port are %x", got)
	}
	if got := d.agent(mad(classSubnet, methodGet, 0x14, 0))[attributeAt:][:8]; !bytes.Equal(got, is) {
		t.Errorf("the port's first GUID is %x", got)
	}
	if got := d.ask(message(0x762, inline), inline+108)[inline+40:][:24]; !bytes.Equal(got, three(node, newGUID, node)) {
		t.Errorf("the driver hears %x", got)
	}
	d.comes(command(infiniband.Connected))
	d.words()
	m := mad(classSubnet, methodGet, 0x11, 0)
	d.comes(around(infiniband.Route{To: infiniband.Permissive, From: infiniband.Permissive, Managed: true},
		transport.Header{Opcode: transport.Datagram, Partition: everyone}, m))
	if got := d.words(); len(got) != 1 || got[0].guid != newGUID {
		t.Errorf("a packet has %x", got)
	}
}
