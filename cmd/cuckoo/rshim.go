// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log/slog"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/net/unixsocket"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/console"
	"github.com/sineferro/cuckoo/internal/device"
	"github.com/sineferro/cuckoo/internal/rshim"
	"github.com/sineferro/cuckoo/internal/wire"
)

// way is what the server reaches the card's own computer by: the socket of a function, and those of the computer's end.
type way struct {
	Function string `json:"function"`
	Console  string `json:"console"`
	Net      string `json:"net"`
	NetPeer  string `json:"netPeer"`
	Log      string `json:"log"`
}

// wayOf gives the paths of a card's, or nil.
func wayOf(c cardfile.Card, socket string) *way {
	if c.Computer == nil || !c.Computer.Rshim {
		return nil
	}
	return &way{socket + ".rshim", socket + ".console", socket + ".net", socket + ".net-peer", socket + ".log"}
}

func (w *way) paths() []string {
	if w == nil {
		return nil
	}
	return []string{w.Function, w.Console, w.Net, w.NetPeer, w.Log}
}

// beside is the function with what it needs of this computer.
type beside struct {
	*rshim.Device
	talk []func() error // each has whoever comes to the console or the log, until the end
	end  func()
}

// open makes the function and the computer's end of it. The files of what is pushed are in a directory.
func (w *way) open(card *device.Card, dir string, log *slog.Logger) (*beside, error) {
	l, err := unixsocket.Listen(w.Console)
	if err != nil {
		return nil, err
	}
	log = log.With("function", "rshim")
	network, err := wire.Open(w.Net, w.NetPeer, log)
	if err != nil {
		l.Close()
		return nil, err
	}
	lines, err := unixsocket.Listen(w.Log)
	if err != nil {
		network.Close()
		l.Close()
		return nil, err
	}
	line := console.New(l)
	now := clock.Real()
	d := rshim.New(rshim.Config{
		PCI: card.Common(), Card: card.Shown, Dir: dir, Wire: network, Console: line,
		First: uint64(now.Now().UnixMilli()), // which no earlier start had
		Clock: now, Log: log,
	})
	card.Join(d)
	return &beside{d, []func() error{
		func() error { return line.Serve(d.Type) },
		func() error { return console.Lines(lines, d.Report) },
	}, func() { l.Close(); lines.Close(); d.Close(); network.Close() }}, nil
}
