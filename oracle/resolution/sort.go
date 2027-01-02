// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolution

import (
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/errors"
)

// Sort is a list order that a field's `@index sorted` mark declares. Each value of a
// mark names a sub-field of a struct field and declares its own order: `@index sorted
// start end` on `time_range` orders by `time_range.start` and by `time_range.end`. On a
// string enum, the values list every member in order, and `@index then` names the text
// field that orders records with the same member.
type Sort struct {
	// Name names the order on the wire: the field name, then the sub-field name, joined
	// by an underscore.
	Name string
	// Path holds the field, then the sub-field if the mark names one.
	Path []Field
	// Type is the type of the value that the order compares.
	Type TypeRef
	// Textual is true when the value is a string, which orders by its lower case.
	Textual bool
	// Rank holds the members of an enum, first to last. It is empty for other orders.
	Rank []EnumValue
	// Then is the textual order of records with the same member, set with Rank.
	Then *Sort
	// Fallback is the text field whose value stands in for an empty value, or nil.
	Fallback *Field
}

// Leaf returns the field whose value the order compares.
func (s Sort) Leaf() Field { return s.Path[len(s.Path)-1] }

// Sorts returns the orders that the `@index sorted` marks of fields declare, in field
// order. fields must hold each field that an `@index then` names. It returns an error
// for a mark that names no sub-field of a struct, that does not list each member of an
// enum, that orders a value that is neither a string nor a number, or that shares its
// field with `@index lookup`, and for an `@index fallback` that joins no two text
// fields.
func Sorts(fields []Field, table *Table) ([]Sort, error) {
	var sorts []Sort
	for _, field := range fields {
		declared, err := fieldSorts(field, table)
		if err != nil {
			return nil, err
		}
		sorts = append(sorts, declared...)
	}
	if err := linkThen(sorts); err != nil {
		return nil, err
	}
	if err := linkFallback(sorts, fields, table); err != nil {
		return nil, err
	}
	return sorts, nil
}

// fieldSorts returns the orders that the `@index sorted` mark of field declares, if it
// has one.
func fieldSorts(field Field, table *Table) ([]Sort, error) {
	dom, ok := field.Domains["index"]
	if !ok {
		return nil, nil
	}
	expr, ok := dom.Expressions.Find("sorted")
	if !ok {
		return nil, nil
	}
	if _, ok := dom.Expressions.Find("lookup"); ok {
		return nil, errors.Newf(
			"%s: a sorted index answers exact matches, so drop @index lookup",
			field.Name,
		)
	}
	if enum, ref, ok := stringEnum(field.Type, table); ok {
		sort, err := enumSort(field, enum, ref, expr)
		if err != nil {
			return nil, err
		}
		return []Sort{sort}, nil
	}
	if len(expr.Values) == 0 {
		sort, err := newSort(Sort{Name: field.Name, Path: []Field{field}}, table)
		if err != nil {
			return nil, err
		}
		return []Sort{sort}, nil
	}
	sorts := make([]Sort, 0, len(expr.Values))
	for _, value := range expr.Values {
		sub, err := subField(field, value, table)
		if err != nil {
			return nil, err
		}
		sort, err := newSort(Sort{
			Name: field.Name + "_" + sub.Name,
			Path: []Field{field, sub},
		}, table)
		if err != nil {
			return nil, err
		}
		sorts = append(sorts, sort)
	}
	return sorts, nil
}

// enumSort returns the order of field that the values of expr give to the members of
// enum, the string enum that ref names.
func enumSort(field Field, enum EnumForm, ref TypeRef, expr Expression) (Sort, error) {
	sort := Sort{Name: field.Name, Path: []Field{field}, Type: ref}
	for _, value := range expr.Values {
		if member, ok := lo.Find(enum.Values, func(v EnumValue) bool {
			return v.Name == value.IdentValue
		}); ok {
			sort.Rank = append(sort.Rank, member)
		}
	}
	ranked := lo.UniqBy(sort.Rank, func(v EnumValue) string { return v.Name })
	if field.Optional || len(ranked) != len(enum.Values) ||
		len(expr.Values) != len(enum.Values) {
		return Sort{}, errors.Newf(
			"%s: a sorted enum must be required and list each member once",
			field.Name,
		)
	}
	return sort, nil
}

// linkThen sets Then of each enum order in sorts to the order that its `@index then`
// names.
func linkThen(sorts []Sort) error {
	for i, sort := range sorts {
		if len(sort.Rank) == 0 {
			continue
		}
		then, _ := sort.Path[0].Domains["index"].Expressions.Find("then")
		// The cursor holds the value of a field only when the field has its own order.
		next, ok := lo.Find(sorts, func(s Sort) bool {
			return s.Textual && len(then.Values) == 1 &&
				s.Name == then.Values[0].IdentValue
		})
		if !ok {
			return errors.Newf(
				"%s: a sorted enum needs @index then with an @index sorted text field",
				sort.Name,
			)
		}
		sorts[i].Then = &next
	}
	return nil
}

// linkFallback sets Fallback of each order in sorts whose field has an `@index
// fallback` mark to the one of fields that the mark names.
func linkFallback(sorts []Sort, fields []Field, table *Table) error {
	for _, field := range fields {
		expr, ok := field.Domains["index"].Expressions.Find("fallback")
		if !ok {
			continue
		}
		_, i, sorted := lo.FindIndexOf(sorts, func(s Sort) bool {
			return s.Textual && s.Name == field.Name
		})
		next, found := lo.Find(fields, func(f Field) bool {
			return len(expr.Values) == 1 && f.Name == expr.Values[0].IdentValue &&
				f.Name != field.Name && !f.Optional &&
				PrimitiveBase(f.Type, table) == "string"
		})
		if !sorted || !found {
			return errors.Newf(
				"%s: @index fallback needs @index sorted on a text field and the name "+
					"of another required text field",
				field.Name,
			)
		}
		sorts[i].Fallback = &next
	}
	return nil
}

// stringEnum returns the string enum that ref stands for and the reference to it. A
// type parameter stands for its default, or else its constraint.
func stringEnum(ref TypeRef, table *Table) (EnumForm, TypeRef, bool) {
	if ref.IsTypeParam() {
		ref = lo.FromPtr(
			lo.CoalesceOrEmpty(ref.TypeParam.Default, ref.TypeParam.Constraint),
		)
	}
	typ, _, _ := Dealias(ref, table)
	enum, ok := typ.Form.(EnumForm)
	return enum, ref, ok && !enum.IsIntEnum
}

// newSort returns sort with the type and textual flag of its leaf.
func newSort(sort Sort, table *Table) (Sort, error) {
	leaf := sort.Leaf()
	if lo.ContainsBy(sort.Path, func(f Field) bool { return f.Optional }) {
		return Sort{}, errors.Newf(
			"%s: an optional field cannot be sorted",
			sort.path(),
		)
	}
	sort.Type = leaf.Type
	switch base := PrimitiveBase(sort.Type, table); {
	case base == "string":
		sort.Textual = true
	case IsNumberPrimitive(base):
	default:
		return Sort{}, errors.Newf(
			"%s: only a string or a number can be sorted",
			sort.path(),
		)
	}
	return sort, nil
}

func (s Sort) path() string {
	return strings.Join(lo.Map(s.Path, func(f Field, _ int) string {
		return f.Name
	}), ".")
}

func subField(field Field, value ExpressionValue, table *Table) (Field, error) {
	name := value.IdentValue
	if value.Kind == ValueKindString {
		name = value.StringValue
	}
	typ, ref, ok := Dealias(field.Type, table)
	if !ok {
		return Field{}, errors.Newf(
			"%s: @index sorted %s needs a struct",
			field.Name,
			name,
		)
	}
	fields, ok := recordFields(typ, ref.TypeArgs, table)
	if !ok {
		return Field{}, errors.Newf(
			"%s: @index sorted %s needs a struct",
			field.Name,
			name,
		)
	}
	sub, ok := lo.Find(fields, func(f Field) bool { return f.Name == name })
	if !ok {
		return Field{}, errors.Newf(
			"%s: %s has no field %s",
			field.Name,
			typ.Name,
			name,
		)
	}
	return sub, nil
}
