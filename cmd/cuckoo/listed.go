// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/sineferro/cuckoo/internal/control"
	"github.com/sineferro/cuckoo/internal/listed"
	"github.com/sineferro/cuckoo/internal/listedfile"
	"github.com/sineferro/cuckoo/internal/program"
	"github.com/sineferro/cuckoo/internal/vfiouser"
	"github.com/sineferro/cuckoo/internal/yamlfile"
)

// description is the file that --card names. It is read once, as it may be a pipe.
type description struct {
	text []byte
	kind string // "" if that cannot be read. All but a listed device's is for the reader of cards, which says what is wrong
	err  error
}

const card = "Card" // the kind of a network card's file

const maxFile = 2 << 20 // more than a file of either kind may have, so that its reader sees that

func describe(path string) (d description) {
	file, err := os.Open(path)
	if err != nil {
		return description{err: err}
	}
	defer file.Close()
	if d.text, err = io.ReadAll(io.LimitReader(file, maxFile)); err != nil {
		return description{err: yamlfile.At(path, err)}
	}
	var head struct{ Kind string }
	if yaml.Unmarshal(d.text, &head) == nil {
		d.kind = head.Kind
	}
	return d
}

// takes refuses the options that are for the other kind of file.
func (d *description) takes(cmd *cobra.Command) error {
	var of string
	var not []string
	switch d.kind {
	case card:
		of, not = listedfile.Kind, []string{"pci-serial-number"}
	case listedfile.Kind:
		of, not = card, []string{"flash", "mac", "guid", "wire", "peer", "switch"}
	}
	for _, name := range not {
		if cmd.Flags().Changed(name) {
			return program.Usagef("--%s is for a file of the kind %s, and this one is of %s", name, of, d.kind)
		}
	}
	return nil
}

func serveListed(ctx context.Context, o options, log *slog.Logger, tell func(ready)) error {
	f, err := listedfile.From(bytes.NewReader(o.described.text), o.file,
		listedfile.Unit{SerialNumber: o.unit.SerialNumber, PCISerialNumber: o.pciSerialNumber})
	if err != nil {
		return err
	}
	if err := apart(strings.TrimPrefix(o.listen, unix), o.socket); err != nil {
		return err
	}
	d := listed.New(f)
	return attend(ctx, o, f.Name, ready{Functions: []string{o.socket}}, []vfiouser.Device{d},
		func(l net.Listener) error { return control.ServeListed(l, d, log) }, log, tell)
}
