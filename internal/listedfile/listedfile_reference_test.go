// SPDX-License-Identifier: Apache-2.0

package listedfile

import (
	"testing"

	"github.com/sineferro/cuckoo/internal/reference"
)

func TestReference(t *testing.T) {
	reference.Is(t, "listed-device-file.md", reference.Header+"# The keys of the file of a listed device\n\n"+
		"[The guide](../guides/listed-device.md) says what the file is for.\n\n| Key | Value | What |\n| --- | --- | --- |\n"+
		reference.Members(t, "listedfile.go", "File", "yaml"))
}
