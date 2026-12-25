// SPDX-License-Identifier: Apache-2.0

package card

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// scripts/check-release-binary.sh holds a program that is built to its list. This holds the list to the program, so that none
// allows more than is linked.
func TestReleaseModules(t *testing.T) {
	for _, program := range []string{"cuckoo", "cuckoo-pib"} {
		text, err := os.ReadFile("scripts/release-modules-" + program + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		listed := slices.DeleteFunc(strings.Split(strings.TrimSpace(string(text)), "\n"),
			func(line string) bool { return strings.HasPrefix(line, "#") })
		for _, system := range []string{"linux", "freebsd", "openbsd", "netbsd"} {
			cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-f",
				"{{with .Module}}{{if not .Main}}{{.Path}}{{end}}{{end}}", "./cmd/"+program)
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=-mod=readonly", "GOWORK=off", "GOOS="+system)
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(program, system, err)
			}
			linked := strings.Fields(string(out))
			slices.Sort(linked)
			if linked = slices.Compact(linked); !slices.Equal(linked, listed) {
				t.Errorf("for %s %s links %q, and its list has %q", system, program, linked, listed)
			}
		}
	}
}

// The builds stamp what scripts/version.sh says, and most of what looks at a program asks that script again: were it wrong,
// both would be.
func TestVersion(t *testing.T) {
	root := t.TempDir()
	// Nothing else of the environment: the repository of whoever runs this may be in it.
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@a", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@a",
		"GIT_AUTHOR_DATE=1700000000 +0000", "GIT_COMMITTER_DATE=1700000000 +0000"}
	in := func(dir string, command ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), command[0], command[1:]...)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(command, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	says := func(dir, want string) {
		t.Helper()
		if got := in(dir, "scripts/version.sh"); got != want {
			t.Errorf("says %s, want %s", got, want)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"scripts/version.sh", "scripts/archived.txt", ".gitattributes", ".gitignore", "go.mod"} {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		write(name, string(text))
	}
	in(root, "git", "init", "-q")
	in(root, "git", "add", ".")
	in(root, "git", "commit", "-q", "-m", "one")
	commit := in(root, "git", "rev-parse", "HEAD")[:7]
	says(root, commit)
	in(root, "git", "tag", "v1.2.0-rc.1")
	says(root, "v1.2.0-rc.1-"+commit)
	in(root, "git", "tag", "v1.2.0")
	says(root, "v1.2.0-"+commit)
	if err := os.Mkdir(filepath.Join(root, "local"), 0o700); err != nil {
		t.Fatal(err)
	}
	write("local/built", "")
	says(root, "v1.2.0-"+commit)

	// An archive is no repository, also where it lies in one, which is that of somebody else.
	archive := filepath.Join(root, "local", "archive")
	in(root, "sh", "-c", "mkdir local/archive && git archive HEAD | tar -x -C local/archive")
	says(archive, "v1.2.0-"+commit)
	for _, dir := range []string{root, archive} {
		if got := in(dir, "scripts/version.sh", "--time"); got != "1700000000" {
			t.Errorf("the commit is of %q", got)
		}
	}

	write("new", "")
	says(root, "v1.2.0-"+commit+"-dirty")
	if err := os.Remove(filepath.Join(root, "new")); err != nil {
		t.Fatal(err)
	}
	write("go.mod", "module other\n")
	says(root, "v1.2.0-"+commit+"-dirty")
}

// The image is built by the Go that builds the rest of a release: Go's own images do not follow go.mod to another one.
func TestImageHasTheToolchain(t *testing.T) {
	read := func(file, pattern string) string {
		t.Helper()
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(pattern).FindSubmatch(text)
		if m == nil {
			t.Fatalf("%s has nothing like %s", file, pattern)
		}
		return string(m[1])
	}
	of := read("go.mod", `(?m)^toolchain go(\S+)$`)
	if in := read("Dockerfile", `(?m)^FROM \S+ golang:([0-9.]+)-\w+@sha256:[0-9a-f]{64} `); in != of {
		t.Errorf("the image is built by Go %s, and go.mod has %s", in, of)
	}
}
