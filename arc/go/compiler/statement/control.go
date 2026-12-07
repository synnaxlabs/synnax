// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package statement

import (
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/expression"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
)

func compileIfStatement(
	ctx context.Context[parser.IIfStatementContext],
) (diverged bool, err error) {
	if err = compileCondition(ctx.Child(ctx.AST.Expression())); err != nil {
		return false, errors.Wrap(err, "failed to compile if condition")
	}

	var (
		hasElseClause = ctx.AST.ElseClause() != nil
		hasElseIf     = len(ctx.AST.AllElseIfClause()) > 0
		hasElse       = hasElseClause || hasElseIf
	)
	if hasElse {
		return compileIfElse(ctx, hasElseClause, hasElseIf)
	}

	// Simple if without else
	ctx.Writer.WriteIf(wasm.BlockTypeEmpty)
	innerCtx := ctx.EnterBlock()
	if _, err = CompileBlock(innerCtx.Child(ctx.AST.Block())); err != nil {
		return false, errors.Wrap(err, "failed to compile if block")
	}
	ctx.Writer.WriteEnd()
	return false, nil
}

func compileIfElse(
	ctx context.Context[parser.IIfStatementContext],
	hasElseClause, hasElseIf bool,
) (bool, error) {
	ctx.Writer.WriteIf(wasm.BlockTypeEmpty)
	innerCtx := ctx.EnterBlock()

	// Compile the main if block
	ifDiverged, err := CompileBlock(innerCtx.Child(ctx.AST.Block()))
	if err != nil {
		return false, errors.Wrap(err, "failed to compile if block")
	}

	// Track whether all branches diverge (starts with if branch)
	allBranchesDiverge := ifDiverged

	elseIfCtx, elseIfsDiverge, err := compileElseIfClauses(ctx, innerCtx)
	if err != nil {
		return false, err
	}
	allBranchesDiverge = allBranchesDiverge && elseIfsDiverge

	// Compile the final else clause
	if hasElseClause {
		ctx.Writer.WriteElse()
		elseDiverged, err := CompileBlock(
			elseIfCtx.Child(ctx.AST.ElseClause().Block()),
		)
		if err != nil {
			return false, errors.Wrap(err, "failed to compile else block")
		}
		allBranchesDiverge = allBranchesDiverge && elseDiverged
	} else if hasElseIf {
		// If we only have else-if without final else, not all paths are covered
		ctx.Writer.WriteElse()
		allBranchesDiverge = false
	}

	// Close all nested if blocks
	for range ctx.AST.AllElseIfClause() {
		ctx.Writer.WriteEnd()
	}
	ctx.Writer.WriteEnd()

	// Only add unreachable if we have a complete else clause and all branches
	// diverged
	if hasElseClause && allBranchesDiverge {
		ctx.Writer.WriteUnreachable()
		return true, nil
	}

	return false, nil
}

func compileReturnStatement(ctx context.Context[parser.IReturnStatementContext]) error {
	expr := ctx.AST.Expression()
	defer ctx.Writer.WriteReturn()
	if expr == nil {
		return nil
	}
	exprType, err := expression.Compile(ctx.Child(expr))
	if err != nil {
		return errors.Wrap(err, "failed to compile return expression")
	}
	enclosingScope, err := ctx.Scope.ClosestAncestorOfKind(symbol.KindFunction)
	if err != nil {
		return errors.New("return statement not in function")
	}
	var returnType types.Type
	if enclosingScope.Kind == symbol.KindFunction {
		returnParam, _ := enclosingScope.Type.Outputs.Get(ir.DefaultOutputParam)
		returnType = returnParam.Type
	}
	if !types.Equal(returnType, exprType) {
		return expression.EmitCast(ctx, exprType, returnType)
	}
	return nil
}

func compileExpressionStatement(ctx context.Context[parser.IExpressionContext]) error {
	exprType, err := expression.Compile(ctx)
	if err != nil {
		return err
	}
	// Drop the result if the expression produced a value (statement-level expressions
	// discard results)
	if exprType.IsValid() {
		ctx.Writer.WriteOpcode(wasm.OpDrop)
	}
	return nil
}

// compileElseIfClauses compiles each else-if clause as an if nested in the else of the
// one before. It returns the context of the innermost block and whether every clause
// diverges.
func compileElseIfClauses(
	ctx context.Context[parser.IIfStatementContext],
	innerCtx context.Context[parser.IIfStatementContext],
) (context.Context[parser.IIfStatementContext], bool, error) {
	allDiverge := true
	elseIfCtx := innerCtx
	for i, elseIfClause := range ctx.AST.AllElseIfClause() {
		ctx.Writer.WriteElse()
		err := compileCondition(elseIfCtx.Child(elseIfClause.Expression()))
		if err != nil {
			return context.Context[parser.IIfStatementContext]{}, false, errors.Wrapf(
				err,
				"failed to compile else-if[%d] condition",
				i,
			)
		}
		ctx.Writer.WriteIf(wasm.BlockTypeEmpty)
		elseIfCtx = elseIfCtx.EnterBlock()
		elseIfDiverged, err := CompileBlock(elseIfCtx.Child(elseIfClause.Block()))
		if err != nil {
			return context.Context[parser.IIfStatementContext]{}, false, errors.Wrapf(
				err,
				"failed to compile else-if[%d] block",
				i,
			)
		}
		allDiverge = allDiverge && elseIfDiverged
	}
	return elseIfCtx, allDiverge, nil
}

// compileCondition compiles a condition and leaves an i32 that is nonzero when the
// condition is true. A number is true when it is not 0.
func compileCondition(ctx context.Context[parser.IExpressionContext]) error {
	t, err := expression.Compile(ctx)
	if err != nil {
		return err
	}
	switch wasm.ConvertType(t) {
	case wasm.I64:
		ctx.Writer.WriteI64Const(0)
		ctx.Writer.WriteOpcode(wasm.OpI64Ne)
	case wasm.F32:
		ctx.Writer.WriteF32Const(0)
		ctx.Writer.WriteOpcode(wasm.OpF32Ne)
	case wasm.F64:
		ctx.Writer.WriteF64Const(0)
		ctx.Writer.WriteOpcode(wasm.OpF64Ne)
	case wasm.I32:
	}
	return nil
}
