// SPDX-License-Identifier: Apache-2.0

package card

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/pcie/vfiouser"
	"github.com/sineferro/libhootl/testing/repocheck"
)

var fenced = regexp.MustCompile("(?ms)^```.*?^```$")

func TestPages(t *testing.T) {
	r := repocheck.Open(t, ".")
	r.Links(t)
	r.Plain(t)
	r.Wrapped(t, 130, "docs/reference")
}

func TestSources(t *testing.T) {
	repocheck.Open(t, ".", "third_party/pib").SPDX(t, "Apache-2.0")
}

// pages has the text of every page that is written here, and not that of others.
func pages(t *testing.T) map[string]string {
	t.Helper()
	all := map[string]string{}
	for _, file := range repocheck.Open(t, ".").Files() {
		if strings.HasSuffix(file, ".md") {
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			all[file] = string(text)
		}
	}
	if len(all) < 25 {
		t.Fatalf("only %d pages", len(all))
	}
	return all
}

// A page names a file from the root, from its own directory, or by the last part alone. What these pages name of Linux and of
// others begins with none of the directories that are here.
func TestThePagesNameWhatIsThere(t *testing.T) {
	there, named := map[string]bool{}, 0
	for _, file := range repocheck.Open(t, ".").Files() {
		there[path.Base(file)] = true
		for dir := file; dir != "."; dir = path.Dir(dir) {
			there[dir] = true
		}
	}
	made := regexp.MustCompile(`^(local|bin)(/|$)`) // what make writes
	ours := regexp.MustCompile(`^(\.claude|\.github|cmd|docs|e2e|examples|internal|packaging|scripts|third_party)/`)
	source := regexp.MustCompile(`^[\w-]+(\.go|\.py|\.sh|_test\.c)$`)
	of := regexp.MustCompile("`([^`\\s]+)`")
	rule := regexp.MustCompile(`^x(_test)?\.go$`) // of any file
	for page, text := range pages(t) {
		for _, m := range of.FindAllStringSubmatch(fenced.ReplaceAllString(text, ""), -1) {
			name := strings.TrimSuffix(m[1], "/")
			if made.MatchString(name) || strings.ContainsAny(name, "*<$") || rule.MatchString(name) ||
				!ours.MatchString(name) && !source.MatchString(name) {
				continue
			}
			if named++; !there[name] && !there[path.Join(path.Dir(page), name)] {
				t.Errorf("%s names %s, which is not there", page, m[1])
			}
		}
	}
	if named < 100 {
		t.Errorf("the pages name only %d files", named)
	}
}

// What a page tells people to type is there: the targets of make, the commands of the programs, the options of cuckoo, and
// the tests that it names.
func TestThePagesNameCommandsThatAreThere(t *testing.T) {
	read := func(file string) string {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	var tests strings.Builder
	for _, file := range repocheck.Open(t, ".").Files() {
		if strings.HasSuffix(file, "_test.go") {
			tests.WriteString(read(file))
		}
	}
	for _, c := range []struct {
		on, name, in, is string // is has the name in the place of NAME
		least            int
	}{
		{`.`, "(?m)(?:`|^)make ([a-z][a-z0-9-]+)", read("Makefile"), `(?m)^([a-z0-9 -]+ )?NAME( [a-z0-9 -]+)?:`, 20},
		{`.`, "`(?:/usr/bin/)?cuckoo-pib ([a-z]+)", read("docs/reference/pib-cli.md"), "(?m)^## `cuckoo-pib NAME`$", 2},
		{`.`, "(?m)(?:[`/]|^ *)cuckoo ([a-z]+) -", read("docs/reference/cli.md"), "(?m)^## `cuckoo NAME`$", 3},
		{`^docs/(concepts|guides/(attach|card-file))\.md$`, "[` ]--([a-z-]+)[` =]", read("docs/reference/cli.md"),
			`(?m)^ +(-., )?--NAME( |$)`, 15},
		{`.`, "`((?:Test|Fuzz)[A-Z]\\w+)`", tests.String(), `(?m)^func NAME\(`, 3},
	} {
		named := 0
		for page, text := range pages(t) {
			if strings.HasPrefix(page, "third_party/") || !regexp.MustCompile(c.on).MatchString(page) {
				continue
			}
			for _, m := range regexp.MustCompile(c.name).FindAllStringSubmatch(text, -1) {
				if named++; !regexp.MustCompile(strings.ReplaceAll(c.is, "NAME", m[1])).MatchString(c.in) {
					t.Errorf("%s names %s, which is not there", page, strings.Trim(m[0], "`\n "))
				}
			}
		}
		if named < c.least {
			t.Errorf("the pages name only %d like %s", named, c.name)
		}
	}
}

// A bound is named by its package and its constant.
func TestBoundsNameConstants(t *testing.T) {
	text, err := os.ReadFile("docs/bounds.md")
	if err != nil {
		t.Fatal(err)
	}
	named := regexp.MustCompile("`([a-z]+)\\.([a-zA-Z]+)`").FindAllSubmatch(text, -1)
	hootl := map[string]string{ // those of libhootl, with what the page says that they are
		"vfiouser.MaxTransfer": fmt.Sprintf("%d KiB", vfiouser.MaxTransfer>>10),
		"vfiouser.MaxState":    fmt.Sprintf("%d MiB", vfiouser.MaxState>>20),
	}
	for name, size := range hootl {
		if !regexp.MustCompile(`(?m)^\|.*\b` + size + `\b.*` + "`" + name + "`").Match(text) {
			t.Errorf("docs/bounds.md does not have %s as %s", name, size)
		}
	}
	for _, m := range named {
		if hootl[string(m[1])+"."+string(m[2])] != "" {
			continue
		}
		dir := "internal/" + string(m[1])
		sources, err := filepath.Glob(dir + "/*.go")
		if err != nil {
			t.Fatal(err)
		}
		// Alone, in a list of names, or in a block of constants. A test may change one that is a variable.
		is := regexp.MustCompile(`(?m)^\s*(const |var )?(\w+, )*` + string(m[2]) + `(, \w+)*\s+=`)
		if !slices.ContainsFunc(sources, func(file string) bool {
			text, err := os.ReadFile(file)
			return err == nil && !strings.HasSuffix(file, "_test.go") && is.Match(text)
		}) {
			t.Errorf("docs/bounds.md names %s.%s, which is not there", m[1], m[2])
		}
	}
	if len(named) < 40 {
		t.Errorf("docs/bounds.md names only %d constants", len(named))
	}
}
