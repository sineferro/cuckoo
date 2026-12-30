// SPDX-License-Identifier: Apache-2.0

package registers

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/testing/reference"
)

func TestReference(t *testing.T) {
	names := map[uint16]string{abilityRegister: "MCAM"}
	for code, r := range registers {
		names[code] = r.name
	}
	var page strings.Builder
	page.WriteString("# The registers of the firmware\n\nThose that the card knows, by the names that mstflint has for them " +
		"([where](../names.md)).\n\n| Code | Name |\n| --- | --- |\n")
	for _, code := range slices.Sorted(maps.Keys(names)) {
		fmt.Fprintf(&page, "| `%#x` | %s |\n", code, names[code])
	}
	reference.Matches(t, "firmware-registers.md", page.String())
}
