// SPDX-License-Identifier: Apache-2.0

// Package bootstream reads what is pushed to a BlueField's boot FIFO: images one behind the other, each with a head, and behind
// the last the text of a bf.cfg if there is one. It takes out what a machine starts from without the firmware between, which is
// the kernel, the initramfs and the arguments, and passes over the rest, that firmware among it. The images go to files as they
// come, and never into memory.
package bootstream

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
)

// What a stream may have at most.
const (
	maxImages    = 256
	maxKernel    = 256 << 20
	maxInitramfs = 3 << 30
	maxArguments = 4 << 10
	maxConfig    = 1<<20 - 1<<10 // so that it is no more than a mebibyte with the heads of its archive
)

// The head of an image: three numbers, with the lowest byte first.
const (
	headSize = 24
	magic    = 0x13026642
	major    = 1
	maxMinor = 2
)

// chip is the version of images that a BlueField-3 is taken to want. It takes the highest that is not above it.
const chip = 2

// The images that are taken, by their numbers.
const (
	argumentsID = 59
	kernelID    = 62
	initramfsID = 63
)

// What can be wrong with a stream.
var (
	errEmpty     = errors.New("nothing was pushed")
	errHead      = errors.New("there is no head of an image where one is due")
	errVersion   = errors.New("an image has a head of a version that is not known")
	errSum       = errors.New("an image does not have its checksum")
	errShort     = errors.New("the stream ends before its last image does")
	errImages    = fmt.Errorf("there are more than %d images", maxImages)
	errKernel    = fmt.Errorf("the kernel has more than %d bytes", maxKernel)
	errInitramfs = fmt.Errorf("the initramfs has more than %d bytes", maxInitramfs)
	errArguments = fmt.Errorf("the boot arguments have more than %d bytes", maxArguments)
	errConfig    = fmt.Errorf("the text behind the images has more than %d bytes", maxConfig)
	errNoKernel  = errors.New("there is no kernel")
	errText      = errors.New("the boot arguments are not one line of plain text")
)

// Reader takes a stream apart. The first thing that is wrong with it stays.
type Reader struct {
	kernel, initramfs *file
	arguments         *text
	config            []byte

	err    error
	empty  bool
	images int
	head   []byte // of an image, as far as it is there
	last   bool   // the images have ended, or do so with this one

	left int // of the image and what fills its last word
	fill int // how much of that is the latter
	sum  uint32
	want uint32
	to   sink // where the image goes, or nil
}

// sink is where an image goes.
type sink interface {
	// take says whether an image of a version is wanted, and starts anew for it.
	take(version, size int) (bool, error)
	write(p []byte) error
}

// NewReader has the kernel and the initramfs go to two files, which are empty.
func NewReader(kernel, initramfs *os.File) *Reader {
	return &Reader{
		kernel: newFile(kernel, maxKernel, errKernel), initramfs: newFile(initramfs, maxInitramfs, errInitramfs),
		arguments: &text{version: none}, empty: true,
	}
}

// Write takes the next bytes. Once it gives an error it gives the same for all that follows.
func (r *Reader) Write(p []byte) error {
	for r.empty = r.empty && len(p) == 0; r.err == nil && len(p) > 0; {
		var n int
		switch {
		case r.left > 0:
			n, r.err = r.image(p)
		case r.last:
			if n = len(p); len(r.config)+n > maxConfig {
				r.err = errConfig
			} else {
				r.config = append(r.config, p...)
			}
		default:
			n = min(len(p), headSize-len(r.head))
			if r.head = append(r.head, p[:n]...); len(r.head) == headSize {
				r.err = r.start()
				r.head = r.head[:0]
			}
		}
		p = p[n:]
	}
	return r.err
}

// start reads the head of an image.
func (r *Reader) start() error {
	what, length := binary.LittleEndian.Uint64(r.head), binary.LittleEndian.Uint64(r.head[8:])
	field := func(at int) int { return int(what >> at & 0xf) }
	switch {
	case uint32(what) != magic:
		return errHead
	case field(32) != major || field(36) > maxMinor || field(52) != headSize/8:
		return errVersion
	}
	if r.images++; r.images > maxImages {
		return errImages
	}
	r.to = nil
	switch what >> 56 {
	case kernelID:
		r.to = r.kernel
	case initramfsID:
		r.to = r.initramfs
	case argumentsID:
		r.to = r.arguments
	}
	size := int(uint32(length))
	r.fill = -size & 7
	r.left, r.sum, r.want = size+r.fill, 0, uint32(length>>32)
	r.last = binary.LittleEndian.Uint64(r.head[16:]) == 0 // the images that follow, a bit for each number
	if r.to != nil {
		wanted, err := r.to.take(field(48), size)
		if err != nil {
			return err
		}
		if !wanted {
			r.to = nil
		}
	}
	return r.check()
}

// image takes what there is of the image that is on its way.
func (r *Reader) image(p []byte) (n int, err error) {
	p = p[:min(len(p), r.left)]
	r.sum = crc32.Update(r.sum, crc32.IEEETable, p)
	r.left -= len(p)
	if data := len(p) - max(r.fill-r.left, 0); r.to != nil && data > 0 {
		if err := r.to.write(p[:data]); err != nil {
			return 0, err
		}
	}
	return len(p), r.check()
}

func (r *Reader) check() error {
	if r.left == 0 && r.sum != r.want {
		return errSum
	}
	return nil
}

// End is the end of the stream. It gives the boot arguments, with the files complete: a bf.cfg is behind the initramfs, as an
// archive of its own.
func (r *Reader) End() (arguments string, err error) {
	switch {
	case r.err != nil:
		return "", r.err
	case r.empty:
		return "", errEmpty
	case r.left > 0 || !r.last:
		return "", errShort
	case r.kernel.version == none:
		return "", errNoKernel
	}
	line := bytes.TrimRight(r.arguments.b, "\x00\n")
	for _, c := range line {
		if c < ' ' || c > '~' {
			return "", errText
		}
	}
	if config := bytes.TrimRight(r.config, "\x00"); len(config) > 0 { // zeros fill the last word of a stream
		if err := r.initramfs.write(archive(r.initramfs.size, config)); err != nil {
			return "", err
		}
	}
	return string(line), errors.Join(r.kernel.w.Flush(), r.initramfs.w.Flush())
}

const none = -1 // for the version of an image that has not come

// better says whether an image is to take the place of one of another version.
func better(version, had int) bool { return version > had && version <= chip }

// file is an image that goes to a file.
type file struct {
	f             *os.File
	w             *bufio.Writer
	version, size int
	most          int
	tooLong       error
}

func newFile(f *os.File, most int, tooLong error) *file {
	return &file{f: f, w: bufio.NewWriterSize(f, 64<<10), version: none, most: most, tooLong: tooLong}
}

func (f *file) take(version, size int) (bool, error) {
	if !better(version, f.version) {
		return false, nil
	}
	if size > f.most {
		return false, f.tooLong
	}
	f.w.Reset(f.f)
	f.version, f.size = version, 0
	_, err := f.f.Seek(0, 0)
	return true, errors.Join(err, f.f.Truncate(0))
}

func (f *file) write(p []byte) error {
	f.size += len(p)
	_, err := f.w.Write(p)
	return err
}

// text is an image that is short.
type text struct {
	b       []byte
	version int
}

func (t *text) take(version, size int) (bool, error) {
	if !better(version, t.version) {
		return false, nil
	}
	if size > maxArguments {
		return false, errArguments
	}
	t.b, t.version = nil, version
	return true, nil
}

func (t *text) write(p []byte) error {
	t.b = append(t.b, p...)
	return nil
}

// archive gives an archive with /etc/bf.cfg to stand behind so many bytes of an initramfs. A kernel unpacks one after the other,
// and looks for the next at a multiple of four bytes.
func archive(behind int, config []byte) []byte {
	b := make([]byte, -behind&3)
	entry := func(name string, mode, links int, data []byte) {
		const owner, when, device, sum = 0, 0, 0, 0
		b = fmt.Appendf(b, "070701%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%s\x00", 0, mode, owner, owner, links, when,
			len(data), device, device, device, device, len(name)+1, sum, name)
		b = append(b, make([]byte, -(behind+len(b))&3)...)
		b = append(b, data...)
		b = append(b, make([]byte, -(behind+len(b))&3)...)
	}
	const directory, file = 0o040755, 0o100600
	entry("etc", directory, 2, nil)
	entry("etc/bf.cfg", file, 1, config)
	entry("TRAILER!!!", 0, 1, nil)
	return b
}
