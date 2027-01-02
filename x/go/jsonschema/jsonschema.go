// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package jsonschema holds the part of JSON Schema that Synnax writes.
package jsonschema

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/url"
	"strings"

	"github.com/synnaxlabs/x/errors"
)

// Draft202012 is the Dialect of every schema that this package can hold.
const Draft202012 = "https://json-schema.org/draft/2020-12/schema"

// Type is a type of JSON value.
type Type string

const (
	TypeArray   Type = "array"
	TypeBoolean Type = "boolean"
	TypeInteger Type = "integer"
	TypeNumber  Type = "number"
	TypeObject  Type = "object"
	TypeString  Type = "string"
)

// Types are the types of value that a schema accepts. Any one of them is enough.
type Types []Type

// MarshalJSONTo writes one type as a string and more than one as a list.
func (t Types) MarshalJSONTo(enc *jsontext.Encoder) error {
	if len(t) == 1 {
		return json.MarshalEncode(enc, t[0])
	}
	return json.MarshalEncode(enc, []Type(t))
}

// UnmarshalJSONFrom reads one type or a list of them.
func (t *Types) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() != '"' {
		return json.UnmarshalDecode(dec, (*[]Type)(t))
	}
	var one Type
	if err := json.UnmarshalDecode(dec, &one); err != nil {
		return err
	}
	*t = Types{one}
	return nil
}

// Schema is a JSON Schema. The zero value accepts every value. The same Schema always
// gives the same JSON.
type Schema struct {
	// Never makes a schema that accepts no value. It uses no other field then, and its
	// JSON is false.
	Never bool `json:"-"`
	// Dialect says which version of JSON Schema a document uses, such as Draft202012.
	Dialect string `json:"$schema,omitzero"`
	// Ref is the address of a schema that a value must also match. DefRef gives the
	// address of one of Defs of the document.
	Ref string `json:"$ref,omitzero"`
	// Title is a short name for a person to read.
	Title string `json:"title,omitzero"`
	// Description says what a value means.
	Description string `json:"description,omitzero"`
	// Types are the types that a value can have. None accepts every type.
	Types Types `json:"type,omitzero"`
	// Const is the one value that the schema accepts.
	Const jsontext.Value `json:"const,omitzero"`
	// Enum are the only values that the schema accepts.
	Enum []jsontext.Value `json:"enum,omitzero"`
	// Default is the value that a missing one stands for.
	Default jsontext.Value `json:"default,omitzero"`
	// Format names the form of a string, such as "uuid". A validator can ignore it.
	Format string `json:"format,omitzero"`
	// Pattern is a regular expression, in ECMAScript syntax, that a string must match.
	Pattern string `json:"pattern,omitzero"`
	// MinLength is the least number of characters of a string.
	MinLength *int64 `json:"minLength,omitzero"`
	// MaxLength is the greatest number of characters of a string.
	MaxLength *int64 `json:"maxLength,omitzero"`
	// Minimum is the least value of a number.
	Minimum *float64 `json:"minimum,omitzero"`
	// ExclusiveMinimum is a value that a number must be greater than.
	ExclusiveMinimum *float64 `json:"exclusiveMinimum,omitzero"`
	// Maximum is the greatest value of a number.
	Maximum *float64 `json:"maximum,omitzero"`
	// MultipleOf is a positive value that must divide a number.
	MultipleOf *float64 `json:"multipleOf,omitzero"`
	// Items is the schema of each item of an array.
	Items *Schema `json:"items,omitzero"`
	// Contains is a schema that at least one item of an array must match.
	Contains *Schema `json:"contains,omitzero"`
	// MinItems is the least number of items of an array.
	MinItems *int64 `json:"minItems,omitzero"`
	// MaxItems is the greatest number of items of an array.
	MaxItems *int64 `json:"maxItems,omitzero"`
	// Properties are the schemas of the named fields of an object. An object can lack
	// any of them that Required does not name.
	Properties map[string]*Schema `json:"properties,omitzero"`
	// Required are the fields that an object must have.
	Required []string `json:"required,omitzero"`
	// AdditionalProperties is the schema of each field of an object that Properties
	// does not name.
	AdditionalProperties *Schema `json:"additionalProperties,omitzero"`
	// AllOf are schemas that a value must match, each one of them.
	AllOf []*Schema `json:"allOf,omitzero"`
	// If selects the values that must also match Then.
	If *Schema `json:"if,omitzero"`
	// Then is the schema of each value that If accepts.
	Then *Schema `json:"then,omitzero"`
	// Defs are schemas that a Ref can name.
	Defs map[string]*Schema `json:"$defs,omitzero"`
}

// MarshalJSONTo implements json.MarshalerTo.
func (s Schema) MarshalJSONTo(enc *jsontext.Encoder) error {
	if s.Never {
		return enc.WriteToken(jsontext.False)
	}
	type plain Schema
	return json.MarshalEncode(enc, plain(s), json.Deterministic(true))
}

// UnmarshalJSONFrom implements json.UnmarshalerFrom. It returns an error for a keyword
// that Schema has no field for, since a schema without it would mean something else.
func (s *Schema) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	switch dec.PeekKind() {
	case 't', 'f':
		var accepts bool
		if err := json.UnmarshalDecode(dec, &accepts); err != nil {
			return err
		}
		*s = Schema{Never: !accepts}
		return nil
	}
	type plain Schema
	return json.UnmarshalDecode(dec, (*plain)(s), json.RejectUnknownMembers(true))
}

const defsPrefix = "#/$defs/"

var (
	toPointer   = strings.NewReplacer("~", "~0", "/", "~1")
	fromPointer = strings.NewReplacer("~1", "/", "~0", "~")
)

// DefRef returns the Ref of the schema that a document holds in Defs under name.
func DefRef(name string) string {
	return defsPrefix + url.PathEscape(toPointer.Replace(name))
}

// DefName returns the name in Defs of the schema that s names in Ref, and false when it
// names no schema there.
func (s *Schema) DefName() (string, bool) {
	escaped, ok := strings.CutPrefix(s.Ref, defsPrefix)
	if !ok {
		return "", false
	}
	pointer, err := url.PathUnescape(escaped)
	if err != nil {
		return "", false
	}
	return fromPointer.Replace(pointer), true
}

// Value returns v as the value of a Const, an Enum, or a Default. It returns an error
// when v has no JSON form.
func Value(v any) (jsontext.Value, error) {
	b, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return nil, errors.Wrap(err, "value of a schema")
	}
	return b, nil
}
