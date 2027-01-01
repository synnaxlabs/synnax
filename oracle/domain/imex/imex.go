// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package imex reads the @go imex marks, which say what the file of a record holds.
package imex

import (
	"github.com/synnaxlabs/oracle/domain/ref"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/set"
)

// Marker is the argument of the @go imex mark of a type.
type Marker string

const (
	// Bare marks a type whose service gets a generated export.
	Bare Marker = ""
	// Body marks a type that another resource exports.
	Body Marker = "body"
	// Hand marks a type whose export is hand-written.
	Hand Marker = "hand"
	// Prepare marks a type whose service changes the record before the generated export
	// encodes it.
	Prepare Marker = "prepare"
	// Schema marks a type whose service writes all the code of its file by hand. Only
	// the JSON Schema of the file is generated.
	Schema Marker = "schema"
)

const (
	domainName = "go"
	markName   = "imex"
	omit       = "omit"
)

// MarkerOf returns the marker of typ. ok is false for a type with no @go imex mark,
// which has no file.
func MarkerOf(typ resolution.Type) (m Marker, ok bool) {
	arg, ok := argOf(typ.Domains, markName)
	return Marker(arg), ok
}

// Omits reports whether f declares `@go imex omit`, so it stays in the Core.
func Omits(f resolution.Field) bool {
	arg, _ := argOf(f.Domains, markName)
	return arg == omit
}

// Encoded reports whether the JSON of a stored record holds f. The codec or the JSON
// can omit a field, and then no file holds it.
func Encoded(f resolution.Field) bool {
	codec, _ := argOf(f.Domains, "marshal")
	wire, _ := argOf(f.Domains, "wire")
	return codec != omit && wire != omit
}

// Places returns the wire name of every field of typ that holds a Gorp reference to
// where the record sits, such as its group. A file leaves these out, and keeps a
// reference of kind use, such as a channel. For a union, these are the fields of its
// variants.
func Places(typ resolution.Type, table *resolution.Table) []string {
	var fields []resolution.Field
	if form, ok := typ.Form.(resolution.UnionForm); ok {
		for _, v := range form.Variants {
			fields = append(
				fields, resolution.UnifiedVariantFields(typ, v, table)...,
			)
		}
	} else {
		fields = resolution.UnifiedFields(typ, table)
	}
	var (
		names []string
		seen  = make(set.Set[string])
	)
	for _, f := range fields {
		name := casing.FieldSnake(f.Name)
		if ref.Declares(f) && !ref.IsUse(f) && !seen.Contains(name) {
			seen.Add(name)
			names = append(names, name)
		}
	}
	return names
}

// argOf returns the first argument of the expression name in the Go domain of domains,
// or "" when it has none. ok is false when there is no such expression.
func argOf(
	domains map[string]resolution.Domain,
	name string,
) (arg string, ok bool) {
	expr, ok := domains[domainName].Expressions.Find(name)
	if !ok || len(expr.Values) == 0 {
		return "", ok
	}
	v := expr.Values[0]
	if v.IdentValue != "" {
		return v.IdentValue, true
	}
	return v.StringValue, true
}
