// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package defaults renders schema default values as C++ expressions.
package defaults

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/validation"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin/cpp/keywords"
	cppnaming "github.com/synnaxlabs/oracle/plugin/cpp/naming"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/enum"
	"github.com/synnaxlabs/oracle/plugin/internal/arrays"
	"github.com/synnaxlabs/oracle/plugin/internal/literal"
	"github.com/synnaxlabs/oracle/plugin/internal/telem"
	"github.com/synnaxlabs/oracle/resolution"
)

// Renderer renders default values for one generated namespace.
type Renderer struct {
	// Table resolves type references.
	Table *resolution.Table
	// TypeName returns the C++ spelling of a type reference.
	TypeName func(resolution.TypeRef) string
	// FilePath is the schema file of the generated file.
	FilePath string
	// Include, when set, receives the header of each enum from another schema that a
	// default references.
	Include func(path string)
}

// Literal renders val as a C++ brace-init literal. typeRef is the declared type of val.
// It returns "" for a default with no C++ form, such as the create sentinel.
func (r Renderer) Literal(
	typeRef resolution.TypeRef,
	val resolution.ExpressionValue,
) string {
	switch val.Kind {
	case resolution.ValueKindString:
		if resolution.PrimitiveBase(typeRef, r.Table) == "bytes" {
			return r.wrapDistinct(typeRef, "{}")
		}
		return r.wrapDistinct(typeRef, literal.CppString(val.StringValue))
	case resolution.ValueKindInt:
		return r.wrapDistinct(typeRef, strconv.FormatInt(val.IntValue, 10))
	case resolution.ValueKindFloat:
		return r.wrapDistinct(typeRef, literal.Float(val.FloatValue))
	case resolution.ValueKindBool:
		return strconv.FormatBool(val.BoolValue)
	case resolution.ValueKindIdent:
		if ev, ok := validation.ResolveEnumVariant(
			val.IdentValue,
			typeRef,
			r.Table,
		); ok {
			return r.EnumVariant(ev)
		}
		if val.IdentValue == "true" || val.IdentValue == "false" {
			return val.IdentValue
		}
		if val.IdentValue == "now" && telem.IsTimeStamp(typeRef, r.Table, "cpp") {
			return "x::telem::Timestamp::now()"
		}
		if uv, ok := validation.ResolveUnionVariant(
			val.IdentValue,
			typeRef,
			r.Table,
		); ok {
			// The variant structs live with the union, not with an alias of it.
			_, unionRef, _ := resolution.Dealias(typeRef, r.Table)
			union := r.TypeName(unionRef)
			return InPlaceVariant(
				union,
				cppnaming.QualifiedVariantTypeName(union, uv.Variant.Name),
			)
		}
		return ""
	case resolution.ValueKindArray:
		elem := arrayElementType(typeRef, r.Table)
		parts := make([]string, 0, len(val.Elements))
		for _, el := range val.Elements {
			parts = append(parts, r.Literal(elem, el))
		}
		lit := "{" + strings.Join(parts, ", ") + "}"
		if r.isFixedSizeWrapper(typeRef) {
			// The wrapper is not an aggregate. The outer braces call its constructor
			// from std::array, and the middle braces open the array's inner C array.
			return "{{" + lit + "}}"
		}
		return lit
	case resolution.ValueKindStruct:
		return r.structLiteral(typeRef, val)
	default:
		panic(fmt.Sprintf("unknown value kind %d", val.Kind))
	}
}

// InPlaceVariant renders a value of the std::variant union that holds a
// default-constructed variant. It builds the variant in place: GCC flags a temporary
// variant struct that holds a nested std::variant with -Wmaybe-uninitialized.
func InPlaceVariant(union, variant string) string {
	return fmt.Sprintf("%s{std::in_place_type<%s>}", union, variant)
}

// EnumVariant renders a fully-qualified C++ reference to an enum variant. Int enums
// generate as enum classes and are referenced Enum::Variant. String enums generate as
// ENUM_VARIANT string constants.
func (r Renderer) EnumVariant(ev validation.EnumVariant) string {
	ref := fmt.Sprintf(
		"%s::%s",
		ev.Type.Name,
		keywords.Escape(lo.PascalCase(ev.Variant.Name)),
	)
	if form, ok := ev.Type.Form.(resolution.EnumForm); ok && !form.IsIntEnum {
		ref = cppnaming.EnumConstant(ev.Type.Name, ev.Variant.Name)
	}
	if ev.Type.FilePath != r.FilePath {
		targetOutputPath := enum.FindOutputPath(ev.Type, r.Table, "cpp")
		if targetOutputPath != "" {
			if r.Include != nil {
				r.Include(targetOutputPath + "/types.gen.h")
			}
			ns := cppnaming.Namespace(targetOutputPath)
			return fmt.Sprintf("::%s::%s", ns, ref)
		}
	}
	return ref
}

// structLiteral renders a struct default as a designated-initializer list, in the
// struct's declaration order as C++ requires.
func (r Renderer) structLiteral(
	typeRef resolution.TypeRef,
	val resolution.ExpressionValue,
) string {
	resolved, structRef, ok := resolution.Dealias(typeRef, r.Table)
	if !ok {
		return "{}"
	}
	provided := make(map[string]resolution.ExpressionValue, len(val.Fields))
	for _, fv := range val.Fields {
		provided[fv.Name] = fv.Value
	}
	args := resolution.TypeArgMap(
		resolution.TypeParams(resolved.Form),
		structRef.TypeArgs,
	)
	parts := make([]string, 0, len(val.Fields))
	for _, f := range resolution.UnifiedFields(resolved, r.Table) {
		v, has := provided[f.Name]
		if !has {
			continue
		}
		fieldType := resolution.SubstituteTypeRef(f.Type, args)
		parts = append(
			parts,
			fmt.Sprintf(".%s = %s", fieldName(f), r.Literal(fieldType, v)),
		)
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// wrapDistinct direct-initializes a scalar literal with its C++ type when typeRef
// resolves to a distinct type. Hand-written distinct types such as x::telem::Rate and
// x::telem::DataType expose only explicit constructors, so a bare literal fails
// copy-initialization both as a member initializer and as a parser.field fallback.
func (r Renderer) wrapDistinct(typeRef resolution.TypeRef, literal string) string {
	if !resolution.IsDistinct(typeRef, r.Table) {
		return literal
	}
	return fmt.Sprintf("%s(%s)", r.TypeName(typeRef), literal)
}

// isFixedSizeWrapper reports whether typeRef generates as a distinct type that wraps a
// fixed-size std::array.
func (r Renderer) isFixedSizeWrapper(typeRef resolution.TypeRef) bool {
	resolved, _, ok := resolution.Dealias(typeRef, r.Table)
	if !ok {
		return false
	}
	form, ok := resolved.Form.(resolution.DistinctForm)
	if !ok {
		return false
	}
	base, ok := arrays.Wrapped(form, r.Table)
	return ok && base.ArraySize != nil
}

func fieldName(field resolution.Field) string {
	name := domain.GetFieldName(field, "cpp")
	if name == field.Name {
		name = casing.FieldSnake(field.Name)
	}
	return keywords.Escape(name)
}

func arrayElementType(
	typeRef resolution.TypeRef,
	table *resolution.Table,
) resolution.TypeRef {
	if elem, ok := resolution.ArrayElement(typeRef, table); ok {
		return elem
	}
	return typeRef
}
