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
	"slices"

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
	// Union is the path of the field that selects the variant of a union, when only
	// some of its variants declare the link. It is "" for any other link.
	Union string
	// Variants are the values of the field at Union that declare the link.
	Variants []string
}

func (l link) equal(other link) bool {
	return l.Path == other.Path && l.Type == other.Type && l.Union == other.Union &&
		slices.Equal(l.Variants, other.Variants)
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
// list of paths cannot state: one inside a type that holds itself, one that only some
// variants of a union mark, or one that two unions on its path declare in different
// ways.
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

// use is how an exported file treats the field at one path.
type use struct {
	omit  bool
	links []link
}

// member is a field of a type.
type member struct {
	resolution.Field
	// variant is the variant of a union that declares the field, or "" in a struct.
	variant string
}

// object is a type that holds fields: a struct or a union.
type object struct {
	// names are the names of the fields, in the order that the type declares them.
	names []string
	// fields holds each member with the name.
	fields map[string][]member
	// union is the path of the field that selects a variant, or "" for a struct.
	union string
	// variants is the number of variants, or 1 for a struct.
	variants int
}

func (o *object) add(f resolution.Field, variant string) {
	if !stored(f) {
		return
	}
	if _, ok := o.fields[f.Name]; !ok {
		o.names = append(o.names, f.Name)
	}
	o.fields[f.Name] = append(o.fields[f.Name], member{Field: f, variant: variant})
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
	if form, ok := typ.Form.(resolution.DistinctForm); ok {
		return w.walk(form.Base, path)
	}
	o, ok := w.objectOf(typ, path)
	if !ok {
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
	for _, name := range o.names {
		members := o.fields[name]
		for i, m := range members {
			members[i].Type = resolution.SubstituteTypeRef(m.Type, args)
		}
		err := w.visit(below(path, name), members, o.union, o.variants)
		if err != nil {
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

// objectOf returns the fields of typ, the type at path. ok is false for a type that
// holds none, such as an enum.
func (w *pathWalker) objectOf(typ resolution.Type, path string) (o object, ok bool) {
	o = object{fields: make(map[string][]member), variants: 1}
	switch form := typ.Form.(type) {
	case resolution.StructForm:
		for _, f := range resolution.UnifiedFields(typ, w.table) {
			o.add(f, "")
		}
	case resolution.UnionForm:
		o.union, o.variants = below(path, form.Discriminator), len(form.Variants)
		for _, v := range form.Variants {
			for _, of := range resolver.VariantFields(form, v, "go", w.table) {
				o.add(of.Field, v.Name)
			}
		}
	default:
		return object{}, false
	}
	return o, true
}

// visit records the use of the field at the path at, which each of members declares,
// and walks the fields below it. union is the path of the field that selects one of the
// variants, or "" when a struct declares the field.
func (w *pathWalker) visit(
	at string,
	members []member,
	union string,
	variants int,
) error {
	var (
		now  use
		rest []resolution.TypeRef
	)
	for i, m := range members {
		omit := omitted(m.Field)
		if i > 0 && omit != now.omit {
			return w.errPartlyOmitted(at)
		}
		if now.omit = omit; omit {
			continue
		}
		if !refdomain.Declares(m.Field) {
			rest = append(rest, m.Type)
			continue
		}
		l, err := w.linkOf(m.Field, at)
		if err != nil {
			return err
		}
		same := slices.IndexFunc(now.links, func(o link) bool {
			return o.Path == l.Path && o.Type == l.Type
		})
		if same < 0 {
			same, l.Union = len(now.links), union
			now.links = append(now.links, l)
		}
		now.links[same].Variants = append(now.links[same].Variants, m.variant)
	}
	if len(now.links) == 1 && len(now.links[0].Variants) == variants {
		now.links[0].Union, now.links[0].Variants = "", nil
	}
	if held, again := w.seen[at]; !again {
		w.seen[at] = now
		if now.omit {
			w.found.omit = append(w.found.omit, at)
		}
		w.found.links = append(w.found.links, now.links...)
	} else if held.omit != now.omit {
		return w.errPartlyOmitted(at)
	} else if !slices.EqualFunc(held.links, now.links, link.equal) {
		return errors.Newf(
			"%s: two variants hold the field %s, and link it in different ways",
			w.root, at,
		)
	}
	for _, typ := range rest {
		if err := w.walk(typ, at); err != nil {
			return err
		}
	}
	return nil
}

func (w *pathWalker) errPartlyOmitted(at string) error {
	return errors.Newf(
		"%s: only some variants mark the field %s with @go imex omit", w.root, at,
	)
}

// linkOf returns the link that f, the @ref field at the path at, holds.
func (w *pathWalker) linkOf(f resolution.Field, at string) (link, error) {
	leaf, elem := at, f.Type
	for next, ok := elemOf(elem); ok; next, ok = elemOf(elem) {
		leaf, elem = below(leaf, "*"), next
	}
	if elem.Name == refdomain.IDType {
		return link{}, errors.Newf(
			"%s: @ref field %s holds resource IDs, which a file cannot state as paths",
			w.root, at,
		)
	}
	types, err := w.targets.Of(f, elem)
	if err != nil {
		return link{}, errors.Newf(
			"%s: @ref field %s %s", w.root, at, err.Error(),
		)
	}
	return link{Path: leaf, Type: types[0]}, nil
}

// omitted reports whether f declares `@go imex omit`.
func omitted(f resolution.Field) bool {
	return domain.GetStringFromField(f, "go", "imex") == omitMarker
}

// stored reports whether a stored record can hold f, or f declares `@go imex omit`. No
// record holds a field that the codec omits, so no file does either.
func stored(f resolution.Field) bool {
	return omitted(f) || domain.GetStringFromField(f, "go", "marshal") != "omit"
}

// below returns the path of the field name in the object at path.
func below(path, name string) string {
	if name != "*" {
		name = casing.FieldSnake(name)
	}
	if path == "" {
		return name
	}
	return path + "." + name
}

// elemOf returns the type of the items of a list, or of the entries of a map.
func elemOf(ref resolution.TypeRef) (resolution.TypeRef, bool) {
	if (ref.Name != "Array" && ref.Name != "Map") || len(ref.TypeArgs) == 0 {
		return resolution.TypeRef{}, false
	}
	return ref.TypeArgs[len(ref.TypeArgs)-1], true
}
