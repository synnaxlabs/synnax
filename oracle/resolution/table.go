// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package resolution holds the resolved form of Oracle schemas: types, fields, domains,
// and the table that looks up types by qualified name. The analyzer fills the table and
// the plugins read it.
package resolution

import (
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

type Table struct {
	Imports   set.Set[string]
	redirects map[string]string
	Types     []Type
	// Constants are the constants that the schemas declare, in order.
	Constants []Constant
}

func NewTable() *Table {
	t := &Table{
		Types:     make([]Type, 0),
		Imports:   make(set.Set[string]),
		redirects: make(map[string]string),
	}
	t.registerBuiltins()
	return t
}

func (t *Table) registerBuiltins() {
	primitives := []string{
		"int8", "int16", "int32", "int64",
		"uint8", "uint12", "uint16", "uint20", "uint32", "uint64",
		"float32", "float64",
		"bool", "string", "uuid",
		"record", "bytes", "color", "any",
	}
	for _, name := range primitives {
		t.Types = append(t.Types, Type{
			Name:          name,
			QualifiedName: name,
			Form:          PrimitiveForm{Name: name},
		})
	}
	t.Types = append(t.Types, Type{
		Name:          "Array",
		QualifiedName: "Array",
		Form:          BuiltinGenericForm{Name: "Array", Arity: 1},
	})
	t.Types = append(t.Types, Type{
		Name:          "Map",
		QualifiedName: "Map",
		Form:          BuiltinGenericForm{Name: "Map", Arity: 2},
	})
}

func (t *Table) Get(qualifiedName string) (Type, bool) {
	return lo.Find(t.Types, func(typ Type) bool {
		return typ.QualifiedName == qualifiedName
	})
}

func (t *Table) MustGet(qualifiedName string) Type {
	typ, ok := t.Get(qualifiedName)
	if !ok {
		panic("type not found: " + qualifiedName)
	}
	return typ
}

func (t *Table) Add(typ Type) error {
	if _, ok := t.Get(typ.QualifiedName); ok {
		return errors.Newf("duplicate type: %s", typ.QualifiedName)
	}
	t.Types = append(t.Types, typ)
	return nil
}

// Redirect makes Lookup resolve the qualified name from, which the table holds no type
// for, to the type named to.
func (t *Table) Redirect(from, to string) { t.redirects[from] = to }

// Lookup returns the type that namespace declares or redirects under name, or the
// built-in type of that name. It never binds a type that another namespace declares.
func (t *Table) Lookup(namespace, name string) (Type, bool) {
	qname := namespace + "." + name
	if typ, ok := t.Get(qname); ok {
		return typ, true
	}
	if to, ok := t.redirects[qname]; ok {
		return t.Get(to)
	}
	return t.Get(name)
}

func (t *Table) TypesInNamespace(ns string) []Type {
	return lo.Filter(t.Types, func(typ Type, _ int) bool {
		return typ.Namespace == ns
	})
}

func (t *Table) TypesWithDomain(domain string) []Type {
	return lo.Filter(t.Types, func(typ Type, _ int) bool {
		_, ok := typ.Domains[domain]
		return ok
	})
}

// StructTypes returns every generatable struct type. Synthetic structs (inline union
// variant payloads) are excluded; resolve them via Get or enumerate them with
// SyntheticStructTypes.
func (t *Table) StructTypes() []Type {
	return lo.Filter(t.Types, func(typ Type, _ int) bool {
		_, ok := typ.Form.(StructForm)
		return ok && !typ.Synthetic
	})
}

// SyntheticStructTypes returns analyzer-fabricated struct types (inline union variant
// payloads). Most generators flatten these into the variant member; the pb plugin
// generates standalone messages for them because protobuf's oneof members must
// reference a named message.
func (t *Table) SyntheticStructTypes() []Type {
	return lo.Filter(t.Types, func(typ Type, _ int) bool {
		_, ok := typ.Form.(StructForm)
		return ok && typ.Synthetic
	})
}

func (t *Table) EnumTypes() []Type {
	return lo.Filter(t.Types, func(typ Type, _ int) bool {
		_, ok := typ.Form.(EnumForm)
		return ok
	})
}

func (t *Table) AliasTypes() []Type {
	return lo.Filter(t.Types, func(typ Type, _ int) bool {
		_, ok := typ.Form.(AliasForm)
		return ok
	})
}

func (t *Table) DistinctTypes() []Type {
	return lo.Filter(t.Types, func(typ Type, _ int) bool {
		_, ok := typ.Form.(DistinctForm)
		return ok
	})
}

func (t *Table) UnionTypes() []Type {
	return lo.Filter(t.Types, func(typ Type, _ int) bool {
		_, ok := typ.Form.(UnionForm)
		return ok
	})
}

func (t *Table) MarkImported(path string) { t.Imports.Add(path) }

func (t *Table) IsImported(path string) bool { return t.Imports.Contains(path) }

func (t *Table) TopologicalSort(types []Type) []Type {
	if len(types) <= 1 {
		return types
	}

	dependencies := t.dependenciesWithin(types)

	// Kahn's algorithm: inDegree[A] = count of types A depends on
	inDegree := make(map[string]int, len(types))
	for qname := range dependencies {
		inDegree[qname] = len(dependencies[qname])
	}

	// Iterate over the slice, not the map, to keep the declaration order.
	var queue []string
	for _, typ := range types {
		if inDegree[typ.QualifiedName] == 0 {
			queue = append(queue, typ.QualifiedName)
		}
	}

	var sorted []string
	for len(queue) > 0 {
		qname := queue[0]
		queue = queue[1:]
		sorted = append(sorted, qname)

		for _, typ := range types {
			deps := dependencies[typ.QualifiedName]
			if slices.Contains(deps, qname) {
				inDegree[typ.QualifiedName]--
				if inDegree[typ.QualifiedName] == 0 {
					queue = append(queue, typ.QualifiedName)
				}
			}
		}
	}

	typeMap := make(map[string]Type, len(types))
	for _, typ := range types {
		typeMap[typ.QualifiedName] = typ
	}

	result := make([]Type, 0, len(types))
	sortedSet := make(set.Set[string], len(sorted))
	for _, qname := range sorted {
		result = append(result, typeMap[qname])
		sortedSet.Add(qname)
	}

	// If there was a cycle, append remaining types in their original order. This
	// ensures non-cyclic dependencies come first, and cyclic types are appended at the
	// end in declaration order.
	if len(sorted) != len(types) {
		for _, typ := range types {
			if !sortedSet.Contains(typ.QualifiedName) {
				result = append(result, typ)
			}
		}
	}

	return result
}

// dependenciesWithin returns the dependencies of each of types on the others, by
// qualified name.
func (t *Table) dependenciesWithin(types []Type) map[string][]string {
	inSet := make(set.Set[string], len(types))
	for _, typ := range types {
		inSet.Add(typ.QualifiedName)
	}
	dependencies := make(map[string][]string, len(types))
	for _, typ := range types {
		var filtered []string
		for _, dep := range t.collectDependencies(typ) {
			if inSet.Contains(dep) && dep != typ.QualifiedName {
				filtered = append(filtered, dep)
			}
		}
		dependencies[typ.QualifiedName] = filtered
	}
	return dependencies
}

func (t *Table) collectDependencies(typ Type) []string {
	var deps []string
	seen := make(set.Set[string])

	var addDep func(ref TypeRef)
	addDep = func(ref TypeRef) {
		if ref.Name == "" || ref.IsTypeParam() {
			return
		}
		if IsPrimitive(ref.Name) || ref.Name == "Array" || ref.Name == "Map" {
			for _, arg := range ref.TypeArgs {
				addDep(arg)
			}
			return
		}
		resolved, ok := t.Get(ref.Name)
		if !ok {
			resolved, ok = t.Lookup(typ.Namespace, ref.Name)
		}
		if ok {
			if !seen.Contains(resolved.QualifiedName) {
				seen.Add(resolved.QualifiedName)
				deps = append(deps, resolved.QualifiedName)
			}
		}
		for _, arg := range ref.TypeArgs {
			addDep(arg)
		}
	}

	for _, ref := range t.directRefs(typ) {
		addDep(ref)
	}
	return deps
}

// directRefs returns the type references in the declaration of typ, with the
// references of the payload of each inline variant.
func (t *Table) directRefs(typ Type) []TypeRef {
	var refs []TypeRef
	add := func(r ...TypeRef) { refs = append(refs, r...) }
	switch form := typ.Form.(type) {
	case StructForm:
		add(form.Extends...)
		for _, field := range UnifiedFields(typ, t) {
			add(field.Type)
		}
	case AliasForm:
		add(form.Target)
	case DistinctForm:
		add(form.Base)
	case UnionForm:
		add(form.Extends...)
		if form.BorrowsEnum() {
			add(form.Enum)
		}
		for _, variant := range form.Variants {
			add(variant.Type)
			if !variant.Inline {
				continue
			}
			// An inline variant's synthetic payload struct is flattened into the
			// union member rather than emitted as a standalone type, so the union
			// must inherit the payload's own dependencies (the mixins it extends and
			// its field types) to be ordered after them.
			add(t.payloadRefs(typ.Namespace, variant.Type.Name)...)
		}
	case EnumForm:
		add(form.Extends...)
		if form.Narrows() {
			add(form.Superset)
		}
	}
	return refs
}

// payloadRefs returns the references that the struct name, the payload of an inline
// variant, extends or holds in its fields.
func (t *Table) payloadRefs(namespace, name string) []TypeRef {
	payload, ok := t.Get(name)
	if !ok {
		payload, ok = t.Lookup(namespace, name)
	}
	if !ok {
		return nil
	}
	sf, ok := payload.Form.(StructForm)
	if !ok {
		return nil
	}
	refs := slices.Clone(sf.Extends)
	for _, field := range sf.Fields {
		refs = append(refs, field.Type)
	}
	return refs
}
