// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/device"
	"github.com/sineferro/cuckoo/internal/hca"
	"github.com/sineferro/cuckoo/internal/pci"
	"github.com/sineferro/cuckoo/internal/pcitext"
	"github.com/sineferro/cuckoo/internal/rshim"
)

const about = "The operator API of one card. `cuckoo serve --listen unix:PATH` serves it over a Unix socket, which only its " +
	"user and root can open: whoever can open it needs no token. " +
	"[The guide](https://github.com/sineferro/cuckoo/blob/main/docs/guides/control.md) has examples." + aboutCalls

// aboutCalls is so for a device of any kind.
const aboutCalls = "\n\nA body may have no members but those that are here, and one that is null counts as left out. " +
	"An answer may have members that this document does not. A refusal is `{\"reason\": \"...\"}` with a fixed word, and " +
	"has changed nothing. It may have a `detail` for a person, whose text may change. Beside those of each call, a path " +
	"that the API does not have is answered with 404 `no-route`, and a method that a path does not take with 405 " +
	"`no-method`."

var groups = []*huma.Tag{
	{Name: "Card", Description: "What the card is and how it is, its power, and its link of PCI Express."},
	{Name: "Flash", Description: "What the card keeps without power."},
	{Name: "Port", Description: "The network port, and the frames that leave it."},
	{Name: "Computer", Description: "What the server does to the card's own computer, for the program that has its machine."},
	{Name: "Firmware", Description: "What the driver talks to."},
}

// status is an answer. Its form is that of the card file, where that says the same of a card.
type status struct {
	Name     string    `json:"name" doc:"The name of the card, of its file."`
	Unit     unit      `json:"unit"`
	Attached bool      `json:"attached" doc:"Whether a machine has the physical function, which gives the card its power."`
	Firmware firmware  `json:"firmware"`
	SRIOV    sriov     `json:"sriov"`
	PCI      pciBus    `json:"pci"`
	Port     port      `json:"port"`
	Computer *computer `json:"computer,omitempty"`
	Faults   faults    `json:"faults"`
}

type (
	unit struct {
		SerialNumber string `json:"serialNumber" doc:"The board's serial number."`
		MAC          string `json:"mac" doc:"The port's address, six bytes with colons."`
		GUID         string `json:"guid" doc:"The port's GUID, eight bytes with colons."`
		NodeGUID     string `json:"nodeGuid,omitempty" doc:"The card's own GUID, if it was told one. Without it, the port's."`
	}
	firmware struct {
		Version         string `json:"version" doc:"The version that runs."`
		Pending         string `json:"pending,omitempty" doc:"The version of an image that runs after the next start, if any."`
		ChangedSettings int    `json:"changedSettingsCount" doc:"How many groups of settings differ from their defaults."`
	}
	sriov struct {
		VFs int `json:"offeredVfs" doc:"How many virtual functions the running firmware offers."`
	}
	pciBus struct {
		Link link `json:"link"`
	}
	computer struct {
		Mode     mode           `json:"mode" doc:"Who has the port, by the settings in force: that computer, or the server."`
		NextMode mode           `json:"nextMode,omitempty" doc:"The mode from the firmware's next start on, if it is another."`
		Attached bool           `json:"attached" doc:"Whether a machine has a function of that computer's."`
		Rshim    *rshimFunction `json:"rshim,omitempty"`
	}
	rshimFunction struct {
		Attached bool   `json:"attached" doc:"Whether a machine has the function by which the server reaches the computer."`
		Pushing  bool   `json:"pushing" doc:"Whether the computer waits for a stream to start from, or gets it."`
		Pushed   uint64 `json:"pushedBytes" doc:"How many bytes of that stream have come, or else of the last one."`
		Refused  string `json:"refused,omitempty" doc:"Why the last stream was not taken, for a person to read."`
	}
	link struct {
		Speed speed `json:"speed" doc:"The transfer rate that the link of PCI Express runs at."`
		Width int   `json:"width" doc:"The lanes that it runs at."`
	}
	port struct {
		Type           string `json:"type" enum:"ethernet,infiniband" doc:"What the port is, by the settings in force."`
		Up             bool   `json:"up" doc:"Whether the port's link is up."`
		Connected      bool   `json:"connected" doc:"Whether there is somebody at the other end."`
		FailedOffloads uint64 `json:"failedOffloads" doc:"Checksums and segments not made for the driver that has the port."`
	}
)

// faults has the acts that are in force by their names, and what each was asked.
type faults struct {
	CardFallOff  bool        `json:"cardFallOff,omitempty" doc:"Whether the card fell off the bus."`
	CardLink     *linkFault  `json:"cardLink,omitempty"`
	FlashFail    *flashFault `json:"flashFail,omitempty"`
	PortDown     bool        `json:"portDown,omitempty" doc:"Whether the port's link is held down."`
	LoseFrames   *lossFault  `json:"portLoseFrames,omitempty"`
	DelayFrames  *delayFault `json:"portDelayFrames,omitempty"`
	FailSends    *countFault `json:"portFailSends,omitempty"`
	LoseCommands *countFault `json:"firmwareLoseCommands,omitempty"`
	Hang         bool        `json:"firmwareHang,omitempty" doc:"Whether the firmware stands still, until it is started again."`
}

// The members of the acts, and what is left of them in the status. Those are types of their own as a body is closed and an answer
// is open.
type (
	linkBody struct {
		Speed speed `json:"speed,omitempty" doc:"The transfer rate of a generation of PCI Express. Without it, the best."`
		Width int   `json:"width,omitempty" enum:"1,2,4,8,16" doc:"The lanes. Without it, the best."`
	}
	failBody struct {
		Bytes *int `json:"bytes,omitempty" minimum:"0" doc:"How many bytes are still written first. Without it, no write fails."`
	}
	lossBody struct {
		Count int `json:"count" minimum:"0" doc:"How many are lost. 0 ends it."`
		Skip  int `json:"skip,omitempty" minimum:"0" doc:"How many arrive before those. Without it, 0."`
	}
	delayBody struct {
		Delay string `json:"delay" minLength:"1" doc:"How much later, as 50us, 20ms or 1s, which is the most. 0s ends it."`
	}
	countBody struct {
		Count int `json:"count" minimum:"0" doc:"How many. 0 ends it."`
	}
	errorsBody struct {
		Count int `json:"count" minimum:"1" doc:"How many."`
	}
	modeBody struct {
		Mode mode `json:"mode" doc:"With dpu the card's own computer has the port, and with nic the server."`
	}
	errorBody struct {
		Error pcieError `json:"error" doc:"The error, by its name."`
	}

	identityBody struct {
		SerialNumber string `json:"serialNumber,omitempty" minLength:"1" doc:"The board's serial number: plain ASCII, up to 255."`
		PartNumber   string `json:"partNumber,omitempty" minLength:"1" doc:"The board's part number, in the same form."`
		MAC          string `json:"mac,omitempty" minLength:"1" doc:"The port's address, six bytes in small letters with colons."`
		GUID         string `json:"guid,omitempty" minLength:"1" doc:"The port's GUID, eight bytes in small letters with colons."`
		NodeGUID     string `json:"nodeGuid,omitempty" minLength:"1" doc:"The card's own GUID, in the same form."`
	}

	linkFault struct {
		Speed speed `json:"speed,omitempty" doc:"The transfer rate that was asked for, if it is not the best."`
		Width int   `json:"width,omitempty" doc:"The lanes that were asked for, if they are not the best."`
	}
	flashFault struct {
		Bytes int `json:"bytes" doc:"How many bytes are still written before writing fails."`
	}
	lossFault struct {
		Count int `json:"count" doc:"How many are still to be lost."`
		Skip  int `json:"skip" doc:"How many arrive before those."`
	}
	delayFault struct {
		Delay string `json:"delay" doc:"How much later than they would frames arrive."`
	}
	countFault struct {
		Count int `json:"count" doc:"How many are still to come."`
	}
)

type speed string

// Schema implements [huma.SchemaProvider].
func (speed) Schema(huma.Registry) *huma.Schema { return oneOf(pcitext.Speeds()) }

type mode string

// Schema implements [huma.SchemaProvider].
func (mode) Schema(huma.Registry) *huma.Schema { return oneOf([]string{cardfile.DPU, cardfile.NIC}) }

func modeOf(direct bool) mode {
	if direct {
		return cardfile.NIC
	}
	return cardfile.DPU
}

type pcieError string

// Schema implements [huma.SchemaProvider].
func (pcieError) Schema(huma.Registry) *huma.Schema {
	correctable, uncorrectable := pci.Errors()
	return oneOf(slices.Concat(correctable, uncorrectable))
}

func oneOf(words []string) *huma.Schema {
	s := &huma.Schema{Type: huma.TypeString}
	for _, word := range words {
		s.Enum = append(s.Enum, word)
	}
	return s
}

// always is an act that cannot fail.
func always[B any](act func(B)) doer { return takes(func(b B) error { act(b); return nil }) }

// calls is every call of the API but that for the document. One is added here, and make reference writes it to docs/reference.
func calls(c *device.Card, n *hca.NIC, atPort func(func(*hca.NIC)), beside *rshim.Device) []call {
	return []call{
		{path: "status", group: "Card", summary: "What the card is and how it is",
			text: "Gives what tells the card from others, what runs in it, its link and its port, and the faults in force. " +
				"Each member of `faults` is an act by its name, and is there for as long as something is left of it: without " +
				"faults it is `{}`. A fault is ended by its own act too: by `{}`, or where a member has to be there by 0 or " +
				"`0s`. Until then it stays, also over a power cycle and for the next machine, but for `card/fall-off` and " +
				"`firmware/hang`, which a power cycle ends. An error of PCI Express is in the card's registers and not here. " +
				"`port.connected` of an InfiniBand port is whether its switch has answered since its link was last down, so it " +
				"is false after `port/down`. What is taken while the card changes may have some of it from before and some " +
				"from after.",
			do: gives(func() (s status) {
				own := c.Status()
				atPort(func(port *hca.NIC) { s = statusOf(own, port.Port(), faultsOf(n, port)) })
				if beside != nil {
					is := beside.Status()
					s.Computer.Rshim = &rshimFunction{is.Attached, is.Pushing, is.Pushed, is.Refused}
				}
				return s
			})},

		{path: "card/power-cycle", group: "Card", summary: "Take the card's power and give it back",
			text: "The card starts cold, with the new settings and firmware. It is on the bus again, and recorded errors are " +
				"gone.",
			do: does(c.PowerCycle)},
		{path: "card/fall-off", group: "Card", summary: "Take the card off the bus",
			text: "All reads give ones, until a power cycle.", do: does(c.FallOff)},
		{path: "card/identity", group: "Card", summary: "Have the card be another one of its kind",
			text: "The card has that serial number, part number, MAC, GUID and node GUID from now on, and keeps what is left " +
				"out. A card that was never told a node GUID has its port's. It " +
				"is for whoever swaps the card in a machine's slot, and is done before the machine gets it. What the " +
				"machine reads of the card has them, and `status` has all but the part number. The PCI Express serial " +
				"number is the GUID. All else stays: the flash with its firmware and settings, and the faults. The " +
				"program does not keep it: started again, it has what its file and options say. The same identity again " +
				"is no change, and done at any time. Another is refused with `attached` while a machine has any function " +
				"of the card. If only the machine of the card's own computer has one, that gets the order `hold` of " +
				"`computer/orders`, the card is the other one once it has let go, and then the order is `reset`: ask " +
				"until it is taken. What is no such number, a MAC that is a multicast address among them, is refused with " +
				"`bad-body`. The switch of an InfiniBand port has to know the new GUID.",
			example: `{"serialNumber": "SIM0000001", "partNumber": "SIM-CX7-1E", "mac": "02:00:00:00:71:01", ` +
				`"guid": "02:00:00:03:00:00:71:01"}`,
			refuses: []string{attached}, do: identify(c.Identify)},
		{path: "card/link", group: "Card", summary: "Have the link of PCI Express run slower or narrower",
			text: "The link runs at that speed and those lanes, and at the best of what is left out: `{}` ends it. A " +
				"speed or a width above the card's own is refused with `unsupported`.",
			example: `{"speed": "8GT/s", "width": 8}`, refuses: []string{unsupported},
			do: setLink(c)},
		{path: "card/mode", group: "Card", summary: "Have the card's own computer have the port, or the server",
			text: "Sets the setting `INTERNAL_CPU_OFFLOAD_ENGINE`, as a tool in either machine can: with `dpu` the card's own " +
				"computer has the port, and the server's frames go through it, and with `nic` the server has the port. The " +
				"card keeps it in its flash, and it is in force from the firmware's next start on, which a power cycle is. " +
				"Until then `status` has it as `computer.nextMode`. It is refused with `unsupported` by a card that has no " +
				"computer of its own, and with `flash-failed` if the flash does not take it.",
			example: `{"mode": "nic"}`, refuses: []string{unsupported, flashFailed}, do: setMode(c)},
		{path: "card/error", group: "Card", summary: "Record an error of PCI Express",
			text: "The error is recorded in the registers of the physical function, until the guest clears it or the card " +
				"loses power.",
			example: `{"error": "bad-tlp"}`,
			do:      raiseError(c)},

		{path: "flash/fail", group: "Flash", summary: "Have writes to the flash fail",
			text: "Writing the flash fails after that many more bytes, and at once with 0. `{}` ends it, as `flash/restore` " +
				"does.",
			example: `{"bytes": 30000}`, do: always(func(b failBody) {
				if b.Bytes == nil {
					c.RestoreFlash()
				} else {
					c.FailFlash(*b.Bytes)
				}
			})},
		{path: "flash/restore", group: "Flash", summary: "Have writes to the flash work again",
			text: "Writing the flash works again.", do: does(c.RestoreFlash)},

		{path: "port/down", group: "Port", summary: "Hold the port's link down",
			text: "The port's link goes down whatever is at its other end, until `port/up`.",
			do:   does(func() { atPort(func(port *hca.NIC) { port.BreakPort(true) }) })},
		{path: "port/up", group: "Port", summary: "Let the port's link come up again",
			text: "The port's link may come up again, which it does where somebody is at the other end.",
			do:   does(func() { atPort(func(port *hca.NIC) { port.BreakPort(false) }) })},
		{path: "port/errors", group: "Port", summary: "Count errors on the wire",
			text: "The port has seen that many more frames with errors.", example: `{"count": 7}`,
			do: always(func(b errorsBody) { atPort(func(port *hca.NIC) { port.AddErrors(b.Count) }) })},
		{path: "port/lose-frames", group: "Port", summary: "Lose frames that leave",
			text: "Frames that leave the port are lost on the way, after so many that are not. What is reliable sends " +
				"them again. A `count` of 0 ends it.",
			example: `{"count": 2, "skip": 10}`,
			do:      always(func(b lossBody) { atPort(func(port *hca.NIC) { port.LoseFrames(b.Skip, b.Count) }) })},
		{path: "port/delay-frames", group: "Port", summary: "Have frames that leave arrive later",
			text: "Frames that leave the port from now on arrive that much later, in their order. At most 32 MiB are on " +
				"their way: what is more is lost. What is no length of time, or not of 0s to 1s, is refused with `bad-body`.",
			example: `{"delay": "20ms"}`,
			do: takes(func(b delayBody) error {
				by, err := time.ParseDuration(b.Delay)
				if err == nil {
					atPort(func(port *hca.NIC) { err = port.DelayFrames(by) })
				}
				if err != nil {
					return refused(badBody, "delay: expected a length of time from 0s to 1s, such as 20ms")
				}
				return nil
			})},
		{path: "port/fail-sends", group: "Port", summary: "Have requests to send fail",
			text: "The next requests to send, of any function, end in an error. The driver sets its queue right; a queue " +
				"pair of RDMA is a program's to set right. A `count` of 0 ends it.",
			example: `{"count": 1}`, do: always(func(b countBody) { n.FailSends(b.Count) })},

		{path: "firmware/lose-commands", group: "Firmware", summary: "Lose commands to the firmware",
			text: "The next commands to the firmware are lost, and never end. The driver gives each up after a minute. A " +
				"`count` of 0 ends it.",
			example: `{"count": 1}`, do: always(func(b countBody) { n.LoseCommands(b.Count) })},
		{path: "firmware/hang", group: "Firmware", summary: "Have the firmware stop",
			text: "The firmware stops. The driver finds out by its health counter, and starts it again.", do: does(n.Hang)},
	}
}

// onTheBus is what any kind of device does by the calls that the bus knows.
type onTheBus interface {
	SetLink(pcitext.Link) error
	RaiseError(name string) error
}

func setMode(c *device.Card) doer {
	return takes(func(b modeBody) error {
		switch err := c.SetDirect(b.Mode == cardfile.NIC); {
		case err == nil:
			return nil
		case errors.Is(err, device.ErrNoComputer):
			return refused(unsupported, err.Error())
		default:
			return refused(flashFailed, err.Error())
		}
	})
}

func setLink(d onTheBus) doer {
	return takes(func(b linkBody) error {
		return d.SetLink(pcitext.Link{Speed: pcitext.ParseSpeed(string(b.Speed)), Width: b.Width})
	})
}

func raiseError(d onTheBus) doer {
	return takes(func(b errorBody) error { return d.RaiseError(string(b.Error)) })
}

// identify gives what an identity says. The rules for it are those of the device's file, whose places the detail names.
func identify(act func(partNumber string, unit cardfile.Unit) error) doer {
	return takes(func(b identityBody) error {
		unit := cardfile.Unit{SerialNumber: b.SerialNumber}
		if b.MAC != "" && unit.MAC.Set(b.MAC) != nil {
			return refused(badBody, "mac: expected six bytes in small letters, such as 02:00:00:00:71:01, and not all zeros")
		}
		for _, g := range []struct {
			member, text string
			to           *cardfile.GUID
		}{{"guid", b.GUID, &unit.GUID}, {"nodeGuid", b.NodeGUID, &unit.NodeGUID}} {
			if g.text != "" && g.to.Set(g.text) != nil {
				return refused(badBody, g.member+": expected eight bytes in small letters, such as "+
					"02:00:00:03:00:00:71:01, and not all zeros")
			}
		}
		switch err := act(b.PartNumber, unit); {
		case err == nil, errors.Is(err, pcitext.ErrNoPlace):
			return err
		case errors.Is(err, pcitext.ErrAttached):
			return refused(attached, err.Error()+": take it out first")
		default:
			return refused(badBody, strings.ReplaceAll(err.Error(), "\n", "; "))
		}
	})
}

func busOf(l pcitext.Link) pciBus { return pciBus{link{speed(l.Speed.String()), l.Width}} }

// linkFaultOf is nil where the link runs as it can.
func linkFaultOf(l pcitext.Link) *linkFault {
	if l == (pcitext.Link{}) {
		return nil
	}
	return &linkFault{speed(l.Speed.String()), l.Width}
}

// faultsOf are those of the server's adapter, but for what is at the cable, which another adapter may have.
func faultsOf(server, port *hca.NIC) hca.Faults {
	at, own := port.Faults(), server.Faults()
	at.FailSends, at.LoseCommands, at.Hung = own.FailSends, own.LoseCommands, own.Hung
	return at
}

func statusOf(is device.Status, at hca.Port, broken hca.Faults) status {
	s := status{
		Name: is.Name, Unit: unit{is.SerialNumber, is.MAC.String(), is.GUID.String(), is.NodeGUID.String()},
		Attached: is.Attached,
		Firmware: firmware{is.Firmware, is.Pending, is.Settings}, SRIOV: sriov{is.VFs},
		PCI:    busOf(is.Link),
		Port:   port{cardfile.Ethernet, at.Up, at.Connected, at.Unfinished},
		Faults: faults{CardFallOff: is.OffBus, CardLink: linkFaultOf(is.Degraded), PortDown: broken.Broken, Hang: broken.Hung},
	}
	if is.InfiniBand {
		s.Port.Type = cardfile.InfiniBand
	}
	if own := is.Computer; own != nil {
		s.Computer = &computer{Mode: modeOf(own.Direct), Attached: own.Attached}
		if own.NextDirect != own.Direct {
			s.Computer.NextMode = modeOf(own.NextDirect)
		}
	}
	if is.FlashFailing {
		s.Faults.FlashFail = &flashFault{is.FlashAfter}
	}
	if broken.LoseFrames > 0 {
		s.Faults.LoseFrames = &lossFault{broken.LoseFrames, broken.LoseAfter}
	}
	if broken.Delay > 0 {
		s.Faults.DelayFrames = &delayFault{strings.Replace(broken.Delay.String(), "\u00b5", "u", 1)}
	}
	if broken.FailSends > 0 {
		s.Faults.FailSends = &countFault{broken.FailSends}
	}
	if broken.LoseCommands > 0 {
		s.Faults.LoseCommands = &countFault{broken.LoseCommands}
	}
	return s
}

func handler(c *device.Card, n *hca.NIC, atPort func(func(*hca.NIC)), beside *rshim.Device, log *slog.Logger) http.Handler {
	h, _ := newAPI(info(), groups, append(calls(c, n, atPort, beside), orderCalls(beside)...), acts(log))
	return h
}

// acts has the log tell of each act that was done.
func acts(log *slog.Logger) func(path string, body any) {
	return func(path string, body any) {
		asked, _ := json.Marshal(body) //nolint:errcheck // it was read from JSON
		log.Info("act", "path", path, "body", string(asked))
	}
}

func info() huma.Info {
	return huma.Info{Title: "cuckoo operator API", Version: "v0", Description: about, License: license}
}

var license = &huma.License{Name: "Apache-2.0", Identifier: "Apache-2.0"}
