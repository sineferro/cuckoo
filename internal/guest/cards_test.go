// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	head     = "apiVersion: cuckoo/v0\nkind: GuestCards\n"
	switched = "switch: {address: 192.0.2.1}\n"
)

func TestLoad(t *testing.T) {
	const card = `{name: %s, type: a, firmware: b, revision: "0", psid: d}`
	many := func(n int) (all string) {
		for i := range n {
			all += fmt.Sprintf(card+", ", fmt.Sprint("c", i))
		}
		return "cards: [" + all + "]"
	}
	for _, c := range []struct{ text, says string }{
		{many(32), ""},
		{many(33), "it has 33"},
		{"cards: []", "it has 0"},
		{"card: []", "/card: the valid keys are "},
		{many(1) + "\n---\ncards: []\n", "more than one document"},
		{strings.Replace(many(1), "psid", "ps_id", 1), "/cards/0/ps_id: the valid keys are "},
		{"cards: [" + fmt.Sprintf(card, "../x") + "]", "card 0 needs"},
		{"cards: [" + fmt.Sprintf(card, `""`) + "]", "card 0 needs"},
		{"cards: [" + fmt.Sprintf(card, strings.Repeat("a", 63)) + "]", ""},
		{"cards: [" + fmt.Sprintf(card, strings.Repeat("a", 64)) + "]", "card 0 needs a name of its own, of 63 letters"},
		{"cards: [" + fmt.Sprintf(card, "a") + ", " + fmt.Sprintf(card, "a") + "]", "card 1 needs"},
		{"cards: [" + strings.Replace(fmt.Sprintf(card, "a"), "type: a, ", "", 1) + "]", "card 0 needs"},
		{"cards: [" + strings.Replace(fmt.Sprintf(card, "a"), "firmware: b, ", "", 1) + "]", "card 0 needs"},
		{"cards: [" + strings.Replace(fmt.Sprintf(card, "a"), `revision: "0", `, "", 1) + "]", "card 0 needs"},
		{"cards: [" + strings.Replace(fmt.Sprintf(card, "a"), ", psid: d", "", 1) + "]", "card 0 needs"},
	} {
		file := filepath.Join(t.TempDir(), "cards.yaml")
		os.WriteFile(file, []byte(head+switched+c.text), 0o600)
		_, err := load(file)
		if c.says == "" && err != nil || c.says != "" && (!errors.Is(err, errCards) || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%.90s: %v, want %q", c.text, err, c.says)
		}
	}
}

// A file of another version may have other keys, so its head is what is wrong with it.
func TestHead(t *testing.T) {
	for _, c := range []struct{ head, says string }{
		{"apiVersion: cuckoo/v0\nkind: Card\n", `/kind: "Card", expected GuestCards`},
		{"apiVersion: cuckoo/v1\nkind: GuestCards\n", `/apiVersion: "cuckoo/v1", expected cuckoo/v0`},
	} {
		_, err := load(written(t, c.head+"others: []\n"))
		if !errors.Is(err, errCards) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%q: %v", c.head, err)
		}
	}
}
