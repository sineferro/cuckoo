// SPDX-License-Identifier: Apache-2.0

package vfiouser

import (
	"errors"
	"fmt"
	"syscall"
)

const (
	featureMigration = 1
	featureState     = 2
	featureSize      = 9

	featureMask = 0xffff
	featureGet  = 1 << 16
	featureSet  = 1 << 17
	featureAsk  = 1 << 18
)

const (
	stateError    = 0
	stateStop     = 1
	stateRunning  = 2
	stateStopCopy = 3
	stateResuming = 4
	stateP2P      = 5 // no memory access, not even to another device
)

// depth orders the states: from one to the next is one step, and what is as deep as stop-copy is reached only through stop.
var depth = map[uint32]int{stateRunning: 0, stateP2P: 1, stateStop: 2, stateStopCopy: 3, stateResuming: 3}

var line = []uint32{stateRunning, stateP2P, stateStop}

var (
	errState    = errors.New("no such state")
	errTooLarge = errors.New("a saved function that could not be loaded again")
)

func (s *session) feature(b []byte) ([]byte, syscall.Errno) {
	if len(b) < 8 {
		return nil, syscall.EINVAL
	}
	flags := le.Uint32(b[4:])
	kind, does := flags&featureMask, uint32(featureGet)
	switch kind {
	case featureMigration, featureSize:
	case featureState:
		does |= featureSet
	default:
		return nil, syscall.ENOTTY
	}
	asked := flags & (featureGet | featureSet)
	if asked&^does != 0 {
		return nil, syscall.EINVAL
	}
	if flags&featureAsk != 0 {
		return b, 0
	}
	if asked != featureGet && asked != featureSet {
		return nil, syscall.EINVAL
	}
	head := pack(16, flags)
	switch kind {
	case featureMigration:
		const stopCopy, p2p = 1, 2
		return le.AppendUint64(head, stopCopy|p2p), 0
	case featureSize: // unasked, a client reckons with a hundred gigabytes for each function
		return le.AppendUint64(head, s.device.StateSize()), 0
	}
	if asked == featureSet {
		if len(b) < 16 {
			return nil, syscall.EINVAL
		}
		if err := s.move(le.Uint32(b[8:])); err != nil {
			s.log.Error("migration state", "from", s.state, "to", le.Uint32(b[8:]), "error", err)
			if errors.Is(err, errState) {
				return nil, syscall.EINVAL
			}
			return nil, syscall.EIO
		}
	}
	const noFD = 0xffffffff // the state goes by messages; a 0 here would be taken for a descriptor
	return append(head, pack(s.state, noFD)...), 0
}

// move walks every step to a state: a client names the end only, and work such as loading belongs to a step between.
func (s *session) move(to uint32) error {
	end, known := depth[to]
	if _, ok := depth[s.state]; !known || !ok {
		return errState
	}
	for s.state != to {
		next := to
		switch at := depth[s.state]; {
		case at == depth[stateResuming]:
			next = stateStop
		case at < end-1:
			next = line[at+1]
		case at > end+1:
			next = line[at-1]
		}
		if err := s.step(next); err != nil {
			s.state = stateError // only a reset leads out
			return err
		}
		s.state = next
	}
	return nil
}

func (s *session) step(next uint32) (err error) {
	switch {
	case s.state == stateRunning:
		s.device.Quiesce()
	case next == stateRunning:
		s.device.Resume()
	case next == stateStopCopy:
		if s.out, err = s.device.Save(); err == nil && len(s.out) > MaxState {
			err = fmt.Errorf("%w: %d bytes, of %d at most", errTooLarge, len(s.out), MaxState)
		}
		if err != nil {
			s.out = nil
		}
	case next == stateResuming:
		s.in = nil
	case s.state == stateStopCopy:
		s.out = nil
	case s.state == stateResuming:
		err = s.device.Load(s.in)
		s.in = nil
	}
	return err
}

func (s *session) readState(b []byte) ([]byte, syscall.Errno) {
	w, ok := words(b, 2)
	if !ok || s.state != stateStopCopy {
		return nil, syscall.EINVAL
	}
	n := min(int(min(w[1], MaxTransfer)), len(s.out))
	out := append(pack(uint32(8+n), uint32(n)), s.out[:n]...)
	s.out = s.out[n:]
	return out, 0
}

func (s *session) writeState(b []byte) syscall.Errno {
	w, ok := words(b, 2)
	if !ok || s.state != stateResuming || uint64(w[1]) != uint64(len(b)-8) {
		return syscall.EINVAL
	}
	if len(s.in)+len(b)-8 > MaxState {
		return syscall.EFBIG
	}
	s.in = append(s.in, b[8:]...)
	return 0
}
