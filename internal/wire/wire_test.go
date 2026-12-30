// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sineferro/libhootl/net/unixsocket"
	"github.com/sineferro/libhootl/testing/isolate"
)

var quiet = slog.New(slog.DiscardHandler)

func pair(t *testing.T) (*Wire, *Wire) {
	t.Helper()
	dir := isolate.SocketDir(t)
	open := func(local, remote string) *Wire {
		w, err := Open(dir+"/"+local, dir+"/"+remote, quiet)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	a := open("a", "b")
	t.Cleanup(a.Close)
	a.Send([]byte("lost"))
	if a.Flush(); a.Connected() || a.Dropped() != 1 {
		t.Error("connected to nobody")
	}
	b := open("b", "a")
	if !a.Connected() || !b.Connected() {
		t.Fatal("not connected")
	}
	return a, b
}

func TestBothWays(t *testing.T) {
	a, b := pair(t)
	long := bytes.Repeat([]byte{7}, 9018)
	a.Send([]byte("there"))
	a.Send(long)
	b.Send([]byte("back"))
	if first, second := <-b.Frames(), <-b.Frames(); string(first) != "there" || !bytes.Equal(second, long) {
		t.Error("frames", first, len(second))
	}
	if back := <-a.Frames(); string(back) != "back" {
		t.Error("back", back)
	}
	b.Close()
	a.Send([]byte("late"))
	if a.Flush(); a.Connected() || a.Dropped() != 2 {
		t.Error("still connected")
	}
	again, err := Open(a.remote.Name, b.remote.Name, quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if !again.Connected() || !a.Connected() {
		t.Fatal("not connected again")
	}
	if a.Send([]byte("again")); string(<-again.Frames()) != "again" {
		t.Error("another end in the same place")
	}
}

// A word of the link that nobody takes is no frame that was lost. It never overtakes one, as it may tell what has been sent.
func TestSignal(t *testing.T) {
	dir := isolate.SocketDir(t)
	open := func(local, remote string) *Wire {
		w, err := Open(dir+"/"+local, dir+"/"+remote, quiet)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(w.Close)
		return w
	}
	a := open("a", "b")
	a.Signal([]byte("nobody"))
	if a.Flush(); a.Dropped() != 0 {
		t.Errorf("%d frames were dropped", a.Dropped())
	}
	a.Send([]byte("nobody"))
	if a.Flush(); a.Dropped() != 1 {
		t.Errorf("%d frames were dropped, not the one", a.Dropped())
	}
	b := open("b", "a")
	if !a.Connected() {
		t.Fatal("not connected")
	}
	for range 100 {
		a.Send([]byte("a frame"))
	}
	a.Signal([]byte("somebody"))
	for range 100 {
		if got := string(<-b.Frames()); got != "a frame" {
			t.Fatal("before the frames came", got)
		}
	}
	if string(<-b.Frames()) != "somebody" {
		t.Error("another word came")
	}
}

// A switch takes its socket away while the port has no link, or leaves it behind where it is killed. It is not joined to the
// card, and each time it is another socket.
func TestASwitchThatGoesAndComes(t *testing.T) {
	dir := isolate.SocketDir(t)
	w, err := Open(dir+"/card", dir+"/switch", quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	at := &net.UnixAddr{Name: dir + "/switch", Net: "unixgram"}
	for n := range 10 {
		if w.Connected() {
			t.Fatal("connected to nobody")
		}
		far, err := net.ListenUnixgram("unixgram", at)
		if err != nil {
			t.Fatal(err)
		}
		if !w.Connected() {
			t.Fatal("not connected")
		}
		text := []byte{'n', byte(n)}
		if _, err := far.WriteToUnix(text, &net.UnixAddr{Name: dir + "/card", Net: "unixgram"}); err != nil {
			t.Fatal(err)
		}
		if got := <-w.Frames(); !bytes.Equal(got, text) {
			t.Errorf("the card has %q, not %q", got, text)
		}
		w.Send(text)
		b := make([]byte, 9)
		if n, err := far.Read(b); err != nil || !bytes.Equal(b[:n], text) {
			t.Errorf("the switch has %q, not %q: %v", b[:n], text, err)
		}
		far.Close()
		if n%2 == 1 && w.Connected() {
			t.Error("connected to a socket that was left behind")
		}
		if err := os.Remove(at.Name); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDial(t *testing.T) {
	far, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer far.Close()
	w, err := Dial(far.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	long := bytes.Repeat([]byte{7}, 4200)
	w.Send(long)
	b := make([]byte, 9000)
	n, from, err := far.ReadFromUDP(b)
	if err != nil || !bytes.Equal(b[:n], long) {
		t.Fatal(n, err)
	}
	if _, err = far.WriteToUDP(long[:4100], from); err != nil {
		t.Fatal(err)
	}
	if got := <-w.Frames(); !bytes.Equal(got, long[:4100]) || !w.Connected() {
		t.Error("back", len(got))
	}
	if _, err = Dial("nowhere"); err == nil {
		t.Error("an address without a port")
	}
}

// A receiver that takes nothing fills up, first its queue and then its socket. The sender goes on, and knows what was lost.
func TestAFullOne(t *testing.T) {
	a, b := pair(t)
	defer b.Close()
	sent := 0
	for ; a.Dropped() < 100; sent++ {
		if sent > 1<<20 {
			t.Fatal("never full")
		}
		a.Send(make([]byte, 1500))
	}
	a.Flush()
	if sent < depth {
		t.Errorf("full after %d", sent)
	}
	for range sent - int(a.Dropped()-1) { // all that was not dropped comes; one was before
		<-b.Frames()
	}
	a.Send([]byte("after"))
	if got := <-b.Frames(); string(got) != "after" {
		t.Errorf("after a time of dropping come %d bytes", len(got))
	}
}

// A network that takes nothing cannot be made here, so this asks the kernel how long a sender waits for one: 0 is for ever.
func TestDialHasPatience(t *testing.T) {
	w, err := Dial("127.0.0.1:9")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	seconds, err := syscall.GetsockoptInt(w.fd, syscall.SOL_SOCKET, syscall.SO_SNDTIMEO)
	if err != nil || seconds != 1 {
		t.Errorf("a sender waits for %d s, %v", seconds, err)
	}
}

// waits has the sender of a wire wait so long for room.
func waits(t *testing.T, w *Wire, patience time.Duration) {
	t.Helper()
	wait := syscall.NsecToTimeval(int64(patience))
	if err := syscall.SetsockoptTimeval(w.fd, syscall.SOL_SOCKET, syscall.SO_SNDTIMEO, &wait); err != nil {
		t.Fatal(err)
	}
}

// One who sees that the wire is busy is told when it is not any more.
func TestBusy(t *testing.T) {
	a, b := pair(t)
	defer b.Close()
	waits(t, a, time.Minute) // so that nothing is dropped, and the queue fills behind the frame that waits
	const most = 1 << 16     // more than all queues hold
	for n := 0; !a.Busy(); n++ {
		if n == most {
			t.Fatal("the wire was never busy")
		}
		a.Send(make([]byte, 60))
	}
	taken, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-b.Frames():
			case <-taken:
				return
			}
		}
	}()
	<-a.Ready()
	a.Flush()
	close(taken)
	<-ended
}

// The first frame that finds no room waits for some, and those after it do not. Whether one waited only the time can tell, as the
// kernel does the waiting. A slow computer makes the first wait no shorter, and has seconds for the second.
func TestOneThatHasStopped(t *testing.T) {
	a, b := pair(t)
	defer b.Close()
	const patience = 200 * time.Millisecond
	waits(t, a, patience)
	var took time.Duration
	for before := a.Dropped(); a.Dropped() == before; {
		began := time.Now()
		a.Send(make([]byte, 1500))
		a.Flush()
		took = time.Since(began)
	}
	if took < patience/2 {
		t.Errorf("the first one waited only %v", took)
	}
	const long = 5 * time.Second
	waits(t, a, long)
	began := time.Now()
	a.Send(make([]byte, 1500))
	if a.Flush(); time.Since(began) > long-time.Second {
		t.Errorf("it waited again, for %v", time.Since(began))
	}
}

// The descriptor is another's as soon as it is closed, so a frame that waits for room has to have its end before that.
func TestCloseWaitsForTheSender(t *testing.T) {
	dir := isolate.SocketDir(t)
	far, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: dir + "/far", Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer far.Close()
	w, err := Open(dir+"/near", dir+"/far", quiet)
	if err != nil {
		t.Fatal(err)
	}
	if !w.Connected() {
		t.Fatal("not connected")
	}
	for w.Dropped() == 0 {
		w.Send(make([]byte, 1500))
		w.Flush()
	}
	sent := w.Dropped()
	if _, err := far.Read(make([]byte, MaxFrame)); err != nil {
		t.Fatal(err)
	}
	waits(t, w, 200*time.Millisecond)
	w.Send(make([]byte, 1500)) // has the room that there is, so that the next one waits
	w.Send(make([]byte, 1500))
	for len(w.queue) > 0 {
		runtime.Gosched()
	}
	if w.Close(); w.Dropped() != sent+1 {
		t.Errorf("it is closed with a frame on its way: %d dropped, and %d before", w.Dropped(), sent)
	}
}

func TestPlace(t *testing.T) {
	path := t.TempDir() + "/file"
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, path+"2", quiet); !errors.Is(err, unixsocket.ErrNotSocket) || !strings.Contains(err.Error(), path) {
		t.Error("a file in the place of a socket:", err)
	}
	w, err := Open(path+".a", path+".b", quiet)
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	if _, err := os.Lstat(path + ".a"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("it left its socket: %v", err)
	}
}

func TestPathsThatAreTooLong(t *testing.T) {
	const most = unixsocket.MaxPath
	dir := isolate.SocketDir(t) + "/"
	long := dir + strings.Repeat("x", most-len(dir))
	for _, c := range []struct {
		local, remote string
		fits          bool
	}{{long, dir + "b", true}, {dir + "a", long, true}, {long + "x", dir + "b", false}, {dir + "a", long + "x", false}} {
		w, err := Open(c.local, c.remote, quiet)
		if err == nil {
			w.Close()
		}
		says := fmt.Sprintf("has %d bytes, and may have %d", most+1, most)
		if c.fits != (err == nil) || !c.fits && !strings.Contains(err.Error(), says) {
			t.Errorf("%d and %d bytes: %v", len(c.local), len(c.remote), err)
		}
	}
}

// What the log has of the other end is each change, once, and why nobody is there.
func TestTheLogHasTheOtherEnd(t *testing.T) {
	var log bytes.Buffer
	plain := slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey || a.Key == slog.LevelKey {
			return slog.Attr{}
		}
		return a
	}}))
	dir := isolate.SocketDir(t)
	w, err := Open(dir+"/near", dir+"/far", plain)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	log.Reset() // of what it says of this computer
	look := func(want string) {
		t.Helper()
		for range 2 {
			w.Connected()
		}
		if got := log.String(); got != want {
			t.Errorf("the log has %q, want %q", got, want)
		}
		log.Reset()
	}
	peer := " peer=" + dir + "/far"
	look(`msg="the cable has no other end"` + peer + ` why="no such file or directory"` + "\n")
	far, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: dir + "/far", Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	look(`msg="the cable has its other end"` + peer + "\n")
	far.Close()
	look(`msg="the cable has no other end"` + peer + ` why="connection refused"` + "\n")
}

func TestWarnsOfAShortQueue(t *testing.T) {
	file := t.TempDir() + "/max_dgram_qlen"
	for text, warns := range map[string]bool{"10\n": true, "127\n": true, "128\n": false, "512\n": false, "": false} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		var log bytes.Buffer
		if warn(slog.New(slog.NewTextHandler(&log, nil)), file); strings.Contains(log.String(), "level=WARN") != warns {
			t.Errorf("%q: %q", text, &log)
		}
	}
	var log bytes.Buffer
	if warn(slog.New(slog.NewTextHandler(&log, nil)), file+".none"); log.Len() > 0 {
		t.Errorf("a system without it: %q", &log)
	}
}

func TestBind(t *testing.T) {
	path := isolate.SocketDir(t) + "/socket"
	open := func() (*Wire, error) { return Open(path, path+".peer", quiet) }
	at := func() os.FileInfo {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	for _, network := range []string{"unix", "unixgram"} {
		var holds interface {
			io.Closer
			syscall.Conn
		}
		var err error
		if network == "unixgram" {
			holds, err = net.ListenUnixgram(network, &net.UnixAddr{Name: path, Net: network})
		} else {
			var l *net.UnixListener
			if l, err = net.ListenUnix(network, &net.UnixAddr{Name: path, Net: network}); err == nil {
				l.SetUnlinkOnClose(false)
				holds = l
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		before := at()
		if _, err := open(); !errors.Is(err, unixsocket.ErrHeld) || !strings.Contains(err.Error(), path) {
			t.Errorf("%s: a second one: %v", network, err)
		}
		if !os.SameFile(before, at()) {
			t.Errorf("%s: a second one took the path", network)
		}
		if network == "unix" {
			raw, err := holds.SyscallConn()
			if err != nil {
				t.Fatal(err)
			}
			if raw.Control(func(fd uintptr) { _, _, err = syscall.Accept(int(fd)) }); err != syscall.EAGAIN {
				t.Error("a second one was a connection:", err)
			}
		}
		holds.Close() // as if it were killed: its file stays
		w, err := open()
		if err != nil {
			t.Fatalf("%s: in the place of one that was left: %v", network, err)
		}
		if at().Mode().Perm() != 0o600 {
			t.Error("others may use it", at())
		}
		w.Close()
		if exists(path) {
			t.Error("it left its own")
		}
	}

	first, err := open()
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(path)
	other, err := open()
	if err != nil {
		t.Fatal(err)
	}
	if first.Close(); !exists(path) {
		t.Error("it removed the socket of another")
	}
	if other.Close(); exists(path) {
		t.Error("it left its own")
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// Its other end is another's, so it takes no question from here.
func TestAWireInUse(t *testing.T) {
	a, b := pair(t)
	defer b.Close()
	if _, err := Open(a.remote.Name, b.remote.Name, quiet); !errors.Is(err, unixsocket.ErrHeld) {
		t.Error(err)
	}
	if a.Send([]byte("on")); string(<-b.Frames()) != "on" {
		t.Error("the wire is cut")
	}
}

func TestPair(t *testing.T) {
	a, b, err := Pair()
	if err != nil {
		t.Fatal(err)
	}
	a.Send([]byte("there"))
	b.Send([]byte("back"))
	if there, back := <-b.Frames(), <-a.Frames(); string(there) != "there" || string(back) != "back" {
		t.Errorf("%q and %q", there, back)
	}
	b.Close()
	a.Send([]byte("late"))
	if a.Flush(); a.Dropped() != 1 {
		t.Error("dropped", a.Dropped())
	}
	a.Close()
}
