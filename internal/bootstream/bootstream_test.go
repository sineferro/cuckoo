// SPDX-License-Identifier: Apache-2.0

package bootstream

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// picture is an image of a stream that the tests make.
type picture struct {
	id, version int
	data        string
}

// stream writes images as the tool that makes streams does.
func stream(all ...picture) (b []byte) {
	for i, p := range all {
		follow := uint64(0)
		for _, next := range all[i+1:] {
			follow |= 1 << next.id
		}
		data := append([]byte(p.data), make([]byte, -len(p.data)&7)...)
		b = binary.LittleEndian.AppendUint64(b, magic|major<<32|maxMinor<<36|uint64(p.version)<<48|3<<52|uint64(p.id)<<56)
		b = binary.LittleEndian.AppendUint64(b, uint64(len(p.data))|uint64(crc32.ChecksumIEEE(data))<<32)
		b = binary.LittleEndian.AppendUint64(b, follow)
		b = append(b, data...)
	}
	return b
}

type parts struct{ kernel, initramfs, arguments string }

// read takes a stream in pieces of a size.
func read(t testing.TB, b []byte, piece int) (parts, error) {
	t.Helper()
	dir := t.TempDir()
	var files [2]*os.File
	for i, name := range []string{"kernel", "initramfs"} {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		files[i] = f
	}
	r := NewReader(files[0], files[1])
	for len(b) > 0 {
		n := min(piece, len(b))
		r.Write(b[:n])
		b = b[n:]
	}
	arguments, err := r.End()
	kernel, errK := os.ReadFile(files[0].Name())
	initramfs, errI := os.ReadFile(files[1].Name())
	if err := errors.Join(errK, errI); err != nil {
		t.Fatal(err)
	}
	return parts{string(kernel), string(initramfs), arguments}, err
}

const (
	kernel    = "a kernel of 21 bytes."
	initramfs = "an initramfs"
	arguments = "console=hvc0 quiet"
)

var usual = []picture{{6, 0, "firmware"}, {argumentsID, 0, arguments}, {kernelID, 0, kernel}, {initramfsID, 0, initramfs}}

func TestRead(t *testing.T) {
	long := strings.Repeat("0123456789", 20000)
	for name, c := range map[string]struct {
		in   []picture
		want parts
	}{
		"usual":          {usual, parts{kernel, initramfs, arguments}},
		"long":           {[]picture{{kernelID, 0, long}, {initramfsID, 0, long + "."}}, parts{long, long + ".", ""}},
		"a kernel alone": {[]picture{{kernelID, 0, kernel}}, parts{kernel, "", ""}},
		"another first":  {[]picture{{initramfsID, 0, "i"}, {kernelID, 0, "k"}, {7, 0, ""}}, parts{"k", "i", ""}},
		"of versions": {[]picture{{kernelID, 0, long}, {kernelID, 1, "1"}, {kernelID, 3, "3"}, {argumentsID, 0, "none"},
			{argumentsID, 2, "two\n\x00"}}, parts{"1", "", "two"}},
	} {
		for _, piece := range []int{1, 8, 1 << 20} {
			if got, err := read(t, stream(c.in...), piece); err != nil || got != c.want {
				t.Errorf("%s, by %d: %.80q %v", name, piece, got, err)
			}
		}
	}
}

func TestBroken(t *testing.T) {
	good := stream(usual...)
	with := func(at int, v byte) []byte {
		b := bytes.Clone(good)
		b[at] ^= v
		return b
	}
	sized := func(id, size int) []byte {
		b := stream(picture{id, 0, ""})
		binary.LittleEndian.PutUint32(b[8:], uint32(size))
		return b
	}
	var many []picture
	for range maxImages {
		many = append(many, picture{6, 0, ""})
	}
	empty := stream(picture{6, 0, ""}, picture{kernelID, 0, ""})[:headSize]
	empty[12] ^= 1
	for name, c := range map[string]struct {
		in   []byte
		want error
	}{
		"nothing":                {nil, errEmpty},
		"no stream":              {bytes.Repeat([]byte("text"), 20), errHead},
		"another major":          {with(4, 3), errVersion},
		"a newer minor":          {with(4, 0x10), errVersion},
		"a longer head":          {with(6, 0x70), errVersion},
		"a byte is another":      {with(headSize, 1), errSum},
		"a sum is another":       {with(12, 1), errSum},
		"one of an empty image":  {append(empty, good...), errSum},
		"the fill is another":    {with(len(good)-1, 1), errSum},
		"cut in a head":          {good[:headSize-1], errShort},
		"cut in an image":        {good[:len(good)-8], errShort},
		"cut between two":        {good[:headSize+8], errShort},
		"no kernel":              {stream(picture{initramfsID, 0, initramfs}), errNoKernel},
		"a kernel for others":    {stream(picture{kernelID, chip + 1, kernel}), errNoKernel},
		"images without end":     {stream(append(many, picture{kernelID, 0, kernel})...), errImages},
		"a kernel too long":      {sized(kernelID, maxKernel+1), errKernel},
		"an initramfs too long":  {sized(initramfsID, maxInitramfs+1), errInitramfs},
		"arguments too long":     {sized(argumentsID, maxArguments+1), errArguments},
		"arguments of two lines": {stream(picture{argumentsID, 0, "a\nb"}, picture{kernelID, 0, kernel}), errText},
		"a config too long":      {append(bytes.Clone(good), make([]byte, maxConfig+1)...), errConfig},
	} {
		if _, err := read(t, c.in, 1<<16); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// What is wrong is told at once, and stays so.
func TestAnErrorStays(t *testing.T) {
	r := NewReader(nil, nil)
	if err := r.Write(make([]byte, headSize)); !errors.Is(err, errHead) {
		t.Error(err)
	}
	if err := r.Write(stream(usual...)); !errors.Is(err, errHead) {
		t.Error(err)
	}
}

// A bf.cfg is behind the initramfs where a kernel finds it, whatever the length of that is.
func TestConfig(t *testing.T) {
	const config = "UPDATE_BMC=no\nubuntu_PASSWORD='x'\n"
	cpio, _ := exec.LookPath("cpio")
	for n := range 9 {
		text := config + strings.Repeat("#", n)
		in := []picture{{kernelID, 0, kernel}, {initramfsID, 0, "x"}, {initramfsID, 1, initramfs[:n]}}
		b := append(stream(in...), text...)
		b = append(b, make([]byte, -len(b)&7)...)
		got, err := read(t, b, 8)
		if err != nil || !strings.HasPrefix(got.initramfs, initramfs[:n]) {
			t.Fatalf("%q %v", got, err)
		}
		at := (n + 3) &^ 3
		if entries := unpack(t, got.initramfs, at); entries["etc"] != "" || entries["etc/bf.cfg"] != text || len(entries) != 3 {
			t.Errorf("%d: %q", n, entries)
		}
		if cpio == "" {
			continue
		}
		c := exec.Command(cpio, "--extract", "--quiet", "--to-stdout", "etc/bf.cfg")
		c.Stdin = strings.NewReader(got.initramfs[at:])
		if out, err := c.Output(); err != nil || string(out) != text {
			t.Errorf("cpio has %q %v", out, err)
		}
	}
	got, err := read(t, append(stream(usual...), 0, 0, 0, 0, 0, 0, 0, 0), 8)
	if err != nil || got.initramfs != initramfs {
		t.Errorf("zeros alone are a config: %q %v", got, err)
	}
}

// The longest text that is taken adds no more than a mebibyte to an initramfs, with the heads of its archive.
func TestALongConfig(t *testing.T) {
	long := bytes.Repeat([]byte("#"), maxConfig)
	if _, err := read(t, append(stream(usual...), long...), 1<<16); err != nil {
		t.Error(err)
	}
	for behind := range 4 {
		if n := len(archive(behind, long)); n > 1<<20 {
			t.Errorf("%d bytes behind %d", n, behind)
		}
	}
}

// unpack reads an archive as a kernel does, from a place in what it is given.
func unpack(t *testing.T, s string, at int) map[string]string {
	t.Helper()
	all := map[string]string{}
	field := func(i int) (v int) {
		for _, c := range s[at+6+8*i:][:8] {
			v = v<<4 | strings.IndexRune("0123456789abcdef", c)
		}
		return v
	}
	for {
		if s[at:at+6] != "070701" {
			t.Fatalf("no entry at %d of %q", at, s)
		}
		size, name := field(6), s[at+110:][:field(11)-1]
		data := (at + 110 + len(name) + 1 + 3) &^ 3
		all[name] = s[data:][:size]
		if name == "TRAILER!!!" {
			return all
		}
		at = (data + size + 3) &^ 3
	}
}

// MKBFB names the open tool that writes such streams, for one look at whether ours are the same.
func TestTool(t *testing.T) {
	tool := os.Getenv("MKBFB")
	if tool == "" {
		t.Skip("MKBFB names no tool")
	}
	dir := t.TempDir()
	run := []string{"-I", tool}
	for _, p := range []struct{ option, data string }{{"image", kernel}, {"initramfs", initramfs}} {
		file := filepath.Join(dir, p.option)
		if err := os.WriteFile(file, []byte(p.data), 0o600); err != nil {
			t.Fatal(err)
		}
		run = append(run, "--"+p.option+"-v0", file)
	}
	made := filepath.Join(dir, "stream")
	run = append(run, "--boot-args-v0", "="+arguments, "--boot-args-v2", "=of two", made)
	if out, err := exec.Command("python3", run...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	b, err := os.ReadFile(made)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := read(t, b, 8); err != nil || got != (parts{kernel, initramfs, "of two"}) {
		t.Errorf("%q %v", got, err)
	}
	ours := filepath.Join(dir, "ours")
	if err := os.WriteFile(ours, stream(usual...), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("python3", "-I", tool, "-c", ours).CombinedOutput(); err != nil {
		t.Errorf("the tool does not take ours: %v: %s", err, out)
	}
}

// Whatever comes, in whatever pieces, is refused or gives the same as in one.
func FuzzRead(f *testing.F) {
	f.Add(stream(usual...), 8)
	f.Add(append(stream(usual...), "bf.cfg"...), 5)
	f.Add(stream(picture{kernelID, 0, "0"}, picture{kernelID, 1, "one"}), 1)
	f.Fuzz(func(t *testing.T, b []byte, piece int) {
		one, errOne := read(t, b, 1<<20)
		other, errOther := read(t, b, max(piece, 1))
		if fmt.Sprint(errOne) != fmt.Sprint(errOther) || errOne == nil && one != other {
			t.Fatalf("%q %v, and %q %v", one, errOne, other, errOther)
		}
	})
}
