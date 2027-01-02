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
	"github.com/synnaxlabs/arc/analyzer/constraints"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
)

// dropUnit takes the unit off each product, quotient, and power of src that had none
// in a v0.62 Core, so that it keeps its number when math gives a unit. It returns the
// analysis of the new text, or false for a text that does not parse.
func (c Casts) dropUnit(ctx context.Context, s Source) (Source, Analysis, bool, error) {
	a, ok, err := c.analyze(ctx, s)
	for _, write := range []func(*unitWriter) []text.Edit{
		(*unitWriter).compounds, (*unitWriter).casts,
	} {
		if err != nil || !ok {
			return s, a, false, err
		}
		w := &unitWriter{Analysis: a}
		w.castWriter = newCastWriter(s.Text, a.Shift, castSharing{})
		if edits := write(w); len(edits) > 0 {
			s.Text = text.Rewrite(s.Text, edits)
			a, ok, err = c.analyze(ctx, s)
		}
	}
	return s, a, ok, err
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
	Analysis
	// solved binds the type variables in open, the types of the nodes of one value
	// before the analysis binds them.
	solved *constraints.System
	open   map[antlr.ParserRuleContext]types.Type
	wraps  []wrap
}

func (w *unitWriter) typeOf(node antlr.ParserRuleContext) types.Type {
	return w.ctx.Constraints.ApplySubstitutions(w.ctx.TypeMap[node])
}

func (w *unitWriter) unit(node antlr.ParserRuleContext) *types.Unit {
	return w.typeOf(node).Unwrap().Unit
}

// wrap writes open before the runes from start to end, and shut after them.
type wrap struct {
	start, end int
	open, shut string
}

// hint is the type in which a v0.62 Core read the literals of a value.
type hint struct {
	// number is the type of a cast that holds only literals. They take it.
	number types.Type
	unit   *types.Unit
	// typed is false for a value that took no type, such as a returned one.
	typed bool
	// cut means that a cast now takes the unit off, so the text must hold it.
	cut bool
	// bare means that a cast in the text takes the unit off the value.
	bare bool
}

// casts returns the edits that take the unit off each operator that had none in a v0.62
// Core.
func (w *unitWriter) casts() []text.Edit {
	w.solved = constraints.New()
	unbound := func(t types.Type) bool {
		return w.solved.ApplySubstitutions(t).Unwrap().Kind == types.KindVariable
	}
	for _, c := range w.ctx.Constraints.Constraints {
		// A type with no unit kept none when a later type in the text had one.
		if unbound(c.Left) || unbound(c.Right) {
			_ = w.solved.UnifyConstraint(c) // It fails for a text that v0.62 refused.
		}
	}
	for node := range w.ctx.TypeMap {
		if value, ok := node.(parser.IExpressionContext); ok {
			w.value(value)
		}
	}
	// A wrap can hold others. The outer one opens first and shuts last.
	slices.SortFunc(w.wraps, func(a, b wrap) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.end, a.end))
	})
	edits := make([]text.Edit, 0, 2*len(w.wraps))
	for _, o := range slices.Backward(w.wraps) {
		edits = append(edits, text.Edit{Start: o.end, End: o.end, Text: o.shut})
	}
	for _, o := range w.wraps {
		edits = append(edits, text.Edit{Start: o.start, End: o.start, Text: o.open})
	}
	return joined(edits)
}

// value adds the wraps of node, unless it is a part of another value.
func (w *unitWriter) value(node parser.IExpressionContext) {
	start := node.GetStart()
	scope := symbol.ScopeAt(w.Scope, start.GetLine(), start.GetColumn())
	ctx := acontext.NewRoot(w.ctx, node, scope).WithConfig(w.ctx.Config)
	atypes.InferFromExpression(ctx)
	w.open = ctx.TypeMap
	in := hint{unit: w.taken(node, nil), typed: true}
	switch p := node.GetParent().(type) {
	case parser.IPrimaryExpressionContext, parser.IExpressionListContext:
		return
	case nil, parser.IReturnStatementContext, parser.IFlowNodeContext:
		in = hint{}
	case interface{ Type_() parser.ITypeContext }:
		if p.Type_() != nil {
			to, _ := atypes.InferFromTypeContext(p.Type_())
			_, cast := p.(parser.ITypeCastContext)
			to = to.Unwrap()
			in.unit, in.bare = to.Unit, cast && to.Unit == nil
			if to.IsNumeric() && onlyLiterals(node) {
				in.number = to
			}
		}
	}
	w.read(node, in)
}

// taken returns the unit that node had in the analysis of a v0.62 Core, or the unit in
// which it met a value in left.
func (w *unitWriter) taken(node antlr.ParserRuleContext, left *types.Unit) *types.Unit {
	unit := w.solved.ApplySubstitutions(w.open[node]).Unwrap().Unit
	if types.UnitsIncompatible(left, unit) {
		return left
	}
	return types.CommonUnit(left, unit)
}

// read adds the wraps of node, in the order in which a v0.62 Core compiled it.
func (w *unitWriter) read(node antlr.Tree, in hint) {
	switch n := node.(type) {
	case parser.IMultiplicativeExpressionContext, parser.IAdditiveExpressionContext,
		parser.IRelationalExpressionContext, parser.IEqualityExpressionContext:
		if n.GetChildCount() > 1 {
			w.chain(n.(antlr.ParserRuleContext), in)
			return
		}
	case parser.IPowerExpressionContext:
		if n.CARET() != nil {
			// The analysis types the base of a power, and the unary around it.
			if w.unit(n.PostfixExpression()) != nil && !in.bare {
				power := n.GetParent().(antlr.ParserRuleContext)
				w.cast(power, power, hint{number: in.number})
			}
			in.cut, in.bare = true, false
			w.read(n.PostfixExpression(), in)
			w.read(n.UnaryExpression(), hint{})
			return
		}
	case parser.ILiteralContext:
		if in.cut && n.NumericLiteral() != nil &&
			types.UnitsConvertible(w.unit(n), in.unit) {
			w.cast(n, n, in)
		}
	case parser.ITypeCastContext, parser.IFunctionCallSuffixContext,
		parser.IIndexOrSliceContext:
		// Each value in it has a hint of its own.
		return
	}
	for _, child := range node.GetChildren() {
		w.read(child, in)
	}
}

// chain adds a wrap for each operator of n that had no unit in a v0.62 Core. A literal
// that starts n had the unit of n, which a cast takes away: for `2ft * w * h` with w
// and h in m, 2ft was 0.6096m.
func (w *unitWriter) chain(n antlr.ParserRuleContext, in hint) {
	first, start := n.GetChild(0).(antlr.ParserRuleContext), hint{}
	if w.typeOf(n).Unwrap().Kind != types.KindBool && (in.typed || !onlyLiterals(n)) {
		start = hint{number: in.number, unit: w.taken(n, nil), typed: true}
	}
	left, series := w.unit(first), w.typeOf(first).Kind == types.KindSeries
	if parser.GetLiteralNode(first) != nil && types.UnitsConvertible(left, start.unit) {
		left = start.unit
	}
	for i := 2; i < n.GetChildCount(); i += 2 {
		operand := n.GetChild(i).(antlr.ParserRuleContext)
		next := hint{number: in.number, unit: w.taken(operand, left), typed: true}
		op, kept := n.GetChild(i-1).(antlr.TerminalNode).GetText(), len(w.wraps)
		w.read(operand, next)
		product := op == "*" || op == "/"
		if !product && !series && len(w.wraps) > kept && in.unit != nil &&
			types.UnitsConvertible(left, next.unit) && next.unit.Equal(*in.unit) {
			// An operand with no unit still gave the sum the unit that they met in.
			w.cast(n, n.GetChild(i-2).(antlr.ParserRuleContext), next)
			left = next.unit
		}
		a, b := left, w.unit(operand)
		series = series || w.typeOf(operand).Kind == types.KindSeries
		if !product || b == nil || a == nil && op == "*" {
			left = types.CommonUnit(a, b)
			continue
		}
		left = nil
		same := a != nil && !types.UnitsIncompatible(a, b)
		if op == "/" && same || !series && in.bare && i == n.GetChildCount()-1 {
			continue
		}
		start.cut = true
		if !series {
			w.cast(n, operand, hint{number: in.number})
			continue
		}
		// A series has no cast, so each operand is divided by 1 in its unit.
		if same {
			a = types.CommonUnit(a, b)
			b = a
		}
		if a != nil {
			_, end := w.span(n.GetChild(i - 2).(antlr.ParserRuleContext))
			w.wraps = append(w.wraps, wrap{end, end, " / 1" + a.Name, ""})
		}
		from, to := w.span(operand)
		w.wraps = append(w.wraps, wrap{from, to, "(", " / 1" + b.Name + ")"})
	}
	w.read(first, start)
}

// cast adds the wrap that casts node, up to the end of its operand last, to the type of
// to. Its own number type is the default.
func (w *unitWriter) cast(node, last antlr.ParserRuleContext, to hint) {
	if !to.number.IsValid() {
		to.number = types.Concrete(w.typeOf(node).Unwrap())
	}
	if to.number.IsNumeric() {
		start, _ := w.span(node)
		_, end := w.span(last)
		open := types.WithUnit(to.number, to.unit).String() + "("
		w.wraps = append(w.wraps, wrap{start, end, open, ")"})
	}
}

// compounds writes `a *= b` as `a = a * b`, which has a place for the cast. A cast of b
// alone would stop its conversion to the unit of a.
func (w *unitWriter) compounds() []text.Edit {
	var edits []text.Edit
	for node := range w.ctx.TypeMap {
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
