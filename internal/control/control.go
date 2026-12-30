// SPDX-License-Identifier: Apache-2.0

// Package control has the operator API of a card or a listed device, by which a person or a program looks at it and breaks
// it: HTTP over a Unix socket. It decides nothing. The tables in calls.go, orders.go and listed.go are all that the API has, and
// api.go makes the calls and their document of it.
package control

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/sineferro/cuckoo/internal/device"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/listed"
	"github.com/sineferro/cuckoo/internal/rshim"
)

const (
	maxBody  = 4 << 10
	answerIn = 60 * time.Second // for each piece of a long answer
)

// Handler answers for a card. The adapter is the server's, and atPort does something with the one that has the cable. The
// function beside them is nil for a card that has none.
func Handler(c *device.Card, n *hca.NIC, atPort func(func(*hca.NIC)), beside *rshim.Device, log *slog.Logger) http.Handler {
	return newAPI(info(), groups, append(calls(c, n, atPort, beside), orderCalls(beside)...), acts(log)).Open()
}

// ListedHandler is Handler for a listed device.
func ListedHandler(d *listed.Device, log *slog.Logger) http.Handler {
	return newAPI(listedInfo(), listedGroups, listedCalls(d), acts(log)).Open()
}
