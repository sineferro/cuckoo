// SPDX-License-Identifier: Apache-2.0

package flash

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/sineferro/cuckoo/internal/image"
	"github.com/sineferro/cuckoo/internal/image/imagetest"
)

var one, two = made(1), made(2)

func made(sub uint16) *image.Image {
	return imagetest.Parsed(image.Info{Version: image.Version{Major: 28, Minor: 99, Sub: sub}}, 4096)
}

func same(a, b *image.Image) bool { return reflect.DeepEqual(a, b) }

func open(t *testing.T, dir string) *Flash {
	t.Helper()
	f, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// again is the same flash after the server was killed.
func again(t *testing.T, f *Flash) *Flash {
	t.Helper()
	f.Close()
	return open(t, f.dir)
}

func TestSettingsAreKept(t *testing.T) {
	f := open(t, filepath.Join(t.TempDir(), "new"))
	must(t, f.Set(128, []byte{1, 2}))
	must(t, f.Set(7, []byte{7}))
	f = again(t, f)
	if !bytes.Equal(f.Settings[128], []byte{1, 2}) {
		t.Fatalf("%+v", f.Contents)
	}
	must(t, f.Set(128, nil))
	if f = again(t, f); f.Settings[128] != nil || f.Settings[7] == nil {
		t.Fatalf("%+v", f.Contents)
	}
	must(t, f.ResetSettings())
	if f = again(t, f); len(f.Settings) != 0 {
		t.Errorf("%+v", f.Contents)
	}
}

func TestImagesWaitForAStart(t *testing.T) {
	f := open(t, t.TempDir())
	must(t, f.SetPending(one))
	must(t, f.Start())
	must(t, f.SetPending(two))
	f = again(t, f)
	if !same(f.Running, one) || !same(f.Pending, two) {
		t.Fatal("not both images as they were")
	}
	must(t, f.SetPending(nil))
	if f = again(t, f); !same(f.Running, one) || f.Pending != nil {
		t.Fatal("not the running image alone")
	}
	if e, _ := os.ReadDir(f.dir); len(e) != 2 {
		t.Error("files left behind:", e)
	}
}

// TestKilled stops a change after each of its steps, by having a directory in the way of the next.
func TestKilled(t *testing.T) {
	for _, blocked := range []string{imageName(two.Bytes()), indexName} {
		f := open(t, t.TempDir())
		must(t, f.SetPending(one))
		must(t, os.Mkdir(filepath.Join(f.dir, blocked+".new"), 0o700))
		if err := f.SetPending(two); err == nil {
			t.Fatal("not blocked")
		}
		if !same(f.Pending, one) {
			t.Error("in memory another is pending")
		}
		if f = again(t, f); !same(f.Pending, one) {
			t.Error("another is pending")
		}
	}
}

func TestDamage(t *testing.T) {
	f := open(t, t.TempDir())
	must(t, f.SetPending(one))
	if _, err := Open(f.dir); !errors.Is(err, errInUse) || !strings.Contains(err.Error(), f.dir+": stop it") {
		t.Error("two servers:", err)
	}
	f.Close()
	name := filepath.Join(f.dir, imageName(one.Bytes()))
	must(t, os.WriteFile(name, []byte("other"), 0o600))
	if _, err := Open(f.dir); err == nil {
		t.Error("a changed image was taken")
	}
	none := []byte("no image")
	must(t, os.WriteFile(filepath.Join(f.dir, imageName(none)), none, 0o600))
	must(t, os.WriteFile(filepath.Join(f.dir, indexName), []byte(`{"version":1,"running":"`+imageName(none)+`"}`), 0o600))
	if _, err := Open(f.dir); !errors.Is(err, image.ErrFormat) {
		t.Error("what is no image was taken:", err)
	}
	must(t, os.WriteFile(filepath.Join(f.dir, indexName), []byte(`{"version":2}`), 0o600))
	if _, err := Open(f.dir); err == nil {
		t.Error("another version was taken")
	}
}

// What is wrong is said with the whole path, as one computer has the flash of many cards.
func TestErrorsNameThePlace(t *testing.T) {
	name := imageName([]byte("one"))
	for _, c := range []struct{ index, image, want string }{
		{`{"version":`, "", "%s/flash.json: "},
		{`{"version":2}`, "", "%s/flash.json: another version of cuckoo made it: give another directory"},
		{`{"version":1,"running":"` + name + `"}`, "", "%s/" + name + ": no such file"},
		{`{"version":1,"running":"` + name + `"}`, "two", "%s/" + name + ": not what was written"},
		{`{"version":1,"running":"` + name + `"}`, "one", "%s/" + name + ": not a sound image"},
	} {
		dir := t.TempDir()
		must(t, os.WriteFile(filepath.Join(dir, indexName), []byte(c.index), 0o600))
		if c.image != "" {
			must(t, os.WriteFile(filepath.Join(dir, name), []byte(c.image), 0o600))
		}
		if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), fmt.Sprintf(c.want, dir)) {
			t.Errorf("%s: %v", c.index, err)
		}
	}
}

// A file system may have no such locks, and nobody can stop another server then.
func TestLockThatCannotBeHad(t *testing.T) {
	d, err := os.Open(t.TempDir())
	must(t, err)
	d.Close()
	if err := lock(d); !errors.Is(err, syscall.EBADF) || errors.Is(err, errInUse) || !strings.Contains(err.Error(), d.Name()) {
		t.Error(err)
	}
}

func TestOnlyTheUserReadsIt(t *testing.T) {
	f := open(t, filepath.Join(t.TempDir(), "new"))
	must(t, f.SetPending(one))
	for name, want := range map[string]os.FileMode{"": 0o700, indexName: 0o600, imageName(one.Bytes()): 0o600} {
		if s, err := os.Stat(filepath.Join(f.dir, name)); err != nil || s.Mode().Perm() != want {
			t.Errorf("%q: %v, %v", name, s, err)
		}
	}
}

// A disk that is full gets its room back from what could not be put in place.
func TestNothingIsLeftOfAFailedWrite(t *testing.T) {
	f := open(t, t.TempDir())
	must(t, os.Mkdir(filepath.Join(f.dir, indexName), 0o700))
	if err := f.Set(1, []byte{1}); err == nil {
		t.Fatal("not blocked")
	}
	if e, _ := os.ReadDir(f.dir); len(e) != 1 {
		t.Error("files left behind:", e)
	}
}

// An image that cannot be removed does no harm, and the change was made.
func TestLeftoversAreNoFailure(t *testing.T) {
	f := open(t, t.TempDir())
	must(t, os.MkdirAll(filepath.Join(f.dir, imagePrefix+"other", "full"), 0o700))
	if err := f.Set(1, []byte{1}); err != nil || f.Settings[1] == nil {
		t.Error(err)
	}
}

func TestFailingWrites(t *testing.T) {
	f := open(t, t.TempDir())
	must(t, f.Set(1, []byte{1}))
	f.Fail(10)
	must(t, f.Take(6))
	must(t, f.Take(4))
	for name, err := range map[string]error{
		"bytes": f.Take(1), "a setting": f.Set(1, []byte{2}), "all settings": f.ResetSettings(),
		"an image": f.SetPending(one),
	} {
		if !errors.Is(err, ErrWrite) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if after, failing := f.Failing(); after != 0 || !failing || f.Settings[1][0] != 1 || f.Pending != nil {
		t.Errorf("%+v", f.Contents)
	}
	f.Restore()
	must(t, f.Set(1, []byte{2}))
}
