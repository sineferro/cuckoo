// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/net/httpserver"
	"github.com/sineferro/libhootl/pcie/vfiouser"

	"github.com/sineferro/cuckoo/internal/rshim"
)

type nobody struct{}

func (nobody) Write([]byte) {}

// besides is a card with a function rshim, which a machine has.
type besides struct {
	*rshim.Device
	http.Handler
}

func newBeside(t *testing.T) besides {
	t.Helper()
	card, nic := newCard(t, "bluefield-3-dpu")
	d := rshim.New(rshim.Config{
		PCI: card.Common(), Card: card.Shown, Dir: t.TempDir(), Wire: cable{}, Console: nobody{}, Log: quiet,
		Clock: clock.Real(),
	})
	t.Cleanup(d.Close)
	card.Join(d)
	d.Attach(&vfiouser.Host{})
	return besides{d, Handler(card, nic, same(nic), d, quiet)}
}

// put writes a register of the function, as its driver does.
func (b besides) put(at, v uint64) { b.Write(0, at, binary.LittleEndian.AppendUint64(nil, v)) }

func (b besides) reset(mode uint64) {
	const control, boot, key = 0x500, 0x528, 0xca710001
	b.put(boot, mode)
	b.put(control, key)
}

// pushes gives the computer a kernel, an initramfs and arguments, and a word that is not whole.
func (b besides) pushes(kernel string) {
	b.reset(0)
	le := binary.LittleEndian
	var s []byte
	for _, i := range []struct {
		id, follow uint64
		data       string
	}{{59, 1<<62 | 1<<63, "quiet"}, {62, 1 << 63, kernel}, {63, 0, "initramfs"}} {
		padded := append([]byte(i.data), make([]byte, -len(i.data)&7)...)
		s = le.AppendUint64(s, 0x13026642|1<<32|2<<36|3<<52|i.id<<56)
		s = le.AppendUint64(s, uint64(len(i.data))|uint64(crc32.ChecksumIEEE(padded))<<32)
		s = append(le.AppendUint64(s, i.follow), padded...)
	}
	for ; len(s) > 0; s = s[8:] {
		b.Write(0, 0x2000, s[:8])
	}
	b.put(0x528, 1)
	b.put(0x2000, 0)
}

func TestOrders(t *testing.T) {
	b := newBeside(t)
	want := func(path string, status int, answer string) {
		t.Helper()
		if code, got := ask(b, "GET", path, ""); code != status || got != answer {
			t.Errorf("%s: %d %.200s", path, code, got)
		}
	}
	want("computer/orders", 200, `{"number":0}`)
	want("computer/orders?after=0", 204, "")
	want("computer/orders?after=4&wait=1m", 200, `{"number":0}`)
	b.reset(1)
	want("computer/orders", 200, `{"number":1}`)
	want("computer/orders?after=0&wait=30s", 200, `{"number":1,"order":"reset"}`)
	want("computer/orders?after=1", 204, "")
	b.reset(0)
	want("computer/orders", 200, `{"number":2,"held":true}`)
	want("computer/orders?after=1", 200, `{"number":2,"order":"hold"}`)
	want("computer/boot/kernel?number=2", 409, `{"reason":"other-order"}`)
	kernel := strings.Repeat("a kernel", 1<<18) + "."
	b.pushes(kernel)
	want("computer/orders", 200, `{"number":4,"held":true}`) // until the files have gone
	want("computer/orders?after=1", 200, `{"number":4,"order":"boot","arguments":"quiet"}`)
	want("computer/boot/kernel?number=4", 200, kernel)
	want("computer/boot/initramfs?number=4", 200, "initramfs")
	want("computer/boot/kernel?number=3", 409, `{"reason":"other-order"}`)
	b.PowerCycle()
	want("computer/orders", 200, `{"number":4}`) // as the computer has got both files
	b.reset(1)
	want("computer/boot/kernel?number=4", 409, `{"reason":"other-order"}`)

	const after, wait = `{"reason":"bad-body","detail":"after: expected the number of an order"}`,
		`{"reason":"bad-body","detail":"wait: expected a length of time from 0s to 1m, such as 30s"}`
	want("computer/orders?after=x", 400, after)
	want("computer/orders?after=-1", 400, after)
	want("computer/orders?after=5&wait=61s", 400, wait)
	want("computer/orders?after=5&wait=-1s", 400, wait)
	want("computer/orders?after=5&wait=30", 400,
		`{"reason":"bad-body","detail":"wait: expected string to be a length of time, such as 30s"}`)
	want("computer/boot/kernel", 400, `{"reason":"bad-body","detail":"number: expected the number of an order"}`)
}

func TestStatusOfTheRshim(t *testing.T) {
	b := newBeside(t)
	want := func(when, is string) {
		t.Helper()
		var s struct {
			Computer struct{ Rshim json.RawMessage }
		}
		_, text := ask(b, "GET", "status", "")
		if err := json.Unmarshal([]byte(text), &s); err != nil || string(s.Computer.Rshim) != is {
			t.Errorf("%s: %s %v", when, s.Computer.Rshim, err)
		}
	}
	want("new", `{"attached":true,"pushing":false,"pushedBytes":0}`)
	b.reset(0)
	b.put(0x2000, 0)
	want("in a push", `{"attached":true,"pushing":true,"pushedBytes":8}`)
	b.put(0x2000, 0)
	b.put(0x2000, 0)
	b.Detach()
	want("refused", `{"attached":false,"pushing":false,"pushedBytes":24,`+
		`"refused":"there is no head of an image where one is due"}`)
}

// The acts on the card are on this function too, and it is a machine's as the others are.
func TestActsOnTheCardReachTheRshim(t *testing.T) {
	b := newBeside(t)
	id := func() uint32 {
		p := make([]byte, 4)
		b.Read(vfiouser.RegionConfig, 0, p)
		return binary.LittleEndian.Uint32(p)
	}
	ask(b, "POST", "card/fall-off", "")
	if id() != 1<<32-1 {
		t.Error("it is on the bus")
	}
	ask(b, "POST", "card/link", `{"width": 4}`)
	ask(b, "POST", "card/power-cycle", "")
	link := make([]byte, 2)
	b.Read(vfiouser.RegionConfig, 0x72, link)
	if id() != 0xc2d415b3 || binary.LittleEndian.Uint16(link)>>4&0x3f != 4 {
		t.Errorf("%#x, % x", id(), link)
	}
	if status, _ := ask(b, "POST", "card/identity", `{"serialNumber": "SIM0000009"}`); status != http.StatusConflict {
		t.Error("the card became another one:", status)
	}
}

// served has the API at pipes, in a bubble of time.
func served(t *testing.T, does func(b besides, dial func() net.Conn)) {
	synctest.Test(t, func(t *testing.T) {
		b, l := newBeside(t), newPipes()
		ended := make(chan error)
		go func() { ended <- httpserver.Serve(context.Background(), l, httpserver.Config{Handler: b}) }()
		does(b, l.dial)
		l.Close()
		<-ended
		b.Detach()
		synctest.Wait()
	})
}

// An order that comes late in a long wait is told, though other calls have less time than that.
func TestALongWait(t *testing.T) {
	served(t, func(function besides, dial func() net.Conn) {
		c := dial()
		in := bufio.NewReader(c)
		for n, path := range []string{"after=0&wait=1m", "after=1&wait=1m"} {
			start := time.Now()
			io.WriteString(c, "GET /v0/computer/orders?"+path+" HTTP/1.1\r\nHost: cuckoo\r\n\r\n")
			if n == 0 {
				time.Sleep(50 * time.Second)
				function.reset(1)
			}
			a, err := http.ReadResponse(in, nil)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(a.Body)
			body := strings.TrimSpace(string(b))
			took := time.Since(start)
			if n == 0 && (body != `{"number":1,"order":"reset"}` || took != 50*time.Second) ||
				n == 1 && (a.StatusCode != http.StatusNoContent || took != time.Minute) {
				t.Errorf("%s: %s %s after %s", path, a.Status, body, took)
			}
		}
		c.Close()
	})
}

// A client that takes a long file slowly gets it all, and one that takes nothing is cut off.
func TestALongFile(t *testing.T) {
	served(t, func(b besides, dial func() net.Conn) {
		const size = 8 << 20
		b.pushes(strings.Repeat("a kernel", size/8))
		number, _ := b.Last()
		ask := func() (net.Conn, *http.Response) {
			c := dial()
			fmt.Fprintf(c, "GET /v0/computer/boot/kernel?number=%d HTTP/1.1\r\nHost: cuckoo\r\n\r\n", number)
			a, err := http.ReadResponse(bufio.NewReader(c), nil)
			if err != nil {
				t.Fatal(err)
			}
			return c, a
		}
		c, a := ask()
		n := int64(0)
		for err := error(nil); err == nil; {
			var more int64
			more, err = io.CopyN(io.Discard, a.Body, 1<<20)
			n += more
			time.Sleep(answerIn * 9 / 10)
		}
		if n != size || a.ContentLength != size {
			t.Errorf("%d of %d bytes came", n, a.ContentLength)
		}
		c.Close()

		c, a = ask()
		time.Sleep(answerIn + time.Second)
		if n, err := io.Copy(io.Discard, a.Body); err == nil {
			t.Errorf("%d bytes came", n)
		}
		c.Close()
	})
}

// A file on its way is cut by whatever order comes next, so that whoever takes it hears of that at once.
func TestAFileOfAnOlderOrder(t *testing.T) {
	const size = 2 << 20
	kernel := strings.Repeat("a kernel", size/8)
	for name, c := range map[string]struct {
		does  func(b besides)
		order string
	}{
		"hold":            {func(b besides) { b.reset(0) }, rshim.Hold},
		"reset":           {func(b besides) { b.reset(1) }, rshim.Reset},
		"boot":            {func(b besides) { b.pushes("another") }, rshim.Boot},
		"a loss of power": {func(b besides) { b.PowerCycle() }, rshim.Reset},
		"a snapshot": {func(b besides) {
			s, err := b.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			if err := b.Restore(s); err != nil {
				t.Fatal(err)
			}
		}, rshim.Hold},
	} {
		served(t, func(b besides, dial func() net.Conn) {
			b.pushes(kernel)
			number, _ := b.Last()
			conn := dial()
			fmt.Fprintf(conn, "GET /v0/computer/boot/kernel?number=%d HTTP/1.1\r\nHost: cuckoo\r\n\r\n", number)
			a, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			io.CopyN(io.Discard, a.Body, 1<<20)
			c.does(b)
			start := time.Now()
			more, err := io.Copy(io.Discard, a.Body)
			if err == nil || more > 64<<10 || time.Since(start) != 0 {
				t.Errorf("%s: %d bytes more, after %s: %v", name, more, time.Since(start), err)
			}
			if o, is := b.Next(context.Background(), number, 0); !is || o.Name != c.order {
				t.Errorf("%s: %+v", name, o)
			}
			conn.Close()
		})
	}
}
