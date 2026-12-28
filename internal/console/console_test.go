// SPDX-License-Identifier: Apache-2.0

package console

import (
	"bytes"
	"io"
	"net"
	"path/filepath"
	"testing"
)

type rig struct {
	*Console
	t    *testing.T
	path string
	got  chan string
}

func start(t *testing.T) *rig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{New(l), t, path, make(chan string)}
	ended := make(chan struct{})
	go func() { defer close(ended); r.Serve(func(p []byte) { r.got <- string(p) }) }()
	t.Cleanup(func() { l.Close(); <-ended })
	return r
}

func (r *rig) dial() net.Conn {
	r.t.Helper()
	c, err := net.Dial("unix", r.path)
	if err != nil {
		r.t.Fatal(err)
	}
	return c
}

// says has a client send something, by which the console has it once it is heard.
func (r *rig) says(c net.Conn, text string) {
	r.t.Helper()
	io.WriteString(c, text)
	if got := <-r.got; got != text {
		r.t.Errorf("%q was heard, not %q", got, text)
	}
}

func TestBothWays(t *testing.T) {
	r := start(t)
	r.Write([]byte("to nobody"))
	for _, name := range []string{"one", "the next"} {
		c := r.dial()
		r.says(c, name)
		text := []byte("hello " + name)
		r.Write(text)
		clear(text) // as the writer has its buffer back
		b := make([]byte, 64)
		if n, err := c.Read(b); err != nil || string(b[:n]) != "hello "+name {
			t.Errorf("%q %v", b[:n], err)
		}
		c.Close()
	}
}

// A second client is heard once the first has gone, and not before.
func TestOneAtATime(t *testing.T) {
	r := start(t)
	first, second := r.dial(), r.dial()
	defer second.Close()
	io.WriteString(second, "2")
	r.says(first, "1")
	r.says(first, "11")
	first.Close()
	if got := <-r.got; got != "2" {
		t.Errorf("%q", got)
	}
}

// A client that reads nothing holds nobody up, and gets what was first.
func TestAClientThatDoesNotRead(t *testing.T) {
	r := start(t)
	c := r.dial()
	r.says(c, "here")
	piece := bytes.Repeat([]byte{'x'}, maxPiece)
	for range 100 * depth {
		r.Write(piece)
	}
	r.says(c, "still here")
	c.(*net.UnixConn).CloseWrite()
	n, _ := io.Copy(io.Discard, c)
	if n < maxPiece || n >= 100*depth*maxPiece {
		t.Errorf("%d bytes came", n)
	}
	c.Close()
}
