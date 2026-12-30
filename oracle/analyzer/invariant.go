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
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
)

// checkOptionalDefaultInvariant enforces that a field is never both nullable (`?`) and
// carrying a static default. The two are mutually exclusive models for an absent value:
// a nullable field derives its default from absence (null/None), while a defaulted
// field is required and value-filled. Declaring both is contradictory, so the schema is
// rejected at analysis time. The check is structural and applies to every field type,
// not just the cases checkDefaultInvariant can settle.
func checkOptionalDefaultInvariant(c *analysisCtx) {
	for _, typ := range c.table.Types {
		if !c.owns(typ) {
			continue
		}
		form, ok := typ.Form.(resolution.StructForm)
		if !ok {
			continue
		}
		for _, f := range form.Fields {
			if f.Default == nil || !f.Optional {
				continue
			}
			c.diag.Add(diagnostics.Errorf(
				nil,
				"field %q in %q is both nullable (`?`) and has a default; the two are "+
					"mutually exclusive. Drop the `?` to make it a required defaulted "+
					"field, or drop the default to make it a plain nullable field.",
				f.Name, typ.Name,
			))
		}
	}
}

// checkDefaultInvariant enforces the default invariant: a required field that carries a
// static default must either default to its type's zero value, or have a type whose
// zero value is not a valid value. When neither holds, value-based default-filling
// could overwrite a deliberate zero (a `precision` of 0, a `visible` of false), so the
// schema is rejected at analysis time.
//
// The check is conservative. It decides only the cases it can settle without
// introspecting validation bounds (booleans and integer enums) and abstains otherwise,
// so it never reports a false positive. Numeric and string bounds are handled in a
// follow-up. A field whose zero is valid keeps a non-zero default by joining a
// `@default group`; see checkDefaultGroups.
func checkDefaultInvariant(c *analysisCtx) {
	for _, typ := range c.table.Types {
		if !c.owns(typ) {
			continue
		}
		form, ok := typ.Form.(resolution.StructForm)
		if !ok {
			continue
		}
		for _, f := range form.Fields {
			// Optional fields are exempt: their absence is itself meaningful, so
			// no static default is overlaid onto a zero value.
			if f.Default == nil || f.Optional {
				continue
			}
			reason, violates := defaultInvariantViolation(f, c.table)
			if !violates {
				continue
			}
			c.diag.Add(diagnostics.Errorf(
				nil,
				"field %q in %q violates the default invariant: %s. Make the field "+
					"optional with `?`, add a bound that excludes the zero value, or set "+
					"the default to the type's zero value.",
				f.Name, typ.Name, reason,
			))
		}
	}
}

// identDefaultSentinels are the identifier defaults the generators compute at a
// boundary rather than resolving against the field's type.
var identDefaultSentinels = []string{"create", "now", "true", "false"}

// checkIdentDefaultResolves enforces that an identifier default names something the
// generators can emit: an enum member, a union variant, or a boundary sentinel. Each
// plugin renders an identifier default from its own resolve-or-fall-through branch, so
// an unresolvable identifier is not a hard error anywhere. It generates nothing, in
// every language, with no diagnostic. Rejecting it here is what keeps a typo, or a
// language a feature was never wired into, from shipping as a silently missing default.
func checkIdentDefaultResolves(c *analysisCtx) {
	forEachDefaultedField(c, func(typ resolution.Type, f resolution.Field) {
		if f.Default.Kind != resolution.ValueKindIdent {
			return
		}
		ident := f.Default.IdentValue
		if lo.Contains(identDefaultSentinels, ident) {
			return
		}
		if _, ok := validation.ResolveEnumVariant(ident, f.Type, c.table); ok {
			return
		}
		if _, ok := validation.ResolveUnionVariant(ident, f.Type, c.table); ok {
			return
		}
		c.diag.Add(diagnostics.Errorf(
			nil,
			"default %q on field %q in %q names neither a member of its enum type nor a "+
				"variant of its union type. Check the spelling against the type's "+
				"declaration.",
			ident,
			f.Name,
			typ.Name,
		))
	})
}

// checkUnionDefaultConstructible enforces that every field of the variant a union
// default names is itself defaulted or optional. TypeScript and Python build the
// default value eagerly, so a variant carrying a required undefaulted field yields a
// schema that throws the first time anything constructs it. Go and C++ would emit a
// zero-valued struct instead, so the shapes disagree across languages as well.
func checkUnionDefaultConstructible(c *analysisCtx) {
	forEachDefaultedField(c, func(typ resolution.Type, f resolution.Field) {
		if f.Default.Kind != resolution.ValueKindIdent {
			return
		}
		uv, ok := validation.ResolveUnionVariant(f.Default.IdentValue, f.Type, c.table)
		if !ok {
			return
		}
		for _, vf := range variantFields(uv.Type, uv.Variant, c.table) {
			if constructible(vf) {
				continue
			}
			c.diag.Add(diagnostics.Errorf(
				nil,
				"field %q in %q defaults to union variant %q, whose field %q is required "+
					"and has no default, so the default value cannot be constructed. Give "+
					"%q a default, make it optional, or default to another variant.",
				f.Name,
				typ.Name,
				uv.Variant.Name,
				vf.Name,
				vf.Name,
			))
		}
	})
}

// variantFields returns the fields of variant, a variant of union. A field of a union
// base that the variant restates is as the variant restates it.
func variantFields(
	union resolution.Type,
	variant resolution.UnionVariant,
	table *resolution.Table,
) []resolution.Field {
	fields := resolution.UnifiedVariantFields(union, variant, table)
	payload, ref, ok := resolution.Dealias(variant.Type, table)
	if !ok {
		return fields
	}
	own := lo.KeyBy(
		resolution.UnifiedFields(payload, table),
		func(field resolution.Field) string { return field.Name },
	)
	args := resolution.TypeArgMap(resolution.TypeParams(payload.Form), ref.TypeArgs)
	return lo.Map(fields, func(field resolution.Field, _ int) resolution.Field {
		restated, ok := own[field.Name]
		if !ok {
			return field
		}
		restated.Type = resolution.SubstituteTypeRef(restated.Type, args)
		return resolution.MergeOverrideField(field, restated)
	})
}

// constructible reports whether a default value can leave f unset.
func constructible(f resolution.Field) bool { return f.Default != nil || f.Optional }

// uuidPattern matches the text of a UUID as the Core writes it.
var uuidPattern = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`,
)

// checkLiteralDefaults enforces that an array literal, a struct literal, or the text of
// a UUID in a field's own default fits the field's type. A struct literal sets only
// fields that the type declares, each once, and leaves out none that is required and
// has no default, except that {} is the empty value of any struct. A union variant that
// the literal names alone has no such field. A fixed-size array has all its elements.
// Each value has the kind of its type. The generators do not report a literal that does
// not fit: Go drops the default, and TypeScript writes it as it stands. The check does
// not read the entries of a map or a record, a value whose type is a type parameter or
// bytes, or a default that a struct inherits.
func checkLiteralDefaults(c *analysisCtx) {
	forEachDefaultedField(c, func(typ resolution.Type, f resolution.Field) {
		k := f.Default.Kind
		isUUIDText := k == resolution.ValueKindString &&
			resolution.PrimitiveBase(f.Type, c.table) == "uuid"
		if k != resolution.ValueKindArray && k != resolution.ValueKindStruct &&
			!isUUIDText {
			return
		}
		literal{
			c:       c,
			subject: fmt.Sprintf("default of field %q in %q", f.Name, typ.Name),
		}.check(f.Name, f.Type, *f.Default)
	})
}

// literal checks a literal against the type it must fit.
type literal struct {
	c *analysisCtx
	// subject names what holds the literal, for the reports.
	subject string
	// complete refuses {} for a struct that has a required field.
	complete bool
}

func (l literal) report(problem string) {
	l.c.diag.Add(diagnostics.Errorf(nil, "%s %s", l.subject, problem))
}

// check reports where val, or a value inside it, does not fit ref. name is the field
// that holds val.
func (l literal) check(
	name string,
	ref resolution.TypeRef,
	val resolution.ExpressionValue,
) {
	switch val.Kind {
	case resolution.ValueKindArray:
		size, ok := resolution.ArraySize(ref, l.c.table)
		if ok && int64(len(val.Elements)) != size {
			l.report(fmt.Sprintf(
				"has an array of %d elements, but its type holds exactly %d",
				len(val.Elements),
				size,
			))
		}
		if elem, ok := resolution.ArrayElement(ref, l.c.table); ok {
			for _, el := range val.Elements {
				l.check(name, elem, el)
			}
			return
		}
	case resolution.ValueKindStruct:
		if l.checkFields(ref, val) {
			return
		}
	case resolution.ValueKindIdent:
		if uv, ok := validation.ResolveUnionVariant(
			val.IdentValue, ref, l.c.table,
		); ok {
			l.checkRequired(
				uv.Type.Name, variantFields(uv.Type, uv.Variant, l.c.table), nil,
			)
			return
		}
	case resolution.ValueKindString,
		resolution.ValueKindInt,
		resolution.ValueKindFloat,
		resolution.ValueKindBool:
	default:
		panic(fmt.Sprintf("unknown value kind %d", val.Kind))
	}
	if want, ok := l.mismatch(ref, val); ok {
		l.report(fmt.Sprintf(
			"has %s for %q, whose type is %s", describeValue(val), name, want,
		))
	}
}

// checkFields reports where the fields that the struct literal val sets do not fit ref.
// It returns false when ref is neither a struct nor a union.
func (l literal) checkFields(
	ref resolution.TypeRef,
	val resolution.ExpressionValue,
) bool {
	resolved, _, ok := resolution.Dealias(ref, l.c.table)
	if !ok {
		return false
	}
	fields, ok := literalFields(ref, val, l.c.table)
	union, isUnion := resolved.Form.(resolution.UnionForm)
	if isUnion && !ok {
		l.report(fmt.Sprintf(
			"names no variant of %s in %q", resolved.Name, union.Discriminator,
		))
		return true
	}
	if !ok {
		return false
	}
	seen := set.New[string]()
	for _, fv := range val.Fields {
		if seen.Contains(fv.Name) {
			l.report(fmt.Sprintf("sets %q of %s twice", fv.Name, resolved.Name))
			continue
		}
		seen.Add(fv.Name)
		if isUnion && fv.Name == union.Discriminator {
			continue
		}
		field, ok := lo.Find(fields, func(field resolution.Field) bool {
			return field.Name == fv.Name
		})
		if !ok {
			l.report(fmt.Sprintf(
				"sets %q, which %s does not declare", fv.Name, resolved.Name,
			))
			continue
		}
		l.check(fv.Name, field.Type, fv.Value)
	}
	if len(seen) > 0 || l.complete {
		l.checkRequired(resolved.Name, fields, seen)
	}
	return true
}

// checkRequired reports each of fields, the fields of the type named typ, that is
// required, has no default, and is not in seen.
func (l literal) checkRequired(
	typ string,
	fields []resolution.Field,
	seen set.Set[string],
) {
	for _, field := range fields {
		if !seen.Contains(field.Name) && !constructible(field) {
			l.report(fmt.Sprintf(
				"leaves out %q, which %s requires", field.Name, typ,
			))
		}
	}
}

// mismatch describes the type of ref when that type cannot hold val. It returns false
// when the type can hold val or when the check does not know.
func (l literal) mismatch(
	ref resolution.TypeRef,
	val resolution.ExpressionValue,
) (string, bool) {
	resolved, _, ok := resolution.Dealias(ref, l.c.table)
	if !ok {
		return "", false
	}
	switch form := resolved.Form.(type) {
	case resolution.EnumForm:
		if val.Kind == resolution.ValueKindIdent {
			_, ok := validation.ResolveEnumVariant(val.IdentValue, ref, l.c.table)
			return resolved.Name, !ok
		}
		return resolved.Name, !lo.ContainsBy(
			form.Values,
			func(member resolution.EnumValue) bool {
				if form.IsIntEnum {
					return val.Kind == resolution.ValueKindInt &&
						member.IntValue() == val.IntValue
				}
				return val.Kind == resolution.ValueKindString &&
					member.StringValue() == val.StringValue
			},
		)
	case resolution.StructForm, resolution.UnionForm:
		return resolved.Name, true
	}
	switch kind, _ := resolution.CollectionKind(ref, l.c.table); kind {
	case "Array":
		return "an array", val.Kind != resolution.ValueKindArray
	case "Map":
		return "a map", val.Kind != resolution.ValueKindStruct
	case "record":
		return "a record", val.Kind != resolution.ValueKindStruct
	}
	primitive := resolution.PrimitiveBase(ref, l.c.table)
	switch {
	case primitive == "uuid" && val.Kind == resolution.ValueKindInt:
		// 0 is the zero UUID.
		return primitive, val.IntValue != 0
	case primitive == "uuid" && val.Kind == resolution.ValueKindString:
		// The generated Go and Python parse the text when they make the default.
		return primitive, !uuidPattern.MatchString(val.StringValue)
	case resolution.IsStringPrimitive(primitive):
		return primitive, val.Kind != resolution.ValueKindString
	case primitive == "bool":
		return primitive, val.Kind != resolution.ValueKindBool
	case primitive == "float32", primitive == "float64":
		return primitive, val.Kind != resolution.ValueKindInt &&
			val.Kind != resolution.ValueKindFloat
	case resolution.IsNumberPrimitive(primitive):
		return primitive, val.Kind != resolution.ValueKindInt ||
			!holdsInteger(primitive, val.IntValue)
	}
	return "", false
}

// describeValue names the kind of val as a schema author sees it.
func describeValue(val resolution.ExpressionValue) string {
	switch val.Kind {
	case resolution.ValueKindArray:
		return "an array"
	case resolution.ValueKindStruct:
		return "a struct"
	case resolution.ValueKindIdent:
		return "the name " + val.IdentValue
	case resolution.ValueKindString:
		return fmt.Sprintf("the text %q", val.StringValue)
	case resolution.ValueKindInt:
		return fmt.Sprintf("the number %d", val.IntValue)
	case resolution.ValueKindFloat:
		text := strconv.FormatFloat(val.FloatValue, 'f', -1, 64)
		if !strings.Contains(text, ".") {
			text += ".0"
		}
		return "the number " + text
	case resolution.ValueKindBool:
		return fmt.Sprintf("the boolean %t", val.BoolValue)
	default:
		panic(fmt.Sprintf("unknown value kind %d", val.Kind))
	}
}

// literalFields returns the fields that a struct literal val of type ref can set: the
// fields of a struct with its type arguments applied, or of the union variant that val
// names.
func literalFields(
	ref resolution.TypeRef,
	val resolution.ExpressionValue,
	table *resolution.Table,
) ([]resolution.Field, bool) {
	resolved, target, ok := resolution.Dealias(ref, table)
	if !ok {
		return nil, false
	}
	switch form := resolved.Form.(type) {
	case resolution.StructForm:
		args := resolution.TypeArgMap(form.TypeParams, target.TypeArgs)
		fields := lo.Map(
			resolution.UnifiedFields(resolved, table),
			func(field resolution.Field, _ int) resolution.Field {
				field.Type = resolution.SubstituteTypeRef(field.Type, args)
				return field
			},
		)
		return fields, true
	case resolution.UnionForm:
		disc, ok := lo.Find(val.Fields, func(fv resolution.StructFieldValue) bool {
			return fv.Name == form.Discriminator
		})
		if !ok {
			return nil, false
		}
		variant, ok := form.Variant(disc.Value.StringValue)
		if !ok {
			return nil, false
		}
		return variantFields(resolved, variant, table), true
	}
	return nil, false
}

// forEachDefaultedField calls fn for every field carrying a default on every struct
// declared in the file under analysis.
func forEachDefaultedField(c *analysisCtx, fn func(resolution.Type, resolution.Field)) {
	for _, typ := range c.table.Types {
		if !c.owns(typ) {
			continue
		}
		form, ok := typ.Form.(resolution.StructForm)
		if !ok {
			continue
		}
		for _, f := range form.Fields {
			if f.Default == nil {
				continue
			}
			fn(typ, f)
		}
	}
}

// defaultInvariantViolation reports whether a required field's static default is a
// non-zero value whose zero is itself valid. It returns ("", false) for any case it
// cannot decide without validation bounds, so the caller never raises a false positive.
func defaultInvariantViolation(
	f resolution.Field,
	table *resolution.Table,
) (string, bool) {
	switch f.Default.Kind {
	case resolution.ValueKindBool:
		// false is the bool zero value and a valid value, so a `true` default can
		// never coincide with the zero value.
		if f.Default.BoolValue {
			return "a bool default of `true` is non-zero, and `false` is a valid value", true
		}
	case resolution.ValueKindIdent:
		ev, ok := validation.ResolveEnumVariant(f.Default.IdentValue, f.Type, table)
		if !ok {
			// Not an enum variant (e.g. a `create` or `now` boundary default), so it
			// is not a static default subject to the invariant.
			return "", false
		}
		form, ok := ev.Type.Form.(resolution.EnumForm)
		if !ok {
			return "", false
		}
		// A string enum, or an integer enum with no member of 0, has no valid zero.
		if zero, ok := form.ZeroMember(); ok && zero.Name != ev.Variant.Name {
			return fmt.Sprintf(
				"an integer-enum default other than %q, the member of value 0, leaves "+
					"that member (the zero value) as a valid, distinct value",
				zero.Name,
			), true
		}
	case resolution.ValueKindString,
		resolution.ValueKindInt,
		resolution.ValueKindFloat,
		resolution.ValueKindArray,
		resolution.ValueKindStruct:
	default:
		panic(fmt.Sprintf("unknown value kind %d", f.Default.Kind))
	}
	return "", false
}

const (
	// defaultDomain is the domain holding fill-behavior markers for a field's default.
	defaultDomain = "default"
	// groupExpr names the set of fields a default fills alongside.
	groupExpr = "group"
)

// defaultGroup returns the name of the group a field's default belongs to. The second
// result reports whether the field carries the marker at all, which separates a missing
// marker from one written with no name.
func defaultGroup(f resolution.Field) (string, bool) {
	dom, ok := f.Domains[defaultDomain]
	if !ok {
		return "", false
	}
	expr, ok := dom.Expressions.Find(groupExpr)
	if !ok {
		return "", false
	}
	if len(expr.Values) == 0 {
		return "", true
	}
	return expr.Values[0].StringValue, true
}

// checkDefaultGroups enforces the rules of `@default group "<name>"`, the marker that
// makes a set of fields fill as a unit. Grouping is how a field whose zero is valid
// keeps a non-zero default: the generated fill is guarded on every member being zero,
// which the author asserts is not a valid configuration, so a deliberate zero on any
// one member survives.
func checkDefaultGroups(c *analysisCtx) {
	for _, typ := range c.table.Types {
		if !c.owns(typ) {
			continue
		}
		if form, ok := typ.Form.(resolution.StructForm); ok {
			checkStructDefaultGroups(c, typ, form)
		}
	}
}

func checkStructDefaultGroups(
	c *analysisCtx, typ resolution.Type, form resolution.StructForm,
) {
	var order []string
	members := make(map[string][]resolution.Field)
	for _, f := range form.Fields {
		dom, ok := f.Domains[defaultDomain]
		if !ok {
			continue
		}
		for _, expr := range dom.Expressions {
			if expr.Name != groupExpr {
				c.diag.Add(diagnostics.Errorf(
					nil,
					"field %q in %q declares unknown default expression %q; the "+
						"only one is `group`.",
					f.Name, typ.Name, expr.Name,
				))
			}
		}
		name, marked := defaultGroup(f)
		if !marked {
			continue
		}
		if name == "" {
			c.diag.Add(diagnostics.Errorf(
				nil,
				"field %q in %q declares `@default group` with no name; write "+
					"`@default group \"<name>\"` and give every field in the group "+
					"the same name.",
				f.Name, typ.Name,
			))
			continue
		}
		if _, seen := members[name]; !seen {
			order = append(order, name)
		}
		members[name] = append(members[name], f)
		checkGroupMember(c, typ, f, name)
	}
	for _, name := range order {
		if len(members[name]) > 1 {
			continue
		}
		c.diag.Add(diagnostics.Errorf(
			nil,
			"default group %q in %q has one member, %q. A group guards its fill on "+
				"every member being zero, so a lone member guards on itself and "+
				"fills nothing. Add the fields it belongs with, or drop the marker.",
			name,
			typ.Name,
			members[name][0].Name,
		))
	}
}

// checkGroupMember enforces that one field can take part in a default group: it must
// carry a default the fill can assign, and a type whose zero value the guard can
// compare against.
func checkGroupMember(
	c *analysisCtx,
	typ resolution.Type,
	f resolution.Field,
	group string,
) {
	if f.Optional {
		c.diag.Add(diagnostics.Errorf(
			nil,
			"field %q in %q is optional and in default group %q; an optional field "+
				"takes no default fill, so it cannot be part of a group.",
			f.Name, typ.Name, group,
		))
		return
	}
	if f.Default == nil {
		c.diag.Add(diagnostics.Errorf(
			nil,
			"field %q in %q is in default group %q but has no default; a group fills "+
				"its members together, so every member needs one.",
			f.Name, typ.Name, group,
		))
		return
	}
	switch f.Default.Kind {
	case resolution.ValueKindString, resolution.ValueKindInt, resolution.ValueKindFloat:
		return
	case resolution.ValueKindIdent:
		ev, ok := validation.ResolveEnumVariant(f.Default.IdentValue, f.Type, c.table)
		if ok {
			if form, isEnum := ev.Type.Form.(resolution.EnumForm); isEnum &&
				!form.IsIntEnum {
				return
			}
		}
	case resolution.ValueKindBool,
		resolution.ValueKindArray,
		resolution.ValueKindStruct:
	default:
		panic(fmt.Sprintf("unknown value kind %d", f.Default.Kind))
	}
	c.diag.Add(diagnostics.Errorf(
		nil,
		"field %q in %q is in default group %q, but its default has no zero value the "+
			"group guard can compare against. Group members default to a number, a "+
			"string, or a string-enum member.",
		f.Name, typ.Name, group,
	))
}

// checkUnitDefaults enforces that a unit literal defaults only a field of the unit's
// telem type: a duration a TimeSpan, and a rate a Rate.
func checkUnitDefaults(c *analysisCtx) {
	forEachDefaultedField(c, func(typ resolution.Type, f resolution.Field) {
		lit := f.Default.UnitLiteral
		if lit == "" {
			return
		}
		u := unitOf(lit)
		if isTelemType(f.Type, c.table, u.typ) {
			return
		}
		c.diag.Add(diagnostics.Errorf(
			nil,
			"default %s on field %q in %q has a %s unit, but the field's type is "+
				"not telem.%s. Write the value without a unit.",
			lit,
			f.Name,
			typ.Name,
			u.name,
			u.typ,
		))
	})
}

// checkBytesDefaults enforces that a bytes field, or a type over bytes, defaults only
// to "", the empty bytes. Each language spells empty bytes its own way, and no
// generator spells a string as bytes.
func checkBytesDefaults(c *analysisCtx) {
	forEachDefaultedField(c, func(typ resolution.Type, f resolution.Field) {
		if resolution.PrimitiveBase(f.Type, c.table) != "bytes" {
			return
		}
		if f.Default.Kind == resolution.ValueKindString && f.Default.StringValue == "" {
			return
		}
		c.diag.Add(diagnostics.Errorf(
			nil,
			"default of field %q in %q must be \"\", the empty bytes: a bytes field "+
				"takes no other default",
			f.Name,
			typ.Name,
		))
	})
}

// unit names the kind of a unit literal and the telem type that takes it.
type unit struct{ name, typ string }

func unitOf(lit string) unit {
	if strings.HasSuffix(lit, "Hz") {
		return unit{name: "rate", typ: "Rate"}
	}
	return unit{name: "duration", typ: "TimeSpan"}
}

// isTelemType reports whether ref denotes the telem type name, live or at a pinned
// version, through aliases and distinct bases.
func isTelemType(ref resolution.TypeRef, table *resolution.Table, name string) bool {
	visited := set.New[string]()
	for {
		typ, _, ok := resolution.Dealias(ref, table)
		if !ok || visited.Contains(typ.QualifiedName) {
			return false
		}
		visited.Add(typ.QualifiedName)
		if isTelem(typ.Namespace) && typ.Name == name {
			return true
		}
		distinct, ok := typ.Form.(resolution.DistinctForm)
		if !ok {
			return false
		}
		ref = distinct.Base
	}
}

// isTelem reports whether ns is telem's namespace. A pinned version of telem registers
// as x/telem@vN.
func isTelem(ns string) bool {
	return ns == "telem" || strings.HasPrefix(ns, "x/telem@v")
}
