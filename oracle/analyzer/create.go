// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer

import (
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/diagnostics"
)

// synthesizeCreateTypes derives an input projection type for every struct or union
// marked `@create`. The derived type extends the base (mirroring a struct's generic
// type parameters) and omits every `@output` field, and carries `@ts use_input` plus
// `omit` for Go, Python, protobuf, and C++, so the existing New codegen produces the
// input projection only where it adds value: a `z.input` type in TypeScript, and
// nothing elsewhere (where the base is reused, since its defaulted fields are already
// optional at construction).
//
// A struct synthesizes the namespace-canonical `New` (one per namespace: a hand-written
// New is respected, and only the first @create struct wins). A union named after its
// namespace (`view.View`) is the namespace's core item and claims `New` too, unless a
// struct declared before it already did. Any other union synthesizes `New`+its type
// name (e.g. `Tab` derives `NewTab`), so a namespace may hold both a struct `New` and
// any number of union projections without colliding.
//
// Defaulted fields become optional automatically through `z.input`, so they need no
// per-field handling here.
func synthesizeCreateTypes(c *analysisCtx) {
	var created []resolution.Type
	var structNewSynthesized bool
	for _, typ := range c.table.Types {
		if !c.owns(typ) {
			continue
		}
		if _, ok := typ.Domains["create"]; !ok {
			continue
		}
		switch form := typ.Form.(type) {
		case resolution.StructForm:
			// Only one New can exist per namespace; skip once one is synthesized (or
			// a hand-written New already occupies the name) so a second @create struct
			// can't collide on table.Add.
			if structNewSynthesized {
				continue
			}
			if _, exists := c.table.Get(c.namespace + ".New"); exists {
				structNewSynthesized = true
				continue
			}
			created = append(created, structNewType(c, typ, form))
			structNewSynthesized = true
		case resolution.UnionForm:
			name := "New" + typ.Name
			if casing.TypeSnake(typ.Name) == c.namespace && !structNewSynthesized {
				name = "New"
				structNewSynthesized = true
			}
			qname := c.namespace + "." + name
			if _, exists := c.table.Get(qname); exists {
				continue
			}
			created = append(created, resolution.Type{
				Name:          name,
				Namespace:     c.namespace,
				QualifiedName: qname,
				FilePath:      c.filePath,
				Form: resolution.StructForm{
					Extends:       []resolution.TypeRef{{Name: typ.QualifiedName}},
					OmittedFields: unionCreateOmittedFields(form, c.table),
				},
				Domains: newTypeDomains(typ),
			})
		}
	}
	for _, t := range created {
		if err := c.table.Add(t); err != nil {
			c.diag.Add(
				diagnostics.Errorf(nil, "failed to synthesize New type: %v", err),
			)
		}
	}
}

// structNewType returns the New type of a @create struct, which omits its @output
// fields.
func structNewType(
	c *analysisCtx, typ resolution.Type, form resolution.StructForm,
) resolution.Type {
	return resolution.Type{
		Name:          "New",
		Namespace:     c.namespace,
		QualifiedName: c.namespace + ".New",
		FilePath:      c.filePath,
		Form: resolution.StructForm{
			TypeParams:    form.TypeParams,
			Extends:       []resolution.TypeRef{{Name: typ.QualifiedName}},
			OmittedFields: outputFields(typ, c.table),
		},
		Domains: newTypeDomains(typ),
	}
}

// unionCreateOmittedFields returns the @output field names contributed by a union's
// shared base structs (its Extends), which the derived New omits. Only shared-base
// fields are eligible: they appear in every variant, so a non-distributive Omit over
// the union input type is sound. Variant-specific @output fields are not projected out.
func unionCreateOmittedFields(
	form resolution.UnionForm,
	table *resolution.Table,
) []string {
	var omitted []string
	for _, ext := range form.Extends {
		if base, _, ok := resolution.Dealias(ext, table); ok {
			omitted = append(omitted, outputFields(base, table)...)
		}
	}
	return omitted
}

// outputFields returns the names of the @output fields of a struct, inherited fields
// included.
func outputFields(typ resolution.Type, table *resolution.Table) []string {
	var names []string
	for _, f := range resolution.UnifiedFields(typ, table) {
		if _, ok := f.Domains["output"]; ok {
			names = append(names, f.Name)
		}
	}
	return names
}

// newTypeDomains builds the domains for a synthesized New. It inherits the base type's
// TypeScript output path (so the New lands in the same file) and adds `use_input` and
// `type_only` for TS, so the New emits only as an input-typed type referencing the base
// schema, never as its own runtime zod const. The New is omitted from Go, Python,
// protobuf, and C++, where the base struct is reused rather than a distinct input type:
// in those languages defaulted fields are already optional at construction, so a New
// projection adds nothing the base does not already provide.
//
// The base's `name` expression is deliberately dropped from the TS domain: the New is a
// distinct sibling that emits under its own name (`New`), so it must not adopt the
// base's
// renamed identifier (which would collide with the base).
func newTypeDomains(base resolution.Type) map[string]resolution.Domain {
	domains := map[string]resolution.Domain{
		"go":  {Name: "go", Expressions: resolution.Expressions{{Name: "omit"}}},
		"pb":  {Name: "pb", Expressions: resolution.Expressions{{Name: "omit"}}},
		"cpp": {Name: "cpp", Expressions: resolution.Expressions{{Name: "omit"}}},
		"py":  {Name: "py", Expressions: resolution.Expressions{{Name: "omit"}}},
	}
	tsExprs := inheritedNewExpressions(base, "ts")
	tsExprs = append(
		tsExprs,
		resolution.Expression{Name: "use_input"},
		resolution.Expression{Name: "type_only"},
	)
	domains["ts"] = resolution.Domain{Name: "ts", Expressions: tsExprs}
	return domains
}

// inheritedNewExpressions returns the base type's expressions for the given domain with
// the `name` expression removed, so a synthesized New inherits output paths, omission,
// and behavioral flags but emits under its own name rather than the base's. Returns an
// empty slice when the base has no such domain.
func inheritedNewExpressions(
	base resolution.Type,
	domain string,
) resolution.Expressions {
	d, ok := base.Domains[domain]
	if !ok {
		return resolution.Expressions{}
	}
	out := make(resolution.Expressions, 0, len(d.Expressions))
	for _, e := range d.Expressions {
		if e.Name == "name" {
			continue
		}
		out = append(out, e)
	}
	return out
}
