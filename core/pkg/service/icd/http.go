// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"regexp"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// httpPath matches a URL path with no query, no fragment, and no whitespace, as the
// schema of http.Path states it.
var httpPath = regexp.MustCompile(`^[^?#[:space:]]*$`)

// pathName matches a name in a request path, from a { to the next }, as the Driver
// reads it.
var pathName = regexp.MustCompile(`\{([^}]*)\}`)

// pathNames returns each name between braces in path, in order and with repeats.
func pathNames(path string) []string {
	return lo.Map(
		pathName.FindAllStringSubmatch(path, -1),
		func(m []string, _ int) string { return m[1] },
	)
}

// CheckHTTPPath returns a validation error when path, the path of an HTTP request,
// holds a query, a fragment, or whitespace.
func CheckHTTPPath(path string) error {
	if httpPath.MatchString(path) {
		return nil
	}
	return validate.Errorf("path must not hold a query, a fragment, or whitespace")
}

// CheckHeaderName returns a validation error when name is not a token, as the schema
// of http.Header states it.
func CheckHeaderName(name string) error {
	if (http.Header{Name: name}).Validate() == nil {
		return nil
	}
	return validate.Errorf(
		"header name %q must be a token, with no spaces or separators",
		name,
	)
}

// CheckHeaderValue returns a validation error when value holds a control character
// other than a space or a tab, as the schema of http.Header states it.
func CheckHeaderValue(value string) error {
	if (http.Header{Name: "x", Value: value}).Validate() == nil {
		return nil
	}
	return validate.Errorf(
		"header value must not hold a control character other than a space or a tab",
	)
}

// CheckHTTPNames returns a problem, at its path in r, for each header or path parameter
// of r whose name an earlier parameter of its location holds, each path parameter that
// the path of r does not name once, and each name in the path of r that names no path
// parameter. The name of a query parameter can repeat, as some servers take a list that
// way. A parameter with no name gets none of these problems.
func CheckHTTPNames(r HTTPRequest) []validate.PathError {
	var problems []validate.PathError
	add := func(path []string, format string, args ...any) {
		problems = append(problems, validate.PathError{
			Path: path,
			Err:  validate.Errorf(format, args...),
		})
	}
	inPath := lo.CountValues(pathNames(r.Path))
	names := make(map[HTTPParameterLocation]set.Set[string], len(parameterNouns))
	for l := range parameterNouns {
		names[l] = make(set.Set[string])
	}
	for j, p := range r.Parameters {
		at := []string{"parameters", strconv.Itoa(j), "name"}
		switch {
		case p.Name == "":
			continue
		case p.Location != HTTPParameterLocationQuery &&
			names[p.Location].Contains(p.Name):
			add(at, "duplicate %s %q", parameterNouns[p.Location], p.Name)
		case p.Location == HTTPParameterLocationPath && inPath[p.Name] == 0:
			add(at, "the path does not hold {%s}", p.Name)
		case p.Location == HTTPParameterLocationPath && inPath[p.Name] > 1:
			add(at, "the path holds {%s} more than once", p.Name)
		}
		if names[p.Location] != nil {
			names[p.Location].Add(p.Name)
		}
	}
	reported := make(set.Set[string])
	for _, name := range pathNames(r.Path) {
		if names[HTTPParameterLocationPath].Contains(name) || reported.Contains(name) {
			continue
		}
		reported.Add(name)
		add([]string{"path"}, "{%s} names no path parameter", name)
	}
	return problems
}

// CheckPathValue returns a validation error when value, the value of a path parameter,
// is . or .., which a client or a server removes from the path as a dot segment.
func CheckPathValue(value string) error {
	if value != "." && value != ".." {
		return nil
	}
	return validate.Errorf(
		"path parameter value %q is a dot segment, which the path drops",
		value,
	)
}

// sendsBody reports whether a request of method m sends a body. A GET, HEAD, or DELETE
// request sends none.
func sendsBody(m http.Method) bool {
	return m != http.MethodGet && m != http.MethodHead && m != http.MethodDelete
}

// emptyBody reports whether p always encodes to no bytes: a text payload with no prefix
// and no fields, or a binary payload with no fields and no length.
func emptyBody(p Payload) bool {
	switch v := p.Variant.(type) {
	case TextPayload:
		return v.Prefix == "" && len(v.Fields) == 0
	case BinaryPayload:
		return len(v.Fields) == 0 && (v.Length == nil || *v.Length == 0)
	default:
		return false
	}
}

// parameterNouns names each location of a parameter in a problem.
var parameterNouns = map[HTTPParameterLocation]string{
	HTTPParameterLocationHeader: "header",
	HTTPParameterLocationQuery:  "query parameter",
	HTTPParameterLocationPath:   "path parameter",
}

// ParameterNoun returns the noun that names a parameter at location l in an error:
// "header", "query parameter", or "path parameter".
func ParameterNoun(l HTTPParameterLocation) string { return parameterNouns[l] }

// checkHTTP adds a problem for each rule that the HTTP request of m, the message at
// path, breaks: a path with a query, a fragment, or whitespace; a parameter with no
// name, a header or path parameter name that another parameter of its location holds,
// or a key that a field or another parameter of m holds; a header name that is not a
// token; an empty default of a header or a path parameter, or a header default with a
// control character; a path parameter that the path does not name once; a name in the
// path that names no path parameter; a request that sends no body for a payload that
// encodes to bytes; and a reply time, which an HTTP task does not read.
func (c *checker) checkHTTP(path []string, m Message) {
	if m.HTTP == nil {
		return
	}
	if m.ReplyTime != nil {
		c.addf(
			pathOf(path, "reply_time"),
			"an HTTP request waits for its response, so its message must have no "+
				"reply time",
		)
	}
	r := *m.HTTP
	path = pathOf(path, "http")
	if err := CheckHTTPPath(r.Path); err != nil {
		c.add(pathOf(path, "path"), err)
	}
	keys := set.New(lo.Map(
		m.Payload.FieldBases(),
		func(b BaseField, _ int) FieldKey { return b.Key },
	)...)
	for j, p := range r.Parameters {
		at := pathOf(path, "parameters", strconv.Itoa(j))
		if p.Key != uuid.Nil() && keys.Contains(p.Key) {
			c.addf(pathOf(at, "key"), "duplicate field key %s", p.Key)
		}
		keys.Add(p.Key)
		switch {
		case p.Name == "":
			c.addf(pathOf(at, "name"), "name is required")
		case p.Location == HTTPParameterLocationHeader:
			if err := CheckHeaderName(p.Name); err != nil {
				c.add(pathOf(at, "name"), err)
			}
		}
		c.checkParameterDefault(pathOf(at, "default"), p)
	}
	for _, p := range CheckHTTPNames(r) {
		c.add(pathOf(path, p.Path...), p.Err)
	}
	if !sendsBody(r.Method) && !emptyBody(m.Payload) {
		c.addf(
			pathOf(path, "method"),
			"a %s request sends no body, so its message must have no body",
			r.Method,
		)
	}
}

// checkParameterDefault adds a problem at path when the default of p is empty for a
// header or a path parameter, or holds a control character for a header.
func (c *checker) checkParameterDefault(path []string, p HTTPParameter) {
	if p.Default == nil {
		return
	}
	if *p.Default == "" && p.Location != HTTPParameterLocationQuery {
		c.addf(path, "default of a %s must not be empty", parameterNouns[p.Location])
		return
	}
	var err error
	switch p.Location {
	case HTTPParameterLocationHeader:
		err = CheckHeaderValue(*p.Default)
	case HTTPParameterLocationPath:
		err = CheckPathValue(*p.Default)
	case HTTPParameterLocationQuery:
	default:
	}
	if err != nil {
		c.add(path, err)
	}
}
