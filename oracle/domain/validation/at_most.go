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
	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// AtMostRule is the name of the rule that `@validate lte <field>` sets on a number
// field.
const AtMostRule = "lte"

// AtMost is an lte rule on a field of a struct. A save refuses a Field above Max. A
// parse never does, since a stored value can break the rule. A parse that gets only one
// of the two fields moves the default of the other to the given value when the pair
// would break the rule.
type AtMost struct {
	// Field is the name of the field that has the rule.
	Field string
	// Max is the name of the field whose value bounds Field.
	Max string
}

// Message returns the error message of the rule, the same in every language.
func (a AtMost) Message() string {
	return "must be less than or equal to the " + words(a.Max)
}

// ParseAtMost returns the name of the field that the lte rule of domains names, or ""
// when domains set none. It returns an error when the rule is malformed.
func ParseAtMost(domains map[string]resolution.Domain) (string, error) {
	expr, ok := domains["validate"].Expressions.Find(AtMostRule)
	if !ok {
		return "", nil
	}
	if len(expr.Values) != 1 || expr.Values[0].Kind != resolution.ValueKindIdent {
		return "", errors.New("must be lte <field>")
	}
	return expr.Values[0].IdentValue, nil
}

// AtMosts returns the lte rules on the fields of t, inherited fields included, in field
// order. It skips a malformed rule, which the analyzer rejects.
func AtMosts(t resolution.Type, table *resolution.Table) []AtMost {
	fields, _ := resolution.RecordFields(t, table)
	var rules []AtMost
	for _, f := range fields {
		if bound, err := ParseAtMost(f.Domains); err == nil && bound != "" {
			rules = append(rules, AtMost{Field: f.Name, Max: bound})
		}
	}
	return rules
}

// OwnAtMosts returns the lte rules on the fields of t that no parent of t has.
func OwnAtMosts(t resolution.Type, table *resolution.Table) []AtMost {
	inherited := make(set.Set[AtMost])
	if form, ok := t.Form.(resolution.StructForm); ok {
		for _, ref := range form.Extends {
			if parent, _, ok := resolution.Dealias(ref, table); ok {
				inherited.Add(AtMosts(parent, table)...)
			}
		}
	}
	return lo.Reject(AtMosts(t, table), func(a AtMost, _ int) bool {
		return inherited.Contains(a)
	})
}
