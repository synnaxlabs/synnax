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
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/diagnostics"
)

// lengthMismatch is an operator between two series of different lengths.
type lengthMismatch struct {
	op          antlr.Token
	left, right int
}

// checkSeriesLengths rejects an operation between two series whose literals give them
// different lengths. The runtimes trap on each such operation.
func checkSeriesLengths[T antlr.ParserRuleContext](ctx context.Context[T]) {
	_, _, mismatch := foldSeriesLengths(ctx.AST)
	if mismatch == nil {
		return
	}
	ctx.Diagnostics.Add(codes.SeriesLengthMismatch.Atf(
		ctx.AST,
		"series length mismatch: cannot use a series of length %d and a series of "+
			"length %d in %s operation",
		mismatch.left,
		mismatch.right,
		mismatch.op.GetText(),
	).WithRange(
		diagnostics.TokenStart(mismatch.op),
		diagnostics.TokenEnd(mismatch.op),
	))
}

// foldSeriesLengths returns the length that the operands of node give its result, and
// the first operator of node whose operands differ in length. One operand of known
// length is enough: a scalar broadcasts, and a series of another length traps.
func foldSeriesLengths(node antlr.Tree) (length int, ok bool, _ *lengthMismatch) {
	var op antlr.Token
	for _, child := range node.GetChildren() {
		if term, isTerm := child.(antlr.TerminalNode); isTerm {
			op = term.GetSymbol()
			continue
		}
		next, known := seriesLength(child)
		if !known {
			continue
		}
		if ok && next != length {
			return 0, false, &lengthMismatch{op: op, left: length, right: next}
		}
		length, ok = next, true
	}
	return length, ok, nil
}

// seriesLength returns the length of the series that node evaluates to, when the
// literals in node fix it.
func seriesLength(node antlr.Tree) (int, bool) {
	switch n := node.(type) {
	case parser.ISeriesLiteralContext:
		if n.ExpressionList() == nil {
			return 0, true
		}
		return len(n.ExpressionList().AllExpression()), true
	case parser.IPostfixExpressionContext:
		// An index, a slice, or a call.
		if n.GetChildCount() != 1 {
			return 0, false
		}
	case parser.IPowerExpressionContext:
		if n.CARET() != nil {
			return 0, false
		}
	case parser.ITypeCastContext:
		return 0, false
	}
	length, ok, _ := foldSeriesLengths(node)
	return length, ok
}
