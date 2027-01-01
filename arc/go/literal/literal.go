// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package literal parses Arc literals into typed Go values. It converts numbers between
// units and checks that each value fits its target type.
package literal

import (
	"math"
	"reflect"
	"strconv"
	"strings"

	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/telem"
	xtypes "github.com/synnaxlabs/x/types"
)

// ParsedValue represents a parsed literal value with its type.
type ParsedValue struct {
	// Value is the parsed Go value (e.g., int64, float64, string)
	Value any
	// Type is the Arc type of the value
	Type types.Type
	// Truncated is set when the unit conversion dropped a part of an integer, or
	// rounded the period of a rate to 0.
	Truncated bool
}

// Parse parses a literal AST node and returns its value and type. It supports numeric
// literals (integer, float, with optional unit suffix) and validates type
// compatibility. The targetType parameter specifies the expected type for conversion.
// Float-to-int conversions that lose precision will fail (matching Go semantics for
// constant conversions). A unit literal converts to the unit of targetType, and keeps
// its number as written when targetType has no unit.
func Parse(
	literal parser.ILiteralContext,
	targetType types.Type,
) (ParsedValue, error) {
	if num := literal.NumericLiteral(); num != nil {
		return ParseNumericSigned(num, num.MINUS() != nil, targetType)
	}
	if str := parser.StringTerminal(literal); str != nil {
		return ParseString(str.GetText(), targetType)
	}
	if literal.SeriesLiteral() != nil {
		return ParsedValue{}, codes.InvalidLiteral.Errorf(
			"series literals not supported for default values",
		)
	}
	if boolLit := literal.BooleanLiteral(); boolLit != nil {
		if targetType.IsValid() && targetType.Kind != types.KindBool {
			return ParsedValue{}, codes.TypeMismatch.Errorf(
				"cannot assign bool to %s",
				targetType,
			)
		}
		return ParsedValue{Value: boolLit.TRUE() != nil, Type: types.Bool()}, nil
	}
	return ParsedValue{}, codes.InvalidLiteral.Errorf("unknown literal type")
}

// ErrTruncated marks a float literal that an integer type would truncate.
var ErrTruncated = errors.New("non-integer float in an integer type")

// ParseString parses any of the eight string literal forms ("..." / `...`
// crossed with optional r/f/rf/fr prefix) and returns the cooked Go string. A format
// string collapses {{ and }} to literal braces. One with a placeholder is not a
// constant and returns a codes.NotConstant error.
func ParseString(text string, targetType types.Type) (ParsedValue, error) {
	if targetType.IsValid() && targetType.Kind != types.KindString {
		return ParsedValue{}, codes.TypeMismatch.Errorf(
			"cannot assign string to %s",
			targetType,
		)
	}
	body, flags, ok := StripQuotes(text)
	if !ok {
		return ParsedValue{}, codes.InvalidStringLiteral.Errorf(
			"invalid string literal: %s",
			text,
		)
	}
	value := body
	if !flags.Raw {
		var err error
		value, err = UnescapeString(body, flags.Multi)
		if err != nil {
			return ParsedValue{}, codes.InvalidStringLiteral.Mark(
				errors.Wrapf(err, "invalid string literal: %s", text),
			)
		}
	}
	if flags.Format {
		segments, err := FmtStrSplit(body, flags)
		if err != nil {
			return ParsedValue{}, codes.InvalidStringLiteral.Mark(
				errors.Wrapf(err, "invalid format string %s", text),
			)
		}
		if FmtStrHasPlaceholder(segments) {
			return ParsedValue{}, codes.NotConstant.Errorf(
				"format string %s is not a compile-time constant",
				text,
			)
		}
		var sb strings.Builder
		for _, seg := range segments {
			sb.WriteString(seg.Text)
		}
		value = sb.String()
	}
	return ParsedValue{Value: value, Type: types.String()}, nil
}

// IsConstant reports whether expr is a lone literal with a value known at compile
// time. A format string that has a placeholder, or that does not split, is not.
func IsConstant(expr parser.IExpressionContext) bool {
	if !parser.IsLiteral(expr) {
		return false
	}
	str := parser.StringTerminal(parser.GetLiteral(expr))
	if str == nil {
		return true
	}
	body, flags, ok := StripQuotes(str.GetText())
	if !ok || !flags.Format {
		return true
	}
	segments, err := FmtStrSplit(body, flags)
	return err == nil && !FmtStrHasPlaceholder(segments)
}

// ParseNumericSigned parses the magnitude of a numeric literal (integer or float, with
// an optional unit suffix), and applies negate before the range check and unit scaling,
// so type minimums like -128 for i8 fit and negated units keep their sign. It rejects a
// value outside the range of targetType, a lossy conversion, and a series, channel,
// string, or bool target.
func ParseNumericSigned(
	numLit parser.INumericLiteralContext,
	negate bool,
	targetType types.Type,
) (ParsedValue, error) {
	if !takesNumber(targetType) {
		source := "integer"
		if numLit.FLOAT_LITERAL() != nil {
			source = "float"
		}
		return ParsedValue{}, codes.TypeMismatch.Errorf(
			"cannot assign %s to %s",
			source,
			targetType,
		)
	}
	if intLit := numLit.INTEGER_LITERAL(); intLit != nil {
		return parseIntegerMagnitude(numLit, intLit.GetText(), negate, targetType)
	}
	if floatLit := numLit.FLOAT_LITERAL(); floatLit != nil {
		return parseFloatMagnitude(numLit, floatLit.GetText(), negate, targetType)
	}
	return ParsedValue{}, codes.InvalidLiteral.Errorf("unknown numeric literal")
}

// takesNumber reports whether a numeric literal can be a value of t.
func takesNumber(t types.Type) bool {
	return t.Kind != types.KindSeries && t.Kind != types.KindChan &&
		t.Kind != types.KindString && t.Kind != types.KindBool
}

func parseIntegerMagnitude(
	numLit parser.INumericLiteralContext,
	text string,
	negate bool,
	targetType types.Type,
) (ParsedValue, error) {
	magnitude, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return ParsedValue{}, codes.InvalidLiteral.Mark(
			errors.Wrapf(err, "invalid integer literal: %s", text),
		)
	}
	if magnitude <= math.MaxInt64 {
		intValue := int64(magnitude)
		if negate {
			intValue = -intValue
		}
		return parseIntegerValue(numLit, intValue, targetType)
	}
	switch {
	case negate && magnitude == -math.MinInt64:
		return parseIntegerValue(numLit, math.MinInt64, targetType)
	case !negate && targetType.Kind == types.KindU64 &&
		numLit.IDENTIFIER() == nil:
		return ParsedValue{Value: magnitude, Type: types.U64()}, nil
	case targetType.IsFloat():
		floatValue, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return ParsedValue{}, codes.InvalidLiteral.Mark(
				errors.Wrapf(err, "invalid integer literal: %s", text),
			)
		}
		if negate {
			floatValue = -floatValue
		}
		if unitID := numLit.IDENTIFIER(); unitID != nil {
			return parseNumericWithUnit(
				floatValue,
				true,
				unitID.GetText(),
				targetType,
			)
		}
		return parseFloatLiteral(floatValue, targetType)
	default:
		rangeType := types.I64()
		if targetType.IsValid() {
			rangeType = targetType
		}
		if negate {
			text = "-" + text
		}
		return ParsedValue{}, codes.ConstantOverflow.Errorf(
			"integer literal %s out of range for %s",
			text,
			rangeType,
		)
	}
}

func parseIntegerValue(
	numLit parser.INumericLiteralContext,
	intValue int64,
	targetType types.Type,
) (ParsedValue, error) {
	unitID := numLit.IDENTIFIER()
	if unitID == nil {
		return parseIntegerLiteral(intValue, targetType)
	}
	if from, ok := units.Resolve(unitID.GetText()); ok {
		if parsed, ok, err := convertInteger(intValue, from, targetType); ok {
			return parsed, err
		}
	}
	return parseNumericWithUnit(float64(intValue), true, unitID.GetText(), targetType)
}

// convertInteger converts an integer in the unit from to the integer targetType with
// integer math, so a value above 2^53 keeps each digit and a larger unit truncates. It
// returns false when the conversion needs floating point: a target that is not an
// integer, a factor that is not whole and not one over a whole, a rate to a period, or
// a product that overflows int64.
func convertInteger(
	value int64,
	from *types.Unit,
	targetType types.Type,
) (ParsedValue, bool, error) {
	targetType = types.Concrete(targetType)
	if !targetType.IsValid() {
		targetType.Kind = types.KindI64
	}
	if !targetType.IsInteger() {
		return ParsedValue{}, false, nil
	}
	to := targetType.Unit
	if to == nil {
		to = from
	}
	if types.UnitsReciprocal(from, to) {
		return ParsedValue{}, false, nil
	}
	factor, err := units.ScaleFactor(from, to)
	if err != nil {
		return ParsedValue{}, true, err
	}
	var (
		scaled    int64
		truncated bool
	)
	if divisor, ok := wholeFactor(types.UnitFactor(to, from)); factor < 1 && ok {
		scaled, truncated = value/divisor, value%divisor != 0
	} else if scale, ok := wholeFactor(factor); ok {
		if scaled = value * scale; scaled/scale != value {
			return ParsedValue{}, false, nil
		}
	} else {
		return ParsedValue{}, false, nil
	}
	resultType := types.Type{Kind: targetType.Kind, Unit: to}
	parsed, err := parseIntegerLiteral(scaled, resultType)
	if err != nil {
		return ParsedValue{}, true, err
	}
	parsed.Type = resultType
	parsed.Truncated = truncated
	return parsed, true, nil
}

// wholeFactor returns factor as an int64 when it is a whole number in [1, 2^63).
func wholeFactor(factor float64) (int64, bool) {
	if factor != math.Trunc(factor) || factor < 1 || factor >= math.MaxInt64 {
		return 0, false
	}
	return int64(factor), true
}

func parseFloatMagnitude(
	numLit parser.INumericLiteralContext,
	text string,
	negate bool,
	targetType types.Type,
) (ParsedValue, error) {
	floatValue, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return ParsedValue{}, codes.InvalidLiteral.Mark(
			errors.Wrapf(err, "invalid float literal: %s", text),
		)
	}
	if negate {
		floatValue = -floatValue
	}
	if unitID := numLit.IDENTIFIER(); unitID != nil {
		return parseNumericWithUnit(floatValue, false, unitID.GetText(), targetType)
	}
	return parseFloatLiteral(floatValue, targetType)
}

// parseNumericWithUnit handles numeric literals with unit suffixes (e.g., "300ms",
// "5km"). It looks up the unit, applies scale conversion, and returns the appropriate
// value.
func parseNumericWithUnit(
	numericValue float64,
	isIntLiteral bool,
	unitName string,
	targetType types.Type,
) (ParsedValue, error) {
	unit, ok := units.Resolve(unitName)
	if !ok {
		return ParsedValue{}, codes.UnknownUnit.Errorf("unknown unit: %s", unitName)
	}

	targetType = types.Concrete(targetType)
	if !targetType.IsValid() {
		targetType.Kind = types.KindF64
		if isIntLiteral {
			targetType.Kind = types.KindI64
		}
	}
	// A target with no unit takes the number as written.
	if targetType.Unit == nil {
		return convertToTargetKind(numericValue, targetType, unit)
	}
	return convertFloat(numericValue, unit, targetType)
}

// Convert returns value, a number in the unit from, as a value of targetType in its
// unit. An integer truncates toward zero, but the period of a rate rounds. An integer
// value converts with integer math when it can, so a value above 2^53 keeps each digit.
func Convert(
	value any,
	from *types.Unit,
	targetType types.Type,
) (ParsedValue, error) {
	if intValue, ok := asInt64(value); ok {
		if parsed, ok, err := convertInteger(intValue, from, targetType); ok {
			return parsed, err
		}
	}
	return convertFloat(telem.CastNumeric[float64](value), from, targetType)
}

// Coerce returns value, the configured value of a param of type t, as the Go value that
// a literal of t parses to. A number is in the unit of t, and a channel takes its key.
// Coerce returns an error when t cannot hold value exactly. As in the C++ runtime, a
// bool takes a number, and a 64-bit integer takes its digits, which is how JSON holds
// one. A float that is not finite becomes its text, as in types.EncodeFloat. A value of
// a type with no such literal, such as a series, stays as it is.
func Coerce(value any, t types.Type) (any, error) {
	if t.Kind == types.KindChan {
		t = types.U32()
	}
	var (
		parsed ParsedValue
		err    error
		ok     bool
		v      = reflect.Indirect(reflect.ValueOf(value))
	)
	switch {
	case t.IsInteger():
		parsed, ok, err = coerceInteger(v, t)
	case t.IsFloat():
		parsed, ok, err = coerceFloat(v, t)
	case t.Kind == types.KindBool:
		parsed.Value, ok = coerceBool(v)
	case t.Kind == types.KindString:
		parsed.Value, ok = v.String(), v.Kind() == reflect.String
	default:
		return value, nil
	}
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, codes.TypeMismatch.Errorf("cannot use %#v as %s", value, t)
	}
	return parsed.Value, nil
}

// coerceInteger is Coerce for an integer type. It returns false when v is no number.
func coerceInteger(v reflect.Value, t types.Type) (ParsedValue, bool, error) {
	if v.Kind() == reflect.String && t.Is64Bit() {
		if i, err := strconv.ParseInt(v.String(), 10, 64); err == nil {
			v = reflect.ValueOf(i)
		} else if u, err := strconv.ParseUint(v.String(), 10, 64); err == nil {
			v = reflect.ValueOf(u)
		}
	}
	switch {
	case v.CanInt():
		parsed, err := parseIntegerLiteral(v.Int(), t)
		return parsed, true, err
	case v.CanUint():
		u := v.Uint()
		if u <= math.MaxInt64 {
			parsed, err := parseIntegerLiteral(int64(u), t)
			return parsed, true, err
		}
		if t.Kind == types.KindU64 {
			return ParsedValue{Value: u, Type: t}, true, nil
		}
		return ParsedValue{}, true, codes.ConstantOverflow.Errorf(
			"value %d out of range for %s", u, t,
		)
	case v.CanFloat():
		f := v.Float()
		if f == math.Trunc(f) && f >= math.MinInt64 && f < math.MaxInt64 {
			parsed, err := parseIntegerLiteral(int64(f), t)
			return parsed, true, err
		}
		parsed, err := parseFloatLiteral(f, t)
		return parsed, true, err
	default:
		return ParsedValue{}, false, nil
	}
}

// coerceFloat is Coerce for a float type. It returns false when v is no number.
func coerceFloat(v reflect.Value, t types.Type) (ParsedValue, bool, error) {
	var f float64
	switch {
	case v.CanInt():
		f = float64(v.Int())
	case v.CanUint():
		f = float64(v.Uint())
	case v.CanFloat():
		f = v.Float()
	case v.Kind() == reflect.String:
		decoded := reflect.ValueOf(types.DecodeValue(v.String(), types.F64()))
		if !decoded.CanFloat() {
			return ParsedValue{}, false, nil
		}
		f = decoded.Float()
	default:
		return ParsedValue{}, false, nil
	}
	if !xmath.Finite(f) {
		return ParsedValue{Value: types.EncodeFloat(f), Type: t}, true, nil
	}
	parsed, err := parseFloatLiteral(f, t)
	return parsed, true, err
}

// coerceBool is Coerce for a bool. It returns false when v is no bool and no number.
func coerceBool(v reflect.Value) (value, ok bool) {
	switch {
	case v.Kind() == reflect.Bool:
		return v.Bool(), true
	case v.CanInt(), v.CanUint(), v.CanFloat():
		return !v.IsZero(), true
	default:
		return false, false
	}
}

// asInt64 returns value as an int64 when it is an integer that fits.
func asInt64(value any) (int64, bool) {
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if u := v.Uint(); u <= math.MaxInt64 {
			return int64(u), true
		}
	default:
	}
	return 0, false
}

// convertFloat is Convert for a float64 value.
func convertFloat(
	value float64,
	from *types.Unit,
	targetType types.Type,
) (ParsedValue, error) {
	if types.UnitsReciprocal(from, targetType.Unit) {
		nonZero := value != 0
		if nonZero {
			value = types.PeriodFactor(from, targetType.Unit) / value
		}
		if targetType.IsInteger() {
			value = math.RoundToEven(value)
		}
		parsed, err := convertToTargetKind(value, targetType, targetType.Unit)
		parsed.Truncated = nonZero && value == 0
		return parsed, err
	}
	factor, err := units.ScaleFactor(from, targetType.Unit)
	if err != nil {
		return ParsedValue{}, err
	}
	value *= factor
	truncated := targetType.IsInteger() && factor != math.Trunc(factor) &&
		!nearInteger(value)
	if truncated {
		value = math.Trunc(value)
	}
	parsed, err := convertToTargetKind(value, targetType, targetType.Unit)
	parsed.Truncated = truncated
	return parsed, err
}

// productTolerance is the relative error that one product with a unit factor can
// leave on a whole value.
const productTolerance = 4 * 0x1p-52

// nearInteger reports whether value is a whole number up to the error of one product.
func nearInteger(value float64) bool {
	return math.Abs(value-math.Round(value)) <= productTolerance*math.Abs(value)
}

// parseIntegerLiteral converts an integer value to the target type.
// It takes int64 directly to preserve full precision for large integer literals.
func parseIntegerLiteral(intValue int64, targetType types.Type) (ParsedValue, error) {
	if !targetType.IsValid() {
		return ParsedValue{Value: intValue, Type: types.I64()}, nil
	}

	switch targetType.Kind {
	case types.KindI8:
		return narrowInteger[int8](intValue, types.I8(), math.MinInt8, math.MaxInt8)
	case types.KindI16:
		return narrowInteger[int16](intValue, types.I16(), math.MinInt16, math.MaxInt16)
	case types.KindI32:
		return narrowInteger[int32](intValue, types.I32(), math.MinInt32, math.MaxInt32)
	case types.KindI64:
		if isTime(targetType.Unit) {
			return ParsedValue{Value: telem.TimeSpan(intValue), Type: types.I64()}, nil
		}
		return ParsedValue{Value: intValue, Type: types.I64()}, nil
	case types.KindU8:
		return narrowInteger[uint8](intValue, types.U8(), 0, math.MaxUint8)
	case types.KindU16:
		return narrowInteger[uint16](intValue, types.U16(), 0, math.MaxUint16)
	case types.KindU32:
		return narrowInteger[uint32](intValue, types.U32(), 0, math.MaxUint32)
	case types.KindU64:
		if intValue < 0 {
			return ParsedValue{}, codes.ConstantOverflow.Errorf(
				"value %d out of range for u64 (must be non-negative)",
				intValue,
			)
		}
		return ParsedValue{Value: uint64(intValue), Type: types.U64()}, nil
	case types.KindF32:
		return ParsedValue{Value: float32(intValue), Type: types.F32()}, nil
	case types.KindF64:
		return ParsedValue{Value: float64(intValue), Type: types.F64()}, nil
	case types.KindInvalid, types.KindString, types.KindChan, types.KindSeries,
		types.KindVariable, types.KindNumericConstant, types.KindIntegerConstant,
		types.KindFloatConstant, types.KindExactIntegerFloatConstant,
		types.KindFunction, types.KindSequence, types.KindStage, types.KindVarRef,
		types.KindBool, types.KindStruct:
	default:
		panic("unknown type kind " + targetType.Kind.String())
	}
	return ParsedValue{Value: intValue, Type: types.I64()}, nil
}

// narrowInteger converts value to N, the Go type of t, which holds the integers from
// lower to upper. It returns an error for a value outside of them.
func narrowInteger[N xtypes.Integer](
	value int64,
	t types.Type,
	lower, upper int64,
) (ParsedValue, error) {
	n, err := xmath.Narrow[N](value)
	if err != nil {
		return ParsedValue{}, codes.ConstantOverflow.Errorf(
			"value %d out of range for %s (must be in [%d, %d])",
			value,
			t,
			lower,
			upper,
		)
	}
	return ParsedValue{Value: n, Type: t}, nil
}

// parseFloatLiteral converts a float value to the target type.
func parseFloatLiteral(value float64, targetType types.Type) (ParsedValue, error) {
	if !targetType.IsValid() {
		return ParsedValue{Value: value, Type: types.F64()}, nil
	}

	switch targetType.Kind {
	case types.KindF32:
		if math.Abs(value) > math.MaxFloat32 {
			return ParsedValue{}, codes.ConstantOverflow.Errorf(
				"value %f out of range for f32",
				value,
			)
		}
		return ParsedValue{Value: float32(value), Type: types.F32()}, nil
	case types.KindF64:
		return ParsedValue{Value: value, Type: types.F64()}, nil
	case types.KindI8, types.KindI16, types.KindI32, types.KindI64,
		types.KindU8, types.KindU16, types.KindU32, types.KindU64:
		intType := types.Type{Kind: targetType.Kind}
		if value != math.Trunc(value) {
			return ParsedValue{}, codes.InvalidLiteral.Mark(errors.Mark(errors.Newf(
				"cannot convert non-integer float %f to %s",
				value,
				intType,
			), ErrTruncated))
		}
		parsed, ok := toIntegerKind(value, intType)
		if !ok {
			return ParsedValue{}, codes.ConstantOverflow.Errorf(
				"value %f out of range for %s",
				value,
				intType,
			)
		}
		return parsed, nil
	case types.KindInvalid, types.KindString, types.KindChan, types.KindSeries,
		types.KindVariable, types.KindNumericConstant, types.KindIntegerConstant,
		types.KindFloatConstant, types.KindExactIntegerFloatConstant,
		types.KindFunction, types.KindSequence, types.KindStage, types.KindVarRef,
		types.KindBool, types.KindStruct:
	default:
		panic("unknown type kind " + targetType.Kind.String())
	}
	return ParsedValue{Value: value, Type: types.F64()}, nil
}

// convertToTargetKind converts a float64 value to the target type's kind. Uses Go-like
// constant conversion semantics: errors on fractional parts for integer types.
func convertToTargetKind(
	value float64,
	targetType types.Type,
	sourceUnit *types.Unit,
) (ParsedValue, error) {
	resultType := types.Type{Kind: targetType.Kind, Unit: sourceUnit}

	// For integer target types, check for fractional part (Go-like constant semantics)
	// Use a small epsilon for floating-point comparison to handle precision issues
	switch targetType.Kind {
	case types.KindI8, types.KindI16, types.KindI32, types.KindI64,
		types.KindU8, types.KindU16, types.KindU32, types.KindU64:
		if !IsExactInteger(value) {
			return ParsedValue{}, codes.InvalidLiteral.Errorf(
				"cannot convert %g to %s: value has fractional part",
				value, targetType.Kind,
			)
		}
		// Round to nearest integer to clean up floating-point precision issues
		value = math.Round(value)
		parsed, ok := toIntegerKind(value, resultType)
		if !ok {
			return ParsedValue{}, codes.ConstantOverflow.Errorf(
				"value %g out of range for %s",
				value,
				types.Type{Kind: targetType.Kind},
			)
		}
		return parsed, nil
	case types.KindF32:
		if math.Abs(value) > math.MaxFloat32 && !math.IsInf(value, 0) {
			return ParsedValue{}, codes.ConstantOverflow.Errorf(
				"value %g out of range for f32",
				value,
			)
		}
		return ParsedValue{Value: float32(value), Type: resultType}, nil
	case types.KindF64:
		return ParsedValue{Value: value, Type: resultType}, nil
	case types.KindInvalid, types.KindString, types.KindChan, types.KindSeries,
		types.KindVariable, types.KindNumericConstant, types.KindIntegerConstant,
		types.KindFloatConstant, types.KindExactIntegerFloatConstant,
		types.KindFunction, types.KindSequence, types.KindStage, types.KindVarRef,
		types.KindBool, types.KindStruct:
	default:
		panic("unknown type kind " + targetType.Kind.String())
	}
	resultType.Kind = types.KindF64
	return ParsedValue{Value: value, Type: resultType}, nil
}

func isTime(unit *types.Unit) bool {
	return unit != nil && unit.Dimensions.Equal(types.TimeSpan().Unit.Dimensions)
}

// toIntegerKind converts value to a Go value of the integer kind of t, or a
// telem.TimeSpan for an i64 in a unit of time. It returns false if value is out of
// the range of t. It panics if t is not an integer kind.
func toIntegerKind(value float64, t types.Type) (ParsedValue, bool) {
	switch t.Kind {
	case types.KindI8:
		return toInteger[int8](value, math.MinInt8, math.MaxInt8, t)
	case types.KindI16:
		return toInteger[int16](value, math.MinInt16, math.MaxInt16, t)
	case types.KindI32:
		return toInteger[int32](value, math.MinInt32, math.MaxInt32, t)
	case types.KindI64:
		if isTime(t.Unit) {
			return toInteger[telem.TimeSpan](value, math.MinInt64, math.MaxInt64, t)
		}
		return toInteger[int64](value, math.MinInt64, math.MaxInt64, t)
	case types.KindU8:
		return toInteger[uint8](value, 0, math.MaxUint8, t)
	case types.KindU16:
		return toInteger[uint16](value, 0, math.MaxUint16, t)
	case types.KindU32:
		return toInteger[uint32](value, 0, math.MaxUint32, t)
	case types.KindU64:
		return toInteger[uint64](value, 0, math.MaxUint64, t)
	case types.KindInvalid, types.KindF32, types.KindF64, types.KindString,
		types.KindChan, types.KindSeries, types.KindVariable, types.KindNumericConstant,
		types.KindIntegerConstant, types.KindFloatConstant,
		types.KindExactIntegerFloatConstant, types.KindFunction, types.KindSequence,
		types.KindStage, types.KindVarRef, types.KindBool, types.KindStruct:
		fallthrough
	default:
		panic(t.String() + " is not an integer type")
	}
}

// toInteger converts value to T if value is in [lo, hi]. It checks the bounds as
// floats, since Go leaves the conversion of an out-of-range float to each platform.
func toInteger[T xtypes.Integer](
	value float64,
	lo, hi T,
	t types.Type,
) (ParsedValue, bool) {
	// float64(hi) + 1 is the first value above hi for every T: float64 rounds it to
	// 2^63 for int64 and 2^64 for uint64.
	if value >= float64(lo) && value < float64(hi)+1 {
		return ParsedValue{Value: T(value), Type: t}, true
	}
	return ParsedValue{}, false
}

// IsExactInteger checks if a float64 value is very close to an integer.
// Uses a relative epsilon to handle floating-point precision issues at any scale.
func IsExactInteger(value float64) bool {
	rounded := math.Round(value)
	if rounded == 0 {
		return math.Abs(value) < 1e-9
	}
	// Use relative tolerance: difference should be tiny compared to the magnitude
	return math.Abs(value-rounded)/math.Abs(rounded) < 1e-9
}

// ParseConst parses a bare or negated literal against targetType, applying the sign
// before the range check so type minimums like -128 for i8 fit. Errors on anything
// else.
func ParseConst(
	expr parser.IExpressionContext,
	targetType types.Type,
) (ParsedValue, error) {
	if expr == nil {
		return ParsedValue{}, codes.NotConstant.Errorf("not a constant: expression")
	}
	if primary := parser.GetPrimaryExpression(expr); primary != nil {
		if lit := primary.Literal(); lit != nil {
			return Parse(lit, targetType)
		}
	}
	if parser.IsNegatedLiteral(expr) {
		if lit := parser.GetLiteral(expr); lit != nil {
			if numLit := lit.NumericLiteral(); numLit != nil {
				_, negated := parser.SoleOperand(expr)
				return ParseNumericSigned(numLit, negated, targetType)
			}
		}
	}
	return ParsedValue{}, codes.NotConstant.Errorf(
		"expression is not a compile-time constant",
	)
}
