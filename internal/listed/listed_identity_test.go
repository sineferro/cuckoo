// SPDX-License-Identifier: Apache-2.0

package listed

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/sineferro/cuckoo/internal/pcitext"
	"github.com/sineferro/cuckoo/internal/state"
	"github.com/sineferro/cuckoo/internal/vfiouser"
)

const usualSerial, otherSerial, otherPart = "SIM0000003", "SIM0000009", "SIM-OTHER"

func (r *rig) shows(serial, part string) {
	r.t.Helper()
	product := r.product()
	for key, value := range map[string]string{"PN": part, "SN": serial} {
		if !bytes.Contains(product, append([]byte{key[0], key[1], byte(len(value))}, value...)) {
			r.t.Errorf("no %s of %s in %q", key, value, product)
		}
	}
	if got := r.Status().Unit; got.SerialNumber != serial || got.PCISerialNumber != 0x0200000300009101 {
		r.t.Errorf("the status has %+v", got)
	}
	if low, high := r.get(config, 0x154), r.get(config, 0x158); low != 0x00009101 || high != 0x02000003 {
		r.t.Errorf("the serial number of PCI Express is %x %x", high, low)
	}
}

func TestIdentity(t *testing.T) {
	r := of(t, example(t))
	r.must(r.SetLink(pcitext.Link{Width: 4}))
	r.must(r.Identify(otherSerial, otherPart))
	r.Attach(&vfiouser.Host{})
	r.shows(otherSerial, otherPart)
	if r.runs().Width != 4 {
		t.Error("the fault is gone")
	}
	for name, c := range map[string][2]string{"a serial number": {usualSerial, ""}, "a part number": {"", "SIM-GPU"}} {
		if err := r.Identify(c[0], c[1]); !errors.Is(err, pcitext.ErrAttached) {
			t.Errorf("%s of a device that a machine has: %v", name, err)
		}
	}
	r.must(r.Identify(otherSerial, otherPart))
	r.must(r.Identify("", ""))
	r.shows(otherSerial, otherPart)
	r.Detach()
	r.must(r.Identify(usualSerial, ""))
	r.Attach(&vfiouser.Host{})
	r.shows(usualSerial, otherPart)
}

func TestIdentityThatIsWrong(t *testing.T) {
	r := of(t, example(t))
	if err := r.Identify("SIM\n", otherPart); err == nil || !strings.HasPrefix(err.Error(), "/unit/serialNumber: wants 1") {
		t.Error(err)
	}
	if err := r.Identify(otherSerial, strings.Repeat("9", 256)); err == nil || !strings.HasPrefix(err.Error(), "/vpd/fields/0") {
		t.Error(err)
	}
	r.Attach(&vfiouser.Host{})
	r.shows(usualSerial, "SIM-GPU")
}

func TestPartNumberOfADeviceThatHasNone(t *testing.T) {
	r := of(t, strings.Replace(example(t), "key: PN", "key: V0", 1))
	r.must(r.Identify("", otherPart))
	r.Attach(&vfiouser.Host{})
	if r.shows(usualSerial, otherPart); !bytes.Contains(r.product(), []byte("V0\x07SIM-GPU")) {
		t.Error("another field is gone")
	}
	text := example(t)
	before, unit, _ := strings.Cut(text, "vpd:\n")
	_, unit, _ = strings.Cut(unit, "unit:\n")
	r = of(t, before+"unit:\n"+unit)
	serial := func() string { return r.Status().Unit.SerialNumber }
	if err := r.Identify(otherSerial, otherPart); !errors.Is(err, pcitext.ErrNoPlace) || serial() != usualSerial {
		t.Errorf("%v, and it is %s", err, serial())
	}
	if r.must(r.Identify(otherSerial, "")); serial() != otherSerial {
		t.Errorf("it is %s", serial())
	}
}

func TestSnapshotOfAnotherIdentity(t *testing.T) {
	r := of(t, example(t))
	r.must(r.Identify(otherSerial, otherPart))
	b, err := r.Save()
	r.must(err)
	for name, c := range map[string]struct {
		serial, part string
		fits         bool
	}{
		"the same": {otherSerial, otherPart, true}, "another serial number": {"", otherPart, false},
		"another part number": {otherSerial, "", false},
	} {
		o := of(t, example(t))
		o.must(o.Identify(c.serial, c.part))
		if err := o.Load(b); (err == nil) != c.fits || err != nil && !errors.Is(err, state.Err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	o := of(t, strings.Replace(example(t), "00:91:01", "00:91:02", 1))
	o.must(o.Identify(otherSerial, otherPart))
	if err := o.Load(b); !errors.Is(err, state.Err) {
		t.Error("another serial number of PCI Express:", err)
	}
}
