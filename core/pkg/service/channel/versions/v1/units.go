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
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/constraints"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
)

// dropUnit takes the unit off each product, quotient, and power of src that had none
// in a v0.62 Core, so that it keeps its number when math gives a unit. It also takes
// the unit off each operand of a sum or a remainder that a v0.62 Core read as a bare
// number, and off each value that flows into a derivative. It returns the analysis of
// the new text, or false for a text that does not parse.
func (c Casts) dropUnit(ctx context.Context, s Source) (Source, Analysis, bool, error) {
	a, ok, err := c.analyze(ctx, s)
	for _, write := range []func(*unitWriter) []text.Edit{
		(*unitWriter).compounds, (*unitWriter).casts, (*unitWriter).rates,
	} {
		if err != nil || !ok {
			break
		}
		w := &unitWriter{Analysis: a, renames: c.Renames}
		w.castWriter = newCastWriter(s.Text, a.Shift, castSharing{})
		if edits := write(w); len(edits) > 0 {
			s.Text = text.Rewrite(s.Text, edits)
			a, ok, err = c.analyze(ctx, s)
		}
	}
	if err != nil {
		return Source{}, Analysis{}, false, err
	}
	return s, a, ok, nil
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
	renames *Renames
	// solved binds the type variables of the text by the rule of a v0.62 Core.
	solved *constraints.System
	// expr holds the types of the nodes of one value before solved binds them.
	expr acontext.Context[parser.IExpressionContext]
	// refused is true when a v0.62 Core refused the text for units that do not fit.
	refused bool
	// number is the type of a cast around only literals, which take it, or invalid.
	number types.Type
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
	unit *types.Unit
	// typed is false for a value that took no type, such as a returned one.
	typed bool
	// cut means that a cast now takes the unit off, so the text must hold it.
	cut bool
	// bare means that a cast in the text takes the unit off the value.
	bare bool
}

// casts returns the edits that take the unit off each operator that had none in a v0.62
// Core, and off each operand that it read as a bare number.
func (w *unitWriter) casts() []text.Edit {
	// It knows no literals, so each takes the unit that it meets, as in a v0.62 Core.
	w.solved = constraints.New()
	w.solved.LateUnits = true
	for _, c := range w.ctx.Constraints.Constraints {
		if w.solved.UnifyConstraint(c) != nil {
			break // A v0.62 Core refused the text too.
		}
	}
	w.refused = lo.ContainsBy(*w.Diagnostics, func(d diagnostics.Diagnostic) bool {
		return d.Code == codes.DimensionMismatch.Code
	})
	for node := range w.ctx.TypeMap {
		if value, ok := node.(parser.IExpressionContext); ok {
			w.value(value)
		}
	}
	// The outer of two wraps opens first. Around the same text, it was added last.
	slices.Reverse(w.wraps)
	slices.SortStableFunc(w.wraps, func(a, b wrap) int {
		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.end, a.end))
	})
	edits := make([]text.Edit, 0, 2*len(w.wraps))
	for _, o := range w.wraps {
		edits = append(edits,
			text.Edit{Start: o.start, End: o.start, Text: o.open},
			text.Edit{Start: o.end, End: o.end, Text: o.shut})
	}
	return joined(edits)
}

// value adds the wraps of node, unless it is a part of another value.
func (w *unitWriter) value(node parser.IExpressionContext) {
	start := node.GetStart()
	scope := symbol.ScopeAt(w.Scope, start.GetLine(), start.GetColumn())
	w.expr = acontext.NewRoot(w.ctx, node, scope).WithConfig(w.ctx.Config)
	atypes.InferFromExpression(w.expr)
	w.number = types.Type{}
	in := hint{unit: w.taken(node, nil), typed: true}
	switch p := node.GetParent().(type) {
	case parser.IPrimaryExpressionContext, parser.IExpressionListContext:
		return
	case nil, parser.IReturnStatementContext, parser.IFlowNodeContext:
		in = hint{}
	case parser.IAssignmentContext:
		_, to := w.compound(p)
		in.unit = w.taken(node, to)
	case interface{ Type_() parser.ITypeContext }:
		to, err := atypes.InferFromTypeContext(p.Type_())
		if err != nil || !to.IsValid() {
			break
		}
		to = to.Unwrap()
		_, cast := p.(parser.ITypeCastContext)
		in.unit, in.bare = to.Unit, cast && to.Unit == nil
		if to.IsNumeric() && !w.typeOf(node).IsBool() && onlyLiterals(node) {
			w.number = to
		}
	}
	before := len(w.wraps)
	w.read(node, in)
	statement, _ := node.GetParent().(parser.IReturnStatementContext)
	if unit := w.ctx.TypeMap[statement].Unit; unit != nil && len(w.wraps) > before {
		// A literal that a calculation returns has its unit. A cast now takes it off.
		w.cast(node, node, unit)
	}
}

// taken returns the unit that node had in the analysis of a v0.62 Core, or the unit in
// which it met a value in left.
func (w *unitWriter) taken(node antlr.ParserRuleContext, left *types.Unit) *types.Unit {
	unit := w.solved.ApplySubstitutions(w.expr.TypeMap[node]).Unwrap().Unit
	if types.UnitsIncompatible(left, unit) {
		return left
	}
	return types.CommonUnit(left, unit)
}

// held returns the unit that node has in the new text. A sum there keeps the unit of
// its first operands, because drop takes off each later one that does not fit.
func (w *unitWriter) held(node antlr.ParserRuleContext) *types.Unit {
	operands := children[antlr.ParserRuleContext](node)
	_, sum := node.(parser.IAdditiveExpressionContext)
	if len(operands) != 1 && !sum {
		return w.unit(node)
	}
	var unit *types.Unit
	for _, operand := range operands {
		if next := w.held(operand); !types.UnitsIncompatible(unit, next) {
			unit = types.CommonUnit(unit, next)
		}
	}
	return lo.CoalesceOrEmpty(unit, w.unit(node))
}

// read adds the wraps of node, in the order in which a v0.62 Core compiled it.
func (w *unitWriter) read(node antlr.ParserRuleContext, in hint) {
	switch n := node.(type) {
	case parser.IMultiplicativeExpressionContext, parser.IAdditiveExpressionContext,
		parser.IRelationalExpressionContext, parser.IEqualityExpressionContext:
		if n.GetChildCount() > 1 {
			w.chain(node, in)
			return
		}
	case parser.IUnaryExpressionContext:
		if power := n.PowerExpression(); power != nil && power.CARET() != nil {
			base := atypes.InferPostfix(w.expr.Child(power.PostfixExpression()))
			base = w.ctx.Constraints.ApplySubstitutions(base)
			if base.Unwrap().Unit != nil && !in.bare {
				w.cast(n, n, nil)
			}
			in.cut, in.bare = true, false
		}
	case parser.ILiteralContext:
		if in.cut && n.NumericLiteral() != nil &&
			types.UnitsConvertible(w.unit(n), in.unit) {
			w.cast(n, n, in.unit)
		}
	case parser.ITypeCastContext, parser.IFunctionCallSuffixContext,
		parser.IIndexOrSliceContext:
		// Each value in it has a hint of its own.
		return
	}
	for _, child := range children[antlr.ParserRuleContext](node) {
		w.read(child, in)
	}
}

// children returns each child of node that is a T.
func children[T any](node antlr.Tree) []T {
	return lo.FilterMap(node.GetChildren(), func(c antlr.Tree, _ int) (T, bool) {
		t, ok := c.(T)
		return t, ok
	})
}

// chain adds a wrap for each operator of n that had no unit in a v0.62 Core, and for
// each operand that it read as a bare number. A literal that starts n had the unit of
// n, which a cast takes away: for `2ft * w * h` with w and h in m, 2ft was 0.6096m.
func (w *unitWriter) chain(n antlr.ParserRuleContext, in hint) {
	operands := children[antlr.ParserRuleContext](n)
	first, start := operands[0], hint{}
	if w.typeOf(n).Unwrap().Kind != types.KindBool && (in.typed || !onlyLiterals(n)) {
		start = hint{unit: w.taken(n, nil), typed: true}
	}
	left, held := w.unit(first), w.held(first)
	series := w.typeOf(first).Kind == types.KindSeries
	if parser.GetLiteralNode(first) != nil && types.UnitsConvertible(left, start.unit) {
		left, held = start.unit, start.unit
	}
	var plain []antlr.ParserRuleContext
	for i, operator := range children[antlr.TerminalNode](n) {
		op, operand := operator.GetText(), operands[i+1]
		next := hint{unit: w.taken(operand, left), typed: true}
		w.read(operand, next)
		product, sum := op == "*" || op == "/", op == "+" || op == "-"
		a, b := left, w.unit(operand)
		if sum && !series && b == nil && in.unit != nil &&
			types.UnitsConvertible(left, next.unit) && next.unit.Equal(*in.unit) {
			// An operand with no unit still gave the sum the unit that they met in.
			w.cast(n, operands[i], next.unit)
			a = next.unit
		}
		series = series || w.typeOf(operand).Kind == types.KindSeries
		if !product && !w.refused && types.UnitsIncompatible(a, b) {
			w.drop(operand)
			continue
		}
		if !product || b == nil || a == nil && op == "*" {
			// A whole number that starts n lost its fraction in the unit of operand.
			start.cut = start.cut || a == nil && b != nil &&
				types.Concrete(w.typeOf(n).Unwrap()).IsInteger()
			left = types.CommonUnit(a, b)
			held = types.CommonUnit(held, w.held(operand))
			continue
		}
		_, from := types.OperatorUnit(op, held, w.held(operand))
		left, held = nil, nil
		if from != nil && !series {
			// The operator converts here, so a cast of its result is too late.
			w.cast(operand, operand, nil)
			plain = append(plain, operands[i])
			start.cut = true
			continue
		}
		same := a != nil && !types.UnitsIncompatible(a, b)
		if op == "/" && same || !series && in.bare && i == len(operands)-2 {
			continue
		}
		start.cut = true
		switch {
		case !series:
			w.cast(n, operand, nil)
		case same:
			w.divide(operands[i], operand, next.unit, next.unit)
		default:
			w.divide(operands[i], operand, a, b)
		}
	}
	w.read(first, start)
	for _, last := range plain {
		w.cast(n, last, nil)
	}
}

// drop adds the wrap that takes the unit off operand. A v0.62 Core took its number
// where the unit did not fit the operands before it.
func (w *unitWriter) drop(operand antlr.ParserRuleContext) {
	if t := w.typeOf(operand); t.Kind == types.KindSeries {
		w.divide(nil, operand, nil, t.Elem.Unit)
		return
	}
	w.cast(operand, operand, nil)
}

// divide adds the wraps that divide the chain that ends with last by 1 in a, unless it
// is nil, and operand by 1 in b. A series has no cast that takes its unit off.
func (w *unitWriter) divide(last, operand antlr.ParserRuleContext, a, b *types.Unit) {
	if a != nil {
		_, end := w.span(last)
		w.wraps = append(w.wraps, wrap{end, end, " / 1" + a.Name, ""})
	}
	start, end := w.span(operand)
	w.wraps = append(w.wraps, wrap{start, end, "(", " / 1" + b.Name + ")"})
}

// cast adds the wrap that casts node, up to the end of its operand last, to unit, or to
// no unit for nil.
func (w *unitWriter) cast(node, last antlr.ParserRuleContext, unit *types.Unit) {
	number := w.number
	if !number.IsValid() {
		number = types.Concrete(w.typeOf(node).Unwrap())
	}
	start, _ := w.span(node)
	_, end := w.span(last)
	open := types.WithUnit(number, unit).String() + "("
	w.wraps = append(w.wraps, wrap{start, end, open, ")"})
}

// rates returns the edits that take the unit off each value that flows into a
// derivative, which gave no unit in a v0.62 Core. A flow from a function has no place
// for a cast, so the value flows through a new function for its type.
func (w *unitWriter) rates() []text.Edit {
	var (
		edits     []text.Edit
		used      = namesIn(w.renames, []Source{{Text: w.src}})
		functions = make(map[string]string)
		end       = len(w.runes)
		solved    = constraints.New()
	)
	// By the rule of today, a literal keeps its unit in a generic function, so that
	// unit reaches the derivative.
	for _, c := range w.ctx.Constraints.Constraints {
		if solved.UnifyConstraint(c) != nil {
			continue // A rate goes into another unit. The edit below takes it off.
		}
	}
	// With the edits, the rate that flows into a second derivative has no unit.
	solved.LateUnits = true
	for _, c := range w.ctx.Constraints.Constraints {
		fn, ok := c.Source.(parser.IFunctionContext)
		if !ok {
			continue
		}
		head, tail := parser.FunctionNameParts(fn)
		callee, err := w.Scope.ResolveCallee(w.ctx, head, tail)
		if err != nil || !lo.ContainsBy(callee.Type.Outputs, func(p types.Param) bool {
			return types.HasUnitOf(p.Type)
		}) {
			continue
		}
		from := types.Concrete(solved.ApplySubstitutions(c.Left))
		if from.Unit == nil {
			continue
		}
		name, ok := functions[from.String()]
		if !ok {
			name = FreeName("no_unit", used.Contains)
			used.Add(name)
			functions[from.String()] = name
			number := types.WithUnit(from, nil).String()
			edits = append(edits, text.Edit{Start: end, End: end, Text: fmt.Sprintf(
				"\nfunc %s() {v %s} %s { return %s(v) }\n", name, from, number, number,
			)})
		}
		at, _ := w.span(fn)
		edits = append(edits, text.Edit{Start: at, End: at, Text: name + "() -> "})
	}
	return joined(edits)
}

// compound returns the operator of a compound assignment and the unit of its target. It
// returns no operator for another assignment, or for a target that is no identifier,
// which a v0.62 Core refused.
func (w *unitWriter) compound(a parser.IAssignmentContext) (string, *types.Unit) {
	if a.CompoundOp() == nil || a.IDENTIFIER() == nil {
		return "", nil
	}
	scope := symbol.ScopeAt(w.Scope, a.GetStart().GetLine(), a.GetStart().GetColumn())
	target, err := scope.Resolve(w.ctx, a.IDENTIFIER().GetText())
	if err != nil {
		return "", nil
	}
	return a.CompoundOp().GetText(), target.Type.Unwrap().Unit
}

// compounds writes `a *= b` as `a = a * b` where a cast has to go around the product. A
// cast of b alone would stop its conversion to the unit of a.
func (w *unitWriter) compounds() []text.Edit {
	var edits []text.Edit
	for node := range w.ctx.TypeMap {
		a, ok := node.GetParent().(parser.IAssignmentContext)
		if !ok || w.unit(node) == nil {
			continue
		}
		op, to := w.compound(a)
		ratio := to != nil && !types.UnitsIncompatible(to, w.unit(node))
		if (op != "*=" || to == nil) && (op != "/=" || ratio) {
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
