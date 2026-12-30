// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/sineferro/libhootl/api/operator"
)

const below = "/v0/"

// call is one call of the API: what does it, and what the document says of it. Texts are Markdown.
type call struct {
	path    string // below v0
	group   string
	summary string
	text    string
	example string   // of the body of an act that has one
	refuses []string // the words of the refusals that are not of any body
	do      doer
}

// doer is what a call does, by its method. An act tells what it has done, with the body that it had.
type doer struct {
	method string
	do     func(done func(body any)) operator.Doer
}

// gives is a call that only looks.
func gives[O any](look func() O) doer {
	return looks(operator.Gives(func(context.Context, *struct{}) (O, error) { return look(), nil }))
}

func looks(do operator.Doer) doer {
	return doer{http.MethodGet, func(func(any)) operator.Doer { return do }}
}

// takes is an act with a body. Its error is of what the card cannot do, unless it is a refusal of another kind.
func takes[B any](act func(B) error) doer {
	return doer{http.MethodPost, func(done func(any)) operator.Doer {
		return operator.Does(func(_ context.Context, in *operator.Body[B]) error {
			err := act(in.Body)
			if _, is := errors.AsType[operator.Refusal](err); err != nil && !is {
				return refused(unsupported, err.Error())
			} else if err == nil {
				done(in.Body)
			}
			return err
		})
	}}
}

type emptyBody struct{}

// does is an act that needs no body. One without members may be there, as in all calls.
func does(act func()) doer {
	return takes(func(*emptyBody) error { act(); return nil })
}

// The words of the refusals that are not those of package operator.
const (
	unsupported = "unsupported"
	attached    = "attached"
	flashFailed = "flash-failed"
)

var refusals = map[string]struct {
	status int
	text   string
}{
	operator.BadBody: {http.StatusBadRequest, "The body or the query is not as this document has it: a member is missing, " +
		"unknown, of another type, or has a value that is out of its range."},
	unsupported: {http.StatusUnprocessableEntity, "The body is as this document has it, but this card cannot do it."},
	attached:    {http.StatusConflict, "A machine has the device, and what is asked is not done to one that is in use."},
	flashFailed: {http.StatusInsufficientStorage, "The flash does not take the write, and has what it had."},
	otherOrder: {http.StatusConflict,
		"The last order has another number, or it is one that has no files."},
}

func refused(word, detail string) error {
	return operator.Refusal{Status: refusals[word].status, Reason: word, Detail: detail}
}

// newAPI makes the API of the calls. It tells done of each act that was done.
func newAPI(info huma.Info, groups []*huma.Tag, calls []call, done func(path string, body any)) *operator.API {
	all := []operator.Call{{Method: http.MethodGet, Path: below + "openapi.json", ID: "openapi", Group: groups[0].Name,
		Summary: "This document", Text: "Gives the OpenAPI document of the API as this program has it.",
		Do: operator.Reference()}}
	for _, c := range calls {
		is := operator.Call{Method: c.do.method, Path: below + c.path, ID: strings.ReplaceAll(c.path, "/", "-"),
			Group: c.group, Summary: c.summary, Text: c.text, Do: c.do.do(func(body any) { done(c.path, body) })}
		if is.Method == http.MethodPost {
			is.Size, is.Example = maxBody, cmp.Or(c.example, "{}")
			is.Refuses = reasons(operator.BadBody)
		}
		is.Refuses = append(is.Refuses, reasons(c.refuses...)...)
		all = append(all, is)
	}
	return operator.New(operator.Config{Info: info, Groups: groups, Calls: all,
		Refuse: func(err error) huma.StatusError { return refused(unsupported, err.Error()).(operator.Refusal) },
		Write: func(w io.Writer, v any) error {
			to := json.NewEncoder(w)
			to.SetEscapeHTML(false)
			return to.Encode(v)
		}})
}

func reasons(words ...string) (all []operator.Reason) {
	for _, word := range words {
		all = append(all, operator.Reason{Status: refusals[word].status, Word: word, Text: refusals[word].text})
	}
	return all
}
