// SPDX-License-Identifier: Apache-2.0

// Package state writes what a device saves with its machine, and reads it again: with a checksum, and the number of its form.
package state

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"hash/crc32"
)

// Head is the size of what a saved state begins with: a checksum of what follows, and the version. Both stand outside of what gob
// makes, so that they can be read of a state in any form.
const Head = 8

// Err is a saved state that is damaged, or not of this device or version.
var Err = errors.New("a state that does not fit")

var (
	be         = binary.BigEndian
	castagnoli = crc32.MakeTable(crc32.Castagnoli)
)

// Encode gives a value as a saved state of a version.
func Encode(version uint32, v any) ([]byte, error) {
	b := bytes.NewBuffer(make([]byte, Head))
	if err := gob.NewEncoder(b).Encode(v); err != nil {
		return nil, err
	}
	Seal(b.Bytes(), version)
	return b.Bytes(), nil
}

// Seal writes the head of a saved state.
func Seal(b []byte, version uint32) {
	be.PutUint32(b[4:], version)
	be.PutUint32(b, crc32.Checksum(b[4:], castagnoli))
}

// Decode gives what was saved. The files of a machine have no checksum of their own, and with an intact one of ours a state of
// this version is one that this program wrote.
func Decode(b []byte, version uint32, v any) error {
	if len(b) < Head || be.Uint32(b) != crc32.Checksum(b[4:], castagnoli) {
		return fmt.Errorf("%w: it is damaged", Err)
	}
	if of := be.Uint32(b[4:]); of != version {
		return fmt.Errorf("%w: another cuckoo saved it, with version %d of its form, not %d", Err, of, version)
	}
	if err := gob.NewDecoder(bytes.NewReader(b[Head:])).Decode(v); err != nil {
		return fmt.Errorf("%w: %w", Err, err)
	}
	return nil
}
