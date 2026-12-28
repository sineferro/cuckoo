// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/sineferro/cuckoo/internal/clock"
	"github.com/sineferro/cuckoo/internal/rshim"
)

const maxWait = time.Minute // for an order

// The words of the refusals that only these calls have.
const (
	badQuery   = "bad-query"
	otherOrder = "other-order"
)

const bytesType = "application/octet-stream"

// order is an answer.
type order struct {
	Number    uint64    `json:"number" doc:"The order's number. The first since the program started is 1, and 0 is before it."`
	Order     orderName `json:"order,omitempty" doc:"What is to happen to the computer. It is there with \"after\" alone."`
	Arguments string    `json:"arguments,omitempty" doc:"The arguments of the kernel, with boot, if there are any."`
}

type orderName string

// Schema implements [huma.SchemaProvider].
func (orderName) Schema(huma.Registry) *huma.Schema {
	return oneOf([]string{rshim.Hold, rshim.Boot, rshim.Reset})
}

// orderCalls are for the program that has the machine of the card's own computer. The function is nil for a card without.
func orderCalls(d *rshim.Device) []call {
	file := func(name, what string) call {
		return call{path: "computer/boot/" + name, group: "Computer", summary: "The " + what + " to start from",
			text: "Gives the " + what + " of the order `boot` whose number is in the query. Once another order has come it is " +
				"refused with `other-order`, and an answer that is under way then ends before its `Content-Length`.",
			refuses: []string{badQuery, otherOrder, unsupported}, do: fileOf(d, name)}
	}
	return []call{
		{path: "computer/orders", group: "Computer", summary: "What is to happen to the card's own computer",
			text: "The server resets that computer, and starts it, by the card's function rshim. The computer is no part of " +
				"this program: whoever has its machine asks here, and does it. Without `after` the answer is the number of the " +
				"last order, at once, and that order is not to be carried out any more. With `after` it is the last order as " +
				"soon as that has another number, or 204 if there was none within `wait`. Orders that came between are not " +
				"told, as the last says all. `hold`: the computer's system is gone, its power stays, and it waits. `boot`: it " +
				"starts once from the kernel, the initramfs and the arguments of this order, and its next reset is from its " +
				"disk. `reset`: it is reset. A card without the function refuses with `unsupported`.",
			refuses: []string{badQuery, unsupported}, do: nextOrder(d)},
		file(rshim.Kernel, "kernel"),
		file(rshim.Initramfs, "initramfs"),
	}
}

var errNoRshim = refused(unsupported, "the card has no function rshim")

// patient lets a call have more time than others.
func patient(ctx huma.Context, next func(huma.Context)) {
	_, w := humago.Unwrap(ctx)
	c := http.NewResponseController(w)
	_ = c.SetReadDeadline(time.Time{}) // which else ends the call, as the server reads on to hear of a client that goes
	_ = c.SetWriteDeadline(clock.In(maxWait + answerIn))
	next(ctx)
}

func nextOrder(d *rshim.Device) doer {
	type query struct {
		After string `query:"after" example:"3" doc:"The number of the order that the asker knows. Without it nobody waits."`
		Wait  string `query:"wait" example:"30s" doc:"How long to wait for another, up to 1m. Without it, 0s."`
	}
	type answer struct {
		Status int
		Body   order
	}
	return func(a huma.API, op huma.Operation, _ func(any)) {
		op.Method, op.Middlewares = http.MethodGet, huma.Middlewares{patient}
		op.Responses = map[string]*huma.Response{"204": {Description: "No other order came in that time. There is no body."}}
		huma.Register(a, op, func(ctx context.Context, in *query) (*answer, error) {
			if d == nil {
				return nil, errNoRshim
			}
			if in.After == "" {
				return &answer{http.StatusOK, order{Number: d.Last()}}, nil
			}
			after, err := strconv.ParseUint(in.After, 10, 64)
			if err != nil {
				return nil, refused(badQuery, "after: expected the number of an order")
			}
			var wait time.Duration
			if in.Wait != "" {
				if wait, err = time.ParseDuration(in.Wait); err != nil || wait < 0 || wait > maxWait {
					return nil, refused(badQuery, "wait: expected a length of time from 0s to 1m, such as 30s")
				}
			}
			o, is := d.Next(ctx, after, wait)
			if !is {
				return &answer{Status: http.StatusNoContent}, nil
			}
			return &answer{http.StatusOK, order{o.Number, orderName(o.Name), o.Arguments}}, nil
		})
	}
}

func fileOf(d *rshim.Device, name string) doer {
	type query struct {
		Number string `query:"number" example:"3" doc:"The number of the order."`
	}
	return func(a huma.API, op huma.Operation, _ func(any)) {
		op.Method, op.Middlewares = http.MethodGet, huma.Middlewares{patient}
		op.Responses = map[string]*huma.Response{"200": {Content: map[string]*huma.MediaType{
			bytesType: {Schema: &huma.Schema{Type: huma.TypeString, Format: "binary"}}}}}
		huma.Register(a, op, func(_ context.Context, in *query) (*huma.StreamResponse, error) {
			if d == nil {
				return nil, errNoRshim
			}
			number, err := strconv.ParseUint(in.Number, 10, 64)
			if err != nil {
				return nil, refused(badQuery, "number: expected the number of an order")
			}
			f, is := d.File(number, name)
			if !is {
				return nil, refused(otherOrder, "")
			}
			return &huma.StreamResponse{Body: func(ctx huma.Context) { send(ctx, f) }}, nil
		})
	}
}

// send gives a file that may be long. A client is cut off that does not take a piece of it in the time that a call has.
func send(ctx huma.Context, f *io.SectionReader) {
	const piece = 1 << 20
	_, w := humago.Unwrap(ctx)
	ctx.SetHeader("Content-Type", bytesType)
	ctx.SetHeader("Content-Length", strconv.FormatInt(f.Size(), 10))
	ctx.SetStatus(http.StatusOK)
	for c := http.NewResponseController(w); ; {
		_ = c.SetWriteDeadline(clock.In(answerIn))
		if _, err := io.CopyN(w, f, piece); err != nil {
			return
		}
	}
}
