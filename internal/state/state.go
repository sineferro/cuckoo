// SPDX-License-Identifier: Apache-2.0

// Package state writes what a device saves with its machine, and reads it again. libhootl's vfiouser puts a checksum and the
// device's StateVersion around that, and hands a device no state that is damaged or of another version.
package state

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
)

// Err is a saved state that is not of this device.
var Err = errors.New("a state that does not fit")

// Encode gives a value as a saved state.
func Encode(v any) ([]byte, error) {
	var b bytes.Buffer
	err := gob.NewEncoder(&b).Encode(v)
	return b.Bytes(), err
}

// Decode gives what was saved.
func Decode(b []byte, v any) error {
	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(v); err != nil {
		return fmt.Errorf("%w: %w", Err, err)
	}
	return nil
}
