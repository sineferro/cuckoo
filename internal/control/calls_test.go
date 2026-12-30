// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sineferro/libhootl/api/operator"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/pcie/configspace"
	"github.com/sineferro/libhootl/pcie/vfiouser"
	"github.com/sineferro/libhootl/testing/reference"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/device"
	"github.com/sineferro/cuckoo/internal/flash"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/pcitext"
)

// cable takes all and gives nothing. Somebody may be at its other end.
type cable struct{ plugged bool }

func (cable) Frames() <-chan []byte  { return nil }
func (cable) Send([]byte)            {}
func (cable) Signal([]byte)          {}
func (cable) Busy() bool             { return false }
func (cable) Ready() <-chan struct{} { return nil }
func (cable) Flush()                 {}
func (cable) Dropped() uint64        { return 0 }
func (c cable) Connected() bool      { return c.plugged }

var quiet = slog.New(slog.DiscardHandler)

// newCard is one that a machine has.
func newCard(t *testing.T, example string) (*device.Card, *hca.NIC) {
	t.Helper()
	c, family, err := cardfile.Read("../../examples/"+example+".yaml", cardfile.Unit{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := flash.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nic := hca.New(hca.Config{
		Speed: 100, Lanes: 4, Wire: cable{true}, Fabric: cable{},
		Clock: clock.NewDriven(time.Unix(0, 0)), Log: quiet, // nothing moves that clock
	})
	t.Cleanup(func() { nic.Close(); f.Close() })
	card := device.New(c, family, f, func(p hca.Place) hca.HCA { return nic.Function(p) }, nil, quiet)
	card.Functions()[0].Attach(&vfiouser.Host{})
	return card, nic
}

func same(n *hca.NIC) func(func(*hca.NIC)) { return func(do func(*hca.NIC)) { do(n) } }

func handlerOf(t *testing.T, example string) http.Handler {
	t.Helper()
	card, nic := newCard(t, example)
	return Handler(card, nic, same(nic), nil, quiet)
}

const usual = `{"name": "SIM-CX7-1E", "attached": true,
	"unit": {"serialNumber": "SIM0000001", "mac": "02:00:00:00:71:01", "guid": "02:00:00:03:00:00:71:01"},
	"firmware": {"version": "28.99.1000", "changedSettingsCount": 0}, "sriov": {"offeredVfs": 2},
	"pci": {"link": {"speed":"32GT/s","width":16}},
	"port": {"type": "ethernet", "up": true, "connected": true, "failedOffloads": 0},
	"faults": {}}`

// differs is what a status has otherwise than the usual one, by "group.member".
func differs(t *testing.T, got string) map[string]string {
	t.Helper()
	flat := func(text string) map[string]string {
		var all map[string]json.RawMessage
		if err := json.Unmarshal([]byte(text), &all); err != nil {
			t.Fatalf("%v: %s", err, text)
		}
		members := map[string]string{}
		for name, v := range all {
			var group map[string]json.RawMessage
			if json.Unmarshal(v, &group) != nil {
				members[name] = string(v)
			}
			for member, v := range group {
				members[name+"."+member] = string(v)
			}
		}
		return members
	}
	now, before := flat(got), flat(usual)
	for name, v := range before {
		if now[name] == v {
			delete(now, name)
		} else if _, is := now[name]; !is {
			now[name] = "gone"
		}
	}
	return now
}

// Every act is one step, and changes the status in what is said of it alone.
func TestActs(t *testing.T) {
	type is = map[string]string
	h := handlerOf(t, "connectx-7-ethernet")
	done := map[string]bool{}
	for _, c := range []struct {
		act, body string
		then      is
	}{
		{"card/link", `{"speed": "8GT/s", "width": 8}`,
			is{"pci.link": `{"speed":"8GT/s","width":8}`, "faults.cardLink": `{"speed":"8GT/s","width":8}`}},
		{"card/power-cycle", ``,
			is{"pci.link": `{"speed":"8GT/s","width":8}`, "faults.cardLink": `{"speed":"8GT/s","width":8}`}},
		{"card/link", `{"width": 1}`, is{"pci.link": `{"speed":"32GT/s","width":1}`, "faults.cardLink": `{"width":1}`}},
		{"card/link", `{"speed": "32GT/s", "width": 16}`, is{}},
		{"card/link", `{"speed": "2.5GT/s", "width": null}`,
			is{"pci.link": `{"speed":"2.5GT/s","width":16}`, "faults.cardLink": `{"speed":"2.5GT/s"}`}},
		{"card/link", `{}`, is{}},
		{"card/error", `{"error": "bad-tlp"}`, is{}},
		{"flash/fail", `{"bytes": 100}`, is{"faults.flashFail": `{"bytes":100}`}},
		{"flash/fail", `{"bytes": 0}`, is{"faults.flashFail": `{"bytes":0}`}},
		{"flash/fail", `{}`, is{}},
		{"flash/fail", `{"bytes": 7}`, is{"faults.flashFail": `{"bytes":7}`}},
		{"flash/restore", `{}`, is{}},
		{"card/fall-off", ``, is{"faults.cardFallOff": "true"}},
		{"card/power-cycle", `{}`, is{}},
		{"card/identity", `{"serialNumber": "SIM0000001", "partNumber": "SIM-CX7-1E"}`, is{}},
		{"port/down", ``, is{"port.up": "false", "faults.portDown": "true"}},
		{"port/up", ``, is{}},
		{"port/errors", `{"count": 2}`, is{}},
		{"port/lose-frames", `{"count": 2, "skip": 3}`, is{"faults.portLoseFrames": `{"count":2,"skip":3}`}},
		{"port/lose-frames", `{"count": 1}`, is{"faults.portLoseFrames": `{"count":1,"skip":0}`}},
		{"port/delay-frames", `{"delay": "50us"}`,
			is{"faults.portLoseFrames": `{"count":1,"skip":0}`, "faults.portDelayFrames": `{"delay":"50us"}`}},
		{"card/power-cycle", ``,
			is{"faults.portLoseFrames": `{"count":1,"skip":0}`, "faults.portDelayFrames": `{"delay":"50us"}`}},
		{"port/delay-frames", `{"delay": "0s"}`, is{"faults.portLoseFrames": `{"count":1,"skip":0}`}},
		{"port/lose-frames", `{"count": 0, "skip": 4}`, is{}},
		{"port/fail-sends", `{"count": 4}`, is{"faults.portFailSends": `{"count":4}`}},
		{"port/fail-sends", `{"count": 0}`, is{}},
		{"firmware/lose-commands", `{"count": 5}`, is{"faults.firmwareLoseCommands": `{"count":5}`}},
		{"firmware/lose-commands", `{"count": 0}`, is{}},
	} {
		if status, answer := ask(h, "POST", c.act, c.body); status != 204 || answer != "" {
			t.Errorf("%s %s: %d, %s", c.act, c.body, status, answer)
		}
		done[c.act] = true
		_, got := ask(h, "GET", "status", "")
		if now := differs(t, got); !reflect.DeepEqual(now, c.then) {
			t.Errorf("%s %s: %v, want %v", c.act, c.body, now, c.then)
		}
	}

	h = handlerOf(t, "connectx-7-ethernet")
	then := is{}
	for _, c := range []struct{ act, body, fault, shows string }{
		{"port/fail-sends", `{"count": 4}`, "faults.portFailSends", `{"count":4}`},
		{"firmware/lose-commands", `{"count": 5}`, "faults.firmwareLoseCommands", `{"count":5}`},
		{"firmware/hang", ``, "faults.firmwareHang", "true"},
	} {
		if status, answer := ask(h, "POST", c.act, c.body); status != 204 {
			t.Errorf("%s: %d, %s", c.act, status, answer)
		}
		done[c.act], then[c.fault] = true, c.shows
	}
	if _, got := ask(h, "GET", "status", ""); !reflect.DeepEqual(differs(t, got), then) {
		t.Errorf("%s, want %v", got, then)
	}
	done["card/mode"] = true // in TestMode, as this card has none
	for _, c := range calls(nil, nil, nil, nil) {
		if c.path != "status" && !done[c.path] {
			t.Errorf("%s is not tried", c.path)
		}
	}
}

// A card that no machine has can be another one, by any of the numbers. The next status and the next machine have it.
func TestIdentity(t *testing.T) {
	type is = map[string]string
	const mac, guid, node = `"02:00:00:00:71:09"`, `"02:00:00:03:00:00:71:09"`, `"02:00:00:03:00:00:71:08"`
	var log strings.Builder
	card, nic := newCard(t, "connectx-7-ethernet")
	card.Functions()[0].Detach()
	h := Handler(card, nic, same(nic), nil, slog.New(slog.NewTextHandler(&log, nil)))
	all := is{"attached": "false", "unit.serialNumber": `"SIM0000009"`, "unit.mac": mac, "unit.guid": guid}
	whole := maps.Clone(all)
	whole["unit.nodeGuid"] = node
	for _, c := range []struct {
		body   string
		status int
		then   is
	}{
		{`{}`, 204, is{"attached": "false"}},
		{`{"serialNumber": "SIM0000009", "mac": null}`, 204, is{"attached": "false", "unit.serialNumber": `"SIM0000009"`}},
		{`{"mac": ` + mac + `, "guid": ` + guid + `}`, 204, all},
		{`{"partNumber": "SIM-CX7-9X"}`, 204, all},
		{`{"nodeGuid": ` + node + `}`, 204, whole},
		{`{"nodeGuid": null}`, 204, whole},
		{`{"serialNumber": "SIM0000001", "mac": "03:00:00:00:71:01"}`, 400, whole},
	} {
		if status, answer := ask(h, "POST", "card/identity", c.body); status != c.status {
			t.Errorf("%s: %d, %s", c.body, status, answer)
		}
		if _, got := ask(h, "GET", "status", ""); !reflect.DeepEqual(differs(t, got), c.then) {
			t.Errorf("%s: %v, want %v", c.body, differs(t, got), c.then)
		}
	}
	if !strings.Contains(log.String(), `path=card/identity body="{\"serialNumber\":\"SIM0000009\"}"`) {
		t.Errorf("the log has not who the card is now:\n%s", &log)
	}
	if err := card.Identify("SIM-CX7-9X", cardfile.Unit{SerialNumber: "SIM0000009", MAC: 0x020000007109}); err != nil {
		t.Fatal(err)
	}
	card.Functions()[0].Attach(&vfiouser.Host{})
	same := `{"serialNumber": "SIM0000009", "partNumber": "SIM-CX7-9X", "mac": ` + mac + `, "guid": ` + guid +
		`, "nodeGuid": ` + node + `}`
	if status, answer := ask(h, "POST", "card/identity", same); status != 204 {
		t.Errorf("the same again, of a card that a machine has: %d, %s", status, answer)
	}
}

// ask asks as curl -d does, which has no word of JSON in the headers.
func ask(h http.Handler, method, path, body string) (int, string) {
	r := httptest.NewRequest(method, "http://cuckoo/v0/"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, strings.TrimSuffix(w.Body.String(), "\n")
}

// Each member has its own value, unlike the usual one, so that none can stand for another.
func TestStatusHasAll(t *testing.T) {
	is := device.Status{
		Name: "a", SerialNumber: "b", MAC: 0x020000000001, GUID: 0x0200000000000002, NodeGUID: 3, Firmware: "28.99.1",
		Pending: "28.99.2", Settings: 3, VFs: 4, InfiniBand: true, Link: pcitext.Link{Speed: 4, Width: 8}, OffBus: true,
		Degraded: pcitext.Link{Speed: 4, Width: 8}, FlashFailing: true, FlashAfter: 5,
	}
	broken := hca.Faults{Broken: true, LoseAfter: 6, LoseFrames: 7, Delay: 50 * time.Microsecond, FailSends: 8, LoseCommands: 9,
		Hung: true}
	want := `{"name":"a","unit":{"serialNumber":"b","mac":"02:00:00:00:00:01","guid":"02:00:00:00:00:00:00:02",` +
		`"nodeGuid":"00:00:00:00:00:00:00:03"},` +
		`"attached":false,"firmware":{"version":"28.99.1","pending":"28.99.2","changedSettingsCount":3},` +
		`"sriov":{"offeredVfs":4},"pci":{"link":{"speed":"16GT/s","width":8}},` +
		`"port":{"type":"infiniband","up":false,"connected":false,"failedOffloads":10},` +
		`"faults":{"cardFallOff":true,"cardLink":{"speed":"16GT/s","width":8},"flashFail":{"bytes":5},"portDown":true,` +
		`"portLoseFrames":{"count":7,"skip":6},"portDelayFrames":{"delay":"50us"},"portFailSends":{"count":8},` +
		`"firmwareLoseCommands":{"count":9},"firmwareHang":true}}`
	got, err := json.Marshal(statusOf(is, hca.Port{Unfinished: 10}, broken))
	if err != nil || string(got) != want {
		t.Errorf("%v\n%s, want\n%s", err, got, want)
	}
}

func TestInfiniBandStatus(t *testing.T) {
	_, got := ask(handlerOf(t, "connectx-8-infiniband"), "GET", "status", "")
	if now := differs(t, got); now["port.type"] != `"infiniband"` || now["sriov.offeredVfs"] != "0" || now["port.up"] != "false" {
		t.Error(now)
	}
}

// All speeds and errors that the document has are taken, but for a link that is too fast for the card.
func TestWordsAreKnown(t *testing.T) {
	h := handlerOf(t, "connectx-7-ethernet")
	for _, s := range pcitext.Speeds() {
		want := http.StatusNoContent
		if s == "64GT/s" {
			want = http.StatusUnprocessableEntity
		}
		if status, answer := ask(h, "POST", "card/link", `{"speed": "`+s+`"}`); status != want {
			t.Errorf("%s: %d, %s", s, status, answer)
		}
	}
	correctable, uncorrectable := configspace.Errors()
	for _, e := range slices.Concat(correctable, uncorrectable) {
		if status, answer := ask(h, "POST", "card/error", `{"error": "`+e+`"}`); status != http.StatusNoContent {
			t.Errorf("%s: %d, %s", e, status, answer)
		}
	}
}

// at is what a document has at a path, nil for nothing.
func at(v any, path ...string) any {
	for _, key := range path {
		m, _ := v.(map[string]any)
		v = m[key]
	}
	return v
}

// A refusal changes nothing, and has a word that the document gives for that call and status.
func TestRefusals(t *testing.T) {
	done := 0
	card, nic := newCard(t, "connectx-7-ethernet")
	all := append(calls(card, nic, same(nic), nil), orderCalls(nil)...)
	api := newAPI(info(), groups, all, func(string, any) { done++ })
	h, document := api.Open(), api.Document()
	if status, answer := ask(h, "POST", "card/link", `{"speed": "8GT/s"}`); status != 204 {
		t.Fatal(answer)
	}
	_, before := ask(h, "GET", "status", "")
	named := map[string]bool{}
	for _, c := range []struct {
		method, path, body string
		status             int
		word               string
	}{
		{"POST", "card/link", ``, 400, operator.BadBody},
		{"POST", "card/link", `{`, 400, operator.BadBody},
		{"POST", "card/link", `{} {}`, 400, operator.BadBody},
		{"POST", "card/link", `[]`, 400, operator.BadBody},
		{"POST", "card/link", `null`, 400, operator.BadBody},
		{"POST", "card/link", `{"width": 0}`, 400, operator.BadBody},
		{"POST", "card/link", `{"width": 3}`, 400, operator.BadBody},
		{"POST", "card/link", `{"width": 32}`, 400, operator.BadBody},
		{"POST", "card/link", `{"width": "8"}`, 400, operator.BadBody},
		{"POST", "card/link", `{"Width": 8}`, 400, operator.BadBody},
		{"POST", "card/link", `{"width": 8, "width": 4}`, 400, operator.BadBody},
		{"POST", "card/link", `{"width": 8, "lanes": 8}`, 400, operator.BadBody},
		{"POST", "card/link", `{"speed": 3}`, 400, operator.BadBody},
		{"POST", "card/link", `{"speed": ""}`, 400, operator.BadBody},
		{"POST", "card/link", `{"speed": "9GT/s"}`, 400, operator.BadBody},
		{"POST", "card/link", `{"speed": "64GT/s", "width": 8}`, 422, unsupported},
		{"POST", "card/error", `{}`, 400, operator.BadBody},
		{"POST", "card/error", `{"error": "spilt-coffee"}`, 400, operator.BadBody},
		{"POST", "card/fall-off", `{"now": true}`, 400, operator.BadBody},
		{"POST", "card/fall-off", `no`, 400, operator.BadBody},
		{"POST", "flash/fail", `{"bytes": -1}`, 400, operator.BadBody},
		{"POST", "port/errors", `{}`, 400, operator.BadBody},
		{"POST", "port/errors", `{"count": null}`, 400, operator.BadBody},
		{"POST", "port/errors", `{"count": 0}`, 400, operator.BadBody},
		{"POST", "port/errors", `{"count": 1.5}`, 400, operator.BadBody},
		{"POST", "port/errors", `{"count": 1e30}`, 400, operator.BadBody},
		{"POST", "port/lose-frames", `{"count": 1, "skip": -1}`, 400, operator.BadBody},
		{"POST", "port/lose-frames", `{"count": -1}`, 400, operator.BadBody},
		{"POST", "port/lose-frames", `{}`, 400, operator.BadBody},
		{"POST", "port/fail-sends", `{"count": -1}`, 400, operator.BadBody},
		{"POST", "firmware/lose-commands", `{"count": -1}`, 400, operator.BadBody},
		{"POST", "port/delay-frames", `{"delay": ""}`, 400, operator.BadBody},
		{"POST", "port/delay-frames", `{"delay": 5}`, 400, operator.BadBody},
		{"POST", "port/delay-frames", `{"delay": "soon"}`, 400, operator.BadBody},
		{"POST", "port/delay-frames", `{"delay": "-1us"}`, 400, operator.BadBody},
		{"POST", "port/delay-frames", `{"delay": "1001ms"}`, 400, operator.BadBody},
		{"POST", "card/identity", ``, 400, operator.BadBody},
		{"POST", "card/identity", `{"serialNumber": ""}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"serialNumber": "SIM\u00e9"}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"partNumber": ""}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"mac": ""}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"mac": "00:00:00:00:00:00"}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"mac": "ff:ff:ff:ff:ff:ff"}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"mac": "02:00:00:00:71:0A"}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"guid": ""}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"guid": "02:00:00:00:71:01"}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"nodeGuid": ""}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"nodeGuid": "00:00:00:00:00:00:00:00"}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"pciSerialNumber": "02:00:00:03:00:00:71:01"}`, 400, operator.BadBody},
		{"POST", "card/identity", `{"serialNumber": "SIM0000009"}`, 409, attached},
		{"POST", "card/mode", `{}`, 400, operator.BadBody},
		{"POST", "card/mode", `{"mode": "nic"}`, 422, unsupported},
		{"POST", "port/down", `{"count": "` + strings.Repeat("1", maxBody) + `"}`, 413, operator.TooLarge},
		{"GET", "card/power-cycle", ``, 405, operator.NoMethod},
		{"POST", "status", ``, 405, operator.NoMethod},
		{"POST", "computer/orders", ``, 405, operator.NoMethod},
		{"POST", "card/dance", `{}`, 404, operator.NoRoute},
		{"GET", "", ``, 404, operator.NoRoute},
	} {
		status, answer := ask(h, c.method, c.path, c.body)
		var said operator.Refusal
		if err := json.Unmarshal([]byte(answer), &said); err != nil || status != c.status || said.Reason != c.word ||
			(said.Detail != "") != (c.word == operator.BadBody || c.word == unsupported || c.word == attached) {
			t.Errorf("%s %s %.60s: %d, %s, want %d, %s", c.method, c.path, c.body, status, answer, c.status, c.word)
		}
		named[c.word] = true
		if c.word == operator.NoRoute || c.word == operator.NoMethod {
			if !strings.Contains(at(document, "info", "description").(string), strconv.Itoa(status)+" `"+c.word+"`") {
				t.Errorf("the document does not name %s", c.word)
			}
			continue
		}
		in := at(document, "paths", "/v0/"+c.path, "post", "responses", strconv.Itoa(c.status), "content", "application/json",
			"schema", "properties", "reason", "enum")
		if words, _ := in.([]any); !slices.Contains(words, any(c.word)) {
			t.Errorf("the document does not say that %s can be refused with %d %s", c.path, status, c.word)
		}
	}
	if _, after := ask(h, "GET", "status", ""); after != before {
		t.Errorf("the refusals have changed the card: %s, and before %s", after, before)
	}
	if done != 1 {
		t.Errorf("%d acts are told of, and one was done", done)
	}
	named[flashFailed] = true // in TestMode
	named[otherOrder] = true  // in TestOrders
	for word := range refusals {
		if !named[word] {
			t.Errorf("no call is refused with %s", word)
		}
	}
}

// The detail is for a person, and has nothing of what was sent.
func TestDetails(t *testing.T) {
	const other = "expected one JSON object that has no member twice"
	h := handlerOf(t, "connectx-7-ethernet")
	for _, c := range [][3]string{
		{"card/link", ``, "the body is missing"},
		{"card/link", `{"secret`, other},
		{"card/link", `{"width": 8, "width": 4}`, other},
		{"port/errors", `{"count": 1e30}`, "count: expected an integer in digits alone"},
		{"card/link", `"secret"`, other},
		{"card/link", `{"secret": 1, "secrets": 2}`, "there is a member that this call does not have"},
		{"card/link", `{"Width": 8}`, "there is a member that this call does not have"},
		{"card/link", `{"width": 3, "speed": 7}`,
			`speed: expected string; width: expected value to be one of "1, 2, 4, 8, 16"`},
		{"card/error", `{"error": "secret"}`, "error: expected value to be one of"},
		{"port/errors", `{}`, "expected required property count to be present"},
		{"port/errors", `{"count": 0}`, "count: expected number >= 1"},
		{"port/delay-frames", `{"delay": "secret"}`, "delay: expected string to be a length of time, such as 30s"},
		{"port/delay-frames", `{"delay": "2s"}`, "delay: expected a length of time from 0s to 1s, such as 20ms"},
		{"card/link", `{"speed": "64GT/s"}`, "32GT/s and 16 lanes at most"},
		{"card/identity", `{"mac": "secret"}`, "mac: expected six bytes"},
		{"card/identity", `{"guid": "secret"}`, "guid: expected eight bytes"},
		{"card/identity", `{"nodeGuid": "secret"}`, "nodeGuid: expected eight bytes"},
		{"card/identity", `{"serialNumber": "secret\n", "mac": "03:00:00:00:00:01"}`,
			"/unit/serialNumber: wants 1 to 255 plain characters; /unit/mac: a multicast address"},
		{"card/identity", `{"serialNumber": "secret"}`, "a machine has the device: take it out first"},
	} {
		_, answer := ask(h, "POST", c[0], c[1])
		var said operator.Refusal
		if err := json.Unmarshal([]byte(answer), &said); err != nil || !strings.Contains(said.Detail, c[2]) ||
			strings.Contains(said.Detail, "secret") {
			t.Errorf("%s %s: %s", c[0], c[1], answer)
		}
	}
}

// The log has each act that was done, with what it was asked, and no others.
func TestTheLogHasTheActs(t *testing.T) {
	var log strings.Builder
	card, nic := newCard(t, "connectx-7-ethernet")
	h := Handler(card, nic, same(nic), nil, slog.New(slog.NewTextHandler(&log, nil)))
	for _, c := range [][2]string{{"port/lose-frames", `{"count": 1000}`}, {"port/lose-frames", `{"count": "x"}`},
		{"card/link", `{"speed": "64GT/s"}`}, {"port/down", ``}} {
		ask(h, "POST", c[0], c[1])
	}
	ask(h, "GET", "status", "")
	var got []string
	for line := range strings.Lines(log.String()) {
		_, says, _ := strings.Cut(line, "msg=")
		got = append(got, strings.TrimSpace(says))
	}
	want := []string{`act path=port/lose-frames body="{\"count\":1000}"`, `act path=port/down body=null`}
	if !slices.Equal(got, want) {
		t.Errorf("the log has %q", got)
	}
}

func TestAllowNamesTheMethods(t *testing.T) {
	h := handlerOf(t, "connectx-7-ethernet")
	for _, c := range [][3]string{{"DELETE", "status", "GET, HEAD"}, {"GET", "port/up", "POST"}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(c[0], "http://cuckoo/v0/"+c[1], nil))
		if got := w.Header().Get("Allow"); got != c[2] || w.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s allows %q", c[1], got)
		}
	}
}

func TestReference(t *testing.T) {
	card := newAPI(info(), groups, append(calls(nil, nil, nil, nil), orderCalls(nil)...), nil)
	document(t, card.Open(), "operator-api.json")
	device := newAPI(listedInfo(), listedGroups, listedCalls(nil), nil)
	document(t, device.Open(), "listed-device-api.json")
}

func document(t *testing.T, h http.Handler, file string) {
	t.Helper()
	status, text := ask(h, "GET", "openapi.json", "")
	if status != http.StatusOK {
		t.Fatal(status, text)
	}
	var document any
	if err := json.Unmarshal([]byte(text), &document); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	out := json.NewEncoder(&b)
	out.SetEscapeHTML(false)
	out.SetIndent("", "  ")
	if err := out.Encode(document); err != nil {
		t.Fatal(err)
	}
	reference.Matches(t, file, b.String())
}

// The guide has every act, and what it shows is so: each call is made in its order, and answered as it says.
func TestGuide(t *testing.T) {
	text, err := os.ReadFile("../../docs/guides/control.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range append(calls(nil, nil, nil, nil), orderCalls(nil)...) {
		if !strings.Contains(string(text), "`"+c.path+"`") {
			t.Errorf("the guide does not name %s", c.path)
		}
	}
	for word, r := range refusals {
		if !strings.Contains(string(text), "| `"+word+"` | "+strconv.Itoa(r.status)+" |") {
			t.Errorf("the guide does not say what %s is", word)
		}
	}
	const unplug = "(qemu) device_del card0"
	card, nic := newCard(t, "connectx-7-ethernet")
	h, asked := Handler(card, nic, same(nic), nil, quiet), 0
	lines := strings.Split(string(text), "\n")
	for i, line := range lines {
		if line == unplug {
			card.Functions()[0].Detach()
		}
		command, is := strings.CutPrefix(line, "$ card ")
		if !is {
			continue
		}
		asked++
		command, piped, filtered := strings.Cut(command, " | ")
		path, body, act := strings.Cut(command, " -d ")
		method := "GET"
		if act {
			method = "POST"
		}
		var shown strings.Builder
		for _, more := range lines[i+1:] {
			if strings.HasPrefix(more, "```") || strings.HasPrefix(more, "$") || more == unplug {
				break
			}
			shown.WriteString(more)
		}
		status, answer := ask(h, method, path, strings.Trim(body, "'"))
		if filtered {
			members, is := strings.CutPrefix(piped, "jq -c .")
			for _, member := range strings.Split(members, ".") {
				var all map[string]json.RawMessage
				if json.Unmarshal([]byte(answer), &all); !is || all[member] == nil {
					t.Fatalf("%s: only a member can be asked for", line)
				}
				answer = string(all[member])
			}
		}
		if (status >= 400) != strings.Contains(shown.String(), "reason") || answer != shown.String() {
			t.Errorf("%s: %d %s, and the guide shows %s", line, status, answer, &shown)
		}
	}
	if asked < 8 {
		t.Errorf("the guide shows only %d calls", asked)
	}
}

func TestMode(t *testing.T) {
	card, nic := newCard(t, "bluefield-3-dpu")
	h := Handler(card, nic, same(nic), nil, quiet)
	want := func(when, computer string) {
		t.Helper()
		var is struct{ Computer json.RawMessage }
		_, b := ask(h, "GET", "status", "")
		if err := json.Unmarshal([]byte(b), &is); err != nil || string(is.Computer) != computer {
			t.Errorf("%s: %s, not %s %v", when, is.Computer, computer, err)
		}
	}
	act := func(path, body string, status int, reason string) {
		t.Helper()
		if code, answer := ask(h, "POST", path, body); code != status || !strings.Contains(answer, reason) {
			t.Errorf("%s %s: %d %s", path, body, code, answer)
		}
	}
	want("new", `{"mode":"dpu","attached":false}`)
	act("card/mode", `{"mode": "nic"}`, 204, "")
	want("set", `{"mode":"dpu","nextMode":"nic","attached":false}`)
	card.Functions()[len(card.Functions())-1].Attach(&vfiouser.Host{})
	act("card/power-cycle", "", 204, "")
	want("after a power cycle", `{"mode":"nic","attached":true}`)
	act("card/mode", `{"mode": "switch"}`, 400, operator.BadBody)
	act("flash/fail", `{"bytes": 0}`, 204, "")
	act("card/mode", `{"mode": "dpu"}`, 507, flashFailed)
	want("refused", `{"mode":"nic","attached":true}`)
	h = handlerOf(t, "bluefield-3-ethernet")
	act("card/mode", `{"mode": "nic"}`, 422, unsupported)
}

// What is broken at the cable is of the adapter that has it, and the rest of the server's.
func TestTwoAdapters(t *testing.T) {
	card, server := newCard(t, "bluefield-3-dpu")
	_, port := newCard(t, "bluefield-3-dpu")
	h := Handler(card, server, same(port), nil, quiet)
	for _, act := range [][2]string{{"port/down", ""}, {"port/lose-frames", `{"count": 2}`}, {"port/fail-sends", `{"count": 3}`},
		{"firmware/lose-commands", `{"count": 4}`}, {"firmware/hang", ""}} {
		ask(h, "POST", act[0], act[1])
	}
	if got, want := server.Faults(), (hca.Faults{FailSends: 3, LoseCommands: 4, Hung: true}); got != want {
		t.Errorf("the server's has %+v", got)
	}
	if got, want := port.Faults(), (hca.Faults{Broken: true, LoseFrames: 2}); got != want {
		t.Errorf("that at the cable has %+v", got)
	}
	var is struct {
		Port   struct{ Up bool }
		Faults json.RawMessage
	}
	_, b := ask(h, "GET", "status", "")
	const all = `{"portDown":true,"portLoseFrames":{"count":2,"skip":0},"portFailSends":{"count":3},` +
		`"firmwareLoseCommands":{"count":4},"firmwareHang":true}`
	if err := json.Unmarshal([]byte(b), &is); err != nil || is.Port.Up || string(is.Faults) != all {
		t.Errorf("%s %v", b, err)
	}
}
