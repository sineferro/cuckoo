// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"syscall"
)

// errInUse is a path at which another program answers.
var errInUse = errors.New("another process has the socket")

// Bind has bind make a socket at a path, for this user alone, in the place of one that a killed program left. What it gives
// removes that socket and no other, and is to be called before the socket is closed: until then nobody else has its inode.
func Bind(path string, bind func() error) (remove func(), err error) {
	if err := fits(path); err != nil {
		return nil, err
	}
	if i, err := os.Lstat(path); err == nil {
		if i.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s is there, and is no socket", path)
		}
		if err := vacate(path); err != nil {
			return nil, err
		}
	}
	mask := syscall.Umask(0o177)
	err = bind()
	syscall.Umask(mask)
	if err != nil {
		return nil, err
	}
	made, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	return func() {
		if now, err := os.Lstat(path); err == nil && os.SameFile(now, made) {
			_ = os.Remove(path)
		}
	}, nil
}

// fits is asked first, as the kernel calls a path that is too long an invalid argument, and no more.
func fits(path string) error {
	const most = len(syscall.RawSockaddrUnix{}.Path) - 1
	if len(path) > most {
		return fmt.Errorf("the path %s has %d characters, and a socket's may have %d", path, len(path), most)
	}
	return nil
}

// vacate asks by a datagram socket for either kind, so that one who listens for connections gets none by it.
func vacate(path string) error {
	c, err := net.Dial("unixgram", path)
	switch {
	case err == nil:
		c.Close()
		return fmt.Errorf("%w %s: stop it, or give another path", errInUse, path)
	case errors.Is(err, syscall.EPROTOTYPE), errors.Is(err, syscall.EPERM): // the other kind, and one that has its other end
		return fmt.Errorf("%w %s: stop it, or give another path", errInUse, path)
	case errors.Is(err, syscall.ECONNREFUSED):
		err = os.Remove(path)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
