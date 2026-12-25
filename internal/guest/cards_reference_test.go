// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"testing"

	"github.com/sineferro/cuckoo/internal/reference"
)

func TestReference(t *testing.T) {
	reference.Is(t, "guest-cards-file.md", reference.Header+"# The file of the cards in the guest\n\n"+
		"`cuckoo-pib` has it at `/etc/cuckoo-pib/cards.yaml`. [The guide](../guides/guest.md) says which cards these are. A key "+
		"that is not here is an error, and so is a second document.\n\n"+
		"| Key | Value | What |\n| --- | --- | --- |\n"+reference.Members(t, "cards.go", "cardsFile", "yaml"))
}
