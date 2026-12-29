// SPDX-License-Identifier: Apache-2.0

package card

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	link    = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	heading = regexp.MustCompile(`(?m)^#+ (.+)$`)
	fenced  = regexp.MustCompile("(?ms)^```.*?^```$")
	inline  = regexp.MustCompile("`[^`\n]*`")
	dropped = regexp.MustCompile(`[^a-z0-9 _-]`)
)

// files has every file that belongs to the repository, by its path.
func files(t *testing.T) map[string]bool {
	t.Helper()
	all := map[string]bool{}
	err := filepath.WalkDir(".", func(file string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case !d.IsDir():
			all[file] = true
		case slices.Contains([]string{".git", "bin", "local"}, file):
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// pages has the text of every page that is written here, and not that of others.
func pages(t *testing.T) map[string]string {
	t.Helper()
	all := map[string]string{}
	for file := range files(t) {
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

// anchors are the names that GitHub gives the headings of a page.
func anchors(text string) (all []string) {
	for _, h := range heading.FindAllStringSubmatch(fenced.ReplaceAllString(text, ""), -1) {
		title := link.ReplaceAllString(strings.ToLower(h[1]), "")
		all = append(all, strings.ReplaceAll(dropped.ReplaceAllString(title, ""), " ", "-"))
	}
	return all
}

func TestLinksLeadSomewhere(t *testing.T) {
	all, followed := pages(t), 0
	for page, text := range all {
		text = inline.ReplaceAllString(fenced.ReplaceAllString(text, ""), "")
		for _, m := range link.FindAllStringSubmatch(text, -1) {
			if strings.Contains(m[1], ":") {
				continue
			}
			followed++
			file, anchor, _ := strings.Cut(m[1], "#")
			target := page
			if file != "" {
				target = path.Join(path.Dir(page), file)
			}
			if _, err := os.Stat(target); err != nil {
				t.Errorf("%s: %v", page, err)
			} else if anchor != "" && !slices.Contains(anchors(all[target]), anchor) {
				t.Errorf("%s: %s has no heading %q", page, target, anchor)
			}
		}
	}
	if followed < 80 {
		t.Errorf("only %d links", followed)
	}
}

// A page names a file from the root, from its own directory, or by the last part alone. What these pages name of Linux and of
// others begins with none of the directories that are here.
func TestThePagesNameWhatIsThere(t *testing.T) {
	all, there, named := files(t), map[string]bool{}, 0
	for file := range all {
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
	for file := range files(t) {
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
	for _, m := range named {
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

// Lines are wrapped, so that a change shows as the lines that changed. Tables cannot be, nor what is to be typed, and what is
// generated has the code's.
func TestPagesArePlain(t *testing.T) {
	for page, text := range pages(t) {
		n, code := 0, false
		for line := range strings.Lines(text) {
			if n++; strings.HasPrefix(line, "```") {
				code = !code
			}
			typed := code || strings.HasPrefix(line, "    ")
			if len(line) > 131 && line[0] != '|' && !typed && !strings.HasPrefix(page, "docs/reference/") {
				t.Errorf("%s:%d has %d columns", page, n, len(line)-1)
			}
			if i := strings.IndexFunc(line, func(r rune) bool { return r > '~' }); i >= 0 {
				t.Errorf("%s:%d is not plain ASCII", page, n)
			}
		}
	}
}
