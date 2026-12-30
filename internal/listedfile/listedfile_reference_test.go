// SPDX-License-Identifier: Apache-2.0

package listedfile

import (
	"testing"

	"github.com/sineferro/libhootl/testing/reference"
)

func TestReference(t *testing.T) {
	reference.Matches(t, "listed-device-file.md", "# The keys of the file of a listed device\n\n"+
		"[The guide](../guides/listed-device.md) says what the file is for.\n\n| Key | Value | What |\n| --- | --- | --- |\n"+
		reference.Members[File](t, "yaml"))
}
