// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package schemadiff compares type shapes between two resolution tables. The comparison
// is transitive: a type whose own declaration is untouched but whose referenced types
// changed shape counts as changed. It drives migration bump detection and the
// define-vs-alias split in versioned type packages.
package schemadiff

import (
	"slices"

	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/set"
)

// SchemasEqual returns true if two types have the same data shape. It compares field
// names, order, types, and optionality recursively through the type graph.
func SchemasEqual(
	oldType, newType resolution.Type,
	oldTable, newTable *resolution.Table,
) bool {
	return typesEqual(oldType, newType, oldTable, newTable, make(set.Set[string]))
}

func typesEqual(
	old, next resolution.Type,
	oldTable, newTable *resolution.Table,
	visiting set.Set[string],
) bool {
	if visiting.Contains(old.QualifiedName) {
		return true
	}
	visiting.Add(old.QualifiedName)
	defer visiting.Remove(old.QualifiedName)

	switch oldForm := old.Form.(type) {
	case resolution.StructForm:
		newForm, ok := next.Form.(resolution.StructForm)
		return ok && structsEqual(oldForm, newForm, oldTable, newTable, visiting)
	case resolution.EnumForm:
		newForm, ok := next.Form.(resolution.EnumForm)
		return ok && enumsEqual(oldForm, newForm)
	case resolution.AliasForm:
		newForm, ok := next.Form.(resolution.AliasForm)
		return ok &&
			refsEqual(oldForm.Target, newForm.Target, oldTable, newTable, visiting)
	case resolution.DistinctForm:
		newForm, ok := next.Form.(resolution.DistinctForm)
		return ok && refsEqual(oldForm.Base, newForm.Base, oldTable, newTable, visiting)
	case resolution.UnionForm:
		newForm, ok := next.Form.(resolution.UnionForm)
		return ok && unionsEqual(oldForm, newForm, oldTable, newTable, visiting)
	case resolution.PrimitiveForm:
		newForm, ok := next.Form.(resolution.PrimitiveForm)
		return ok && oldForm.Name == newForm.Name
	case resolution.BuiltinGenericForm:
		newForm, ok := next.Form.(resolution.BuiltinGenericForm)
		return ok && oldForm.Name == newForm.Name
	default:
		return false
	}
}

func structsEqual(
	oldForm, newForm resolution.StructForm,
	oldTable, newTable *resolution.Table,
	visiting set.Set[string],
) bool {
	// Omitted fields are memory-only: their types never reach the stored shape, so only
	// persisted fields compare. A field flipping between persisted and omitted surfaces
	// as an add/remove here.
	oldFields := PersistedFields(oldForm.Fields)
	newFields := PersistedFields(newForm.Fields)
	if len(oldFields) != len(newFields) ||
		len(oldForm.Extends) != len(newForm.Extends) ||
		!droppedEqual(
			oldForm, newForm, oldForm.Extends, newForm.Extends, oldTable, newTable,
		) {
		return false
	}
	for i := range oldFields {
		of, nf := oldFields[i], newFields[i]
		if of.Name != nf.Name || of.Optional != nf.Optional {
			return false
		}
		if !refsEqual(of.Type, nf.Type, oldTable, newTable, visiting) {
			return false
		}
		if domain.GetStringFromField(of, "go", "marshal") !=
			domain.GetStringFromField(nf, "go", "marshal") {
			return false
		}
	}
	for i := range oldForm.Extends {
		if !refsEqual(
			oldForm.Extends[i],
			newForm.Extends[i],
			oldTable,
			newTable,
			visiting,
		) {
			return false
		}
	}
	return true
}

func enumsEqual(oldForm, newForm resolution.EnumForm) bool {
	if oldForm.IsIntEnum != newForm.IsIntEnum {
		return false
	}
	// Enum value adds, removes, and renames are wire-format-compatible: the underlying
	// representation is the string (or int) itself, and old records still deserialize
	// into the underlying type even when their stored value is no longer a named
	// constant. The only enum delta that breaks wire format is renumbering an int enum
	// — a name that exists in both versions assigned a different integer. Anything else
	// is purely a source-level / application-semantic change and must not propagate
	// through field references as a structural type change.
	if oldForm.IsIntEnum {
		newByName := make(map[string]int64, len(newForm.Values))
		for _, v := range newForm.Values {
			newByName[v.Name] = v.IntValue()
		}
		for _, ov := range oldForm.Values {
			if newVal, exists := newByName[ov.Name]; exists &&
				newVal != ov.IntValue() {
				return false
			}
		}
	}
	return true
}

func unionsEqual(
	oldForm, newForm resolution.UnionForm,
	oldTable, newTable *resolution.Table,
	visiting set.Set[string],
) bool {
	if oldForm.Discriminator != newForm.Discriminator ||
		len(oldForm.Variants) != len(newForm.Variants) ||
		len(oldForm.Extends) != len(newForm.Extends) ||
		oldForm.BorrowsEnum() != newForm.BorrowsEnum() {
		return false
	}
	if oldForm.BorrowsEnum() &&
		!refsEqual(oldForm.Enum, newForm.Enum, oldTable, newTable, visiting) {
		return false
	}
	for i := range oldForm.Variants {
		ov, nv := oldForm.Variants[i], newForm.Variants[i]
		if ov.Name != nv.Name || ov.Inline != nv.Inline {
			return false
		}
		if !refsEqual(ov.Type, nv.Type, oldTable, newTable, visiting) {
			return false
		}
	}
	for i := range oldForm.Extends {
		if !refsEqual(
			oldForm.Extends[i],
			newForm.Extends[i],
			oldTable,
			newTable,
			visiting,
		) {
			return false
		}
	}
	return true
}

// PersistedFields returns the fields that contribute to a type's stored shape: those
// without a @go marshal omit directive.
func PersistedFields(fields []resolution.Field) []resolution.Field {
	out := make([]resolution.Field, 0, len(fields))
	for _, f := range fields {
		if domain.GetStringFromField(f, "go", "marshal") == "omit" {
			continue
		}
		out = append(out, f)
	}
	return out
}

func refsEqual(
	old, next resolution.TypeRef,
	oldTable, newTable *resolution.Table,
	visiting set.Set[string],
) bool {
	return refsMatch(old, next, oldTable, newTable, func(o, n resolution.Type) bool {
		return typesEqual(o, n, oldTable, newTable, visiting)
	})
}

// refsMatch reports whether old and next have matching type arguments and array
// sizes, and whether same holds for the types they resolve to. Two refs that do not
// resolve match by name.
func refsMatch(
	old, next resolution.TypeRef,
	oldTable, newTable *resolution.Table,
	same func(old, next resolution.Type) bool,
) bool {
	if len(old.TypeArgs) != len(next.TypeArgs) {
		return false
	}
	for i := range old.TypeArgs {
		if !refsMatch(old.TypeArgs[i], next.TypeArgs[i], oldTable, newTable, same) {
			return false
		}
	}
	oldHasSize, newHasSize := old.ArraySize != nil, next.ArraySize != nil
	if oldHasSize != newHasSize || (oldHasSize && *old.ArraySize != *next.ArraySize) {
		return false
	}
	oldResolved, oldOk := old.Resolve(oldTable)
	newResolved, newOk := next.Resolve(newTable)
	if oldOk != newOk {
		return false
	}
	if !oldOk {
		return old.Name == next.Name
	}
	return same(oldResolved, newResolved)
}

type TypeChangeKind int

const (
	TypeUnchanged         TypeChangeKind = iota
	TypeChanged                          // fields added/removed/modified
	TypeDescendantChanged                // own fields unchanged, nested type changed
)

type TypeDiff struct {
	QualifiedName string
	Kind          TypeChangeKind
}

// SchemaDiff walks old and new entry types and produces a TypeDiff for every
// Oracle-defined type that changed or has changed descendants. counterpart maps a
// qualified name in oldTable to the name newTable files the same type under; the two
// tables qualify types by version, so they never agree on a name.
func SchemaDiff(
	oldEntry, newEntry resolution.Type,
	oldTable, newTable *resolution.Table,
	counterpart func(string) string,
) map[string]TypeDiff {
	result := make(map[string]TypeDiff)
	diffWalk(
		oldEntry, newEntry, oldTable, newTable, counterpart, result,
		make(set.Set[string]),
	)
	return result
}

func diffWalk(
	old, next resolution.Type,
	oldTable, newTable *resolution.Table,
	counterpart func(string) string,
	result map[string]TypeDiff,
	visiting set.Set[string],
) TypeChangeKind {
	if visiting.Contains(old.QualifiedName) {
		return TypeUnchanged
	}
	if existing, ok := result[old.QualifiedName]; ok {
		return existing.Kind
	}
	visiting.Add(old.QualifiedName)
	defer visiting.Remove(old.QualifiedName)

	switch oldForm := old.Form.(type) {
	case resolution.AliasForm:
		return diffWrapped(
			old,
			next,
			oldForm.Target,
			oldTable,
			newTable,
			counterpart,
			result,
			visiting,
		)
	case resolution.DistinctForm:
		return diffWrapped(
			old,
			next,
			oldForm.Base,
			oldTable,
			newTable,
			counterpart,
			result,
			visiting,
		)
	case resolution.UnionForm:
		if _, ok := next.Form.(resolution.UnionForm); ok {
			return diffUnion(
				old, next, oldForm, oldTable, newTable, counterpart, result, visiting,
			)
		}
	}

	return diffStruct(
		old,
		next,
		oldTable,
		newTable,
		counterpart,
		result,
		visiting,
	)
}

// diffStruct records old as changed when its own fields or its list of bases changed,
// or as descendant-changed when a type its persisted fields or bases reference changed.
// When old or next is not a struct, it compares them with typesEqual.
func diffStruct(
	old, next resolution.Type,
	oldTable, newTable *resolution.Table,
	counterpart func(string) string,
	result map[string]TypeDiff,
	visiting set.Set[string],
) TypeChangeKind {
	oldStruct, oldOk := old.Form.(resolution.StructForm)
	newStruct, newOk := next.Form.(resolution.StructForm)
	if !oldOk || !newOk {
		if !typesEqual(old, next, oldTable, newTable, make(set.Set[string])) {
			result[old.QualifiedName] = TypeDiff{
				QualifiedName: old.QualifiedName,
				Kind:          TypeChanged,
			}
			return TypeChanged
		}
		return TypeUnchanged
	}

	selfChanged := structFieldsChanged(
		oldStruct,
		newStruct,
		oldStruct.Extends,
		newStruct.Extends,
		oldTable,
		newTable,
		func(qn string) string { return qn },
	) || !refsListIdentityEqual(
		oldStruct.Extends, newStruct.Extends, oldTable, newTable, counterpart,
	) || !typeParamsEqual(old, next, oldTable, newTable)

	hasDescendantChange := false
	for _, f := range PersistedFields(oldStruct.Fields) {
		if diffRefWalk(
			f.Type, oldTable, newTable, counterpart, result, visiting,
		) != TypeUnchanged {
			hasDescendantChange = true
		}
	}
	for _, ext := range oldStruct.Extends {
		if diffRefWalk(
			ext, oldTable, newTable, counterpart, result, visiting,
		) != TypeUnchanged {
			hasDescendantChange = true
		}
	}

	if selfChanged {
		result[old.QualifiedName] = TypeDiff{
			QualifiedName: old.QualifiedName,
			Kind:          TypeChanged,
		}
		return TypeChanged
	}
	if hasDescendantChange {
		result[old.QualifiedName] = TypeDiff{
			QualifiedName: old.QualifiedName,
			Kind:          TypeDescendantChanged,
		}
		return TypeDescendantChanged
	}
	return TypeUnchanged
}

// diffWrapped records old as changed when its type parameters changed, or as
// descendant-changed when the type it wraps through target changed.
func diffWrapped(
	old, next resolution.Type,
	target resolution.TypeRef,
	oldTable, newTable *resolution.Table,
	counterpart func(string) string,
	result map[string]TypeDiff,
	visiting set.Set[string],
) TypeChangeKind {
	descendantChanged := diffRefWalk(
		target,
		oldTable,
		newTable,
		counterpart,
		result,
		visiting,
	) != TypeUnchanged
	if !typeParamsEqual(old, next, oldTable, newTable) {
		result[old.QualifiedName] = TypeDiff{
			QualifiedName: old.QualifiedName,
			Kind:          TypeChanged,
		}
		return TypeChanged
	}
	if !descendantChanged {
		return TypeUnchanged
	}
	result[old.QualifiedName] = TypeDiff{
		QualifiedName: old.QualifiedName,
		Kind:          TypeDescendantChanged,
	}
	return TypeDescendantChanged
}

// diffUnion walks a union's bases and variant payloads, so a type that changed inside
// a variant gets its own diff entry.
func diffUnion(
	old, next resolution.Type,
	form resolution.UnionForm,
	oldTable, newTable *resolution.Table,
	counterpart func(string) string,
	result map[string]TypeDiff,
	visiting set.Set[string],
) TypeChangeKind {
	refs := slices.Clone(form.Extends)
	for _, v := range form.Variants {
		refs = append(refs, v.Type)
	}
	hasDescendantChange := false
	for _, ref := range refs {
		if diffRefWalk(
			ref, oldTable, newTable, counterpart, result, visiting,
		) != TypeUnchanged {
			hasDescendantChange = true
		}
	}
	kind := TypeUnchanged
	if unionShapeChanged(form, next, oldTable, newTable, counterpart) {
		kind = TypeChanged
	} else if hasDescendantChange {
		kind = TypeDescendantChanged
	}
	if kind != TypeUnchanged {
		result[old.QualifiedName] = TypeDiff{
			QualifiedName: old.QualifiedName,
			Kind:          kind,
		}
	}
	return kind
}

// unionShapeChanged reports whether a union's own shape changed: its discriminator,
// variants, bases, or the fields of an inline variant. A type the union references
// still matches when the new version redeclares it, since a change inside that type is
// a descendant change.
func unionShapeChanged(
	old resolution.UnionForm,
	newType resolution.Type,
	oldTable, newTable *resolution.Table,
	counterpart func(string) string,
) bool {
	next, ok := newType.Form.(resolution.UnionForm)
	if !ok || old.Discriminator != next.Discriminator ||
		len(old.Variants) != len(next.Variants) ||
		!refsListIdentityEqual(
			old.Extends,
			next.Extends,
			oldTable,
			newTable,
			counterpart,
		) {
		return true
	}
	for i, ov := range old.Variants {
		nv := next.Variants[i]
		if ov.Name != nv.Name || ov.Inline != nv.Inline {
			return true
		}
		if !ov.Inline {
			if !refsIdentityEqual(ov.Type, nv.Type, oldTable, newTable, counterpart) {
				return true
			}
			continue
		}
		op, oOk := ov.Type.Resolve(oldTable)
		np, nOk := nv.Type.Resolve(newTable)
		if !oOk || !nOk {
			return oOk != nOk
		}
		of, oOk := op.Form.(resolution.StructForm)
		nf, nOk := np.Form.(resolution.StructForm)
		if !oOk || !nOk ||
			!refsListIdentityEqual(
				of.Extends,
				nf.Extends,
				oldTable,
				newTable,
				counterpart,
			) ||
			structFieldsChanged(
				of,
				nf,
				slices.Concat(old.Extends, of.Extends),
				slices.Concat(next.Extends, nf.Extends),
				oldTable,
				newTable,
				counterpart,
			) {
			return true
		}
	}
	return false
}

func refsListIdentityEqual(
	old, next []resolution.TypeRef,
	oldTable, newTable *resolution.Table,
	counterpart func(string) string,
) bool {
	if len(old) != len(next) {
		return false
	}
	for i := range old {
		if !refsIdentityEqual(old[i], next[i], oldTable, newTable, counterpart) {
			return false
		}
	}
	return true
}

// structFieldsChanged reports whether the persisted fields of old and next differ.
// oldBases and newBases are the types each struct inherits fields from.
func structFieldsChanged(
	old, next resolution.StructForm,
	oldBases, newBases []resolution.TypeRef,
	oldTable, newTable *resolution.Table,
	counterpart func(string) string,
) bool {
	oldFields, newFields := PersistedFields(old.Fields), PersistedFields(next.Fields)
	if len(oldFields) != len(newFields) ||
		!droppedEqual(old, next, oldBases, newBases, oldTable, newTable) {
		return true
	}
	for i := range oldFields {
		if oldFields[i].Name != newFields[i].Name {
			return true
		}
	}
	newByName := make(map[string]resolution.Field, len(newFields))
	for _, f := range newFields {
		newByName[f.Name] = f
	}
	for _, of := range oldFields {
		nf, exists := newByName[of.Name]
		if !exists ||
			of.Optional != nf.Optional ||
			!refsIdentityEqual(of.Type, nf.Type, oldTable, newTable, counterpart) ||
			domain.GetStringFromField(of, "go", "marshal") !=
				domain.GetStringFromField(nf, "go", "marshal") {
			return true
		}
	}
	return false
}

// droppedEqual reports whether old and next drop the same persisted fields from the
// bases they inherit from.
func droppedEqual(
	old, next resolution.StructForm,
	oldBases, newBases []resolution.TypeRef,
	oldTable, newTable *resolution.Table,
) bool {
	return droppedFields(old, oldBases, oldTable).
		Equal(droppedFields(next, newBases, newTable))
}

// droppedFields returns the names of the persisted base fields that form drops and does
// not declare again. A dropped memory-only field, or one the struct declares again,
// leaves the stored shape as it was.
func droppedFields(
	form resolution.StructForm,
	bases []resolution.TypeRef,
	table *resolution.Table,
) set.Set[string] {
	persisted := make(set.Set[string])
	for _, ext := range bases {
		parent, _, ok := resolution.Dealias(ext, table)
		if !ok {
			continue
		}
		for _, f := range PersistedFields(resolution.UnifiedFields(parent, table)) {
			persisted.Add(f.Name)
		}
	}
	dropped := make(set.Set[string])
	for _, name := range form.OmittedFields {
		if _, declared := form.Field(name); !declared && persisted.Contains(name) {
			dropped.Add(name)
		}
	}
	return dropped
}

// refsIdentityEqual checks if two type references point to the same type by qualified
// name (not deep structural comparison). A new type matches an old one when it is the
// same type or the old type's counterpart.
func refsIdentityEqual(
	old, next resolution.TypeRef,
	oldTable, newTable *resolution.Table,
	counterpart func(string) string,
) bool {
	return refsMatch(old, next, oldTable, newTable, func(o, n resolution.Type) bool {
		return n.QualifiedName == o.QualifiedName ||
			n.QualifiedName == counterpart(o.QualifiedName)
	})
}

func diffRefWalk(
	ref resolution.TypeRef,
	oldTable, newTable *resolution.Table,
	counterpart func(string) string,
	result map[string]TypeDiff,
	visiting set.Set[string],
) TypeChangeKind {
	oldResolved, oldOk := ref.Resolve(oldTable)
	if !oldOk {
		return TypeUnchanged
	}
	newResolved, newOk := newTable.Get(counterpart(oldResolved.QualifiedName))
	if !newOk {
		return TypeUnchanged
	}
	kind := diffWalk(
		oldResolved, newResolved, oldTable, newTable, counterpart, result, visiting,
	)
	for _, arg := range ref.TypeArgs {
		if argKind := diffRefWalk(
			arg,
			oldTable,
			newTable,
			counterpart,
			result,
			visiting,
		); argKind != TypeUnchanged &&
			kind == TypeUnchanged {
			kind = TypeDescendantChanged
		}
	}
	return kind
}
