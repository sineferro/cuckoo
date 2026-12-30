// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// Firmware that hangs does no command anyway, and uses up none of those that are to be lost.
func TestCommandsToLoseOutlastAHang(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0)
	l.nic.LoseCommands(1)
	l.nic.Hang()
	d.post(0, message(0x102, 16), 16)
	d.settle()
	if got := l.nic.Faults().LoseCommands; got != 1 {
		t.Errorf("%d are to be lost", got)
	}
}

func TestPagesToStart(t *testing.T) {
	l := newLab(t)
	pf, vf := l.driver(t, 0), l.driver(t, 1)
	start := with(message(0x107, 16), 4, 2)
	if out := pf.ask(start, 16); be.Uint32(out[12:]) != 4+32 {
		t.Errorf("wants %d pages", be.Uint32(out[12:]))
	}
	if out := vf.ask(start, 16); be.Uint32(out[12:]) != 0 {
		t.Errorf("a virtual function wants %d", be.Uint32(out[12:]))
	}
}

func TestEnable(t *testing.T) {
	d := newLab(t).driver(t, 0)
	for _, opcode := range []uint16{0x104, 0x105} {
		d.must(with(message(opcode, 16), 8, 2)) // the last of the lab's virtual functions
		d.wants(with(message(opcode, 16), 8, 3), badParameter)
	}
}

// A driver may ask for less than there is to tell.
func TestAnswersThatAreCutOff(t *testing.T) {
	d, pair, _ := loop(t)
	rmp, _, _ := d.shared(0x90c, 0)
	extended, _, _ := d.shared(0x705, 0)
	sq, rq := d.sender().number, d.receiver().number
	set := uint32(d.ask(message(0x771, 16), 16)[11])
	for opcode, n := range map[uint16]uint32{
		0x50b: pair.number, 0x90f: rmp, 0x707: extended, 0x907: sq, 0x90b: rq, 0x402: d.cq, 0x303: d.eq,
		0x754: 0, 0x770: 0, 0x76f: 0,
	} {
		d.wants(with(message(opcode, 32), 8, n), ok)
	}
	d.wants(with(message(0x773, 32), 28, set), ok)
	d.wants(message(0x773, 32), badIndex)
}

func TestCommands(t *testing.T) {
	l := newLab(t)
	d := l.driver(t, 0)
	d.wants(message(0x7ff, 16), badOperation)
	d.wants(message(0x200, 16), badInputLength)
	d.wants(message(0x801, 16), badIndex)
	if out := d.ask(with(message(0x107, 16), 4, 1), 16); be.Uint32(out[12:]) != bootPages {
		t.Errorf("wants %d pages", be.Uint32(out[12:]))
	}
	in := with(message(0x108, 16+8*bootPages), 4, 1)
	for i := range bootPages {
		be.PutUint64(in[16+8*i:], uint64(i+1)<<12)
	}
	d.must(with(in, 12, bootPages))
	d.wants(with(in, 12, bootPages+1), badInputLength)
	d.wants(with(with(message(0x108, 16+8*40), 4, 1), 12, 40), limitExceeded)
	if out := d.ask(with(message(0x107, 16), 4, 1), 16); be.Uint32(out[12:]) != 0 {
		t.Errorf("still wants %d pages", be.Uint32(out[12:]))
	}
	out := d.ask(with(with(message(0x108, 16), 4, 2), 12, 100), 16+8*8)
	if be.Uint32(out[8:]) != bootPages || be.Uint64(out[16+8:]) != 2<<12 {
		t.Errorf("gives back %x", out[8:])
	}
	if out := d.ask(message(0x101, 16), 528); string(out[256:269]) != "SIM0000000001" {
		t.Errorf("names itself %q", out[256:272])
	}
}

func TestCommandsThatCannotBeDelivered(t *testing.T) {
	d := newLab(t).driver(t, 0)
	for name, c := range map[string]struct {
		at    int
		value uint32
		want  byte
	}{
		"transport": {0, 1 << 24, badDescriptor}, "short": {4, 4, badLengthIn}, "long": {4, maxCommand + 1, badLengthIn},
		"no room":         {56, 0, badLengthOut},
		"input elsewhere": {8, 1 << 30, undelivered}, "output elsewhere": {48, 1 << 30, undelivered},
	} {
		d.look(func(*state) { // so that the worker does not do it as it was
			d.post(0, message(0x100, 32), 32)
			_ = d.m.WriteMemory(d.queue+uint64(c.at), be.AppendUint32(nil, c.value))
		})
		d.settle()
		if got := d.m.get(d.queue+63, 1)[0]; got != c.want<<1 {
			t.Errorf("%s: %#x, not %#x", name, got, c.want<<1)
		}
	}
	d.look(func(*state) {
		d.post(0, message(0x102, 16), 16)
		_ = d.m.WriteMemory(d.queue+56, be.AppendUint32(nil, 12))
	})
	d.settle()
	if got := d.m.get(d.queue+63, 1)[0]; got != 0 {
		t.Errorf("a short answer: %#x", got)
	}
	d.put(queueHigh, 1<<20) // and a queue that is nowhere
	d.put(commandBell, 1)
	d.settle()
}

func TestCommandAfterRestart(t *testing.T) {
	d := newLab(t).driver(t, 0)
	d.f.nic.mu.Lock()
	d.put(queueLow, uint32(d.queue)|interfaceRestart<<interfaceShift)
	d.put(commandBell, 1)
	d.f.nic.mu.Unlock()
	d.settle()
	if got := d.m.get(0, entrySize); !bytes.Equal(got, make([]byte, entrySize)) {
		t.Errorf("wrote where there is no queue: %x", got)
	}
}

func TestCommandEvent(t *testing.T) {
	d := newLab(t).driver(t, 0)
	events := d.m.page()
	in := d.queueCommand(0x301, events)
	in[queueContext+12] = logRing
	be.PutUint64(in[eventMask:], 1<<eventCommand)
	eq := d.must(in)
	d.must(message(0x102, 16))
	if a, b := d.m.get(events, 64), d.m.get(events+64, 64); a[1] != eventCommand || be.Uint32(a[32:]) != 1<<3 || b[1] != 0 {
		t.Errorf("events %x and %x", a, b) // one, for it is not told of the command that made it
	}
	d.must(with(message(0x302, 16), 8, eq))
}

func TestComplainsOnce(t *testing.T) {
	l := newLab(t)
	var b bytes.Buffer
	l.nic.Log = slog.New(slog.NewTextHandler(&b, nil))
	d := l.driver(t, 0)
	for range 3 {
		d.wants(message(0x7ff, 16), badOperation)
	}
	if n := bytes.Count(b.Bytes(), []byte("not known")); n != 1 {
		t.Errorf("%d complaints", n)
	}
	d.put(firstUserPage+0x20, 0, 5)
	d.settle()
	if n := bytes.Count(b.Bytes(), []byte("no completion queue")); n != 1 {
		t.Errorf("%d complaints of a doorbell", n)
	}
	d.f.Reset(firmware) // which a driver that does not know of it yet rings after
	d.put(firstUserPage+0x20, 0, 6)
	d.settle()
	if n := bytes.Count(b.Bytes(), []byte("no completion queue")); n != 1 {
		t.Error("a complaint after a reset")
	}
}

// The log names what was refused as the driver's own log does.
func TestTheLogNamesWhatIsRefused(t *testing.T) {
	l := newLab(t)
	var log bytes.Buffer
	l.nic.Log = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	d := l.driver(t, 0)
	mtu := message(0x805, 32)
	mtu[11], mtu[10] = 0x03, 0x50
	for _, c := range []struct {
		in   []byte
		s    status
		want string
	}{
		{message(0x7ff, 16), badOperation, `msg="a command that is not known" number=0x7ff`},
		{with(message(0x302, 16), 8, 9), badIndex, `command="0x302 DESTROY_EQ" status=0xa`},
		{mtu, badParameter, `register="0x5003 PMTU"`},
	} {
		log.Reset()
		if d.wants(c.in, c.s); !strings.Contains(log.String(), c.want) {
			t.Errorf("want %s: %s", c.want, &log)
		}
	}
}
