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
// one of its fields, as the entry of a channel holds its calculation. The part has the
// name and the place of the record that holds it.
type Part struct {
	// Field is the field that holds the part.
	Field string
	// Type is the type of the part.
	Type resource.Type
	// Shared are the fields that the files of both records hold with one value. The
	// record that holds the part keeps them, and Field leaves them out.
	Shared []string
}

// versionField returns the name of the field that holds the version of the part.
func (p Part) versionField() string { return p.Field + "_version" }

// Join returns the file of record with the file of part in it: its version before the
// name of record, and its own fields in p.Field. Freeze must have returned both files.
func (p Part) Join(record, part Envelope) (Envelope, error) {
	add, err := p.joiner(part.encoded)
	if err != nil {
		return Envelope{}, err
	}
	return record.editFields(add)
}

// JoinText returns what Join does, for the texts of the two files that Envelope.Unpack
// returned for one entry of a list.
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
	version := child{name: p.versionField()}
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

// split undoes Join. It returns the file of the record that fields hold, and then the
// file of its part when fields hold one. It returns a path-scoped validation error when
// the part is not an object, holds a field that stands outside it, or has no version.
func (p Part) split(fields []child) ([]string, error) {
	var (
		record        = make([]child, 0, len(fields))
		shared        []child
		version, held *child
	)
	for _, c := range fields {
		switch {
		case c.name == p.versionField():
			version = &c
			continue
		case c.name == p.Field:
			held = &c
			continue
		case c.name == "name" || slices.Contains(p.Shared, c.name):
			shared = append(shared, c)
		}
		record = append(record, c)
	}
	whole, err := joined('{', record)
	if err != nil {
		return nil, err
	}
	if held == nil {
		return []string{string(whole)}, nil
	}
	if version == nil {
		return nil, validate.PathedError(errors.Wrapf(
			validate.ErrRequired, "a file with a %s holds it at the top", p.Field,
		), p.versionField())
	}
	own, err := p.ownFields(*held)
	if err != nil {
		return nil, validate.PathedError(err, p.Field)
	}
	typ, err := json.Marshal(string(p.Type))
	if err != nil {
		return nil, err
	}
	part, err := joined('{', slices.Concat([]child{
		{name: "version", value: version.value}, {name: "type", value: typ},
	}, shared, own))
	if err != nil {
		return nil, err
	}
	return []string{string(whole), string(part)}, nil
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
