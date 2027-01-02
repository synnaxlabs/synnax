// Copyright 2027 Synnax Labs, Inc.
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
	for i, op := range operatorTokens(ctx.AST) {
		if (op == "*" || op == "/") &&
			ctx.TypeMap[operands[i+1]].Unwrap().Unit != nil {
			// The unit of the product is not the unit of a factor.
			own := ctx.TypeMap[operands[0]].Unwrap().Unit
			resolved = types.WithUnit(resolved, own)
		}
	}
	if resolved.Kind == types.KindVariable ||
		lo.EveryBy(operands[1:], func(op T) bool { return literalOnly(ctx, op) }) {
		return types.WithUnit(ctx.Hint, resolved.Unit)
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

// calculationType returns the type that op calculates in for a scalar of type left and
// an operand of type right in a different unit. A comparison, a quotient, and a
// remainder of integers need a type that holds the converted value: f64 orders each
// pair of them, and i64 divides them. wide is false when op calculates in the type of
// left.
func calculationType(op string, left, right types.Type) (calc types.Type, wide bool) {
	if !isNarrowInteger(left) || right.Kind == types.KindSeries ||
		!types.UnitsConvertible(left.Unit, right.Unwrap().Unit) {
		return left.Unwrap(), false
	}
	switch op {
	case "+", "-", "*":
		return left, false
	case "/", "%":
		return types.I64(), true
	default:
		return types.F64(), true
	}
}

// emitOperandScale converts the operand of type t on the stack to unit. It does nothing
// for an operand that needs no conversion.
func emitOperandScale[N antlr.ParserRuleContext](
	ctx context.Context[N],
	t types.Type,
	unit *types.Unit,
) error {
	if !types.UnitsConvertible(t.Unwrap().Unit, unit) {
		return nil
	}
	return emitUnitScale(ctx, t, unit)
}

// emitWideOperand converts the scalar of type t on the stack to the wider type calc in
// unit. As a divisor, an i64 stops at its limits, not wraps. They are far above each
// value that the left operand can have, so the quotient and the remainder are correct.
func emitWideOperand[N antlr.ParserRuleContext](
	ctx context.Context[N],
	t, calc types.Type,
	unit *types.Unit,
	divisor bool,
) error {
	switch {
	case !types.UnitsConvertible(t.Unit, unit):
		emitNumericCast(ctx, t, calc)
	case t.Kind == calc.Kind:
		return emitUnitScale(ctx, t, unit)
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

// Operand is the right operand of an operator that CompileOperand compiled.
type Operand struct {
	// Type is the type of the operand before it converts.
	Type types.Type
	// Calculation is the type that the operator calculates in. For a series, it is the
	// type of the elements.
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
	unit := types.OperandUnit(op, hint.Unit, ctx.TypeMap[operand].Unwrap().Unit)
	if types.TemperaturesDiffer(unit, ctx.TypeMap[operand].Unwrap().Unit) {
		// Each side compares as an f64 in the unit of left, so no fraction is lost.
		calc := types.WithUnit(types.F64(), unit)
		emitNumericCast(ctx, hint, calc)
		t, err := compile(ctx.Child(operand).WithHint(types.Type{}))
		if err != nil {
			return Operand{}, err
		}
		return Operand{Type: t, Calculation: calc}, EmitCast(ctx, t.Unwrap(), calc)
	}
	calc, wide := calculationType(op, left, ctx.TypeMap[operand])
	var err error
	if wide {
		err = emitWideOperand(ctx, left, calc, unit, false)
	} else {
		err = emitOperandScale(ctx, left, unit)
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
	if wide {
		err = emitWideOperand(ctx, t, calc, unit, true)
	} else {
		err = emitOperandScale(ctx, t, unit)
	}
	if err != nil {
		return Operand{}, err
	}
	return Operand{Type: t, Calculation: calc}, nil
}

// CompileRemainder compiles the operand of a compound remainder in the unit of the
// scalar on the stack, of type left. ok is false, and it compiles nothing, when the
// calculation needs no type wider than left.
func CompileRemainder(
	ctx context.Context[parser.IAssignmentContext],
	left types.Type,
	operand parser.IExpressionContext,
) (calc types.Type, ok bool, err error) {
	calc, wide := calculationType("%", left, ctx.TypeMap[operand])
	if !wide {
		return calc, false, nil
	}
	emitNumericCast(ctx, left, calc)
	t, err := Compile(ctx.Child(operand).WithHint(left))
	if err != nil {
		return types.Type{}, false, err
	}
	if err = emitWideOperand(ctx, t, calc, left.Unit, true); err != nil {
		return types.Type{}, false, err
	}
	return calc, true, nil
}

// EmitScalarArithmetic writes op for two values of type calc on the stack, and converts
// the result to the numeric type t. An integer wraps.
func EmitScalarArithmetic[N antlr.ParserRuleContext](
	ctx context.Context[N],
	op string,
	calc, t types.Type,
) error {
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

// EmitOperatorUnit returns the unit of the result of op, of type t, on the stack for
// operands in a and b. It converts the result when units of a and b cancel.
func EmitOperatorUnit[N antlr.ParserRuleContext](
	ctx context.Context[N],
	op string,
	t types.Type,
	a, b *types.Unit,
) (*types.Unit, error) {
	unit, from := types.OperatorUnit(op, a, b)
	if from == nil {
		return unit, nil
	}
	to := types.PlainNumber()
	return unit, EmitCast(ctx, types.WithUnit(t, from), types.WithUnit(t, to))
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

// setUnit gives the chain the unit of the result of its last operator.
func (c *arithmeticChain) setUnit(unit *types.Unit) {
	c.hint.Unit, c.elem.Unit = unit, unit
	if c.series {
		c.result = types.Series(c.elem)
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
		if err = emitArithmetic(
			ctx, chain, operators[i], right.Type, right.Calculation,
		); err != nil {
			return types.Type{}, err
		}
		unit, err := EmitOperatorUnit(
			ctx,
			operators[i],
			chain.resultType(),
			left.Unwrap().Unit,
			right.Type.Unwrap().Unit,
		)
		if err != nil {
			return types.Type{}, err
		}
		chain.setUnit(unit)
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
