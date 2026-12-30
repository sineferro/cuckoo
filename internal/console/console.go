// SPDX-License-Identifier: Apache-2.0

// Package console is the far end of a serial line: a socket whose client is what the line leads to.
package console

import (
	"bufio"
	"context"
	"net"
	"sync"

	"github.com/sineferro/libhootl/net/listen"
)

const (
	maxPiece = 4 << 10 // of text that a client sends, at a time
	depth    = 256     // pieces that wait for a client
	maxLine  = 1 << 10
)

// Console is such an end. It has one client at a time, and another waits until that has gone.
type Console struct {
	l net.Listener

	mu    sync.Mutex
	queue chan []byte // to the client, or nil while there is none
}

// accept waits for the next client, also while the computer has no descriptor for it. It ends when the listener closes.
func accept(l net.Listener) (net.Conn, error) {
	return listen.Accept(context.Background(), l.Accept, nil)
}

// New makes one of a listener.
func New(l net.Listener) *Console { return &Console{l: l} }

// Serve has clients until the listener closes, and gives what they send.
func (c *Console) Serve(got func([]byte)) error {
	for {
		client, err := accept(c.l)
		if err != nil {
			return err
		}
		c.serve(client, got)
	}
}

func (c *Console) serve(client net.Conn, got func([]byte)) {
	queue := make(chan []byte, depth)
	c.plug(queue)
	var writing sync.WaitGroup
	writing.Go(func() {
		for p := range queue {
			if _, err := client.Write(p); err != nil {
				client.Close() // and the reading ends
				return
			}
		}
	})
	b := make([]byte, maxPiece)
	for {
		n, err := client.Read(b)
		if n > 0 {
			got(b[:n])
		}
		if err != nil {
			break
		}
	}
	client.Close()
	c.plug(nil)
	close(queue)
	writing.Wait()
}

func (c *Console) plug(queue chan []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queue = queue
}

// Write gives text to the client, and waits for nobody: it is lost if there is none, or if one leaves too much unread.
func (c *Console) Write(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case c.queue <- append([]byte(nil), p...): // never, while there is none
	default:
	}
}

// Lines has clients of a line without a way back, one at a time, until the listener closes. It gives what they send by lines,
// without their ends, and with no more than the beginning of a long one.
func Lines(l net.Listener, got func(line []byte)) error {
	for {
		client, err := accept(l)
		if err != nil {
			return err
		}
		r := bufio.NewReaderSize(client, maxLine)
		for within := false; ; {
			line, more, err := r.ReadLine()
			if err != nil {
				break
			}
			if !within {
				got(line)
			}
			within = more
		}
		client.Close()
	}
}
