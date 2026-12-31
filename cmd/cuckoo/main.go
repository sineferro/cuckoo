// SPDX-License-Identifier: Apache-2.0

// Command cuckoo serves a simulated PCI Express card to QEMU: a network card, or a device that a machine lists and no more.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/sineferro/libhootl/api/endpoint"
	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/files/yamlfile"
	"github.com/sineferro/libhootl/net/unixsocket"
	"github.com/sineferro/libhootl/pcie/vfiouser"
	"github.com/spf13/cobra"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/control"
	"github.com/sineferro/cuckoo/internal/device"
	"github.com/sineferro/cuckoo/internal/dpu"
	"github.com/sineferro/cuckoo/internal/flash"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/listedfile"
	"github.com/sineferro/cuckoo/internal/pcitext"
	"github.com/sineferro/cuckoo/internal/rshim"
	"github.com/sineferro/cuckoo/internal/wire"
)

// stamped is the version, set by the linker: go build -ldflags "-X main.stamped=..."
var stamped string

func main() { os.Exit(program.Main(commands(), stamped)) }

func commands() *cobra.Command {
	root := program.New("cuckoo", "Give a virtual machine a simulated card",
		`Cuckoo gives a virtual machine of QEMU's a simulated PCI Express card.
It is a network card of the ConnectX family, or a device that the machine lists and that does nothing, such as a GPU.`,
		program.Exits(serveCommand(),
			program.Exit{Code: exitcode.Done, Text: "stopped by a signal"},
			program.Exit{Code: exitcode.Usage,
				Text: "usage error: a bad flag, or a file, a directory, a socket or an address that cannot be used or is in use"},
			program.Exit{Code: exitcode.Internal, Text: "internal error: a socket failed while it was served"}))
	root.PersistentPreRunE = program.NoneEmpty
	return root
}

const unix = "unix:" // before the path in the operator API's address

type options struct {
	file, flash, socket, listen, wire, peer, fabric string

	verbose         bool
	unit            cardfile.Unit
	pciSerialNumber pcitext.GUID

	described description
}

func serveCommand() *cobra.Command {
	var o options
	cmd := &cobra.Command{Use: "serve", Short: "Serve a card to QEMU, until a signal", Args: cobra.NoArgs,
		Long: `Serve the card that a file describes to QEMU, over vfio-user, until SIGINT, SIGTERM or SIGHUP.

Once all sockets are there it prints one line of JSON: functions has the paths of the functions' sockets, that of the
physical one first, computer those of the functions for the card's own computer if it has one, the one at the port first and then
the one at the server, rshim the paths of what the server reaches that computer by if the card's file asks for it, api the
operator API's address, as unix:/path, and wire the path of the cable's own end. Those that there are none of are left out.

In rshim function is the socket of the function for the server, console a stream socket at which cuckoo listens for the
computer's end of its console, and net and netPeer the two ends of the computer's network with the server, datagram sockets
as those of the cable, of which cuckoo has the first. log is a stream socket too: each line that comes there is a message of the
computer's in the log that the server's driver shows.

An Ethernet port has --wire and --peer, and an InfiniBand one --switch. The card's file says what the port is, unless a
setting that was made in the card and is kept in --flash says otherwise. A port without either has no cable in it.

A file of the kind ListedDevice describes a device that the machine lists and that does nothing. It has no flash and no port,
so it takes none of the options for them, --flash included.`}
	fl := cmd.Flags()
	fl.StringVar(&o.file, "card", "", "the card's `file`, or that of a listed device (required)")
	fl.StringVar(&o.flash, "flash", "",
		"the `directory` of a network card's flash, which is made if it is not there (required for such a card)")
	fl.StringVar(&o.socket, "socket", "",
		"the `path` of the function's socket; a virtual one's has .vf1 and so on behind it, and those of the card's own "+
			"computer have .port and .server, and those of its rshim .rshim, .console, .net, .net-peer and .log (required)")
	fl.StringVar(&o.unit.SerialNumber, "serial-number", "", "the board's serial number, in the place of the file's")
	fl.Var(&o.unit.MAC, "mac", "the port's address, as 02:00:00:00:71:01, in the place of the file's")
	fl.Var(&o.unit.GUID, "guid", "the port's GUID, as 02:00:00:03:00:00:71:01, in the place of the file's")
	fl.Var(&o.pciSerialNumber, "pci-serial-number",
		"a listed device's serial number of PCI Express, as 02:00:00:03:00:00:91:01, in the place of the file's")
	fl.StringVar(&o.listen, "listen", "", "the operator API's `address`: unix:/path. Without it there is none")
	fl.StringVar(&o.wire, "wire", "", "the `path` of an Ethernet port's own end of its cable, a Unix datagram socket")
	fl.StringVar(&o.peer, "peer", "",
		"the `path` of the other end, which goes with --wire; the link is up while a program has it")
	fl.StringVar(&o.fabric, "switch", "", "the `address` of the switch of an InfiniBand port, such as 192.0.2.1:8432")
	fl.BoolVar(&o.verbose, "verbose", false, "log refused requests")
	for _, name := range []string{"card", "flash", "socket"} {
		if err := cmd.MarkFlagRequired(name); err != nil {
			panic(err)
		}
	}
	cmd.MarkFlagsRequiredTogether("wire", "peer")
	cmd.MarkFlagsMutuallyExclusive("wire", "switch")
	cmd.PreRunE = func(*cobra.Command, []string) error { // before Cobra looks for what is required
		if !fl.Changed("card") {
			return nil
		}
		if o.described = describe(o.file); o.described.kind == card {
			return nil
		}
		return fl.SetAnnotation("flash", cobra.BashCompOneRequiredFlag, []string{"false"})
	}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if path, isUnix := strings.CutPrefix(o.listen, unix); isUnix && path != "" { // the ready line has the whole path
			path, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			o.listen = unix + path
		}
		if err := o.described.takes(cmd); err != nil {
			return err
		}
		program.OutliveReaders() // or the machine would lose its card with them
		h := &slog.HandlerOptions{}
		if o.verbose {
			h.Level = slog.LevelDebug
		}
		does := serve
		if o.described.kind == listedfile.Kind {
			does = serveListed
		}
		err := does(cmd.Context(), o, slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), h)), func(r ready) {
			json.NewEncoder(cmd.OutOrStdout()).Encode(r) //nolint:errcheck // the card is served without a reader too
		})
		return coded(err)
	}
	return cmd
}

// coded has an error end the program as its help says.
func coded(err error) error {
	if errors.Is(err, errServing) {
		return exitcode.Internal.Of(err)
	}
	return exitcode.Usage.Of(err)
}

// errServing is of a card that was there. All other errors are of what the options name.
var errServing = errors.New("the card is served no more")

// ready is what a script needs to go on.
type ready struct {
	Functions []string `json:"functions"`
	Computer  []string `json:"computer,omitempty"`
	Rshim     *way     `json:"rshim,omitempty"`
	API       string   `json:"api,omitempty"`
	Wire      string   `json:"wire,omitempty"`
}

// adapter is what a card's file says of its adapter.
func adapter(c cardfile.Card, f cardfile.Family) hca.Config {
	return hca.Config{
		Hardware: f.Hardware, Device: c.PCI.ID.Device, PSID: c.Firmware.PSID, MAC: uint64(c.Unit.MAC), GUID: uint64(c.Unit.GUID),
		VFs: c.SRIOV.MaxVFs, Speed: int(c.Port.Speed), Lanes: c.Port.Lanes,
	}
}

// sockets are the paths of the functions' sockets in the order of device.Card.Functions, for the server and the card's computer.
func (o *options) sockets(c cardfile.Card) (server, computer []string) {
	server = []string{o.socket}
	for n := range c.SRIOV.MaxVFs {
		server = append(server, fmt.Sprintf("%s.vf%d", o.socket, n+1))
	}
	if c.Computer != nil {
		computer = []string{o.socket + ".port", o.socket + ".server"}
	}
	return server, computer
}

// apart refuses a path that two sockets would have. A cable with one path for both ends is even joined, to itself.
func apart(paths ...string) error {
	had := map[string]bool{}
	for _, path := range paths {
		if path == "" {
			continue
		}
		at, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		if had[at] {
			return fmt.Errorf("%s is the path of two sockets: give each its own", path)
		}
		had[at] = true
	}
	return nil
}

func serve(ctx context.Context, o options, log *slog.Logger, tell func(ready)) error {
	if o.described.err != nil {
		return o.described.err
	}
	c, family, err := cardfile.From(bytes.NewReader(o.described.text), o.file, o.unit)
	if errors.Is(err, yamlfile.ErrKind) {
		return fmt.Errorf("%w or %s", err, listedfile.Kind)
	}
	if err != nil {
		return err
	}
	is := ready{Wire: o.wire}
	is.Functions, is.Computer = o.sockets(c)
	is.Rshim = wayOf(c, o.socket)
	api := strings.TrimPrefix(o.listen, unix)
	if err := apart(slices.Concat([]string{api, o.wire, o.peer}, is.Functions, is.Computer, is.Rshim.paths())...); err != nil {
		return err
	}
	f, err := flash.Open(o.flash)
	if err != nil {
		return err
	}
	defer f.Close()
	port := adapter(c, family)
	port.Wire, port.Fabric, port.Log = wire.None(), wire.None(), log
	cable := wire.None()
	if o.wire != "" {
		if cable, err = wire.Open(o.wire, o.peer, log); err != nil {
			return err
		}
		defer cable.Close()
		port.Wire = cable
	}
	if o.fabric != "" {
		cable, err := wire.Dial(o.fabric)
		if err != nil {
			return err
		}
		defer cable.Close()
		port.Fabric = cable
	}
	made, err := adapters(c, port, cable)
	if err != nil {
		return err
	}
	defer made.end()
	card := device.New(c, family, f, made.function, made.inside, log)
	why := ""
	if card.InfiniBand() != (c.Port.Type == cardfile.InfiniBand) {
		why = ", by the setting LINK_TYPE_P1 that is kept in " + o.flash
	}
	switch {
	case o.wire != "" && card.InfiniBand():
		return fmt.Errorf("--wire is for an Ethernet port, and this card's is InfiniBand%s: it wants --switch", why)
	case o.fabric != "" && !card.InfiniBand():
		return fmt.Errorf("--switch is for an InfiniBand port, and this card's is Ethernet%s: it wants --wire and --peer", why)
	}

	var functions []*vfiouser.Function
	for _, f := range card.Functions() {
		functions = append(functions, f.Function)
	}
	var beside *rshim.Device
	var others []func() error
	if is.Rshim != nil {
		b, err := is.Rshim.open(card, o.flash, log)
		if err != nil {
			return err
		}
		defer b.end()
		beside, functions, others = b.Device, append(functions, b.Function), append(others, b.talk...)
	}
	return attend(ctx, o, c.Name, is, functions,
		control.Handler(card, made.server, made.atPort, beside, log), log, tell, others...)
}

// made is what a card has of adapters: one, or those of a card with a computer of its own and what joins them.
type made struct {
	server   *hca.NIC
	atPort   func(func(*hca.NIC)) // with the one that has the cable
	function func(hca.Place) hca.HCA
	inside   device.Inside
	end      func()
}

func adapters(c cardfile.Card, port hca.Config, cable *wire.Wire) (made, error) {
	port.Clock = clock.Real()
	if c.Computer == nil {
		nic := hca.New(port)
		same := func(do func(*hca.NIC)) { do(nic) }
		return made{nic, same, func(p hca.Place) hca.HCA { return nic.Function(p) }, nil, nic.Close}, nil
	}
	all, err := dpu.New(port, cable)
	if err != nil {
		return made{}, err
	}
	return made{all.Server(), all.AtPort, all.Function, all, all.Close}, nil
}

// attend has the functions at their sockets, the operator API at its own, and what others do, until the context ends.
func attend(ctx context.Context, o options, name string, is ready, functions []*vfiouser.Function,
	operate http.Handler, log *slog.Logger, tell func(ready), others ...func() error) error {
	ended := make(chan error, 1)
	end := func(err error) {
		select {
		case ended <- err:
		default:
		}
	}
	sockets := slices.Concat(is.Functions, is.Computer)
	if is.Rshim != nil {
		sockets = append(sockets, is.Rshim.Function)
	}
	for _, other := range others {
		go func() { end(other()) }()
	}
	var api *endpoint.Server
	if o.listen != "" {
		var err error
		if api, err = endpoint.Open(endpoint.Config{Address: o.listen, NoTokens: true, Log: log}); err != nil {
			return err
		}
		defer api.Close()
		is.API = api.Ready().API
	}
	listeners := make([]*unixsocket.Listener, len(functions))
	// The physical function comes last, so that who sees its socket can attach any.
	for n := len(functions) - 1; n >= 0; n-- {
		l, err := unixsocket.Listen(sockets[n])
		if err != nil {
			return err
		}
		defer l.Close()
		listeners[n] = l
	}
	serving, stop := context.WithCancel(ctx)
	var machines sync.WaitGroup
	defer func() { stop(); machines.Wait() }() // as a process that is gone has reset the sockets of its machines
	if api != nil {
		machines.Go(func() {
			if err := api.Serve(serving, operate); err != nil {
				end(err)
			}
		})
	}
	for n, l := range listeners {
		machines.Go(func() {
			if err := vfiouser.Serve(serving, l, functions[n], log.With("function", n)); err != nil {
				end(err)
			}
		})
	}
	log.Info("the card is served", "name", name, "version", program.Version())
	tell(is)
	select {
	case err := <-ended:
		return fmt.Errorf("%w: %w", errServing, err)
	case <-ctx.Done():
		return nil
	}
}
