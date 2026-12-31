// Copyright 2026 Synnax Labs, Inc.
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
	"strconv"
	"strings"

	"github.com/samber/lo"
	refdomain "github.com/synnaxlabs/oracle/domain/ref"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/internal/casing"
	plugindomain "github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/go/internal/typemap"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// stepKind is the kind of one step from an entry to a @ref or @search field it holds.
type stepKind uint8

const (
	// stepField reads a struct field.
	stepField stepKind = iota
	// stepArray ranges over the elements of an array.
	stepArray
	// stepMap ranges over the values of a map.
	stepMap
	// stepVariant switches a union to one of its variants.
	stepVariant
	// stepLeaf reads the field itself, or the value it reaches when field is empty.
	stepLeaf
)

// refStep is one step from an entry to a @ref or @search field it holds.
type refStep struct {
	kind stepKind
	// field is the Go name of the field a field or leaf step reads.
	field string
	// name is the Oracle name of that field, which is its segment in a path.
	name string
	// optional is true when a field step reads a pointer to a struct.
	optional bool
	// defaulted is true when a field step reads a required struct or union with a
	// default.
	defaulted bool
	// elem is the type of an array step's elements, a map step's values, or the struct
	// or union that a field step reads.
	elem resolution.TypeRef
	// key is the type of a map step's keys.
	key resolution.TypeRef
	// union and variant name the union type and the variant a variant step switches to.
	union   resolution.Type
	variant string
	// reset is the empty variant that the field holding the union of a variant step
	// defaults to, when that is another variant. A detach resets the union to it.
	reset string
	// mode is how the @ref field of a leaf step holds its targets.
	mode leafMode
}

func (s refStep) id() string {
	switch s.kind {
	case stepArray:
		return "[]"
	case stepMap:
		return "{}"
	case stepVariant:
		return "|" + s.union.QualifiedName + "." + s.variant
	case stepField, stepLeaf:
		return s.field
	default:
		panic(fmt.Sprintf("unknown step kind %d", s.kind))
	}
}

// leafMode is how a @ref field holds its targets.
type leafMode uint8

const (
	// leafRequired always holds one target.
	leafRequired leafMode = iota
	// leafZero holds no target while it is the zero value it defaults to.
	leafZero
	// leafOptional holds no target while it is nil.
	leafOptional
	// leafSlice holds one target per element.
	leafSlice
	// leafMap holds one target per map value.
	leafMap
)

// refSite is one path from an entry to a @ref field.
type refSite struct {
	steps []refStep
	field resolution.Field
	// direction is the direction that a field above the @ref field sets, or None.
	direction refdomain.Direction
}

// mode returns how the field of the site holds its targets.
func (s refSite) mode() leafMode { return s.steps[len(s.steps)-1].mode }

// inElem reports whether the site reaches its field through an array or a map.
func (s refSite) inElem() bool {
	return slices.ContainsFunc(s.steps, func(st refStep) bool {
		return st.kind == stepArray || st.kind == stepMap
	})
}

// walkedRef groups the sites that share a path, which make up one reference.
type walkedRef struct {
	path  string
	sites []refSite
}

// byVariant splits r into one reference for each path through the variants of its
// sites, such as unresolved.read.channel.
func (r *walkedRef) byVariant() []*walkedRef {
	var out []*walkedRef
	for _, s := range r.sites {
		var segs []string
		for _, st := range s.steps {
			switch st.kind {
			case stepField, stepLeaf:
				segs = append(segs, st.name)
			case stepVariant:
				segs = append(segs, st.variant)
			case stepArray, stepMap:
			default:
				panic(fmt.Sprintf("unknown step kind %d", st.kind))
			}
		}
		path := strings.Join(segs, ".")
		at := slices.IndexFunc(out, func(o *walkedRef) bool { return o.path == path })
		if at < 0 {
			out = append(out, &walkedRef{path: path})
			at = len(out) - 1
		}
		out[at].sites = append(out[at].sites, s)
	}
	return out
}

// tree returns the tree that the steps of the sites of r form.
func (r *walkedRef) tree() []*stepNode {
	steps := make([][]refStep, len(r.sites))
	for i, s := range r.sites {
		steps[i] = s.steps
	}
	return buildTree(steps)
}

// refWalker finds every @ref field that a type holds through its fields, arrays, maps,
// optional structs, and unions.
type refWalker struct {
	table *resolution.Table
	// root is the qualified name of the type the walk starts from.
	root string
	refs []*walkedRef
	// declared holds each struct field the walk found a @ref on.
	declared set.Set[fieldDecl]
	// onPath holds the types on the current path, which catches a recursive type.
	onPath set.Set[string]
	// direction is the direction that a field on the current path sets, and
	// directionAt is the path to that field.
	direction   refdomain.Direction
	directionAt string
}

func newRefWalker(table *resolution.Table) *refWalker {
	return &refWalker{
		table:    table,
		declared: make(set.Set[fieldDecl]),
		onPath:   make(set.Set[string]),
	}
}

// walk returns the references that typ holds, in the order its fields declare them.
// For a union, these are the references in the fields of its variants.
func (w *refWalker) walk(typ resolution.Type) ([]*walkedRef, error) {
	w.root = typ.QualifiedName
	var err error
	switch form := typ.Form.(type) {
	case resolution.StructForm:
		err = w.walkStruct(typ, nil, nil)
	case resolution.UnionForm:
		err = w.walkUnion(typ, form, nil, nil, "")
	default:
		err = errors.Newf(
			"%s: @retrieve references needs a struct or a union",
			typ.QualifiedName,
		)
	}
	if err != nil {
		return nil, err
	}
	return w.refs, nil
}

func (w *refWalker) walkStruct(
	typ resolution.Type,
	steps []refStep,
	path []string,
) error {
	if w.onPath.Contains(typ.QualifiedName) {
		if holds(typ, w.table, refdomain.Declares) {
			return errors.Newf(
				"%s: @ref fields inside the recursive type %s are not supported",
				typ.QualifiedName,
				typ.Name,
			)
		}
		return nil
	}
	w.onPath.Add(typ.QualifiedName)
	defer w.onPath.Remove(typ.QualifiedName)
	for _, f := range resolution.UnifiedFields(typ, w.table) {
		if err := w.walkField(typ, f, steps, path); err != nil {
			return err
		}
	}
	return nil
}

func (w *refWalker) walkField(
	owner resolution.Type,
	f resolution.Field,
	steps []refStep,
	path []string,
) error {
	// No stored entry holds a field that the codec omits.
	if plugindomain.GetStringFromField(f, "go", "marshal") == "omit" {
		return nil
	}
	path = append(slices.Clone(path), f.Name)
	at := strings.Join(path, ".")
	isSlice := f.Type.Name == "Array" && len(f.Type.TypeArgs) == 1
	dir, err := refdomain.DirectionOf(f)
	if err != nil {
		return errors.Wrap(err, owner.QualifiedName)
	}
	if dir != refdomain.None && w.direction != refdomain.None {
		return errors.Newf(
			"%s: @ref fields %s and %s both set a direction on one path",
			w.root,
			w.directionAt,
			at,
		)
	}
	if refdomain.Declares(f) {
		return w.addLeaf(owner, f, steps, at, isSlice)
	}
	if dir == refdomain.None {
		return w.walkBelow(f, steps, path, isSlice)
	}
	w.declared.Add(fieldDecl{typ: declarer(owner, f.Name, w.table), field: f.Name})
	w.direction, w.directionAt = dir, at
	defer func() { w.direction, w.directionAt = refdomain.None, "" }()
	before := w.siteCount()
	if err := w.walkBelow(f, steps, path, isSlice); err != nil {
		return err
	}
	if w.siteCount() == before {
		return errors.Newf(
			"%s: @ref field %s sets a direction but holds no @ref field",
			w.root,
			at,
		)
	}
	return nil
}

// addLeaf adds the site of f, a field of owner that declares a @ref, at the path at.
func (w *refWalker) addLeaf(
	owner resolution.Type,
	f resolution.Field,
	steps []refStep,
	at string,
	isSlice bool,
) error {
	w.declared.Add(fieldDecl{typ: declarer(owner, f.Name, w.table), field: f.Name})
	site := refSite{
		steps: append(slices.Clone(steps), refStep{
			kind:  stepLeaf,
			field: naming.GetFieldName(f),
			name:  f.Name,
			mode:  leafModeOf(f, isSlice),
		}),
		field:     f,
		direction: w.direction,
	}
	if isMapType(f.Type) {
		if value := f.Type.TypeArgs[1]; value.Name == "Array" || isMapType(value) {
			return errors.Newf(
				"%s: @ref field %s needs a map of keys, not a map of %s",
				owner.QualifiedName,
				f.Name,
				value.Name,
			)
		}
		site.field.Type = f.Type.TypeArgs[1]
		site.field.Default = nil
		site.steps[len(steps)].mode = leafMap
	}
	w.add(at, site)
	return nil
}

// walkBelow walks the fields of the struct or union that f holds.
func (w *refWalker) walkBelow(
	f resolution.Field,
	steps []refStep,
	path []string,
	isSlice bool,
) error {
	isMap := isMapType(f.Type)
	elem := f.Type
	switch {
	case isSlice:
		elem = elem.TypeArgs[0]
	case isMap:
		elem = elem.TypeArgs[1]
	}
	resolved, ref, ok := resolution.Dealias(elem, w.table)
	if !ok {
		return nil
	}
	fieldStep := refStep{
		kind:     stepField,
		field:    naming.GetFieldName(f),
		name:     f.Name,
		optional: isPointer(f, w.table),
	}
	if !isSlice && !isMap {
		fieldStep.elem = ref
		fieldStep.defaulted = f.Default != nil && !f.Optional
	}
	next := append(slices.Clone(steps), fieldStep)
	switch {
	case isSlice:
		next = append(next, refStep{kind: stepArray, elem: ref})
	case isMap:
		next = append(next, refStep{kind: stepMap, key: f.Type.TypeArgs[0], elem: ref})
	}
	switch form := resolved.Form.(type) {
	case resolution.StructForm:
		if len(form.TypeParams) > 0 {
			return nil
		}
		return w.walkStruct(resolved, next, path)
	case resolution.UnionForm:
		reset := ""
		if !isSlice && !isMap && !f.Optional {
			reset = w.emptyDefault(f, form)
		}
		return w.walkUnion(resolved, form, next, path, reset)
	}
	return nil
}

// emptyDefault returns the variant of form that f defaults to when that variant has no
// fields, or nothing.
func (w *refWalker) emptyDefault(f resolution.Field, form resolution.UnionForm) string {
	if f.Default == nil || f.Default.Kind != resolution.ValueKindIdent {
		return ""
	}
	uv, ok := validation.ResolveUnionVariant(f.Default.IdentValue, f.Type, w.table)
	if !ok || len(resolver.VariantFields(form, uv.Variant, "go", w.table)) > 0 {
		return ""
	}
	return uv.Variant.Name
}

func (w *refWalker) walkUnion(
	union resolution.Type,
	form resolution.UnionForm,
	steps []refStep,
	path []string,
	reset string,
) error {
	if w.onPath.Contains(union.QualifiedName) {
		if holds(union, w.table, refdomain.Declares) {
			return errors.Newf(
				"%s: @ref fields inside the recursive type %s are not supported",
				union.QualifiedName,
				union.Name,
			)
		}
		return nil
	}
	w.onPath.Add(union.QualifiedName)
	defer w.onPath.Remove(union.QualifiedName)
	for _, v := range form.Variants {
		next := append(slices.Clone(steps), refStep{
			kind:    stepVariant,
			union:   union,
			variant: v.Name,
		})
		if v.Name != reset {
			next[len(next)-1].reset = reset
		}
		for _, of := range resolver.VariantFields(form, v, "go", w.table) {
			if err := w.walkField(of.Owner, of.Field, next, path); err != nil {
				return err
			}
		}
	}
	return nil
}

// holds reports whether typ holds a field that declares reports true for, anywhere in
// its fields and in the structs and unions below them.
func holds(
	typ resolution.Type,
	table *resolution.Table,
	declares func(resolution.Field) bool,
) bool {
	seen := make(set.Set[string])
	var visit func(typ resolution.Type) bool
	visit = func(typ resolution.Type) bool {
		if seen.Contains(typ.QualifiedName) {
			return false
		}
		seen.Add(typ.QualifiedName)
		var fields []resolution.Field
		switch form := typ.Form.(type) {
		case resolution.StructForm:
			fields = resolution.UnifiedFields(typ, table)
		case resolution.UnionForm:
			for _, v := range form.Variants {
				for _, of := range resolver.VariantFields(form, v, "go", table) {
					fields = append(fields, of.Field)
				}
			}
		}
		return slices.ContainsFunc(fields, func(f resolution.Field) bool {
			if declares(f) {
				return true
			}
			t, ok := heldType(f, table)
			return ok && visit(t)
		})
	}
	return visit(typ)
}

// heldType returns the type whose fields f holds: the type of f, of its elements, or of
// its values.
func heldType(f resolution.Field, table *resolution.Table) (resolution.Type, bool) {
	elem := f.Type
	switch {
	case elem.Name == "Array" && len(elem.TypeArgs) == 1:
		elem = elem.TypeArgs[0]
	case isMapType(elem):
		elem = elem.TypeArgs[1]
	}
	typ, _, ok := resolution.Dealias(elem, table)
	return typ, ok
}

func (w *refWalker) siteCount() int {
	n := 0
	for _, r := range w.refs {
		n += len(r.sites)
	}
	return n
}

func (w *refWalker) add(path string, site refSite) {
	for _, r := range w.refs {
		if r.path == path {
			r.sites = append(r.sites, site)
			return
		}
	}
	w.refs = append(w.refs, &walkedRef{path: path, sites: []refSite{site}})
}

// declarer returns the qualified name of the struct that declares the field named name
// in typ: typ itself, or the nearest type it extends that does.
func declarer(typ resolution.Type, name string, table *resolution.Table) string {
	form, ok := typ.Form.(resolution.StructForm)
	if !ok {
		return typ.QualifiedName
	}
	if _, own := form.Field(name); own {
		return typ.QualifiedName
	}
	for _, ext := range form.Extends {
		parent, _, ok := resolution.Dealias(ext, table)
		if !ok {
			continue
		}
		if slices.ContainsFunc(
			resolution.UnifiedFields(parent, table),
			func(f resolution.Field) bool {
				return f.Name == name
			},
		) {
			return declarer(parent, name, table)
		}
	}
	return typ.QualifiedName
}

// isPointer reports whether Go holds the field f as a pointer, which can be nil: an
// optional field of a type that has no nil of its own, such as a fixed-size array.
func isPointer(f resolution.Field, table *resolution.Table) bool {
	return f.Optional && !typemap.Nilable(f.Type, table)
}

func isMapType(ref resolution.TypeRef) bool {
	return ref.Name == "Map" && len(ref.TypeArgs) == 2
}

func leafModeOf(f resolution.Field, isSlice bool) leafMode {
	switch {
	case isSlice:
		return leafSlice
	case f.Optional:
		return leafOptional
	case isZeroDefault(f.Default):
		return leafZero
	default:
		return leafRequired
	}
}

// nestedRef is a reference that the walk found, with the Go code of its Targets,
// Detach, and Retarget functions.
type nestedRef struct {
	refInfo
	// KeyType is the Go type of the key of the holding entry.
	KeyType string
	// entryForm is the form of the holding entry.
	entryForm
	// TargetsBody is the body of the reference's Targets function.
	TargetsBody string
	// DetachBody is the body of the reference's Detach function, empty when a site of
	// the reference can neither drop a target nor reset the union that holds it.
	DetachBody string
	// DropBody is the body of the reference's Drop function, empty when a site of the
	// reference holds its field outside every array and map.
	DropBody string
	// InlineBody is the body of the reference's Inline function, empty unless OnDelete
	// is "Inline".
	InlineBody string
	// LocateBody is the body of the reference's Locate function, empty when the
	// reference reaches each target through fields alone.
	LocateBody string
	// usesSlices and usesMaps are true when the generated code calls those packages.
	usesSlices, usesMaps bool
	// usesStrconv and usesFmt are true when the generated code calls those packages.
	usesStrconv, usesFmt bool
}

// refInfos returns the reference that each of refs renders.
func refInfos(refs []nestedRef) []refInfo {
	return lo.Map(refs, func(r nestedRef, _ int) refInfo { return r.refInfo })
}

// renderer writes the Go code that walks the sites of one reference, or the sites of
// the @search fields below the top-level fields of a type.
type renderer struct {
	r    *resolver.Resolver
	ctx  *resolver.Context
	info refInfo
	// entry is the Go type of the entry that holds the reference.
	entry                string
	vars                 int
	usesSlices, usesMaps bool
	usesStrconv, usesFmt bool
}

func (rd *renderer) nextVar(prefix string) string {
	rd.vars++
	return fmt.Sprintf("%s%d", prefix, rd.vars)
}

func (rd *renderer) target(expr string) string {
	if !rd.info.IsID {
		return rd.info.TargetOf(expr)
	}
	if strings.HasPrefix(expr, "*") {
		expr = "(" + expr + ")"
	}
	return fmt.Sprintf("gorp.Target{Table: string(%s.Type), Key: %s.Key}", expr, expr)
}

// stepNode is a node of the tree that the steps of a set of sites form.
type stepNode struct {
	step     refStep
	children []*stepNode
}

func buildTree(sites [][]refStep) []*stepNode {
	var roots []*stepNode
	for _, steps := range sites {
		level := &roots
		for _, s := range steps {
			var node *stepNode
			for _, n := range *level {
				if n.step.id() == s.id() {
					node = n
					break
				}
			}
			if node == nil {
				node = &stepNode{step: s}
				*level = append(*level, node)
			}
			level = &node.children
		}
	}
	return roots
}

// variantGoType returns the Go type of the variant a variant step switches to.
func (rd *renderer) variantGoType(s refStep) string {
	unionGo := rd.r.ResolveTypeRef(
		resolution.TypeRef{Name: s.union.QualifiedName},
		rd.ctx,
	)
	name := s.union.Name
	if override := plugindomain.GetStringFromType(
		s.union,
		"go",
		"name",
	); override != "" {
		name = override
	}
	prefix, _ := strings.CutSuffix(unionGo, name)
	return prefix + casing.VariantTypeName(name, s.variant)
}

// walkMode is what the code that walk writes does with each leaf it reaches.
type walkMode uint8

const (
	// walkRead reads each leaf.
	walkRead walkMode = iota
	// walkWrite can assign to each leaf.
	walkWrite
	// walkLocate reads each leaf with the path to it.
	walkLocate
)

// leafWriter writes the code for the leaf at expr, which holds its targets in mode. In
// walkLocate mode, path has the Go expressions of the path segments from e to the leaf.
type leafWriter func(b *strings.Builder, expr string, path []string, mode leafMode)

// walk writes code that reaches every leaf under nodes from expr. In walkLocate mode,
// path starts the path that leaf gets.
func (rd *renderer) walk(
	b *strings.Builder,
	nodes []*stepNode,
	expr string,
	mode walkMode,
	path []string,
	leaf leafWriter,
) {
	at := func(segment string) []string {
		if mode != walkLocate {
			return nil
		}
		return append(slices.Clone(path), segment)
	}
	var variants []*stepNode
	for _, n := range nodes {
		switch n.step.kind {
		case stepLeaf:
			if n.step.field == "" {
				leaf(b, expr, path, n.step.mode)
				continue
			}
			next := expr + "." + n.step.field
			leaf(b, next, at(strconv.Quote(n.step.name)), n.step.mode)
		case stepField:
			next := expr + "." + n.step.field
			children := at(strconv.Quote(n.step.name))
			if n.step.optional {
				fmt.Fprintf(b, "if %s != nil {\n", next)
				rd.walk(b, n.children, next, mode, children, leaf)
				b.WriteString("}\n")
				continue
			}
			rd.walk(b, n.children, next, mode, children, leaf)
		case stepArray:
			rd.walkArray(b, n, expr, mode, path, leaf)
		case stepMap:
			rd.walkMap(b, n, expr, mode, path, leaf)
		case stepVariant:
			variants = append(variants, n)
		default:
			panic(fmt.Sprintf("unknown step kind %d", n.step.kind))
		}
	}
	if len(variants) > 0 {
		rd.walkVariants(b, variants, expr, mode, path, leaf)
	}
}

// walkArray writes the loop that reaches every leaf under n, an array at expr.
func (rd *renderer) walkArray(
	b *strings.Builder,
	n *stepNode,
	expr string,
	mode walkMode,
	path []string,
	leaf leafWriter,
) {
	switch mode {
	case walkWrite:
		i := rd.nextVar("i")
		fmt.Fprintf(b, "for %s := range %s {\n", i, expr)
		next := fmt.Sprintf("%s[%s]", expr, i)
		rd.walk(b, n.children, next, mode, nil, leaf)
	case walkLocate:
		rd.usesStrconv = true
		i, v := rd.nextVar("i"), rd.nextVar("v")
		fmt.Fprintf(b, "for %s, %s := range %s {\n", i, v, expr)
		at := append(slices.Clone(path), "strconv.Itoa("+i+")")
		rd.walk(b, n.children, v, mode, at, leaf)
	case walkRead:
		v := rd.nextVar("v")
		fmt.Fprintf(b, "for _, %s := range %s {\n", v, expr)
		rd.walk(b, n.children, v, mode, nil, leaf)
	default:
		panic(fmt.Sprintf("unknown walk mode %d", mode))
	}
	b.WriteString("}\n")
}

// walkMap writes the loop that reaches every leaf under n, a map at expr.
func (rd *renderer) walkMap(
	b *strings.Builder,
	n *stepNode,
	expr string,
	mode walkMode,
	path []string,
	leaf leafWriter,
) {
	switch mode {
	case walkWrite:
		v, k := rd.nextVar("v"), rd.nextVar("k")
		fmt.Fprintf(b, "for %s, %s := range %s {\n", k, v, expr)
		rd.walk(b, n.children, v, mode, nil, leaf)
		fmt.Fprintf(b, "%s[%s] = %s\n}\n", expr, k, v)
	case walkLocate:
		rd.usesFmt = true
		k, v := rd.nextVar("k"), rd.nextVar("v")
		fmt.Fprintf(b, "for %s, %s := range %s {\n", k, v, expr)
		at := append(slices.Clone(path), "fmt.Sprint("+k+")")
		rd.walk(b, n.children, v, mode, at, leaf)
		b.WriteString("}\n")
	case walkRead:
		v := rd.nextVar("v")
		fmt.Fprintf(b, "for _, %s := range %s {\n", v, expr)
		rd.walk(b, n.children, v, mode, nil, leaf)
		b.WriteString("}\n")
	default:
		panic(fmt.Sprintf("unknown walk mode %d", mode))
	}
}

// walkVariants writes the type switch that reaches every leaf under variants, the
// variants of the union at expr.
func (rd *renderer) walkVariants(
	b *strings.Builder,
	variants []*stepNode,
	expr string,
	mode walkMode,
	path []string,
	leaf leafWriter,
) {
	v := rd.nextVar("v")
	fmt.Fprintf(b, "switch %s := %s.Variant.(type) {\n", v, expr)
	for _, n := range variants {
		fmt.Fprintf(b, "case %s:\n", rd.variantGoType(n.step))
		rd.walk(b, n.children, v, mode, path, leaf)
		if mode == walkWrite {
			fmt.Fprintf(b, "%s.Variant = %s\n", expr, v)
		}
	}
	b.WriteString("}\n")
}

func (rd *renderer) targetsBody(ref *walkedRef) string {
	var b strings.Builder
	fmt.Fprintf(&b, "var targets []%s\n", rd.info.TargetType())
	// A walk that finds a target sizes targets for one per element of the shared array.
	grow := ""
	if arr, ok := sharedArray(ref.sites); ok {
		grow = fmt.Sprintf(
			"if targets == nil {\ntargets = make([]%s, 0, len(%s))\n}\n",
			rd.info.TargetType(),
			arr,
		)
	}
	rd.walk(
		&b,
		ref.tree(),
		"e",
		walkRead,
		nil,
		func(b *strings.Builder, expr string, _ []string, mode leafMode) {
			switch mode {
			case leafRequired:
				fmt.Fprintf(
					b,
					"%stargets = append(targets, %s)\n",
					grow,
					rd.target(expr),
				)
			case leafZero:
				fmt.Fprintf(
					b,
					"if %s != %s {\n%stargets = append(targets, %s)\n}\n",
					expr,
					rd.info.ZeroOperand(),
					grow,
					rd.target(expr),
				)
			case leafOptional:
				fmt.Fprintf(
					b,
					"if %s != nil {\n%stargets = append(targets, %s)\n}\n",
					expr,
					grow,
					rd.target("*"+expr),
				)
			case leafSlice, leafMap:
				k := rd.nextVar("k")
				fmt.Fprintf(
					b,
					"for _, %s := range %s {\n%stargets = append(targets, %s)\n}\n",
					k,
					expr,
					grow,
					rd.target(k),
				)
			default:
				panic(fmt.Sprintf("unknown leaf mode %d", mode))
			}
		},
	)
	b.WriteString("return targets")
	return b.String()
}

// sharedArray returns the expression of the array that every site of a reference
// ranges over first, through fields that are not optional, so that the targets can hold
// one element of it each without growing.
func sharedArray(sites []refSite) (string, bool) {
	shared := ""
	for _, site := range sites {
		fields, found := []string{"e"}, false
		for _, st := range site.steps {
			if st.kind == stepArray {
				found = true
				break
			}
			if st.kind != stepField || st.optional {
				break
			}
			fields = append(fields, st.field)
		}
		expr := strings.Join(fields, ".")
		if !found || (shared != "" && expr != shared) {
			return "", false
		}
		shared = expr
	}
	return shared, shared != ""
}

// locateBody returns the code that returns the path to the first place in e that holds
// the target t, or nothing when ref reaches each target through fields alone.
func (rd *renderer) locateBody(ref *walkedRef) string {
	if !slices.ContainsFunc(ref.sites, func(s refSite) bool {
		return s.inElem() || s.mode() == leafSlice || s.mode() == leafMap
	}) {
		return ""
	}
	var b strings.Builder
	rd.walk(
		&b,
		ref.tree(),
		"e",
		walkLocate,
		nil,
		rd.locateLeaf,
	)
	b.WriteString("return nil")
	return b.String()
}

// locateLeaf writes code that returns path when the field at expr holds t, with the
// index or map key of the element that holds it for a slice or map field.
func (rd *renderer) locateLeaf(
	b *strings.Builder,
	expr string,
	path []string,
	mode leafMode,
) {
	found := func(path ...string) string {
		return "return []string{" + strings.Join(path, ", ") + "}"
	}
	switch mode {
	case leafRequired, leafZero:
		fmt.Fprintf(b, "if %s == t {\n%s\n}\n", rd.operand(expr), found(path...))
	case leafOptional:
		fmt.Fprintf(
			b,
			"if %s != nil && %s == t {\n%s\n}\n",
			expr,
			rd.operand("*"+expr),
			found(path...),
		)
	case leafSlice:
		rd.usesStrconv = true
		i, k := rd.nextVar("i"), rd.nextVar("k")
		fmt.Fprintf(
			b,
			"for %s, %s := range %s {\nif %s == t {\n%s\n}\n}\n",
			i,
			k,
			expr,
			rd.operand(k),
			found(slices.Concat(path, []string{"strconv.Itoa(" + i + ")"})...),
		)
	case leafMap:
		rd.usesFmt = true
		k, v := rd.nextVar("k"), rd.nextVar("v")
		fmt.Fprintf(
			b,
			"for %s, %s := range %s {\nif %s == t {\n%s\n}\n}\n",
			k,
			v,
			expr,
			rd.operand(v),
			found(slices.Concat(path, []string{"fmt.Sprint(" + k + ")"})...),
		)
	default:
		panic(fmt.Sprintf("unknown leaf mode %d", mode))
	}
}

// detachBody returns the code that removes the target t from e or resets the union
// that holds it to its empty default. It returns nothing when a site of ref can do
// neither.
func (rd *renderer) detachBody(ref *walkedRef) string {
	var resets []refSite
	clears, drops := &walkedRef{path: ref.path}, &walkedRef{path: ref.path}
	for _, s := range ref.sites {
		switch {
		case s.mode() != leafRequired:
			clears.sites = append(clears.sites, s)
		case resetAt(s.steps) >= 0:
			resets = append(resets, s)
		default:
			drops.sites = append(drops.sites, s)
		}
	}
	var b strings.Builder
	if len(drops.sites) > 0 {
		drop := rd.dropBody(drops)
		if drop == "" {
			return ""
		}
		b.WriteString(drop)
	}
	rd.resetBody(&b, resets)
	b.WriteString(rd.detachLeafBody(clears))
	return b.String()
}

// resetAt returns the index of the variant step whose union a detach resets to its
// default in place of dropping an element: the one nearest the leaf, when no array or
// map sits between them. It returns -1 when there is none.
func resetAt(steps []refStep) int {
	for i, st := range slices.Backward(steps) {
		switch {
		case st.kind == stepArray || st.kind == stepMap:
			return -1
		case st.kind == stepVariant && st.reset != "":
			return i
		}
	}
	return -1
}

// resetBody writes to b the code that resets each union of sites whose variant holds
// the target t to the empty variant its field defaults to.
func (rd *renderer) resetBody(b *strings.Builder, sites []refSite) {
	var groups []elemGroup
	for _, s := range sites {
		at := resetAt(s.steps)
		head := append(slices.Clone(s.steps[:at]), refStep{kind: stepLeaf})
		i := slices.IndexFunc(groups, func(g elemGroup) bool {
			return slices.EqualFunc(g.prefix, head, func(a, b refStep) bool {
				return a.id() == b.id()
			})
		})
		if i < 0 {
			groups = append(groups, elemGroup{prefix: head})
			i = len(groups) - 1
		}
		groups[i].suffixes = append(groups[i].suffixes, s.steps[at:])
	}
	for _, g := range groups {
		variant := g.suffixes[0][0]
		reset := variant
		reset.variant = variant.reset
		rd.walk(
			b,
			buildTree([][]refStep{g.prefix}),
			"e",
			walkWrite,
			nil,
			func(b *strings.Builder, union string, _ []string, _ leafMode) {
				rd.walk(
					b,
					buildTree(g.suffixes),
					union,
					walkRead,
					nil,
					func(b *strings.Builder, expr string, _ []string, _ leafMode) {
						fmt.Fprintf(
							b,
							"if %s == t {\n%s.Variant = %s{}\n}\n",
							rd.operand(expr),
							union,
							rd.variantGoType(reset),
						)
					},
				)
			},
		)
	}
}

// dropBody returns the code that removes from e each array element or map entry that
// holds the target t: the key itself for an array or map of keys, or else the nearest
// element or entry above the field. It returns nothing when a site of ref holds its
// field outside every array and map.
func (rd *renderer) dropBody(ref *walkedRef) string {
	if mode := ref.sites[0].mode(); mode == leafSlice || mode == leafMap {
		return rd.detachLeafBody(ref)
	}
	groups, ok := elemGroups(ref)
	if !ok {
		return ""
	}
	var b strings.Builder
	for _, g := range groups {
		rd.detachElemBody(&b, g)
	}
	return b.String()
}

// detachLeafBody returns the code that clears or removes the target t at each leaf of
// ref, whose sites hold no required field.
func (rd *renderer) detachLeafBody(ref *walkedRef) string {
	var b strings.Builder
	rd.walk(
		&b,
		ref.tree(),
		"e",
		walkWrite,
		nil,
		func(b *strings.Builder, expr string, _ []string, mode leafMode) {
			switch mode {
			case leafZero:
				fmt.Fprintf(
					b,
					"if %s == t {\n%s = %s\n}\n",
					rd.operand(expr),
					expr,
					rd.info.Zero,
				)
			case leafOptional:
				fmt.Fprintf(
					b,
					"if %s != nil && %s == t {\n%s = nil\n}\n",
					expr,
					rd.operand("*"+expr),
					expr,
				)
			case leafSlice:
				rd.usesSlices = true
				k := rd.nextVar("k")
				fmt.Fprintf(
					b,
					"%s = slices.DeleteFunc(%s, func(%s %s) bool {\nreturn %s == t\n})\n",
					expr,
					expr,
					k,
					rd.info.ElemGoType,
					rd.target(k),
				)
			case leafMap:
				k, v := rd.nextVar("k"), rd.nextVar("v")
				fmt.Fprintf(
					b,
					"for %s, %s := range %s {\nif %s == t {\ndelete(%s, %s)\n}\n}\n",
					k,
					v,
					expr,
					rd.operand(v),
					expr,
					k,
				)
			case leafRequired:
				panic("detach walk reached a required leaf")
			default:
				panic(fmt.Sprintf("unknown leaf mode %d", mode))
			}
		},
	)
	return b.String()
}

// elemGroup is the sites of a reference that share the path to the nearest array or
// map holding their required field, which drops with that array's element or map's
// entry.
type elemGroup struct {
	// prefix is the path to the array or map, ending at its step.
	prefix []refStep
	// suffixes are the paths from each element to the field.
	suffixes [][]refStep
}

// elemGroups groups the sites of ref by the path to the nearest array or map that
// holds their field. It returns false when a site holds neither.
func elemGroups(ref *walkedRef) ([]elemGroup, bool) {
	var groups []elemGroup
	for _, s := range ref.sites {
		at := -1
		for j, st := range s.steps {
			if st.kind == stepArray || st.kind == stepMap {
				at = j
			}
		}
		if at < 0 {
			return nil, false
		}
		prefix := s.steps[:at+1]
		i := slices.IndexFunc(groups, func(g elemGroup) bool {
			return slices.EqualFunc(g.prefix, prefix, func(a, b refStep) bool {
				return a.id() == b.id()
			})
		})
		if i < 0 {
			groups = append(groups, elemGroup{prefix: prefix})
			i = len(groups) - 1
		}
		groups[i].suffixes = append(groups[i].suffixes, s.steps[at+1:])
	}
	return groups, true
}

// detachElemBody writes to b the code that removes each element that holds the target t
// from the array or map of g.
func (rd *renderer) detachElemBody(b *strings.Builder, g elemGroup) {
	container := g.prefix[len(g.prefix)-1]
	elem := rd.r.ResolveTypeRef(container.elem, rd.ctx)
	holder := g.prefix[len(g.prefix)-2]
	head := append(
		slices.Clone(g.prefix[:len(g.prefix)-2]),
		refStep{kind: stepLeaf, field: holder.field},
	)
	rd.walk(
		b,
		buildTree([][]refStep{head}),
		"e",
		walkWrite,
		nil,
		func(b *strings.Builder, expr string, _ []string, _ leafMode) {
			v := rd.nextVar("v")
			if container.kind == stepMap {
				rd.usesMaps = true
				fmt.Fprintf(
					b,
					"maps.DeleteFunc(%s, func(_ %s, %s %s) bool {\n",
					expr,
					rd.r.ResolveTypeRef(container.key, rd.ctx),
					v,
					elem,
				)
			} else {
				rd.usesSlices = true
				fmt.Fprintf(
					b,
					"%s = slices.DeleteFunc(%s, func(%s %s) bool {\n",
					expr,
					expr,
					v,
					elem,
				)
			}
			rd.walk(
				b,
				buildTree(g.suffixes),
				v,
				walkRead,
				nil,
				func(b *strings.Builder, expr string, _ []string, mode leafMode) {
					if mode == leafOptional {
						fmt.Fprintf(
							b,
							"if %s != nil && %s == t {\nreturn true\n}\n",
							expr,
							rd.operand("*"+expr),
						)
						return
					}
					fmt.Fprintf(b, "if %s == t {\nreturn true\n}\n", rd.operand(expr))
				},
			)
			b.WriteString("return false\n})\n")
		},
	)
}

// retargetBody returns the code that moves e from each target that to holds to the
// target it maps to, through every leaf under nodes. A @ref array drops a moved element
// whose new target it already holds.
func (rd *renderer) retargetBody(nodes []*stepNode) string {
	var b strings.Builder
	rd.walk(
		&b,
		nodes,
		"e",
		walkWrite,
		nil,
		func(b *strings.Builder, expr string, _ []string, mode leafMode) {
			// Each statement scopes t to itself, and the walk's own variables carry a
			// number, so t shadows nothing. An index needs no parentheses around a
			// composite literal.
			const t = "t"
			switch mode {
			case leafRequired, leafZero:
				fmt.Fprintf(
					b,
					"if %s, ok := to[%s]; ok {\n%s\n}\n",
					t,
					rd.target(expr),
					rd.assign(expr),
				)
			case leafOptional:
				assign := "*" + expr + " = " + t
				if rd.info.IsID {
					assign = rd.assign(expr)
				}
				fmt.Fprintf(
					b,
					"if %s != nil {\nif %s, ok := to[%s]; ok {\n%s\n}\n}\n",
					expr,
					t,
					rd.target("*"+expr),
					assign,
				)
			case leafSlice:
				rd.retargetSlice(b, expr)
			case leafMap:
				rd.retargetMap(b, expr)
			default:
				panic(fmt.Sprintf("unknown leaf mode %d", mode))
			}
		},
	)
	return b.String()
}

// retargetSlice writes the code that moves each element of the slice at expr through
// gorp.RetargetEach.
func (rd *renderer) retargetSlice(b *strings.Builder, expr string) {
	k := rd.nextVar("k")
	set := "*" + k + " = t"
	if rd.info.IsID {
		set = rd.assign(k)
	}
	fmt.Fprintf(
		b,
		"%[1]s = gorp.RetargetEach(\n%[1]s,\nto,\n"+
			"func(%[2]s %[3]s) %[4]s {\nreturn %[5]s\n},\n"+
			"func(%[2]s *%[3]s, t %[4]s) {\n%[6]s\n},\n)\n",
		expr,
		k,
		rd.info.ElemGoType,
		rd.info.TargetType(),
		rd.target(k),
		set,
	)
}

// retargetMap writes the code that moves each value of the map at expr.
func (rd *renderer) retargetMap(b *strings.Builder, expr string) {
	k, v := rd.nextVar("k"), rd.nextVar("v")
	fmt.Fprintf(
		b,
		"for %s, %s := range %s {\nif t, ok := to[%s]; ok {\n%s\n%s[%s] = %s\n}\n}\n",
		k,
		v,
		expr,
		rd.target(v),
		rd.assign(v),
		expr,
		k,
		v,
	)
}

// operand returns the target of expr in a form that can sit in an if condition, where a
// bare composite literal does not parse.
func (rd *renderer) operand(expr string) string {
	if rd.info.IsID {
		return "(" + rd.target(expr) + ")"
	}
	return rd.target(expr)
}

// assign returns the statement that points the field at expr to the target t. A
// resource ID changes only its key, as a retarget moves within one table.
func (rd *renderer) assign(expr string) string {
	if rd.info.IsID {
		return expr + ".Key = t.Key"
	}
	return expr + " = t"
}

// renderRetarget sets the RetargetBody of info, a reference on a top-level field.
func renderRetarget(
	info *refInfo,
	field resolution.Field,
	r *resolver.Resolver,
	ctx *resolver.Context,
) {
	rd := &renderer{r: r, ctx: ctx, info: *info}
	mode := leafModeOf(field, info.IsSlice)
	leaf := []*stepNode{{step: refStep{kind: stepLeaf, field: info.GoName, mode: mode}}}
	info.RetargetBody = rd.retargetBody(leaf)
}

// variantLeaf names a union variant and its field that holds an inlined key.
type variantLeaf struct{ variant, field string }

// unionSites returns the paths from e to each union that holds the key of ref, and the
// variant fields that hold it. It returns an error when ref cannot inline.
func (rd *renderer) unionSites(
	ref *walkedRef,
) (heads [][]refStep, leaves []variantLeaf, err error) {
	fail := func(reason string) ([][]refStep, []variantLeaf, error) {
		return nil, nil, errors.Newf(
			"@ref field %s %s, so it cannot inline",
			ref.path,
			reason,
		)
	}
	var union string
	for _, s := range ref.sites {
		at := len(s.steps) - 2
		if s.mode() != leafRequired {
			return fail("is not required")
		}
		if at < 1 || s.steps[at].kind != stepVariant {
			return fail("is not a field of a union variant that a field holds")
		}
		v := s.steps[at]
		if union == "" {
			union = v.union.QualifiedName
		} else if union != v.union.QualifiedName {
			return fail("sits in different unions")
		}
		leaf := variantLeaf{variant: rd.variantGoType(v), field: s.steps[at+1].field}
		if !slices.Contains(leaves, leaf) {
			leaves = append(leaves, leaf)
		}
		heads = append(
			heads,
			append(slices.Clone(s.steps[:at]), refStep{kind: stepLeaf}),
		)
	}
	return heads, leaves, nil
}

// inlineBody returns the code that replaces each union in e whose variant holds the
// target t with the variant that the target's Inline method returns.
func (rd *renderer) inlineBody(ref *walkedRef) (string, error) {
	heads, leaves, err := rd.unionSites(ref)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(rd.info.readTarget())
	rd.walk(
		&b,
		buildTree(heads),
		"e",
		walkWrite,
		nil,
		func(b *strings.Builder, expr string, _ []string, _ leafMode) {
			for _, l := range leaves {
				v := rd.nextVar("v")
				fmt.Fprintf(
					b,
					"if %s, ok := %s.Variant.(%s); ok && %s.%s == t {\n"+
						"%s.Variant = target.Inline()\n}\n",
					v,
					expr,
					l.variant,
					v,
					l.field,
					expr,
				)
			}
		},
	)
	b.WriteString("return nil\n")
	return b.String(), nil
}

// defaultedUnions is the required unions that share the nearest value above them whose
// SetDefaults sets their defaults.
type defaultedUnions struct {
	// prefix is the path to that value, and goType is its Go type.
	prefix []refStep
	goType string
	// selectors reach each union from that value.
	selectors []string
}

// defaultedUnion returns the union at the end of head as the only one of its value: the
// element, variant, or optional struct that holds it, or else the entry. Defaults of
// the structs in between can set another default for the union than its own field does.
func (rd *renderer) defaultedUnion(head []refStep) defaultedUnions {
	fields := head[:len(head)-1]
	at := len(fields) - 1
	for at >= 0 && fields[at].kind == stepField && !fields[at].optional {
		at--
	}
	d := defaultedUnions{
		prefix: append(slices.Clone(fields[:at+1]), refStep{kind: stepLeaf}),
		goType: rd.entry,
	}
	if at >= 0 && fields[at].kind == stepVariant {
		d.goType = rd.variantGoType(fields[at])
	} else if at >= 0 {
		d.goType = rd.r.ResolveTypeRef(fields[at].elem, rd.ctx)
	}
	var selector strings.Builder
	for _, st := range fields[at+1:] {
		selector.WriteString("." + st.field)
	}
	d.selectors = []string{selector.String()}
	return d
}

// inlineDetachBody returns the code that takes the target t from each union in e whose
// variant holds it: an optional union becomes nil, and a required one its default. It
// returns nothing when a required union has no default.
func (rd *renderer) inlineDetachBody(ref *walkedRef) (string, error) {
	heads, leaves, err := rd.unionSites(ref)
	if err != nil {
		return "", err
	}
	optional, defaulted, ok := rd.groupUnions(heads)
	if !ok {
		return "", nil
	}
	var b strings.Builder
	rd.walk(
		&b,
		buildTree(optional),
		"e",
		walkWrite,
		nil,
		func(b *strings.Builder, expr string, _ []string, _ leafMode) {
			for _, l := range leaves {
				rd.openHolder(b, expr, l)
				fmt.Fprintf(b, "%s = nil\n}\n", expr)
			}
		},
	)
	for _, d := range defaulted {
		rd.walk(
			&b,
			buildTree([][]refStep{d.prefix}),
			"e",
			walkWrite,
			nil,
			func(b *strings.Builder, expr string, _ []string, _ leafMode) {
				for _, selector := range d.selectors {
					for _, l := range leaves {
						rd.openHolder(b, expr+selector, l)
						def := rd.nextVar("d")
						fmt.Fprintf(
							b,
							"var %s %s\n%s.SetDefaults()\n%s%s = %s%s\n}\n",
							def,
							d.goType,
							def,
							expr,
							selector,
							def,
							selector,
						)
					}
				}
			},
		)
	}
	return b.String(), nil
}

// groupUnions splits the unions at the ends of heads into the optional ones and the
// required ones, which it groups by the value that holds them. ok is false when a
// required union has no default.
func (rd *renderer) groupUnions(
	heads [][]refStep,
) (optional [][]refStep, defaulted []defaultedUnions, ok bool) {
	for _, head := range heads {
		holder := head[len(head)-2]
		if holder.kind == stepField && holder.optional {
			optional = append(optional, head)
			continue
		}
		if !holder.defaulted {
			return nil, nil, false
		}
		d := rd.defaultedUnion(head)
		i := slices.IndexFunc(defaulted, func(o defaultedUnions) bool {
			return slices.EqualFunc(o.prefix, d.prefix, func(a, b refStep) bool {
				return a.id() == b.id()
			})
		})
		if i < 0 {
			defaulted = append(defaulted, d)
			continue
		}
		defaulted[i].selectors = append(defaulted[i].selectors, d.selectors...)
	}
	return optional, defaulted, true
}

// openHolder opens the block of code that runs when leaf l of the union at expr holds
// the target t.
func (rd *renderer) openHolder(b *strings.Builder, expr string, l variantLeaf) {
	v := rd.nextVar("v")
	fmt.Fprintf(
		b,
		"if %s, ok := %s.Variant.(%s); ok && %s.%s == t {\n",
		v,
		expr,
		l.variant,
		v,
		l.field,
	)
}

// sameReference reports whether a and b declare the same reference.
func sameReference(a, b refInfo) bool {
	return a.OnDelete == b.OnDelete &&
		a.Kind == b.Kind &&
		a.Direction == b.Direction &&
		a.Owner == b.Owner &&
		a.Unique == b.Unique &&
		a.Acyclic == b.Acyclic &&
		a.IsID == b.IsID &&
		a.ElemGoType == b.ElemGoType &&
		a.Zero == b.Zero &&
		a.CheckBody == b.CheckBody &&
		slices.Equal(a.Tables, b.Tables)
}

// renderNestedRefs renders the references that walked found on typ, whose entries have
// the form entry and keys of the Go type keyType.
func renderNestedRefs(
	typ resolution.Type,
	walked []*walkedRef,
	ownTable, keyType string,
	entry entryForm,
	targets refdomain.Targets,
	table *resolution.Table,
	r *resolver.Resolver,
	ctx *resolver.Context,
) ([]nestedRef, error) {
	out := make([]nestedRef, 0, len(walked))
	for _, ref := range walked {
		info, split, err := walkedRefInfo(typ, ref, ownTable, targets, table, r, ctx)
		if err != nil {
			return nil, err
		}
		if split {
			parts, err := renderNestedRefs(
				typ, ref.byVariant(), ownTable, keyType, entry, targets, table, r, ctx,
			)
			if err != nil {
				return nil, err
			}
			out = append(out, parts...)
			continue
		}
		var structField strings.Builder
		for seg := range strings.SplitSeq(ref.path, ".") {
			structField.WriteString(naming.ToPascalCase(seg))
		}
		info.StructField = naming.LowerFirst(structField.String())
		rd := &renderer{r: r, ctx: ctx, info: info, entry: entry.name}
		nr := nestedRef{
			refInfo:     info,
			KeyType:     keyType,
			entryForm:   entry,
			TargetsBody: rd.targetsBody(ref),
		}
		switch info.OnDelete {
		case "Inline":
			nr.InlineBody, err = rd.inlineBody(ref)
			if err == nil {
				nr.DetachBody, err = rd.inlineDetachBody(ref)
			}
		default:
			nr.DetachBody = rd.detachBody(ref)
		}
		if err != nil {
			return nil, errors.Wrap(err, typ.QualifiedName)
		}
		nr.RetargetBody = rd.retargetBody(ref.tree())
		nr.LocateBody = rd.locateBody(ref)
		if info.Drops() {
			nr.DropBody = rd.dropBody(ref)
		}
		nr.usesSlices, nr.usesMaps = rd.usesSlices, rd.usesMaps
		nr.usesStrconv, nr.usesFmt = rd.usesStrconv, rd.usesFmt
		out = append(out, nr)
	}
	return out, nil
}

// canMix reports whether the sites of r can hold their targets in different shapes: a
// required and an optional key of a reference that refuses the delete of its target.
func (r *walkedRef) canMix() bool {
	return !slices.ContainsFunc(r.sites, func(s refSite) bool {
		onDelete, _, _ := refMode(s.field)
		return onDelete != "Restrict" ||
			s.mode() != leafRequired && s.mode() != leafOptional
	})
}

// walkedRefInfo returns the reference that every site of ref holds, and true when the
// sites differ only in direction. It returns an error when the sites differ in shape,
// unless ref can mix them, or in anything else.
func walkedRefInfo(
	typ resolution.Type,
	ref *walkedRef,
	ownTable string,
	targets refdomain.Targets,
	table *resolution.Table,
	r *resolver.Resolver,
	ctx *resolver.Context,
) (refInfo, bool, error) {
	mode := ref.sites[0].mode()
	for _, s := range ref.sites[1:] {
		if s.mode() != mode && !ref.canMix() {
			return refInfo{}, false, errors.Newf(
				"%s: @ref field %s holds targets in different shapes",
				typ.QualifiedName,
				ref.path,
			)
		}
	}
	inElem := mode == leafMap || mode == leafRequired && !slices.ContainsFunc(
		ref.sites,
		func(s refSite) bool { return !s.inElem() && resetAt(s.steps) < 0 },
	)
	extract := func(s refSite) (refInfo, error) {
		named := s.field
		named.Name = ref.path
		info, err := extractRef(typ, named, ownTable, inElem, targets, table, r, ctx)
		if s.direction != refdomain.None {
			info.Direction = s.direction
		}
		return info, err
	}
	info, err := extract(ref.sites[0])
	if err != nil {
		return refInfo{}, false, err
	}
	split := false
	for _, s := range ref.sites[1:] {
		o, err := extract(s)
		if err != nil {
			return refInfo{}, false, err
		}
		split = split || o.Direction != info.Direction
		o.Direction = info.Direction
		if !sameReference(info, o) {
			return refInfo{}, false, errors.Newf(
				"%s: @ref field %s declares different references in its variants",
				typ.QualifiedName,
				ref.path,
			)
		}
	}
	return info, split, nil
}

// referencesInfo holds extracted data about a @retrieve references type, which a
// generic table stores and which only needs its references generated.
type referencesInfo struct {
	GoName  string
	KeyType string
	Refs    []nestedRef
	entryForm
}

// FuncName returns the name of the unexported function that returns the references.
func (r referencesInfo) FuncName() string {
	return naming.LowerFirst(r.GoName) + "References"
}

func (r referencesInfo) needsSlices() bool {
	return slices.ContainsFunc(
		r.Refs,
		func(ref nestedRef) bool { return ref.usesSlices },
	)
}

func (r referencesInfo) needsMaps() bool {
	return slices.ContainsFunc(r.Refs, func(ref nestedRef) bool { return ref.usesMaps })
}

func (r referencesInfo) needsStrconv() bool {
	return slices.ContainsFunc(
		r.Refs,
		func(ref nestedRef) bool { return ref.usesStrconv },
	)
}

func (r referencesInfo) needsFmt() bool {
	return slices.ContainsFunc(r.Refs, func(ref nestedRef) bool { return ref.usesFmt })
}

// Inputs returns the inputs that the references read.
func (r referencesInfo) Inputs() []refInput { return refInputs(refInfos(r.Refs)) }

func (r referencesInfo) needsErrors() bool {
	return slices.ContainsFunc(refInfos(r.Refs), refInfo.checks)
}

func extractReferencesInfo(
	typ resolution.Type,
	table *resolution.Table,
	targets refdomain.Targets,
	r *resolver.Resolver,
	ctx *resolver.Context,
) (referencesInfo, error) {
	if len(resolution.TypeParams(typ.Form)) > 0 {
		return referencesInfo{}, errors.Newf(
			"%s: @retrieve references does not support a generic type",
			typ.QualifiedName,
		)
	}
	var keyField *resolution.Field
	fields, _ := resolution.RecordFields(typ, table)
	for i := range fields {
		if plugindomain.HasDomainFromField(fields[i], "key") {
			keyField = &fields[i]
			break
		}
	}
	if keyField == nil {
		return referencesInfo{}, errors.Newf(
			"%s: @retrieve references needs a @key field",
			typ.QualifiedName,
		)
	}
	walked, err := newRefWalker(table).walk(typ)
	if err != nil {
		return referencesInfo{}, err
	}
	if len(walked) == 0 {
		return referencesInfo{}, errors.Newf(
			"%s: @retrieve references needs a @ref field",
			typ.QualifiedName,
		)
	}
	goName := naming.GetGoName(typ)
	entry := entryForm{name: goName}
	keyType := r.ResolveTypeRef(keyField.Type, ctx)
	ownTable := plugindomain.GetStringFromType(typ, "resource", "type")
	refs, err := renderNestedRefs(
		typ, walked, ownTable, keyType, entry, targets, table, r, ctx,
	)
	if err != nil {
		return referencesInfo{}, err
	}
	return referencesInfo{
		GoName:    goName,
		KeyType:   keyType,
		Refs:      refs,
		entryForm: entry,
	}, nil
}
