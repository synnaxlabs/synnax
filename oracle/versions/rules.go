// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions

import (
	"maps"
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/diagnostics"
)

// ApplyRules gives each live declaration, struct field, and inline union variant field
// of a current surface the validation rules that its version files state on it, so
// every generator reads the rules the version package checks. Rules copied from a
// mixin through extends do not count; rules a patch carries from an earlier version of
// the same declaration do. It reports an error for a live @validate on a member whose
// version files state rules.
func ApplyRules(table *resolution.Table, r *Resolver, diag *diagnostics.Files) error {
	for _, livePath := range slices.Sorted(maps.Keys(r.Chains())) {
		chain := r.Chains()[livePath]
		if len(chain.Numbers) == 0 {
			continue
		}
		ended, err := r.Ended(livePath)
		if err != nil {
			return err
		}
		if ended {
			continue
		}
		surf, err := r.Surface(livePath, chain.Current())
		if err != nil {
			return err
		}
		for _, t := range table.Types {
			def, ok := surf[t.Name]
			if !ok || t.FilePath != livePath+".oracle" {
				continue
			}
			definer, err := r.File(livePath, def.Version)
			if err != nil {
				return err
			}
			owners, err := declarations(r, chain, t.Name)
			if err != nil {
				return err
			}
			a := ruleApplier{
				table:   table,
				diag:    diag,
				file:    t.FilePath,
				version: chain.FilePath(def.Version) + ".oracle",
				owners:  owners,
			}
			a.applyType(t.Name, t, def.Type, definer.Table)
		}
	}
	return nil
}

// declarations returns the declaration nodes of name in every version file of chain.
func declarations(r *Resolver, chain Chain, name string) ([]antlr.Tree, error) {
	var nodes []antlr.Tree
	for _, n := range chain.Numbers {
		f, err := r.File(chain.LivePath(), n)
		if err != nil {
			return nil, err
		}
		for _, t := range f.Defined {
			if node, ok := t.AST.(antlr.Tree); ok && t.Name == name {
				nodes = append(nodes, node)
			}
		}
	}
	return nodes, nil
}

type ruleApplier struct {
	table         *resolution.Table
	diag          *diagnostics.Files
	file, version string
	owners        []antlr.Tree
}

// applyType applies def's rules to the live type t, named name in errors, and to the
// inline variant payloads of a union, whose version declarations resolve in defTable.
func (a ruleApplier) applyType(
	name string, t, def resolution.Type, defTable *resolution.Table,
) {
	t.Domains = a.apply(name, t.Domains, a.ownRules(def.Domains))
	switch form := t.Form.(type) {
	case resolution.StructForm:
		form.Fields = a.applyFields(name, form.Fields, def.Form)
		t.Form = form
	case resolution.UnionForm:
		defForm, ok := def.Form.(resolution.UnionForm)
		if !ok {
			break
		}
		for _, v := range form.Variants {
			idx := slices.IndexFunc(
				defForm.Variants,
				func(d resolution.UnionVariant) bool {
					return d.Name == v.Name
				},
			)
			if !v.Inline || idx < 0 || !defForm.Variants[idx].Inline {
				continue
			}
			payload, ok := v.Type.Resolve(a.table)
			if !ok {
				continue
			}
			defPayload, ok := defForm.Variants[idx].Type.Resolve(defTable)
			if !ok {
				continue
			}
			a.applyType(name+"."+v.Name, payload, defPayload, defTable)
		}
	}
	a.replace(t)
}

func (a ruleApplier) replace(t resolution.Type) {
	for i := range a.table.Types {
		if a.table.Types[i].QualifiedName == t.QualifiedName {
			a.table.Types[i] = t
			return
		}
	}
}

func (a ruleApplier) applyFields(
	name string, fields []resolution.Field, form resolution.TypeForm,
) []resolution.Field {
	defForm, ok := form.(resolution.StructForm)
	if !ok {
		return fields
	}
	out := slices.Clone(fields)
	for i, f := range out {
		idx := slices.IndexFunc(defForm.Fields, func(d resolution.Field) bool {
			return d.Name == f.Name
		})
		if idx < 0 {
			continue
		}
		own := a.ownRules(defForm.Fields[idx].Domains)
		out[i].Domains = a.apply(name+"."+f.Name, f.Domains, own)
	}
	return out
}

// apply returns live with the version rules own set in place of none.
func (a ruleApplier) apply(
	name string, live map[string]resolution.Domain, own resolution.Domain,
) map[string]resolution.Domain {
	if len(own.Expressions) == 0 {
		return live
	}
	if _, ok := live["validate"]; ok {
		a.diag.Report(a.file, diagnostics.Errorf(nil,
			"%s states @validate, but %s states its rules: delete it from %s",
			name, a.version, a.file,
		))
		return live
	}
	out := maps.Clone(live)
	if out == nil {
		out = make(map[string]resolution.Domain, 1)
	}
	out["validate"] = own
	return out
}

// ownRules returns the @validate expressions in domains that a version declaration of
// the member states, leaving out ones copied from a mixin.
func (a ruleApplier) ownRules(domains map[string]resolution.Domain) resolution.Domain {
	d := domains["validate"]
	d.Expressions = slices.DeleteFunc(slices.Clone(d.Expressions), func(
		e resolution.Expression,
	) bool {
		return e.AST == nil || !slices.ContainsFunc(a.owners, func(o antlr.Tree) bool {
			return descends(e.AST, o)
		})
	})
	return d
}

func descends(node, ancestor antlr.Tree) bool {
	for n := node; n != nil; n = n.GetParent() {
		if n == ancestor {
			return true
		}
	}
	return false
}
