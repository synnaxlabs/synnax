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

	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Part says that the file of a record in a tree also holds another record, the part, in
// one of its fields, as the entry of a channel holds its calculation.
type Part struct {
	// Field is the field that holds the part.
	Field string
	// Type is the type of the part.
	Type resource.Type
	// Shared are the fields that the files of both records hold with one value, such as
	// "name". The record that holds the part keeps them, and Field leaves them out.
	Shared []string
}

// VersionField returns the name of the field that holds the version of the part.
func (p Part) VersionField() string { return p.Field + "_version" }

// Join returns the file of record with the file of part in it: its version before the
// name of record, and its own fields in p.Field. Freeze must have returned both files,
// or Folder that of record.
func (p Part) Join(record, part Envelope) (Envelope, error) {
	add, err := p.joiner(part.encoded)
	if err != nil {
		return Envelope{}, err
	}
	return record.editFields(add)
}

// JoinText returns what Join does, for the texts of the two files that Split returned,
// or Envelope.Unpack for one entry of a list.
func (p Part) JoinText(record, part string) (string, error) {
	add, err := p.joiner(jsontext.Value(part))
	if err != nil {
		return "", err
	}
	fields, err := childrenOf(jsontext.Value(record))
	if err != nil {
		return "", err
	}
	text, err := joined('{', add(fields))
	return string(text), err
}

// joiner returns a function that adds part, the file of a part, to the fields of the
// file of the record that holds it.
func (p Part) joiner(part jsontext.Value) (func(fields []child) []child, error) {
	all, err := childrenOf(part)
	if err != nil {
		return nil, err
	}
	version := child{name: p.VersionField()}
	own := slices.DeleteFunc(all, func(c child) bool {
		if c.name == "version" {
			version.value = c.value
		}
		return p.Outside(c.name)
	})
	value, err := joined('{', own)
	if err != nil {
		return nil, err
	}
	return func(fields []child) []child {
		at := slices.IndexFunc(fields, func(c child) bool { return c.name == "name" })
		return append(
			slices.Insert(fields, at, version), child{name: p.Field, value: value},
		)
	}, nil
}

// Outside reports whether the field name of the part stands outside p.Field.
func (p Part) Outside(name string) bool {
	return isHeader(name) || slices.Contains(p.Shared, name)
}

// Split undoes JoinText. It returns the text of the file of the record that text holds,
// and the text of the file of its part, or "" for a record with no part. It returns a
// path-scoped validation error when the part is not one that Join writes.
func (p Part) Split(text string) (record, part string, err error) {
	fields, err := childrenOf(jsontext.Value(text))
	if err != nil {
		return "", "", err
	}
	whole, held, err := p.split(fields)
	if err != nil {
		return "", "", err
	}
	value, err := joined('{', whole)
	if err != nil || held == nil {
		return string(value), "", err
	}
	own, err := joined('{', held)
	if err != nil {
		return "", "", err
	}
	return string(value), string(own), nil
}

// split returns the fields of the file of the record that fields hold, and the fields
// of the file of its part, or nil when fields hold none. It returns a path-scoped
// validation error when the part is not an object, holds a field that stands outside
// it, or has no version.
func (p Part) split(fields []child) (record, part []child, err error) {
	var (
		shared        []child
		version, held *child
	)
	record = make([]child, 0, len(fields))
	for _, c := range fields {
		switch {
		case c.name == p.VersionField():
			version = &c
			continue
		case c.name == p.Field:
			held = &c
			continue
		case slices.Contains(p.Shared, c.name):
			shared = append(shared, c)
		}
		record = append(record, c)
	}
	if held == nil {
		return record, nil, nil
	}
	if version == nil {
		return nil, nil, validate.PathedError(errors.Wrapf(
			validate.ErrRequired, "a file with a %s holds it at the top", p.Field,
		), p.VersionField())
	}
	own, err := p.ownFields(*held)
	if err != nil {
		return nil, nil, validate.PathedError(err, p.Field)
	}
	typ, err := json.Marshal(string(p.Type))
	if err != nil {
		return nil, nil, err
	}
	return record, slices.Concat([]child{
		{name: "version", value: version.value}, {name: "type", value: typ},
	}, shared, own), nil
}

// ownFields returns the fields of the part that held, the value of p.Field, holds.
func (p Part) ownFields(held child) ([]child, error) {
	if held.value.Kind() != '{' {
		return nil, errors.Wrap(validate.ErrValidation, "must be an object")
	}
	fields, err := childrenOf(held.value)
	if err != nil {
		return nil, err
	}
	for _, c := range fields {
		if p.Outside(c.name) {
			return nil, newFieldError(
				c.name, "the %s stands outside the %s", c.name, p.Field,
			)
		}
	}
	return fields, nil
}
