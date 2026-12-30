// SPDX-License-Identifier: Apache-2.0

// Package savedtest holds the devices to what vfiouser does with their snapshots.
package savedtest

import (
	"bytes"
	"errors"
	"testing"

	"github.com/sineferro/libhootl/pcie/configspace"
	"github.com/sineferro/libhootl/pcie/vfiouser"

	"github.com/sineferro/cuckoo/internal/state"
)

// other is a device whose states are of another version.
type other struct{ vfiouser.Migrator }

func (o other) StateVersion() uint32 { return o.Migrator.StateVersion() + 1 }

// Refused fails unless the function refuses a snapshot of its device that is damaged or of another version, without asking the
// device, which would say state.Err.
func Refused(t testing.TB, f *vfiouser.Function, device vfiouser.Migrator) {
	t.Helper()
	f.Stop()
	defer f.Continue()
	good, err := f.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	newer, err := vfiouser.NewFunction(configspace.Description{}, other{device}).Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	flipped := func(at int) []byte {
		b := bytes.Clone(good)
		b[at] ^= 1
		return b
	}
	for name, b := range map[string][]byte{
		"nothing": nil, "cut short": good[:len(good)/2], "of another version": newer,
		"with another sum": flipped(0), "with a damaged end": flipped(len(good) - 1),
	} {
		if err := f.Restore(b); err == nil || errors.Is(err, state.Err) {
			t.Errorf("a snapshot %s: %v", name, err)
		}
	}
	if err := f.Restore(good); err != nil {
		t.Error("the good one after them:", err)
	}
}
