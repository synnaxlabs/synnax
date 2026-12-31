// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5

import (
	"bytes"
	"encoding/json/jsontext"
	"io"
	"slices"
	"strconv"
	"strings"
	"uuid"

	v4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icd "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/x/errors"
	http "github.com/synnaxlabs/x/http/versions/v0"
	xjson "github.com/synnaxlabs/x/json"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// contentType is the header that v0.62.1 set for a read body, and that a JSON message
// sets.
const contentType = "Content-Type"

// literalBraces percent-encodes each brace of a path from before ICDs, which held no
// path parameters, so no name in braces reads as one. The Driver sends a brace
// percent-encoded either way, so the request keeps its bytes.
var literalBraces = strings.NewReplacer("{", "%7B", "}", "%7D")

// stagedRequest is the request of an endpoint from before ICDs.
type stagedRequest struct {
	method      http.Method
	path        string
	headers     []http.Header
	queryParams []http.QueryParam
	body        string
}

// requestName returns the name of the message of r: its method and path.
func (r *stagedRequest) requestName() string {
	return strings.TrimSpace(string(r.method) + " " + r.path)
}

// repair returns a validation error at path when r uses TRACE or CONNECT, which v5
// removed and the Driver sent as themselves. It makes any other method that is not
// valid GET, as the Driver sent it, repairs r as repairRequest does, and
// percent-encodes each brace of the path, as literalBraces does. It then drops
// each header with no value, each later header with the name of an earlier one, and
// each later query parameter with the name of an earlier one, as v0.62.1 sent the
// first. A header named Content-Type drops too, in any letter case when anyCase is
// true. note receives each change at path.
func (r *stagedRequest) repair(
	anyCase bool,
	path string,
	note func(path, change string),
) error {
	v := validate.New()
	removed := removedMethod(v4.Method(r.method))
	if v.Ternaryf("method", removed, "invalid method: %v", r.method) {
		return validate.PathedError(v.Error(), path)
	}
	if !r.method.IsValid() {
		note(path+".method", "method "+strconv.Quote(string(r.method))+" became GET, "+
			"which the Driver sent for it")
		r.method = http.MethodGet
	}
	repairRequest(&r.path, &r.headers, &r.queryParams)
	if literal := literalBraces.Replace(r.path); literal != r.path {
		note(path+".path", "each brace was percent-encoded, because a name in braces "+
			"is a path parameter")
		r.path = literal
	}
	seen := make(set.Set[string], len(r.headers))
	r.headers = slices.DeleteFunc(r.headers, func(h http.Header) bool {
		switch {
		case h.Value == "":
			return true
		case h.Name == contentType || anyCase && strings.EqualFold(h.Name, contentType):
			note(path+".headers", "header "+h.Name+" was dropped, because the "+
				"message sets the content type")
			return true
		case seen.Contains(h.Name):
			note(path+".headers", "a second header "+h.Name+" was dropped, because "+
				"the endpoint sent the first")
			return true
		}
		seen.Add(h.Name)
		return false
	})
	seen = make(set.Set[string], len(r.queryParams))
	r.queryParams = slices.DeleteFunc(r.queryParams, func(q http.QueryParam) bool {
		if seen.Contains(q.Parameter) {
			note(path+".query_params", "a second query parameter "+q.Parameter+
				" was dropped, because the endpoint sent the first")
			return true
		}
		seen.Add(q.Parameter)
		return false
	})
	return nil
}

// parameters returns an open parameter of the HTTP request for each header and query
// parameter of r, and a value binding of each, which holds its value.
func (r *stagedRequest) parameters() ([]icd.HTTPParameter, []icd.WriteBinding) {
	params := make([]icd.HTTPParameter, 0, len(r.headers)+len(r.queryParams))
	bindings := make([]icd.WriteBinding, 0, cap(params))
	add := func(name, value string, location icd.HTTPParameterLocation) {
		key := uuid.New()
		params = append(params, icd.HTTPParameter{
			Key:      key,
			Name:     name,
			Location: location,
		})
		bindings = append(bindings, icd.WriteBinding{Variant: icd.ValueWriteBinding{
			Field: key,
			Value: icd.WriteValue{Variant: icd.StringWriteValue{Value: value}},
		}})
	}
	for _, h := range r.headers {
		add(h.Name, h.Value, icd.HTTPParameterLocationHeader)
	}
	for _, q := range r.queryParams {
		add(q.Parameter, q.Value, icd.HTTPParameterLocationQuery)
	}
	return params, bindings
}

// prepareRead drops the body of r, the staged request of the read endpoint at path,
// when its method takes none, then repairs r. A read that sends a body drops each
// Content-Type header in any letter case, and any other read drops the one of that
// exact spelling, as v0.62.1 did. note receives each change at path. It returns the
// error of repair.
func (r *stagedRequest) prepareRead(path string, note func(path, change string)) error {
	if r.body != "" && !sendsBody(r.method) {
		note(path+".body", "was dropped, because a "+string(r.method)+
			" request sends no body")
		r.body = ""
	}
	return r.repair(r.body != "", path, note)
}

// liftRequest returns the message named name that sends r, the prepared request of the
// read endpoint at path, with reply as its reply, and the write of that message. The
// message holds the method and the path, and an open parameter for each header and
// query parameter, whose value the write binds. The body becomes the payload, as
// liftBody makes it. A text body also gets a Content-Type header parameter whose
// default is application/json, the type that v0.62.1 sent. The request is idempotent,
// as v0.62.1 sent it again at each poll, so a redirect keeps its method and body. texts
// holds the path of the first endpoint that sends each text body, and note receives the
// path of a later one.
func liftRequest(
	r stagedRequest,
	reply icd.MessageKey,
	name string,
	path string,
	texts map[string]string,
	note func(path, change string),
) (icd.Message, icd.WriteMessage) {
	p, text := liftBody(r.body)
	params, bindings := r.parameters()
	if text {
		params = append(params, icd.HTTPParameter{
			Key:      uuid.New(),
			Name:     contentType,
			Location: icd.HTTPParameterLocationHeader,
			Default:  new("application/json"),
		})
		if first, ok := texts[r.body]; ok {
			note(path+".body", "is the body of "+first+" too, so the request "+
				"messages of both have one prefix")
		} else {
			texts[r.body] = path
		}
	}
	key := uuid.New()
	return icd.Message{
		Key:     key,
		Name:    name,
		Payload: p,
		Replies: []icd.MessageKey{reply},
		HTTP: &icd.HTTPRequest{
			Method:     r.method,
			Path:       r.path,
			Parameters: params,
			Idempotent: true,
		},
	}, icd.WriteMessage{
		Message:  key,
		Bindings: bindings,
	}
}

// liftWriteRequest gives msg, the lifted message of a write endpoint, the HTTP request
// r, which repair prepared, and appends to wm, the write of msg, a value binding for
// each header and query parameter of r.
func liftWriteRequest(r stagedRequest, msg *icd.Message, wm *icd.WriteMessage) {
	params, bindings := r.parameters()
	msg.HTTP = &icd.HTTPRequest{Method: r.method, Path: r.path, Parameters: params}
	wm.Bindings = append(wm.Bindings, bindings...)
}

// sendsBody reports whether a request of method m sends a body, as v0.62.1 sent one.
func sendsBody(m http.Method) bool {
	return m != http.MethodGet && m != http.MethodHead && m != http.MethodDelete
}

// liftBody returns the payload that sends body, and true when it is a text payload
// with body as its prefix. An empty body becomes a text payload with no prefix and no
// fields, which sends no bytes. A body that is one JSON value becomes a JSON payload,
// as jsonFields makes it. Any other body, such as a form, XML, or JSON that repeats a
// member name, becomes the prefix of a text payload with no fields.
func liftBody(body string) (icd.Payload, bool) {
	text := icd.Payload{Variant: icd.TextPayload{Delimiter: ",", Prefix: body}}
	if body == "" {
		return text, false
	}
	fields, ok := jsonFields(body)
	if !ok {
		return text, true
	}
	return icd.Payload{Variant: icd.JSONPayload{Fields: fields}}, false
}

// jsonFields returns the fields of a JSON message that sends body, and false when body
// is not one JSON value. Each member of an object becomes a field whose default is the
// member's value, in member order, and any other value becomes one field at the empty
// pointer.
func jsonFields(body string) ([]icd.JSONField, bool) {
	dec := jsontext.NewDecoder(strings.NewReader(body))
	v, err := dec.ReadValue()
	if err != nil {
		return nil, false
	}
	v = v.Clone()
	if _, err = dec.ReadToken(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	taken := make(set.Set[string])
	if v.Kind() != '{' {
		return []icd.JSONField{staticField(v, newBase(taken, ""))}, true
	}
	dec = jsontext.NewDecoder(bytes.NewReader(v))
	if _, err = dec.ReadToken(); err != nil {
		return nil, false
	}
	var fields []icd.JSONField
	for dec.PeekKind() != '}' {
		name, err := dec.ReadToken()
		if err != nil {
			return nil, false
		}
		pointer := xjson.Pointer{name.String()}.String()
		member, err := dec.ReadValue()
		if err != nil {
			return nil, false
		}
		fields = append(fields, staticField(member, newBase(taken, pointer)))
	}
	return fields, true
}

// newBase returns the base of a new field at pointer, named apart from the names in
// taken.
func newBase(taken set.Set[string], pointer string) icd.JSONBaseField {
	return icd.JSONBaseField{
		Key:     uuid.New(),
		Name:    icdv0.FieldName(taken, "", pointer),
		Scale:   1,
		Pointer: pointer,
	}
}

// staticField returns the field of base whose default is v, so it sends the same JSON
// value with every digit. A string or a boolean takes a field of its kind. A number
// whose text is the text of an int64 becomes an integer field, of a uint64 an unsigned
// field, and of the shortest float64 with no exponent a float field. Any other value,
// such as null, an object, an array, or another number, becomes a JSON field whose
// default is its text.
func staticField(v jsontext.Value, base icd.JSONBaseField) icd.JSONField {
	text := string(v)
	switch v.Kind() {
	case '"':
		if s, err := jsontext.AppendUnquote(nil, v); err == nil {
			return icd.JSONField{Variant: icd.StringJSONField{
				JSONBaseField: base,
				Default:       new(string(s)),
			}}
		}
	case 't', 'f':
		return icd.JSONField{Variant: icd.BooleanJSONField{
			JSONBaseField: base,
			Default:       new(v.Kind() == 't'),
		}}
	case '0':
		if n, err := strconv.ParseInt(text, 10, 64); err == nil &&
			strconv.FormatInt(n, 10) == text {
			return icd.JSONField{Variant: icd.IntegerJSONField{
				JSONBaseField: base,
				Default:       new(payload.Integer(n)),
			}}
		}
		if n, err := strconv.ParseUint(text, 10, 64); err == nil &&
			strconv.FormatUint(n, 10) == text {
			return icd.JSONField{Variant: icd.UnsignedJSONField{
				JSONBaseField: base,
				Default:       new(payload.Unsigned(n)),
			}}
		}
		if f, err := strconv.ParseFloat(text, 64); err == nil &&
			strconv.FormatFloat(f, 'f', -1, 64) == text {
			return icd.JSONField{Variant: icd.FloatJSONField{
				JSONBaseField: base,
				Default:       new(payload.Float(f)),
			}}
		}
	}
	return icd.JSONField{
		Variant: icd.JSONJSONField{JSONBaseField: base, Default: &text},
	}
}
