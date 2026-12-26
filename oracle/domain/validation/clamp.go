// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package validation

import (
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// ClampMaxRule is the name of the rule that `@validate clamp_max <field>` sets on a
// number field.
const ClampMaxRule = "clamp_max"

// Clamp is a clamp_max rule on a field of a struct. A parse that gives Field a value
// above the value of Max sets Field to the value of Max.
type Clamp struct {
	// Field is the name of the field that the rule lowers.
	Field string
	// Max is the name of the field whose value bounds Field.
	Max string
}

// ParseClampMax returns the name of the field that the clamp_max rule of domains names,
// or "" when domains set none. It returns an error when the rule is malformed.
func ParseClampMax(domains map[string]resolution.Domain) (string, error) {
	expr, ok := domains["validate"].Expressions.Find(ClampMaxRule)
	if !ok {
		return "", nil
	}
	if len(expr.Values) != 1 || expr.Values[0].Kind != resolution.ValueKindIdent {
		return "", errors.New("must be clamp_max <field>")
	}
	return expr.Values[0].IdentValue, nil
}

// Clamps returns the clamp_max rules on the fields of t, inherited fields included, in
// field order. It skips a malformed rule, which the analyzer rejects.
func Clamps(t resolution.Type, table *resolution.Table) []Clamp {
	fields, _ := resolution.RecordFields(t, table)
	var clamps []Clamp
	for _, f := range fields {
		if bound, err := ParseClampMax(f.Domains); err == nil && bound != "" {
			clamps = append(clamps, Clamp{Field: f.Name, Max: bound})
		}
	}
	return clamps
}

// ParentClamps returns the clamp_max rules on the fields of the parents that the
// struct t extends, or an empty set when t is not a struct.
func ParentClamps(t resolution.Type, table *resolution.Table) set.Set[Clamp] {
	parents := make(set.Set[Clamp])
	form, ok := t.Form.(resolution.StructForm)
	if !ok {
		return parents
	}
	for _, ref := range form.Extends {
		if parent, _, ok := resolution.Dealias(ref, table); ok {
			parents.Add(Clamps(parent, table)...)
		}
	}
	return parents
}
