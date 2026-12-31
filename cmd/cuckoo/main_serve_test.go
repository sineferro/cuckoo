// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/testing/isolate"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/libhootl/net/iblink"
)

const asCuckoo = "CUCKOO_TEST_ARGUMENTS"

// TestMain has the binary of the tests be cuckoo itself where a test needs a process.
func TestMain(m *testing.M) {
	if args, is := os.LookupEnv(asCuckoo); is {
		os.Args = append(os.Args[:1], strings.Fields(args)...)
		main()
		return
	}
	os.Exit(m.Run())
}

// served is a card that runs beside a test, in this process.
type served struct {
	t     *testing.T
	dir   string
	log   *bufio.Reader
	stop  func()
	ended chan exitcode.Code

	machines []net.Conn
}

// serveBeside gives a card once it is served. Its socket and its control socket are in dir.
func serveBeside(t *testing.T, args string) *served {
	t.Helper()
	return serveIn(t, isolate.SocketDir(t), args)
}

func serveIn(t *testing.T, dir, args string) *served {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	s := &served{t: t, dir: dir, stop: stop, ended: make(chan exitcode.Code, 1)}
	out, stdout := io.Pipe()
	log, stderr, err := os.Pipe() // whose room is for what no test waits for
	if err != nil {
		t.Fatal(err)
	}
	s.log = bufio.NewReader(log)
	args = "serve --flash DIR/flash --socket DIR/socket --listen unix:DIR/control" + args
	go func() {
		s.ended <- program.Run(ctx, commands(), strings.Fields(strings.ReplaceAll(args, "DIR", s.dir)), stdout, stderr)
		stdout.Close()
		stderr.Close()
	}()
	t.Cleanup(func() { stop(); log.Close() })
	if err := json.NewDecoder(out).Decode(new(any)); err != nil {
		text, _ := io.ReadAll(s.log)
		t.Fatalf("%v: %s", err, text)
	}
	return s
}

// says waits for a line of the log, and tells whether there is one.
func (s *served) says(what string) bool {
	for {
		line, err := s.log.ReadString('\n')
		if strings.Contains(line, what) {
			return true
		} else if err != nil {
			return false
		}
	}
}

func (s *served) ends() {
	s.t.Helper()
	s.stop()
	for _, c := range s.machines { // as the end waits for them
		c.Close()
	}
	if <-s.ended != exitcode.Done {
		s.t.Error("it does not end well")
	}
}

func (s *served) port() (p struct {
	Type          string
	Up, Connected bool
}) {
	s.t.Helper()
	var status struct{ Port any }
	status.Port = &p
	s.status(&status)
	return p
}

// status has the operator API's answer read into a value.
func (s *served) status(into any) {
	s.t.Helper()
	a, err := s.operator().Get("http://cuckoo/v0/status")
	if err != nil {
		s.t.Fatal(err)
	}
	defer a.Body.Close()
	if err := json.NewDecoder(a.Body).Decode(into); err != nil {
		s.t.Fatal(err)
	}
}

func (s *served) operator() *http.Client {
	return &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", s.dir+"/control")
		}}}
}

// attach is a machine that has greeted the card, and does no more.
func (s *served) attach() net.Conn { return s.attachTo("socket") }

func (s *served) attachTo(socket string) net.Conn {
	s.t.Helper()
	c, err := net.Dial("unix", s.dir+"/"+socket)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { c.Close() })
	s.machines = append(s.machines, c)
	const version = 1
	ask(s.t, c, version, []byte{0, 0, 1, 0, '{', '}', 0})
	return c
}

// ask sends a message of vfio-user, and gives what is in the answer.
func ask(t *testing.T, c net.Conn, command uint16, body []byte) []byte {
	t.Helper()
	const head = 16
	le := binary.LittleEndian
	m := le.AppendUint32(le.AppendUint16([]byte{1, 0}, command), uint32(head+len(body)))
	if _, err := c.Write(append(append(m, make([]byte, 8)...), body...)); err != nil {
		t.Fatal(err)
	}
	answer := make([]byte, head)
	if _, err := io.ReadFull(c, answer); err != nil {
		t.Fatal(err)
	}
	answer = make([]byte, le.Uint32(answer[4:])-head)
	if _, err := io.ReadFull(c, answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

// A killed program leaves its sockets, and a card takes their place. Each is this user's alone.
func TestSocketsThatWereLeft(t *testing.T) {
	dir := isolate.SocketDir(t)
	names := []string{"socket", "socket.vf1", "control"}
	for _, name := range names {
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: dir + "/" + name, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		l.SetUnlinkOnClose(false)
		l.Close()
	}
	s := serveIn(t, dir, ethernet)
	s.attach()
	s.port()
	for _, name := range names {
		if info, err := os.Lstat(dir + "/" + name); err != nil || info.Mode() != os.ModeSocket|0o600 {
			t.Error(name, info, err)
		}
	}
	s.ends()
	for _, name := range names {
		if _, err := os.Lstat(dir + "/" + name); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("it left %s: %v", name, err)
		}
	}
}

func TestAnEthernetCable(t *testing.T) {
	s := serveBeside(t, ethernet+" --wire DIR/wire --peer DIR/peer")
	if !s.says("the cable has no other end") || s.port().Connected {
		t.Error("there is somebody at the other end")
	}
	peer, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: s.dir + "/peer", Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if !s.says("the cable has its other end") {
		t.Error("it does not look again")
	}
	if p := s.port(); p.Type != "ethernet" || !p.Up || !p.Connected {
		t.Errorf("%+v", p)
	}
	s.ends()
}

// The switch hears of the port by its GUID, and that it goes when the program ends.
func TestAnInfiniBandCable(t *testing.T) {
	far, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer far.Close()
	s := serveBeside(t, infiniBand+" --switch "+far.LocalAddr().String())
	s.attach()
	const guid = 0x0200000300008101
	heard := func() (iblink.Command, *net.UDPAddr) {
		t.Helper()
		b := make([]byte, 1<<12)
		n, from, err := far.ReadFromUDP(b)
		if err != nil {
			t.Fatal(err)
		}
		p, _ := iblink.Parse(b[:n])
		if !strings.HasSuffix(string(b[:n]), string(binary.BigEndian.AppendUint64(nil, guid))) {
			t.Errorf("a datagram of another: % x", b[:n])
		}
		return p.Command, from
	}
	command, card := heard()
	if command != iblink.Connect {
		t.Error("the first word is", command)
	}
	if _, err := far.WriteToUDP(iblink.Link(iblink.ConnectAck, 1), card); err != nil {
		t.Fatal(err)
	}
	for !s.port().Connected {
		runtime.Gosched()
	}
	s.ends()
	for command == iblink.Connect || command == iblink.Waits {
		command, _ = heard()
	}
	if command != iblink.Disconnect {
		t.Error("the last word is", command)
	}
}

// A swap as a machine's side does it: the machine lets go of the card, which is then another one, and gets it again. The switch
// hears that the old one goes before the new one comes.
func TestASwapOnAFabric(t *testing.T) {
	far, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer far.Close()
	s := serveBeside(t, infiniBand+" --switch "+far.LocalAddr().String())
	hears := func(want iblink.Command, guid uint64) {
		t.Helper()
		b := make([]byte, 1<<12)
		for {
			n, _, err := far.ReadFromUDP(b)
			if err != nil {
				t.Fatal(err)
			}
			p, _ := iblink.Parse(b[:n])
			from := binary.BigEndian.Uint64(b[n-8:])
			if p.Command == want && from == guid {
				return
			}
			if p.Command != iblink.Connect || want == iblink.Connect { // which it repeats without an answer
				t.Fatalf("command %d of %x", p.Command, from)
			}
		}
	}
	machine := s.attach()
	hears(iblink.Connect, 0x0200000300008101)
	machine.Close()
	for status := 0; status != http.StatusNoContent; {
		is := strings.NewReader(`{"guid": "02:00:00:03:00:00:81:09"}`)
		a, err := s.operator().Post("http://cuckoo/v0/card/identity", "", is)
		if err != nil {
			t.Fatal(err)
		}
		a.Body.Close()
		if status = a.StatusCode; status != http.StatusNoContent && status != http.StatusConflict {
			t.Fatal(a.Status)
		}
	}
	hears(iblink.Disconnect, 0x0200000300008101)
	s.attach()
	hears(iblink.Connect, 0x0200000300008109)
	s.ends()
}

// The port at a live fabric, whose subnet manager has it active. CUCKOO_SWITCH is the switch, which knows the example's GUID, and
// CUCKOO_CABLE the command that pulls the cable when it is given out, and puts it back with in: scripts/check-flightpath.sh.
func TestCardAtAFabric(t *testing.T) {
	at, cable := os.Getenv("CUCKOO_SWITCH"), os.Getenv("CUCKOO_CABLE")
	if at == "" || cable == "" {
		t.Skip("CUCKOO_SWITCH and CUCKOO_CABLE name no fabric")
	}
	s := serveBeside(t, infiniBand+" --switch "+at)
	isUp := func(want bool) {
		t.Helper()
		for end := time.Now().Add(time.Minute); s.port().Up != want; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("the port is never up: %t. It is %+v", want, s.port())
			}
		}
	}
	isUp(false)
	s.attach() // without a machine the card has no power, and does not look for its switch
	isUp(true)
	for i, word := range []string{"out", "in"} {
		if said, err := exec.Command(cable, word).CombinedOutput(); err != nil {
			t.Fatalf("%s %s: %v: %s", cable, word, err, said)
		}
		isUp(i == 1)
	}
	s.ends()
}

func TestVerbose(t *testing.T) {
	const unknown = 99
	for more, want := range map[string]bool{"": false, "--verbose": true} {
		s := serveBeside(t, ethernet+" "+more)
		ask(t, s.attach(), unknown, nil)
		s.ends()
		if s.says("msg=refused") != want {
			t.Errorf("with %q the log is otherwise", more)
		}
	}
}

func TestAdapter(t *testing.T) {
	c, family, err := cardfile.Read("../../examples/connectx-7-ethernet.yaml", cardfile.Unit{})
	if err != nil {
		t.Fatal(err)
	}
	want := hca.Config{Hardware: 0x218, Device: 0x1021, PSID: "SIM0000000001", MAC: 0x020000007101, GUID: 0x0200000300007101,
		VFs: 8, Speed: 400, Lanes: 4}
	if got := adapter(c, family); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}

func TestCoded(t *testing.T) {
	for want, err := range map[exitcode.Code]error{
		exitcode.Internal: fmt.Errorf("%w: %w", errServing, net.ErrClosed), exitcode.Usage: os.ErrNotExist, exitcode.Done: nil,
	} {
		if got := exitcode.Of(coded(err)); got != want {
			t.Errorf("%v: %d, want %d", err, got, want)
		}
	}
}

// process serves a card as a program of its own, for what is only seen where that ends.
func (s *served) process() (c *exec.Cmd, stdout, stderr io.ReadCloser) {
	s.t.Helper()
	program, err := os.Executable()
	if err != nil {
		s.t.Fatal(err)
	}
	c = exec.Command(program)
	c.Env = append(os.Environ(), asCuckoo+"=serve"+ethernet+" --flash "+s.dir+"/flash --socket "+s.dir+"/socket --listen unix:"+
		s.dir+"/control")
	stdout, err = c.StdoutPipe()
	stderr, err2 := c.StderrPipe()
	if err := errors.Join(err, err2, c.Start()); err != nil {
		s.t.Fatal(err)
	}
	if err := json.NewDecoder(stdout).Decode(new(any)); err != nil {
		s.t.Error(err)
	}
	return c, stdout, stderr
}

func TestTheEndWaitsForTheMachines(t *testing.T) {
	s := serveBeside(t, ethernet)
	s.attach() // which stays
	s.stop()
	if code := <-s.ended; code != exitcode.Done || !s.says("client gone") {
		t.Error("the program ended with a machine at its socket, and with", code)
	}
}

// QEMU ends itself, and its guest, where a read of the socket fails instead of coming to the end. This one asks without a pause,
// and goes on after that end.
func TestAMachineAtWorkSeesTheEnd(t *testing.T) {
	for _, signal := range []os.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(signal.String(), func(t *testing.T) {
			t.Parallel() // as each end takes the second that a machine has for its own
			s := &served{t: t, dir: isolate.SocketDir(t)}
			c, _, stderr := s.process()
			go io.Copy(io.Discard, stderr)
			machine := s.attach()
			asks := make(chan struct{})
			go func() {
				defer close(asks)
				const head, regionRead, config = 16, 9, 7
				le := binary.LittleEndian
				m := le.AppendUint32(le.AppendUint16([]byte{1, 0}, regionRead), 2*head)
				m = le.AppendUint32(le.AppendUint32(append(m, make([]byte, 16)...), config), 4)
				for {
					if _, err := machine.Write(m); err != nil {
						return
					}
				}
			}()
			if _, err := io.CopyN(io.Discard, machine, 1<<16); err != nil {
				t.Fatal(err)
			}
			if err := c.Process.Signal(signal); err != nil {
				t.Fatal(err)
			}
			if _, err := io.Copy(io.Discard, machine); err != nil {
				t.Errorf("no end of file: %v", err)
			}
			if err := c.Wait(); err != nil {
				t.Errorf("it does not end well: %v", err)
			}
			<-asks
		})
	}
}

// Whoever reads the output may go, as a tee that is killed. The machine keeps its card.
func TestNobodyReadsTheOutput(t *testing.T) {
	s := &served{t: t, dir: isolate.SocketDir(t)}
	c, stdout, stderr := s.process()
	stdout.Close()
	stderr.Close()
	s.attach().Close() // of which the log has a line
	if !t.Failed() {
		s.port()
	}
	if err := c.Process.Signal(syscall.SIGTERM); err != nil {
		t.Error(err)
	}
	if err := c.Wait(); err != nil {
		t.Error("it does not end well:", err)
	}
}

// Two machines have a card, each by functions of its own, and the mode outlasts the program.
func TestACardWithAComputer(t *testing.T) {
	const args = " --card ../../examples/bluefield-3-dpu.yaml --wire DIR/wire --peer DIR/peer"
	s := serveBeside(t, args)
	type computer struct {
		Mode, NextMode string
		Attached       bool
	}
	want := func(when string, attached bool, c computer) {
		t.Helper()
		var is struct {
			Attached bool
			Computer computer
		}
		if s.status(&is); is.Attached != attached || is.Computer != c {
			t.Errorf("%s: %+v", when, is)
		}
	}
	want("new", false, computer{Mode: "dpu"})
	if s.port().Connected {
		t.Error("nobody is at the cable")
	}
	peer, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: s.dir + "/peer", Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if !s.says("the cable has its other end") || !s.port().Connected {
		t.Error("the port is not the one at the cable")
	}
	s.attachTo("socket.port")
	s.attachTo("socket.server")
	want("the computer is there", false, computer{Mode: "dpu", Attached: true})
	a, err := s.operator().Post("http://cuckoo/v0/card/mode", "application/json", strings.NewReader(`{"mode": "nic"}`))
	if err != nil {
		t.Fatal(err)
	}
	a.Body.Close()
	want("set", false, computer{Mode: "dpu", NextMode: "nic", Attached: true})
	s.attach()
	want("the server is there", true, computer{Mode: "nic", Attached: true})
	s.ends()
}
