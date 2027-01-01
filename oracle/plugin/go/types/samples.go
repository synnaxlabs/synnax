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

// atMostData is the template view of an lte rule on a field of a struct.
type atMostData struct {
	// Field and Max are the Go names of the field and of the field that bounds it.
	Field, Max string
	// Bounds are the conditions of the min, gt, and max rules of both fields. A default
	// moves only to a value that meets them, so a value out of its own bounds gives no
	// second error on the other field.
	Bounds []boundData
	// Type is the Go type of both fields.
	Type string
	// JSONName and Message are the error path and the message of the rule. JSONMax is
	// the path of the field that bounds it.
	JSONName, JSONMax, Message string
}

// boundData is a condition of the form `value Op Value`.
type boundData struct {
	Op, Value string
}

// numberBounds returns the conditions of the min, gt, and max rules of fields, each
// once.
func numberBounds(data *templateData, fields ...resolution.Field) []boundData {
	var bounds []boundData
	for _, field := range fields {
		rules := validation.FieldRules(field, data.table)
		if rules.Min != nil {
			bounds = append(bounds, boundData{">=", numberLiteral(rules.Min)})
		}
		if rules.GT != nil {
			bounds = append(bounds, boundData{">", numberLiteral(rules.GT)})
		}
		if rules.Max != nil {
			bounds = append(bounds, boundData{"<=", numberLiteral(rules.Max)})
		}
	}
	return lo.Uniq(bounds)
}

// goAtMosts returns the view of rules, which are lte rules on the fields of the struct
// t, inherited fields included.
func goAtMosts(
	t resolution.Type,
	rules []validation.AtMost,
	data *templateData,
) []atMostData {
	if len(rules) == 0 {
		return nil
	}
	fields := lo.KeyBy(
		resolution.UnifiedFields(t, data.table),
		func(f resolution.Field) string { return f.Name },
	)
	return lo.Map(rules, func(rule validation.AtMost, _ int) atMostData {
		field, bound := fields[rule.Field], fields[rule.Max]
		return atMostData{
			Field:    naming.GetFieldName(field),
			Max:      naming.GetFieldName(bound),
			Bounds:   numberBounds(data, field, bound),
			Type:     data.resolver.ResolveTypeRef(field.Type, data.ctx),
			JSONName: field.Name,
			JSONMax:  bound.Name,
			Message:  rule.Message(),
		}
	})
}
