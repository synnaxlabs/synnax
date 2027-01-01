// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package constant reports integer overflow and integer division by zero in
// expressions made only of integer literals, series of them included.
package constant

import (
	"math/big"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
)

// Check adds a diagnostic for each constant integer operation in ctx.AST, format
// string placeholders included, that overflows its type or divides by zero. It reads
// types from ctx.TypeMap, so run it after type unification. It only reports: the
// runtime computes every value.
func Check[T antlr.ParserRuleContext](ctx context.Context[T]) {
	w := walker{
		diags:      ctx.Diagnostics,
		fmtStrings: ctx.FmtStrings,
		e: evaluator{
			typeMap: ctx.TypeMap,
			results: make(map[antlr.Tree]result),
		},
	}
	w.walk(ctx.AST)
}

type walker struct {
	e          evaluator
	diags      *diagnostics.Diagnostics
	fmtStrings parser.FmtStrings
}

// walk reports each operation that fails on its own operands, once, and descends
// into every subexpression that is not a valid constant.
func (w walker) walk(node antlr.Tree) {
	if term, ok := node.(antlr.TerminalNode); ok {
		for _, seg := range w.fmtStrings[term] {
			if seg.Expr != nil {
				w.walk(seg.Expr)
			}
		}
		return
	}
	r := w.e.eval(node)
	if r.diag != nil {
		w.diags.Add(*r.diag)
		return
	}
	if r.constant() {
		return
	}
	for _, child := range node.GetChildren() {
		w.walk(child)
	}
}

// result is a constant value, a failure, or neither when the expression is not a
// constant integer expression. A series holds one value for each element, and typ is
// the type of an element. diag is set only on the node whose operation failed;
// its ancestors carry failed alone.
type result struct {
	values []*big.Int
	series bool
	typ    types.Type
	diag   *diagnostics.Diagnostic
	failed bool
}

func (r result) constant() bool { return len(r.values) > 0 }

func (r result) scalar() bool { return r.constant() && !r.series }

func scalar(v *big.Int, t types.Type) result {
	return result{values: []*big.Int{v}, typ: t}
}

var propagated = result{failed: true}

type evaluator struct {
	typeMap map[antlr.ParserRuleContext]types.Type
	results map[antlr.Tree]result
}

func (e evaluator) eval(node antlr.Tree) result {
	if r, ok := e.results[node]; ok {
		return r
	}
	r := e.evalNode(node)
	e.results[node] = r
	return r
}

func (e evaluator) evalNode(node antlr.Tree) result {
	switch n := node.(type) {
	case parser.IExpressionContext:
		return e.forward(n.LogicalOrExpression())
	case parser.ILogicalOrExpressionContext:
		return single(e, n.AllLogicalAndExpression())
	case parser.ILogicalAndExpressionContext:
		return single(e, n.AllEqualityExpression())
	case parser.IEqualityExpressionContext:
		return single(e, n.AllRelationalExpression())
	case parser.IRelationalExpressionContext:
		return single(e, n.AllAdditiveExpression())
	case parser.IAdditiveExpressionContext:
		return e.binary(n)
	case parser.IMultiplicativeExpressionContext:
		return e.binary(n)
	case parser.IUnaryExpressionContext:
		return e.unary(n)
	case parser.IPowerExpressionContext:
		return e.power(n)
	case parser.IPostfixExpressionContext:
		if n.GetChildCount() != 1 {
			return result{}
		}
		return e.forward(n.PrimaryExpression())
	case parser.IPrimaryExpressionContext:
		return e.primary(n)
	}
	return result{}
}

// forward evaluates node as the value of its parent, so a failure in node does not
// fail the parent a second time.
func (e evaluator) forward(node antlr.Tree) result {
	r := e.eval(node)
	if r.failed {
		return propagated
	}
	return r
}

// single evaluates the only operand of an operator level. A comparison or logical
// operation is not a constant integer expression.
func single[N antlr.Tree](e evaluator, operands []N) result {
	if len(operands) != 1 {
		return result{}
	}
	return e.forward(operands[0])
}

func (e evaluator) binary(node antlr.ParserRuleContext) result {
	var (
		operands []result
		ops      []int
		failed   bool
	)
	for _, child := range node.GetChildren() {
		if term, ok := child.(antlr.TerminalNode); ok {
			ops = append(ops, term.GetSymbol().GetTokenType())
			continue
		}
		r := e.eval(child)
		failed = failed || r.failed
		operands = append(operands, r)
	}
	if failed {
		return propagated
	}
	if len(ops) != len(operands)-1 {
		return result{}
	}
	for _, r := range operands {
		if !r.constant() {
			return result{}
		}
	}
	if len(operands) == 1 {
		return operands[0]
	}
	t, ok := e.typeMap[node]
	if t = t.Unwrap(); !ok || !isInteger(t) {
		return result{}
	}
	acc := operands[0]
	acc.typ = t
	for i, op := range ops {
		if acc = apply(node, op, acc, operands[i+1]); !acc.constant() {
			return acc
		}
	}
	return acc
}

// apply returns lhs op rhs in the type of lhs. A scalar applies to each element of a
// series. Expression analysis reports two series of different lengths, which are not a
// constant here.
func apply(node antlr.ParserRuleContext, op int, lhs, rhs result) result {
	if lhs.series && rhs.series && len(lhs.values) != len(rhs.values) {
		return result{}
	}
	out := result{
		values: make([]*big.Int, max(len(lhs.values), len(rhs.values))),
		series: lhs.series || rhs.series,
		typ:    lhs.typ,
	}
	for i := range out.values {
		// A scalar has one value, which each element uses.
		a, b := lhs.values[i%len(lhs.values)], rhs.values[i%len(rhs.values)]
		v := new(big.Int)
		switch op {
		case parser.ArcParserPLUS:
			v.Add(a, b)
		case parser.ArcParserMINUS:
			v.Sub(a, b)
		case parser.ArcParserSTAR:
			v.Mul(a, b)
		case parser.ArcParserSLASH, parser.ArcParserPERCENT:
			if b.Sign() == 0 {
				return divisionByZero(node, op)
			}
			if op == parser.ArcParserSLASH {
				v.Quo(a, b)
			} else {
				v.Rem(a, b)
			}
		}
		if !fits(v, out.typ) {
			return overflow(node, v.String(), out.typ)
		}
		out.values[i] = v
	}
	return out
}

func (e evaluator) unary(node parser.IUnaryExpressionContext) result {
	if power := node.PowerExpression(); power != nil {
		return e.forward(power)
	}
	operand := node.UnaryExpression()
	// A negated literal is one signed literal, so the minimum of each type fits.
	if node.MINUS() != nil && operand.UnaryExpression() == nil {
		if lit := parser.GetLiteralNode(operand); lit != nil &&
			lit.SeriesLiteral() == nil {
			return e.literal(node, lit, true)
		}
	}
	inner := e.eval(operand)
	if inner.failed {
		return propagated
	}
	if !inner.constant() || node.MINUS() == nil {
		return result{}
	}
	// Analysis rejects the operator itself for an unsigned series.
	if inner.series && inner.typ.IsUnsignedInteger() {
		return propagated
	}
	negated := result{
		values: make([]*big.Int, len(inner.values)),
		series: inner.series,
		typ:    inner.typ,
	}
	for i, value := range inner.values {
		v := new(big.Int).Neg(value)
		if !fits(v, inner.typ) {
			return overflow(node, v.String(), inner.typ)
		}
		negated.values[i] = v
	}
	return negated
}

// maxExponent bounds the exponents evaluated exactly. A base of magnitude two or more
// raised past it overflows every integer type.
const maxExponent = 64

func (e evaluator) power(node parser.IPowerExpressionContext) result {
	if node.CARET() == nil {
		return e.forward(node.PostfixExpression())
	}
	base, exp := e.eval(node.PostfixExpression()), e.eval(node.UnaryExpression())
	if base.failed || exp.failed {
		return propagated
	}
	if !base.scalar() || !exp.scalar() || exp.values[0].Sign() < 0 {
		return result{}
	}
	b, n := base.values[0], exp.values[0]
	if new(big.Int).Abs(b).Cmp(big.NewInt(1)) > 0 &&
		n.Cmp(big.NewInt(maxExponent)) > 0 {
		return overflow(node, b.String()+"^"+n.String(), base.typ)
	}
	v := new(big.Int).Exp(b, n, nil)
	if !fits(v, base.typ) {
		return overflow(node, v.String(), base.typ)
	}
	return scalar(v, base.typ)
}

func (e evaluator) primary(node parser.IPrimaryExpressionContext) result {
	if expr := node.Expression(); expr != nil {
		return e.forward(expr)
	}
	if cast := node.TypeCast(); cast != nil {
		return e.cast(cast)
	}
	if lit := node.Literal(); lit != nil {
		if series := lit.SeriesLiteral(); series != nil {
			return e.series(series)
		}
		return e.literal(lit, lit, false)
	}
	return result{}
}

// series evaluates a series literal whose elements are all constants.
func (e evaluator) series(node parser.ISeriesLiteralContext) result {
	t, ok := e.typeMap[node]
	if t = t.Unwrap(); !ok || !isInteger(t) || node.ExpressionList() == nil {
		return result{}
	}
	elems := node.ExpressionList().AllExpression()
	out := result{values: make([]*big.Int, len(elems)), series: true, typ: t}
	failed := false
	for i, elem := range elems {
		r := e.eval(elem)
		failed = failed || r.failed
		if r.scalar() {
			out.values[i] = r.values[0]
		} else if !r.failed {
			return result{}
		}
	}
	if failed {
		return propagated
	}
	return out
}

// cast passes an inner constant through a cast only when the target type holds it
// unchanged. Other casts convert at runtime and end the constant expression. A bare
// literal that fits the target type is read as that type, as the runtime does.
func (e evaluator) cast(node parser.ITypeCastContext) result {
	expr := node.Expression()
	t, err := atypes.InferFromTypeContext(node.Type_())
	integer := err == nil && isInteger(t)
	if lit, negate, ok := signedLiteral(expr); integer && ok {
		if v, ok := literalValue(lit, negate); ok && fits(v, t) {
			return scalar(v, t)
		}
	}
	inner := e.eval(expr)
	if !integer || !inner.scalar() || !fits(inner.values[0], t) {
		return result{failed: inner.failed}
	}
	return scalar(inner.values[0], t)
}

// signedLiteral returns the literal of expr when expr is a literal or a literal with
// one minus sign, and whether the sign is present.
func signedLiteral(
	expr parser.IExpressionContext,
) (lit parser.ILiteralContext, negate, ok bool) {
	lit = parser.GetLiteral(expr)
	if lit == nil {
		return nil, false, false
	}
	switch expr.GetText() {
	case lit.GetText():
		return lit, false, true
	case "-" + lit.GetText():
		return lit, true, true
	}
	return nil, false, false
}

// literal evaluates lit, negated when negate is true, and reports an overflow at node.
func (e evaluator) literal(
	node antlr.ParserRuleContext,
	lit parser.ILiteralContext,
	negate bool,
) result {
	t, ok := e.typeMap[lit]
	if !ok || !isInteger(t) {
		return result{}
	}
	v, ok := literalValue(lit, negate)
	if !ok {
		return result{}
	}
	if !fits(v, t) {
		return overflow(node, v.String(), t)
	}
	return scalar(v, t)
}

// literalValue returns the value of an integer literal without a unit.
func literalValue(lit parser.ILiteralContext, negate bool) (*big.Int, bool) {
	num := lit.NumericLiteral()
	if num == nil || num.INTEGER_LITERAL() == nil || num.IDENTIFIER() != nil {
		return nil, false
	}
	v, ok := new(big.Int).SetString(num.INTEGER_LITERAL().GetText(), 10)
	if !ok {
		return nil, false
	}
	if (num.MINUS() != nil) != negate {
		v.Neg(v)
	}
	return v, true
}

func isInteger(t types.Type) bool {
	return t.IsSignedInteger() || t.IsUnsignedInteger()
}

// fits reports whether v is in the range of the integer type t.
func fits(v *big.Int, t types.Type) bool {
	bits := uint(t.Density() * 8)
	lo, hi := new(big.Int), new(big.Int).Lsh(big.NewInt(1), bits)
	if t.IsSignedInteger() {
		hi.Rsh(hi, 1)
		lo.Neg(hi)
	}
	hi.Sub(hi, big.NewInt(1))
	return v.Cmp(lo) >= 0 && v.Cmp(hi) <= 0
}

func overflow(node antlr.ParserRuleContext, value string, t types.Type) result {
	d := codes.ConstantOverflow.Atf(node, "%s overflows %s", value, t)
	return result{diag: &d, failed: true}
}

func divisionByZero(node antlr.ParserRuleContext, op int) result {
	name := "division"
	if op == parser.ArcParserPERCENT {
		name = "modulo"
	}
	d := codes.DivisionByZero.Atf(node, "integer %s by zero", name)
	return result{diag: &d, failed: true}
}
