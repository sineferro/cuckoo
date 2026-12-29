// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/sineferro/cuckoo/internal/vfiouser"
)

// pipes is a listener whose clients come by Dial, and which a test has in a bubble of its own time.
type pipes struct {
	come  chan net.Conn
	close func()
	ended chan struct{}
}

func newPipes() *pipes {
	p := &pipes{come: make(chan net.Conn), ended: make(chan struct{})}
	p.close = sync.OnceFunc(func() { close(p.ended) })
	return p
}

func (p *pipes) Accept() (net.Conn, error) {
	select {
	case c := <-p.come:
		return c, nil
	case <-p.ended:
		return nil, net.ErrClosed
	}
}
func (p *pipes) Close() error { p.close(); return nil }
func (*pipes) Addr() net.Addr { return &net.UnixAddr{} }

func (p *pipes) dial() net.Conn {
	ours, theirs := net.Pipe()
	p.come <- theirs
	return ours
}

const look = "GET /v0/status HTTP/1.1\r\nHost: cuckoo\r\n\r\n"

// A client that hangs is cut off, whatever it hangs in, and until then the others are served.
func TestClientsThatHang(t *testing.T) {
	for _, c := range []struct {
		name, sends string
		most        time.Duration
		answer      string
	}{
		{"with nothing", "", headerIn, ""},
		{"in a header", "GET /v0/status HTTP/1.1\r\nHost:", headerIn, ""},
		{"in a body", "POST /v0/port/down HTTP/1.1\r\nHost: cuckoo\r\nContent-Length: 2\r\n\r\n{", bodyIn, `408 Request Timeout`},
		{"in a body, which has a word", "POST /v0/port/down HTTP/1.1\r\nHost: cuckoo\r\nContent-Length: 2\r\n\r\n{", bodyIn,
			`{"reason":"` + tooLate + `"}`},
		{"in a body that no call takes", "GET /v0/status HTTP/1.1\r\nHost: cuckoo\r\nContent-Length: 2\r\n\r\n", callIn, ""},
		{"in a body for no call", "POST /v0/card/dance HTTP/1.1\r\nHost: cuckoo\r\nContent-Length: 2\r\n\r\n", callIn, ""},
		{"after an answer", look, idleFor, `"name"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := newPipes()
				ended := make(chan error)
				card, nic := newCard(t, "connectx-7-ethernet")
				go func() { ended <- Serve(l, card, nic, same(nic), nil, quiet) }()
				start, hangs := time.Now(), l.dial()
				go io.WriteString(hangs, c.sends)
				other := l.dial()
				io.WriteString(other, look)
				if a, err := http.ReadResponse(bufio.NewReader(other), nil); err != nil || a.StatusCode != http.StatusOK {
					t.Error("another client:", err)
				}
				other.Close()
				if took := time.Since(start); took != 0 {
					t.Error("another client has waited", took)
				}
				got, _ := io.ReadAll(hangs)
				if took := time.Since(start); took > c.most+time.Second || !strings.Contains(string(got), c.answer) {
					t.Errorf("cut off after %s with %q", took, got)
				}
				if nic.Faults().Broken {
					t.Error("half a body was an act")
				}
				l.Close()
				if err := <-ended; !errors.Is(err, net.ErrClosed) {
					t.Error(err)
				}
				synctest.Wait()
			})
		})
	}
}

func TestAClientThatDoesNotRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newPipes()
		card, nic := newCard(t, "connectx-7-ethernet")
		ended := make(chan error)
		go func() { ended <- Serve(l, card, nic, same(nic), nil, quiet) }()
		client := l.dial()
		io.WriteString(client, look)
		time.Sleep(answerIn + time.Second)
		client.SetWriteDeadline(time.Now().Add(time.Second))
		if _, err := io.WriteString(client, look); !errors.Is(err, io.ErrClosedPipe) {
			t.Error("it is still served:", err)
		}
		l.Close()
		<-ended
		synctest.Wait()
	})
}

// One client too many waits until another has gone, and those that do nothing go.
func TestTooManyClients(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newPipes()
		card, nic := newCard(t, "connectx-7-ethernet")
		ended := make(chan error)
		go func() { ended <- Serve(l, card, nic, same(nic), nil, quiet) }()
		var idle []net.Conn
		for range maxClients {
			idle = append(idle, l.dial())
		}
		more := l.dial()
		answered := make(chan error, 1)
		go func() {
			io.WriteString(more, look)
			_, err := http.ReadResponse(bufio.NewReader(more), nil)
			answered <- err
		}()
		synctest.Wait()
		select {
		case <-answered:
			t.Error("there is no bound")
		default:
		}
		start := time.Now()
		if err := <-answered; err != nil || time.Since(start) != headerIn {
			t.Errorf("%v after %s", err, time.Since(start))
		}
		for _, c := range append(idle, more) {
			c.Close()
		}
		l.Close()
		<-ended
		synctest.Wait()
	})
}

func TestAHeaderThatIsTooLong(t *testing.T) {
	client := dialed(t)
	r, _ := http.NewRequest("GET", "http://cuckoo/v0/status", nil)
	r.Header.Set("Long", strings.Repeat("x", 2*maxHeader))
	a, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Error(a.Status)
	}
}

// Many clients at once do every act and look, over a real socket. The race detector finds what they share.
func TestManyClients(t *testing.T) {
	client := dialed(t)
	acts := calls(nil, nil, nil, nil)
	var all sync.WaitGroup
	for n := range 2 * maxClients {
		all.Go(func() {
			for i := range acts {
				c := acts[(n+i)%len(acts)]
				method, body := "POST", string(c.example)
				if c.path == "status" {
					method = "GET"
				}
				r, _ := http.NewRequestWithContext(t.Context(), method, "http://cuckoo/v0/"+c.path, strings.NewReader(body))
				a, err := client.Do(r)
				if err != nil {
					t.Error(err)
					return
				}
				io.Copy(io.Discard, a.Body)
				if a.Body.Close(); a.StatusCode >= 300 && c.path != "card/mode" { // which this card has not
					t.Errorf("%s: %s", c.path, a.Status)
				}
			}
		})
	}
	all.Wait()
}

// A machine works with its card, stands still for snapshots and starts anew, while acts come from beside it. Neither waits for
// the other for ever, what is saved can be loaded, and at the end the card is whole. The race detector finds what they share.
func TestAMachineBesideTheActs(t *testing.T) {
	const rounds, bar, command = 200, 0, 4
	card, nic := newCard(t, "connectx-7-ethernet")
	h, function := handler(card, nic, same(nic), nil, quiet), card.Functions()[0]
	var both sync.WaitGroup
	both.Go(func() {
		b := make([]byte, 4)
		for n := range rounds {
			function.Write(vfiouser.RegionConfig, command, []byte{6, 0})
			function.Read(vfiouser.RegionConfig, 0, b)
			function.Write(bar, 0x14, []byte{0, 0x70, 0, 0})
			function.Read(bar, 0, b)
			switch n % 4 {
			case 0:
				function.Reset()
			case 1:
				function.Quiesce()
				saved, err := function.Save()
				if err == nil {
					err = function.Load(saved)
				}
				if err != nil {
					t.Error(err)
				}
				function.Resume()
			case 2:
				function.Detach()
				function.Attach(&vfiouser.Host{})
			}
		}
	})
	both.Go(func() {
		for n := range rounds {
			for _, act := range [][2]string{{"card/fall-off"}, {"card/link", `{"width": 8}`}, {"card/power-cycle"},
				{"port/down"}, {"card/link", `{}`}, {"port/up"}, {"firmware/hang"}} {
				if status, answer := ask(h, "POST", act[0], act[1]); status != http.StatusNoContent {
					t.Errorf("round %d, %s: %d, %s", n, act[0], status, answer)
				}
			}
			for _, serial := range []string{"SIM0000009", "SIM0000001"} {
				status, answer := ask(h, "POST", "card/identity", `{"serialNumber": "`+serial+`"}`)
				if status != http.StatusNoContent && status != http.StatusConflict {
					t.Errorf("round %d, identity: %d, %s", n, status, answer)
				}
			}
			ask(h, "GET", "status", "")
		}
	})
	both.Wait()
	function.Detach()
	ask(h, "POST", "card/identity", `{"serialNumber": "SIM0000001"}`)
	function.Attach(&vfiouser.Host{})
	for _, act := range [][2]string{{"card/link", `{}`}, {"port/up"}, {"card/power-cycle"}} { // a machine may have loaded a fault
		ask(h, "POST", act[0], act[1])
	}
	if _, got := ask(h, "GET", "status", ""); len(differs(t, got)) > 0 {
		t.Error("the card is not as it was:", got)
	}
	id := make([]byte, 4)
	if function.Read(vfiouser.RegionConfig, 0, id); string(id) != "\xb3\x15\x21\x10" {
		t.Errorf("the bus sees % x", id)
	}
}

func dialed(t *testing.T) *http.Client {
	path := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	card, nic := newCard(t, "connectx-7-ethernet")
	go func() { defer close(ended); Serve(l, card, nic, same(nic), nil, quiet) }()
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", path)
	}}}
	t.Cleanup(func() { client.CloseIdleConnections(); l.Close(); <-ended })
	return client
}
