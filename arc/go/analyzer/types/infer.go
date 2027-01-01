// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

import (
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/constraints"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
)

// InferFromTypeContext extracts the concrete type from an Arc type annotation.
func InferFromTypeContext(ctx parser.ITypeContext) (types.Type, error) {
	if ctx == nil {
		return types.Type{}, nil
	}
	if primitive := ctx.PrimitiveType(); primitive != nil {
		t, err := inferPrimitiveType(primitive)
		if err != nil {
			return types.Type{}, err
		}
		if unitSuffix := ctx.UnitSuffix(); unitSuffix != nil {
			t, err = applyUnitSuffix(t, unitSuffix)
			if err != nil {
				return types.Type{}, err
			}
		}
		return t, nil
	}
	if channel := ctx.ChannelType(); channel != nil {
		return inferChannelType(channel)
	}
	if series := ctx.SeriesType(); series != nil {
		return inferSeriesType(series)
	}
	return types.Type{}, codes.UnresolvedType.Errorf("could not determine type")
}

func applyUnitSuffix(t types.Type, ctx parser.IUnitSuffixContext) (types.Type, error) {
	text := ctx.GetText()
	unit, ok := units.Resolve(text)
	if ok {
		t.Unit = unit
		return t, nil
	}
	for _, factor := range ctx.AllUnitFactor() {
		name := factor.IDENTIFIER().GetText()
		if _, ok := units.Resolve(name); !ok {
			return types.Type{}, codes.UnknownUnit.Errorf("unknown unit: %s", name)
		}
	}
	if _, under, _ := strings.Cut(text, "/"); strings.Contains(under, "*") {
		return types.Type{}, codes.UnknownUnit.Errorf(
			"unknown unit: %s, write each * before the first /", text,
		)
	}
	return types.Type{}, codes.UnknownUnit.Errorf("unknown unit: %s", text)
}

func inferPrimitiveType(ctx parser.IPrimitiveTypeContext) (types.Type, error) {
	if numeric := ctx.NumericType(); numeric != nil {
		return inferNumericType(numeric)
	}
	if ctx.STR() != nil {
		return types.String(), nil
	}
	if ctx.BOOL() != nil {
		return types.Bool(), nil
	}
	panic(errors.New("unknown type: expected a primitive (i32, f64, str, etc.)"))
}

func inferNumericType(ctx parser.INumericTypeContext) (types.Type, error) {
	if integer := ctx.IntegerType(); integer != nil {
		return inferIntegerType(integer)
	}
	if float := ctx.FloatType(); float != nil {
		return inferFloatType(float)
	}
	panic(errors.New("unknown type: expected a numeric type (i32, f64, etc.)"))
}

func inferIntegerType(ctx parser.IIntegerTypeContext) (types.Type, error) {
	text := ctx.GetText()
	switch text {
	case "i8":
		return types.I8(), nil
	case "i16":
		return types.I16(), nil
	case "i32":
		return types.I32(), nil
	case "i64":
		return types.I64(), nil
	case "u8":
		return types.U8(), nil
	case "u16":
		return types.U16(), nil
	case "u32":
		return types.U32(), nil
	case "u64":
		return types.U64(), nil
	default:
		panic(errors.Newf("unknown integer type: %s", text))
	}
}

func inferFloatType(ctx parser.IFloatTypeContext) (types.Type, error) {
	text := ctx.GetText()
	switch text {
	case "f32":
		return types.F32(), nil
	case "f64":
		return types.F64(), nil
	default:
		panic(errors.Newf("unknown float type: %s", text))
	}
}

func inferChannelType(ctx parser.IChannelTypeContext) (types.Type, error) {
	var valueType types.Type
	var err error
	if primitive := ctx.PrimitiveType(); primitive != nil {
		valueType, err = inferUnitType(primitive, ctx.UnitSuffix())
		if err != nil {
			return types.Type{}, err
		}
	} else if series := ctx.SeriesType(); series != nil {
		valueType, err = inferSeriesType(series)
		if err != nil {
			return types.Type{}, err
		}
	}
	return types.Chan(valueType), nil
}

// inferUnitType returns the type of primitive with unitSuffix, if any, applied.
func inferUnitType(
	primitive parser.IPrimitiveTypeContext, unitSuffix parser.IUnitSuffixContext,
) (types.Type, error) {
	t, err := inferPrimitiveType(primitive)
	if err != nil {
		return types.Type{}, err
	}
	if unitSuffix == nil {
		return t, nil
	}
	return applyUnitSuffix(t, unitSuffix)
}

func inferSeriesType(ctx parser.ISeriesTypeContext) (types.Type, error) {
	if primitive := ctx.PrimitiveType(); primitive != nil {
		valueType, err := inferUnitType(primitive, ctx.UnitSuffix())
		if err != nil {
			return types.Type{}, err
		}
		return types.Series(valueType), nil
	}
	panic(errors.New("series elements must be a primitive type (i32, f64, str, etc.)"))
}

// Compatible returns true if t1 and t2 have compatible base types after unwrapping
// one level of channel or series wrapper. This is used for binary operations where
// series + scalar broadcasting is allowed. For assignment compatibility (where
// structural matching is required), use AssignmentCompatible instead.
func Compatible(t1, t2 types.Type) bool {
	if t1.Kind == types.KindInvalid || t2.Kind == types.KindInvalid {
		return false
	}

	// Type variables should use the constraint system, not this function
	if t1.Kind == types.KindVariable || t2.Kind == types.KindVariable {
		return false
	}

	// If both types are wrapped (channel or series), they must use the same wrapper
	if (t1.Kind == types.KindChan || t1.Kind == types.KindSeries) &&
		(t2.Kind == types.KindChan || t2.Kind == types.KindSeries) {
		if t1.Kind != t2.Kind {
			return false
		}
	}

	t1 = t1.Unwrap()
	t2 = t2.Unwrap()
	// Check base type kind only, not units (units handled by units.ValidateBinaryOp)
	return t1.Kind == t2.Kind
}

// AssignmentCompatible returns true if exprType can be assigned to varType.
// Unlike Compatible, this requires structural matching - a series cannot be
// assigned to a scalar variable, even if their element types match.
func AssignmentCompatible(varType, exprType types.Type) bool {
	if varType.Kind == types.KindInvalid || exprType.Kind == types.KindInvalid {
		return false
	}
	if !types.StructuralMatch(varType, exprType) {
		return false
	}
	varType = varType.Unwrap()
	exprType = exprType.Unwrap()
	if exprType.Kind == types.KindVariable {
		return untypedFits(varType, exprType)
	}
	if varType.Kind == types.KindVariable {
		return true
	}
	return varType.Kind == exprType.Kind
}

// untypedFits reports whether an untyped value of type variable t, such as a literal or
// a constant, fits a target of type target. A float one does not fit an integer, or an
// untyped integer.
func untypedFits(target, t types.Type) bool {
	integer := target.IsInteger() || constrainedTo(target, types.KindIntegerConstant)
	return !integer || !constrainedTo(t, types.KindFloatConstant)
}

// LiteralAssignmentCompatible returns true if a literal of literalType can be assigned
// to variableType with implicit numeric widening. An element type variable, as in a
// series literal, is bound to the element type of variableType in cs.
func LiteralAssignmentCompatible(
	cs *constraints.System,
	variableType, literalType types.Type,
	source antlr.ParserRuleContext,
) bool {
	if variableType.Kind == types.KindInvalid || literalType.Kind == types.KindInvalid {
		return false
	}
	if !types.StructuralMatch(variableType, literalType) {
		return false
	}
	series := literalType.Kind == types.KindSeries
	variableType = cs.ApplySubstitutions(variableType).Unwrap()
	literalType = literalType.Unwrap()
	if literalType.Kind == types.KindVariable {
		return untypedFits(variableType, literalType) && cs.AddEquality(
			variableType,
			literalType,
			source,
			"literal element type",
		) == nil
	}
	if variableType.String() == literalType.String() {
		return true
	}
	// A typed series element, such as a variable read, is stored without conversion,
	// so it takes the scalar rule for a typed value: the same kind, units aside.
	if series {
		return Compatible(variableType, literalType)
	}
	if variableType.IsInteger() && literalType.IsSignedInteger() {
		return true
	}
	return variableType.IsFloat() && literalType.IsNumeric()
}

// Bool reports whether t, or the element of t, is bool. An unconstrained type variable,
// such as the element of an empty series literal, is bound to bool in cs and passes.
func Bool(cs *constraints.System, t types.Type, source antlr.ParserRuleContext) bool {
	if t.IsBool() {
		return true
	}
	elem := t.Unwrap()
	if elem.Kind != types.KindVariable || elem.Constraint != nil {
		return false
	}
	return cs.AddEquality(elem, types.Bool(), source, "bool operand") == nil
}

// Numeric reports whether t, or the element of t, is numeric. An unconstrained type
// variable, such as the element of an empty series literal, is bound to a numeric type
// in cs and passes.
func Numeric(
	cs *constraints.System,
	t types.Type,
	source antlr.ParserRuleContext,
) bool {
	if t.IsNumeric() {
		return true
	}
	elem := t.Unwrap()
	if elem.Kind != types.KindVariable || elem.Constraint != nil {
		return false
	}
	return cs.AddCompatible(
		elem,
		cs.OpenNumeric(elem),
		source,
		"numeric operand",
	) == nil
}
