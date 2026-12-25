// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"testing"
)

// echo answers a command with its opcode as the status, and turns the mailbox over.
type echo struct{ ran int }

func (e *echo) Execute(opcode uint16, mailbox []byte) byte {
	e.ran++
	for i := range mailbox {
		mailbox[i] = ^mailbox[i]
	}
	return byte(opcode)
}

func start() (*Gateway, *echo) {
	e := &echo{}
	return &Gateway{Hardware: 0x218, Commands: e}, e
}

func (g *Gateway) get(t *testing.T, space, at uint32) uint32 {
	t.Helper()
	g.writeWord(control, space)
	g.writeWord(address, at)
	if got := g.readWord(address); got != at|1<<31 {
		t.Fatalf("the flag after a read: %#x", got)
	}
	return g.readWord(data)
}

func (g *Gateway) put(t *testing.T, space, at, v uint32) {
	t.Helper()
	g.writeWord(control, space)
	g.writeWord(data, v)
	g.writeWord(address, at|1<<31)
	if got := g.readWord(address); got != at {
		t.Fatalf("the flag after a write: %#x", got)
	}
}

func TestSpaces(t *testing.T) {
	g, _ := start()
	for space, want := range map[uint32]uint32{1: 1 << 29, 2: 1 << 29, 3: 1 << 29, 0xa: 1 << 29, 0: 0, 7: 0} {
		g.writeWord(control, 0xffff0000|space)
		if got := g.readWord(control); got != want|space {
			t.Errorf("space %d: %#x", space, got)
		}
	}
	if got := g.get(t, 2, hardwareAt); got != 0x218 {
		t.Errorf("%#x", got)
	}
	if got := g.get(t, 2, 0x1234); got != 0 {
		t.Errorf("%#x", got)
	}
}

func TestSemaphores(t *testing.T) {
	g, _ := start()
	first, second := g.readWord(counter), g.readWord(counter)
	if first == second {
		t.Error("two readers with one number")
	}
	g.writeWord(semaphore, first)
	g.writeWord(semaphore, second)
	if got := g.readWord(semaphore); got != first {
		t.Error("taken twice", got)
	}
	g.writeWord(semaphore, 0)
	g.writeWord(semaphore, second)
	if got := g.readWord(semaphore); got != second {
		t.Error("not given back", got)
	}
	g.put(t, 0xa, 4, 77)
	g.put(t, 0xa, 4, 78)
	if a, b := g.get(t, 0xa, 4), g.get(t, 0xa, 0); a != 77 || b != 0 {
		t.Error(a, b)
	}
	g.put(t, 0xa, 4*semaphores, 1)
	if got := g.get(t, 0xa, 4*semaphores); got != 0 {
		t.Error(got)
	}
}

func TestCommand(t *testing.T) {
	g, e := start()
	if got := g.get(t, 3, sizeAt); got != mailboxLen {
		t.Errorf("size %#x", got)
	}
	g.put(t, 3, mailboxAt+mailboxLen-4, 0x01020304)
	g.put(t, 3, mailboxAt+mailboxLen-3, 9)
	g.put(t, 3, commandAt, 0x00420000)
	if e.ran != 0 {
		t.Error("it ran before it was told to")
	}
	g.put(t, 3, commandAt, 0x0042ff01)
	if got := g.get(t, 3, commandAt); got != 0x00424200 || e.ran != 1 {
		t.Errorf("%#x, ran %d times", got, e.ran)
	}
	last := g.Mailbox[mailboxLen-4:]
	if got := g.get(t, 1, mailboxAt+mailboxLen-4); got != 0xfefdfcfb || !bytes.Equal(last, []byte{0xfe, 0xfd, 0xfc, 0xfb}) {
		t.Errorf("%#x", got)
	}
}

func TestBytes(t *testing.T) {
	g, _ := start()
	g.Write(data, []byte{1, 2, 3, 4})
	g.Write(data, []byte{9, 9})
	g.Write(data+2, []byte{9, 9})
	b := make([]byte, 2)
	if g.Read(data+1, b); !bytes.Equal(b, []byte{2, 3}) {
		t.Error(b)
	}
}

func FuzzGateway(f *testing.F) {
	f.Add([]byte{4, 3, 0, 0, 0, 0x14, 1, 0, 1, 0x90, 0x10, 0, 0, 0, 0x80})
	f.Add([]byte{4, 0xa, 0, 0, 0, 0x10, 0, 1, 0, 0, 0x10, 0xff, 0xff, 0xff, 0xff})
	f.Fuzz(func(_ *testing.T, b []byte) {
		g, _ := start()
		for ; len(b) >= 5; b = b[5:] {
			g.Write(int(b[0]&0x1f), b[1:5])
			g.Read(int(b[0]&0x1f), make([]byte, 4))
		}
	})
}
