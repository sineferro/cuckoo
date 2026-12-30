// SPDX-License-Identifier: Apache-2.0

package console

import (
	"bytes"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/testing/await"
	"github.com/sineferro/libhootl/testing/isolate"
)

type rig struct {
	*Console
	t    *testing.T
	path string
	got  chan string
}

func start(t *testing.T) *rig {
	t.Helper()
	path := filepath.Join(isolate.SocketDir(t), "s")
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

// Each line is told once, whatever pieces it comes in, and one that its client has not ended too.
func TestLines(t *testing.T) {
	path := filepath.Join(isolate.SocketDir(t), "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	got, ended := make(chan string), make(chan error)
	go func() { ended <- Lines(l, func(line []byte) { got <- string(line) }) }()
	r := &rig{t: t, path: path}
	if longest := len("WARN ") + 1008; maxLine < longest {
		t.Error("the longest message of the log does not fit with its level")
	}
	long := strings.Repeat("x", 3*maxLine)
	first, second := r.dial(), r.dial()
	io.WriteString(second, "of another\n")
	second.Close()
	go func() {
		for _, text := range []string{"o", "ne\ntwo\r", "\n\n" + long, long, "\nthree\ncut"} {
			io.WriteString(first, text)
		}
		first.(*net.UnixConn).CloseWrite()
	}()
	for _, want := range []string{"one", "two", "", long[:maxLine], "three", "cut", "of another"} {
		if line := <-got; line != want {
			t.Errorf("%.30q of %d bytes, and not %.30q", line, len(line), want)
		}
	}
	if n, err := first.Read(make([]byte, 1)); err != io.EOF {
		t.Error("the connection of a client that has gone is open still:", n, err)
	}
	first.Close()
	l.Close()
	if err := <-ended; !errors.Is(err, net.ErrClosed) {
		t.Error(err)
	}
}

// short is a listener that finds no descriptor for the first connection.
type short struct {
	net.Listener
	was bool
}

func (s *short) Accept() (net.Conn, error) {
	if !s.was {
		s.was = true
		return nil, &net.OpError{Op: "accept", Net: "unix", Err: syscall.EMFILE}
	}
	return s.Listener.Accept()
}

// The program ends with either of the two, so a shortage of descriptors that passes may end none.
func TestAShortageOfDescriptors(t *testing.T) {
	for name, serve := range map[string]func(net.Listener, func([]byte)) error{
		"the console": func(l net.Listener, got func([]byte)) error { return New(l).Serve(got) },
		"the log":     Lines,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(isolate.SocketDir(t), "s")
			l, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			got, ended := make(chan string, 1), make(chan error, 1)
			go func() { ended <- serve(&short{Listener: l}, func(p []byte) { got <- string(bytes.TrimSpace(p)) }) }()
			c := (&rig{t: t, path: path}).dial()
			io.WriteString(c, "here\n")
			select {
			case text := <-got:
				if text != "here" {
					t.Errorf("%q", text)
				}
			case err := <-ended:
				t.Fatal("it has ended:", err)
			}
			c.Close()
			l.Close()
			if err := await.Within(t, ended, "the end"); !errors.Is(err, net.ErrClosed) {
				t.Error(err)
			}
		})
	}
}
