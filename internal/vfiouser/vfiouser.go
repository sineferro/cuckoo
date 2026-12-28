// SPDX-License-Identifier: Apache-2.0

// Package vfiouser serves one PCI function to a machine emulator over the vfio-user protocol, version 0, on a Unix socket. It
// knows no card: what a function is and does is behind Device.
package vfiouser

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/sineferro/cuckoo/internal/clock"
)

// Bounds on what a client can ask for.
const (
	// MaxTransfer is of data in one message. QEMU stops in the middle of one that a socket's buffer does not hold.
	MaxTransfer = 1 << 16
	MaxState    = 1 << 28 // of a saved function, each way
	maxMessage  = MaxTransfer + 256
	maxFDs      = 8
	maxMaps     = 1024
	maxVectors  = 2048
)

// leaveIn is how long a client gets at the end: to take the answer in work, and then to come to the end of what it is sent. QEMU
// keeps its socket open after that, so that this is also how long the end takes while a machine runs.
var leaveIn = time.Second

// The regions of a function, by their VFIO index. A BAR has its own number.
const (
	RegionConfig = 7
	RegionCount  = 9
)

const (
	irqMSIX  = 2
	irqCount = 5
)

const (
	cmdVersion        = 1
	cmdDMAMap         = 2
	cmdDMAUnmap       = 3
	cmdDeviceInfo     = 4
	cmdRegionInfo     = 5
	cmdIRQInfo        = 7
	cmdSetIRQs        = 8
	cmdRegionRead     = 9
	cmdRegionWrite    = 10
	cmdDeviceReset    = 13
	cmdDeviceFeature  = 16
	cmdMigrationRead  = 17
	cmdMigrationWrite = 18
)

const (
	headerSize  = 16
	typeMask    = 0xf
	typeReply   = 1
	flagNoReply = 1 << 4
	flagError   = 1 << 5
)

var le = binary.LittleEndian

// Device is a PCI function. The server calls it from one goroutine, in the order of the client's messages.
type Device interface {
	// Regions gives the size of each region by its index; 0 is a region that is not there.
	Regions() [RegionCount]uint64
	// Vectors is the number of MSI-X vectors.
	Vectors() uint32
	// Read and Write stay inside a region, and never have more than MaxTransfer bytes.
	Read(region uint32, offset uint64, p []byte)
	Write(region uint32, offset uint64, p []byte)
	Reset()

	// Attach gives the function a machine. It is over once Detach is called.
	Attach(*Host)
	Detach()

	// Quiesce finishes all work taken on, and starts none until Resume. Save and Load come between the two.
	Quiesce()
	Resume()
	Save() ([]byte, error)
	Load([]byte) error
	StateSize() uint64
}

type message struct {
	id, command uint16
	flags       uint32
	errno       uint32
	body        []byte
	fds         []int
}

// closeFDs closes what no handler took.
func (m *message) closeFDs() {
	for _, fd := range m.fds {
		syscall.Close(fd)
	}
	m.fds = nil
}

var (
	errFrame   = errors.New("a message that is no vfio-user")
	errVersion = errors.New("a client of another major version")
	errEnd     = errors.New("the server ends")
)

// receive reads one message, and never more, as descriptors belong to the bytes that they came with.
func receive(c *net.UnixConn) (m message, err error) {
	defer func() {
		if err != nil {
			m.closeFDs()
		}
	}()
	header := make([]byte, headerSize)
	if err = m.fill(c, header); err != nil {
		return m, err
	}
	m.id, m.command, m.flags = le.Uint16(header), le.Uint16(header[2:]), le.Uint32(header[8:])
	m.errno = le.Uint32(header[12:])
	size := le.Uint32(header[4:])
	if size < headerSize || size > maxMessage {
		return m, errFrame
	}
	m.body = make([]byte, size-headerSize)
	err = m.fill(c, m.body) // which adds to m what came with it
	return m, err
}

func (m *message) fill(c *net.UnixConn, p []byte) error {
	control := make([]byte, syscall.CmsgSpace(maxFDs*4))
	for len(p) > 0 {
		n, controlled, flags, _, err := c.ReadMsgUnix(p, control)
		if controlled > 0 {
			parts, err := syscall.ParseSocketControlMessage(control[:controlled])
			if err != nil {
				return errFrame
			}
			for _, part := range parts {
				fds, err := syscall.ParseUnixRights(&part)
				if err != nil {
					return errFrame
				}
				m.fds = append(m.fds, fds...)
			}
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return net.ErrClosed
		}
		if flags&syscall.MSG_CTRUNC != 0 || len(m.fds) > maxFDs {
			return errFrame
		}
		p = p[n:]
	}
	return nil
}

func reply(c *net.UnixConn, m message, body []byte, errno syscall.Errno) error {
	flags := uint32(typeReply)
	if errno != 0 {
		flags, body = flags|flagError, nil
	}
	b := make([]byte, headerSize)
	le.PutUint16(b, m.id)
	le.PutUint16(b[2:], m.command)
	le.PutUint32(b[4:], uint32(headerSize+len(body)))
	le.PutUint32(b[8:], flags)
	le.PutUint32(b[12:], uint32(errno))
	_, err := c.Write(append(b, body...))
	return err
}

// Serve answers the clients of a socket, one after the other: a second waits until the first has gone. Once the context ends it
// takes leave of the client that it has, and gives no error.
func Serve(ctx context.Context, l *net.UnixListener, d Device, log *slog.Logger) error {
	stop := context.AfterFunc(ctx, func() { _ = l.SetDeadline(clock.In(0)) })
	defer stop()
	for {
		c, err := l.AcceptUnix()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil
		}
		if err != nil {
			return err
		}
		log.Info("client attached")
		err = serveClient(ctx, c, d, log)
		log.Info("client gone", "why", err)
	}
}

type session struct {
	device Device
	host   *Host
	log    *slog.Logger

	greeted bool
	state   uint32
	out, in []byte
}

func serveClient(ctx context.Context, c *net.UnixConn, d Device, log *slog.Logger) error {
	defer c.Close()
	stop := context.AfterFunc(ctx, func() {
		_ = c.SetReadDeadline(clock.In(0))
		_ = c.SetWriteDeadline(clock.In(leaveIn))
	})
	defer stop()
	s := &session{device: d, host: &Host{vectors: map[uint32]int{}}, log: log, state: stateRunning}
	d.Attach(s.host)
	defer s.host.close()
	defer d.Detach()
	for {
		m, err := receive(c)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			leave(c)
			return errEnd
		}
		if err != nil {
			return err
		}
		if m.flags&typeMask != 0 {
			m.closeFDs()
			return errFrame // the server asks nothing, so nothing is a reply
		}
		body, errno, err := s.handle(&m)
		m.closeFDs()
		if err != nil {
			return err
		}
		if errno != 0 {
			log.Debug("refused", "command", m.command, "errno", errno)
		}
		if m.flags&flagNoReply != 0 {
			continue
		}
		if err := reply(c, m, body, errno); err != nil {
			return err
		}
	}
}

// leave has a client see an end of file. If something that it sent is unread when the socket is closed, its next read fails with
// a reset instead, and QEMU aborts on that.
func leave(c *net.UnixConn) {
	_ = c.CloseWrite()
	_ = c.SetReadDeadline(clock.In(leaveIn))
	_, _ = io.Copy(io.Discard, c) // which ends by the deadline, or as the client has gone
}

func (s *session) handle(m *message) ([]byte, syscall.Errno, error) {
	if m.command == cmdVersion {
		body, err := s.version(m.body)
		return body, 0, err
	}
	if !s.greeted {
		return nil, 0, errFrame
	}
	body, errno := s.command(m)
	return body, errno, nil
}

func (s *session) version(b []byte) ([]byte, error) {
	if s.greeted || len(b) < 4 {
		return nil, errFrame
	}
	if major := le.Uint16(b); major != 0 {
		return nil, fmt.Errorf("%w: %d", errVersion, major)
	}
	s.greeted = true
	limits, err := json.Marshal(map[string]any{"capabilities": map[string]any{
		"max_msg_fds": maxFDs, "max_data_xfer_size": MaxTransfer, "max_dma_maps": maxMaps, "pgsizes": 4096,
	}})
	return append(append(make([]byte, 4), limits...), 0), err
}

// words gives the first n 32-bit fields of a body, or false if it is shorter.
func words(b []byte, n int) ([]uint32, bool) {
	if len(b) < 4*n {
		return nil, false
	}
	w := make([]uint32, n)
	for i := range w {
		w[i] = le.Uint32(b[4*i:])
	}
	return w, true
}

func pack(words ...uint32) []byte {
	var b []byte
	for _, w := range words {
		b = le.AppendUint32(b, w)
	}
	return b
}

func (s *session) command(m *message) ([]byte, syscall.Errno) {
	b := m.body
	switch m.command {
	case cmdDMAMap:
		return nil, s.host.mapMemory(m)
	case cmdDMAUnmap:
		return s.host.unmapMemory(b)
	case cmdDeviceInfo:
		const reset, pci = 1, 2
		return pack(16, reset|pci, RegionCount, irqCount), 0
	case cmdRegionInfo:
		w, ok := words(b, 3)
		if !ok || w[2] >= RegionCount {
			return nil, syscall.EINVAL
		}
		const readWrite = 3
		size, flags := s.device.Regions()[w[2]], uint32(0)
		if size != 0 {
			flags = readWrite
		}
		return le.AppendUint64(le.AppendUint64(pack(32, flags, w[2], 0), size), 0), 0
	case cmdIRQInfo:
		w, ok := words(b, 3)
		if !ok || w[2] >= irqCount {
			return nil, syscall.EINVAL
		}
		const eventFD = 1
		count := uint32(0)
		if w[2] == irqMSIX {
			count = min(s.device.Vectors(), maxVectors)
		}
		return pack(16, eventFD, w[2], count), 0
	case cmdSetIRQs:
		return nil, s.host.setVectors(m, min(s.device.Vectors(), maxVectors))
	case cmdRegionRead, cmdRegionWrite:
		return s.access(m.command == cmdRegionWrite, b)
	case cmdDeviceReset:
		s.device.Quiesce()
		s.device.Reset()
		s.device.Resume()
		s.state, s.out, s.in = stateRunning, nil, nil
		return nil, 0
	case cmdDeviceFeature:
		return s.feature(b)
	case cmdMigrationRead:
		return s.readState(b)
	case cmdMigrationWrite:
		return nil, s.writeState(b)
	}
	return nil, syscall.EINVAL
}

func (s *session) access(write bool, b []byte) ([]byte, syscall.Errno) {
	if len(b) < 16 {
		return nil, syscall.EINVAL
	}
	offset, region, count := le.Uint64(b), le.Uint32(b[8:]), le.Uint32(b[12:])
	if region >= RegionCount || count > MaxTransfer {
		return nil, syscall.EINVAL
	}
	if size := s.device.Regions()[region]; offset > size || uint64(count) > size-offset {
		return nil, syscall.EINVAL
	}
	if write {
		if len(b) != 16+int(count) {
			return nil, syscall.EINVAL
		}
		s.device.Write(region, offset, b[16:])
		return b[:16], 0
	}
	out := make([]byte, 16+count)
	copy(out, b[:16])
	s.device.Read(region, offset, out[16:])
	return out, 0
}
