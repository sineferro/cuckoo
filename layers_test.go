// SPDX-License-Identifier: Apache-2.0

package card

import (
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/sineferro/cuckoo/"

// layers has what each package may import of this module, from the lowest up.
var layers = map[string][]string{
	"internal/vfiouser":   {"internal/clock"},
	"internal/pci":        {},
	"internal/pcitext":    {},
	"internal/state":      {},
	"internal/gateway":    {},
	"internal/flash":      {"internal/image"},
	"internal/image":      {},
	"internal/bits":       {},
	"internal/clock":      {},
	"internal/wire":       {},
	"internal/tmfifo":     {},
	"internal/bootstream": {},
	"internal/console":    {},
	"internal/steering":   {},
	"internal/roce":       {},
	"internal/infiniband": {},
	"internal/transport":  {},
	"internal/offload":    {"internal/steering"},
	"internal/guest":      {"internal/yamlfile"},
	"internal/program":    {},
	"internal/yamlfile":   {},
	"internal/hca": {
		"internal/bits", "internal/clock", "internal/image", "internal/infiniband", "internal/offload", "internal/roce",
		"internal/steering", "internal/transport",
	},
	"internal/dpu":             {"internal/clock", "internal/hca", "internal/wire"},
	"internal/cardfile":        {"internal/hca", "internal/image", "internal/pcitext", "internal/yamlfile"},
	"internal/registers":       {"internal/flash", "internal/image"},
	"internal/image/imagetest": {"internal/image"}, // for tests
	"internal/reference":       {},                 // the same
	"internal/savedtest":       {},                 // and this
	"e2e/mkimage":              {"internal/image", "internal/image/imagetest"},
	"internal/device": {
		"internal/cardfile", "internal/flash", "internal/gateway", "internal/hca", "internal/image", "internal/pci",
		"internal/pcitext", "internal/registers", "internal/state", "internal/vfiouser",
	},
	"internal/rshim": {
		"internal/bootstream", "internal/clock", "internal/pci", "internal/state", "internal/tmfifo", "internal/vfiouser",
	},
	"internal/listed":     {"internal/listedfile", "internal/pci", "internal/pcitext", "internal/state", "internal/vfiouser"},
	"internal/listedfile": {"internal/pcitext", "internal/yamlfile"},
	"internal/control": {
		"internal/cardfile", "internal/clock", "internal/device", "internal/hca", "internal/listed", "internal/pci",
		"internal/pcitext", "internal/rshim",
	},
	"cmd/cuckoo": {
		"internal/cardfile", "internal/clock", "internal/console", "internal/control", "internal/device", "internal/dpu",
		"internal/flash", "internal/hca", "internal/listed", "internal/listedfile", "internal/pcitext", "internal/program",
		"internal/rshim", "internal/vfiouser", "internal/wire", "internal/yamlfile",
	},
	"cmd/cuckoo-pib": {"internal/guest", "internal/program"},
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

// api is what makes the operator API, which is the host's alone.
const api = "github.com/danielgtaylor/huma/v2"

// What runs in the virtual machine and what runs beside it have their command lines and the reading of files in common, and
// nothing else.
func TestHostAndGuestAreApart(t *testing.T) {
	host := below("cmd/cuckoo")
	for shared := range below("cmd/cuckoo-pib") {
		if host[shared] && shared != "internal/program" && shared != "internal/yamlfile" {
			t.Errorf("cmd/cuckoo and cmd/cuckoo-pib share %s", shared)
		}
	}
}

func TestLayers(t *testing.T) {
	seen := map[string]bool{}
	taken := map[string][]string{}
	err := filepath.WalkDir(".", func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			return err
		}
		from := path.Dir(file)
		seen[from] = true
		may, known := layers[from]
		if !known {
			t.Errorf("%s is in no layer", file)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, i := range parsed.Imports {
			name, err := strconv.Unquote(i.Path.Value)
			if err != nil {
				return err
			}
			if own, inside := strings.CutPrefix(name, module); inside {
				taken[from] = append(taken[from], own)
				if !slices.Contains(may, own) {
					t.Errorf("%s may not import %s", file, own)
				}
			}
			if strings.HasPrefix(name, api) && from != "internal/control" {
				t.Errorf("%s may not import %s", file, name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, may := range layers {
		if !seen[name] {
			t.Errorf("%s has a layer and no code", name)
		}
		for _, other := range may {
			if !slices.Contains(taken[name], other) {
				t.Errorf("%s may import %s, and does not", name, other)
			}
		}
	}
}
