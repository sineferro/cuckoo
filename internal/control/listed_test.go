// SPDX-License-Identifier: Apache-2.0

package control

import (
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/sineferro/cuckoo/internal/listed"
	"github.com/sineferro/cuckoo/internal/listedfile"
	"github.com/sineferro/cuckoo/internal/vfiouser"
)

func newListed(t *testing.T) *listed.Device {
	t.Helper()
	file, err := os.Open("../../examples/listed-gpu.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	f, err := listedfile.From(file, "FILE", listedfile.Unit{})
	if err != nil {
		t.Fatal(err)
	}
	d := listed.New(f)
	d.Attach(&vfiouser.Host{})
	return d
}

// A listed device has the acts that the bus knows, with the words and the bodies of a network card's.
func TestListedDevice(t *testing.T) {
	d := newListed(t)
	var log strings.Builder
	h := listedHandler(d, slog.New(slog.NewTextHandler(&log, nil)))
	const (
		begins = `{"name":"SIM-GPU","unit":{"serialNumber":"SIM0000003",` +
			`"pciSerialNumber":"02:00:00:03:00:00:91:01"},"attached":true,`
		healthy = `"pci":{"link":{"speed":"32GT/s","width":16}},"faults":{}}`
	)
	done := map[string]bool{}
	for _, c := range []struct {
		act, body string
		status    int
		then      string
	}{
		{"card/link", `{"speed": "8GT/s", "width": 8}`, 204,
			`"pci":{"link":{"speed":"8GT/s","width":8}},"faults":{"cardLink":{"speed":"8GT/s","width":8}}}`},
		{"card/link", `{"speed": "64GT/s"}`, 422,
			`"pci":{"link":{"speed":"8GT/s","width":8}},"faults":{"cardLink":{"speed":"8GT/s","width":8}}}`},
		{"card/link", `{}`, 204, healthy},
		{"card/fall-off", ``, 204, `"pci":{"link":{"speed":"32GT/s","width":16}},"faults":{"cardFallOff":true}}`},
		{"card/power-cycle", ``, 204, healthy},
		{"card/error", `{"error": "malformed-tlp"}`, 204, healthy},
		{"card/identity", `{"serialNumber": "SIM0000003", "partNumber": "SIM-GPU"}`, 204, healthy},
		{"card/identity", `{"serialNumber": "SIM0000009"}`, 409, healthy},
		{"card/identity", `{"mac": "02:00:00:00:71:01"}`, 422, healthy},
		{"card/identity", `{"serialNumber": "SIM0000003", "guid": "02:00:00:03:00:00:71:01"}`, 422, healthy},
		{"card/identity", `{"serialNumber": "SIM0000003", "nodeGuid": "02:00:00:03:00:00:71:00"}`, 422, healthy},
		{"card/identity", `{"mac": "router"}`, 400, healthy},
		{"card/identity", `{"serialNumber": ""}`, 400, healthy},
		{"card/identity", `{"pciSerialNumber": "02:00:00:03:00:00:91:02"}`, 400, healthy},
		{"port/down", ``, 404, healthy},
		{"flash/fail", `{"bytes": 0}`, 404, healthy},
		{"firmware/hang", ``, 404, healthy},
	} {
		if status, answer := ask(h, "POST", c.act, c.body); status != c.status {
			t.Errorf("%s %s: %d, %s", c.act, c.body, status, answer)
		}
		done[c.act] = true
		if _, got := ask(h, "GET", "status", ""); got != begins+c.then {
			t.Errorf("%s %s: %s", c.act, c.body, got)
		}
	}
	for _, c := range listedCalls(nil) {
		if c.path != "status" && !done[c.path] {
			t.Errorf("%s is not tried", c.path)
		}
	}
	if lines := strings.Count(log.String(), "\n"); lines != 6 || !strings.Contains(log.String(), "path=card/fall-off") {
		t.Errorf("the log has not the 6 acts that were done:\n%s", log.String())
	}
	d.Detach()
	if status, answer := ask(h, "POST", "card/identity", `{"serialNumber": "SIM0000009"}`); status != 204 {
		t.Errorf("%d, %s", status, answer)
	}
	if _, got := ask(h, "GET", "status", ""); !strings.Contains(got, `"serialNumber":"SIM0000009"`) {
		t.Error(got)
	}
	const uncorrectable, malformed = 0x104, 1 << 18
	b := make([]byte, 4)
	if d.Read(vfiouser.RegionConfig, uncorrectable, b); b[2] != malformed>>16 {
		t.Errorf("the errors are % x", b)
	}
}

// Both documents say the same of an act that both kinds have, but for the words on what it does to one or the other.
func TestSharedActsHaveOneForm(t *testing.T) {
	_, card := newAPI(info(), groups, append(calls(nil, nil, nil, nil), orderCalls(nil)...), nil)
	_, device := newAPI(listedInfo(), listedGroups, listedCalls(nil), nil)
	for path, item := range device.Paths {
		if item.Post == nil {
			continue
		}
		theirs := card.Paths[path]
		if theirs == nil ||
			theirs.Post.RequestBody.Content[jsonType].Schema.Ref != item.Post.RequestBody.Content[jsonType].Schema.Ref {
			t.Errorf("%s has another body than a network card's", path)
		}
	}
	if status, _ := ask(listedHandler(newListed(t), quiet), "GET", "openapi.json", ""); status != http.StatusOK {
		t.Error(status)
	}
}

// Its guide has every act that it takes.
func TestListedGuide(t *testing.T) {
	text, err := os.ReadFile("../../docs/guides/listed-device.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range listedCalls(nil) {
		if !strings.Contains(string(text), "`"+c.path+"`") {
			t.Errorf("the guide does not name %s", c.path)
		}
	}
}
