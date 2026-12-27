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
	fields, err := childrenOf(part.encoded)
	if err != nil {
		return Envelope{}, err
	}
	value, err := joined('{', slices.DeleteFunc(fields, func(c child) bool {
		return p.outside(c.name)
	}))
	if err != nil {
		return Envelope{}, err
	}
	version, err := json.Marshal(part.Version)
	if err != nil {
		return Envelope{}, err
	}
	return record.editFields(func(fields []child) []child {
		at := slices.IndexFunc(fields, func(c child) bool { return c.name == "name" })
		fields = slices.Insert(
			fields, at, child{name: p.versionField(), value: version},
		)
		return append(fields, child{name: p.Field, value: value})
	})
}

// outside reports whether the field name of the part stands outside p.Field.
func (p Part) outside(name string) bool {
	return isHeader(name) || slices.Contains(p.Shared, name)
}

// Split undoes Join. It returns the file of the record in text, and then the file of
// its part when text holds one. It returns a path-scoped validation error when the part
// is not an object, holds a field that stands outside it, or has no version.
func (p Part) Split(text string) ([]string, error) {
	fields, err := childrenOf(jsontext.Value(text))
	if err != nil {
		return nil, err
	}
	var (
		record = make([]child, 0, len(fields))
		part   = []child{{}, {name: "type"}}
		held   *child
	)
	if part[1].value, err = json.Marshal(string(p.Type)); err != nil {
		return nil, err
	}
	for _, c := range fields {
		switch {
		case c.name == p.versionField():
			part[0] = child{name: "version", value: c.value}
			continue
		case c.name == p.Field:
			held = &c
			continue
		case c.name == "name" || slices.Contains(p.Shared, c.name):
			part = append(part, c)
		}
		record = append(record, c)
	}
	whole, err := joined('{', record)
	if err != nil || held == nil {
		return []string{string(whole)}, err
	}
	if part[0].name == "" {
		return nil, validate.PathedError(validate.ErrRequired, p.versionField())
	}
	own, err := p.ownFields(*held)
	if err != nil {
		return nil, validate.PathedError(err, p.Field)
	}
	split, err := joined('{', slices.Concat(part, own))
	if err != nil {
		return nil, err
	}
	return []string{string(whole), string(split)}, nil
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
		if p.outside(c.name) {
			return nil, newFieldError(
				c.name, "the %s stands outside the %s", c.name, p.Field,
			)
		}
	}
	return fields, nil
}
