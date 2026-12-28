// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log/slog"
	"testing"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/wire"
)

// The operator API acts at the server's adapter, and at the one that has the cable. They are told apart by their addresses.
func TestWhoseAdapterIsWhose(t *testing.T) {
	for file, apart := range map[string]uint64{"bluefield-3-dpu": 1, "bluefield-3-ethernet": 0} {
		c, family, err := cardfile.Read("../../examples/"+file+".yaml", cardfile.Unit{})
		if err != nil {
			t.Fatal(err)
		}
		of := adapter(c, family)
		of.Wire, of.Fabric, of.Log = wire.None(), wire.None(), slog.New(slog.DiscardHandler)
		made, err := adapters(c, of, wire.None())
		if err != nil {
			t.Fatal(err)
		}
		var port uint64
		made.atPort(func(n *hca.NIC) { port = n.MAC })
		if own := uint64(c.Unit.MAC); made.server.MAC != own || port != own+apart {
			t.Errorf("%s: the server's has %x, and that at the cable %x", file, made.server.MAC, port)
		}
		made.end()
	}
}
