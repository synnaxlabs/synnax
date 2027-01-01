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
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
)

// dropUnits takes the unit off each product, quotient, and power of src that had none
// in a v0.62 Core, so that it keeps its number when math gives a unit. It changes one
// place at a time and analyzes the text again, since a change moves the units after it:
// with `a := f64(v * i)`, `a * p_bar` is in bar, as it was, and stays as it is. It
// returns the last analysis. It returns src as it was, and false, when the text does
// not parse or the changes do not end.
func (c Casts) dropUnits(
	ctx context.Context,
	src Source,
) (Source, Analysis, bool, error) {
	given := src
	operators := lo.CountBy([]rune(src.Text), func(r rune) bool {
		return strings.ContainsRune("*/^", r)
	})
	// An operator takes at most two changes: `b *= p` to `b = b * p`, then a cast.
	for range 2*operators + 1 {
		r := Rewriter{Ambient: c.Ambient}
		if c.Modules != nil {
			r.Modules = c.Modules()
		}
		a, ok, err := r.Analyze(ctx, src, names{renames: c.Renames})
		if err != nil || !ok {
			return given, a, false, err
		}
		w := unitWriter{newCastWriter(src.Text, a.Shift, castSharing{}), a.Types}
		// A place inside another one is before it.
		var first []text.Edit
		for node := range a.Types {
			if edits := w.edits(node); len(edits) > 0 && (first == nil || cmp.Or(
				cmp.Compare(edits[len(edits)-1].End, first[len(first)-1].End),
				cmp.Compare(first[0].Start, edits[0].Start),
			) < 0) {
				first = edits
			}
		}
		if first == nil {
			return src, a, true, nil
		}
		src.Text = text.Rewrite(src.Text, first)
	}
	return given, Analysis{}, false, nil
}

// unitWriter writes the edits that take a unit off in one text.
type unitWriter struct {
	castWriter
	types map[antlr.ParserRuleContext]types.Type
}

func (w unitWriter) unit(node antlr.ParserRuleContext) *types.Unit {
	return w.types[node].Unwrap().Unit
}

// edits returns the edits for the first operator of node that needs some, in order.
func (w unitWriter) edits(node antlr.ParserRuleContext) []text.Edit {
	switch n := node.(type) {
	case parser.IMultiplicativeExpressionContext:
		return w.chain(n)
	case parser.IPostfixExpressionContext:
		// The analysis types only the base of a power.
		if w.unit(n) != nil {
			power := n.GetParent().(antlr.ParserRuleContext)
			return w.cast(w.types[n], power, power)
		}
	case parser.IExpressionContext:
		if a, ok := n.GetParent().(parser.IAssignmentContext); ok &&
			a.CompoundOp() != nil && w.unit(n) != nil {
			return w.compound(a)
		}
	}
	return nil
}

// chain returns the edits for the first operator of n that had no unit in a v0.62 Core.
func (w unitWriter) chain(n parser.IMultiplicativeExpressionContext) []text.Edit {
	operands := n.AllUnaryExpression()
	left := w.unit(operands[0])
	series := w.types[operands[0]].Kind == types.KindSeries
	for i, operand := range operands[1:] {
		right := w.unit(operand)
		series = series || w.types[operand].Kind == types.KindSeries
		if right == nil {
			continue
		}
		op := n.GetChild(2*i + 1).(antlr.TerminalNode).GetText()
		same := left != nil && !types.UnitsIncompatible(left, right)
		switch {
		case op == "%", op == "*" && left == nil:
			left = types.CommonUnit(left, right)
		case op == "/" && same:
			left = nil
		case !series:
			return w.cast(w.types[n], n, operand)
		case same:
			left = types.CommonUnit(left, right)
			return w.divide(operands[i], operand, left, left)
		default:
			return w.divide(operands[i], operand, left, right)
		}
	}
	return nil
}

// cast returns the edits that cast node, a value of type t, up to the end of its
// operand last to its number type. It returns nil for a value that a cast already takes
// the unit off.
func (w unitWriter) cast(t types.Type, node, last antlr.ParserRuleContext) []text.Edit {
	number := types.Concrete(t.Unwrap())
	if !number.IsNumeric() || node.GetStop() == last.GetStop() && inCast(node) {
		return nil
	}
	return []text.Edit{
		w.wrap(node, unitless(number))[0], w.wrap(last, unitless(number))[1],
	}
}

// inCast reports whether node is all that a cast with no unit holds.
func inCast(node antlr.Tree) bool {
	for p := node.GetParent(); p != nil; p = p.GetParent() {
		if c, ok := p.(parser.ITypeCastContext); ok {
			return c.Type_().UnitSuffix() == nil
		}
		if _, ok := p.(parser.IPrimaryExpressionContext); !ok && p.GetChildCount() > 1 {
			return false
		}
	}
	return false
}

// divide returns the edits that divide each of two operands by 1 in its unit, where one
// is a series, which has no cast. The first operand ends at the end of left.
func (w unitWriter) divide(
	left, right antlr.ParserRuleContext,
	from, to *types.Unit,
) []text.Edit {
	edits := w.wrap(right, "")
	edits[1].Text = " / 1" + to.Name + ")"
	if from == nil {
		return edits
	}
	_, end := w.span(left)
	return slices.Insert(edits, 0, text.Edit{
		Start: end, End: end, Text: " / 1" + from.Name,
	})
}

// compound writes `a *= b` as `a = a * b`, which has a place for the cast. A cast of b
// alone would stop its conversion to the unit of a.
func (w unitWriter) compound(a parser.IAssignmentContext) []text.Edit {
	op := a.CompoundOp().GetText()
	if op != "*=" && op != "/=" {
		return nil
	}
	start, end := w.span(a)
	at, from := w.span(a.CompoundOp())
	target := strings.TrimSpace(string(w.runes[start:at]))
	value := strings.TrimSpace(string(w.runes[from:end]))
	if parser.GetPrimaryExpression(a.Expression()) == nil {
		value = "(" + value + ")"
	}
	return []text.Edit{{
		Start: start, End: end,
		Text: target + " = " + target + " " + op[:1] + " " + value,
	}}
}
