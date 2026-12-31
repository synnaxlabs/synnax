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
	"cmp"
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
)

// CheckNegations adds a diagnostic for each '-' on a value or a series of an unsigned
// type. Run it after type unification, which can give a literal its type.
func CheckNegations[T antlr.ParserRuleContext](ctx context.Context[T]) {
	for _, n := range UnsignedNegations(ctx) {
		// The inner '-' of '--x' has the error.
		if n.AST.UnaryExpression().MINUS() != nil {
			continue
		}
		ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
			n.AST, "operator - not supported for type %s", n.Type,
		).WithNote(signedNote(n.Type)))
	}
}

// Negation is a '-' before an operand.
type Negation struct {
	// AST is the operator with its operand.
	AST parser.IUnaryExpressionContext
	// Type is the type of the operand. For a channel, it is the type of its values.
	Type types.Type
	// Target is the type that the operand converts to before the operator applies. It
	// is invalid when the operand is not a literal that takes the unit of its target.
	Target types.Type
}

// UnsignedNegations returns each '-' on a value or a series of an unsigned type that
// the analysis of ctx found, in the order of the source. '-' and an integer are one
// signed literal, so the result does not have them. Analysis of the operand rejects a
// channel of series.
func UnsignedNegations[T antlr.ParserRuleContext](ctx context.Context[T]) []Negation {
	var found []Negation
	for node, typ := range ctx.TypeMap {
		operand, ok := node.(parser.IUnaryExpressionContext)
		if !ok {
			continue
		}
		negation, ok := operand.GetParent().(parser.IUnaryExpressionContext)
		if !ok || negation.MINUS() == nil {
			continue
		}
		typ = ctx.Constraints.ResolveExpression(typ)
		if !typ.Unwrap().IsUnsignedInteger() || isInteger(operand) {
			continue
		}
		found = append(found, Negation{
			AST:    negation,
			Type:   typ.UnwrapChan(),
			Target: literalTarget(ctx, operand),
		})
	}
	slices.SortFunc(found, func(a, b Negation) int {
		at, other := a.AST.GetStart(), b.AST.GetStart()
		return cmp.Or(
			cmp.Compare(at.GetLine(), other.GetLine()),
			cmp.Compare(at.GetColumn(), other.GetColumn()),
		)
	})
	return found
}

// literalTarget returns the type of the target of operand, when operand is a literal
// that converts to the unit of that target, or an invalid type.
func literalTarget[T antlr.ParserRuleContext](
	ctx context.Context[T],
	operand parser.IUnaryExpressionContext,
) types.Type {
	if !hasUnit(operand) {
		return types.Type{}
	}
	for node := operand.GetParent(); node != nil; node = node.GetParent() {
		switch n := node.(type) {
		case parser.IExpressionContext:
			// A result converts after the operator applies.
			if _, ok := n.GetParent().(parser.IReturnStatementContext); ok {
				return types.Type{}
			}
			if target, ok := ctx.Conversions[n]; ok {
				return target.Unwrap()
			}
		case parser.IUnaryExpressionContext, parser.IPrimaryExpressionContext,
			parser.IExpressionListContext, parser.ISeriesLiteralContext:
		default:
			if n.GetChildCount() != 1 {
				return types.Type{}
			}
		}
	}
	return types.Type{}
}

// hasUnit reports whether node is a literal with a unit, also in parentheses.
func hasUnit(node antlr.Tree) bool {
	switch n := node.(type) {
	case parser.INumericLiteralContext:
		return n.IDENTIFIER() != nil
	case parser.IPrimaryExpressionContext:
		if n.LPAREN() != nil {
			return hasUnit(n.Expression())
		}
	}
	return node.GetChildCount() == 1 && hasUnit(node.GetChild(0))
}

// isInteger reports whether operand is an integer literal without a unit.
func isInteger(operand parser.IUnaryExpressionContext) bool {
	if operand.MINUS() != nil {
		return false
	}
	lit := parser.GetLiteralNode(operand)
	if lit == nil || lit.NumericLiteral() == nil {
		return false
	}
	number := lit.NumericLiteral()
	return number.INTEGER_LITERAL() != nil && number.IDENTIFIER() == nil
}

// signedNote returns how to negate a value of the unsigned type t.
func signedNote(t types.Type) string {
	elem := t.Unwrap()
	signed := widerSigned(elem)
	if t.Kind == types.KindSeries {
		return "a series has no cast: negate each element as a signed type, such as -" +
			signed.String() + "(x[i])"
	}
	note := "negate the value as a signed type, such as -" + signed.String() + "(x)"
	if elem.Density() == signed.Density() {
		note += ", if it is at most 9223372036854775807"
	}
	return note
}

// widerSigned returns the smallest signed type that holds each value of the unsigned
// type t, or i64 for a u64. It keeps the unit of t.
func widerSigned(t types.Type) types.Type {
	signed := types.I64()
	switch t.Density() {
	case 1:
		signed = types.I16()
	case 2:
		signed = types.I32()
	}
	signed.Unit = t.Unit
	return signed
}
