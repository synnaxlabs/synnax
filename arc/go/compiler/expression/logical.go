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
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
)

func compileLogicalOrImpl(
	ctx context.Context[parser.ILogicalOrExpressionContext],
) (types.Type, error) {
	ands := ctx.AST.AllLogicalAndExpression()
	first := firstSeriesOperand(ctx, ands)
	leftType, err := compileLogicalAnd(ctx.Child(ands[first]))
	if err != nil {
		return types.Type{}, err
	}
	if leftType.Kind == types.KindSeries {
		return compileSeriesLogical(
			ctx, ands, first, *leftType.Elem, "or", compileLogicalAnd,
		)
	}
	if first > 0 {
		return types.Type{}, errSeriesOperand("or", leftType)
	}

	normalizeBoolean(ctx)

	// The stack holds 0 or 1. A 1 short-circuits, so the right operand runs only on 0.
	for i := 1; i < len(ands); i++ {
		ctx.Writer.WriteIf(wasm.BlockTypeI32)
		ctx.Writer.WriteI32Const(1)
		ctx.Writer.WriteOpcode(wasm.OpElse)
		t, err := compileLogicalAnd(ctx.Child(ands[i]))
		if err != nil {
			return types.Type{}, err
		}
		if t.Kind == types.KindSeries {
			return types.Type{}, errSeriesOperand("or", t)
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
	first := firstSeriesOperand(ctx, eqs)
	leftType, err := compileEquality(ctx.Child(eqs[first]))
	if err != nil {
		return types.Type{}, err
	}
	if leftType.Kind == types.KindSeries {
		return compileSeriesLogical(
			ctx, eqs, first, *leftType.Elem, "and", compileEquality,
		)
	}
	if first > 0 {
		return types.Type{}, errSeriesOperand("and", leftType)
	}

	normalizeBoolean(ctx)

	// The stack holds 0 or 1. A 0 short-circuits, so the right operand runs only on 1.
	for i := 1; i < len(eqs); i++ {
		ctx.Writer.WriteOpcode(wasm.OpI32Eqz)
		ctx.Writer.WriteIf(wasm.BlockTypeI32)
		ctx.Writer.WriteI32Const(0)
		ctx.Writer.WriteOpcode(wasm.OpElse)
		t, err := compileEquality(ctx.Child(eqs[i]))
		if err != nil {
			return types.Type{}, err
		}
		if t.Kind == types.KindSeries {
			return types.Type{}, errSeriesOperand("and", t)
		}
		normalizeBoolean(ctx)
		ctx.Writer.WriteOpcode(wasm.OpEnd)
	}

	return types.Bool(), nil
}

// firstSeriesOperand returns the index of the first of operands that the analyzer
// typed as a series, or 0 when it typed none of them as a series.
func firstSeriesOperand[N, O antlr.ParserRuleContext](
	ctx context.Context[N],
	operands []O,
) int {
	return max(slices.IndexFunc(operands, func(op O) bool {
		return isSeriesOperand(ctx, op)
	}), 0)
}

func isSeriesOperand[N antlr.ParserRuleContext](
	ctx context.Context[N],
	node antlr.Tree,
) bool {
	switch n := node.(type) {
	case parser.ILogicalAndExpressionContext:
		return lo.SomeBy(n.AllEqualityExpression(), func(
			eq parser.IEqualityExpressionContext,
		) bool {
			return isSeriesOperand(ctx, eq)
		})
	case parser.IEqualityExpressionContext:
		return lo.SomeBy(n.AllRelationalExpression(), func(
			rel parser.IRelationalExpressionContext,
		) bool {
			return isSeriesOperand(ctx, rel)
		})
	case parser.IRelationalExpressionContext:
		return ctx.TypeMap[n].UnwrapChan().Kind == types.KindSeries
	default:
		return false
	}
}

func errSeriesOperand(op string, t types.Type) error {
	return errors.Newf(
		"operands of %s do not have the types the analyzer gave, got %s",
		op,
		t,
	)
}

// compileSeriesLogical applies op to each element of operands. The operand at index
// first is a series of elem, already on the stack. The series functions take the series
// before a scalar, so that operand compiles first. The order of the others does not
// change the result, as op is commutative.
func compileSeriesLogical[N, O antlr.ParserRuleContext](
	ctx context.Context[N],
	operands []O,
	first int,
	elem types.Type,
	op string,
	compile func(context.Context[O]) (types.Type, error),
) (types.Type, error) {
	for i, operand := range operands {
		if i == first {
			continue
		}
		t, err := compile(ctx.Child(operand).WithHint(elem))
		if err != nil {
			return types.Type{}, err
		}
		if err = ctx.Resolver.EmitSeriesLogical(
			ctx.Writer, ctx.WriterID, op, t.Kind != types.KindSeries,
		); err != nil {
			return types.Type{}, err
		}
	}
	return types.Series(types.Bool()), nil
}

// normalizeBoolean converts any non-zero i32 value to 1.
func normalizeBoolean[ASTNode antlr.ParserRuleContext](ctx context.Context[ASTNode]) {
	ctx.Writer.WriteI32Const(0)
	ctx.Writer.WriteOpcode(wasm.OpI32Ne)
}
