// SPDX-License-Identifier: Apache-2.0

// Package flash keeps what a card keeps without power: its firmware images and its settings, in a directory. A server that is
// killed at any moment leaves there either what was before a change or what is after it.
package flash

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/sineferro/cuckoo/internal/image"
)

// Contents is what the flash holds.
type Contents struct {
	Running  *image.Image      // the image that the card runs, or nil for the one it was made with
	Pending  *image.Image      // the image for the next start, or nil
	Settings map[uint32][]byte // for the next start, where they differ from the defaults
}

var (
	// ErrWrite is a flash that no longer takes writes.
	ErrWrite = errors.New("the flash does not take the write")
	// errInUse is a directory that another server has.
	errInUse = errors.New("another process has the directory")
)

// Flash is the flash of one card.
type Flash struct {
	Contents
	dir     string
	lock    *os.File
	failing bool
	budget  int // bytes that a failing flash still takes
}

const (
	indexName   = "flash.json"
	imagePrefix = "image-"
	version     = 1
)

type index struct {
	Version  int               `json:"version"`
	Running  string            `json:"running,omitempty"`
	Pending  string            `json:"pending,omitempty"`
	Settings map[uint32][]byte `json:"settings,omitempty"`
}

// Open reads a card's flash. An empty directory is a new card, and one that is not there is made.
func Open(dir string) (*Flash, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	d, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	f := &Flash{dir: dir, lock: d}
	if err := lock(d); err != nil {
		d.Close()
		return nil, err
	}
	if err := f.read(); err != nil {
		d.Close()
		return nil, err
	}
	return f, nil
}

func lock(dir *os.File) error {
	switch err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
	case errors.Is(err, syscall.EWOULDBLOCK):
		return fmt.Errorf("%w %s: stop it, or give another directory", errInUse, dir.Name())
	case err != nil:
		return fmt.Errorf("a lock on %s, which keeps a second server out: %w", dir.Name(), err)
	}
	return nil
}

func (f *Flash) read() error {
	path := filepath.Join(f.dir, indexName)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var i index
	if err := json.Unmarshal(b, &i); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if i.Version != version {
		return fmt.Errorf("%s: another version of cuckoo made it: give another directory", path)
	}
	if f.Running, err = f.load(i.Running); err != nil {
		return err
	}
	f.Settings = i.Settings
	f.Pending, err = f.load(i.Pending)
	return err
}

func (f *Flash) load(name string) (*image.Image, error) {
	if name == "" {
		return nil, nil
	}
	path := filepath.Join(f.dir, filepath.Base(name))
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if imageName(b) != name {
		return nil, fmt.Errorf("%s: not what was written", path)
	}
	i, err := image.Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return i, nil
}

func imageName(b []byte) string {
	if b == nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return imagePrefix + hex.EncodeToString(sum[:])
}

// Close lets another server have the directory.
func (f *Flash) Close() error { return f.lock.Close() }

// Fail has every write fail once so many more bytes were written. Restore undoes it.
func (f *Flash) Fail(after int) { f.failing, f.budget = true, after }

// Restore has writes work again.
func (f *Flash) Restore() { f.failing = false }

// Failing tells whether writes fail, and how many bytes go well before that.
func (f *Flash) Failing() (after int, failing bool) { return f.budget, f.failing }

// Take counts bytes that are written to the flash outside its kept contents, such as those of an image on its way in.
func (f *Flash) Take(n int) error {
	if !f.failing {
		return nil
	}
	if f.budget -= n; f.budget < 0 {
		f.budget = 0
		return ErrWrite
	}
	return nil
}

// Set keeps a setting for the next start; nil brings its default back.
func (f *Flash) Set(setting uint32, value []byte) error {
	if err := f.Take(len(value) + 4); err != nil {
		return err
	}
	next := f.Contents
	if next.Settings = maps.Clone(f.Settings); next.Settings == nil {
		next.Settings = map[uint32][]byte{}
	}
	if next.Settings[setting] = value; value == nil {
		delete(next.Settings, setting)
	}
	return f.Replace(next)
}

// ResetSettings brings every default back at the next start.
func (f *Flash) ResetSettings() error {
	if err := f.Take(4); err != nil {
		return err
	}
	next := f.Contents
	next.Settings = nil
	return f.Replace(next)
}

// SetPending keeps an image for the next start; nil forgets the one there was. Its bytes were counted on their way in.
func (f *Flash) SetPending(i *image.Image) error {
	if err := f.Take(4); err != nil {
		return err
	}
	next := f.Contents
	next.Pending = i
	return f.Replace(next)
}

// Start is the firmware's start: it takes the pending image.
func (f *Flash) Start() error {
	if f.Pending == nil {
		return nil
	}
	next := f.Contents
	next.Running, next.Pending = f.Pending, nil
	return f.Replace(next)
}

// Replace has the flash hold something else altogether, as when a saved card comes back.
func (f *Flash) Replace(c Contents) error {
	running, pending := c.Running.Bytes(), c.Pending.Bytes()
	i := index{Version: version, Running: imageName(running), Pending: imageName(pending), Settings: c.Settings}
	for name, b := range map[string][]byte{i.Running: running, i.Pending: pending} {
		if _, err := os.Stat(filepath.Join(f.dir, name)); name == "" || err == nil {
			continue
		}
		if err := f.write(name, b); err != nil {
			return err
		}
	}
	b, err := json.MarshalIndent(i, "", "\t")
	if err != nil {
		return err
	}
	if err := f.write(indexName, append(b, '\n')); err != nil {
		return err
	}
	f.Contents = c
	f.sweep(i)
	return nil
}

// write puts a file in place whole or not at all, for whoever reads it after this process. It waits for no disk: a guest
// waits for the card meanwhile, and QEMU gives a card up that does not answer for 5 seconds.
func (f *Flash) write(name string, b []byte) error {
	path := filepath.Join(f.dir, name)
	file, err := os.OpenFile(path+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(b)
	if err = errors.Join(err, file.Close()); err == nil {
		err = os.Rename(path+".new", path)
	}
	if err != nil {
		_ = os.Remove(path + ".new") // whose room a full disk wants back
	}
	return err
}

// sweep removes the images that no longer count. One that stays does no harm, and the next change tries again.
func (f *Flash) sweep(i index) {
	entries, _ := os.ReadDir(f.dir)
	for _, e := range entries {
		if n := e.Name(); strings.HasPrefix(n, imagePrefix) && n != i.Running && n != i.Pending {
			_ = os.Remove(filepath.Join(f.dir, n))
		}
	}
}
