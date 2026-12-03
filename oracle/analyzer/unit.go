// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer

import (
	"cmp"
	"maps"
	"slices"
	"strconv"

	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/diagnostics"
)

// requireUnits errors on a number without a unit in a default or a @validate rule of a
// field or a type whose type is telem.TimeSpan or telem.Rate.
func requireUnits(table *resolution.Table, diag *diagnostics.Files) {
	rules := func(t resolution.Type, name string, u unit, d resolution.Domain) {
		for _, expr := range d.Expressions {
			for _, v := range expr.Values {
				if v.UnitLiteral != "" || !isNumber(v) {
					continue
				}
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"%s has a %s rule of %s, but its type is telem.%s. Write the "+
						"value with a unit: @validate %s %s.",
					name, expr.Name, numberText(v), u.typ, expr.Name, u.literal(v),
				))
			}
		}
	}
	for _, t := range table.Types {
		switch form := t.Form.(type) {
		case resolution.AliasForm, resolution.DistinctForm:
			ref := resolution.TypeRef{Name: t.QualifiedName}
			if u, ok := unitOfType(ref, table); ok {
				rules(t, t.QualifiedName, u, t.Domains["validate"])
			}
		case resolution.StructForm:
			for _, f := range resolution.OwnedFields(t, form, table) {
				u, ok := unitOfType(f.Type, table)
				if !ok {
					continue
				}
				rules(t, t.QualifiedName+"."+f.Name, u, f.Domains["validate"])
				d := f.Default
				if d == nil || d.UnitLiteral != "" || !isNumber(*d) {
					continue
				}
				diag.Report(t.Namespace+".oracle", diagnostics.Errorf(nil,
					"default %s on field %q in %q has no unit, but the field's type "+
						"is telem.%s. Write the value with a unit: = %s.",
					numberText(*d), f.Name, t.Name, u.typ, u.literal(*d),
				))
			}
		}
	}
}

// unitOfType returns the unit that values of ref take, and false when ref is not a
// telem type with a unit.
func unitOfType(ref resolution.TypeRef, table *resolution.Table) (unit, bool) {
	for _, u := range []unit{durationUnit, rateUnit} {
		if isTelemType(ref, table, u.typ) {
			return u, true
		}
	}
	return unit{}, false
}

// isNumber reports whether v is an int or a float.
func isNumber(v resolution.ExpressionValue) bool {
	return v.Kind == resolution.ValueKindInt || v.Kind == resolution.ValueKindFloat
}

// numberText renders the number v as the schema wrote it.
func numberText(v resolution.ExpressionValue) string {
	if v.Kind == resolution.ValueKindInt {
		return strconv.FormatInt(v.IntValue, 10)
	}
	return strconv.FormatFloat(v.FloatValue, 'f', -1, 64)
}

// literal renders the number v, in the base unit of u, as a literal of u in the largest
// unit that keeps it whole, such as 100ms for 100000000 or 1kHz for 1000.
func (u unit) literal(v resolution.ExpressionValue) string {
	if v.Kind == resolution.ValueKindInt && v.IntValue == 0 {
		return u.zero
	}
	sizes := durationUnits
	if u == rateUnit {
		sizes = rateUnits
	}
	suffixes := slices.SortedFunc(maps.Keys(sizes), func(a, b string) int {
		return cmp.Compare(sizes[b], sizes[a])
	})
	if v.Kind == resolution.ValueKindInt {
		for _, suffix := range suffixes {
			if v.IntValue%sizes[suffix] == 0 {
				return strconv.FormatInt(v.IntValue/sizes[suffix], 10) + suffix
			}
		}
	}
	return numberText(v) + suffixes[len(suffixes)-1]
}
