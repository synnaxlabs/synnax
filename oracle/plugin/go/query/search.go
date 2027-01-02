// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package query

import (
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/key"
	plugindomain "github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/matcher"
	"github.com/synnaxlabs/oracle/plugin/go/types"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// searchSite is one path from an entry to a @search field below its top-level fields.
type searchSite struct {
	steps     []refStep
	isString  bool
	secondary bool
}

// searchWalker finds the @search fields that a type holds below its top-level fields,
// through struct fields, optional structs, and arrays of structs.
type searchWalker struct {
	table *resolution.Table
	root  resolution.Type
	sites []searchSite
	// declared holds each struct field the walk found a @search on.
	declared set.Set[fieldDecl]
	// onPath holds the types on the current path, which catches a recursive type.
	onPath set.Set[string]
}

func newSearchWalker(table *resolution.Table) *searchWalker {
	return &searchWalker{
		table:    table,
		declared: make(set.Set[fieldDecl]),
		onPath:   make(set.Set[string]),
	}
}

// walk returns the sites of the @search fields below the top-level fields of typ. It
// fails on a @search field below a map, a union, or a recursive type.
func (w *searchWalker) walk(typ resolution.Type) ([]searchSite, error) {
	w.root = typ
	w.onPath.Add(typ.QualifiedName)
	fields, _ := resolution.RecordFields(typ, w.table)
	for _, f := range fields {
		elem, ok := heldType(f, w.table)
		if !ok || !holds(elem, w.table, declaresSearch) {
			continue
		}
		access, ok := matcher.Access(typ, f, w.table)
		if !ok {
			return nil, errors.Newf(
				"%s: a variant drops field %s, so no index can read the @search "+
					"fields below it",
				typ.QualifiedName,
				f.Name,
			)
		}
		if err := w.walkBelow(f, access, nil, nil); err != nil {
			return nil, err
		}
	}
	return w.sites, nil
}

func declaresSearch(f resolution.Field) bool {
	return plugindomain.HasDomainFromField(f, "search")
}

// walkBelow walks the fields of the struct that f holds, which the Go field goField
// reads.
func (w *searchWalker) walkBelow(
	f resolution.Field,
	goField string,
	steps []refStep,
	path []string,
) error {
	// No stored entry holds a field that the codec omits.
	if plugindomain.GetStringFromField(f, "go", "marshal") == "omit" {
		return nil
	}
	typ, ok := heldType(f, w.table)
	if !ok {
		return nil
	}
	path = append(slices.Clone(path), f.Name)
	at := strings.Join(path, ".")
	form, isStruct := typ.Form.(resolution.StructForm)
	if isMapType(f.Type) || !isStruct {
		if holds(typ, w.table, declaresSearch) {
			return errors.Newf(
				"%s: search cannot read the @search fields below %s, which holds "+
					"a map or a union",
				w.root.QualifiedName,
				at,
			)
		}
		return nil
	}
	if len(form.TypeParams) > 0 {
		return nil
	}
	isSlice := f.Type.Name == "Array" && len(f.Type.TypeArgs) == 1
	next := append(slices.Clone(steps), refStep{
		kind:     stepField,
		field:    goField,
		name:     f.Name,
		optional: isPointer(f, w.table),
	})
	if isSlice {
		next = append(next, refStep{kind: stepArray})
	}
	return w.walkStruct(typ, next, path)
}

func (w *searchWalker) walkStruct(
	typ resolution.Type,
	steps []refStep,
	path []string,
) error {
	if w.onPath.Contains(typ.QualifiedName) {
		if holds(typ, w.table, declaresSearch) {
			return errors.Newf(
				"%s: @search fields inside the recursive type %s are not supported",
				w.root.QualifiedName,
				typ.Name,
			)
		}
		return nil
	}
	w.onPath.Add(typ.QualifiedName)
	defer w.onPath.Remove(typ.QualifiedName)
	for _, f := range resolution.UnifiedFields(typ, w.table) {
		selector := types.FieldSelector(typ, f, w.table)
		if !declaresSearch(f) {
			if err := w.walkBelow(f, selector, steps, path); err != nil {
				return err
			}
			continue
		}
		at := strings.Join(append(slices.Clone(path), f.Name), ".")
		isString, err := checkSearch(w.root, f, at, w.table)
		if err != nil {
			return err
		}
		w.declared.Add(fieldDecl{typ: declarer(typ, f.Name, w.table), field: f.Name})
		w.sites = append(w.sites, searchSite{
			steps: append(slices.Clone(steps), refStep{
				kind:  stepLeaf,
				field: selector,
				name:  f.Name,
			}),
			isString:  isString,
			secondary: plugindomain.HasExprFromField(f, "search", "secondary"),
		})
	}
	return nil
}

// checkSearch returns an error when the @search field f, which path names in the
// retrieved type typ, cannot be searched. It reports whether the type of f is the
// string primitive itself.
func checkSearch(
	typ resolution.Type,
	f resolution.Field,
	path string,
	table *resolution.Table,
) (bool, error) {
	textType := f.Type
	if textType.IsTypeParam() && textType.TypeParam.HasDefault() {
		textType = *textType.TypeParam.Default
	}
	for _, expr := range f.Domains["search"].Expressions {
		if expr.Name != "secondary" {
			return false, errors.Newf(
				"%s: @search field %s has unknown expression %s",
				typ.QualifiedName,
				path,
				expr.Name,
			)
		}
		if len(expr.Values) > 0 {
			return false, errors.Newf(
				"%s: @search field %s needs no value for secondary",
				typ.QualifiedName,
				path,
			)
		}
	}
	if f.Optional || key.ResolvePrimitive(textType, table) != "string" {
		return false, errors.Newf(
			"%s: @search field %s must be a string that is not optional",
			typ.QualifiedName,
			path,
		)
	}
	return textType.Name == "string", nil
}

// searchText returns the Go expression of the text of a @search field that expr reads.
func searchText(expr string, isString bool) string {
	if isString {
		return expr
	}
	return "string(" + expr + ")"
}

// searchBody returns the body of a function that returns the text of an entry e: the
// text of the top-level fields top, then of the fields that sites reach. A secondary
// body with no sites returns nil while every field of top is empty.
func searchBody(top []searchInfo, sites []searchSite, secondary bool) string {
	texts := lo.Map(top, func(f searchInfo, _ int) string {
		return searchText("e."+f.Access, f.IsString)
	})
	var b strings.Builder
	if len(sites) == 0 {
		if secondary {
			empty := lo.Map(top, func(f searchInfo, _ int) string {
				return "e." + f.Access + ` == ""`
			})
			fmt.Fprintf(&b, "if %s {\nreturn nil\n}\n", strings.Join(empty, " && "))
		}
		fmt.Fprintf(&b, "return []string{%s}", strings.Join(texts, ", "))
		return b.String()
	}
	if len(texts) == 0 {
		b.WriteString("var texts []string\n")
	} else {
		fmt.Fprintf(&b, "texts := []string{%s}\n", strings.Join(texts, ", "))
	}
	rd := &renderer{}
	// One walk per kind of text, since the leaves of a walk share one conversion.
	for _, isString := range []bool{true, false} {
		kind := lo.Filter(sites, func(s searchSite, _ int) bool {
			return s.isString == isString
		})
		if len(kind) == 0 {
			continue
		}
		steps := lo.Map(kind, func(s searchSite, _ int) []refStep { return s.steps })
		rd.walk(
			&b,
			buildTree(steps),
			"e",
			walkRead,
			nil,
			func(b *strings.Builder, expr string, _ []string) {
				fmt.Fprintf(
					b,
					"texts = append(texts, %s)\n",
					searchText(expr, isString),
				)
			},
		)
	}
	b.WriteString("return texts")
	return b.String()
}
