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
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
)

// firstOperandHint keeps an outer hint from retyping a literal-only first operand.
func firstOperandHint[N, T antlr.ParserRuleContext](
	ctx context.Context[N],
	operands []T,
) types.Type {
	if !literalOnly(ctx, operands[0]) {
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

// calculationType returns the type that op calculates in for two scalars of type t in
// different units. A comparison, a quotient, and a remainder of integers need a type
// that holds the converted value: f64 orders each pair of them, and i64 divides them.
func calculationType(op string, t types.Type) types.Type {
	if !isNarrowInteger(t) {
		return t
	}
	switch op {
	case "+", "-", "*":
		return t
	case "/", "%":
		return types.I64()
	default:
		return types.F64()
	}
}

// emitLeftOperand converts the operand of type t on the stack to the type calc in unit.
func emitLeftOperand[N antlr.ParserRuleContext](
	ctx context.Context[N],
	t, calc types.Type,
	unit *types.Unit,
) error {
	converts := types.UnitsConvertible(t.Unwrap().Unit, unit)
	switch {
	case t.Kind == types.KindSeries || calc.Kind == t.Unwrap().Kind:
		if converts {
			return emitUnitScale(ctx, t, unit)
		}
		return nil
	case !converts:
		return emitKindCast(ctx, t.Unwrap(), calc)
	case calc.IsFloat():
		return emitOrderedScale(ctx, t.Unwrap(), unit)
	default:
		return emitIntegerScale(ctx, t.Unwrap(), unit)
	}
}

// emitRightOperand converts the operand of type t on the stack to the type calc in
// unit. An i64 stops at its limits, which are far above each value that the left
// operand can have, so the quotient and the remainder are correct.
func emitRightOperand[N antlr.ParserRuleContext](
	ctx context.Context[N],
	t, calc types.Type,
	unit *types.Unit,
) error {
	if t.Kind == types.KindSeries || calc.Kind == t.Unwrap().Kind || calc.IsFloat() ||
		!types.UnitsConvertible(t.Unwrap().Unit, unit) ||
		t.Unwrap().Unit.Scale < unit.Scale {
		return emitLeftOperand(ctx, t, calc, unit)
	}
	if err := emitFloatScale(ctx, t.Unwrap(), unit); err != nil {
		return err
	}
	return emitKindCast(ctx, types.F64(), calc)
}

// emitOrderedScale converts the integer of type t on the stack to a whole f64 in the
// unit to.
func emitOrderedScale[N antlr.ParserRuleContext](
	ctx context.Context[N],
	t types.Type,
	to *types.Unit,
) error {
	if err := emitFloatScale(ctx, t, to); err != nil {
		return err
	}
	ctx.Writer.WriteOpcode(wasm.OpF64Trunc)
	return nil
}

// Operand is the right operand of an operator that CompileOperand compiled.
type Operand struct {
	// Type is the type of the operand before it converts.
	Type types.Type
	// Unit is the unit that the two operands meet in.
	Unit *types.Unit
	// Calculation is the type of the two values on the stack. For a series, it is the
	// type of the left operand.
	Calculation types.Type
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
	calc := left
	if right := ctx.TypeMap[operand]; right.Kind != types.KindSeries &&
		types.UnitsConvertible(hint.Unit, right.Unwrap().Unit) {
		calc = calculationType(op, left)
	}
	if err := emitLeftOperand(ctx, left, calc, unit); err != nil {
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
	if err = emitRightOperand(ctx, t, calc, unit); err != nil {
		return Operand{}, err
	}
	return Operand{Type: t, Unit: unit, Calculation: calc}, nil
}

// CompileRemainder compiles the operand of a compound remainder in the unit of the
// scalar on the stack, of type left. ok is false, and it compiles nothing, when the
// calculation needs no type wider than left.
func CompileRemainder(
	ctx context.Context[parser.IAssignmentContext],
	left types.Type,
	operand parser.IExpressionContext,
) (calc types.Type, ok bool, err error) {
	right := ctx.TypeMap[operand]
	if right.Kind == types.KindSeries || !isNarrowInteger(left) ||
		!types.UnitsConvertible(left.Unit, right.Unwrap().Unit) {
		return left, false, nil
	}
	calc = calculationType("%", left)
	if err = emitKindCast(ctx, left, calc); err != nil {
		return calc, true, err
	}
	t, err := Compile(ctx.Child(operand).WithHint(left))
	if err != nil {
		return calc, true, err
	}
	return calc, true, emitRightOperand(ctx, t, calc, left.Unit)
}

// EmitScalarArithmetic writes op for two values of type calc on the stack, and converts
// the result to the numeric type t. An integer wraps.
func EmitScalarArithmetic[N antlr.ParserRuleContext](
	ctx context.Context[N],
	op string,
	calc, t types.Type,
) error {
	if calc.Kind == t.Kind {
		return ctx.Writer.WriteArithmetic(op, t)
	}
	if err := ctx.Writer.WriteArithmetic(op, calc); err != nil {
		return err
	}
	return emitKindCast(ctx, calc, t)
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

// emitArithmetic writes op applied to the chain so far and an operand of type
// operand, already on the stack.
func emitArithmetic[N antlr.ParserRuleContext](
	ctx context.Context[N],
	c *arithmeticChain,
	op string,
	operand, calc types.Type,
) error {
	operandIsSeries := operand.Kind == types.KindSeries
	switch {
	case c.series:
		return ctx.Resolver.EmitSeriesArithmetic(
			ctx.Writer, ctx.WriterID, op, c.elem, !operandIsSeries,
		)
	case operandIsSeries:
		elem := *operand.Elem
		elem.Unit = c.hint.Unit
		if err := ctx.Resolver.EmitSeriesReverseArithmetic(
			ctx.Writer, ctx.WriterID, op, elem,
		); err != nil {
			return err
		}
		c.result, c.elem, c.series = types.Series(elem), elem, true
		return nil
	case c.hint.Kind == types.KindString && op == "+":
		ctx.Resolver.EmitStringConcat(ctx.Writer, ctx.WriterID)
		return nil
	default:
		return EmitScalarArithmetic(ctx, op, calc, c.hint)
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
		if err = emitArithmetic(
			ctx, chain, operators[i], right.Type, right.Calculation,
		); err != nil {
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
