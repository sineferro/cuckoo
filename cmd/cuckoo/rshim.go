// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log/slog"
	"time"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/clock"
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
}

// wayOf gives the paths of a card's, or nil.
func wayOf(c cardfile.Card, socket string) *way {
	if c.Computer == nil || !c.Computer.Rshim {
		return nil
	}
	return &way{socket + ".rshim", socket + ".console", socket + ".net", socket + ".net-peer"}
}

func (w *way) paths() []string {
	if w == nil {
		return nil
	}
	return []string{w.Function, w.Console, w.Net, w.NetPeer}
}

// beside is the function with what it needs of this computer.
type beside struct {
	*rshim.Device
	talk func() error // has whoever comes to the console, until the end
	end  func()
}

// open makes the function and the computer's end of it. The files of what is pushed are in a directory.
func (w *way) open(card *device.Card, dir string, log *slog.Logger) (*beside, error) {
	l, endOf, err := listen(w.Console)
	if err != nil {
		return nil, err
	}
	log = log.With("function", "rshim")
	network, err := wire.Open(w.Net, w.NetPeer, log)
	if err != nil {
		endOf()
		return nil, err
	}
	line := console.New(l)
	d := rshim.New(rshim.Config{
		PCI: card.Common(), Card: card.Shown, Dir: dir, Wire: network, Console: line,
		First: clock.Date(), Clock: clock.New(250 * time.Millisecond), Log: log,
	})
	card.Join(d)
	return &beside{d, func() error { return line.Serve(d.Type) }, func() { endOf(); d.Close(); network.Close() }}, nil
}
