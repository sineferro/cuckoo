// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/testing/isolate"
)

const withRshim = " --card ../../examples/bluefield-3-rshim.yaml"

func TestReadyOfARshim(t *testing.T) {
	dir := isolate.SocketDir(t)
	at := dir + "/socket"
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	out, in := io.Pipe()
	ended := make(chan exitcode.Code)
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
	if code := <-ended; code != exitcode.Done {
		t.Error("it ends with", code)
	}
	for _, path := range want {
		if _, err := os.Stat(path); err == nil {
			t.Error(path, "is still there")
		}
	}
}

func TestSocketsOfARshimAreApart(t *testing.T) {
	dir := isolate.SocketDir(t)
	for _, name := range []string{"rshim", "console", "net", "net-peer", "log"} {
		var stderr bytes.Buffer
		args := "serve" + withRshim + " --flash " + dir + "/flash --socket " + dir + "/s --listen unix:" + dir + "/s." + name
		code := run(t, args, io.Discard, &stderr)
		if code != exitcode.Usage || !strings.Contains(stderr.String(), "is the path of two sockets") {
			t.Errorf("%s: %d, %s", name, code, &stderr)
		}
	}
	if code := run(t, "serve"+bluefield+" --flash "+dir+"/flash --socket "+dir+"/s --listen unix:"+dir+"/s.console",
		io.Discard, io.Discard); code != exitcode.Done {
		t.Error("a card without the function has its sockets:", code)
	}
}

// The numbers of orders are of the time of the start, so that those of an earlier one are none of them.
func TestNumbersOfAStart(t *testing.T) {
	now := func() uint64 { return uint64(time.Now().UnixMilli()) }
	before := now()
	s := serveBeside(t, withRshim)
	a, err := s.operator().Get("http://cuckoo/v0/computer/orders")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	var last struct{ Number uint64 }
	if err := json.NewDecoder(a.Body).Decode(&last); err != nil || last.Number < before || last.Number > now() {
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

// Whoever swaps the card in the server's slot asks until the card is the other one. The computer, whose program follows the
// orders, lets go of it meanwhile. One that is held for a push has no part in it.
func TestAnotherCardUnderAComputer(t *testing.T) {
	const regionWrite, control, bootMode, key = 10, 0x500, 0x528, 0xca710001
	s := serveIn(t, isolate.SocketDir(t), withRshim)
	get := func(path string) string {
		t.Helper()
		a, err := s.operator().Get("http://cuckoo/v0/computer/orders" + path)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Body.Close()
		b, err := io.ReadAll(a.Body)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	number := func(answer string) string {
		n, _, _ := strings.Cut(strings.TrimPrefix(answer, `{"number":`), ",")
		return strings.TrimSuffix(n, "}")
	}
	be := func(serial string) int {
		t.Helper()
		a, err := s.operator().Post("http://cuckoo/v0/card/identity", "", strings.NewReader(`{"serialNumber": "`+serial+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		a.Body.Close()
		return a.StatusCode
	}
	port, inner := s.attachTo("socket.port"), s.attachTo("socket.server")
	before := number(get(""))
	if is := be("ANOTHER"); is != http.StatusConflict {
		t.Fatal(is)
	}
	hold := get("?after=" + before)
	if !strings.HasSuffix(hold, `"order":"hold"}`) {
		t.Fatal(hold)
	}
	port.Close()
	inner.Close()
	reset := get("?wait=30s&after=" + number(hold))
	if !strings.HasSuffix(reset, `"order":"reset"}`) {
		t.Fatal(reset)
	}
	port = s.attachTo("socket.port")
	var status struct{ Unit struct{ SerialNumber string } }
	if s.status(&status); status.Unit.SerialNumber != "ANOTHER" || be("ANOTHER") != http.StatusNoContent {
		t.Errorf("the card is %+v", status)
	}
	port.Close()

	server, le := s.attachTo("socket.rshim"), binary.LittleEndian
	for _, word := range [][2]uint64{{bootMode, 0}, {control, key}} {
		b := le.AppendUint32(le.AppendUint32(le.AppendUint64(nil, word[0]), 0), 8)
		ask(t, server, regionWrite, le.AppendUint64(b, word[1]))
	}
	held := get("")
	server.Close()
	for is := 0; is != http.StatusNoContent; { // once the machines are seen to have gone
		if is = be("THIRD"); is != http.StatusNoContent && is != http.StatusConflict {
			t.Fatal(is)
		}
	}
	if s.status(&status); status.Unit.SerialNumber != "THIRD" || !strings.HasSuffix(held, `"held":true}`) || get("") != held {
		t.Errorf("%+v, %s, and before %s", status, get(""), held)
	}
	s.ends()
}

// A hold is of the server's driver. The computer's own resets do not end it, nor do its machines that come and go, but a new
// program knows of none.
func TestAHold(t *testing.T) {
	const deviceReset, regionWrite, control, bootMode, bootData, key = 13, 10, 0x500, 0x528, 0x2000, 0xca710001
	dir := isolate.SocketDir(t)
	s := serveIn(t, dir, withRshim)
	first := func() string {
		t.Helper()
		a, err := s.operator().Get("http://cuckoo/v0/computer/orders")
		if err != nil {
			t.Fatal(err)
		}
		defer a.Body.Close()
		b, err := io.ReadAll(a.Body)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	server := s.attachTo("socket.rshim")
	le := binary.LittleEndian
	put := func(at, v uint64) {
		ask(t, server, regionWrite, le.AppendUint64(le.AppendUint32(le.AppendUint32(le.AppendUint64(nil, at), 0), 8), v))
	}
	put(bootMode, 0)
	put(control, key)
	held := first()
	if !strings.HasSuffix(held, `,"held":true}`) {
		t.Fatal(held)
	}
	resets := func(when string) {
		t.Helper()
		for _, socket := range []string{"socket.port", "socket.server"} {
			for range 2 {
				computer := s.attachTo(socket)
				ask(t, computer, deviceReset, nil)
				computer.Close()
			}
		}
		if is := first(); is != held {
			t.Errorf("%s: %s, and before %s", when, is, held)
		}
	}
	resets("in a stream")
	for range 3 {
		put(bootData, 0) // which begins no image
	}
	var status struct {
		Computer struct{ Rshim struct{ Refused string } }
	}
	if s.status(&status); status.Computer.Rshim.Refused == "" {
		t.Error("the stream is not refused")
	}
	resets("after a broken one")
	s.ends()

	s = serveIn(t, dir, withRshim)
	if is := first(); strings.Contains(is, "held") {
		t.Error("a new program:", is)
	}
	s.ends()
}
