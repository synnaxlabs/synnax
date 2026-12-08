// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codec

import (
	"encoding/json/jsontext"
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/errors"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/validate"
)

// router finds the message that a document belongs to. Every value rule tests the value
// at one pointer, so one lookup on that value finds its message. Each present rule
// tests a pointer of its own.
type router struct {
	names []string
	// ruled is true when a message has a value rule.
	ruled   bool
	pointer xjson.Pointer
	claims  *icd.JSONClaims
	present []presentRule
	// fallback is the message with no match rule, or -1 when every message has one.
	fallback int
	// text is scratch space for the text of a string value.
	text []byte
}

type presentRule struct {
	pointer xjson.Pointer
	message int
}

func newRouter(messages []JSONMessage) (*router, error) {
	r := &router{
		names:    make([]string, len(messages)),
		claims:   icd.NewJSONClaims(),
		fallback: -1,
	}
	// first is the first message with a value rule.
	first := -1
	for i, m := range messages {
		r.names[i] = m.Name
		if m.Payload.Match == nil {
			if r.fallback >= 0 {
				return nil, errors.Wrapf(
					validate.ErrValidation,
					"messages %s and %s both have no match rule",
					messages[r.fallback].Name,
					m.Name,
				)
			}
			r.fallback = i
			continue
		}
		match := *m.Payload.Match
		pointer, err := xjson.ParsePointer(match.Base().Pointer)
		if err != nil {
			return nil, errors.Wrapf(err, "message %s: match", m.Name)
		}
		if _, ok := match.Variant.(icd.PresentJSONMatch); ok {
			r.present = append(r.present, presentRule{pointer: pointer, message: i})
			continue
		}
		if first < 0 {
			first, r.pointer = i, pointer
		} else if !slices.Equal(pointer, r.pointer) {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"messages %s and %s match at different pointers %q and %q",
				messages[first].Name,
				m.Name,
				messages[first].Payload.Match.Base().Pointer,
				match.Base().Pointer,
			)
		}
		if err := r.claim(messages, i); err != nil {
			return nil, err
		}
	}
	r.ruled = first >= 0
	if err := r.checkPresent(messages, first); err != nil {
		return nil, err
	}
	return r, nil
}

// claim routes the value that the match rule of message i meets to it. It returns an
// error when the rule has no type or another message already claimed the value.
func (r *router) claim(messages []JSONMessage, i int) error {
	m := messages[i]
	taken, value, typed := r.claims.Claim(*m.Payload.Match, i)
	if !typed {
		return errors.Wrapf(
			validate.ErrValidation, "message %s: match type is required", m.Name,
		)
	}
	if taken >= 0 {
		return errors.Wrapf(
			validate.ErrValidation,
			"messages %s and %s match the same value %s",
			messages[taken].Name,
			m.Name,
			value,
		)
	}
	return nil
}

// checkPresent returns an error when a present rule sits at or above the pointer of
// another rule, since it meets every document that the other rule meets. first is the
// first message with a value rule.
func (r *router) checkPresent(messages []JSONMessage, first int) error {
	for k, p := range r.present {
		other, at := -1, xjson.Pointer(nil)
		if r.ruled && r.pointer.HasPrefix(p.pointer) {
			other, at = first, r.pointer
		}
		for j, q := range r.present {
			if j != k && q.pointer.HasPrefix(p.pointer) {
				other, at = q.message, q.pointer
			}
		}
		if other >= 0 {
			return errors.Wrapf(
				validate.ErrValidation,
				"messages %s and %s both match a value at %q",
				messages[min(other, p.message)].Name,
				messages[max(other, p.message)].Name,
				at.String(),
			)
		}
	}
	return nil
}

// pointers returns the pointers that the rules test, in the order that find takes their
// values.
func (r *router) pointers() []xjson.Pointer {
	var pointers []xjson.Pointer
	if r.ruled {
		pointers = append(pointers, r.pointer)
	}
	for _, p := range r.present {
		pointers = append(pointers, p.pointer)
	}
	return pointers
}

// find returns the message of a document whose values at the pointers of the router are
// values. A value is nil when the document holds none. ok is false when the document
// belongs to no message. find returns an error when the document meets two rules.
func (r *router) find(values []jsontext.Value) (message int, ok bool, err error) {
	if r.ruled {
		if message, ok, err = r.findValue(values[0]); err != nil {
			return 0, false, err
		}
		values = values[1:]
	}
	for i, p := range r.present {
		if values[i] == nil || values[i].Kind() == 'n' {
			continue
		}
		if ok {
			return 0, false, errors.Wrapf(
				validate.ErrValidation,
				"document matches messages %s and %s",
				r.names[min(message, p.message)],
				r.names[max(message, p.message)],
			)
		}
		message, ok = p.message, true
	}
	if !ok && r.fallback >= 0 {
		return r.fallback, true, nil
	}
	return message, ok, nil
}

// findValue returns the message of the value rule that value meets. value is nil when
// the document holds none.
func (r *router) findValue(value jsontext.Value) (message int, ok bool, err error) {
	switch value.Kind() {
	case '"':
		if r.text, err = jsontext.AppendUnquote(r.text[:0], value); err != nil {
			return 0, false, errors.Wrap(validate.ErrValidation, err.Error())
		}
		message, ok = r.claims.Text(r.text)
	case 't', 'f':
		message, ok = r.claims.Boolean(value.Kind() == 't')
	case '0':
		if message, ok, err = r.claims.Number(value); err != nil {
			return 0, false, errors.Wrap(err, "match")
		}
	}
	return message, ok, nil
}
