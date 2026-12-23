// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"strconv"

	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// parametersOf returns each parameter of the HTTP request of msg by key, or nil when
// msg has no HTTP request.
func parametersOf(msg icd.Message) map[icd.FieldKey]icd.HTTPParameter {
	if msg.HTTP == nil {
		return nil
	}
	params := make(map[icd.FieldKey]icd.HTTPParameter, len(msg.HTTP.Parameters))
	for _, p := range msg.HTTP.Parameters {
		params[p.Key] = p
	}
	return params
}

// parameterNouns names each location of a parameter in an error.
var parameterNouns = map[icd.HTTPParameterLocation]string{
	icd.HTTPParameterLocationHeader: "header",
	icd.HTTPParameterLocationQuery:  "query parameter",
	icd.HTTPParameterLocationPath:   "path parameter",
}

// checkParameters passes to report each error of the HTTP request of w, a write of msg.
// When w is not an HTTP write, a binding of a parameter is an error. When it is, msg
// must have an HTTP request whose path holds no query, fragment, or whitespace, and
// whose parameters have names, with each header name a token. Each binding of a
// parameter must be one value binding of a string, not empty for a header or a path
// parameter, and with no control character other than a space or a tab for a header.
// A parameter with no binding sends its default, which the same rules hold. A path
// parameter needs a binding or a default, and a header or a query parameter with
// neither is not sent. An error of the request itself is at the message key, and an
// error of a value at its binding.
func checkParameters(w Write, msg icd.Message, report report) error {
	params := parametersOf(msg)
	if !w.HTTP {
		return refuseParameters(w.Message, msg, params, report)
	}
	if msg.HTTP == nil {
		return report([]string{"message"}, validate.Errorf(
			"message %s has no HTTP request", msg.Name,
		))
	}
	if err := checkRequest(msg, report); err != nil {
		return err
	}
	valued, err := checkValues(w.Message, params, report)
	if err != nil {
		return err
	}
	return checkDefaults(msg, valued, report)
}

// refuseParameters passes to report each binding of wm, a write of msg in a task that
// is not HTTP, to a parameter of params.
func refuseParameters(
	wm icd.WriteMessage,
	msg icd.Message,
	params map[icd.FieldKey]icd.HTTPParameter,
	report report,
) error {
	for j, b := range wm.Bindings {
		p, ok := params[b.Base().Field]
		if !ok {
			continue
		}
		if err := report(
			[]string{"bindings", strconv.Itoa(j), "field"},
			validate.Errorf(
				"%s %s of message %s takes a value only in an HTTP task",
				parameterNouns[p.Location], p.Name, msg.Name,
			),
		); err != nil {
			return err
		}
	}
	return nil
}

// checkRequest passes to report, at the message key, an error for a path of the HTTP
// request of msg that holds a query, a fragment, or whitespace, for a parameter with
// no name, for a header name that is not a token, and for each problem of the names
// that icd.CheckHTTPNames finds.
func checkRequest(msg icd.Message, report report) error {
	request := []string{"message"}
	if err := icd.CheckHTTPPath(msg.HTTP.Path); err != nil {
		if err = report(
			request,
			errors.Wrapf(err, "message %s", msg.Name),
		); err != nil {
			return err
		}
	}
	for _, p := range msg.HTTP.Parameters {
		var err error
		switch {
		case p.Name == "":
			err = validate.Errorf("message %s: a parameter has no name", msg.Name)
		case p.Location == icd.HTTPParameterLocationHeader:
			if err = icd.CheckHeaderName(p.Name); err != nil {
				err = errors.Wrapf(err, "message %s", msg.Name)
			}
		}
		if err == nil {
			continue
		}
		if err = report(request, err); err != nil {
			return err
		}
	}
	for _, p := range icd.CheckHTTPNames(*msg.HTTP) {
		if err := report(
			request,
			errors.Wrapf(p.Err, "message %s", msg.Name),
		); err != nil {
			return err
		}
	}
	return nil
}

// checkValues passes to report, at its binding, an error for each binding of wm to a
// parameter of params that is not one value binding of a string that the parameter
// can hold. It returns the keys of the parameters that wm binds.
func checkValues(
	wm icd.WriteMessage,
	params map[icd.FieldKey]icd.HTTPParameter,
	report report,
) (set.Set[icd.FieldKey], error) {
	counts := make(map[icd.FieldKey]int, len(wm.Bindings))
	for _, b := range wm.Bindings {
		counts[b.Base().Field]++
	}
	valued := make(set.Set[icd.FieldKey], len(params))
	for j, b := range wm.Bindings {
		p, ok := params[b.Base().Field]
		if !ok {
			continue
		}
		valued.Add(p.Key)
		segment, err := checkValue(p, b, counts[p.Key])
		if err == nil {
			continue
		}
		at := []string{"bindings", strconv.Itoa(j)}
		if segment != "" {
			at = append(at, segment)
		}
		if err = report(at, err); err != nil {
			return nil, err
		}
	}
	return valued, nil
}

// checkValue returns the error of b, one of count bindings of p, and the segment of
// the binding that the error is at, or an empty segment for the binding itself.
func checkValue(p icd.HTTPParameter, b icd.WriteBinding, count int) (string, error) {
	noun := parameterNouns[p.Location]
	v, isValue := b.Variant.(icd.ValueWriteBinding)
	if !isValue {
		return "", validate.Errorf("%s %s takes a value, not a channel", noun, p.Name)
	}
	if count > 1 {
		return "field", validate.Errorf("%s %s has more than one binding", noun, p.Name)
	}
	s, isString := v.Value.Variant.(icd.StringWriteValue)
	if !isString {
		return "value", validate.Errorf("%s %s needs a string value", noun, p.Name)
	}
	return "value", checkParameterValue(p, s.Value)
}

// checkDefaults passes to report an error for each parameter of the HTTP request of msg
// that valued does not hold: at its key under the bindings when it is a path parameter
// with no default, and at the message key when its default is a value that the
// parameter cannot hold. A header or a query parameter with no default is not sent, as
// OpenAPI 3.1 makes only a path parameter required.
func checkDefaults(msg icd.Message, valued set.Set[icd.FieldKey], report report) error {
	for _, p := range msg.HTTP.Parameters {
		if valued.Contains(p.Key) ||
			(p.Default == nil && p.Location != icd.HTTPParameterLocationPath) {
			continue
		}
		var (
			err error
			at  = []string{"message"}
		)
		if p.Default == nil {
			at = []string{"bindings", p.Key.String()}
			err = validate.Errorf(
				"message %s: %s %s needs a value or a default",
				msg.Name, parameterNouns[p.Location], p.Name,
			)
		} else if err = checkParameterValue(p, *p.Default); err != nil {
			err = errors.Wrapf(err, "message %s: default", msg.Name)
		}
		if err == nil {
			continue
		}
		if err = report(at, err); err != nil {
			return err
		}
	}
	return nil
}

// checkParameterValue returns a validation error when value cannot be the value of p:
// an empty value of a header or a path parameter, a header value with a control
// character other than a space or a tab, or a path parameter value of . or ...
func checkParameterValue(p icd.HTTPParameter, value string) error {
	if value == "" && p.Location != icd.HTTPParameterLocationQuery {
		return validate.Errorf(
			"%s %s needs a value that is not empty",
			parameterNouns[p.Location], p.Name,
		)
	}
	switch p.Location {
	case icd.HTTPParameterLocationHeader:
		return icd.CheckHeaderValue(value)
	case icd.HTTPParameterLocationPath:
		return icd.CheckPathValue(value)
	case icd.HTTPParameterLocationQuery:
	default:
	}
	return nil
}
