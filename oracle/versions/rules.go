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

// ApplyRules gives each live declaration and struct field of a current surface the
// validation rules that its version file states on it, so every generator reads the
// rules the version package checks. Rules a version file inherits through extends do
// not count. It reports an error for a live @validate on a member whose version file
// states rules.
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
		for i, t := range table.Types {
			def, ok := surf[t.Name]
			if !ok || t.FilePath != livePath+".oracle" {
				continue
			}
			a := ruleApplier{
				diag:    diag,
				file:    t.FilePath,
				version: chain.FilePath(def.Version) + ".oracle",
			}
			t.Domains = a.apply(
				t.Name,
				t.Domains,
				ownRules(def.Type.Domains, def.Type.AST),
			)
			if form, ok := t.Form.(resolution.StructForm); ok {
				form.Fields = a.applyFields(t.Name, form.Fields, def.Type.Form)
				t.Form = form
			}
			table.Types[i] = t
		}
	}
	return nil
}

type ruleApplier struct {
	diag          *diagnostics.Files
	file, version string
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
		d := defForm.Fields[idx]
		out[i].Domains = a.apply(name+"."+f.Name, f.Domains, ownRules(d.Domains, d.AST))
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

// ownRules returns the @validate expressions in domains that the declaration node
// states itself, leaving out ones inherited from a parent.
func ownRules(domains map[string]resolution.Domain, node any) resolution.Domain {
	d := domains["validate"]
	owner, ok := node.(antlr.Tree)
	if !ok {
		return d
	}
	d.Expressions = slices.DeleteFunc(slices.Clone(d.Expressions), func(
		e resolution.Expression,
	) bool {
		return e.AST == nil || !descends(e.AST, owner)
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
