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
	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
)

func compileLogicalOrImpl(
	ctx context.Context[parser.ILogicalOrExpressionContext],
) (types.Type, error) {
	ands := ctx.AST.AllLogicalAndExpression()
	leftType, err := compileLogicalAnd(ctx.Child(ands[0]))
	if err != nil {
		return types.Type{}, err
	}

	if leftType.Kind == types.KindSeries {
		elemType := *leftType.Elem
		for i := 1; i < len(ands); i++ {
			rhsType, err := compileLogicalAnd(
				ctx.Child(ands[i]).WithHint(elemType),
			)
			if err != nil {
				return types.Type{}, err
			}
			if err := ctx.Resolver.EmitSeriesLogical(
				ctx.Writer, ctx.WriterID, "or",
				rhsType.Kind != types.KindSeries,
			); err != nil {
				return types.Type{}, err
			}
		}
		return types.Series(types.Bool()), nil
	}

	normalizeBoolean(ctx)

	// The stack holds 0 or 1. A 1 short-circuits, so the right operand runs only on 0.
	for i := 1; i < len(ands); i++ {
		ctx.Writer.WriteIf(wasm.BlockTypeI32)
		ctx.Writer.WriteI32Const(1)
		ctx.Writer.WriteOpcode(wasm.OpElse)
		if _, err := compileLogicalAnd(ctx.Child(ands[i])); err != nil {
			return types.Type{}, err
		}
		normalizeBoolean(ctx)
		ctx.Writer.WriteOpcode(wasm.OpEnd)
	}
	return types.Bool(), nil
}

func compileLogicalAndImpl(
	ctx context.Context[parser.ILogicalAndExpressionContext],
) (types.Type, error) {
	eqs := ctx.AST.AllEqualityExpression()

	leftType, err := compileEquality(ctx.Child(eqs[0]))
	if err != nil {
		return types.Type{}, err
	}

	if leftType.Kind == types.KindSeries {
		elemType := *leftType.Elem
		for i := 1; i < len(eqs); i++ {
			rhsType, err := compileEquality(
				ctx.Child(eqs[i]).WithHint(elemType),
			)
			if err != nil {
				return types.Type{}, err
			}
			if err := ctx.Resolver.EmitSeriesLogical(
				ctx.Writer, ctx.WriterID, "and",
				rhsType.Kind != types.KindSeries,
			); err != nil {
				return types.Type{}, err
			}
		}
		return types.Series(types.Bool()), nil
	}

	normalizeBoolean(ctx)

	// The stack holds 0 or 1. A 0 short-circuits, so the right operand runs only on 1.
	for i := 1; i < len(eqs); i++ {
		ctx.Writer.WriteOpcode(wasm.OpI32Eqz)
		ctx.Writer.WriteIf(wasm.BlockTypeI32)
		ctx.Writer.WriteI32Const(0)
		ctx.Writer.WriteOpcode(wasm.OpElse)
		if _, err := compileEquality(ctx.Child(eqs[i])); err != nil {
			return types.Type{}, err
		}
		normalizeBoolean(ctx)
		ctx.Writer.WriteOpcode(wasm.OpEnd)
	}

	return types.Bool(), nil
}

// normalizeBoolean converts any non-zero i32 value to 1.
func normalizeBoolean[ASTNode antlr.ParserRuleContext](ctx context.Context[ASTNode]) {
	ctx.Writer.WriteI32Const(0)
	ctx.Writer.WriteOpcode(wasm.OpI32Ne)
}
