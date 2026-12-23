// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package sensitive finds the fields that hold a secret, marked with @sensitive, and
// the
// types that contain one.
package sensitive

import (
	"slices"

	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/set"
)

// IsField reports whether field has the @sensitive mark.
func IsField(field resolution.Field) bool {
	_, ok := field.Domains["sensitive"]
	return ok
}

// InType reports whether typ, a parent of it, or a type that it contains at any depth
// has a sensitive field. A field that typ drops from a parent still counts.
func InType(typ resolution.Type, table *resolution.Table) bool {
	return newFinder(table).inType(typ)
}

// InFields reports whether one of fields is sensitive or contains a sensitive field.
func InFields(fields []resolution.Field, table *resolution.Table) bool {
	return newFinder(table).inFields(fields)
}

// InRef reports whether the type that ref names, or one of its type arguments, contains
// a sensitive field.
func InRef(ref resolution.TypeRef, table *resolution.Table) bool {
	return newFinder(table).inRef(ref)
}

type finder struct {
	table   *resolution.Table
	visited set.Set[string]
}

func newFinder(table *resolution.Table) finder {
	return finder{table: table, visited: make(set.Set[string])}
}

func (f finder) inType(typ resolution.Type) bool {
	if f.visited.Contains(typ.QualifiedName) {
		return false
	}
	f.visited.Add(typ.QualifiedName)
	switch form := typ.Form.(type) {
	case resolution.StructForm:
		return slices.ContainsFunc(form.Extends, f.inRef) || f.inFields(form.Fields)
	case resolution.UnionForm:
		return slices.ContainsFunc(form.Extends, f.inRef) ||
			slices.ContainsFunc(form.Variants, func(v resolution.UnionVariant) bool {
				return f.inRef(v.Type)
			})
	case resolution.AliasForm:
		return f.inRef(form.Target)
	case resolution.DistinctForm:
		return f.inRef(form.Base)
	}
	return false
}

func (f finder) inFields(fields []resolution.Field) bool {
	return slices.ContainsFunc(fields, func(field resolution.Field) bool {
		return IsField(field) || f.inRef(field.Type)
	})
}

func (f finder) inRef(ref resolution.TypeRef) bool {
	if slices.ContainsFunc(ref.TypeArgs, f.inRef) {
		return true
	}
	if param := ref.TypeParam; param != nil {
		return param.Constraint != nil && f.inRef(*param.Constraint) ||
			param.Default != nil && f.inRef(*param.Default)
	}
	typ, ok := ref.Resolve(f.table)
	return ok && f.inType(typ)
}
