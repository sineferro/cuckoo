// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/testing/reference"
)

func TestReference(t *testing.T) {
	var page strings.Builder
	page.WriteString("# The driver's commands\n\nThose that the card knows, by the names that Linux's driver has for them " +
		"([where](../names.md)).\nAny other is refused, and named once in the log.\n\n| Code | Name |\n| --- | --- |\n")
	for _, code := range slices.Sorted(maps.Keys(commands)) {
		fmt.Fprintf(&page, "| `%#x` | %s |\n", code, commands[code].name)
	}
	page.WriteString("\n## Registers of the port\n\nThe command ACCESS_REG reaches these, and " +
		"[those of the firmware](firmware-registers.md).\n\n| Code | Name |\n| --- | --- |\n")
	for _, code := range slices.Sorted(maps.Keys(portRegisters)) {
		fmt.Fprintf(&page, "| `%#x` | %s |\n", code, portRegisters[code].name)
	}
	reference.Matches(t, "driver-commands.md", page.String())
}
