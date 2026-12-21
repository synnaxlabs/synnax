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
// msg
// has no HTTP request.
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
// A parameter with no binding sends its default, which the same rules hold, and needs
// one. An error of the request itself is at the message key, and an error of a value
// at its binding.
func checkParameters(w Write, msg icd.Message, report report) error {
	params := parametersOf(msg)
	if !w.HTTP {
		for j, b := range w.Message.Bindings {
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
	if msg.HTTP == nil {
		return report([]string{"message"}, validate.Errorf(
			"message %s has no HTTP request", msg.Name,
		))
	}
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
		if err != nil {
			if err = report(request, err); err != nil {
				return err
			}
		}
	}
	counts := make(map[icd.FieldKey]int, len(w.Message.Bindings))
	for _, b := range w.Message.Bindings {
		counts[b.Base().Field]++
	}
	valued := make(set.Set[icd.FieldKey], len(params))
	for j, b := range w.Message.Bindings {
		p, ok := params[b.Base().Field]
		if !ok {
			continue
		}
		valued.Add(p.Key)
		at := []string{"bindings", strconv.Itoa(j)}
		noun := parameterNouns[p.Location]
		v, isValue := b.Variant.(icd.ValueWriteBinding)
		var (
			err     error
			segment string
		)
		switch {
		case !isValue:
			err = validate.Errorf("%s %s takes a value, not a channel", noun, p.Name)
		case counts[p.Key] > 1:
			segment = "field"
			err = validate.Errorf("%s %s has more than one binding", noun, p.Name)
		default:
			s, isString := v.Value.Variant.(icd.StringWriteValue)
			segment = "value"
			if !isString {
				err = validate.Errorf("%s %s needs a string value", noun, p.Name)
			} else {
				err = checkParameterValue(p, s.Value)
			}
		}
		if err == nil {
			continue
		}
		if segment != "" {
			at = append(at, segment)
		}
		if err = report(at, err); err != nil {
			return err
		}
	}
	for _, p := range msg.HTTP.Parameters {
		if valued.Contains(p.Key) {
			continue
		}
		var (
			err error
			at  = request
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
// an empty value of a header or a path parameter, or a header value with a control
// character other than a space or a tab.
func checkParameterValue(p icd.HTTPParameter, value string) error {
	if value == "" && p.Location != icd.HTTPParameterLocationQuery {
		return validate.Errorf(
			"%s %s needs a value that is not empty",
			parameterNouns[p.Location], p.Name,
		)
	}
	if p.Location != icd.HTTPParameterLocationHeader {
		return nil
	}
	return icd.CheckHeaderValue(value)
}
