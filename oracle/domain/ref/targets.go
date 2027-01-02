// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ref

import (
	"slices"

	"github.com/synnaxlabs/oracle/domain/key"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
)

const (
	// IDType is the qualified name of the type that identifies any resource.
	IDType         = "resource.ID"
	resourceDomain = "resource"
	typeExpr       = "type"
	typesExpr      = "types"
)

// Targets finds the resource types that a reference may name.
type Targets struct {
	// byKey maps the qualified name of each resource key type to the resource type it
	// identifies.
	byKey map[string]string
	// conflicts maps a key type that identifies more than one resource type to the
	// second resource type it identifies.
	conflicts map[string]string
	// records maps each resource type to the type of its entries.
	records map[string]resolution.Type
}

// NewTargets returns the Targets of the resources that table holds.
func NewTargets(table *resolution.Table) Targets {
	t := Targets{
		byKey:     make(map[string]string),
		conflicts: make(map[string]string),
		records:   make(map[string]resolution.Type),
	}
	for _, typ := range slices.Concat(table.StructTypes(), table.UnionTypes()) {
		name := resourceType(typ)
		if name == "" {
			continue
		}
		t.records[name] = typ
		fields, _ := resolution.RecordFields(typ, table)
		for _, f := range fields {
			if !key.HasKey(f) {
				continue
			}
			if held, ok := t.byKey[f.Type.Name]; !ok {
				t.byKey[f.Type.Name] = name
			} else if held != name {
				t.conflicts[f.Type.Name] = name
			}
			break
		}
	}
	return t
}

// Of returns the resource types that f, whose @ref holds values of type elem, may name.
// A reference that holds resource IDs names them in its types expression. The error
// says what is wrong with the reference, for a caller that names f.
func (t Targets) Of(f resolution.Field, elem resolution.TypeRef) ([]string, error) {
	types := typesOf(f)
	if elem.Name == IDType {
		if len(types) == 0 {
			return nil, errors.New(
				"needs types to name the resource types it may reference",
			)
		}
		for _, name := range types {
			if _, ok := t.records[name]; !ok {
				return nil, errors.Newf("names unknown resource type %s", name)
			}
		}
		return types, nil
	}
	if len(types) > 0 {
		return nil, errors.New("can name types only when it holds resource IDs")
	}
	target, ok := t.byKey[elem.Name]
	if !ok {
		return nil, errors.Newf("needs the key type of a resource, not %s", elem.Name)
	}
	if other, ok := t.conflicts[elem.Name]; ok {
		return nil, errors.Newf(
			"has key type %s, which identifies both %s and %s",
			elem.Name, target, other,
		)
	}
	return []string{target}, nil
}

// Keyed returns a resource type whose records the type with the qualified name keyType
// identifies. ok is false when it identifies none.
func (t Targets) Keyed(keyType string) (name string, ok bool) {
	name, ok = t.byKey[keyType]
	return name, ok
}

// Record returns the type of the entries of the resource type name, which Of returned.
func (t Targets) Record(name string) resolution.Type { return t.records[name] }

// resourceType returns the name that the @resource type of typ gives, or "".
func resourceType(typ resolution.Type) string {
	e, ok := typ.Domains[resourceDomain].Expressions.Find(typeExpr)
	if !ok || len(e.Values) == 0 {
		return ""
	}
	return textOf(e.Values[0])
}

// typesOf returns the resource types that the types expression of the @ref of f names.
func typesOf(f resolution.Field) []string {
	e, ok := f.Domains[domainName].Expressions.Find(typesExpr)
	if !ok {
		return nil
	}
	types := make([]string, 0, len(e.Values))
	for _, v := range e.Values {
		if name := textOf(v); name != "" {
			types = append(types, name)
		}
	}
	return types
}

func textOf(v resolution.ExpressionValue) string {
	if v.IdentValue != "" {
		return v.IdentValue
	}
	return v.StringValue
}
