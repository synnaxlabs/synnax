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
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// omitMarker is the @go imex argument of a field that stays in the Core.
const omitMarker = "omit"

// markedPaths returns the path of each field in typ, and in the types it holds, that
// declares `@go imex omit`, in the form that imex.Envelope.Encode takes. It returns an
// error for a mark that a list of paths cannot state: one inside a type that holds
// itself, or one that only some variants of a union put on a field of one name.
func markedPaths(typ resolution.Type, table *resolution.Table) ([]string, error) {
	w := &markWalker{
		table:     table,
		root:      typ.QualifiedName,
		marked:    make(set.Set[string]),
		kept:      make(set.Set[string]),
		onPath:    make(set.Set[string]),
		recursive: make(set.Set[string]),
	}
	err := w.walk(resolution.TypeRef{Name: typ.QualifiedName}, "")
	return w.paths, err
}

type markWalker struct {
	table *resolution.Table
	root  string
	paths []string
	// marked and kept hold the path of each field with and without a mark.
	marked, kept set.Set[string]
	// onPath holds the types on the current path.
	onPath set.Set[string]
	// recursive holds the types found again below themselves.
	recursive set.Set[string]
}

func (w *markWalker) walk(ref resolution.TypeRef, path string) error {
	typ, ref, ok := resolution.Dealias(ref, w.table)
	if !ok {
		return nil
	}
	if (ref.Name == "Array" || ref.Name == "Map") && len(ref.TypeArgs) > 0 {
		return w.walk(ref.TypeArgs[len(ref.TypeArgs)-1], path+".*")
	}
	var fields []resolution.Field
	switch form := typ.Form.(type) {
	case resolution.DistinctForm:
		return w.walk(form.Base, path)
	case resolution.StructForm:
		fields = resolution.UnifiedFields(typ, w.table)
	case resolution.UnionForm:
		for _, v := range form.Variants {
			for _, of := range resolver.VariantFields(form, v, "go", w.table) {
				fields = append(fields, of.Field)
			}
		}
	default:
		return nil
	}
	if w.onPath.Contains(typ.QualifiedName) {
		w.recursive.Add(typ.QualifiedName)
		return nil
	}
	w.onPath.Add(typ.QualifiedName)
	defer w.onPath.Remove(typ.QualifiedName)
	before := len(w.paths)
	args := resolution.TypeArgMap(resolution.TypeParams(typ.Form), ref.TypeArgs)
	for _, f := range fields {
		at := casing.FieldSnake(f.Name)
		if path != "" {
			at = path + "." + at
		}
		f.Type = resolution.SubstituteTypeRef(f.Type, args)
		if err := w.visit(f, at); err != nil {
			return err
		}
	}
	if w.recursive.Contains(typ.QualifiedName) && len(w.paths) > before {
		return errors.Newf(
			"%s: @go imex omit at %s is inside %s, which holds itself",
			w.root, w.paths[before], typ.QualifiedName,
		)
	}
	return nil
}

// visit records whether f, the field at the path at, has a mark. It walks the fields
// below a field that has none.
func (w *markWalker) visit(f resolution.Field, at string) error {
	marked := domain.GetStringFromField(f, "go", "imex") == omitMarker
	same, other := w.kept, w.marked
	if marked {
		same, other = other, same
	}
	if other.Contains(at) {
		return errors.Newf(
			"%s: only some variants mark the field %s with @go imex omit", w.root, at,
		)
	}
	again := same.Contains(at)
	same.Add(at)
	if !marked {
		return w.walk(f.Type, at)
	}
	if !again {
		w.paths = append(w.paths, at)
	}
	return nil
}
