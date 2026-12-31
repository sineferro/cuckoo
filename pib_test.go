// SPDX-License-Identifier: Apache-2.0

package card

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // git's own name of a file
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/sineferro/libhootl/testing/repocheck"
)

const pib = "third-party/pib/"

// pibChange has a file of changes.patch, and git's names of what it was and is.
var pibChange = regexp.MustCompile(`(?m)^diff --git a/(\S+) b/\S+\nindex ([0-9a-f]{40})\.\.([0-9a-f]{40}) `)

// pibChanged is what the first lines of a changed file have, in C and in a Makefile.
var pibChanged = regexp.MustCompile(`(?m)^( \*|#) Changed for cuckoo, `)

// blob is git's name of a file by what is in it.
func blob(text []byte) string {
	return fmt.Sprintf("%x", sha1.Sum(append(fmt.Appendf(nil, "blob %d\x00", len(text)), text...))) //nolint:gosec // git's own
}

// What was changed in the work of others can be read in the patch, so it has to be of the files that are here.
func TestPibChanges(t *testing.T) {
	patch, err := os.ReadFile(pib + "changes.patch")
	if err != nil {
		t.Fatal(err)
	}
	in := map[string]bool{}
	for _, m := range pibChange.FindAllSubmatch(patch, -1) {
		file := string(m[1])
		in[file] = true
		text, err := os.ReadFile(pib + file)
		if err != nil {
			t.Fatal(err)
		}
		if blob(text) != string(m[3]) {
			t.Errorf("%s is not as changes.patch has it: run make pib-changes", file)
		}
	}
	for _, glob := range []string{"*.[ch]", "test/pibnetd/*"} {
		files, err := filepath.Glob(pib + glob)
		if err != nil || len(files) == 0 {
			t.Fatal(files, err)
		}
		for _, path := range files {
			text, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if file := strings.TrimPrefix(path, pib); pibChanged.Match(text) != in[file] {
				t.Errorf("%s: does it say that it was changed, and is it in changes.patch? One is so, and the other is not", file)
			}
		}
	}
}

// A hash holds a file and not the patch, whose lines are held by what they make of the files: upstream's.
func TestPibChangesUndone(t *testing.T) {
	patch, err := os.ReadFile(pib + "changes.patch")
	if err != nil {
		t.Fatal(err)
	}
	was, dir := map[string]string{}, t.TempDir()
	for _, m := range pibChange.FindAllSubmatch(patch, -1) {
		file := string(m[1])
		was[file] = string(m[2])
		text, err := os.ReadFile(pib + file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), text, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if n := bytes.Count(patch, []byte("\ndiff --git ")) + 1; len(was) != n {
		t.Fatalf("%d of the %d files in the patch are looked at", len(was), n)
	}
	undo := exec.CommandContext(t.Context(), "patch", "-R", "-p1", "-s", "-f")
	undo.Dir, undo.Stdin = dir, bytes.NewReader(patch)
	if said, err := undo.CombinedOutput(); err != nil {
		t.Fatalf("patch -R: %v\n%s", err, said)
	}
	for file, want := range was {
		text, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		if blob(text) != want {
			t.Errorf("without changes.patch %s is not as it was: run make pib-changes", file)
		}
	}
}

// The driver has another licence than the rest, and each of its sources says so.
func TestPibLicence(t *testing.T) {
	text, err := os.ReadFile(pib + "LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	for _, said := range []string{"GENERAL PUBLIC LICENSE", "OpenIB.org BSD"} {
		if !strings.Contains(string(text), said) {
			t.Errorf("its LICENSE has no %s", said)
		}
	}
	notice := regexp.MustCompile(`(?i)under the GPL version 2 or BSD license`)
	seen := 0
	for _, file := range repocheck.Open(t, ".").Files() {
		if !strings.HasPrefix(file, pib) || !slices.Contains([]string{".c", ".h"}, filepath.Ext(file)) {
			continue
		}
		seen++
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.SplitAfterN(string(text), "\n", 16)
		if !notice.MatchString(strings.Join(lines[:min(15, len(lines))], "")) {
			t.Errorf("%s does not say its licence in its first lines", file)
		}
	}
	if seen == 0 {
		t.Error("there is no source of it")
	}
}

// DKMS compares the kernel's name with this in the same way.
func TestPibKernels(t *testing.T) {
	text, err := os.ReadFile("packaging/pib/dkms.conf")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^BUILD_EXCLUSIVE_KERNEL='(.*)'$`).FindSubmatch(text)
	if m == nil {
		t.Fatal("no kernel is left out")
	}
	builds := regexp.MustCompile(string(m[1]))
	for kernel, want := range map[string]bool{
		"5.14.0-741.el9.x86_64": true, "5.14.0-503.11.1.el9_5.aarch64": true, "5.14.0-1-amd64": false, "5.14.21": false,
		"5.15.0-100-generic": true, "5.19.17": true, "6.1.0-40-amd64": true,
		"6.8.0-163-generic": true, "6.12.122+deb13-amd64": true, "7.3.8+deb13-amd64": true, "7.3-rc1": true, "7.0.0": true,
		"5.4.0-200-generic": false, "5.13.19": false, "5.1.0": false, "4.18.0-553.el8_10.x86_64": false, "7.4.0": false,
		"7.30.1": false, "8.0.1": false, "15.14.0": false,
	} {
		if builds.MatchString(kernel) != want {
			t.Errorf("%s: %v, want %v", kernel, !want, want)
		}
	}
}
