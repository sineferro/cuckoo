// SPDX-License-Identifier: Apache-2.0

package cardfile

import (
	"strings"
	"testing"

	"github.com/sineferro/cuckoo/internal/reference"
)

func TestReference(t *testing.T) {
	rows := reference.Members(t, "cardfile.go", "Card", "yaml")
	reference.Is(t, "card-file.md", reference.Header+"# The keys of the card file\n\n"+
		"[The guide](../guides/card-file.md) says what the file is for.\n\n| Key | Value | What |\n| --- | --- | --- |\n"+rows)
	_, family, _ := strings.Cut(rows, "\n| `family` |")
	family, _, _ = strings.Cut(family, "\n")
	for name := range families {
		if !strings.Contains(family, "`"+name+"`") {
			t.Errorf("the comment of the key family does not name %s", name)
		}
	}
}
