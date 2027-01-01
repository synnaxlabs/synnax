// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"cmp"
	"context"
	"slices"
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
)

// dropUnits takes the unit off each product, quotient, and power of src that had none
// in a v0.62 Core, so that it keeps its number when math gives a unit. It returns the
// analysis of the new text, or false for a text that does not parse.
func (c Casts) dropUnits(
	ctx context.Context,
	src Source,
) (Source, Analysis, bool, error) {
	a, ok, err := c.analyze(ctx, src)
	for _, write := range []func(unitWriter) []text.Edit{
		unitWriter.compounds, unitWriter.casts,
	} {
		if err != nil || !ok {
			return src, a, false, err
		}
		w := unitWriter{newCastWriter(src.Text, a.Shift, castSharing{}), a.Types}
		if edits := write(w); len(edits) > 0 {
			src.Text = text.Rewrite(src.Text, edits)
			a, ok, err = c.analyze(ctx, src)
		}
	}
	return src, a, ok, err
}

func (c Casts) analyze(ctx context.Context, src Source) (Analysis, bool, error) {
	r := Rewriter{Ambient: c.Ambient}
	if c.Modules != nil {
		r.Modules = c.Modules()
	}
	return r.Analyze(ctx, src, names{renames: c.Renames})
}

// unitWriter writes the edits that take a unit off in one text.
type unitWriter struct {
	castWriter
	types map[antlr.ParserRuleContext]types.Type
}

func (w unitWriter) unit(node antlr.Tree) *types.Unit {
	rule, _ := node.(antlr.ParserRuleContext)
	return w.types[rule].Unwrap().Unit
}

// wrap writes open before the runes from start to end, and shut after them.
type wrap struct {
	start, end int
	open, shut string
}

// casts returns the edits that take the unit off each operator that had none in a v0.62
// Core.
func (w unitWriter) casts() []text.Edit {
	var wraps []wrap
	for node := range w.types {
		switch n := node.(type) {
		case parser.IMultiplicativeExpressionContext, parser.IAdditiveExpressionContext,
			parser.IRelationalExpressionContext, parser.IEqualityExpressionContext:
			wraps = append(wraps, w.chain(n)...)
		case parser.IPostfixExpressionContext:
			// The analysis types only the base of a power.
			if w.unit(n) != nil {
				power := n.GetParent().(antlr.ParserRuleContext)
				wraps = append(wraps, w.cast(w.types[n], power, power)...)
			}
		}
	}
	// A wrap can hold others. The outer one opens first and shuts last.
	slices.SortFunc(wraps, func(a, b wrap) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.end, a.end))
	})
	edits := make([]text.Edit, 0, 2*len(wraps))
	for _, w := range slices.Backward(wraps) {
		edits = append(edits, text.Edit{Start: w.end, End: w.end, Text: w.shut})
	}
	for _, w := range wraps {
		edits = append(edits, text.Edit{Start: w.start, End: w.start, Text: w.open})
	}
	return joined(edits)
}

// chain returns a wrap for each operator of n that had no unit in a v0.62 Core, and for
// each literal of n that it read in the unit of the text around it, which a cast takes
// away: for `2ft * w * h` with w and h in m, 2ft was 0.6096m.
func (w unitWriter) chain(n antlr.ParserRuleContext) []wrap {
	var wraps []wrap
	first := n.GetChild(0).(antlr.ParserRuleContext)
	literal, base := literalIn(first)
	left, series := w.unit(first), w.types[first].Kind == types.KindSeries
	if literal != nil && types.UnitsConvertible(left, w.unit(n)) {
		left = w.unit(n)
	}
	for i := 2; i < n.GetChildCount(); i += 2 {
		operand := n.GetChild(i).(antlr.ParserRuleContext)
		right := w.unit(operand)
		series = series || w.types[operand].Kind == types.KindSeries
		op := n.GetChild(i - 1).(antlr.TerminalNode).GetText()
		same := left != nil && right != nil && !types.UnitsIncompatible(left, right)
		unit := unitBefore(op, left, right)
		if lit, ok := literalIn(operand); ok {
			wraps = append(wraps, w.read(lit, operand, cmp.Or(left, w.around(n)))...)
		}
		switch {
		case right == nil, unit != nil, op == "/" && same:
		case !series:
			wraps = append(wraps, w.cast(w.types[n], n, operand)...)
		default:
			// A series has no cast, so each operand is divided by 1 in its unit.
			if same {
				left = types.CommonUnit(left, right)
				right = left
			}
			if left != nil {
				_, end := w.span(n.GetChild(i - 2).(antlr.ParserRuleContext))
				wraps = append(wraps, wrap{end, end, " / 1" + left.Name, ""})
			}
			start, end := w.span(operand)
			wraps = append(wraps, wrap{start, end, "(", " / 1" + right.Name + ")"})
		}
		left = unit
	}
	unit := w.unit(n)
	// A chain of only literals took the unit around it, as in `d * (1ft ^ 2 / 4)`.
	if base && unit == nil && n.GetChildCount() > 1 && onlyLiterals(n) {
		unit = w.around(n)
	}
	if base || len(wraps) > 0 {
		wraps = append(wraps, w.read(literal, first, unit)...)
	}
	return wraps
}

// around returns the unit of the first operand that is not only literals, in n or in
// the nearest chain around it. Another argument of the same call is no operand.
func (w unitWriter) around(n antlr.Tree) *types.Unit {
	for onlyLiterals(n) && n.GetParent() != nil {
		n = n.GetParent()
	}
	operand, _ := lo.Find(n.GetChildren(), func(child antlr.Tree) bool {
		_, whole := child.(parser.IExpressionContext)
		return !whole && !onlyLiterals(child)
	})
	return w.unit(operand)
}

// unitBefore returns the unit that a op b had in a v0.62 Core.
func unitBefore(op string, a, b *types.Unit) *types.Unit {
	switch {
	case b == nil, op != "*" && op != "/":
		return types.CommonUnit(a, b)
	case a == nil && op == "*":
		return b
	}
	return nil
}

// read returns the wrap that casts literal, in operand, to unit, or nil when it is no
// number in another unit that converts to unit.
func (w unitWriter) read(
	literal parser.ILiteralContext,
	operand antlr.ParserRuleContext,
	unit *types.Unit,
) []wrap {
	if literal == nil || literal.NumericLiteral() == nil ||
		!types.UnitsConvertible(w.unit(literal), unit) {
		return nil
	}
	start, end := w.span(literal)
	number := types.WithUnit(types.Concrete(w.types[operand].Unwrap()), unit)
	return []wrap{{start, end, number.String() + "(", ")"}}
}

// literalIn returns the literal that is all of node, or all of the base of the power
// that is all of node, and whether it is such a base.
func literalIn(node antlr.Tree) (literal parser.ILiteralContext, base bool) {
	switch n := node.(type) {
	case parser.ILiteralContext:
		return n, false
	case parser.IPowerExpressionContext:
		if n.CARET() != nil {
			literal, _ = literalIn(n.PostfixExpression())
			return literal, literal != nil
		}
	case parser.IUnaryExpressionContext:
		if n.UnaryExpression() != nil {
			return literalIn(n.UnaryExpression())
		}
	case parser.IPrimaryExpressionContext:
		if n.LPAREN() != nil {
			return literalIn(n.Expression())
		}
	}
	if node.GetChildCount() != 1 {
		return nil, false
	}
	return literalIn(node.GetChild(0))
}

// cast returns the wrap that casts node, a value of type t, up to the end of its
// operand last to its number type. It returns nil for a value that a cast already takes
// the unit off.
func (w unitWriter) cast(t types.Type, node, last antlr.ParserRuleContext) []wrap {
	number := types.Concrete(t.Unwrap())
	if outer, all := castAround(node); outer != nil {
		if all && node.GetStop() == last.GetStop() &&
			outer.Type_().UnitSuffix() == nil {
			return nil
		}
		// The compiler reads the literals of a cast in the type of the cast, so
		// f64(1 / 2s) is 0.5.
		to, err := atypes.InferFromTypeContext(outer.Type_())
		if err == nil && to.Unwrap().IsNumeric() && onlyLiterals(outer.Expression()) &&
			w.types[outer.Expression()].Unwrap().Kind != types.KindBool {
			number = to.Unwrap()
		}
	}
	if !number.IsNumeric() {
		return nil
	}
	start, _ := w.span(node)
	_, end := w.span(last)
	return []wrap{{start, end, unitless(number) + "(", ")"}}
}

// castAround returns the innermost cast that holds node, or nil for none, and whether
// node is all that it holds.
func castAround(node antlr.Tree) (cast parser.ITypeCastContext, all bool) {
	all = true
	for p := node.GetParent(); p != nil; p = p.GetParent() {
		if c, ok := p.(parser.ITypeCastContext); ok {
			return c, all
		}
		if _, ok := p.(parser.IPrimaryExpressionContext); !ok && p.GetChildCount() > 1 {
			all = false
		}
	}
	return nil, false
}

// compounds writes `a *= b` as `a = a * b`, which has a place for the cast. A cast of b
// alone would stop its conversion to the unit of a.
func (w unitWriter) compounds() []text.Edit {
	var edits []text.Edit
	for node := range w.types {
		a, ok := node.GetParent().(parser.IAssignmentContext)
		if !ok || a.CompoundOp() == nil || w.unit(node) == nil {
			continue
		}
		op := a.CompoundOp().GetText()
		if op != "*=" && op != "/=" {
			continue
		}
		start, _ := w.span(a)
		end := start + utf8.RuneCountInString(a.IDENTIFIER().GetText())
		if index := a.IndexOrSlice(); index != nil {
			_, end = w.span(index)
		}
		at, from := w.span(a.CompoundOp())
		operator := "= " + string(w.runes[start:end]) + " " + op[:1]
		edits = append(edits, text.Edit{Start: at, End: from, Text: operator})
		if parser.GetPrimaryExpression(a.Expression()) == nil {
			edits = append(edits, w.wrap(node, "")...)
		}
	}
	return edits
}
