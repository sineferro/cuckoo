// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/sineferro/libhootl/testing/reference"

	"github.com/sineferro/cuckoo/internal/guest"
)

func TestOptions(t *testing.T) {
	dir := t.TempDir()
	file, bare := filepath.Join(dir, "cards.yaml"), filepath.Join(dir, "bare.yaml")
	cards, _ := os.ReadFile("../../internal/guest/testdata/pib.yaml")
	os.WriteFile(file, bytes.ReplaceAll(cards, []byte("mlx5_"), []byte("none_")), 0o600)
	os.WriteFile(bare, []byte("apiVersion: cuckoo/v0\nkind: GuestCards\ncards: []\n"), 0o600)
	for _, c := range []struct {
		args string
		code exitcode.Code
		says string
	}{
		{"options", exitcode.Usage, `"cards" not set`},
		{"options --cards " + file, exitcode.Done, "addr=192.0.2.1 name=none_0,none_1 guid=02abcdfffe000100,02abcdfffe000200 "},
		{"options --cards /nowhere/cards.yaml", exitcode.Usage, "/nowhere/cards.yaml"},
		{"options --cards " + bare, exitcode.Usage, "names no switch"},
		{"fly", exitcode.Usage, "unknown command"},
	} {
		var out bytes.Buffer
		code := program.Run(t.Context(), commands(), strings.Fields(c.args), &out, &out)
		if code != c.code || !strings.Contains(out.String(), c.says) {
			t.Errorf("%s: %d, %s", c.args, code, &out)
		}
	}
}

func TestEnded(t *testing.T) {
	for err, want := range map[error]exitcode.Code{guest.ErrTaken: exitcode.Refused, errors.New("else"): exitcode.Usage} {
		if got := exitcode.Of(ended(fmt.Errorf("cards.yaml: %w", err))); got != want {
			t.Errorf("%v: %d, want %d", err, got, want)
		}
	}
}

func TestReference(t *testing.T) {
	pages, err := program.Reference(commands())
	if err != nil {
		t.Fatal(err)
	}
	for file, text := range pages {
		reference.Matches(t, "pib-"+file, text)
	}
}
