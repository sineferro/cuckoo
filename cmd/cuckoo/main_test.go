// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/net/unixsocket"
	"github.com/sineferro/libhootl/testing/isolate"

	"github.com/sineferro/cuckoo/internal/flash"
)

const (
	ethernet   = " --card ../../examples/connectx-7-ethernet.yaml"
	infiniBand = " --card ../../examples/connectx-8-infiniband.yaml"
	listedGPU  = " --card ../../examples/listed-gpu.yaml"
	bluefield  = " --card ../../examples/bluefield-3-dpu.yaml"
)

// run does a command line that a signal ends as soon as it serves.
func run(t *testing.T, args string, stdout, stderr io.Writer) exitcode.Code {
	stopped, stop := context.WithCancel(t.Context())
	stop()
	return program.Run(stopped, commands(), strings.Fields(args), stdout, stderr)
}

func TestServe(t *testing.T) {
	dir := isolate.SocketDir(t)
	os.WriteFile(filepath.Join(dir, "file"), nil, 0o600)
	os.WriteFile(filepath.Join(dir, "other"), []byte("apiVersion: cuckoo/v0\nkind: Gpu\n"), 0o600)
	alone := " --socket " + dir + "/socket"
	at := " --flash " + dir + "/state" + alone
	const noAddress = "this API has no tokens, so its address is unix:/path"
	for _, c := range []struct {
		args   string
		code   exitcode.Code
		stderr string
	}{
		{"serve", exitcode.Usage, `required flag(s) "card", "flash", "socket" not set`},
		{"serve --crad x", exitcode.Usage, "unknown flag: --crad\nsee cuckoo serve --help\n"},
		{"serve" + ethernet + at + " more", exitcode.Usage, `unknown command "more"`},
		{"serve" + ethernet + at + " --wire x", exitcode.Usage, "[wire peer] are set they must all be set"},
		{"serve --card /nowhere/card.yaml" + at, exitcode.Usage, "cuckoo serve: open /nowhere/card.yaml"},
		{"serve" + ethernet + " --flash " + dir + "/file --socket " + dir + "/socket", exitcode.Usage, "file"},
		{"serve" + ethernet + " --flash " + dir + "/state --socket /nowhere/socket", exitcode.Usage, "/nowhere/socket"},
		{"serve" + ethernet + at + " --mac 03", exitcode.Usage, `"03" is not six bytes`},
		{"serve" + ethernet + at + " --mac 03:00:00:00:00:01", exitcode.Usage, "/unit/mac: a multicast address"},
		{"serve" + ethernet + at + " --switch 127.0.0.1:8432", exitcode.Usage, "--switch is for an InfiniBand port"},
		{"serve" + infiniBand + at + " --wire x --peer y", exitcode.Usage, "--wire is for an Ethernet port"},
		{"serve" + infiniBand + at + " --switch nowhere", exitcode.Usage, "nowhere"},
		{"serve" + ethernet + at + " --mac 00:00:00:00:00:00", exitcode.Usage, "all zeros"},
		{"serve" + ethernet + at + " --serial-number=", exitcode.Usage, "--serial-number is given and empty"},
		{"serve" + ethernet + at + " --listen=", exitcode.Usage, "--listen is given and empty"},
		{"serve" + ethernet + at + " --listen " + dir + "/api", exitcode.Usage, noAddress},
		{"serve" + ethernet + at + " --listen 127.0.0.1:80", exitcode.Usage, noAddress},
		{"serve" + ethernet + at + " --listen tcp:/path", exitcode.Usage, noAddress},
		{"serve" + ethernet + at + " --listen unix:", exitcode.Usage, `the operator API: "unix:"`},
		{"serve" + ethernet + at + " --wire= --peer=", exitcode.Usage, "--peer is given and empty"},
		{"serve" + ethernet + at + " --switch=", exitcode.Usage, "--switch is given and empty"},
		{"serve" + ethernet + at + " --wire x --peer ./x", exitcode.Usage, "./x is the path of two sockets"},
		{"serve" + ethernet + at + " --listen unix:" + dir + "/socket", exitcode.Usage, "is the path of two sockets"},
		{"serve" + ethernet + at + " --listen unix:" + dir + "/socket.vf8", exitcode.Usage, "is the path of two sockets"},
		{"serve" + ethernet + at + " --listen unix:" + dir + "/socket.vf9", exitcode.Done,
			`msg="the card is served" name=SIM-CX7-1E version=`},
		{"serve" + infiniBand + at, exitcode.Done, "the card is served"},
		{"serve" + bluefield + at, exitcode.Done, "the card is served"},
		{"serve" + bluefield + at + " --listen unix:" + dir + "/socket.port", exitcode.Usage, "is the path of two sockets"},
		{"serve" + ethernet + " --socket " + dir + "/socket", exitcode.Usage, `required flag(s) "flash" not set`},
		{"serve" + ethernet + at + " --pci-serial-number 02:00:00:00:00:00:00:01", exitcode.Usage,
			"--pci-serial-number is for a file of the kind ListedDevice"},
		{"serve --card " + dir + "/file" + at, exitcode.Usage, dir + "/file holds no document"},
		{"serve --card " + dir + "/other" + at, exitcode.Usage, `/kind: "Gpu", expected Card or ListedDevice`},

		{"serve" + listedGPU, exitcode.Usage, `required flag(s) "socket" not set`},
		{"serve" + listedGPU + at, exitcode.Usage, "--flash is for a file of the kind Card, and this one is of ListedDevice"},
		{"serve" + listedGPU + alone + " --wire x --peer y", exitcode.Usage, "--wire is for a file of the kind Card"},
		{"serve" + listedGPU + alone + " --switch x", exitcode.Usage, "--switch is for a file of the kind Card"},
		{"serve" + listedGPU + alone + " --mac 02:00:00:00:00:01", exitcode.Usage, "--mac is for a file of the kind Card"},
		{"serve" + listedGPU + alone + " --guid 02:00:00:00:00:00:00:01", exitcode.Usage,
			"--guid is for a file of the kind Card"},
		{"serve" + listedGPU + alone + " --serial-number \u00e9", exitcode.Usage, "listed-gpu.yaml: /unit/serialNumber: wants"},
		{"serve" + listedGPU + alone + " --listen unix:" + dir + "/socket", exitcode.Usage, "is the path of two sockets"},
		{"serve" + listedGPU + alone, exitcode.Done, `msg="the card is served" name=SIM-GPU version=`},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t, c.args, &stdout, &stderr)
		if code != c.code || !strings.Contains(stderr.String(), c.stderr) ||
			(code == exitcode.Done) != (stdout.Len() > 0) {
			t.Errorf("%q: %d, %q, %q", c.args, code, &stdout, &stderr)
		}
	}
}

// Only a card's file asks for a flash. What is wrong with any other is said first.
func TestAFileThatIsNoCards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	for text, says := range map[string]string{
		"":                                       path + " holds no document",
		"apiVersion: cuckoo/v0\nkind: Card\n\tx": path + " is not YAML",
		"apiVersion: cuckoo/v0\nkind: Gpu\n":     `/kind: "Gpu", expected Card or ListedDevice`,
		"apiVersion: cuckoo/v0\nkind: Card\n":    `required flag(s) "flash" not set`,
	} {
		os.WriteFile(path, []byte(text), 0o600)
		for _, more := range []string{"", " --pci-serial-number 02:00:00:00:00:00:00:01"} {
			var stderr bytes.Buffer
			code := run(t, "serve --card "+path+" --socket "+path+".socket"+more, io.Discard, &stderr)
			if code != exitcode.Usage || !strings.Contains(stderr.String(), says) {
				t.Errorf("%q%s: %d, %s", text, more, code, &stderr)
			}
		}
	}
	for args, says := range map[string]string{
		"serve --socket x --card /nowhere/card.yaml": "cuckoo serve: open /nowhere/card.yaml",
		"serve --socket x --card=":                   "--card is given and empty",
		"serve --socket x":                           `required flag(s) "card", "flash" not set`,
	} {
		var stderr bytes.Buffer
		if code := run(t, args, io.Discard, &stderr); code != exitcode.Usage || !strings.Contains(stderr.String(), says) {
			t.Errorf("%s: %d, %s", args, code, &stderr)
		}
	}
}

// A setting that was made in the card has the last word on what its port is.
func TestPortBySetting(t *testing.T) {
	const linkType, infiniBandPort = 1<<24 | 1<<16 | 18, 1 << 2
	dir := isolate.SocketDir(t)
	f, err := flash.Open(dir + "/state")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Set(linkType, []byte{0, 0, 0, infiniBandPort}); err != nil {
		t.Fatal(err)
	}
	f.Close()
	args := "serve" + ethernet + " --flash " + dir + "/state --socket " + dir + "/socket"
	for _, c := range []struct {
		more, says string
		code       exitcode.Code
	}{
		{"--switch 127.0.0.1:8432", "", exitcode.Done},
		{"--wire " + dir + "/wire --peer " + dir + "/peer",
			"this card's is InfiniBand, by the setting LINK_TYPE_P1 that is kept in " + dir + "/state: it wants --switch",
			exitcode.Usage},
	} {
		var stderr bytes.Buffer
		if code := run(t, args+" "+c.more, io.Discard, &stderr); code != c.code || !strings.Contains(stderr.String(), c.says) {
			t.Errorf("%s: %d, %s", c.more, code, &stderr)
		}
	}
}

func TestReady(t *testing.T) {
	dir := isolate.SocketDir(t)
	socket := dir + "/socket"
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	out, in := io.Pipe()
	ended := make(chan exitcode.Code)
	go func() {
		ended <- program.Run(ctx, commands(), strings.Fields("serve"+bluefield+" --flash "+dir+"/state --socket "+socket+
			" --listen unix:"+dir+"/api --wire "+dir+"/wire --peer "+dir+"/peer"), in, io.Discard)
		in.Close()
	}()
	var said struct {
		Functions, Computer []string
		API, Wire           string
	}
	lines := json.NewDecoder(out)
	if err := lines.Decode(&said); err != nil {
		t.Fatal(err)
	}
	want := []string{socket}
	for _, n := range "12345678" {
		want = append(want, socket+".vf"+string(n))
	}
	computer := []string{socket + ".port", socket + ".server"}
	if !slices.Equal(said.Functions, want) || !slices.Equal(said.Computer, computer) ||
		said.API != "unix:"+dir+"/api" || said.Wire != dir+"/wire" {
		t.Errorf("%+v", said)
	}
	for _, path := range append(said.Functions, said.Computer...) {
		c, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string,
	) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", strings.TrimPrefix(said.API, "unix:"))
	}}}
	var status struct{ Name string }
	if a, err := client.Get("http://cuckoo/v0/status"); err != nil {
		t.Error(err)
	} else if json.NewDecoder(a.Body).Decode(&status); status.Name != "SIM-BF3-1D" {
		t.Errorf("%s, %+v", a.Status, status)
	}
	stop()
	if code := <-ended; code != exitcode.Done {
		t.Error("it ends with", code)
	}
	var more any
	if err := lines.Decode(&more); err != io.EOF {
		t.Errorf("it says more: %v, %v", more, err)
	}
}

// The options of the unit win over the file, which is read once: it may be a pipe. The API is that of its kind.
func TestReadyOfAListedDevice(t *testing.T) {
	dir := isolate.SocketDir(t)
	text, err := os.ReadFile("../../examples/listed-gpu.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(dir+"/pipe", 0o600); err != nil {
		t.Fatal(err)
	}
	go os.WriteFile(dir+"/pipe", text, 0)
	s := &served{t: t, dir: dir, ended: make(chan exitcode.Code, 1)}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	s.stop = stop
	out, in := io.Pipe()
	go func() {
		s.ended <- program.Run(ctx, commands(), strings.Fields("serve --card "+dir+"/pipe --socket "+dir+"/socket --listen unix:"+
			dir+"/control --serial-number SIM9 --pci-serial-number 02:00:00:00:00:00:00:09"), in, io.Discard)
		in.Close()
	}()
	var said map[string]any
	if err := json.NewDecoder(out).Decode(&said); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"functions": []any{dir + "/socket"}, "api": "unix:" + dir + "/control"}
	if !reflect.DeepEqual(said, want) {
		t.Errorf("%v", said)
	}
	var status struct {
		Unit     map[string]string
		Attached bool
	}
	s.attach()
	if s.status(&status); !status.Attached || status.Unit["serialNumber"] != "SIM9" ||
		status.Unit["pciSerialNumber"] != "02:00:00:00:00:00:00:09" {
		t.Errorf("%+v", status)
	}
	s.ends()
}

// What is not there is left out, and not empty.
func TestReadyAlone(t *testing.T) {
	dir := isolate.SocketDir(t)
	var stdout bytes.Buffer
	run(t, "serve"+infiniBand+" --flash "+dir+"/state --socket "+dir+"/socket", &stdout, io.Discard)
	var said map[string][]string
	if err := json.Unmarshal(stdout.Bytes(), &said); err != nil || len(said) != 1 || len(said["functions"]) != 17 {
		t.Errorf("%v, %s", err, &stdout)
	}
}

// Whoever reads the address may run in another directory.
func TestReadyOfARelativePath(t *testing.T) {
	card, err := filepath.Abs("../../examples/connectx-7-ethernet.yaml")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run(t, "serve --card "+card+" --flash state --socket socket --listen unix:api", &stdout, &stderr)
	var said struct{ API string }
	if err := json.Unmarshal(stdout.Bytes(), &said); err != nil || code != exitcode.Done || said.API != "unix:"+dir+"/api" {
		t.Errorf("%v, %d, %s, %s", err, code, &stdout, &stderr)
	}
}

func TestASocketInUse(t *testing.T) {
	dir := isolate.SocketDir(t)
	path := filepath.Join(dir, "socket")
	args := "serve" + ethernet + " --flash " + dir + "/state --peer " + dir + "/peer"
	l, err := unixsocket.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{
		" --socket " + path + " --wire " + dir + "/wire",
		" --wire " + path + " --socket " + dir + "/other",
		" --listen unix:" + path + " --wire " + dir + "/wire --socket " + dir + "/other",
	} {
		var stderr bytes.Buffer
		code := run(t, args+c, io.Discard, &stderr)
		if code != exitcode.Usage ||
			!strings.Contains(stderr.String(), path+": "+unixsocket.ErrHeld.Error()) {
			t.Errorf("%s: %d, %s", c, code, &stderr)
		}
		if _, err := os.Lstat(path); err != nil {
			t.Fatal(c, err)
		}
	}
	raw, err := l.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	if raw.Control(func(fd uintptr) { _, _, err = syscall.Accept(int(fd)) }); err != syscall.EAGAIN {
		t.Error("one who asked was a connection:", err)
	}

	f, err := flash.Open(dir + "/state")
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run(t, args+" --wire "+dir+"/wire --socket "+dir+"/other", io.Discard, &stderr); code != exitcode.Usage ||
		!strings.Contains(stderr.String(), "another process has the directory") {
		t.Errorf("a directory in use: %d, %s", code, &stderr)
	}
	f.Close()

	os.Remove(path)
	other, err := unixsocket.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Error(err)
	}
	if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Error("it listens on:", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Error("it removed the socket of another:", err)
	}
	other.Close()
	if all, _ := filepath.Glob(filepath.Join(dir, "*")); !slices.Equal(all, []string{dir + "/state"}) {
		t.Error("they left", all)
	}
}
