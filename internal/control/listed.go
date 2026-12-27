// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/sineferro/cuckoo/internal/cardfile"
	"github.com/sineferro/cuckoo/internal/listed"
	"github.com/sineferro/cuckoo/internal/pcitext"
)

const listedAbout = "The operator API of a listed device: one that a machine lists and that does nothing. `cuckoo serve " +
	"--listen unix:PATH` serves it over a Unix socket, which only its user and root can open: whoever can open it " +
	"needs no token. " +
	"[The guide](https://github.com/sineferro/cuckoo/blob/main/docs/guides/listed-device.md) has examples. The calls are those " +
	"of a network card's API that are of the bus, and it has none of the others." + aboutCalls

var listedGroups = []*huma.Tag{
	{Name: "Card", Description: "What the device is and how it is, its power, and its link of PCI Express."},
}

type (
	listedStatus struct {
		Name     string       `json:"name" doc:"The name of the device, of its file."`
		Unit     listedUnit   `json:"unit"`
		Attached bool         `json:"attached" doc:"Whether a machine has the device. Without one it has no power."`
		PCI      pciBus       `json:"pci"`
		Faults   listedFaults `json:"faults"`
	}
	listedUnit struct {
		SerialNumber    string `json:"serialNumber" doc:"The board's serial number."`
		PCISerialNumber string `json:"pciSerialNumber,omitempty" doc:"That of PCI Express, eight bytes, if it has one."`
	}
	listedFaults struct {
		CardFallOff bool       `json:"cardFallOff,omitempty" doc:"Whether the device fell off the bus."`
		CardLink    *linkFault `json:"cardLink,omitempty"`
	}
)

// listedCalls is every call of a listed device's API but that for the document.
func listedCalls(d *listed.Device) []call {
	return []call{
		{path: "status", group: "Card", summary: "What the device is and how it is",
			text: "Gives what tells the device from others, its link, and the faults in force. Each member of `faults` is an " +
				"act by its name: without faults it is `{}`. A slower link stays until its own act ends it, by `{}`, also over " +
				"a power cycle and for the next machine. A power cycle ends `card/fall-off`. An error of PCI Express is in the " +
				"device's registers and not here.",
			do: gives(func() listedStatus { return listedStatusOf(d.Status()) })},
		{path: "card/power-cycle", group: "Card", summary: "Take the device's power and give it back",
			text: "The device is on the bus again, and recorded errors are gone.", do: does(func() { d.PowerCycle() })},
		{path: "card/fall-off", group: "Card", summary: "Take the device off the bus",
			text: "All reads give ones, until a power cycle.", do: does(func() { d.FallOff() })},
		{path: "card/identity", group: "Card", summary: "Have the device be another one of its kind",
			text: "The device has that serial number and part number from now on, and keeps what is left out. It is for " +
				"whoever swaps the device in a machine's slot, and is done before the machine gets it. All else stays: " +
				"the serial number of PCI Express, the link and the faults. The program does not keep it: started again, " +
				"it has what its file and options say. The same identity again is no change, and done at any time. " +
				"Another is refused with `attached` while a machine has the device. A `mac`, `guid` or `nodeGuid` is refused " +
				"with `unsupported`, and so is a `partNumber` where the file has no vital product data.",
			example: `{"serialNumber": "SIM0000003", "partNumber": "SIM-GPU"}`,
			refuses: []string{attached, unsupported}, do: identify(identifyListed(d))},
		{path: "card/link", group: "Card", summary: "Have the link of PCI Express run slower or narrower",
			text: "The link runs at that speed and those lanes, and as the file has it in what is left out: `{}` ends it. A " +
				"speed or a width above the file's is refused with `unsupported`.",
			example: `{"speed": "8GT/s", "width": 8}`, refuses: []string{unsupported}, do: setLink(d)},
		{path: "card/error", group: "Card", summary: "Record an error of PCI Express",
			text:    "The error is recorded in the registers of the device, until the guest clears it or the device loses power.",
			example: `{"error": "bad-tlp"}`, do: raiseError(d)},
	}
}

func identifyListed(d *listed.Device) func(string, cardfile.Unit) error {
	return func(partNumber string, unit cardfile.Unit) error {
		if unit.MAC != 0 || unit.GUID != 0 || unit.NodeGUID != 0 {
			return fmt.Errorf("%w: a listed device has no port, and so no mac, guid or nodeGuid", pcitext.ErrNoPlace)
		}
		return d.Identify(unit.SerialNumber, partNumber)
	}
}

func listedStatusOf(is listed.Status) listedStatus {
	return listedStatus{
		Name: is.Name, Unit: listedUnit{is.Unit.SerialNumber, is.Unit.PCISerialNumber.String()}, Attached: is.Attached,
		PCI: busOf(is.Link), Faults: listedFaults{is.OffBus, linkFaultOf(is.Degraded)},
	}
}

func listedHandler(d *listed.Device, log *slog.Logger) http.Handler {
	h, _ := newAPI(listedInfo(), listedGroups, listedCalls(d), acts(log))
	return h
}

func listedInfo() huma.Info {
	return huma.Info{Title: "cuckoo operator API of a listed device", Version: "v0", Description: listedAbout, License: license}
}
