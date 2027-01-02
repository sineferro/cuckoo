// SPDX-License-Identifier: Apache-2.0

package card

import (
	"maps"
	"slices"
	"testing"

	"github.com/sineferro/libhootl/testing/repocheck"
)

// Of other modules, these two are held to the table: libhootl, and what makes the operator API, which is the host's alone.
const (
	hootl = "github.com/sineferro/libhootl"
	api   = "github.com/danielgtaylor/huma/v2"
)

// layers has what each package may import of this module and of libhootl, from the lowest up.
var layers = map[string][]string{
	"internal/pcitext":    {hootl + "/pcie/pci"},
	"internal/state":      {},
	"internal/gateway":    {},
	"internal/flash":      {"internal/image", hootl + "/files/dirlock"},
	"internal/image":      {},
	"internal/bits":       {},
	"internal/wire":       {hootl + "/net/unixsocket"},
	"internal/tmfifo":     {},
	"internal/bootstream": {},
	"internal/console":    {hootl + "/net/listen"},
	"internal/steering":   {},
	"internal/roce":       {},
	"internal/transport":  {},
	"internal/offload":    {"internal/steering"},
	"internal/guest":      {hootl + "/files/yamlfile"},
	"internal/hca": {
		"internal/bits", "internal/image", "internal/offload", "internal/roce", "internal/steering", "internal/transport",
		hootl + "/clock", hootl + "/net/iblink",
	},
	"internal/dpu":             {"internal/hca", "internal/wire"},
	"internal/cardfile":        {"internal/hca", "internal/image", "internal/pcitext", hootl + "/files/yamlfile"},
	"internal/registers":       {"internal/flash", "internal/image"},
	"internal/image/imagetest": {"internal/image"},
	"internal/savedtest":       {"internal/state", hootl + "/pcie/configspace", hootl + "/pcie/vfiouser"},
	"e2e/mkimage":              {"internal/image", "internal/image/imagetest"},
	"internal/device": {
		"internal/cardfile", "internal/flash", "internal/gateway", "internal/hca", "internal/image", "internal/pcitext",
		"internal/registers", "internal/state", hootl + "/pcie/configspace", hootl + "/pcie/vfiouser",
	},
	"internal/rshim": {
		"internal/bootstream", "internal/state", "internal/tmfifo", hootl + "/clock", hootl + "/pcie/configspace",
		hootl + "/pcie/vfiouser",
	},
	"internal/listed": {
		"internal/listedfile", "internal/pcitext", "internal/state",
		hootl + "/pcie/configspace", hootl + "/pcie/vfiouser",
	},
	"internal/listedfile": {"internal/pcitext", hootl + "/files/yamlfile"},
	"internal/control": {
		"internal/cardfile", "internal/device", "internal/hca", "internal/listed", "internal/pcitext", "internal/rshim",
		api + "/...", hootl + "/api/operator", hootl + "/clock", hootl + "/clock/duration", hootl + "/pcie/configspace",
	},
	"cmd/cuckoo": {
		"internal/cardfile", "internal/console", "internal/control", "internal/device", "internal/dpu", "internal/flash",
		"internal/hca", "internal/listed", "internal/listedfile", "internal/pcitext", "internal/rshim", "internal/wire",
		hootl + "/api/endpoint", hootl + "/clock", hootl + "/cli/exitcode", hootl + "/cli/program", hootl + "/files/yamlfile",
		hootl + "/net/unixsocket", hootl + "/pcie/vfiouser",
	},
	"cmd/cuckoo-pib": {"internal/guest", hootl + "/cli/exitcode", hootl + "/cli/program"},
}

// below has the packages that one takes, by way of others too.
func below(name string) map[string]bool {
	all := map[string]bool{}
	for _, next := range layers[name] {
		all[next] = true
		maps.Copy(all, below(next))
	}
	return all
}

// What runs in the virtual machine and what runs beside it have their command lines and the reading of files in common, and
// nothing else.
func TestHostAndGuestAreApart(t *testing.T) {
	host := below("cmd/cuckoo")
	both := []string{hootl + "/cli/exitcode", hootl + "/cli/program", hootl + "/files/yamlfile"}
	for shared := range below("cmd/cuckoo-pib") {
		if host[shared] && !slices.Contains(both, shared) {
			t.Errorf("cmd/cuckoo and cmd/cuckoo-pib share %s", shared)
		}
	}
}

func TestLayers(t *testing.T) {
	repocheck.Open(t, ".").Layers(t, repocheck.Layers{
		May: layers, Guarded: []string{hootl, api},
		ForTests: []string{"internal/image/imagetest", "internal/savedtest", "e2e/mkimage"},
	})
}

// make check runs every step of CI, but for these.
func TestWorkflows(t *testing.T) {
	repocheck.Open(t, ".").Workflows(t, repocheck.Workflows{
		Skip: map[string]string{
			"container.yml":   "it only publishes the image of a release",
			"integration.yml": "it needs checkouts of tyto and flightpath, and a virtual machine",
			"release.yml":     "it only publishes a release",
		},
		Except: map[string]string{
			"make profile":          "it measures, and judges nothing",
			"make test-image":       "it needs containers",
			"make test-packages":    "it needs containers",
			"make test-pib-package": "it needs containers",
		},
		RollUp: "verdict",
	})
}
