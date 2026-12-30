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
	"github.com/sineferro/libhootl/api/operator"
	"github.com/sineferro/libhootl/clock"
	"github.com/sineferro/libhootl/clock/duration"

	"github.com/sineferro/cuckoo/internal/rshim"
)

const maxWait = time.Minute // for an order

// The word of the refusal that only these calls have.
const otherOrder = "other-order"

const bytesType = "application/octet-stream"

// order is an answer.
type order struct {
	Number    uint64    `json:"number" doc:"The order's number, which only tells it from any other, of an earlier start too."`
	Held      bool      `json:"held,omitempty" doc:"The computer is to be held now. It is there without \"after\" alone."`
	Order     orderName `json:"order,omitempty" doc:"What is to happen to the computer. With \"after\" alone, if there was any."`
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
			refuses: []string{operator.BadBody, otherOrder, unsupported}, do: fileOf(d, name)}
	}
	return []call{
		{path: "computer/orders", group: "Computer", summary: "What is to happen to the card's own computer",
			text: "The server resets that computer, and starts it, by the card's function rshim. The computer is no part of " +
				"this program: whoever has its machine asks here, and does it. Without `after` the answer is the number of " +
				"the last order, at once, and that order is not to be carried out any more. But with `held` whoever asks is " +
				"to hold the computer now, as for `hold`: its stream has not come yet, was refused or is lost, or it was to " +
				"start and nobody has got both files to the end. That start is lost then to whoever asks anew, and the image " +
				"has to be pushed again. With `after` the answer is the last order as soon as that has another number, or 204 " +
				"if there was none within `wait`. A number from before this program was started again is another too, and " +
				"gets the present one at once, without an order if there was none since. Orders that came between are not " +
				"told, as the last says all. `hold`: the computer's system is gone, its power stays, and it waits. `boot`: it " +
				"starts once from the kernel, the initramfs and the arguments of this order, and its next reset is from its " +
				"disk. `reset`: it is reset, which also is told when the card has lost its power, or the server went back to a " +
				"snapshot from before a push, and the computer was held or had not got both files yet. A server that is " +
				"switched off and on ends no hold. The two also come, `hold` first, where `card/identity` asks for another " +
				"card and only the computer has this one. That hold ends by itself after 30 seconds. A card without " +
				"the function refuses with `unsupported`.",
			refuses: []string{operator.BadBody, unsupported}, do: nextOrder(d)},
		file(rshim.Kernel, "kernel"),
		file(rshim.Initramfs, "initramfs"),
	}
}

var errNoRshim = refused(unsupported, "the card has no function rshim")

// patient lets a call have more time than others.
func patient(ctx huma.Context, next func(huma.Context)) {
	_, w := humago.Unwrap(ctx)
	c := http.NewResponseController(w)
	_ = c.SetWriteDeadline(clock.Real().Now().Add(maxWait + answerIn))
	next(ctx)
}

func nextOrder(d *rshim.Device) doer {
	type query struct {
		After string            `query:"after" example:"3" doc:"The number of the order that you know. Without it nobody waits."`
		Wait  duration.Duration `query:"wait" example:"30s" doc:"How long to wait for another, up to 1m. Without it, 0s."`
	}
	type answer struct {
		Status int
		Body   order
	}
	return looks(func(a *operator.API, op huma.Operation) {
		op.Middlewares = append(op.Middlewares, patient)
		op.Responses = map[string]*huma.Response{"204": {Description: "No other order came in that time. There is no body."}}
		operator.Answers(func(ctx context.Context, in *query) (*answer, error) {
			if d == nil {
				return nil, errNoRshim
			}
			if in.After == "" {
				number, held := d.Last()
				return &answer{http.StatusOK, order{Number: number, Held: held}}, nil
			}
			after, err := strconv.ParseUint(in.After, 10, 64)
			if err != nil {
				return nil, refused(operator.BadBody, "after: expected the number of an order")
			}
			if in.Wait.Duration < 0 || in.Wait.Duration > maxWait {
				return nil, refused(operator.BadBody, "wait: expected a length of time from 0s to 1m, such as 30s")
			}
			o, is := d.Next(ctx, after, in.Wait.Duration)
			if !is {
				return &answer{Status: http.StatusNoContent}, nil
			}
			return &answer{http.StatusOK, order{Number: o.Number, Order: orderName(o.Name), Arguments: o.Arguments}}, nil
		})(a, op)
	})
}

func fileOf(d *rshim.Device, name string) doer {
	type query struct {
		Number string `query:"number" example:"3" doc:"The number of the order."`
	}
	return looks(func(a *operator.API, op huma.Operation) {
		op.Middlewares = append(op.Middlewares, patient)
		op.Responses = map[string]*huma.Response{"200": {Content: map[string]*huma.MediaType{
			bytesType: {Schema: &huma.Schema{Type: huma.TypeString, Format: "binary"}}}}}
		operator.Answers(func(_ context.Context, in *query) (*huma.StreamResponse, error) {
			if d == nil {
				return nil, errNoRshim
			}
			number, err := strconv.ParseUint(in.Number, 10, 64)
			if err != nil {
				return nil, refused(operator.BadBody, "number: expected the number of an order")
			}
			f, is := d.File(number, name)
			if !is {
				return nil, refused(otherOrder, "")
			}
			return &huma.StreamResponse{Body: func(ctx huma.Context) { send(ctx, f) }}, nil
		})(a, op)
	})
}

// send gives a file that may be long. A client is cut off that does not take a piece of it in the time that a call has.
func send(ctx huma.Context, f *rshim.File) {
	const piece = 1 << 20
	_, w := humago.Unwrap(ctx)
	ctx.SetHeader("Content-Type", bytesType)
	ctx.SetHeader("Content-Length", strconv.FormatInt(f.Size(), 10))
	ctx.SetStatus(http.StatusOK)
	for c := http.NewResponseController(w); ; {
		_ = c.SetWriteDeadline(clock.Real().Now().Add(answerIn))
		if _, err := io.CopyN(w, f, piece); err != nil {
			return
		}
	}
}
