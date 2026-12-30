// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package expression

import (
	"fmt"
	"math"
	"math/big"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
)

func compileTypeCast(
	ctx context.Context[parser.ITypeCastContext],
) (types.Type, error) {
	targetType, err := atypes.InferFromTypeContext(ctx.AST.Type_())
	if err != nil || !targetType.IsValid() {
		return types.Type{}, errors.New("unknown cast target type")
	}
	sourceType, err := Compile(
		ctx.Child(ctx.AST.Expression()).WithHint(targetType),
	)
	if err != nil {
		return types.Type{}, err
	}
	if err = EmitCast(ctx, sourceType, targetType); err != nil {
		return types.Type{}, err
	}
	return targetType, nil
}

// EmitCast converts the value of type from on the stack to the type and unit of to.
func EmitCast[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	from, to types.Type,
) error {
	if types.UnitsReciprocal(from.Unit, to.Unit) {
		return emitPeriod(ctx, from, to)
	}
	if !types.UnitsConvertible(from.Unit, to.Unit) {
		return emitKindCast(ctx, from, to)
	}
	if isNarrowInteger(from) && isNarrowInteger(to) {
		if err := emitIntegerScale(ctx, from, to.Unit); err != nil {
			return err
		}
		return emitKindCast(ctx, types.I64(), to)
	}
	// The wider of the two types holds the value while it converts. On a tie, the
	// source type keeps the sign that the value was read with. A signed source scales
	// in a signed type.
	wide := to
	if from.IsSignedInteger() && to.IsUnsignedInteger() && width(from) <= width(to) {
		wide = types.I64()
	} else if width(from) >= width(to) {
		wide = from
	}
	wide.Unit = from.Unit
	if err := emitKindCast(ctx, from, wide); err != nil {
		return err
	}
	if err := emitUnitScale(ctx, wide, to.Unit); err != nil {
		return err
	}
	ctx.Writer.WriteNarrow(wide)
	return emitKindCast(ctx, wide, to)
}

// isNarrowInteger reports whether t is an integer of 32 bits or less.
func isNarrowInteger(t types.Type) bool { return t.IsInteger() && !t.Is64Bit() }

// emitIntegerScale converts the integer of type t on the stack, of 32 bits or less, to
// an i64 in the unit to. The i64 wraps, so its low bits are always correct.
func emitIntegerScale[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	t types.Type,
	to *types.Unit,
) error {
	up, down := types.UnitFactor(t.Unit, to), types.UnitFactor(to, t.Unit)
	switch {
	case up == math.Trunc(up):
		if err := emitKindCast(ctx, t, types.I64()); err != nil {
			return err
		}
		ctx.Writer.WriteI64Const(lowBits(up))
		ctx.Writer.WriteBinaryOp(wasm.OpI64Mul)
		return nil
	case down == math.Trunc(down) && down < math.MaxInt64:
		if err := emitKindCast(ctx, t, types.I64()); err != nil {
			return err
		}
		ctx.Writer.WriteI64Const(int64(down))
		ctx.Writer.WriteBinaryOp(wasm.OpI64DivS)
		return nil
	default:
		if err := emitFloatScale(ctx, t, to); err != nil {
			return err
		}
		return emitKindCast(ctx, types.F64(), types.I64())
	}
}

// emitFloatScale converts the integer of type t on the stack to an f64 in the unit to.
func emitFloatScale[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	t types.Type,
	to *types.Unit,
) error {
	if err := emitKindCast(ctx, t, types.F64()); err != nil {
		return err
	}
	ctx.Writer.WriteF64Const(types.UnitFactor(t.Unit, to))
	ctx.Writer.WriteBinaryOp(wasm.OpF64Mul)
	return nil
}

// lowBits returns the low 64 bits of the whole number v.
func lowBits(v float64) int64 {
	whole, _ := big.NewFloat(v).Int(nil)
	return int64(whole.And(whole, new(big.Int).SetUint64(math.MaxUint64)).Uint64())
}

// emitPeriod converts the rate on the stack to its period, which an integer rounds.
func emitPeriod[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	from, to types.Type,
) error {
	f64 := types.F64()
	if err := emitKindCast(ctx, from, f64); err != nil {
		return err
	}
	ctx.Writer.WriteF64Const(-1)
	ctx.Resolver.EmitMathPow(ctx.Writer, ctx.WriterID, f64)
	ctx.Writer.WriteF64Const(types.PeriodFactor(from.Unit, to.Unit))
	ctx.Writer.WriteBinaryOp(wasm.OpF64Mul)
	if to.IsInteger() {
		ctx.Writer.WriteOpcode(wasm.OpF64Nearest)
	}
	return emitKindCast(ctx, f64, to)
}

// width orders the numeric types by the range of values that they hold.
func width(t types.Type) int {
	switch {
	case t.Kind == types.KindF64:
		return 10
	case t.Kind == types.KindF32:
		return 9
	case t.IsFixedWidth():
		return t.Density()
	default:
		return 0
	}
}

// emitUnitScale converts the value or series of type t on the stack to the unit to.
// An integer truncates toward zero.
func emitUnitScale[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	t types.Type,
	to *types.Unit,
) error {
	elem := t.Unwrap()
	if t.Kind != types.KindSeries && isNarrowInteger(elem) {
		if err := emitIntegerScale(ctx, elem, to); err != nil {
			return err
		}
		ctx.Writer.WriteOpcode(wasm.OpI32WrapI64)
		return nil
	}
	factor, divide, exact := types.UnitScale(elem, to)
	op := "*"
	if divide {
		op = "/"
	}
	if t.Kind == types.KindSeries {
		if !exact {
			return errors.Newf("cannot convert a series of %s to %s", elem, to.Name)
		}
		writeFactor(ctx.Writer, elem, factor, divide)
		return ctx.Resolver.EmitSeriesArithmetic(
			ctx.Writer, ctx.WriterID, op, elem, true,
		)
	}
	if exact {
		writeFactor(ctx.Writer, elem, factor, divide)
		return ctx.Writer.WriteBinaryOpInferred(op, elem)
	}
	if err := emitKindCast(ctx, elem, types.F64()); err != nil {
		return err
	}
	ctx.Writer.WriteF64Const(factor)
	ctx.Writer.WriteBinaryOp(wasm.OpF64Mul)
	return emitKindCast(ctx, types.F64(), elem)
}

// writeFactor pushes the factor or the divisor of a unit conversion of type t. A
// divisor
// above the range of a 64-bit type becomes the largest value of the type.
func writeFactor(w *wasm.Writer, t types.Type, v float64, divide bool) {
	switch {
	case divide && t.Kind == types.KindI64 && v >= math.MaxInt64:
		w.WriteI64Const(math.MaxInt64)
	case divide && t.Kind == types.KindU64 && v >= math.MaxUint64:
		w.WriteI64Const(-1)
	default:
		writeConst(w, t, v)
	}
}

// writeConst pushes v as a constant of the numeric type t.
func writeConst(w *wasm.Writer, t types.Type, v float64) {
	switch {
	case t.Kind == types.KindF64:
		w.WriteF64Const(v)
	case t.Kind == types.KindF32:
		w.WriteF32Const(float32(v))
	case t.Is64Bit():
		w.WriteI64Const(lowBits(v))
	default:
		w.WriteI32Const(int32(v))
	}
}

func emitKindCast[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	from, to types.Type,
) error {
	if to.Kind == types.KindString {
		return emitStringCast(ctx, from)
	}
	var (
		fromWasm = wasm.ConvertType(from)
		toWasm   = wasm.ConvertType(to)
	)
	if fromWasm == toWasm {
		if !fitsIn(from, to) {
			ctx.Writer.WriteNarrow(to)
		}
		return nil
	}
	if from.IsFloat() && (toWasm == wasm.I32 || toWasm == wasm.I64) {
		emitFloatToInt(ctx, fromWasm, toWasm, to)
		return nil
	}
	ctx.Writer.WriteOpcode(convertOpcode(conversion{
		from:   fromWasm,
		to:     toWasm,
		signed: from.IsSignedInteger(),
	}))
	ctx.Writer.WriteNarrow(to)
	return nil
}

func emitStringCast[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	from types.Type,
) error {
	if from.Kind == types.KindString {
		return nil
	}
	if from.Kind == types.KindBool {
		return ctx.Resolver.EmitFixedImportCall(
			ctx,
			ctx.Writer,
			ctx.WriterID,
			ctx.Scope,
			"strings",
			"from_bool",
		)
	}
	return ctx.Resolver.EmitNumericToString(
		ctx,
		ctx.Writer,
		ctx.WriterID,
		ctx.Scope,
		from,
	)
}

// conversion is a conversion between two WASM value types. signed reports whether the
// source is a signed integer.
type conversion struct {
	from, to wasm.ValueType
	signed   bool
}

// conversionOpcodes holds the opcode of each conversion between two different WASM
// value types, except for float to integer conversions, which emitFloatToInt saturates.
var conversionOpcodes = map[conversion]wasm.Opcode{
	{from: wasm.I32, to: wasm.I64}:               wasm.OpI64ExtendI32U,
	{from: wasm.I32, to: wasm.I64, signed: true}: wasm.OpI64ExtendI32S,
	{from: wasm.I32, to: wasm.F32}:               wasm.OpF32ConvertI32U,
	{from: wasm.I32, to: wasm.F32, signed: true}: wasm.OpF32ConvertI32S,
	{from: wasm.I32, to: wasm.F64}:               wasm.OpF64ConvertI32U,
	{from: wasm.I32, to: wasm.F64, signed: true}: wasm.OpF64ConvertI32S,
	{from: wasm.I64, to: wasm.I32}:               wasm.OpI32WrapI64,
	{from: wasm.I64, to: wasm.I32, signed: true}: wasm.OpI32WrapI64,
	{from: wasm.I64, to: wasm.F32}:               wasm.OpF32ConvertI64U,
	{from: wasm.I64, to: wasm.F32, signed: true}: wasm.OpF32ConvertI64S,
	{from: wasm.I64, to: wasm.F64}:               wasm.OpF64ConvertI64U,
	{from: wasm.I64, to: wasm.F64, signed: true}: wasm.OpF64ConvertI64S,
	{from: wasm.F32, to: wasm.F64}:               wasm.OpF64PromoteF32,
	{from: wasm.F64, to: wasm.F32}:               wasm.OpF32DemoteF64,
}

// convertOpcode returns the opcode of c, and panics when no single opcode converts it.
func convertOpcode(c conversion) wasm.Opcode {
	op, ok := conversionOpcodes[c]
	if !ok {
		panic(fmt.Sprintf("no opcode converts wasm type %d to %d", c.from, c.to))
	}
	return op
}

// emitFloatToInt truncates the float on the stack toward zero and saturates it at the
// bounds of to.
func emitFloatToInt[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	fromWasm, toWasm wasm.ValueType,
	to types.Type,
) {
	if lower, upper, ok := narrowBounds(to); ok {
		emitClamp(ctx, fromWasm, lower, upper)
	}
	var op wasm.TruncSatOpcode
	switch {
	case toWasm == wasm.I32 && fromWasm == wasm.F32:
		op = lo.Ternary(
			to.IsSignedInteger(),
			wasm.OpI32TruncSatF32S,
			wasm.OpI32TruncSatF32U,
		)
	case toWasm == wasm.I32:
		op = lo.Ternary(
			to.IsSignedInteger(),
			wasm.OpI32TruncSatF64S,
			wasm.OpI32TruncSatF64U,
		)
	case fromWasm == wasm.F32:
		op = lo.Ternary(
			to.IsSignedInteger(),
			wasm.OpI64TruncSatF32S,
			wasm.OpI64TruncSatF32U,
		)
	default:
		op = lo.Ternary(
			to.IsSignedInteger(),
			wasm.OpI64TruncSatF64S,
			wasm.OpI64TruncSatF64U,
		)
	}
	ctx.Writer.WriteTruncSat(op)
}

// emitClamp clamps the float on the stack to [lower, upper].
func emitClamp[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	fromWasm wasm.ValueType,
	lower, upper float64,
) {
	if fromWasm == wasm.F32 {
		ctx.Writer.WriteF32Const(float32(upper))
		ctx.Writer.WriteOpcode(wasm.OpF32Min)
		ctx.Writer.WriteF32Const(float32(lower))
		ctx.Writer.WriteOpcode(wasm.OpF32Max)
		return
	}
	ctx.Writer.WriteF64Const(upper)
	ctx.Writer.WriteOpcode(wasm.OpF64Min)
	ctx.Writer.WriteF64Const(lower)
	ctx.Writer.WriteOpcode(wasm.OpF64Max)
}

// narrowBounds returns the range of an 8-bit or 16-bit integer type.
func narrowBounds(t types.Type) (lower, upper float64, ok bool) {
	switch t.Kind {
	case types.KindU8:
		return 0, math.MaxUint8, true
	case types.KindU16:
		return 0, math.MaxUint16, true
	case types.KindI8:
		return math.MinInt8, math.MaxInt8, true
	case types.KindI16:
		return math.MinInt16, math.MaxInt16, true
	case types.KindInvalid, types.KindU32, types.KindU64, types.KindI32, types.KindI64,
		types.KindF32, types.KindF64, types.KindString, types.KindChan,
		types.KindSeries, types.KindVariable, types.KindNumericConstant,
		types.KindIntegerConstant, types.KindFloatConstant,
		types.KindExactIntegerFloatConstant, types.KindFunction, types.KindSequence,
		types.KindStage, types.KindVarRef, types.KindBool, types.KindStruct:
	default:
		panic("unknown type kind " + t.Kind.String())
	}
	return 0, 0, false
}

// fitsIn reports whether to holds every value of from.
func fitsIn(from, to types.Type) bool {
	switch from.Kind {
	case to.Kind, types.KindBool:
		return true
	case types.KindU8:
		return to.Kind == types.KindU16 || to.Kind == types.KindI16
	case types.KindI8:
		return to.Kind == types.KindI16
	case types.KindInvalid, types.KindU16, types.KindU32, types.KindU64, types.KindI16,
		types.KindI32, types.KindI64, types.KindF32, types.KindF64, types.KindString,
		types.KindChan, types.KindSeries, types.KindVariable, types.KindNumericConstant,
		types.KindIntegerConstant, types.KindFloatConstant,
		types.KindExactIntegerFloatConstant, types.KindFunction, types.KindSequence,
		types.KindStage, types.KindVarRef, types.KindStruct:
	default:
		panic("unknown type kind " + from.Kind.String())
	}
	return false
}
