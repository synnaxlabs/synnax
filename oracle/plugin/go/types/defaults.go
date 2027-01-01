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
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/imports"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/go/internal/typemap"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/set"
)

const (
	validateImportPath = "github.com/synnaxlabs/x/validate"
	defaultsImportPath = "github.com/synnaxlabs/x/defaults"
	strconvImportPath  = "strconv"
	regexpImportPath   = "regexp"
	msgpackImportPath  = "github.com/vmihailenco/msgpack/v5"
)

// uuidImportPath is the package of the Go type a uuid maps to.
var uuidImportPath = primitiveMapper.Map("uuid").Imports[0].Path

// defaultFillData describes a single field assignment emitted by a generated
// SetDefaults method: Setup runs, and the field is set to Expr.
type defaultFillData struct {
	GoName string
	Expr   string
	// Setup holds the statements that build a union literal's variant in local
	// variables before Expr assigns it. Empty for every other default.
	Setup []string
}

// enumCheckData describes a single enum-membership assertion emitted by a generated
// Validate method.
type enumCheckData struct {
	GoName    string
	FieldName string
	// Optional is true for an optional field, which the check reads only when present.
	Optional bool
	// MapKey is true for a map keyed by the enum, whose check reads each key.
	MapKey bool
}

// goDefaultFills returns the fills for a field's static default. A scalar default
// yields a single fill; a struct-literal default (e.g. `x1 Axis = { key = AxisKeyX1 }`)
// yields one fill per non-zero leaf component, keyed by a nested selector (X1.Key), and
// a fill for a zero leaf that overrides a nested default. It returns nil for fields
// with no default, nullable/optional fields, defaults that equal the zero value, and
// non-static defaults such as create/now.
func goDefaultFills(field resolution.Field, data *templateData) []defaultFillData {
	if field.Default == nil || field.Optional {
		return nil
	}
	name := naming.GetFieldName(field)
	if field.Default.Kind == resolution.ValueKindStruct {
		if fill, ok := unionLiteralFill(name, field.Type, *field.Default, data); ok {
			return []defaultFillData{fill}
		}
		return structDefaultFills(name, field.Type, *field.Default, data)
	}
	if fill, ok := componentFill(name, field.Type, field.Default, data); ok {
		return []defaultFillData{fill}
	}
	return nil
}

// componentFill returns the fill for a scalar or array default, dispatching on kind.
func componentFill(
	goName string,
	typeRef resolution.TypeRef,
	d *resolution.ExpressionValue,
	data *templateData,
) (defaultFillData, bool) {
	if d.Kind == resolution.ValueKindArray {
		return arrayFill(goName, typeRef, d, data)
	}
	return scalarFill(goName, typeRef, d, data)
}

// structDefaultFills walks a struct-literal default, emitting a fill per non-zero leaf
// component and a fill per zero leaf that overrides a nested default. prefix is the Go
// selector to the struct field (e.g. "X1"), structRef its type, and val the literal.
// Nested struct components recurse with an extended selector.
func structDefaultFills(
	prefix string,
	structRef resolution.TypeRef,
	val resolution.ExpressionValue,
	data *templateData,
) []defaultFillData {
	resolved, ref, ok := resolution.Dealias(structRef, data.table)
	if !ok {
		return nil
	}
	if _, ok := resolved.Form.(resolution.StructForm); !ok {
		return nil
	}
	fields := instanceFields(resolved, ref, data)
	// SetDefaults fills a type that sets defaults before these fills run, so a zero
	// leaf must be written out to override it.
	defaulted := typeSetsDefaults(structRef, data, set.New[string]())
	var fills []defaultFillData
	for _, comp := range val.Fields {
		f, ok := lo.Find(fields, func(f resolution.Field) bool {
			return f.Name == comp.Name
		})
		if !ok {
			continue
		}
		selector := prefix + "." + naming.GetFieldName(f)
		if f.Optional && !typemap.Nilable(f.Type, data.table) {
			if fill, ok := optionalComponentFill(
				selector,
				f.Type,
				comp.Value,
				data,
			); ok {
				fills = append(fills, fill)
			}
			continue
		}
		if comp.Value.Kind == resolution.ValueKindStruct {
			if fill, ok := unionLiteralFill(selector, f.Type, comp.Value, data); ok {
				fills = append(fills, fill)
				continue
			}
			fills = append(
				fills,
				structDefaultFills(selector, f.Type, comp.Value, data)...,
			)
			continue
		}
		if fill, ok := componentFill(selector, f.Type, &comp.Value, data); ok {
			fills = append(fills, fill)
		} else if defaulted {
			if fill, ok := zeroFill(selector, comp.Value); ok {
				fills = append(fills, fill)
			}
		}
	}
	return fills
}

// optionalComponentFill returns the fill that points the optional component selector
// of a struct-literal default at a new value built from val. It returns ok=false when
// val has no Go rendering.
func optionalComponentFill(
	selector string,
	typeRef resolution.TypeRef,
	val resolution.ExpressionValue,
	data *templateData,
) (defaultFillData, bool) {
	goType := stripPointer(data.resolver.ResolveTypeRef(typeRef, data.ctx))
	next := 1
	lines, ok := literalAssignments("v0", typeRef, true, false, val, data, &next)
	if !ok {
		return defaultFillData{}, false
	}
	return defaultFillData{
		GoName: selector,
		Expr:   "v0",
		Setup:  append([]string{"var v0 *" + goType}, lines...),
	}, true
}

// overrideFills returns the fills of a field that restates an inherited field's
// default. SetDefaults sets the parent's default first, so a zero default must be
// written out.
func overrideFills(field resolution.Field, data *templateData) []defaultFillData {
	if fill, ok := structOverrideFill(field, data); ok {
		return []defaultFillData{fill}
	}
	if fills := goDefaultFills(field, data); len(fills) > 0 ||
		field.Default == nil || field.Optional {
		return fills
	}
	if fill, ok := zeroFill(naming.GetFieldName(field), *field.Default); ok {
		return []defaultFillData{fill}
	}
	return nil
}

// structOverrideFill returns the fill of a field that restates an inherited
// struct default with a struct literal. It builds the whole value, so no leaf of the
// parent's default survives: the type's own defaults, then every leaf of the literal.
// It returns ok=false when the default is not a plain struct literal.
func structOverrideFill(
	field resolution.Field,
	data *templateData,
) (defaultFillData, bool) {
	if field.Default == nil || field.Optional ||
		field.Default.Kind != resolution.ValueKindStruct {
		return defaultFillData{}, false
	}
	if _, ok := unionLiteralFill("", field.Type, *field.Default, data); ok {
		return defaultFillData{}, false
	}
	goType := stripPointer(data.resolver.ResolveTypeRef(field.Type, data.ctx))
	setup := []string{"v0 := " + goType + "{}"}
	defaulted := typeSetsDefaults(field.Type, data, set.New[string]())
	groups := typeHasGroups(field.Type, data, set.New[string]())
	setup = append(setup, literalDefaultsSetup("v0", defaulted, groups)...)
	next := 1
	lines, ok := literalAssignments(
		"v0",
		field.Type,
		false,
		defaulted,
		*field.Default,
		data,
		&next,
	)
	if !ok {
		return defaultFillData{}, false
	}
	return defaultFillData{
		GoName: naming.GetFieldName(field),
		Expr:   "v0",
		Setup:  append(setup, lines...),
	}, true
}

// isEmptyList reports whether v is an empty list literal. In a value that SetDefaults
// never filled, the zero value already holds it, so no assignment is needed.
func isEmptyList(v resolution.ExpressionValue) bool {
	return v.Kind == resolution.ValueKindArray && len(v.Elements) == 0
}

// zeroFill returns the fill that writes the zero value v to the Go selector goName. It
// returns ok=false for a kind whose zero has no plain literal, such as an enum member.
func zeroFill(goName string, v resolution.ExpressionValue) (defaultFillData, bool) {
	var lit string
	switch v.Kind {
	case resolution.ValueKindString:
		lit = `""`
	case resolution.ValueKindInt, resolution.ValueKindFloat:
		lit = "0"
	case resolution.ValueKindBool:
		lit = "false"
	case resolution.ValueKindArray:
		lit = "nil"
	case resolution.ValueKindIdent, resolution.ValueKindStruct:
		return defaultFillData{}, false
	default:
		panic(fmt.Sprintf("unknown value kind %d", v.Kind))
	}
	return defaultFillData{GoName: goName, Expr: lit}, true
}

// unionLiteralFill returns the fill for a union field defaulted by an object literal
// such as `{ variant = "window", key = "r7" }`. The fill builds the selected variant in
// a local variable and assigns it to the nil Variant. It returns ok=false when typeRef
// is not a union or the literal names no variant of it.
func unionLiteralFill(
	goName string,
	typeRef resolution.TypeRef,
	val resolution.ExpressionValue,
	data *templateData,
) (defaultFillData, bool) {
	var next int
	setup, variable, ok := unionLiteral(typeRef, val, data, &next)
	if !ok {
		return defaultFillData{}, false
	}
	return defaultFillData{
		GoName: goName + ".Variant",
		Expr:   variable,
		Setup:  setup,
	}, true
}

// unionLiteral renders the statements that build the variant a union literal selects,
// returning them with the name of the local variable that holds it. next numbers the
// variables, so nested literals declare distinct ones.
func unionLiteral(
	typeRef resolution.TypeRef,
	val resolution.ExpressionValue,
	data *templateData,
	next *int,
) ([]string, string, bool) {
	resolved, unionRef, ok := resolution.Dealias(typeRef, data.table)
	if !ok {
		return nil, "", false
	}
	form, ok := resolved.Form.(resolution.UnionForm)
	if !ok {
		return nil, "", false
	}
	variant, ok := literalVariant(form, val)
	if !ok {
		return nil, "", false
	}
	fields := resolution.UnifiedVariantFields(resolved, variant, data.table)
	unionType := stripPointer(data.resolver.ResolveTypeRef(unionRef, data.ctx))
	variable := fmt.Sprintf("v%d", *next)
	*next++
	setup := []string{
		variable + " := " +
			casing.QualifiedVariantTypeName(unionType, variant.Name, ".") + "{}",
	}
	defaulted := variantSetsDefaults(form, variant, data)
	groups := variantHasGroups(form, variant, data)
	setup = append(setup, literalDefaultsSetup(variable, defaulted, groups)...)
	comps := lo.Filter(val.Fields, func(comp resolution.StructFieldValue, _ int) bool {
		return comp.Name != form.Discriminator
	})
	lines, ok := fieldAssignments(variable, fields, comps, defaulted, data, next)
	if !ok {
		return nil, "", false
	}
	setup = append(setup, lines...)
	if groups {
		setup = append(setup, variable+".DefaultGroups()")
	}
	return setup, variable, true
}

// literalVariant returns the variant of form that the discriminator of the union
// literal val names.
func literalVariant(
	form resolution.UnionForm, val resolution.ExpressionValue,
) (resolution.UnionVariant, bool) {
	for _, comp := range val.Fields {
		if comp.Name == form.Discriminator {
			return form.Variant(comp.Value.StringValue)
		}
	}
	return resolution.UnionVariant{}, false
}

// fieldAssignments renders the statements that assign each of comps to its field of the
// value at selector. defaulted reports whether SetDefaults filled that value.
func fieldAssignments(
	selector string,
	fields []resolution.Field,
	comps []resolution.StructFieldValue,
	defaulted bool,
	data *templateData,
	next *int,
) ([]string, bool) {
	var lines []string
	for _, comp := range comps {
		f, ok := lo.Find(fields, func(f resolution.Field) bool {
			return f.Name == comp.Name
		})
		if !ok {
			return nil, false
		}
		if !defaulted && isEmptyList(comp.Value) {
			continue
		}
		sub, ok := literalAssignments(
			selector+"."+naming.GetFieldName(f),
			f.Type,
			f.Optional,
			defaulted,
			comp.Value,
			data,
			next,
		)
		if !ok {
			return nil, false
		}
		lines = append(lines, sub...)
	}
	return lines, true
}

// literalDefaultsSetup returns the statement that sets the defaults of the literal
// value in variable before its members are assigned. It leaves the default groups of
// the value to a later DefaultGroups call, so a member the literal sets keeps the rest
// of its group at zero.
func literalDefaultsSetup(variable string, defaulted, groups bool) []string {
	switch {
	case groups:
		return []string{variable + ".SetUngroupedDefaults()"}
	case defaulted:
		return []string{variable + ".SetDefaults()"}
	}
	return nil
}

// literalAssignments renders the statements that assign the literal v to the Go
// selector of type typeRef, recursing into struct and union literals. An optional
// selector is a pointer, so the statements allocate its value first. defaulted reports
// whether SetDefaults filled the value the selector reaches into.
func literalAssignments(
	selector string,
	typeRef resolution.TypeRef,
	optional bool,
	defaulted bool,
	v resolution.ExpressionValue,
	data *templateData,
	next *int,
) ([]string, bool) {
	goType := stripPointer(data.resolver.ResolveTypeRef(typeRef, data.ctx))
	switch v.Kind {
	case resolution.ValueKindStruct:
		return structLiteralAssignments(
			selector, goType, typeRef, optional, defaulted, v, data, next,
		)
	case resolution.ValueKindArray:
		if len(v.Elements) == 0 {
			// The literal overrides a default list that SetDefaults set.
			return []string{selector + " = nil"}, true
		}
		setup, expr, ok := arrayLiteral(typeRef, v, data, next)
		if !ok {
			return nil, false
		}
		if optional && !typemap.Nilable(typeRef, data.table) {
			expr = "&" + expr
		}
		return append(setup, selector+" = "+expr), true
	case resolution.ValueKindIdent:
		if lines, ok := emptyVariantAssignments(
			selector, goType, typeRef, optional, v, data, next,
		); ok {
			return lines, true
		}
	case resolution.ValueKindString,
		resolution.ValueKindInt,
		resolution.ValueKindFloat,
		resolution.ValueKindBool:
	default:
		panic(fmt.Sprintf("unknown value kind %d", v.Kind))
	}
	lit, ok := goLiteral(typeRef, &v, data)
	if !ok {
		return nil, false
	}
	if optional {
		return []string{selector + " = new(" + goType + "(" + lit + "))"}, true
	}
	return []string{selector + " = " + lit}, true
}

// structLiteralAssignments renders the statements that assign the struct or union
// literal v to selector, whose Go type is goType.
func structLiteralAssignments(
	selector string,
	goType string,
	typeRef resolution.TypeRef,
	optional bool,
	defaulted bool,
	v resolution.ExpressionValue,
	data *templateData,
	next *int,
) ([]string, bool) {
	var lines []string
	groups := false
	if optional {
		defaulted = typeSetsDefaults(typeRef, data, set.New[string]())
		groups = typeHasGroups(typeRef, data, set.New[string]())
		lines = append(lines, selector+" = &"+goType+"{}")
		lines = append(lines, literalDefaultsSetup(selector, defaulted, groups)...)
	}
	if setup, variable, ok := unionLiteral(typeRef, v, data, next); ok {
		lines = append(lines, setup...)
		return append(lines, selector+".Variant = "+variable), true
	}
	resolved, structRef, ok := resolution.Dealias(typeRef, data.table)
	if !ok {
		return nil, false
	}
	fields := instanceFields(resolved, structRef, data)
	sub, ok := fieldAssignments(selector, fields, v.Fields, defaulted, data, next)
	if !ok {
		return nil, false
	}
	lines = append(lines, sub...)
	if groups {
		lines = append(lines, selector+".DefaultGroups()")
	}
	return lines, true
}

// emptyVariantAssignments renders the statements that assign the empty variant that
// the identifier literal v names to selector. It returns ok=false when v names no
// empty variant of typeRef.
func emptyVariantAssignments(
	selector string,
	goType string,
	typeRef resolution.TypeRef,
	optional bool,
	v resolution.ExpressionValue,
	data *templateData,
	next *int,
) ([]string, bool) {
	expr, defaulted, ok := emptyVariant(v.IdentValue, typeRef, data)
	if !ok {
		return nil, false
	}
	var lines []string
	if defaulted {
		variable := fmt.Sprintf("v%d", *next)
		*next++
		lines = []string{variable + " := " + expr, variable + ".SetDefaults()"}
		expr = variable
	}
	if optional {
		return append(lines, selector+" = &"+goType+"{Variant: "+expr+"}"), true
	}
	return append(lines, selector+".Variant = "+expr), true
}

// instanceFields returns the fields of the struct resolved, with the type arguments of
// ref, its reference, bound.
func instanceFields(
	resolved resolution.Type,
	ref resolution.TypeRef,
	data *templateData,
) []resolution.Field {
	fields := resolution.UnifiedFields(resolved, data.table)
	form, ok := resolved.Form.(resolution.StructForm)
	if !ok || !form.IsGeneric() {
		return fields
	}
	return lo.Map(fields, func(f resolution.Field, _ int) resolution.Field {
		f.Type = bindTypeArgs(f.Type, form.TypeParams, ref.TypeArgs, data)
		return f
	})
}

// bindTypeArgs returns ref with each of params replaced by the type argument at its
// position in args, so a generic struct's field types name its concrete instantiation.
// A defaulted parameter with no argument, or any defaulted parameter when the resolver
// renders defaulted parameters as their defaults, takes its default, which is the type
// its declaration has.
func bindTypeArgs(
	ref resolution.TypeRef,
	params []resolution.TypeParam,
	args []resolution.TypeRef,
	data *templateData,
) resolution.TypeRef {
	if ref.IsTypeParam() {
		for i, p := range params {
			if p.Name != ref.TypeParam.Name {
				continue
			}
			if p.HasDefault() &&
				(i >= len(args) || data.ctx.SubstituteDefaultedTypeParams) {
				return bindTypeArgs(*p.Default, params, args, data)
			}
			if i < len(args) {
				return args[i]
			}
		}
		return ref
	}
	if len(ref.TypeArgs) == 0 {
		return ref
	}
	bound := ref
	bound.TypeArgs = lo.Map(
		ref.TypeArgs,
		func(a resolution.TypeRef, _ int) resolution.TypeRef {
			return bindTypeArgs(a, params, args, data)
		},
	)
	return bound
}

// arrayLiteral renders the array literal v of slice type typeRef, returning the
// statements that build its object elements in local variables and the slice
// expression. next numbers the variables.
func arrayLiteral(
	typeRef resolution.TypeRef,
	v resolution.ExpressionValue,
	data *templateData,
	next *int,
) ([]string, string, bool) {
	elemRef, ok := resolution.ArrayElement(typeRef, data.table)
	if !ok {
		return nil, "", false
	}
	elemType := stripPointer(data.resolver.ResolveTypeRef(elemRef, data.ctx))
	var setup []string
	elems := make([]string, 0, len(v.Elements))
	for _, elem := range v.Elements {
		if elem.Kind != resolution.ValueKindStruct {
			lit, ok := goLiteral(elemRef, &elem, data)
			if !ok {
				return nil, "", false
			}
			elems = append(elems, lit)
			continue
		}
		variable := fmt.Sprintf("v%d", *next)
		*next++
		defaulted := typeSetsDefaults(elemRef, data, set.New[string]())
		groups := typeHasGroups(elemRef, data, set.New[string]())
		lines, ok := literalAssignments(
			variable,
			elemRef,
			false,
			defaulted,
			elem,
			data,
			next,
		)
		if !ok {
			return nil, "", false
		}
		setup = append(setup, variable+" := "+elemType+"{}")
		setup = append(setup, literalDefaultsSetup(variable, defaulted, groups)...)
		setup = append(setup, lines...)
		if groups {
			setup = append(setup, variable+".DefaultGroups()")
		}
		elems = append(elems, variable)
	}
	return setup, fmt.Sprintf(
		"%s{%s}",
		data.resolver.ResolveTypeRef(typeRef, data.ctx),
		strings.Join(elems, ", "),
	), true
}

// arrayFill returns the fill assigning the array default d to the Go selector goName of
// slice type typeRef. It returns ok=false when d is empty, since the nil slice the
// caller starts from already carries that value, and when an element has no Go literal.
func arrayFill(
	goName string,
	typeRef resolution.TypeRef,
	d *resolution.ExpressionValue,
	data *templateData,
) (defaultFillData, bool) {
	if len(d.Elements) == 0 {
		return defaultFillData{}, false
	}
	var next int
	setup, expr, ok := arrayLiteral(typeRef, *d, data, &next)
	if !ok {
		return defaultFillData{}, false
	}
	return defaultFillData{
		GoName: goName,
		Expr:   expr,
		Setup:  setup,
	}, true
}

// goLiteral renders v as a Go literal of type typeRef. Unlike scalarFill it does not
// suppress the zero value, because an element of an array default must be written out
// even when it is zero. It returns ok=false for a kind with no literal rendering, such
// as a struct or a magic default like create.
func goLiteral(
	typeRef resolution.TypeRef,
	v *resolution.ExpressionValue,
	data *templateData,
) (string, bool) {
	switch v.Kind {
	case resolution.ValueKindString:
		return stringLiteral(typeRef, v.StringValue, data), true
	case resolution.ValueKindInt:
		return strconv.FormatInt(v.IntValue, 10), true
	case resolution.ValueKindFloat:
		return strconv.FormatFloat(v.FloatValue, 'g', -1, 64), true
	case resolution.ValueKindBool:
		return strconv.FormatBool(v.BoolValue), true
	case resolution.ValueKindIdent:
		ev, ok := validation.ResolveEnumVariant(v.IdentValue, typeRef, data.table)
		if !ok {
			return "", false
		}
		return enumConstRef(typeRef, ev, data), true
	case resolution.ValueKindArray, resolution.ValueKindStruct:
	default:
		panic(fmt.Sprintf("unknown value kind %d", v.Kind))
	}
	return "", false
}

// stringLiteral renders the string default v of a field of type typeRef: a parsed UUID
// for a uuid, and a quoted string for any other type.
func stringLiteral(
	typeRef resolution.TypeRef,
	v string,
	data *templateData,
) string {
	lit := strconv.Quote(v)
	if resolution.PrimitiveBase(typeRef, data.table) != "uuid" {
		return lit
	}
	data.AddExternal(uuidImportPath)
	parsed := "uuid.MustParse(" + lit + ")"
	goType := stripPointer(data.resolver.ResolveTypeRef(typeRef, data.ctx))
	if goType == "uuid.UUID" {
		return parsed
	}
	return goType + "(" + parsed + ")"
}

// scalarFill returns the fill assigning the scalar or enum default d to the Go selector
// goName of type typeRef. It returns ok=false when d equals the type's zero value, so
// there is nothing to fill.
func scalarFill(
	goName string,
	typeRef resolution.TypeRef,
	d *resolution.ExpressionValue,
	data *templateData,
) (defaultFillData, bool) {
	switch d.Kind {
	case resolution.ValueKindString:
		if d.StringValue == "" {
			return defaultFillData{}, false
		}
		return defaultFillData{
			GoName: goName,
			Expr:   stringLiteral(typeRef, d.StringValue, data),
		}, true
	case resolution.ValueKindInt:
		if d.IntValue == 0 {
			return defaultFillData{}, false
		}
		return defaultFillData{
			GoName: goName,
			Expr:   strconv.FormatInt(d.IntValue, 10),
		}, true
	case resolution.ValueKindFloat:
		if d.FloatValue == 0 {
			return defaultFillData{}, false
		}
		return defaultFillData{
			GoName: goName,
			Expr:   strconv.FormatFloat(d.FloatValue, 'g', -1, 64),
		}, true
	case resolution.ValueKindIdent:
		return identFill(goName, typeRef, d.IdentValue, data)
	case resolution.ValueKindBool,
		resolution.ValueKindArray,
		resolution.ValueKindStruct:
	default:
		panic(fmt.Sprintf("unknown value kind %d", d.Kind))
	}
	return defaultFillData{}, false
}

// identFill returns the fill of the field goName of type typeRef with the default
// ident, an enum member or a union variant, and false when the field needs no fill.
func identFill(
	goName string,
	typeRef resolution.TypeRef,
	ident string,
	data *templateData,
) (defaultFillData, bool) {
	if expr, defaulted, ok := emptyVariant(ident, typeRef, data); ok {
		// The wrapper holds the active variant behind a nil-able interface, so
		// the fill targets that field rather than the wrapper itself.
		fill := defaultFillData{
			GoName: goName + ".Variant",
			Expr:   expr,
		}
		if defaulted {
			fill.Setup = []string{"v0 := " + expr, "v0.SetDefaults()"}
			fill.Expr = "v0"
		}
		return fill, true
	}
	ev, ok := validation.ResolveEnumVariant(ident, typeRef, data.table)
	if !ok {
		return defaultFillData{}, false
	}
	form := resolution.MustForm[resolution.EnumForm](ev.Type)
	if form.IsIntEnum && ev.Variant.IntValue() == 0 {
		return defaultFillData{}, false
	}
	return defaultFillData{
		GoName: goName,
		Expr:   enumConstRef(typeRef, ev, data),
	}, true
}

// emptyVariant renders the empty Go variant struct that a bare-name union default such
// as `= const_val` selects, and reports whether that struct has SetDefaults. It returns
// ok=false when typeRef is not a union with that variant.
func emptyVariant(
	ident string,
	typeRef resolution.TypeRef,
	data *templateData,
) (expr string, defaulted, ok bool) {
	uv, ok := validation.ResolveUnionVariant(ident, typeRef, data.table)
	if !ok {
		return "", false, false
	}
	// The variant structs live with the union, not with an alias of it.
	_, unionRef, _ := resolution.Dealias(typeRef, data.table)
	unionType := stripPointer(data.resolver.ResolveTypeRef(unionRef, data.ctx))
	expr = casing.QualifiedVariantTypeName(unionType, uv.Variant.Name, ".") + "{}"
	return expr, variantSetsDefaults(uv.Union, uv.Variant, data), true
}

// enumConstRef renders the Go constant of the enum member ev that a value of type
// typeRef defaults to. The constants live with the enum, not with an alias of it.
func enumConstRef(
	typeRef resolution.TypeRef,
	ev validation.EnumVariant,
	data *templateData,
) string {
	_, enumRef, _ := resolution.Dealias(typeRef, data.table)
	enumType := stripPointer(data.resolver.ResolveTypeRef(enumRef, data.ctx))
	return enumType + naming.GetEnumValueName(ev.Variant)
}

// constraintCheckData describes a single @validate constraint assertion emitted by a
// generated Validate method.
type constraintCheckData struct {
	GoName    string
	FieldName string
	// Kind selects the assertion form: non_empty_string, min_len, max_len, max_bytes,
	// pattern (string), min_bytes (bytes), non_empty_slice, min_items, unique,
	// increasing (list), non_zero
	// (numeric or uuid), or ge, le, lt (numeric).
	Kind string
	// Arg is the length or numeric threshold literal for the kinds that take one, the
	// Go name of the compared field for lt, or the regex var for pattern.
	Arg string
	// Message is the quoted error message of an lt or pattern check.
	Message string
	// KeyGo is the Go name of the item field that a unique or increasing check
	// compares. Arg holds its wire name. An increasing check of number items has
	// neither.
	KeyGo string
	// Opens and Closes mark the first and last checks of an optional field, which the
	// template wraps in one nil guard.
	Opens, Closes bool
	// Guards marks a required check whose failure skips the later checks of its field.
	// Closes then marks the last of those checks.
	Guards bool
	// Deref is true for an optional field, whose pointer the checks dereference.
	Deref bool
	// Each is "slice" or "map" for a check of each item of a collection field, which
	// Opens and Closes wrap in a loop over the items.
	Each string
	// Key is the Go expression of a map item's path segment.
	Key string
}

// fieldConstraintChecks returns every constraint check of field: its @validate rules,
// then its lt and pattern rules. inherited and parent are as for goConstraintChecks and
// goLessThanCheck. A failed required check skips the field's later checks.
func fieldConstraintChecks(
	field resolution.Field,
	inherited bool,
	siblings []resolution.Field,
	parent *resolution.Field,
	data *templateData,
) []constraintCheckData {
	fd := data.forField(field)
	checks := goConstraintChecks(field, inherited, fd)
	if chk, ok := goLessThanCheck(field, siblings, parent); ok {
		checks = append(checks, chk)
	}
	if chk, ok := goPatternCheck(field, parent, data); ok {
		checks = append(checks, chk)
	}
	// The nil guard of an optional field already wraps its checks.
	if !field.Optional && len(checks) > 1 && (checks[0].Kind == "non_empty_string" ||
		checks[0].Kind == "non_empty_slice") {
		checks[0].Guards = true
		checks[len(checks)-1].Closes = true
	}
	return checks
}

// goConstraintChecks returns the @validate constraint assertions for a field and its
// type chain, classified against the field type's underlying primitive so a distinct
// numeric type (e.g. a Key over uint32) validates as a number. An optional field is
// checked only when present, and never for being required. An inherited field checks
// only its own rules, since the embedded parent's Validate checks its type's rules.
func goConstraintChecks(
	field resolution.Field,
	inherited bool,
	data *templateData,
) []constraintCheckData {
	if inherited {
		return fieldChecks(field, validation.Parse(field.Domains["validate"]), data)
	}
	return fieldChecks(field, validation.FieldRules(field, data.table), data)
}

// fieldChecks returns the checks of rules on field.
func fieldChecks(
	field resolution.Field,
	rules *validation.Rules,
	data *templateData,
) []constraintCheckData {
	if validation.IsEmpty(rules) {
		return nil
	}
	name := naming.GetFieldName(field)
	jsonName := casing.FieldSnake(field.Name)
	base := resolution.PrimitiveBase(field.Type, data.table)
	check := func(kind, arg string) constraintCheckData {
		return constraintCheckData{
			GoName:    name,
			FieldName: jsonName,
			Kind:      kind,
			Arg:       arg,
			Deref:     field.Optional && !typemap.Nilable(field.Type, data.table),
		}
	}
	required := rules.Required && !field.Optional
	var checks []constraintCheckData
	if validation.IsList(field.Type) {
		checks = listChecks(field, rules, required, check, data.table)
	} else {
		checks = scalarChecks(base, rules, required, check)
	}
	if field.Optional && len(checks) > 0 {
		checks[0].Opens = true
		checks[len(checks)-1].Closes = true
	}
	return checks
}

// itemType returns the item type of a list, fixed-size array, or map field, and
// whether field is a map.
func itemType(
	field resolution.Field, table *resolution.Table,
) (resolution.TypeRef, bool, bool) {
	collection, ok := resolution.Collection(field.Type, table)
	if !ok || len(collection.TypeArgs) == 0 {
		return resolution.TypeRef{}, false, false
	}
	if collection.Name == "Map" {
		return collection.TypeArgs[1], true, true
	}
	return collection.TypeArgs[0], false, true
}

// itemRules returns the type rules of the items of field, or nil when field is not a
// collection. A Go pattern of the item type stands in for its portable one.
func itemRules(field resolution.Field, table *resolution.Table) *validation.Rules {
	item, _, ok := itemType(field, table)
	if !ok {
		return nil
	}
	return validation.LangTypeRules(validation.TypeChain(item, table), "go")
}

// itemChecks returns the checks of the type rules of each item of a list, fixed-size
// array, or map field. An optional field is checked only when present.
func itemChecks(field resolution.Field, data *templateData) []constraintCheckData {
	rules := itemRules(field, data.table)
	if rules == nil || validation.IsEmpty(rules) {
		return nil
	}
	collection, _ := resolution.Collection(field.Type, data.table)
	item, isMap, _ := itemType(field, data.table)
	each, key := "slice", ""
	if isMap {
		each, key = "map", mapKeySegment(collection.TypeArgs[0], data)
	}
	check := func(kind, arg string) constraintCheckData {
		return constraintCheckData{
			GoName:    naming.GetFieldName(field),
			FieldName: casing.FieldSnake(field.Name),
			Kind:      kind,
			Arg:       arg,
			Each:      each,
			Key:       key,
			Deref:     field.Optional && !typemap.Nilable(field.Type, data.table),
		}
	}
	base := resolution.PrimitiveBase(item, data.table)
	checks := scalarChecks(base, rules, rules.Required, check)
	if rules.Pattern != nil {
		message := "must match " + *rules.Pattern
		if rules.PatternMessage != nil {
			message = *rules.PatternMessage
		}
		data.AddExternal(regexpImportPath)
		chk := check("pattern", data.patternVar(*rules.Pattern))
		chk.Message = strconv.Quote(message)
		checks = append(checks, chk)
	}
	if len(checks) == 0 {
		return nil
	}
	if each == "slice" || strings.HasPrefix(key, "strconv.") {
		data.AddExternal(strconvImportPath)
	}
	if strings.HasPrefix(key, "uuid.") {
		data.AddExternal(uuidImportPath)
	}
	checks[0].Opens = true
	checks[len(checks)-1].Closes = true
	return checks
}

// scalarChecks returns the checks of rules on a value whose primitive base is base.
// required reports whether the value must be non-zero.
func scalarChecks(
	base string,
	rules *validation.Rules,
	required bool,
	check constraintCheck,
) []constraintCheckData {
	var checks []constraintCheckData
	switch {
	case base == "uuid":
		if required || rules.NonNil {
			checks = append(checks, check("non_zero", ""))
		}
	case resolution.IsStringPrimitive(base):
		checks = stringChecks(rules, required, check)
	case base == "bytes":
		checks = bytesChecks(rules, check)
	case resolution.IsNumberPrimitive(base):
		checks = numberChecks(rules, required, check)
		if rules.MultipleOf != nil {
			checks = append(
				checks,
				check("multiple_of", numberLiteral(rules.MultipleOf)),
			)
		}
	}
	return checks
}

// listChecks returns the length, unique, and increasing checks of a list field.
// required reports whether the field must be non-empty.
func listChecks(
	field resolution.Field,
	rules *validation.Rules,
	required bool,
	check constraintCheck,
	table *resolution.Table,
) []constraintCheckData {
	var checks []constraintCheckData
	switch {
	case rules.MinLength != nil && *rules.MinLength > 1:
		checks = append(
			checks,
			check("min_items", strconv.FormatInt(*rules.MinLength, 10)),
		)
	case required, rules.MinLength != nil && *rules.MinLength == 1:
		checks = append(checks, check("non_empty_slice", ""))
	}
	checks = append(checks, uniqueChecks(field, rules, check, table)...)
	if rules.Increasing == nil {
		return checks
	}
	chk := check("increasing", "")
	if key := *rules.Increasing; key != "" {
		item, _ := field.Type.TypeArgs[0].Resolve(table)
		if f, ok := lo.Find(
			resolution.UnifiedFields(item, table),
			func(f resolution.Field) bool { return f.Name == key },
		); ok {
			chk.Arg = casing.FieldSnake(f.Name)
			chk.KeyGo = naming.GetFieldName(f)
		}
	}
	return append(checks, chk)
}

// uniqueChecks returns a check of a list field for each of its unique rules. The
// analyzer ensures that each key names a field of the item struct.
func uniqueChecks(
	field resolution.Field,
	rules *validation.Rules,
	check constraintCheck,
	table *resolution.Table,
) []constraintCheckData {
	if len(rules.Unique) == 0 || len(field.Type.TypeArgs) == 0 {
		return nil
	}
	item, ok := field.Type.TypeArgs[0].Resolve(table)
	if !ok {
		return nil
	}
	fields := resolution.UnifiedFields(item, table)
	var checks []constraintCheckData
	for _, name := range rules.Unique {
		key, ok := lo.Find(
			fields,
			func(f resolution.Field) bool { return f.Name == name },
		)
		if !ok {
			continue
		}
		chk := check("unique", casing.FieldSnake(key.Name))
		chk.KeyGo = naming.GetFieldName(key)
		checks = append(checks, chk)
	}
	return checks
}

// bytesChecks returns the min_length check of a bytes field, which counts bytes. The
// analyzer refuses a max_length rule on bytes for Go.
func bytesChecks(rules *validation.Rules, check constraintCheck) []constraintCheckData {
	if rules.MinLength == nil {
		return nil
	}
	return []constraintCheckData{
		check("min_bytes", strconv.FormatInt(*rules.MinLength, 10)),
	}
}

// goLessThanCheck returns the check of the lt rule that field sets for Go. siblings are
// the fields of field's struct, which hold the compared field. parent is the field
// that field restates a default of, or nil. A restated field that keeps its parent's
// rule has no check, since the embedded parent's Validate checks it.
func goLessThanCheck(
	field resolution.Field,
	siblings []resolution.Field,
	parent *resolution.Field,
) (constraintCheckData, bool) {
	lt := validation.LessThan(field.Domains, "go")
	if lt == nil {
		return constraintCheckData{}, false
	}
	if parent != nil {
		if inherited := validation.LessThan(parent.Domains, "go"); inherited != nil &&
			*inherited == *lt {
			return constraintCheckData{}, false
		}
	}
	other := lo.Must(lo.Find(siblings, func(f resolution.Field) bool {
		return f.Name == lt.Field
	}))
	message := lt.Message
	if message == "" {
		message = "must be less than " + lt.Field
	}
	return constraintCheckData{
		GoName:    naming.GetFieldName(field),
		FieldName: casing.FieldSnake(field.Name),
		Kind:      "lt",
		Arg:       naming.GetFieldName(other),
		Message:   strconv.Quote(message),
	}, true
}

// goPattern returns the pattern rule that field sets for Go: the @go validate pattern
// of the field or its type chain, or else their @validate pattern.
func goPattern(field resolution.Field, table *resolution.Table) *validation.Match {
	rules := validation.LangFieldRules(field, table, "go")
	if rules.Pattern == nil {
		return nil
	}
	m := &validation.Match{Pattern: *rules.Pattern}
	if rules.PatternMessage != nil {
		m.Message = *rules.PatternMessage
	}
	return m
}

// goPatternCheck returns the check of the pattern rule that field sets for Go, which an
// optional field passes when absent. parent is the field that field restates a default
// of, or nil. A restated field that keeps its parent's rule has no check, since the
// embedded parent's Validate checks it.
func goPatternCheck(
	field resolution.Field,
	parent *resolution.Field,
	data *templateData,
) (constraintCheckData, bool) {
	m := goPattern(field, data.table)
	if m == nil {
		return constraintCheckData{}, false
	}
	if parent != nil {
		if inherited := goPattern(*parent, data.table); inherited != nil &&
			*inherited == *m {
			return constraintCheckData{}, false
		}
	}
	message := m.Message
	if message == "" {
		message = "must match " + m.Pattern
	}
	data.AddExternal(regexpImportPath)
	return constraintCheckData{
		GoName:    naming.GetFieldName(field),
		FieldName: casing.FieldSnake(field.Name),
		Kind:      "pattern",
		Arg:       data.patternVar(m.Pattern),
		Message:   strconv.Quote(message),
		Opens:     field.Optional,
		Closes:    field.Optional,
		Deref:     field.Optional,
	}, true
}

// constraintCheck builds the check of one constraint kind with its argument.
type constraintCheck func(kind, arg string) constraintCheckData

// stringChecks returns the length checks of a string field. required reports whether
// the field must be non-empty.
func stringChecks(
	rules *validation.Rules, required bool, check constraintCheck,
) []constraintCheckData {
	var checks []constraintCheckData
	switch {
	case rules.MinLength != nil && *rules.MinLength > 1:
		checks = append(
			checks,
			check("min_len", strconv.FormatInt(*rules.MinLength, 10)),
		)
	case required, rules.MinLength != nil && *rules.MinLength == 1:
		checks = append(checks, check("non_empty_string", ""))
	}
	if rules.MaxLength != nil {
		checks = append(
			checks,
			check("max_len", strconv.FormatInt(*rules.MaxLength, 10)),
		)
	}
	if rules.MaxBytes != nil {
		checks = append(
			checks,
			check("max_bytes", strconv.FormatInt(*rules.MaxBytes, 10)),
		)
	}
	return checks
}

// numberChecks returns the zero and bound checks of a numeric field. required reports
// whether the field must be non-zero.
func numberChecks(
	rules *validation.Rules, required bool, check constraintCheck,
) []constraintCheckData {
	var checks []constraintCheckData
	if required {
		checks = append(checks, check("non_zero", ""))
	}
	if rules.Min != nil {
		checks = append(checks, check("ge", numberLiteral(rules.Min)))
	}
	if rules.GT != nil {
		checks = append(checks, check("gt", numberLiteral(rules.GT)))
	}
	if rules.Max != nil {
		checks = append(checks, check("le", numberLiteral(rules.Max)))
	}
	if rules.Finite {
		checks = append(checks, check("finite", ""))
	}
	return checks
}

// numberLiteral renders a numeric constraint value as a Go literal.
func numberLiteral(n *validation.Number) string {
	if n.IsInt {
		return strconv.FormatInt(n.Int, 10)
	}
	return strconv.FormatFloat(n.Float, 'g', -1, 64)
}

// goEnumCheck returns an enum-membership validation for a field whose type is an enum,
// or for each key of a map keyed by an enum. An optional field is checked only when
// present.
func goEnumCheck(field resolution.Field, data *templateData) (enumCheckData, bool) {
	ref, mapKey := field.Type, false
	m := underlyingContainer(field.Type, data)
	if m.Name == "Map" && len(m.TypeArgs) == 2 {
		ref, mapKey = m.TypeArgs[0], true
	}
	resolved, _, ok := resolution.Dealias(ref, data.table)
	if !ok {
		return enumCheckData{}, false
	}
	if _, ok := resolved.Form.(resolution.EnumForm); !ok {
		return enumCheckData{}, false
	}
	return enumCheckData{
		GoName:    naming.GetFieldName(field),
		FieldName: casing.FieldSnake(field.Name),
		Optional:  field.Optional,
		MapKey:    mapKey,
	}, true
}

func stripPointer(goType string) string { return strings.TrimPrefix(goType, "*") }

// recurseKind describes how a generated Validate method reaches into a field whose type
// carries its own Validate: a direct value, a nilable pointer, the elements of a
// slice/array, or the values of a map.
type recurseKind string

const (
	recurseValue   recurseKind = "value"
	recursePointer recurseKind = "pointer"
	recurseSlice   recurseKind = "slice"
	// recurseNestedSlice reaches the elements of each slice in a slice of slices.
	recurseNestedSlice recurseKind = "nested_slice"
	recurseMap         recurseKind = "map"
)

// recurseStepData describes one nested call a generated method makes into a field (or
// an embedded type) whose own type carries the method. JSONName is the wire field name
// used as the Validate error path segment; it is empty for an embedded type, whose
// fields are promoted to the embedder's level and so take no path segment.
type recurseStepData struct {
	GoName   string
	JSONName string
	Kind     recurseKind
	// Key is the Go expression of the path segment for a map key, set for a map step.
	Key string
	// Groups marks a SetDefaults step into a type that has a `@default group`, which
	// splits its defaults into SetUngroupedDefaults and DefaultGroups.
	Groups bool
}

// fieldHasOwn reports whether a field is itself a reason for its struct to emit a
// method, independent of any nested type: an enum membership or constraint check for
// Validate.
type fieldHasOwn func(resolution.Field, *templateData) bool

func defaultsHasOwn(f resolution.Field, data *templateData) bool {
	return len(goDefaultFills(f, data.probe())) > 0
}

func validateHasOwn(f resolution.Field, data *templateData) bool {
	probe := data.probe()
	if _, ok := goEnumCheck(f, probe); ok {
		return true
	}
	return len(goConstraintChecks(f, false, probe)) > 0 ||
		validation.LessThan(f.Domains, "go") != nil ||
		goPattern(f, data.table) != nil ||
		hasItemChecks(f, data.table)
}

// hasItemChecks reports whether itemChecks returns a check for field.
func hasItemChecks(field resolution.Field, table *resolution.Table) bool {
	rules := itemRules(field, table)
	if rules == nil || validation.IsEmpty(rules) {
		return false
	}
	if rules.Pattern != nil {
		return true
	}
	item, _, _ := itemType(field, table)
	none := func(string, string) constraintCheckData { return constraintCheckData{} }
	base := resolution.PrimitiveBase(item, table)
	return len(scalarChecks(base, rules, rules.Required, none)) > 0
}

// methodRule selects the types that emit a recursive method.
type methodRule struct {
	// hasOwn reports that a field is itself a reason for its struct to emit the method.
	hasOwn fieldHasOwn
	// skip reports that a field is out of the method and of any recursion into it.
	skip fieldHasOwn
	// everyUnion reports that every union emits the method.
	everyUnion bool
	// typeHasOwn reports that a struct is itself a reason to emit the method, or is
	// nil when no struct is.
	typeHasOwn func(resolution.Type) bool
}

// validateRule makes every union emit Validate, which rejects a union with no
// variant.
var validateRule = methodRule{
	hasOwn:     validateHasOwn,
	skip:       validateSkip,
	everyUnion: true,
	typeHasOwn: func(t resolution.Type) bool {
		return validation.SamplesPerReadOf(t) != nil
	},
}

// validateSkip reports whether a field carries `@validate skip`, excluding it from
// generated validation and any recursion into it. Used for reference fields (a parent
// key, label keys) that hold a stub rather than embedded data.
func validateSkip(f resolution.Field, _ *templateData) bool {
	domain, ok := f.Domains["validate"]
	if !ok {
		return false
	}
	return validation.Parse(domain).Skip
}

// resolvesToMethodType reports whether ref resolves, through any aliases, to a struct
// or union — a type that can carry a Validate method — rather than a primitive, a
// builtin container (Array/Map), or a type parameter.
func resolvesToMethodType(ref resolution.TypeRef, data *templateData) bool {
	if ref.IsTypeParam() || ref.Name == "Array" || ref.Name == "Map" {
		return false
	}
	resolved, _, ok := resolution.Dealias(ref, data.table)
	if !ok {
		return false
	}
	switch resolved.Form.(type) {
	case resolution.StructForm, resolution.UnionForm:
		return true
	}
	return false
}

// probeData returns a copy of data whose import manager is a scratch instance, so
// rendering done only to answer a has-own probe registers no imports on the real file.
func probeData(data *templateData) *templateData {
	m := imports.NewManager()
	r := *data.resolver
	r.ImportAdder = m
	d := *data
	d.Manager = m
	d.resolver = &r
	return &d
}

// typeNeedsMethod reports whether the type named by ref emits the method of rule: it is
// a union and rule.everyUnion is set, or it has a field satisfying rule.hasOwn, or a
// nested struct field, slice/array element, map value, union base, or union variant
// payload that (transitively) does. A type parameter, or a struct with a type parameter
// that has no default, never emits a method. visited guards against cycles in recursive
// types. Probing must not leak imports into the emitted file, so rule.hasOwn runs
// against a scratch-import copy of data.
func typeNeedsMethod(
	ref resolution.TypeRef,
	data *templateData,
	visited set.Set[string],
	rule methodRule,
) bool {
	if ref.IsTypeParam() {
		return false
	}
	switch ref.Name {
	case "Array":
		return len(ref.TypeArgs) == 1 &&
			typeNeedsMethod(ref.TypeArgs[0], data, visited, rule)
	case "Map":
		return len(ref.TypeArgs) == 2 &&
			typeNeedsMethod(ref.TypeArgs[1], data, visited, rule)
	}
	if visited.Contains(ref.Name) {
		return false
	}
	visited.Add(ref.Name)
	resolved, ok := ref.Resolve(data.table)
	if !ok {
		return false
	}
	switch form := resolved.Form.(type) {
	case resolution.StructForm:
		return structNeedsMethod(resolved, form, data, visited, rule)
	case resolution.UnionForm:
		return unionNeedsMethod(form, data, visited, rule)
	case resolution.AliasForm:
		return typeNeedsMethod(form.Target, data, visited, rule)
	case resolution.DistinctForm:
		// A distinct struct has none of its base's methods, so only a distinct slice or
		// map takes part.
		base := underlyingContainer(ref, data)
		return (base.Name == "Array" || base.Name == "Map") &&
			typeNeedsMethod(base, data, visited, rule)
	}
	return false
}

func structNeedsMethod(
	resolved resolution.Type,
	form resolution.StructForm,
	data *templateData,
	visited set.Set[string],
	rule methodRule,
) bool {
	if len(resolution.NonDefaultedTypeParams(form.TypeParams)) > 0 {
		return false
	}
	if rule.typeHasOwn != nil && rule.typeHasOwn(resolved) {
		return true
	}
	probe := probeData(data)
	fields, _ := resolution.RecordFields(resolved, data.table)
	for _, field := range fields {
		if rule.skip(field, data) {
			continue
		}
		if rule.hasOwn(field, probe) ||
			typeNeedsMethod(field.Type, data, visited, rule) {
			return true
		}
	}
	return false
}

func unionNeedsMethod(
	form resolution.UnionForm,
	data *templateData,
	visited set.Set[string],
	rule methodRule,
) bool {
	if rule.everyUnion {
		return true
	}
	for _, base := range form.Extends {
		if typeNeedsMethod(base, data, visited, rule) {
			return true
		}
	}
	for _, variant := range form.Variants {
		if typeNeedsMethod(variant.Type, data, visited, rule) {
			return true
		}
	}
	return false
}

// hasSliceRecurse reports whether any step iterates a slice or array, which requires
// the strconv import for the index path segment in a generated Validate method.
func hasSliceRecurse(steps []recurseStepData) bool {
	for _, step := range steps {
		if step.Kind == recurseSlice || step.Kind == recurseNestedSlice {
			return true
		}
	}
	return false
}

// loopIndexes returns the index names a Validate method declares: i for a loop over a
// slice or the index callback of a unique or increasing check, and j for the inner
// loop over a slice of slices.
func loopIndexes(steps []recurseStepData, checks []constraintCheckData) []string {
	var indexes []string
	if hasSliceRecurse(steps) || lo.SomeBy(checks, func(c constraintCheckData) bool {
		return c.Each == "slice" || c.Kind == "unique" || c.Kind == "increasing"
	}) {
		indexes = append(indexes, "i")
	}
	if lo.SomeBy(steps, func(s recurseStepData) bool {
		return s.Kind == recurseNestedSlice
	}) {
		indexes = append(indexes, "j")
	}
	return indexes
}

// addRecurseImports adds the imports that the path segments of steps need: strconv for
// a slice index or an integer map key, and uuid for a distinct uuid map key.
func addRecurseImports(steps []recurseStepData, data *templateData) {
	keyUses := func(pkg string) func(recurseStepData) bool {
		return func(step recurseStepData) bool {
			return strings.HasPrefix(step.Key, pkg+".")
		}
	}
	if hasSliceRecurse(steps) || lo.SomeBy(steps, keyUses(strconvImportPath)) {
		data.AddExternal(strconvImportPath)
	}
	if lo.SomeBy(steps, keyUses("uuid")) {
		data.AddExternal(uuidImportPath)
	}
}

// mapKeySegment returns the Go expression that turns the map key variable into a
// validation path segment for a key of type ref.
func mapKeySegment(ref resolution.TypeRef, data *templateData) string {
	distinct := false
	for {
		resolved, _, ok := resolution.Dealias(ref, data.table)
		if !ok {
			break
		}
		if form, ok := resolved.Form.(resolution.EnumForm); ok {
			if form.IsIntEnum {
				return "strconv.FormatInt(int64(key), 10)"
			}
			return "string(key)"
		}
		form, ok := resolved.Form.(resolution.DistinctForm)
		if !ok {
			break
		}
		distinct, ref = true, form.Base
	}
	switch base := resolution.PrimitiveBase(ref, data.table); {
	case base == "uuid" && distinct:
		return "uuid.UUID(key).String()"
	case base == "uuid":
		return "key.String()"
	case base == "string" && (distinct || ref.Name != "string"):
		return "string(key)"
	case strings.HasPrefix(base, "uint"):
		return "strconv.FormatUint(uint64(key), 10)"
	case resolution.IsNumberPrimitive(base) && !strings.HasPrefix(base, "float"):
		return "strconv.FormatInt(int64(key), 10)"
	}
	return "key"
}

// underlyingContainer returns the Array or Map that ref names through aliases and
// distinct types, or ref itself when it names neither. Go ranges over a distinct slice
// or map as it does over the container.
func underlyingContainer(
	ref resolution.TypeRef,
	data *templateData,
) resolution.TypeRef {
	cur := ref
	for visited := set.New[string](); !visited.Contains(cur.Name); {
		visited.Add(cur.Name)
		resolved, ok := cur.Resolve(data.table)
		if !ok {
			return ref
		}
		switch form := resolved.Form.(type) {
		case resolution.AliasForm:
			cur = form.Target
		case resolution.DistinctForm:
			cur = form.Base
		default:
			return ref
		}
		if cur.Name == "Array" || cur.Name == "Map" {
			return cur
		}
	}
	return ref
}

// goRecurseStep returns the nested-method step for a field whose type (transitively)
// needs the method of rule, or ok=false when the field needs no recursion.
func goRecurseStep(
	field resolution.Field,
	data *templateData,
	rule methodRule,
) (recurseStepData, bool) {
	ref := field.Type
	step := recurseStepData{
		GoName:   naming.GetFieldName(field),
		JSONName: casing.FieldSnake(field.Name),
	}
	needs := func(r resolution.TypeRef) bool {
		return resolvesToMethodType(r, data) &&
			typeNeedsMethod(r, data, set.New[string](), rule)
	}
	ref = underlyingContainer(ref, data)
	switch ref.Name {
	case "Array":
		if len(ref.TypeArgs) != 1 {
			return recurseStepData{}, false
		}
		elem := underlyingContainer(ref.TypeArgs[0], data)
		if elem.Name == "Array" && len(elem.TypeArgs) == 1 &&
			needs(elem.TypeArgs[0]) {
			step.Kind = recurseNestedSlice
			return step, true
		}
		if needs(elem) {
			step.Kind = recurseSlice
			return step, true
		}
		return recurseStepData{}, false
	case "Map":
		if len(ref.TypeArgs) == 2 && needs(ref.TypeArgs[1]) {
			step.Kind = recurseMap
			step.Key = mapKeySegment(ref.TypeArgs[0], data)
			return step, true
		}
		return recurseStepData{}, false
	}
	if !needs(ref) {
		return recurseStepData{}, false
	}
	step.Kind = recurseValue
	if field.Optional {
		step.Kind = recursePointer
	}
	return step, true
}

// groupMemberData is the zero comparison for one member of a default group.
type groupMemberData struct {
	GoName  string
	ZeroLit string
}

// defaultGroupData describes a set of fields whose defaults apply as a unit. The
// generated DefaultGroups sets every member only when all of them hold their zero
// value, so an input that sets part of the group keeps its zero members.
type defaultGroupData struct {
	// Members is every field in the group, rendered into the all-zero guard.
	Members []groupMemberData
	// Fills is the subset of members carrying a non-zero default, the only ones with
	// anything to assign.
	Fills []defaultFillData
}

// defaultGroupName returns the group a field's default belongs to, or "" when the
// field fills on its own.
func defaultGroupName(f resolution.Field) string {
	return domain.GetStringFromField(f, "default", "group")
}

// goDefaultGroups returns one entry per `@default group` declared across fields, in
// first-declaration order. A group whose members all default to their zero value has
// nothing to assign and is dropped.
func goDefaultGroups(
	fields []resolution.Field,
	data *templateData,
) []defaultGroupData {
	var order []string
	byName := make(map[string]*defaultGroupData)
	for _, f := range fields {
		name := defaultGroupName(f)
		if name == "" || f.Default == nil || f.Optional {
			continue
		}
		fd := data.forField(f)
		member, ok := groupMember(f, fd)
		if !ok {
			continue
		}
		g, seen := byName[name]
		if !seen {
			g = &defaultGroupData{}
			byName[name] = g
			order = append(order, name)
		}
		g.Members = append(g.Members, member)
		g.Fills = append(g.Fills, goDefaultFills(f, fd)...)
	}
	groups := make([]defaultGroupData, 0, len(order))
	for _, name := range order {
		if g := byName[name]; len(g.Fills) > 0 {
			groups = append(groups, *g)
		}
	}
	return groups
}

// groupMember returns the zero comparison for one group member. It returns ok=false
// for a default kind with no zero literal, which checkDefaultGroups rejects from a
// group.
func groupMember(f resolution.Field, data *templateData) (groupMemberData, bool) {
	name := naming.GetFieldName(f)
	switch f.Default.Kind {
	case resolution.ValueKindString:
		return groupMemberData{GoName: name, ZeroLit: `""`}, true
	case resolution.ValueKindInt, resolution.ValueKindFloat:
		return groupMemberData{GoName: name, ZeroLit: "0"}, true
	case resolution.ValueKindIdent:
		ev, ok := validation.ResolveEnumVariant(
			f.Default.IdentValue,
			f.Type,
			data.table,
		)
		if !ok {
			return groupMemberData{}, false
		}
		form, isEnum := ev.Type.Form.(resolution.EnumForm)
		if !isEnum || form.IsIntEnum {
			return groupMemberData{}, false
		}
		return groupMemberData{GoName: name, ZeroLit: `""`}, true
	case resolution.ValueKindBool,
		resolution.ValueKindArray,
		resolution.ValueKindStruct:
	default:
		panic(fmt.Sprintf("unknown value kind %d", f.Default.Kind))
	}
	return groupMemberData{}, false
}

// variantSetsDefaults reports whether the Go struct of variant v of form emits
// SetDefaults, by the rule the generated variant follows.
func variantSetsDefaults(
	form resolution.UnionForm,
	v resolution.UnionVariant,
	data *templateData,
) bool {
	// A named payload embeds the union's bases beside it.
	if !v.Inline {
		return lo.SomeBy(
			append(slices.Clone(form.Extends), v.Type),
			func(ref resolution.TypeRef) bool {
				return typeSetsDefaults(ref, data, set.New[string]())
			},
		)
	}
	payload, ok := v.Type.Resolve(data.table)
	if !ok {
		return false
	}
	inherited, declared := resolver.VariantBases(form, v, "go", data.table)
	for _, ref := range inherited {
		if typeSetsDefaults(ref, data, set.New[string]()) {
			return true
		}
	}
	fields := declared
	if pform, ok := payload.Form.(resolution.StructForm); ok {
		fields = slices.Concat(declared, pform.Fields)
	}
	probe := probeData(data)
	return lo.SomeBy(
		fields,
		func(f resolution.Field) bool {
			return defaultsHasOwn(f, probe) ||
				(!f.Optional && typeSetsDefaults(f.Type, data, set.New[string]()))
		},
	)
}

// typeSetsDefaults reports whether ref names a struct that emits SetDefaults: one with
// a field that has a static default, or with a required struct field or embedded
// parent whose type emits SetDefaults. A union never does, since its zero value holds
// no variant. visited guards against cycles in recursive types.
func typeSetsDefaults(
	ref resolution.TypeRef,
	data *templateData,
	visited set.Set[string],
) bool {
	if ref.IsTypeParam() || ref.Name == "Array" || ref.Name == "Map" ||
		visited.Contains(ref.Name) {
		return false
	}
	visited.Add(ref.Name)
	// An alias names the same Go type as its target.
	resolved, _, ok := resolution.Dealias(ref, data.table)
	if !ok {
		return false
	}
	form, ok := resolved.Form.(resolution.StructForm)
	if !ok || len(resolution.NonDefaultedTypeParams(form.TypeParams)) > 0 {
		return false
	}
	probe := probeData(data)
	fields, _ := resolution.RecordFields(resolved, data.table)
	return lo.SomeBy(
		fields,
		func(f resolution.Field) bool {
			return defaultsHasOwn(f, probe) ||
				(!f.Optional && typeSetsDefaults(f.Type, data, visited))
		},
	)
}

// setDefaultsSteps returns the SetDefaults calls a generated SetDefaults makes into
// embedded types and required struct fields. Optional, slice, and map fields hold no
// value until the input supplies one, so their own decode hooks default them.
func setDefaultsSteps(
	embeds []embeddedType,
	fields []resolution.Field,
	data *templateData,
) []recurseStepData {
	var steps []recurseStepData
	for _, e := range embeds {
		if typeSetsDefaults(e.ref, data, set.New[string]()) {
			steps = append(steps, recurseStepData{
				GoName: embedFieldName(e.rendered),
				Groups: typeHasGroups(e.ref, data, set.New[string]()),
			})
		}
	}
	for _, f := range fields {
		if !f.Optional && typeSetsDefaults(f.Type, data, set.New[string]()) {
			steps = append(steps, recurseStepData{
				GoName: naming.GetFieldName(f),
				Groups: typeHasGroups(f.Type, data, set.New[string]()),
			})
		}
	}
	return steps
}

// variantHasGroups reports whether the variant v of the union form has a `@default
// group` in its payload or in a type it sets the defaults of.
func variantHasGroups(
	form resolution.UnionForm,
	v resolution.UnionVariant,
	data *templateData,
) bool {
	hasGroups := func(ref resolution.TypeRef) bool {
		return typeHasGroups(ref, data, set.New[string]())
	}
	if !v.Inline {
		return lo.SomeBy(append(slices.Clone(form.Extends), v.Type), hasGroups)
	}
	payload, ok := v.Type.Resolve(data.table)
	if !ok {
		return false
	}
	inherited, declared := resolver.VariantBases(form, v, "go", data.table)
	if lo.SomeBy(inherited, hasGroups) {
		return true
	}
	fields := declared
	if pform, ok := payload.Form.(resolution.StructForm); ok {
		fields = slices.Concat(declared, pform.Fields)
	}
	probe := probeData(data)
	return lo.SomeBy(
		fields,
		func(f resolution.Field) bool {
			return (defaultGroupName(f) != "" && defaultsHasOwn(f, probe)) ||
				(!f.Optional && hasGroups(f.Type))
		},
	)
}

// typeHasGroups reports whether ref names a struct that has a `@default group` with a
// default to set, in its own fields or in a required struct field or embedded parent.
// visited guards against cycles in recursive types.
func typeHasGroups(
	ref resolution.TypeRef,
	data *templateData,
	visited set.Set[string],
) bool {
	if ref.IsTypeParam() || ref.Name == "Array" || ref.Name == "Map" ||
		visited.Contains(ref.Name) {
		return false
	}
	visited.Add(ref.Name)
	resolved, _, ok := resolution.Dealias(ref, data.table)
	if !ok {
		return false
	}
	form, ok := resolved.Form.(resolution.StructForm)
	if !ok || len(resolution.NonDefaultedTypeParams(form.TypeParams)) > 0 {
		return false
	}
	probe := probeData(data)
	fields, _ := resolution.RecordFields(resolved, data.table)
	return lo.SomeBy(
		fields,
		func(f resolution.Field) bool {
			return (defaultGroupName(f) != "" && defaultsHasOwn(f, probe)) ||
				(!f.Optional && typeHasGroups(f.Type, data, visited))
		},
	)
}
