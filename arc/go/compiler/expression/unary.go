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
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
)

func compileUnary(
	ctx context.Context[parser.IUnaryExpressionContext],
) (types.Type, error) {
	if ctx.AST.MINUS() != nil {
		if numCtx, ok := negatedLiteral(ctx); ok {
			return compileNumericLiteral(numCtx, true)
		}
		return compileNegate(ctx)
	}
	if ctx.AST.NOT() != nil {
		return compileNot(ctx)
	}
	if power := ctx.AST.PowerExpression(); power != nil {
		return compilePower(ctx.Child(power))
	}
	return types.Type{}, errors.New("unknown unary expression")
}

// negatedLiteral returns the numeric literal that a negation applies to directly, and
// false when the operand is another expression or an unsigned literal, which keeps the
// wrapping negation.
func negatedLiteral(
	ctx context.Context[parser.IUnaryExpressionContext],
) (context.Context[parser.INumericLiteralContext], bool) {
	inner := ctx.AST.UnaryExpression()
	if inner.MINUS() != nil {
		return context.Context[parser.INumericLiteralContext]{}, false
	}
	lit := parser.GetLiteralNode(inner)
	if lit == nil {
		return context.Context[parser.INumericLiteralContext]{}, false
	}
	num := lit.NumericLiteral()
	if num == nil {
		return context.Context[parser.INumericLiteralContext]{}, false
	}
	numCtx := ctx.Child(num)
	if numericLiteralType(numCtx).IsUnsignedInteger() {
		return context.Context[parser.INumericLiteralContext]{}, false
	}
	return numCtx, true
}

func compileNegate(
	ctx context.Context[parser.IUnaryExpressionContext],
) (types.Type, error) {
	innerType, err := compileUnary(ctx.Child(ctx.AST.UnaryExpression()))
	if err != nil {
		return types.Type{}, err
	}
	switch innerType.Kind {
	case types.KindI8,
		types.KindI16,
		types.KindI32,
		types.KindU8,
		types.KindU16,
		types.KindU32:
		ctx.Writer.WriteI32Const(-1)
		ctx.Writer.WriteBinaryOp(wasm.OpI32Mul)
		ctx.Writer.WriteNarrow(innerType)
	case types.KindI64, types.KindU64:
		ctx.Writer.WriteI64Const(-1)
		ctx.Writer.WriteBinaryOp(wasm.OpI64Mul)
	case types.KindF32:
		ctx.Writer.WriteOpcode(wasm.OpF32Neg)
	case types.KindF64:
		ctx.Writer.WriteOpcode(wasm.OpF64Neg)
	case types.KindSeries:
		elemType := innerType.Unwrap()
		if elemType.IsSigned() {
			ctx.Resolver.EmitSeriesNegate(ctx.Writer, ctx.WriterID, elemType)
		} else {
			return types.Type{}, errors.Newf(
				"cannot negate series of unsigned type %s",
				elemType,
			)
		}
	case types.KindInvalid, types.KindString, types.KindChan, types.KindVariable,
		types.KindNumericConstant, types.KindIntegerConstant,
		types.KindFloatConstant, types.KindExactIntegerFloatConstant,
		types.KindFunction, types.KindSequence, types.KindStage, types.KindVarRef,
		types.KindBool, types.KindStruct:
		fallthrough
	default:
		return types.Type{}, errors.Newf("cannot negate type %s", innerType)
	}
	return innerType, nil
}

func compileNot(
	ctx context.Context[parser.IUnaryExpressionContext],
) (types.Type, error) {
	innerType, err := compileUnary(ctx.Child(ctx.AST.UnaryExpression()))
	if err != nil {
		return types.Type{}, err
	}

	if innerType.Kind == types.KindSeries {
		if !innerType.IsBool() {
			return types.Type{}, errors.Newf(
				"logical NOT on series requires a bool element type, got %s",
				innerType.Unwrap(),
			)
		}
		ctx.Resolver.EmitSeriesNot(ctx.Writer, ctx.WriterID)
		return innerType, nil
	}

	ctx.Writer.WriteOpcode(wasm.OpI32Eqz)
	return types.Bool(), nil
}
