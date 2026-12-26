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
	refdomain "github.com/synnaxlabs/oracle/domain/ref"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// omitMarker is the @go imex argument of a field that stays in the Core.
const omitMarker = "omit"

// link is a field of an exported file that holds the key of another record.
type link struct {
	// Path is the path of the field, in the form that imex.Envelope.Encode takes.
	Path string
	// Type is the resource type of the record.
	Type string
}

// filePaths are the paths of the fields that an exported file treats apart.
type filePaths struct {
	// omit holds the path of each field that declares `@go imex omit`.
	omit []string
	// links holds each field that the file keeps and that declares a @ref.
	links []link
}

// pathsOf returns the paths of the fields in typ, and in the types it holds, that an
// exported file leaves out or that hold a link. It returns an error for a field that a
// list of paths cannot state: one inside a type that holds itself, or one that the
// variants of a union declare in different ways under one name.
func pathsOf(
	typ resolution.Type,
	table *resolution.Table,
	targets refdomain.Targets,
) (filePaths, error) {
	w := &pathWalker{
		table:     table,
		targets:   targets,
		root:      typ.QualifiedName,
		seen:      make(map[string]use),
		onPath:    make(set.Set[string]),
		recursive: make(set.Set[string]),
	}
	err := w.walk(resolution.TypeRef{Name: typ.QualifiedName}, "")
	return w.found, err
}

// use is how an exported file treats a field.
type use struct {
	omit bool
	// link is the resource type that the field links to, or "".
	link string
}

type pathWalker struct {
	table   *resolution.Table
	targets refdomain.Targets
	root    string
	found   filePaths
	// seen holds the use of the field at each path.
	seen map[string]use
	// onPath holds the types on the current path.
	onPath set.Set[string]
	// recursive holds the types found again below themselves.
	recursive set.Set[string]
}

func (w *pathWalker) walk(ref resolution.TypeRef, path string) error {
	typ, ref, ok := resolution.Dealias(ref, w.table)
	if !ok {
		return nil
	}
	if elem, ok := elemOf(ref); ok {
		return w.walk(elem, path+".*")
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
	before := w.found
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
	if !w.recursive.Contains(typ.QualifiedName) {
		return nil
	}
	if len(w.found.omit) > len(before.omit) {
		return errors.Newf(
			"%s: @go imex omit at %s is inside %s, which holds itself",
			w.root, w.found.omit[len(before.omit)], typ.QualifiedName,
		)
	}
	if len(w.found.links) > len(before.links) {
		return errors.Newf(
			"%s: the @ref at %s is inside %s, which holds itself",
			w.root, w.found.links[len(before.links)].Path, typ.QualifiedName,
		)
	}
	return nil
}

// visit records the use of f, the field at the path at, and walks the fields below it.
func (w *pathWalker) visit(f resolution.Field, at string) error {
	now := use{omit: domain.GetStringFromField(f, "go", "imex") == omitMarker}
	// No stored record holds a field that the codec omits, so no file does either.
	if !now.omit && domain.GetStringFromField(f, "go", "marshal") == "omit" {
		return nil
	}
	leaf, elem := at, f.Type
	if !now.omit && refdomain.Declares(f) {
		for next, ok := elemOf(elem); ok; next, ok = elemOf(elem) {
			leaf, elem = leaf+".*", next
		}
		if elem.Name == refdomain.IDType {
			return errors.Newf(
				"%s: @ref field %s holds resource IDs, which a file cannot state as paths",
				w.root,
				at,
			)
		}
		types, err := w.targets.Of(f, elem)
		if err != nil {
			return errors.Newf("%s: @ref field %s %w", w.root, at, err)
		}
		now.link = types[0]
	}
	held, again := w.seen[at]
	if again && held.omit != now.omit {
		return errors.Newf(
			"%s: only some variants mark the field %s with @go imex omit", w.root, at,
		)
	}
	if again && held.link != now.link {
		return errors.Newf(
			"%s: the variants link the field %s to different types", w.root, at,
		)
	}
	w.seen[at] = now
	switch {
	case !now.omit && now.link == "":
		return w.walk(f.Type, at)
	case again:
	case now.omit:
		w.found.omit = append(w.found.omit, at)
	default:
		w.found.links = append(w.found.links, link{Path: leaf, Type: now.link})
	}
	return nil
}

// elemOf returns the type of the items of a list, or of the entries of a map.
func elemOf(ref resolution.TypeRef) (resolution.TypeRef, bool) {
	if (ref.Name != "Array" && ref.Name != "Map") || len(ref.TypeArgs) == 0 {
		return resolution.TypeRef{}, false
	}
	return ref.TypeArgs[len(ref.TypeArgs)-1], true
}
