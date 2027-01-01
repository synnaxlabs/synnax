// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package types implements the Arc type system, providing type representations,
// type checking utilities, and conversions between Arc types and telemetry types.
//
// # Type Categories
//
// Primitive Types:
//   - Integer types: u8, u16, u32, u64, i8, i16, i32, i64
//   - Floating-point types: f32, f64
//   - String type: str
//
// Compound Types:
//   - chan T: Channel type wrapping value type T
//   - series T: Series type wrapping value type T
//
// Unit Types:
//   - Any numeric type can have unit metadata attached (e.g., f64 psi, i64 ns)
//   - Units include dimensions (length, mass, time, etc.) and scale factors
//   - Dimensional analysis is performed at compile time
//
// Generic Types:
//   - Type variables with optional constraints (numeric, integer, float)
//
// Function Types:
//   - Functions with named inputs and outputs
//
// # Usage
//
// Creating types:
//
//	i32Type := types.I32()
//	chanType := types.Chan(types.F64())
//	seriesType := types.Series(types.I32())
//
// Creating unit types:
//
//	pressureType := types.Type{Kind: types.KindF64, Unit: &types.Unit{
//		Dimensions: types.DimPressure,
//		Scale:      0.45359237 * 9.80665 / (0.0254 * 0.0254),
//		Name:       "psi",
//	}}
//
// Type checking:
//
//	if t.IsNumeric() { ... }
//	if t.IsInteger() { ... }
//	if types.Equal(t1, t2) { ... }
//
// Unwrapping compound types:
//
//	chanType := types.Chan(types.I32())
//	innerType := chanType.Unwrap() // returns I32()
//
// Converting to/from telemetry types:
//
//	arcType := types.FromTelem(telem.Float64T)
//	telemType, ok := types.F64().ToTelem()
package types

import (
	"github.com/synnaxlabs/x/telem"
)

// U8 returns an 8-bit unsigned integer type.
func U8() Type { return Type{Kind: KindU8} }

// U16 returns a 16-bit unsigned integer type.
func U16() Type { return Type{Kind: KindU16} }

// U32 returns a 32-bit unsigned integer type.
func U32() Type { return Type{Kind: KindU32} }

// U64 returns a 64-bit unsigned integer type.
func U64() Type { return Type{Kind: KindU64} }

// I8 returns an 8-bit signed integer type.
func I8() Type { return Type{Kind: KindI8} }

// I16 returns a 16-bit signed integer type.
func I16() Type { return Type{Kind: KindI16} }

// I32 returns a 32-bit signed integer type.
func I32() Type { return Type{Kind: KindI32} }

// I64 returns a 64-bit signed integer type.
func I64() Type { return Type{Kind: KindI64} }

// F32 returns a 32-bit floating-point type.
func F32() Type { return Type{Kind: KindF32} }

// F64 returns a 64-bit floating-point type.
func F64() Type { return Type{Kind: KindF64} }

// String returns a UTF-8 string type.
func String() Type { return Type{Kind: KindString} }

// Bool returns a boolean type.
func Bool() Type { return Type{Kind: KindBool} }

// TimeStamp returns an i64 type with nanosecond time units.
func TimeStamp() Type {
	return Type{Kind: KindI64, Unit: &Unit{Dimensions: DimTime, Scale: 1, Name: "ns"}}
}

// TimeSpan returns an i64 type with nanosecond time units.
func TimeSpan() Type {
	return Type{
		Kind: KindI64,
		Unit: &Unit{
			Dimensions: DimTime,
			Scale:      1,
			Name:       "ns",
		},
	}
}

// Series returns a series/array type wrapping the given value type.
func Series(valueType Type) Type { return Type{Kind: KindSeries, Elem: &valueType} }

// VarRef returns a variable-reference type. Name holds the key of the
// variable's node; the variable's values have valueType.
func VarRef(valueType Type, nodeKey string) Type {
	return Type{Kind: KindVarRef, Elem: &valueType, Name: nodeKey}
}

// Variable returns a generic type parameter with optional constraint.
func Variable(name string, constraint *Type) Type {
	return Type{Kind: KindVariable, Name: name, Constraint: constraint}
}

// WithUnitOf returns the numeric type t in the unit of the type that variable resolves
// to. An output of this type keeps the unit of an input, but not its number type.
func WithUnitOf(t, variable Type) Type {
	variable.Elem = &t
	return variable
}

// HasUnitOf reports whether t is a type that WithUnitOf returned.
func HasUnitOf(t Type) bool { return t.Kind == KindVariable && t.Elem != nil }

// NumericConstraint returns a constraint accepting any numeric type.
func NumericConstraint() Type { return Type{Kind: KindNumericConstant} }

// NumericToF64Constraint returns a constraint accepting any numeric type whose values
// convert to f64. It excludes i64 ns, because f64 cannot hold a timestamp exactly.
func NumericToF64Constraint() Type {
	return Type{Kind: KindNumericConstant, Elem: new(F64())}
}

// IntegerConstraint returns a constraint for integer literals, which can resolve to any
// numeric type.
func IntegerConstraint() Type { return Type{Kind: KindIntegerConstant} }

// FloatConstraint returns a constraint accepting any floating-point type.
func FloatConstraint() Type { return Type{Kind: KindFloatConstant} }

// ExactIntegerFloatConstraint returns a constraint for float literals that represent
// exact integers (like 5.0, 0.0).
func ExactIntegerFloatConstraint() Type { return Type{Kind: KindExactIntegerFloatConstant} }

// Sequence returns a sequence (state machine) type.
func Sequence() Type { return Type{Kind: KindSequence} }

// Stage returns a stage (within a sequence) type.
func Stage() Type { return Type{Kind: KindStage} }

// Struct returns the type of the struct name with the given fields.
func Struct(name string, fields Params) Type {
	return Type{Kind: KindStruct, Name: name, Inputs: fields}
}

// Function creates a function type with the given inputs and outputs.
func Function(props FunctionProperties) Type {
	return Type{Kind: KindFunction, FunctionProperties: props}
}

// Concrete returns t with the type of an untyped literal resolved to i64 or f64.
func Concrete(t Type) Type {
	if t.Kind != KindVariable {
		return t
	}
	if t.Elem != nil {
		return WithUnit(*t.Elem, t.Unit)
	}
	kind := KindF64
	if c := t.Constraint; c != nil && c.Kind == KindIntegerConstant {
		kind = KindI64
	}
	return Type{Kind: kind, Unit: t.Unit}
}

// StructuralMatch returns true if both types have the same wrapper structure.
func StructuralMatch(t1, t2 Type) bool {
	return (t1.Kind == KindSeries) == (t2.Kind == KindSeries) &&
		(t1.Kind == KindChan) == (t2.Kind == KindChan)
}

// Equal compares two types for strict structural equality, including units.
func Equal(t, v Type) bool {
	if t.Kind != v.Kind {
		return false
	}
	if t.Kind == KindChan || t.Kind == KindSeries || t.Kind == KindVarRef {
		if t.Elem == nil && v.Elem == nil {
			return true
		}
		if t.Elem == nil || v.Elem == nil {
			return false
		}
		return Equal(*t.Elem, *v.Elem)
	}
	if t.Kind == KindVariable {
		if t.Name != v.Name || (t.Elem == nil) != (v.Elem == nil) {
			return false
		}
		if t.Elem != nil && !Equal(*t.Elem, *v.Elem) {
			return false
		}
		if t.Constraint == nil && v.Constraint == nil {
			return true
		}
		if t.Constraint == nil || v.Constraint == nil {
			return false
		}
		return Equal(*t.Constraint, *v.Constraint)
	}
	if t.Kind == KindStruct {
		return t.Name == v.Name
	}
	if t.Kind == KindFunction {
		if !paramsEqual(t.Inputs, v.Inputs) {
			return false
		}
		return paramsEqual(t.Outputs, v.Outputs)
	}
	if t.Unit == nil && v.Unit == nil {
		return true
	}
	if t.Unit == nil || v.Unit == nil {
		return false
	}
	return t.Unit.Equal(*v.Unit)
}

func paramsEqual(a, b Params) bool {
	if len(a) != len(b) {
		return false
	}
	for i, pA := range a {
		pB := b[i]
		if pB.Name != pA.Name {
			return false
		}
		if pB.Value != pA.Value {
			return false
		}
		if !Equal(pA.Type, pB.Type) {
			return false
		}
	}
	return true
}

// FromTelem converts a telemetry data type to an Arc type.
func FromTelem(t telem.DataType) Type {
	switch t {
	case telem.BooleanT:
		return Bool()
	case telem.Uint8T:
		return U8()
	case telem.Uint16T:
		return U16()
	case telem.Uint32T:
		return U32()
	case telem.Uint64T:
		return U64()
	case telem.Int8T:
		return I8()
	case telem.Int16T:
		return I16()
	case telem.Int32T:
		return I32()
	case telem.Int64T:
		return I64()
	case telem.Float32T:
		return F32()
	case telem.Float64T:
		return F64()
	case telem.StringT, telem.JSONT, telem.UUIDT:
		return String()
	case telem.TimestampT:
		return TimeStamp()
	case telem.BytesT, telem.VideoT:
		fallthrough
	default:
		return Type{Kind: KindInvalid}
	}
}

// Zero returns the value a Param carries for the zero of t: 0 for numeric kinds,
// "" for strings, false for bools. Returns nil when t has no scalar zero.
func Zero(t Type) any {
	switch t.Kind {
	case KindU8:
		return uint8(0)
	case KindU16:
		return uint16(0)
	case KindU32:
		return uint32(0)
	case KindU64:
		return uint64(0)
	case KindI8:
		return int8(0)
	case KindI16:
		return int16(0)
	case KindI32:
		return int32(0)
	case KindI64:
		return int64(0)
	case KindF32:
		return float32(0)
	case KindF64:
		return float64(0)
	case KindString:
		return ""
	case KindBool:
		return false
	case KindInvalid, KindChan, KindSeries, KindVariable, KindNumericConstant,
		KindIntegerConstant, KindFloatConstant, KindExactIntegerFloatConstant,
		KindFunction, KindSequence, KindStage, KindVarRef, KindStruct:
		return nil
	default:
		panic("unknown type kind " + t.Kind.String())
	}
}
