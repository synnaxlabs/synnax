// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// TextFile describes a text of a file that a tree keeps in a file of its own beside it,
// such as the source of an Arc program. The two files have one name and differ in
// their extension.
type TextFile struct {
	// Extension is the extension of the file of the text, such as ".arc".
	Extension string
	// Path is the path of the text in the body.
	Path string
	// Union is the path of the tag of the union that holds the text, and Variant is
	// the variant that holds it. A file with another variant has no text.
	Union   string
	Variant string
}

// TakeText returns e without the text that t describes, and that text. ok is false when
// e has no such text. e must have been unmarshaled, or returned by Freeze.
func (e *Envelope) TakeText(
	t TextFile,
) (rest Envelope, text string, ok bool, err error) {
	rest, err = e.edit(func(body jsontext.Value) (jsontext.Value, error) {
		value, err := fieldAt(body, t.Path)
		if err != nil || value == nil {
			return body, err
		}
		if text, err = (child{value: value}).text(); err != nil {
			return nil, err
		}
		ok = true
		return withFieldAt(body, strings.Split(t.Path, "."), nil)
	})
	return rest, text, ok, err
}

// PutText returns e with text, the content of the file beside it, where TakeText took
// it from. A nil text means that there is no such file. PutText returns a path-scoped
// validation error when e holds a text itself, when e needs a text and there is none,
// and when there is a text that e has no place for. e must have been unmarshaled.
func (e *Envelope) PutText(t TextFile, text *string) (Envelope, error) {
	return e.edit(func(body jsontext.Value) (jsontext.Value, error) {
		own, err := fieldAt(body, t.Path)
		if err != nil {
			return nil, err
		}
		if own != nil {
			return nil, newTextError(
				t.Path, "belongs in the %s file beside this file", t.Extension,
			)
		}
		needs, err := t.in(body)
		if err != nil {
			return nil, err
		}
		if needs && text == nil {
			return nil, newTextError(
				t.Union, "needs a %s file beside this file", t.Extension,
			)
		}
		if text == nil {
			return body, nil
		}
		if !needs {
			return nil, newTextError(
				t.Union,
				"must be %q, since a %s file is beside this file",
				t.Variant,
				t.Extension,
			)
		}
		value, err := json.Marshal(*text, decodeOptions)
		if err != nil {
			return nil, err
		}
		return withFieldAt(body, strings.Split(t.Path, "."), value)
	})
}

// in reports whether body is of the variant that holds the text.
func (t TextFile) in(body jsontext.Value) (bool, error) {
	tag, err := fieldAt(body, t.Union)
	if err != nil || tag.Kind() != '"' {
		return false, err
	}
	variant, err := (child{value: tag}).text()
	return variant == t.Variant, err
}

// newTextError returns a validation error at path, whose steps dots join.
func newTextError(path, format string, args ...any) error {
	return validate.PathedError(
		errors.Wrapf(validate.ErrValidation, format, args...),
		strings.Split(path, ".")...,
	)
}

// fieldAt returns the value at path in v, or nil when v has none. A value on the way
// that is not an object is a path-scoped validation error.
func fieldAt(v jsontext.Value, path string) (jsontext.Value, error) {
	steps := strings.Split(path, ".")
	for i, step := range steps {
		if v.Kind() != '{' {
			return nil, validate.PathedError(errors.Wrap(
				validate.ErrValidation, "must be an object",
			), steps[:i]...)
		}
		fields, err := childrenOf(v)
		if err != nil {
			return nil, err
		}
		at := slices.IndexFunc(fields, func(c child) bool { return c.name == step })
		if at < 0 {
			return nil, nil
		}
		v = fields[at].value
	}
	return v, nil
}

// withFieldAt returns the object v with value at path. A nil value takes the field out,
// with each object on the way that it leaves empty.
func withFieldAt(
	v jsontext.Value,
	path []string,
	value jsontext.Value,
) (jsontext.Value, error) {
	fields, err := childrenOf(v)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(fields, func(c child) bool { return c.name == path[0] })
	if len(path) > 1 {
		below := jsontext.Value("{}")
		if at >= 0 {
			below = fields[at].value
		}
		if value, err = withFieldAt(below, path[1:], value); err != nil {
			return nil, err
		}
		if string(value) == "{}" {
			value = nil
		}
	}
	switch {
	case at < 0 && value != nil:
		fields = append(fields, child{name: path[0], value: value})
	case at >= 0 && value != nil:
		fields[at].value = value
	case at >= 0:
		fields = slices.Delete(fields, at, at+1)
	}
	return joined('{', fields)
}
