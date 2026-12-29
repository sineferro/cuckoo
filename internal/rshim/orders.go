// SPDX-License-Identifier: Apache-2.0

package rshim

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/sineferro/cuckoo/internal/bootstream"
)

// What is to happen to the computer.
const (
	Hold  = "hold"  // its system is gone, and it waits for a stream
	Boot  = "boot"  // it starts once from what was pushed
	Reset = "reset" // it starts from its disk
)

// Order is one of these. Its number only tells it from others.
type Order struct {
	Number    uint64
	Name      string
	Arguments string // of the kernel, with Boot
}

// orders are what is given out, which is the last order alone.
type orders struct {
	order   Order
	files   files         // of the order, if it is Boot
	untaken []string      // those of them that nobody has got to the end
	changed chan struct{} // closed when another order comes
	pushed  uint64
	refused string
	cut     bool          // the order is a boot whose stream ended without a last word
	cutAt   time.Duration // when it did
	goes    bool          // the order is a hold for the card to be another, which ends by itself
	stays   bool          // the computer did not let go in the time of the last one
}

// files are what a computer starts from.
type files struct{ kernel, initramfs *os.File }

func (f files) close() {
	if f.kernel != nil {
		f.kernel.Close()
	}
	if f.initramfs != nil {
		f.initramfs.Close()
	}
}

// push is a stream on its way.
type push struct {
	*bootstream.Reader
	files
	closed bool // the driver has set the boot mode back
}

func (p *push) close() {
	if p != nil {
		p.files.close()
	}
}

// lastWordIn is how long the end of a stream waits for a word more. The driver sets the boot mode back first, and then writes
// what it has left if that is no whole word.
const lastWordIn = time.Second

// lateWordIn is how long after a stream that ended without a last word one still is taken for that, and told.
const lateWordIn = time.Minute

// give is another order, with which the files of the one before are gone.
func (d *Device) give(name, arguments string) {
	d.files.close()
	d.files, d.untaken, d.cut = files{}, nil, false
	d.goes, d.stays = false, false
	d.order = Order{d.order.Number + 1, name, arguments}
	close(d.changed)
	d.changed = make(chan struct{})
	d.Log.Info("an order for the card's own computer", "order", name, "number", d.order.Number)
}

// letGoIn is how long the computer is held at most for the card to be another.
const letGoIn = 30 * time.Second

// LetGo has the computer be held, so that its machine lets go of the card. If it is held already, or is to start from files, it
// is left alone, and so is one that did not let go the last time: else it would be reset again and again for whoever asks.
func (d *Device) LetGo() {
	d.mu.Lock()
	defer d.mu.Unlock()
	select {
	case <-d.end:
		return
	default:
	}
	if d.waits() || d.stays {
		return
	}
	d.give(Hold, "")
	d.goes = true
	another, over := d.changed, d.Clock.Alarm(letGoIn)
	d.working.Go(func() {
		select {
		case <-over:
			d.keeps(another)
		case <-another:
		case <-d.end:
		}
	})
}

// keeps ends the hold that no other order has come after, as the computer has not let go in time.
func (d *Device) keeps(another <-chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if another != d.changed {
		return
	}
	d.Log.Warn("the card stays the one that it is, as its own computer has not let go of it in time")
	d.give(Reset, "")
	d.stays = true
}

// Goes tells if the computer is held for the card to be another.
func (d *Device) Goes() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.goes
}

// GoOn ends that hold.
func (d *Device) GoOn() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stays = false; d.goes {
		d.give(Reset, "")
	}
}

// resetComputer is what the driver asks for by the key.
func (d *Device) resetComputer() {
	d.push.close()
	d.push, d.pushed, d.refused = nil, 0, ""
	d.empty()
	d.Fifo, d.Spills, d.LogIndex, d.LogTaken, d.Said = nil, false, 0, false, nil
	d.started = d.Clock.Now()
	if d.Boot != bootStream {
		d.give(Reset, "")
		return
	}
	d.give(Hold, "")
	p := &push{}
	var err error
	if p.kernel, err = d.unnamed(); err == nil {
		p.initramfs, err = d.unnamed()
	}
	p.Reader = bootstream.NewReader(p.kernel, p.initramfs)
	d.push = p
	if err != nil {
		d.fail(err)
	}
}

// unnamed makes a file that is gone with this process, however that ends.
func (d *Device) unnamed() (*os.File, error) {
	f, err := os.CreateTemp(d.Dir, "pushed-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// pushedWord takes a word of the boot FIFO. While no stream is awaited nobody reads that, and it fills up. What comes behind a
// mistake is dropped, so that the driver gets to its end.
func (d *Device) pushedWord(w [8]byte) {
	p := d.push
	if p == nil {
		d.lateWord()
		if !d.Spills && len(d.Fifo) < bootWords {
			d.Fifo = append(d.Fifo, le.Uint64(w[:]))
		}
		return
	}
	d.pushed += uint64(len(w))
	if err := p.Write(w[:]); err != nil {
		d.fail(err)
	} else if p.closed {
		d.finish()
	}
}

// driverHasClosed is the end of a stream but for a last word, which comes at once or not at all.
func (d *Device) driverHasClosed() {
	d.Spills = false
	if d.push == nil {
		return
	}
	d.push.closed = true
	select {
	case d.closing <- struct{}{}:
	default:
	}
}

// settle ends a stream whose last word has not come. A machine that stands still gets more time.
func (d *Device) settle() (again bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.push == nil || !d.push.closed {
		return false
	}
	if d.stopped {
		return true
	}
	d.finish()
	d.cut, d.cutAt = d.order.Name == Boot, d.Clock.Now()
	return false
}

// lateWord warns of a word that may be the end of a stream which the computer was started from without it.
func (d *Device) lateWord() {
	if !d.cut {
		return
	}
	d.cut = false
	if d.Clock.Now()-d.cutAt > lateWordIn {
		return
	}
	const what = "the last word of the stream came too late, and is not in what the computer starts from"
	d.Log.Warn(what)
	d.say(warning, what)
}

// finish has the computer start, if the stream is whole.
func (d *Device) finish() {
	arguments, err := d.push.End()
	if err != nil {
		d.fail(err)
		return
	}
	f := d.push.files
	d.push = nil
	d.give(Boot, arguments)
	d.files, d.untaken = f, []string{Kernel, Initramfs}
	d.say(info, "the stream is whole")
}

// fail refuses a stream for an error.
func (d *Device) fail(err error) {
	why := err.Error()
	if _, is := errors.AsType[*fs.PathError](err); is {
		d.Log.Error("a stream cannot be kept", "error", err)
		why = "the computer that the card runs on cannot keep it"
	}
	d.refuse(why)
}

// refuse ends a stream that comes to nothing. The computer stays held. The driver's bfb-install shows the log from a line of INFO
// on, and ends at a line that has CRITICAL ERROR in it.
func (d *Device) refuse(why string) {
	if d.push != nil { // else a snapshot says it
		d.Spills = !d.push.closed
	}
	d.push.close()
	d.push, d.refused = nil, why
	d.Log.Warn("a stream is refused, and the card's own computer waits for the next, or for the driver to reset it", "why", why)
	lines := message(info, []byte("the stream is over"))
	d.put(append(lines, message(failure, []byte("CRITICAL ERROR: the stream is refused: "+why))...))
}

// abandon ends a stream that nothing more will come of, if there is one.
func (d *Device) abandon(why string) {
	switch {
	case d.push == nil:
	case d.push.closed:
		d.finish()
	default:
		d.refuse(why)
	}
}

// Last is the number of the last order, or that of no order before the first, and whether the computer is to be held by whoever
// has only begun to ask. Its files are of no use to them, as they do not know the order.
func (d *Device) Last() (number uint64, held bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.order.Number, d.waits()
}

// held tells whether the computer waits for a stream, or for a reset after one that was refused.
func (d *Device) held() bool { return d.order.Name == Hold }

// waits tells of a computer that is held, or has an order to start of which nobody has got the files.
func (d *Device) waits() bool { return d.held() || len(d.untaken) > 0 }

// Next waits for the last order to be another than that of a number, and gives it. To a number from before this start of the
// program it gives one without a name if there was no order since.
func (d *Device) Next(ctx context.Context, after uint64, wait time.Duration) (Order, bool) {
	over := d.Clock.Alarm(wait)
	for {
		d.mu.Lock()
		last, changed := d.order, d.changed
		d.mu.Unlock()
		if last.Number != after {
			return last, true
		}
		select {
		case <-changed:
		case <-over:
			return Order{}, false
		case <-ctx.Done():
			return Order{}, false
		}
	}
}

// The files of an order.
const (
	Kernel    = "kernel"
	Initramfs = "initramfs"
)

// File is one of these on its way to whoever asked. It ends early, with an error, if another order comes.
type File struct {
	from  *io.SectionReader
	taken func()
}

// Size is all of it, in bytes.
func (f *File) Size() int64 { return f.from.Size() }

// Read implements [io.Reader].
func (f *File) Read(p []byte) (int, error) {
	n, err := f.from.Read(p)
	if at, _ := f.from.Seek(0, io.SeekCurrent); at == f.Size() {
		f.taken()
	}
	return n, err
}

// File gives a file of the order Boot with a number, or false if that is not the last order.
func (d *Device) File(number uint64, name string) (*File, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f := d.files.kernel
	if name == Initramfs {
		f = d.files.initramfs
	}
	if f == nil || number != d.order.Number {
		return nil, false
	}
	is, err := f.Stat()
	if err != nil {
		d.Log.Error("a file of a stream cannot be read", "error", err)
		return nil, false
	}
	return &File{io.NewSectionReader(f, 0, is.Size()), func() { d.taken(number, name) }}, true
}

// taken is the end of a file that was asked for.
func (d *Device) taken(number uint64, name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if number == d.order.Number {
		d.untaken = slices.DeleteFunc(d.untaken, func(other string) bool { return other == name })
	}
}
