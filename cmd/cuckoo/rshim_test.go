// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/sineferro/cuckoo/internal/clock"
	"github.com/sineferro/cuckoo/internal/program"
)

const withRshim = " --card ../../examples/bluefield-3-rshim.yaml"

func TestReadyOfARshim(t *testing.T) {
	dir := t.TempDir()
	at := dir + "/socket"
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	out, in := io.Pipe()
	ended := make(chan program.Code)
	go func() {
		args := strings.Fields("serve" + withRshim + " --flash " + dir + "/flash --socket " + at)
		ended <- program.Run(ctx, commands(), args, in, io.Discard)
		in.Close()
	}()
	var said struct{ Rshim map[string]string }
	if err := json.NewDecoder(out).Decode(&said); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"function": at + ".rshim", "console": at + ".console", "net": at + ".net", "netPeer": at + ".net-peer",
		"log": at + ".log",
	}
	if !reflect.DeepEqual(said.Rshim, want) {
		t.Errorf("%v", said.Rshim)
	}
	stop()
	if code := <-ended; code != program.Done {
		t.Error("it ends with", code)
	}
	for _, path := range want {
		if _, err := os.Stat(path); err == nil {
			t.Error(path, "is still there")
		}
	}
}

func TestSocketsOfARshimAreApart(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"rshim", "console", "net", "net-peer", "log"} {
		var stderr bytes.Buffer
		args := "serve" + withRshim + " --flash " + dir + "/flash --socket " + dir + "/s --listen unix:" + dir + "/s." + name
		code := run(t, args, io.Discard, &stderr)
		if code != program.Usage || !strings.Contains(stderr.String(), "is the path of two sockets") {
			t.Errorf("%s: %d, %s", name, code, &stderr)
		}
	}
	if code := run(t, "serve"+bluefield+" --flash "+dir+"/flash --socket "+dir+"/s --listen unix:"+dir+"/s.console",
		io.Discard, io.Discard); code != program.Done {
		t.Error("a card without the function has its sockets:", code)
	}
}

// The numbers of orders are of the time of the start, so that those of an earlier one are none of them.
func TestNumbersOfAStart(t *testing.T) {
	before := clock.Date()
	s := serveBeside(t, withRshim)
	a, err := s.operator().Get("http://cuckoo/v0/computer/orders")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	var last struct{ Number uint64 }
	if err := json.NewDecoder(a.Body).Decode(&last); err != nil || last.Number < before || last.Number > clock.Date() {
		t.Error(last.Number, before, err)
	}
	s.ends()
}

// What the driver writes gets to a console and to a network of the computer's.
func TestTheComputersEnd(t *testing.T) {
	s := serveBeside(t, withRshim)
	line, err := net.Dial("unix", s.dir+"/socket.console")
	if err != nil {
		t.Fatal(err)
	}
	defer line.Close()
	peer, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: s.dir + "/socket.net-peer", Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if !s.says("the cable has its other end") {
		t.Fatal("it does not look for the peer")
	}
	machine := s.attachTo("socket.rshim")
	le := binary.LittleEndian
	access := func(at uint64) []byte { return le.AppendUint32(le.AppendUint32(le.AppendUint64(nil, at), 0), 8) }
	write := func(word []byte) {
		const regionWrite, toComputer = 10, 0x4000
		ask(t, machine, regionWrite, append(access(toComputer), word...))
	}
	io.WriteString(line, "ls") // once that is there, the console has its client
	for waits := false; !waits; {
		const regionRead, toServerIs = 9, 0x6100
		waits = ask(t, machine, regionRead, access(toServerIs))[16] == 2
	}
	b := make([]byte, 64)
	write([]byte{3, 0, 2, 0, 0, 0, 0, 0})
	write([]byte{'h', 'i', 0, 0, 0, 0, 0, 0})
	if n, err := line.Read(b); err != nil || string(b[:n]) != "hi" {
		t.Errorf("%q %v", b[:n], err)
	}
	log, err := net.Dial("unix", s.dir+"/socket.log")
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(log, "Linux up") // and no more of that line
	log.Close()
	for is := byte(0); is == 0; {
		const regionRead, logIndex = 9, 0x600
		is = ask(t, machine, regionRead, access(logIndex))[16]
	}
	write([]byte{1, 0, 5, 0, 0, 0, 0, 0})
	write([]byte("frame\x00\x00\x00"))
	if n, err := peer.Read(b); err != nil || string(b[:n]) != "frame" {
		t.Errorf("%q %v", b[:n], err)
	}
	s.ends()
}
