// SPDX-License-Identifier: Apache-2.0

package card

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/testing/repocheck"
)

// Each target is anchored: Go refuses a pattern that a second one of the package matches too.
func TestMakeFuzzesEveryTarget(t *testing.T) {
	read := func(file string) string {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	var there, run []string
	for _, file := range repocheck.Open(t, ".").Files() {
		if strings.HasSuffix(file, "_test.go") {
			for _, m := range regexp.MustCompile(`(?m)^func (Fuzz\w+)\(`).FindAllStringSubmatch(read(file), -1) {
				there = append(there, "./"+path.Dir(file)+" "+m[1])
			}
		}
	}
	line := regexp.MustCompile(`(?m)^\t.* -fuzz '\^(Fuzz\w+)\$\$' .* (\./\S+)$`)
	for _, m := range line.FindAllStringSubmatch(read("Makefile"), -1) {
		run = append(run, m[2]+" "+m[1])
	}
	slices.Sort(there)
	slices.Sort(run)
	if !slices.Equal(there, run) || len(there) == 0 {
		t.Errorf("the code has the targets\n%s\nand make fuzz runs, by an anchored name,\n%s",
			strings.Join(there, "\n"), strings.Join(run, "\n"))
	}
}

// The scripts of e2e may run beside each other, and one with two machines takes the next port too.
func TestScriptsHavePortsOfTheirOwn(t *testing.T) {
	scripts, err := filepath.Glob("e2e/*.py")
	if err != nil {
		t.Fatal(err)
	}
	of, named := map[int]string{}, 0
	for _, file := range scripts {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`len\(sys\.argv\) > 1 else (\d+)\b`).FindAllSubmatch(text, -1) {
			named++
			first, err := strconv.Atoi(string(m[1]))
			if err != nil {
				t.Fatal(err)
			}
			for _, port := range []int{first, first + 1} {
				if other := of[port]; other != "" {
					t.Errorf("%s and %s have the port %d", other, file, port)
				}
				of[port] = file
			}
		}
	}
	if named < 15 {
		t.Errorf("only %d scripts name a port", named)
	}
}
