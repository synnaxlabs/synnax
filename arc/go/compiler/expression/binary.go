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
	"math"
	"math/big"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/resolve"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
)

// firstOperandHint keeps an outer hint from retyping a literal-only first operand.
func firstOperandHint[N, T antlr.ParserRuleContext](
	ctx context.Context[N],
	operands []T,
) types.Type {
	if !literalOnly(ctx, operands[0]) {
		if first, ok := ctx.TypeMap[operands[0]]; ok &&
			ctx.Hint.Kind == types.KindSeries && first.Kind == types.KindSeries {
			// The result converts to the unit of the hint. A series literal must not
			// take that unit first, because each number after it would take it too.
			return types.WithUnit(ctx.Hint, first.Elem.Unit)
		}
		return ctx.Hint
	}
	resolved, ok := ctx.TypeMap[ctx.AST]
	if !ok {
		return ctx.Hint
	}
	if resolved.Kind == types.KindVariable ||
		lo.EveryBy(operands[1:], func(op T) bool { return literalOnly(ctx, op) }) {
		hint := ctx.Hint
		if hint.IsNumeric() {
			hint.Unit = resolved.Unit
		}
		return hint
	}
	return resolved
}

// literalOnly reports whether every leaf of node is a numeric literal or a module
// constant.
func literalOnly[N antlr.ParserRuleContext](
	ctx context.Context[N],
	node antlr.Tree,
) bool {
	if prim, ok := node.(parser.IPrimaryExpressionContext); ok {
		return primaryLiteralOnly(ctx, prim)
	}
	for _, child := range node.GetChildren() {
		if _, ok := child.(antlr.TerminalNode); ok {
			continue
		}
		if !literalOnly(ctx, child) {
			return false
		}
	}
	return true
}

func primaryLiteralOnly[N antlr.ParserRuleContext](
	ctx context.Context[N],
	prim parser.IPrimaryExpressionContext,
) bool {
	if lit := prim.Literal(); lit != nil {
		return lit.NumericLiteral() != nil
	}
	if prim.QualifiedIdentifier() != nil {
		sym, err := ctx.Scope.ResolveName(ctx, parser.PrimaryName(prim))
		return err == nil && sym.Kind == symbol.KindConstant
	}
	if prim.LPAREN() == nil || prim.Expression() == nil {
		return false
	}
	return literalOnly(ctx, prim.Expression())
}

// calculationType returns the type that op, which is not a sum or a product, calculates
// in for a value of type left and an operand of type right in a different unit. For a
// series, it is the type of the elements. A comparison, a quotient, and a remainder of
// integers need a type that
// holds the converted value: f64 orders each pair of them, and i64 divides them. wide
// is false when op calculates in the type of left. compileOrder compiles the
// comparisons that f64 cannot order.
func calculationType(op string, left, right types.Type) (calc types.Type, wide bool) {
	left = left.Unwrap()
	if !isNarrowInteger(left) ||
		!types.UnitsConvertible(left.Unit, right.Unwrap().Unit) {
		return left, false
	}
	switch op {
	case "/", "%":
		return types.I64(), true
	default:
		return types.F64(), true
	}
}

// emitOperandScale converts the operand of type t of op on the stack to unit. It does
// nothing for an operand that needs no conversion.
func emitOperandScale[N antlr.ParserRuleContext](
	ctx context.Context[N],
	op string,
	t types.Type,
	unit *types.Unit,
) error {
	if !types.UnitsConvertible(t.Unwrap().Unit, unit) {
		return nil
	}
	if op == "/" || op == "%" {
		return emitDivisionScale(ctx, t, unit)
	}
	return emitUnitScale(ctx, t, unit)
}

// emitDivisionScale converts the operand of type t of a quotient or a remainder to
// unit. A 64-bit integer that does not fit stops at the bounds of its type, because a
// wrapped operand gives a wrong result.
func emitDivisionScale[N antlr.ParserRuleContext](
	ctx context.Context[N],
	t types.Type,
	unit *types.Unit,
) error {
	elem := t.Unwrap()
	if !elem.IsInteger() || !elem.Is64Bit() || elem.Unit.Scale <= unit.Scale {
		return emitUnitScale(ctx, t, unit)
	}
	if t.Kind == types.KindSeries {
		emitSeriesConvert(ctx, elem, unit)
	} else {
		emitIntegerConversion(ctx, elem, types.WithUnit(elem, unit))
	}
	return nil
}

// emitWideOperand converts the value of type t on the stack to the wider type calc in
// unit. As a divisor, an i64 stops at its limits, not wraps. They are far above each
// value that the left operand can have, so the quotient and the remainder are correct.
func emitWideOperand[N antlr.ParserRuleContext](
	ctx context.Context[N],
	t, calc types.Type,
	unit *types.Unit,
	divisor bool,
) error {
	if t.Kind == types.KindSeries {
		return emitWideSeries(ctx, *t.Elem, unit, divisor)
	}
	switch {
	case !types.UnitsConvertible(t.Unit, unit):
		emitNumericCast(ctx, t, calc)
	case t.Kind == calc.Kind:
		return emitDivisionScale(ctx, t, unit)
	case calc.IsFloat():
		emitFloatScale(ctx, t, unit)
		ctx.Writer.WriteOpcode(wasm.OpF64Trunc)
	case divisor && t.Unit.Scale > unit.Scale:
		emitFloatScale(ctx, t, unit)
		emitNumericCast(ctx, types.F64(), calc)
	default:
		emitIntegerScale(ctx, t, unit)
	}
	return nil
}

// emitWideSeries does the work of emitWideOperand for a series of the integer elem,
// which it converts to an i64 series.
func emitWideSeries[N antlr.ParserRuleContext](
	ctx context.Context[N],
	elem types.Type,
	unit *types.Unit,
	divisor bool,
) error {
	if isNarrowInteger(elem) {
		ctx.Resolver.EmitSeriesWiden(ctx.Writer, ctx.WriterID, elem)
	}
	wide := types.WithUnit(types.I64(), elem.Unit)
	if !types.UnitsConvertible(elem.Unit, unit) {
		return nil
	}
	if divisor && isNarrowInteger(elem) && elem.Unit.Scale > unit.Scale {
		ctx.Writer.WriteF64Const(types.UnitFactor(elem.Unit, unit))
		ctx.Resolver.EmitSeriesScale(ctx.Writer, ctx.WriterID, wide)
		return nil
	}
	if isNarrowInteger(elem) {
		return emitUnitScale(ctx, types.Series(wide), unit)
	}
	return emitDivisionScale(ctx, types.Series(elem), unit)
}

// Operand is the right operand of an operator that CompileOperand compiled.
type Operand struct {
	// Type is the type of the operand before it converts.
	Type types.Type
	// Unit is the unit that the two operands meet in.
	Unit *types.Unit
	// Calculation is the type that the operator calculates in. For a series, it is the
	// type of the elements.
	Calculation types.Type
	// Conversion is the conversion that a sum or a product of integers in two units
	// does. It is nil when the two operands have the type and the unit of the result.
	Conversion *Conversion
}

// Conversion holds the factors that convert the operands of an operator to one unit. At
// most one of them is not 1.
type Conversion struct{ Left, Right float64 }

// convertsInCalculation reports whether op calculates with integers of the types left
// and right in two units. It then converts them itself, because the result can fit when
// a converted operand does not.
func convertsInCalculation(op string, left, right types.Type) bool {
	left = left.Unwrap()
	return (op == "+" || op == "-" || op == "*") && left.IsInteger() &&
		types.UnitsConvertible(left.Unit, right.Unwrap().Unit)
}

// emitWideScalar converts the value of type t on the stack to i64 when it is an integer
// of 32 bits or less, and not a series.
func emitWideScalar[N antlr.ParserRuleContext](ctx context.Context[N], t types.Type) {
	if t.Kind != types.KindSeries && isNarrowInteger(t.Unwrap()) {
		emitNumericCast(ctx, t.Unwrap(), types.I64())
	}
}

// convertedOperand returns the right operand, of type right, that is on the stack above
// a value of type left from emitWideScalar. conversion is nil for operands in one unit.
func convertedOperand[N antlr.ParserRuleContext](
	ctx context.Context[N],
	left, right types.Type,
	unit *types.Unit,
	conversion *Conversion,
) Operand {
	calc := left.Unwrap()
	if left.Kind != types.KindSeries && isNarrowInteger(calc) {
		calc = types.I64()
		if right.Kind == types.KindSeries && conversion == nil {
			conversion = &Conversion{Left: 1, Right: 1}
		}
	}
	if conversion != nil || calc.Kind != left.Unwrap().Kind {
		emitWideScalar(ctx, right)
	}
	return Operand{Type: right, Unit: unit, Calculation: calc, Conversion: conversion}
}

// CompileSum compiles the operand of a compound sum or difference in the unit of the
// value on the stack, of type left. ok is false, and it compiles nothing, for operands
// that are not integers in two units.
func CompileSum(
	ctx context.Context[parser.IAssignmentContext],
	op string,
	left types.Type,
	operand parser.IExpressionContext,
) (right Operand, ok bool, err error) {
	if !convertsInCalculation(op, left, ctx.TypeMap[operand]) {
		return Operand{}, false, nil
	}
	elem := left.Unwrap()
	emitWideScalar(ctx, left)
	t, err := CompileWrite(ctx.Child(operand).WithHint(elem), left)
	if err != nil {
		return Operand{}, false, err
	}
	var conversion *Conversion
	from := t.Unwrap()
	if types.UnitsConvertible(from.Unit, elem.Unit) {
		conversion = &Conversion{Left: 1, Right: 1}
	}
	if conversion != nil && from.Kind == elem.Kind &&
		from.Unit.Scale > elem.Unit.Scale {
		conversion.Right = types.UnitFactor(from.Unit, elem.Unit)
	} else {
		to := elem
		if t.Kind == types.KindSeries {
			to = types.Series(elem)
		}
		if err = EmitCast(ctx, t, to); err != nil {
			return Operand{}, false, err
		}
		t = to
	}
	return convertedOperand(ctx, left, t, elem.Unit, conversion), true, nil
}

// CompileOperand compiles operand in the unit that it and the value on the stack, of
// type left, meet in. It converts both values to the type that op calculates in.
func CompileOperand[N, O antlr.ParserRuleContext](
	ctx context.Context[N],
	op string,
	left types.Type,
	operand O,
	compile func(context.Context[O]) (types.Type, error),
) (Operand, error) {
	hint := left.Unwrap()
	unit := hint.Unit
	if next := ctx.TypeMap[operand].Unwrap().Unit; !types.UnitsIncompatible(
		unit,
		next,
	) {
		unit = types.CommonUnit(unit, next)
	}
	var (
		inCalculation = convertsInCalculation(op, left, ctx.TypeMap[operand])
		calc, wide    = calculationType(op, left, ctx.TypeMap[operand])
		err           error
	)
	if inCalculation {
		emitWideScalar(ctx, left)
	} else if wide {
		err = emitWideOperand(ctx, left, calc, unit, false)
	} else {
		err = emitOperandScale(ctx, op, left, unit)
	}
	if err != nil {
		return Operand{}, err
	}
	hint.Unit = unit
	t, err := compile(ctx.Child(operand).WithHint(hint))
	if err != nil {
		return Operand{}, err
	}
	if from := t.Unwrap().Unit; types.UnitsConvertible(from, unit) &&
		from.Scale < unit.Scale {
		return Operand{}, errors.Newf(
			"operand in %s was not analyzed before a value in %s",
			from.Name, unit.Name,
		)
	}
	if inCalculation {
		var conversion *Conversion
		if from := left.Unwrap().Unit; types.UnitsConvertible(from, unit) {
			conversion = &Conversion{Left: types.UnitFactor(from, unit), Right: 1}
		} else if from = t.Unwrap().Unit; types.UnitsConvertible(from, unit) {
			conversion = &Conversion{Left: 1, Right: types.UnitFactor(from, unit)}
		}
		return convertedOperand(ctx, left, t, unit, conversion), nil
	}
	if wide {
		err = emitWideOperand(ctx, t, calc, unit, true)
	} else {
		err = emitOperandScale(ctx, op, t, unit)
	}
	if err != nil {
		return Operand{}, err
	}
	return Operand{Type: t, Unit: unit, Calculation: calc}, nil
}

// CompileRemainder compiles the operand of a compound remainder in the unit of the
// value on the stack, of type left. ok is false, and it compiles nothing, when the
// calculation needs no type wider than left.
func CompileRemainder(
	ctx context.Context[parser.IAssignmentContext],
	left types.Type,
	operand parser.IExpressionContext,
) (right Operand, ok bool, err error) {
	calc, wide := calculationType("%", left, ctx.TypeMap[operand])
	hint := left.Unwrap()
	if !wide {
		return Operand{Unit: hint.Unit, Calculation: calc}, false, nil
	}
	if err = emitWideOperand(ctx, left, calc, hint.Unit, false); err != nil {
		return Operand{}, false, err
	}
	t, err := Compile(ctx.Child(operand).WithHint(hint))
	if err != nil {
		return Operand{}, false, err
	}
	if err = emitWideOperand(ctx, t, calc, hint.Unit, true); err != nil {
		return Operand{}, false, err
	}
	return Operand{Type: t, Unit: hint.Unit, Calculation: calc}, true, nil
}

// EmitScalarArithmetic writes op for two values on the stack, and converts the result
// to
// the numeric type t. An integer wraps, but a result of two units that does not fit
// stops at the bounds of t.
func EmitScalarArithmetic[N antlr.ParserRuleContext](
	ctx context.Context[N],
	op string,
	right Operand,
	t types.Type,
) error {
	calc := right.Calculation
	if right.Conversion != nil {
		emitCalculation(ctx, op, *right.Conversion, t)
		return nil
	}
	if calc.Kind == t.Kind {
		return ctx.Resolver.EmitArithmetic(ctx.Writer, ctx.WriterID, op, t)
	}
	if err := ctx.Resolver.EmitArithmetic(
		ctx.Writer, ctx.WriterID, op, calc,
	); err != nil {
		return err
	}
	emitNumericCast(ctx, calc, t)
	return nil
}

// emitCalculation writes op for two 64-bit integers on the stack that hold values of
// type t in two units. A result that does not fit stops at the bounds of t.
func emitCalculation[N antlr.ParserRuleContext](
	ctx context.Context[N],
	op string,
	conversion Conversion,
	t types.Type,
) {
	wide, factor := types.I64(), max(conversion.Left, conversion.Right)
	if t.Kind == types.KindU64 {
		wide = types.U64()
	}
	whole := factor == math.Trunc(factor)
	if whole {
		ctx.Writer.WriteI64Const(lowBits(factor))
	}
	least, past := rangeOf(t)
	ctx.Writer.WriteF64Const(factor)
	ctx.Writer.WriteI64Const(lowBitsOf(least))
	ctx.Writer.WriteI64Const(lowBitsOf(past.Sub(past, big.NewInt(1))))
	ctx.Resolver.EmitCalculation(ctx.Writer, ctx.WriterID, resolve.Calculation{
		Op: op, Type: wide, Whole: whole, LargerRight: conversion.Right != 1,
	})
	if isNarrowInteger(t) {
		ctx.Writer.WriteOpcode(wasm.OpI32WrapI64)
	}
}

// emitSeriesConversion writes op for a series of elem and an operand in another unit. A
// result that does not fit stops at the bounds of elem.
func emitSeriesConversion[N antlr.ParserRuleContext](
	ctx context.Context[N],
	op string,
	conversion Conversion,
	elem types.Type,
	operands resolve.SeriesOperands,
) error {
	ctx.Writer.WriteF64Const(conversion.Left)
	ctx.Writer.WriteF64Const(conversion.Right)
	return ctx.Resolver.EmitSeriesCalculation(
		ctx.Writer, ctx.WriterID, op, elem, operands,
	)
}

// EmitSeriesCalculation writes op for a series on the stack and the operand right, and
// converts the result to a series of elem. An integer wraps, but a result of two units
// that does not fit stops at the bounds of elem.
func EmitSeriesCalculation[N antlr.ParserRuleContext](
	ctx context.Context[N],
	op string,
	right Operand,
	elem types.Type,
) error {
	isScalar, calc := right.Type.Kind != types.KindSeries, right.Calculation
	if right.Conversion != nil {
		operands := resolve.SeriesBoth
		if isScalar {
			operands = resolve.SeriesLeft
		}
		return emitSeriesConversion(ctx, op, *right.Conversion, elem, operands)
	}
	if err := ctx.Resolver.EmitSeriesArithmetic(
		ctx.Writer, ctx.WriterID, op, calc, isScalar,
	); err != nil {
		return err
	}
	emitSeriesResult(ctx, calc, elem)
	return nil
}

// emitSeriesResult converts the series of type calc on the stack to a series of elem.
func emitSeriesResult[N antlr.ParserRuleContext](
	ctx context.Context[N],
	calc, elem types.Type,
) {
	if calc.Kind != elem.Kind {
		ctx.Resolver.EmitSeriesNarrow(ctx.Writer, ctx.WriterID, elem)
	}
}

// arithmeticOperators maps the token of each arithmetic operator to its text.
var arithmeticOperators = map[int]string{
	parser.ArcLexerPLUS:    "+",
	parser.ArcLexerMINUS:   "-",
	parser.ArcLexerSTAR:    "*",
	parser.ArcLexerSLASH:   "/",
	parser.ArcLexerPERCENT: "%",
}

// operatorTokens returns the arithmetic operators among the children of node, in
// order.
func operatorTokens(node antlr.Tree) []string {
	var operators []string
	for _, child := range node.GetChildren() {
		if term, ok := child.(antlr.TerminalNode); ok {
			if op, ok := arithmeticOperators[term.GetSymbol().GetTokenType()]; ok {
				operators = append(operators, op)
			}
		}
	}
	return operators
}

// arithmeticChain tracks the running type of a left-associative chain of arithmetic
// operators. Once a series operand appears, the rest of the chain is series math.
type arithmeticChain struct {
	result types.Type
	hint   types.Type
	elem   types.Type
	series bool
}

func newArithmeticChain(first types.Type) *arithmeticChain {
	c := &arithmeticChain{result: first, hint: first}
	if first.Kind == types.KindSeries {
		c.series = true
		c.elem = *first.Elem
	}
	if first.Kind == types.KindChan {
		c.hint = first.Unwrap()
	}
	return c
}

func (c *arithmeticChain) resultType() types.Type {
	if c.series {
		return c.result
	}
	return c.hint
}

// setUnit gives the chain the unit of the result of its next operator.
func (c *arithmeticChain) setUnit(unit *types.Unit) {
	c.hint.Unit, c.elem.Unit = unit, unit
	if c.series {
		c.result = types.Series(c.elem)
	}
}

// resultUnit returns the unit of left op right, which meet in the unit common.
func resultUnit(op string, left, right, common *types.Unit) *types.Unit {
	switch op {
	case "*":
		return types.ProductUnit(left, right)
	case "/":
		return types.QuotientUnit(left, right)
	default:
		return common
	}
}

// emitArithmetic writes op applied to the chain so far and the operand right, already
// on the stack.
func emitArithmetic[N antlr.ParserRuleContext](
	ctx context.Context[N],
	c *arithmeticChain,
	op string,
	right Operand,
) error {
	operand, calc := right.Type, right.Calculation
	switch {
	case c.series:
		return EmitSeriesCalculation(ctx, op, right, c.elem)
	case operand.Kind == types.KindSeries:
		elem := *operand.Elem
		elem.Unit = c.hint.Unit
		if right.Conversion != nil {
			c.result, c.elem, c.series = types.Series(elem), elem, true
			return emitSeriesConversion(
				ctx, op, *right.Conversion, elem, resolve.SeriesRight,
			)
		}
		if err := ctx.Resolver.EmitSeriesReverseArithmetic(
			ctx.Writer, ctx.WriterID, op, calc,
		); err != nil {
			return err
		}
		emitSeriesResult(ctx, calc, elem)
		c.result, c.elem, c.series = types.Series(elem), elem, true
		return nil
	case c.hint.Kind == types.KindString && op == "+":
		ctx.Resolver.EmitStringConcat(ctx.Writer, ctx.WriterID)
		return nil
	default:
		return EmitScalarArithmetic(ctx, op, right, c.hint)
	}
}

// compileArithmetic compiles operands, which the operators of ctx.AST join, from left
// to right.
func compileArithmetic[N, O antlr.ParserRuleContext](
	ctx context.Context[N],
	operands []O,
	compile func(context.Context[O]) (types.Type, error),
) (types.Type, error) {
	first, err := compile(
		ctx.Child(operands[0]).WithHint(firstOperandHint(ctx, operands)),
	)
	if err != nil {
		return types.Type{}, err
	}
	chain := newArithmeticChain(first)
	operators := operatorTokens(ctx.AST)
	for i, operand := range operands[1:] {
		left := chain.resultType()
		right, err := CompileOperand(ctx, operators[i], left, operand, compile)
		if err != nil {
			return types.Type{}, err
		}
		chain.setUnit(resultUnit(
			operators[i], left.Unwrap().Unit, right.Type.Unwrap().Unit, right.Unit,
		))
		if err = emitArithmetic(ctx, chain, operators[i], right); err != nil {
			return types.Type{}, err
		}
	}
	return chain.resultType(), nil
}

func compileBinaryRelational(
	ctx context.Context[parser.IRelationalExpressionContext],
) (types.Type, error) {
	var op string
	switch {
	case ctx.AST.LT(0) != nil:
		op = "<"
	case ctx.AST.GT(0) != nil:
		op = ">"
	case ctx.AST.LEQ(0) != nil:
		op = "<="
	case ctx.AST.GEQ(0) != nil:
		op = ">="
	}
	return compileComparison(ctx, ctx.AST.AllAdditiveExpression(), op, compileAdditive)
}

func compileBinaryEquality(
	ctx context.Context[parser.IEqualityExpressionContext],
) (types.Type, error) {
	var op string
	if ctx.AST.EQ(0) != nil {
		op = "=="
	} else if ctx.AST.NEQ(0) != nil {
		op = "!="
	}
	return compileComparison(
		ctx, ctx.AST.AllRelationalExpression(), op, compileRelational,
	)
}

// compileComparison compiles the first two of operands and compares them with op.
func compileComparison[N, O antlr.ParserRuleContext](
	ctx context.Context[N],
	operands []O,
	op string,
	compile func(context.Context[O]) (types.Type, error),
) (types.Type, error) {
	if scalarBeforeSeries(ctx, operands) {
		return compileScalarSeriesComparison(ctx, operands, op, compile)
	}
	// A comparison gives a bool, so an outer hint says nothing about its operands.
	leftType, err := compile(ctx.Child(operands[0]).WithHint(types.Type{}))
	if err != nil {
		return types.Type{}, err
	}
	if needsOrder(leftType, ctx.TypeMap[operands[1]]) {
		return compileOrder(ctx, op, leftType, operands[1], compile)
	}
	hintType := leftType
	if leftType.Kind == types.KindChan {
		hintType = leftType.Unwrap()
	}
	isSeries := leftType.Kind == types.KindSeries
	left := hintType
	if isSeries {
		left = leftType
	}
	right, err := CompileOperand(ctx, op, left, operands[1], compile)
	if err != nil {
		return types.Type{}, err
	}
	if isSeries {
		if err = ctx.Resolver.EmitSeriesComparison(
			ctx.Writer,
			ctx.WriterID,
			op,
			*leftType.Elem,
			right.Type.Kind != types.KindSeries,
		); err != nil {
			return types.Type{}, err
		}
		return types.Series(types.Bool()), nil
	}
	if hintType.Kind == types.KindString && (op == "==" || op == "!=") {
		ctx.Resolver.EmitStringEqual(ctx.Writer, ctx.WriterID)
		if op == "!=" {
			ctx.Writer.WriteI32Eqz()
		}
		return types.Bool(), nil
	}
	if err = ctx.Writer.WriteBinaryOpInferred(op, right.Calculation); err != nil {
		return types.Type{}, err
	}
	return types.Bool(), nil
}

// needsOrder reports whether a comparison of integers of the types left and right, in
// two units, needs compileOrder. No WASM type holds each converted 64-bit value, and a
// converted series would wrap.
func needsOrder(left, right types.Type) bool {
	elem := left.Unwrap()
	return elem.IsInteger() &&
		types.UnitsConvertible(elem.Unit, right.Unwrap().Unit) &&
		(elem.Is64Bit() || left.Kind == types.KindSeries ||
			right.Kind == types.KindSeries)
}

// compileOrder compiles operand and compares the value on the stack, of type left, with
// it. It orders the two values as they are in their own units, so neither wraps, and
// then compares the order with 0.
func compileOrder[N, O antlr.ParserRuleContext](
	ctx context.Context[N],
	op string,
	left types.Type,
	operand O,
	compile func(context.Context[O]) (types.Type, error),
) (types.Type, error) {
	elem := left.Unwrap()
	hint := types.WithUnit(
		elem, types.CommonUnit(elem.Unit, ctx.TypeMap[operand].Unwrap().Unit),
	)
	right, err := compile(ctx.Child(operand).WithHint(hint))
	if err != nil {
		return types.Type{}, err
	}
	unit := right.Unwrap().Unit
	ordered := types.UnitsConvertible(elem.Unit, unit)
	if left.Kind != types.KindSeries {
		compared := elem
		if ordered {
			emitOrder(ctx, elem, unit)
			ctx.Writer.WriteI32Const(0)
			compared = types.I32()
		}
		return types.Bool(), ctx.Writer.WriteBinaryOpInferred(op, compared)
	}
	isScalar := right.Kind != types.KindSeries
	if ordered {
		common := types.CommonUnit(elem.Unit, unit)
		ctx.Writer.WriteF64Const(types.UnitFactor(elem.Unit, common))
		ctx.Writer.WriteF64Const(types.UnitFactor(unit, common))
		ctx.Resolver.EmitSeriesOrder(ctx.Writer, ctx.WriterID, elem, isScalar)
		ctx.Writer.WriteI32Const(0)
		elem, isScalar = types.I8(), true
	}
	return types.Series(types.Bool()), ctx.Resolver.EmitSeriesComparison(
		ctx.Writer, ctx.WriterID, op, elem, isScalar,
	)
}

// emitOrder replaces the two 64-bit integers on the stack, of type left and of the same
// type in the unit right, with their order.
func emitOrder[N antlr.ParserRuleContext](
	ctx context.Context[N],
	left types.Type,
	right *types.Unit,
) {
	factor, largerRight := types.UnitFactor(left.Unit, right), false
	if left.Unit.Scale < right.Scale {
		factor, largerRight = types.UnitFactor(right, left.Unit), true
	}
	whole := factor == math.Trunc(factor)
	if whole {
		ctx.Writer.WriteI64Const(lowBits(factor))
		if left.IsSignedInteger() {
			lower, upper := types.ScaleBounds[int64](factor)
			ctx.Writer.WriteI64Const(lower)
			ctx.Writer.WriteI64Const(upper)
		} else {
			lower, upper := types.ScaleBounds[uint64](factor)
			ctx.Writer.WriteI64Const(xmath.Reinterpret[int64](lower))
			ctx.Writer.WriteI64Const(xmath.Reinterpret[int64](upper))
		}
	} else {
		ctx.Writer.WriteF64Const(factor)
	}
	ctx.Resolver.EmitOrder(ctx.Writer, ctx.WriterID, resolve.Order{
		Type: types.WithUnit(left, nil), Whole: whole, LargerRight: largerRight,
	})
}

// mirroredComparisons maps each comparison operator to the operator that gives the
// same result with the operands swapped.
var mirroredComparisons = map[string]string{
	"<": ">", ">": "<", "<=": ">=", ">=": "<=", "==": "==", "!=": "!=",
}

// scalarBeforeSeries returns true when the first operand is a scalar and the second
// is a series.
func scalarBeforeSeries[N, O antlr.ParserRuleContext](
	ctx context.Context[N],
	operands []O,
) bool {
	left, ok := ctx.TypeMap[operands[0]]
	return ok && left.Kind != types.KindSeries &&
		ctx.TypeMap[operands[1]].Kind == types.KindSeries
}

// compileScalarSeriesComparison compiles a comparison whose first operand is a scalar
// and whose second is a series. It compiles the series first and mirrors op, as the
// series comparison functions take the series before the scalar.
func compileScalarSeriesComparison[N, O antlr.ParserRuleContext](
	ctx context.Context[N],
	operands []O,
	op string,
	compile func(context.Context[O]) (types.Type, error),
) (types.Type, error) {
	seriesType, err := compile(ctx.Child(operands[1]).WithHint(types.Type{}))
	if err != nil {
		return types.Type{}, err
	}
	if needsOrder(seriesType, ctx.TypeMap[operands[0]]) {
		return compileOrder(
			ctx, mirroredComparisons[op], seriesType, operands[0], compile,
		)
	}
	if _, err = CompileOperand(
		ctx, op, seriesType, operands[0], compile,
	); err != nil {
		return types.Type{}, err
	}
	if err = ctx.Resolver.EmitSeriesComparison(
		ctx.Writer, ctx.WriterID, mirroredComparisons[op], *seriesType.Elem, true,
	); err != nil {
		return types.Type{}, err
	}
	return types.Series(types.Bool()), nil
}
