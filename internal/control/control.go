// SPDX-License-Identifier: Apache-2.0

// Package control serves the operator API of a card or a listed device, by which a person or a program looks at it and breaks
// it: HTTP over a Unix socket. It decides nothing. The tables in calls.go, orders.go and listed.go are all that the API has, and
// api.go makes the calls and their document of it.
package control

import (
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/sineferro/cuckoo/internal/device"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/listed"
	"github.com/sineferro/cuckoo/internal/rshim"
)

// What one client can take, and all together. A client that is one too many waits until another goes, which one that does nothing
// is made to.
const (
	maxClients = 64
	maxHeader  = 8 << 10
	maxBody    = 4 << 10
	headerIn   = 5 * time.Second
	bodyIn     = 5 * time.Second
	callIn     = headerIn + bodyIn // also where the body is one that nobody reads
	answerIn   = 30 * time.Second  // the act included, which may wait for the adapter's work
	idleFor    = 10 * time.Second
)

// Serve answers all who come, until the listener closes. The adapter is the server's, and atPort does something
// with the one that has the cable. The function beside them is nil for a card that has none.
func Serve(l net.Listener, c *device.Card, n *hca.NIC, atPort func(func(*hca.NIC)), beside *rshim.Device,
	log *slog.Logger) error {
	return serve(l, handler(c, n, atPort, beside, log), log)
}

// ServeListed is Serve for a listed device.
func ServeListed(l net.Listener, d *listed.Device, log *slog.Logger) error {
	return serve(l, listedHandler(d, log), log)
}

func serve(l net.Listener, h http.Handler, log *slog.Logger) error {
	s := &http.Server{
		Handler: h, MaxHeaderBytes: maxHeader, ReadHeaderTimeout: headerIn, ReadTimeout: callIn,
		WriteTimeout: answerIn, IdleTimeout: idleFor, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	defer s.Close()
	return s.Serve(&bounded{Listener: l, room: make(chan struct{}, maxClients)})
}

// bounded is a listener with so many connections at a time.
type bounded struct {
	net.Listener
	room chan struct{}
}

func (b *bounded) Accept() (net.Conn, error) {
	c, err := b.Listener.Accept()
	if err != nil {
		return nil, err
	}
	b.room <- struct{}{}
	return &client{Conn: c, leave: sync.OnceFunc(func() { <-b.room })}, nil
}

type client struct {
	net.Conn
	leave func()
}

func (c *client) Close() error {
	defer c.leave()
	return c.Conn.Close()
}
