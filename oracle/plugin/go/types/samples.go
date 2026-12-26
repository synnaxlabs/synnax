// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

import (
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
)

// samplesPerReadData is the template view of the max_samples_per_read check of a
// struct.
type samplesPerReadData struct {
	// Field is the wire name of the sample rate field, which holds the error.
	Field string
	// SampleRate, StreamRate, and Items are the Go names of the rule's fields.
	SampleRate, StreamRate, Items string
	// Flag is the Go name of the bool field that decides if an item counts, or empty
	// when every item counts.
	Flag string
	// Not is "!" when an item counts while Flag is false.
	Not string
	// Base marks union items that read Flag through their Base accessor.
	Base bool
	// Variants are the Go types of the variants of union items without a Base
	// accessor, which a type switch reads Flag from.
	Variants []string
	// Unset is whether an item with no variant counts.
	Unset bool
	Max   int64
	// Message is the quoted error message.
	Message string
}

// goSamplesPerRead returns the max_samples_per_read check of the struct t, or nil when
// t has none.
func goSamplesPerRead(t resolution.Type, data *templateData) *samplesPerReadData {
	rule := validation.SamplesPerReadOf(t)
	if rule == nil {
		return nil
	}
	fields := lo.KeyBy(
		resolution.UnifiedFields(t, data.table),
		func(f resolution.Field) string { return f.Name },
	)
	items := fields[rule.Items]
	d := &samplesPerReadData{
		Field:      casing.FieldSnake(rule.SampleRate),
		SampleRate: naming.GetFieldName(fields[rule.SampleRate]),
		StreamRate: naming.GetFieldName(fields[rule.StreamRate]),
		Items:      naming.GetFieldName(items),
		Max:        rule.Max,
		Message:    strconv.Quote(rule.Message()),
		Unset:      !rule.Counted,
	}
	if rule.Flag == "" {
		return d
	}
	if !rule.Counted {
		d.Not = "!"
	}
	itemRef := items.Type.TypeArgs[0]
	item, unionRef, _ := resolution.Dealias(itemRef, data.table)
	form, isUnion := item.Form.(resolution.UnionForm)
	if !isUnion {
		flag := lo.Must(lo.Find(
			resolution.UnifiedFields(item, data.table),
			func(f resolution.Field) bool { return f.Name == rule.Flag },
		))
		d.Flag = naming.GetFieldName(flag)
		return d
	}
	variant := form.Variants[0]
	flag := lo.Must(lo.Find(
		resolution.UnifiedVariantFields(item, variant, data.table),
		func(f resolution.Field) bool { return f.Name == rule.Flag },
	))
	d.Flag = naming.GetFieldName(flag)
	if base, ok := resolver.SharedBase(form, "go", data.table); ok {
		if parent, ok := base.Resolve(data.table); ok && lo.ContainsBy(
			resolution.UnifiedFields(parent, data.table),
			func(f resolution.Field) bool { return f.Name == rule.Flag },
		) {
			d.Base = true
			return d
		}
	}
	unionType := stripPointer(data.resolver.ResolveTypeRef(unionRef, data.ctx))
	for _, v := range form.Variants {
		d.Variants = append(
			d.Variants,
			casing.QualifiedVariantTypeName(unionType, v.Name, "."),
		)
	}
	return d
}

// clampData is the template view of a clamp_max rule on a field of a struct.
type clampData struct {
	// Field and Max are the Go names of the clamped field and of the field that bounds
	// it.
	Field, Max string
	// Bounds are the conditions that each of the two fields must meet for the clamp to
	// run, so a field out of its own bounds fails its check instead.
	Bounds []boundData
}

// boundData is a condition of the form `<receiver>.Field Op Value`.
type boundData struct {
	Field, Op, Value string
}

// numberBounds returns the conditions of the min, gt, and max rules of the number
// field.
func numberBounds(field resolution.Field, data *templateData) []boundData {
	rules := validation.FieldRules(field, data.table)
	name := naming.GetFieldName(field)
	var bounds []boundData
	if rules.Min != nil {
		bounds = append(bounds, boundData{name, ">=", numberLiteral(rules.Min)})
	}
	if rules.GT != nil {
		bounds = append(bounds, boundData{name, ">", numberLiteral(rules.GT)})
	}
	if rules.Max != nil {
		bounds = append(bounds, boundData{name, "<=", numberLiteral(rules.Max)})
	}
	return bounds
}

// goClamps returns the clamp_max rules on the fields of the struct t, inherited fields
// included.
func goClamps(t resolution.Type, data *templateData) []clampData {
	clamps := validation.Clamps(t, data.table)
	if len(clamps) == 0 {
		return nil
	}
	fields := lo.KeyBy(
		resolution.UnifiedFields(t, data.table),
		func(f resolution.Field) string { return f.Name },
	)
	return lo.Map(clamps, func(c validation.Clamp, _ int) clampData {
		field, bound := fields[c.Field], fields[c.Max]
		return clampData{
			Field: naming.GetFieldName(field),
			Max:   naming.GetFieldName(bound),
			Bounds: append(
				numberBounds(field, data),
				numberBounds(bound, data)...,
			),
		}
	})
}
