// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package constant reports integer overflow and integer division by zero in
// expressions made only of integer literals, series of them included. It also warns of
// a known value with a unit that does not fit its type.
package constant

import (
	"math"
	"math/big"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
)

// Check adds a diagnostic for each constant integer operation in nodes, format string
// placeholders included, that overflows its type or divides by zero. It warns of each
// write in ctx.Values that overflows when its unit converts, and takes the writes from
// there, so nodes must hold the whole program. It reads types from ctx.TypeMap, so run
// it after type unification. It only reports: the runtime computes every value.
func Check[T antlr.ParserRuleContext](ctx context.Context[T], nodes ...antlr.Tree) {
	w := walker{
		diags:      ctx.Diagnostics,
		fmtStrings: ctx.FmtStrings,
		e: evaluator{
			typeMap: ctx.TypeMap,
			values:  ctx.Values,
			results: make(map[antlr.Tree]result),
		},
	}
	for _, node := range nodes {
		w.walk(node)
	}
	reported := make(set.Set[antlr.Tree])
	for _, write := range ctx.Values.Writes {
		if reported.Contains(write.AST) {
			continue
		}
		reported.Add(write.AST)
		write.Source = ctx.Constraints.ApplySubstitutions(write.Source)
		write.Target = ctx.Constraints.ApplySubstitutions(write.Target)
		w.checkWrite(write)
	}
	ctx.Values.Writes = nil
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

// checkWrite warns when the value of write overflows its target in the unit of the
// target, or when the value is not known and each value except 0 overflows. It checks
// each element of a series literal.
func (w walker) checkWrite(write context.UnitWrite) {
	source, target := write.Source.Unwrap(), write.Target.Unwrap()
	if !isInteger(target) {
		return
	}
	known := write.Expr != nil
	if elems := elements(write.Expr); elems != nil {
		for _, elem := range elems {
			known = w.checkValue(elem, elem, target) && known
		}
	} else if known {
		known = w.checkValue(write.AST, write.Expr, target)
	}
	if known || fits(convert(big.NewInt(1), source.Unit, target.Unit), target) {
		return
	}
	w.diags.Add(codes.UnitPrecisionLoss.Atf(
		write.AST,
		"each value in %s except 0 overflows %s in %s",
		source.Unit.Name, kindOf(target), target.Unit.Name,
	))
}

// checkValue warns at node when expr has a known value that overflows target in the
// unit of target. It returns false when the value is not known.
func (w walker) checkValue(
	node antlr.ParserRuleContext,
	expr parser.IExpressionContext,
	target types.Type,
) bool {
	// A literal that does not fit is an error, from analysis or from the compiler.
	if parser.IsLiteral(expr) && parser.GetLiteral(expr).SeriesLiteral() == nil {
		return true
	}
	r := w.e.eval(expr)
	if r.failed {
		return true
	}
	if !r.constant() || !types.UnitsConvertible(r.typ.Unit, target.Unit) {
		return false
	}
	if r = in(node, r, target); r.diag != nil {
		w.diags.Add(*r.diag)
	}
	return true
}

// elements returns the elements of expr, which can be nil, when it is a series literal.
func elements(expr parser.IExpressionContext) []parser.IExpressionContext {
	if expr == nil || !parser.IsLiteral(expr) || parser.IsNegatedLiteral(expr) {
		return nil
	}
	series := parser.GetLiteral(expr).SeriesLiteral()
	if series == nil || series.ExpressionList() == nil {
		return nil
	}
	return series.ExpressionList().AllExpression()
}

// result is a constant value, a failure, or neither when the expression is not a
// constant integer expression. A series holds one value for each element, and typ is
// the type of an element, with the unit of the value. measured is set when a part of
// the value is a literal with a unit or converts to another unit, and variable when a
// part comes from a variable. diag is set only on the node whose operation failed; its
// ancestors carry failed alone.
type result struct {
	values   []*big.Int
	series   bool
	measured bool
	variable bool
	typ      types.Type
	diag     *diagnostics.Diagnostic
	failed   bool
}

func (r result) constant() bool { return len(r.values) > 0 }

func (r result) scalar() bool { return r.constant() && !r.series }

func scalar(v *big.Int, t types.Type) result {
	return result{values: []*big.Int{v}, typ: t}
}

// with returns r with the origins of its value and of each of parts.
func (r result) with(parts ...result) result {
	for _, part := range parts {
		r.measured = r.measured || part.measured
		r.variable = r.variable || part.variable
	}
	return r
}

// overflow returns the result of an operation at node on r that gives the value v,
// which does not fit. A measured value gets a warning, because a program with one can
// be in use. A variable wraps with no diagnostic.
func (r result) overflow(node antlr.ParserRuleContext, v string) result {
	switch {
	case r.measured:
		d := codes.UnitPrecisionLoss.Atf(
			node, "%s overflows %s", quantity(v, r.typ.Unit), kindOf(r.typ),
		)
		return result{diag: &d, failed: true}
	case r.variable:
		return result{}
	default:
		d := codes.ConstantOverflow.Atf(node, "%s overflows %s", v, r.typ)
		return result{diag: &d, failed: true}
	}
}

func (r result) divisionByZero(node antlr.ParserRuleContext, op int) result {
	if r.measured || r.variable {
		return result{}
	}
	name := "division"
	if op == parser.ArcParserPERCENT {
		name = "modulo"
	}
	d := codes.DivisionByZero.Atf(node, "integer %s by zero", name)
	return result{diag: &d, failed: true}
}

// quantity returns v followed by the name of unit, which can be nil.
func quantity(v string, unit *types.Unit) string {
	if unit == nil {
		return v
	}
	return v + " " + unit.Name
}

// kindOf returns the name of t with no unit.
func kindOf(t types.Type) string { return types.Type{Kind: t.Kind}.String() }

// in returns r, a constant, in the unit and the type of target. A value with no unit
// takes the unit of target.
func in(node antlr.ParserRuleContext, r result, target types.Type) result {
	from := r.typ.Unit
	out := result{
		values: make([]*big.Int, len(r.values)), series: r.series, typ: target,
	}.with(r)
	out.measured = out.measured || types.UnitsConvertible(from, target.Unit)
	for i, v := range r.values {
		out.values[i] = convert(v, from, target.Unit)
		if fits(out.values[i], target) {
			continue
		}
		if from == nil {
			return out.overflow(node, v.String())
		}
		d := codes.UnitPrecisionLoss.Atf(
			node, "%s is %s, which overflows %s",
			quantity(v.String(), from),
			quantity(out.values[i].String(), target.Unit),
			kindOf(target),
		)
		return result{diag: &d, failed: true}
	}
	return out
}

// convert returns v in the unit to, truncated toward zero as the runtime does. It
// returns v when the units do not convert.
func convert(v *big.Int, from, to *types.Unit) *big.Int {
	if !types.UnitsConvertible(from, to) {
		return v
	}
	up, down := types.UnitFactor(from, to), types.UnitFactor(to, from)
	factor := new(big.Rat).SetFloat64(up)
	if up != math.Trunc(up) && down == math.Trunc(down) {
		factor.Inv(new(big.Rat).SetFloat64(down))
	}
	out := new(big.Int).Mul(v, factor.Num())
	return out.Quo(out, factor.Denom())
}

var propagated = result{failed: true}

type evaluator struct {
	typeMap map[antlr.ParserRuleContext]types.Type
	values  *context.Values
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
	t.Unit = acc.typ.Unit
	acc.typ = t
	for i, op := range ops {
		rhs := operands[i+1]
		t.Unit = rhs.typ.Unit
		rhs.typ = t
		if acc = apply(node, op, acc, rhs); !acc.constant() {
			return acc
		}
	}
	return acc
}

// meet returns the unit of lhs op rhs, and both operands in the unit that they meet in.
// ok is false when the unit of the result is not known here.
func meet(op int, lhs, rhs result) (a, b result, unit *types.Unit, ok bool) {
	left, right := lhs.typ.Unit, rhs.typ.Unit
	if left != nil && right != nil {
		if op == parser.ArcParserSTAR || types.UnitsIncompatible(left, right) {
			return lhs, rhs, nil, false
		}
		common := types.CommonUnit(left, right)
		lhs, rhs = rescale(lhs, common), rescale(rhs, common)
		left, right = common, common
	}
	if op == parser.ArcParserSLASH {
		return lhs, rhs, types.QuotientUnit(left, right), true
	}
	return lhs, rhs, types.CommonUnit(left, right), true
}

// rescale returns r in unit, with no check that the values fit the type.
func rescale(r result, unit *types.Unit) result {
	values := make([]*big.Int, len(r.values))
	for i, v := range r.values {
		values[i] = convert(v, r.typ.Unit, unit)
	}
	r.measured = r.measured || types.UnitsConvertible(r.typ.Unit, unit)
	r.values, r.typ.Unit = values, unit
	return r
}

// apply returns lhs op rhs in the type of lhs and the unit that op gives. A scalar
// applies to each element of a series. Expression analysis reports two series of
// different lengths, which are not a constant here.
func apply(node antlr.ParserRuleContext, op int, lhs, rhs result) result {
	if lhs.series && rhs.series && len(lhs.values) != len(rhs.values) {
		return result{}
	}
	lhs, rhs, unit, ok := meet(op, lhs, rhs)
	if !ok {
		return result{}
	}
	out := result{
		values: make([]*big.Int, max(len(lhs.values), len(rhs.values))),
		series: lhs.series || rhs.series,
		typ:    lhs.typ,
	}.with(lhs, rhs)
	out.typ.Unit = unit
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
				return out.divisionByZero(node, op)
			}
			// The runtime divides the operands as they are after they convert.
			for _, operand := range []*big.Int{a, b} {
				if wide := quotientType(lhs.typ); !fits(operand, wide) {
					return result{typ: wide}.with(out).
						overflow(node, operand.String())
				}
			}
			if op == parser.ArcParserSLASH {
				v.Quo(a, b)
			} else {
				v.Rem(a, b)
			}
		}
		if !fits(v, out.typ) {
			return out.overflow(node, v.String())
		}
		out.values[i] = v
	}
	return out
}

// quotientType returns the type that the runtime divides values of type t in.
func quotientType(t types.Type) types.Type {
	if !t.Is64Bit() {
		t.Kind = types.KindI64
	}
	return t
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
	}.with(inner)
	for i, value := range inner.values {
		v := new(big.Int).Neg(value)
		if !fits(v, inner.typ) {
			return negated.overflow(node, v.String())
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
	if !base.scalar() || !exp.scalar() || exp.values[0].Sign() < 0 ||
		base.measured || exp.measured {
		return result{}
	}
	b, n := base.values[0], exp.values[0]
	if new(big.Int).Abs(b).Cmp(big.NewInt(1)) > 0 &&
		n.Cmp(big.NewInt(maxExponent)) > 0 {
		return base.with(exp).overflow(node, b.String()+"^"+n.String())
	}
	v := new(big.Int).Exp(b, n, nil)
	if !fits(v, base.typ) {
		return base.with(exp).overflow(node, v.String())
	}
	return scalar(v, base.typ).with(base, exp)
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
	return e.variable(node)
}

// variable evaluates a read of a variable that has one value, the value of its
// declaration, because nothing assigns it.
func (e evaluator) variable(node parser.IPrimaryExpressionContext) result {
	sym, ok := e.values.Reads[node]
	if !ok || e.values.Assigned.Contains(sym) || !isInteger(sym.Type) {
		return result{}
	}
	decl, ok := sym.AST.(parser.ILocalVariableContext)
	if !ok || decl.Expression() == nil {
		return result{}
	}
	r := e.eval(decl.Expression())
	if !r.scalar() {
		return result{}
	}
	if r = in(node, r, sym.Type); r.failed {
		return result{}
	}
	r.variable = true
	return r
}

// series evaluates a series literal whose elements are all constants. An element that
// does not fit in the unit of the series keeps its own diagnostic, so the walker
// reports each of them.
func (e evaluator) series(node parser.ISeriesLiteralContext) result {
	t, ok := e.typeMap[node]
	if t = t.Unwrap(); !ok || !isInteger(t) || node.ExpressionList() == nil {
		return result{}
	}
	elems := node.ExpressionList().AllExpression()
	out := result{values: make([]*big.Int, len(elems)), series: true, typ: t}
	failed, known := false, true
	for i, elem := range elems {
		r := e.eval(elem)
		if r.scalar() && types.UnitsConvertible(r.typ.Unit, t.Unit) {
			// Analysis reports a literal that does not fit as an error.
			if r = in(elem, r, t); r.failed && !parser.IsLiteral(elem) {
				e.results[elem] = r
			}
		}
		switch {
		case r.failed:
			failed = true
		case r.scalar():
			out.values[i] = r.values[0]
			out = out.with(r)
		default:
			known = false
		}
	}
	if failed {
		return propagated
	}
	if !known {
		return result{}
	}
	return out
}

// cast passes an inner constant through a cast only when the target type holds it
// unchanged, after a conversion to the unit of the target. Other casts convert at
// runtime and end the constant expression. A bare literal that fits the target type is
// read as that type, as the runtime does.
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
	if !integer || !inner.scalar() || types.UnitsIncompatible(inner.typ.Unit, t.Unit) {
		return result{failed: inner.failed}
	}
	v := convert(inner.values[0], inner.typ.Unit, t.Unit)
	if !fits(v, t) {
		return result{}
	}
	out := scalar(v, t).with(inner)
	out.measured = out.measured || types.UnitsConvertible(inner.typ.Unit, t.Unit)
	return out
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
// It does not check a literal with a unit, because the literal can convert before the
// runtime reads it.
func (e evaluator) literal(
	node antlr.ParserRuleContext,
	lit parser.ILiteralContext,
	negate bool,
) result {
	t, ok := e.typeMap[lit]
	if !ok || !isInteger(t) {
		return result{}
	}
	if num := lit.NumericLiteral(); num != nil && num.IDENTIFIER() != nil {
		v, isWhole := number(num, negate)
		unit, isUnit := units.Resolve(num.IDENTIFIER().GetText())
		if !isWhole || !isUnit {
			return result{}
		}
		t.Unit = unit
		return result{values: []*big.Int{v}, typ: t, measured: true}
	}
	t.Unit = nil
	v, ok := literalValue(lit, negate)
	if !ok {
		return result{}
	}
	if !fits(v, t) {
		return result{typ: t}.overflow(node, v.String())
	}
	return scalar(v, t)
}

// literalValue returns the value of an integer literal without a unit.
func literalValue(lit parser.ILiteralContext, negate bool) (*big.Int, bool) {
	num := lit.NumericLiteral()
	if num == nil || num.IDENTIFIER() != nil {
		return nil, false
	}
	return number(num, negate)
}

// number returns the number of an integer literal, without its unit.
func number(num parser.INumericLiteralContext, negate bool) (*big.Int, bool) {
	if num.INTEGER_LITERAL() == nil {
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
