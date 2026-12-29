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
		payload, _, ok := resolution.Dealias(uv.Variant.Type, c.table)
		if !ok {
			return
		}
		own := resolution.UnifiedFields(payload, c.table)
		fields := resolution.UnifiedVariantFields(uv.Type, uv.Variant, c.table)
		for _, vf := range fields {
			if restated, ok := lo.Find(own, func(o resolution.Field) bool {
				return o.Name == vf.Name
			}); ok {
				vf = resolution.MergeOverrideField(vf, restated)
			}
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

// constructible reports whether a default value can leave f unset.
func constructible(f resolution.Field) bool { return f.Default != nil || f.Optional }

// checkArrayDefaultSize enforces that a fixed-size array in a field's own default has
// exactly as many elements as the array.
func checkArrayDefaultSize(c *analysisCtx) {
	forEachDefaultValue(c, func(
		typ resolution.Type,
		f resolution.Field,
		ref resolution.TypeRef,
		val resolution.ExpressionValue,
	) {
		if val.Kind != resolution.ValueKindArray {
			return
		}
		size, ok := resolution.ArraySize(ref, c.table)
		if !ok || int64(len(val.Elements)) == size {
			return
		}
		c.diag.Add(diagnostics.Errorf(
			nil,
			"default of field %q in %q has an array of %d elements, but its type "+
				"holds exactly %d",
			f.Name,
			typ.Name,
			len(val.Elements),
			size,
		))
	})
}

// forEachDefaultValue calls fn for each value in the default of every field that
// forEachDefaultedField visits: the default itself, the elements of an array, and the
// fields of a struct literal whose type is a struct, an alias of one, or a union
// variant. It does not visit the fields of a literal typed through a type parameter, a
// distinct type, or a map, nor a default that a struct inherits. fn gets the field f of
// typ that holds the default, and the value val with its type ref.
func forEachDefaultValue(c *analysisCtx, fn func(
	typ resolution.Type,
	f resolution.Field,
	ref resolution.TypeRef,
	val resolution.ExpressionValue,
),
) {
	forEachDefaultedField(c, func(typ resolution.Type, f resolution.Field) {
		var walk func(ref resolution.TypeRef, val resolution.ExpressionValue)
		walk = func(ref resolution.TypeRef, val resolution.ExpressionValue) {
			fn(typ, f, ref, val)
			if elem, ok := resolution.ArrayElement(ref, c.table); ok {
				for _, el := range val.Elements {
					walk(elem, el)
				}
			}
			if val.Kind != resolution.ValueKindStruct {
				return
			}
			fields, ok := literalFields(ref, val, c.table)
			if !ok {
				return
			}
			for _, fv := range val.Fields {
				if field, ok := lo.Find(fields, func(field resolution.Field) bool {
					return field.Name == fv.Name
				}); ok {
					walk(field.Type, fv.Value)
				}
			}
		}
		walk(f.Type, *f.Default)
	})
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
		return resolution.UnifiedVariantFields(resolved, variant, table), true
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

// uuidPattern matches the text of a UUID as the Core writes it.
var uuidPattern = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`,
)

// checkUUIDDefaults enforces that a string in a default of a uuid, or of a type over a
// uuid, is the text of a UUID. The generated Go and Python parse it, so any other text
// fails when the default is made.
func checkUUIDDefaults(c *analysisCtx) {
	forEachDefaultValue(c, func(
		typ resolution.Type,
		f resolution.Field,
		ref resolution.TypeRef,
		val resolution.ExpressionValue,
	) {
		if val.Kind != resolution.ValueKindString ||
			resolution.PrimitiveBase(ref, c.table) != "uuid" ||
			uuidPattern.MatchString(val.StringValue) {
			return
		}
		c.diag.Add(diagnostics.Errorf(
			nil,
			"default of field %q in %q holds %q, which is not a UUID",
			f.Name,
			typ.Name,
			val.StringValue,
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
