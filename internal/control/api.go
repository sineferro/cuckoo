// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/danielgtaylor/huma/v2/validation"
)

// This is what a small API needs of what flightpath's package operator does around huma: one form of refusal, bodies that are
// closed and answers that are open, and a document that says all of it. A mend of either is looked at for the other.

const (
	below    = "/v0/"
	jsonType = "application/json"
)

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

// doer adds a call to the API. An act tells what it has done, with the body that it had.
type doer func(a huma.API, op huma.Operation, done func(body any))

type reply[O any] struct{ Body O }

// gives is a call that only looks.
func gives[O any](look func() O) doer {
	return func(a huma.API, op huma.Operation, _ func(any)) {
		op.Method = http.MethodGet
		huma.Register(a, op, func(context.Context, *struct{}) (*reply[O], error) { return &reply[O]{look()}, nil })
	}
}

// takes is an act with a body. Its error is of what the card cannot do, unless it is a refusal of another kind.
func takes[B any](act func(B) error) doer {
	return func(a huma.API, op huma.Operation, done func(any)) {
		op.Method = http.MethodPost
		huma.Register(a, op, func(_ context.Context, in *struct{ Body B }) (*struct{}, error) {
			err := act(in.Body)
			if _, is := errors.AsType[refusal](err); err != nil && !is {
				err = refused(unsupported, err.Error())
			} else if err == nil {
				done(in.Body)
			}
			return nil, err
		})
	}
}

type emptyBody struct{}

// does is an act that needs no body. One without members may be there, as in all calls.
func does(act func()) doer {
	return takes(func(*emptyBody) error { act(); return nil })
}

// The words of the refusals.
const (
	badBody     = "bad-body"
	unsupported = "unsupported"
	attached    = "attached"
	flashFailed = "flash-failed"
	tooLarge    = "too-large"
	tooLate     = "too-late"
	noRoute     = "no-route"
	noMethod    = "no-method"
)

var refusals = map[string]struct {
	status int
	text   string
}{
	badBody: {http.StatusBadRequest, "The body is not as this document has it: a member is missing, unknown, of another type, " +
		"or has a value that is out of its range."},
	unsupported: {http.StatusUnprocessableEntity, "The body is as this document has it, but this card cannot do it."},
	attached:    {http.StatusConflict, "A machine has the device, and what is asked is not done to one that is in use."},
	flashFailed: {http.StatusInsufficientStorage, "The flash does not take the write, and has what it had."},
	tooLate: {http.StatusRequestTimeout,
		"The body did not come within " + strconv.Itoa(int(bodyIn/time.Second)) + " seconds."},
	badQuery: {http.StatusBadRequest, "The query is not as this document has it."},
	otherOrder: {http.StatusConflict,
		"The last order has another number, or it is one that has no files."},
	tooLarge: {http.StatusRequestEntityTooLarge, "The body has more than " + strconv.Itoa(maxBody) + " bytes."},
	noRoute:  {http.StatusNotFound, "The API has no such path."},
	noMethod: {http.StatusMethodNotAllowed, "The path does not take this method. The header `Allow` has those that it does."},
}

// refusal is a call that came to nothing.
type refusal struct {
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

// What the document says of them.
const (
	aboutReason = "Why it came to nothing, a fixed word."
	aboutDetail = "What is wrong, for a person to read. It is not always there, and its text may change: a program goes by " +
		"`reason`."
)

func (r refusal) Error() string           { return "control: " + r.Reason }
func (r refusal) GetStatus() int          { return refusals[r.Reason].status }
func (refusal) ContentType(string) string { return jsonType }

func refused(word, detail string) huma.StatusError { return refusal{word, detail} }

// These are huma's for the whole process, which has no other API.
func init() {
	huma.ValidateStrictCasing = true
	huma.NewError = func(status int, _ string, errs ...error) huma.StatusError {
		switch status {
		case http.StatusRequestEntityTooLarge:
			return refused(tooLarge, "")
		case http.StatusRequestTimeout:
			return refused(tooLate, "")
		}
		return refused(badBody, inWords(errs))
	}
}

// inWords says what is wrong with a body, and never what a client has sent. Huma's messages of an expectation have a value only
// behind a colon, and the names in its places are the document's but for that of a member that is not known.
func inWords(errs []error) string {
	const other = "the body is missing, is no JSON, has a member twice, or has a number that is too large"
	var all []string
	for _, err := range errs {
		e, is := errors.AsType[*huma.ErrorDetail](err)
		switch {
		case is && e.Message == validation.MsgUnexpectedProperty:
			all = append(all, "there is a member that this call does not have")
		case is && strings.HasPrefix(e.Message, "expected "):
			says, _, _ := strings.Cut(e.Message, ": ")
			if member, is := strings.CutPrefix(e.Location, "body."); is {
				says = member + ": " + says
			}
			all = append(all, says)
		default:
			all = append(all, other)
		}
	}
	if len(all) == 0 {
		return other
	}
	slices.Sort(all)
	return strings.Join(slices.Compact(all), "; ")
}

// newAPI makes the handler of the calls, and their document. It tells done of each act that was done.
func newAPI(info huma.Info, groups []*huma.Tag, calls []call, done func(path string, body any)) (http.Handler, *huma.OpenAPI) {
	mux := http.NewServeMux()
	a := humago.New(mux, huma.Config{
		OpenAPI: &huma.OpenAPI{OpenAPI: "3.1.0", Info: &info, Tags: groups,
			Components: &huma.Components{Schemas: huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)}},
		Formats:       map[string]huma.Format{jsonType: huma.DefaultJSONFormat, "json": huma.DefaultJSONFormat},
		DefaultFormat: jsonType,
	})
	document := a.OpenAPI()
	plain := sync.OnceValue(func() (as map[string]any) { // else the document would have huma's own types in it
		b, err := json.Marshal(document)
		if err == nil {
			err = json.Unmarshal(b, &as)
		}
		if err != nil {
			panic(err)
		}
		return as
	})
	calls = append(calls, call{path: "openapi.json", group: groups[0].Name, summary: "This document",
		text: "Gives the OpenAPI document of the API as this program has it.",
		do:   gives(plain)})
	for _, c := range calls {
		path := below + c.path
		c.do(a, huma.Operation{
			OperationID: strings.TrimSuffix(strings.ReplaceAll(c.path, "/", "-"), ".json"), Path: path,
			Summary: c.summary, Description: c.text, Tags: []string{c.group}, MaxBodyBytes: maxBody, BodyReadTimeout: bodyIn,
		}, func(body any) { done(c.path, body) })
		item := document.Paths[path]
		op, allow := item.Post, http.MethodPost
		if item.Get != nil {
			op, allow = item.Get, "GET, HEAD"
		}
		describe(op, c, document.Components.Schemas)
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { // all that a pattern with a method does not take
			w.Header().Set("Allow", allow)
			refuse(w, noMethod)
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { refuse(w, noRoute) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("Content-Type") // a body is read as JSON, whatever curl -d says of it
		mux.ServeHTTP(w, r)
	}), document
}

func refuse(w http.ResponseWriter, word string) {
	w.Header().Set("Content-Type", jsonType)
	w.WriteHeader(refusals[word].status)
	huma.DefaultJSONFormat.Marshal(w, refusal{Reason: word}) //nolint:errcheck // the client may have gone
}

// describe adds to a call that huma has what its answers are.
func describe(op *huma.Operation, c call, all huma.Registry) {
	delete(op.Responses, "default")
	if done := op.Responses["200"]; done != nil {
		done.Description = "It is so."
		if is := done.Content[jsonType]; is != nil {
			open(is.Schema, all)
		}
		describeRefusals(op, c.refuses)
		return
	}
	op.Responses["204"].Description = "It is done. There is no body."
	op.RequestBody.Content[jsonType].Example = example(c.example)
	op.Extensions = map[string]any{"x-max-body-bytes": maxBody}
	describeRefusals(op, append([]string{badBody, tooLarge, tooLate}, c.refuses...))
}

func describeRefusals(op *huma.Operation, words []string) {
	by := map[int][]string{}
	for _, word := range words {
		by[refusals[word].status] = append(by[refusals[word].status], word)
	}
	for status, words := range by {
		slices.Sort(words)
		text := http.StatusText(status) + ", with one of these reasons:\n"
		only := &huma.Schema{Type: huma.TypeString, Description: aboutReason}
		for _, word := range words {
			text += "\n- `" + word + "`: " + refusals[word].text
			only.Enum = append(only.Enum, word)
		}
		op.Responses[strconv.Itoa(status)] = &huma.Response{Description: text, Content: map[string]*huma.MediaType{
			jsonType: {Schema: &huma.Schema{Type: huma.TypeObject, Required: []string{"reason"},
				Properties: map[string]*huma.Schema{"reason": only,
					"detail": {Type: huma.TypeString, Description: aboutDetail}}}}}}
	}
}

type example string

func (e example) MarshalJSON() ([]byte, error) { return []byte(cmp.Or(string(e), "{}")), nil }

// open lets an answer have members that a reader does not know yet.
func open(s *huma.Schema, all huma.Registry) {
	if s.Ref != "" {
		s = all.SchemaFromRef(s.Ref)
	}
	s.AdditionalProperties = nil
	for _, p := range s.Properties {
		open(p, all)
	}
}
