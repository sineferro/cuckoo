// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/sineferro/cuckoo/internal/program"
	"github.com/sineferro/cuckoo/internal/reference"
)

func TestReference(t *testing.T) {
	pages, err := program.Reference(commands())
	if err != nil {
		t.Fatal(err)
	}
	for file, text := range pages {
		reference.Is(t, file, text)
	}
}
