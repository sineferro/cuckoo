// SPDX-License-Identifier: Apache-2.0

// Package wire is the cable of a port: two sockets with one frame in each message. For Ethernet they are Unix datagram sockets,
// as QEMU's "-netdev dgram" has it, and the other end may be that, a switch, or another card. For InfiniBand they are of UDP.
package wire

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/sineferro/libhootl/net/unixsocket"
)

// MaxFrame is longer than any frame of a port.
const MaxFrame = 1 << 14

const (
	depth  = 512     // frames that wait, each way
	buffer = 4 << 20 // in the kernel, if it lets us
)

// Wire is one end.
type Wire struct {
	fd     int
	remove func() error          // of its socket
	remote *syscall.SockaddrUnix // nil if it is joined for good
	log    *slog.Logger
	why    error // that nobody was there at the last look
	frames chan []byte
	queue  chan message
	ready  chan struct{}

	flushed, ending chan struct{}
	working         sync.WaitGroup // the two that have the descriptor

	dropped atomic.Uint64
}

// message is what waits to be sent. One with nothing in it is a question of Flush.
type message struct {
	data []byte
	word bool // of the link's own
}

// Open makes an end at one path, whose other end is at another. That one need not be there yet.
func Open(local, remote string, log *slog.Logger) (*Wire, error) {
	if len(remote) > unixsocket.MaxPath { // which the kernel calls an invalid argument, at each look for the other end
		return nil, fmt.Errorf("the other end of the wire: %s: %w: it has %d bytes, and may have %d",
			remote, unixsocket.ErrPath, len(remote), unixsocket.MaxPath)
	}
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	var remove func() error
	if err = pace(fd); err == nil {
		remove, err = unixsocket.Bind(fd, local)
	}
	if err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("the wire: %w", err)
	}
	w := start(fd, remove, &syscall.SockaddrUnix{Name: remote}, log)
	warn(log, queueFile)
	w.working.Go(w.receive)
	return w, nil
}

// Pair makes both ends of a cable that is inside this process. Each waits for the other no longer than those of Open do.
func Pair() (a, b *Wire, err error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, os.NewSyscallError("socketpair", err)
	}
	if err := errors.Join(pace(fds[0]), pace(fds[1])); err != nil {
		syscall.Close(fds[0])
		syscall.Close(fds[1])
		return nil, nil, err
	}
	a, b = start(fds[0], unnamed, nil, nil), start(fds[1], unnamed, nil, nil)
	a.working.Go(a.receive)
	b.working.Go(b.receive)
	return a, b, nil
}

// pace has a sender wait a little for room, which paces it as a wire does.
func pace(fd int) error {
	const patience = 1000 // microseconds
	return errors.Join(
		syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_SNDTIMEO, &syscall.Timeval{Usec: patience}),
		syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_SNDBUF, buffer),
	)
}

// Dial makes an end whose other end is a switch that listens at an address of UDP.
func Dial(address string) (*Wire, error) {
	const (
		room     = 32 << 20 // a burst of RDMA is megabytes, and few senders are held back
		patience = 1        // seconds that a sender waits for a network that has stopped. A slow one makes room much sooner
	)
	to, err := net.ResolveUDPAddr("udp4", address)
	if err != nil {
		return nil, err
	}
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	at := &syscall.SockaddrInet4{Port: to.Port}
	copy(at.Addr[:], to.IP.To4())
	if err = errors.Join(
		syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_SNDTIMEO, &syscall.Timeval{Sec: patience}),
		syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_RCVBUF, room),
		syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_SNDBUF, buffer),
		syscall.Connect(fd, at),
	); err != nil {
		syscall.Close(fd)
		return nil, &net.OpError{Op: "dial", Net: "udp", Addr: to, Err: err}
	}
	w := start(fd, unnamed, nil, nil)
	w.working.Go(w.receive)
	return w, nil
}

// unnamed is the remove of an end that has no file.
func unnamed() error { return nil }

// None is a port with no cable in it: nothing comes, and what is sent is dropped. It is never closed.
func None() *Wire {
	return start(-1, unnamed, &syscall.SockaddrUnix{}, slog.New(slog.DiscardHandler))
}

// queueFile has how many messages the kernel lets wait for a datagram socket that is made now. Linux alone has it.
const queueFile = "/proc/sys/net/unix/max_dgram_qlen"

// warn tells of a kernel that lets few frames wait, as in a container that nobody has told otherwise.
func warn(log *slog.Logger, file string) {
	const few, enough = 128, 512
	text, err := os.ReadFile(file)
	if err != nil {
		return
	}
	if n, err := strconv.Atoi(strings.TrimSpace(string(text))); err == nil && n < few {
		log.Warn("the kernel lets few frames wait for a socket, so this end of the cable may lose some",
			"net.unix.max_dgram_qlen", n, "enough", enough)
	}
}

func start(fd int, remove func() error, remote *syscall.SockaddrUnix, log *slog.Logger) *Wire {
	w := &Wire{
		fd: fd, remove: remove, remote: remote, log: log, why: errNew,
		frames: make(chan []byte, depth), queue: make(chan message, depth), ready: make(chan struct{}, 1),
		flushed: make(chan struct{}), ending: make(chan struct{}),
	}
	w.working.Go(w.write)
	return w
}

// Close ends it, after a frame that is still being sent. What has come in is lost.
func (w *Wire) Close() {
	close(w.ending)
	_ = syscall.Shutdown(w.fd, syscall.SHUT_RDWR)
	w.working.Wait()
	_ = w.remove()
	syscall.Close(w.fd)
}

// receive lets frames wait in the kernel while the card is busy, so that the other end notices, as Send does.
func (w *Wire) receive() {
	b := make([]byte, MaxFrame)
	for {
		n, _, err := syscall.Recvfrom(w.fd, b, 0)
		if err != nil || n == 0 {
			select {
			case <-w.ending:
				return
			default:
				continue // an interrupted call, or somebody's empty message
			}
		}
		select {
		case w.frames <- append([]byte(nil), b[:n]...):
		case <-w.ending:
			return
		}
	}
}

// Frames gives what comes in.
func (w *Wire) Frames() <-chan []byte { return w.frames }

// Send gives a frame to the other end. It waits for room in the queue, which never takes long: see write.
func (w *Wire) Send(frame []byte) { w.queue <- message{data: append([]byte(nil), frame...)} }

// Signal is Send for a word of the link's own, in order with the frames. It is no frame, so that Dropped does not have it where
// nobody takes it.
func (w *Wire) Signal(word []byte) { w.queue <- message{append([]byte(nil), word...), true} }

// Busy tells that the queue is half full, so that one who still has much to send does better to wait for Ready.
func (w *Wire) Busy() bool { return len(w.queue) > depth/2 }

// Ready tells of room after the wire was busy.
func (w *Wire) Ready() <-chan struct{} { return w.ready }

// Flush waits until all that was sent is on its way.
func (w *Wire) Flush() {
	w.queue <- message{}
	<-w.flushed
}

// Dropped is how many frames the other end did not take.
func (w *Wire) Dropped() uint64 { return w.dropped.Load() }

// write waits a little for another end that is slow, but not again and again for one that has stopped.
func (w *Wire) write() {
	stuck := false
	for {
		var m message
		select {
		case m = <-w.queue:
		case <-w.ending:
			return
		}
		if len(w.queue) == depth/2 {
			select {
			case w.ready <- struct{}{}:
			default:
			}
		}
		if m.data == nil {
			w.flushed <- struct{}{}
			continue
		}
		flags := 0
		if stuck {
			flags = syscall.MSG_DONTWAIT
		}
		var err error = syscall.EINTR
		for err == syscall.EINTR {
			_, err = syscall.SendmsgN(w.fd, m.data, nil, nil, flags)
		}
		if stuck = err == syscall.EAGAIN; err != nil && !m.word {
			w.dropped.Add(1)
		}
	}
}

// errNew is of a wire that nobody has asked yet.
var errNew = errors.New("not looked at")

// Connected tells if the other end is there, by plugging in to it anew, as a socket that was made again is another one. An
// address of UDP is always there. The log has each change, and why nobody is there. One at a time may ask.
func (w *Wire) Connected() bool {
	if w.remote == nil {
		return true
	}
	why := syscall.Connect(w.fd, w.remote)
	if why != w.why {
		if w.why = why; why == nil {
			w.log.Info("the cable has its other end", "peer", w.remote.Name)
		} else {
			w.log.Info("the cable has no other end", "peer", w.remote.Name, "why", why)
		}
	}
	return why == nil
}
