// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"testing"

	"github.com/sineferro/libhootl/testing/reference"
)

func TestReference(t *testing.T) {
	reference.Matches(t, "guest-cards-file.md", "# The file of the cards in the guest\n\n"+
		"`cuckoo-pib` has it at `/etc/cuckoo-pib/cards.yaml`. [The guide](../guides/guest.md) says which cards these are. A key "+
		"that is not here is an error, and so is a second document.\n\n"+
		"| Key | Value | What |\n| --- | --- | --- |\n"+reference.Members[cardsFile](t, "yaml"))
}
