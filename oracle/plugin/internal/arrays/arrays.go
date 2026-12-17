// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package arrays answers array-shape questions about type references, chasing
// aliases and distinct bases. The .proto emitter and every protobuf translator
// derive wrapper-message names through this one package so they cannot drift.
package arrays

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/plugin/pb/instance"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/set"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// IsArray reports whether the reference denotes an array, through aliases and
// distinct bases.
func IsArray(typeRef resolution.TypeRef, table *resolution.Table) bool {
	if typeRef.Name == "Array" {
		return true
	}
	resolved, ok := typeRef.Resolve(table)
	if !ok {
		return false
	}
	switch form := resolved.Form.(type) {
	case resolution.BuiltinGenericForm:
		return form.Name == "Array"
	case resolution.AliasForm:
		return IsArray(form.Target, table)
	case resolution.DistinctForm:
		return IsArray(form.Base, table)
	default:
		return false
	}
}

// ElementType returns the array's element reference, through aliases and
// distinct bases. A generic alias or distinct type passes its type arguments on.
func ElementType(
	typeRef resolution.TypeRef,
	table *resolution.Table,
) (resolution.TypeRef, bool) {
	if typeRef.Name == "Array" && len(typeRef.TypeArgs) > 0 {
		return typeRef.TypeArgs[0], true
	}
	resolved, ok := typeRef.Resolve(table)
	if !ok {
		return resolution.TypeRef{}, false
	}
	switch form := resolved.Form.(type) {
	case resolution.BuiltinGenericForm:
		if form.Name == "Array" && len(typeRef.TypeArgs) > 0 {
			return typeRef.TypeArgs[0], true
		}
		return resolution.TypeRef{}, false
	case resolution.AliasForm:
		return ElementType(substitute(form.Target, form.TypeParams, typeRef), table)
	case resolution.DistinctForm:
		return ElementType(substitute(form.Base, form.TypeParams, typeRef), table)
	default:
		return resolution.TypeRef{}, false
	}
}

// substitute replaces the type parameters in target with the type arguments of ref.
func substitute(
	target resolution.TypeRef,
	params []resolution.TypeParam,
	ref resolution.TypeRef,
) resolution.TypeRef {
	return resolution.SubstituteTypeRef(
		target,
		resolution.TypeArgMap(params, ref.TypeArgs),
	)
}

// Size returns the declared fixed size, or nil for a dynamic array.
func Size(typeRef resolution.TypeRef, table *resolution.Table) *int64 {
	if typeRef.Name == "Array" && typeRef.ArraySize != nil {
		return typeRef.ArraySize
	}
	resolved, ok := typeRef.Resolve(table)
	if !ok {
		return nil
	}
	switch form := resolved.Form.(type) {
	case resolution.AliasForm:
		return Size(form.Target, table)
	case resolution.DistinctForm:
		return Size(form.Base, table)
	default:
		return nil
	}
}

// Wrapped returns the array a distinct type wraps, through aliases of its base. ok is
// false when the distinct type does not wrap an array.
func Wrapped(
	form resolution.DistinctForm,
	table *resolution.Table,
) (resolution.TypeRef, bool) {
	base := form.Base
	if _, target, ok := resolution.Dealias(base, table); ok {
		base = target
	}
	return base, base.Name == "Array" && len(base.TypeArgs) > 0
}

// IsFixedSizeUint8 reports whether the reference is a fixed-size uint8 array,
// which protobuf carries as bytes.
func IsFixedSizeUint8(typeRef resolution.TypeRef, table *resolution.Table) bool {
	if Size(typeRef, table) == nil {
		return false
	}
	elemType, ok := ElementType(typeRef, table)
	if !ok {
		return false
	}
	resolved, ok := elemType.Resolve(table)
	if !ok {
		return elemType.Name == "uint8"
	}
	if prim, ok := resolved.Form.(resolution.PrimitiveForm); ok {
		return prim.Name == "uint8"
	}
	return false
}

// IsNested reports whether the reference is an array of arrays.
func IsNested(typeRef resolution.TypeRef, table *resolution.Table) bool {
	if !IsArray(typeRef, table) {
		return false
	}
	elemType, ok := ElementType(typeRef, table)
	if !ok {
		return false
	}
	return IsArray(elemType, table)
}

// OptionalWrapperName derives the wrapper message name for an optional list in
// namespace (e.g. "Label" -> "LabelList"), distinct from the nested-array "Wrapper"
// suffix. An element from another namespace takes that namespace's name first, so
// rack.Key is RackKeyList. A generic use takes its message name, so filter.Set<uuid> is
// UuidSetList.
func OptionalWrapperName(
	typeRef resolution.TypeRef,
	namespace string,
	table *resolution.Table,
) string {
	elemType, ok := ElementType(typeRef, table)
	if !ok {
		return "ListWrapper"
	}
	if inst, ok := instance.Of(elemType, namespace, table); ok {
		return inst.Name + "List"
	}
	if resolved, ok := elemType.Resolve(table); ok {
		name := lo.PascalCase(resolved.Name) + "List"
		if resolved.Namespace == "" || resolved.Namespace == namespace {
			return name
		}
		return lo.PascalCase(resolved.Namespace) + name
	}
	if resolution.IsPrimitive(elemType.Name) {
		return cases.Title(language.English).String(elemType.Name) + "List"
	}
	return "ListWrapper"
}

// NestedWrapperName derives the wrapper message name for a nested array's inner list
// in namespace. An inner list with no name of its own takes its element's name, so
// float64[][] is Float64ArrayWrapper. Element and list names follow
// OptionalWrapperName: rack.Key[][] is RackKeyArrayWrapper from another namespace, and
// filter.Set<uuid>[][] is UuidSetArrayWrapper.
func NestedWrapperName(
	typeRef resolution.TypeRef,
	namespace string,
	table *resolution.Table,
) string {
	elemType, ok := ElementType(typeRef, table)
	if !ok {
		return "ArrayWrapper"
	}
	resolved, ok := namedList(elemType, table)
	if !ok {
		if resolution.IsPrimitive(elemType.Name) {
			return cases.Title(language.English).String(elemType.Name) + "Array"
		}
		return "ArrayWrapper"
	}
	if _, ok := resolved.Form.(resolution.BuiltinGenericForm); !ok {
		return qualifiedName(resolved, namespace) + "Wrapper"
	}
	innerElem, ok := ElementType(elemType, table)
	if !ok {
		return "ArrayWrapper"
	}
	if name, ok := elementName(innerElem, namespace, table); ok {
		return name + "ArrayWrapper"
	}
	return "ArrayWrapper"
}

// namedList follows ref through aliases of other named types, so an alias names the
// same list as its target. An alias of an anonymous array names the list itself.
func namedList(
	ref resolution.TypeRef,
	table *resolution.Table,
) (resolution.Type, bool) {
	resolved, ok := ref.Resolve(table)
	if !ok {
		return resolution.Type{}, false
	}
	visited := set.New(resolved.QualifiedName)
	for {
		form, isAlias := resolved.Form.(resolution.AliasForm)
		if !isAlias {
			return resolved, true
		}
		target, found := form.Target.Resolve(table)
		if !found || visited.Contains(target.QualifiedName) {
			return resolved, true
		}
		if _, generic := target.Form.(resolution.BuiltinGenericForm); generic {
			return resolved, true
		}
		visited.Add(target.QualifiedName)
		resolved = target
	}
}

// elementName names an array element for a wrapper message in namespace. An anonymous
// array takes its own element's name with an Array suffix, so float64[] is
// Float64Array.
func elementName(
	ref resolution.TypeRef,
	namespace string,
	table *resolution.Table,
) (string, bool) {
	if inst, ok := instance.Of(ref, namespace, table); ok {
		return inst.Name, true
	}
	resolved, target, ok := resolution.Dealias(ref, table)
	if !ok {
		if resolution.IsPrimitive(ref.Name) {
			return cases.Title(language.English).String(ref.Name), true
		}
		return "", false
	}
	ref = target
	if form, ok := resolved.Form.(resolution.BuiltinGenericForm); ok &&
		form.Name == "Array" {
		inner, ok := ElementType(ref, table)
		if !ok {
			return "", false
		}
		name, ok := elementName(inner, namespace, table)
		return name + "Array", ok
	}
	return qualifiedName(resolved, namespace), true
}

// qualifiedName returns the type's name in Pascal case, with its namespace first when
// it comes from another namespace.
func qualifiedName(t resolution.Type, namespace string) string {
	name := lo.PascalCase(t.Name)
	if t.Namespace == "" || t.Namespace == namespace {
		return name
	}
	return lo.PascalCase(t.Namespace) + name
}
