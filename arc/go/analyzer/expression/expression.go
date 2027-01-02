// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package expression implements type checking and semantic analysis for Arc
// expressions.
package expression

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/constraints"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/structs"
	"github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	basetypes "github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// operand is what an operator requires of its operands.
type operand struct {
	// accepts reports whether a type with a known kind fits.
	accepts func(t basetypes.Type) bool
	// bind constrains an unconstrained type variable, such as the element of an empty
	// series literal, to fit, and reports whether it can. Nil accepts any variable.
	bind func(
		cs *constraints.System,
		t basetypes.Type,
		source antlr.ParserRuleContext,
	) bool
}

var (
	anyOperand     = operand{accepts: func(basetypes.Type) bool { return true }}
	boolOperand    = operand{accepts: basetypes.Type.IsBool, bind: types.Bool}
	numericOperand = operand{accepts: basetypes.Type.IsNumeric, bind: types.Numeric}
	// A + of two untyped operands is numeric, which empty literals default to.
	numericOrStringOperand = operand{
		accepts: func(t basetypes.Type) bool {
			return t.IsNumeric() || t.Kind == basetypes.KindString
		},
		bind: types.Numeric,
	}
)

// fits reports whether t fits o. It binds an unconstrained type variable.
func (o operand) fits(
	cs *constraints.System,
	t basetypes.Type,
	source antlr.ParserRuleContext,
) bool {
	if t.Kind == basetypes.KindVariable && t.Constraint == nil {
		return o.bind == nil || o.bind(cs, t, source)
	}
	return o.accepts(resolveConstraint(t))
}

// resolveConstraint replaces an unresolved constant's type variable with its
// constraint so operand checks can classify it. Concrete types pass through.
func resolveConstraint(t basetypes.Type) basetypes.Type {
	if t.Kind == basetypes.KindVariable && t.Constraint != nil {
		return *t.Constraint
	}
	return t
}

// tracksChannelRead reports whether reading resolved reads from a channel: a
// channel symbol, a chan-typed param, or a channel alias. Value vars are not.
func tracksChannelRead(resolved *symbol.Symbol) bool {
	switch {
	case resolved.Kind == symbol.KindChannel:
		return true
	case resolved.Type.Kind == basetypes.KindChan &&
		resolved.Kind == symbol.KindInput:
		return true
	case resolved.Type.Kind == basetypes.KindChan && resolved.SourceID != nil:
		return true
	default:
		return false
	}
}

// Analyze validates type correctness of an expression and accumulates constraints.
func Analyze(ctx context.Context[parser.IExpressionContext]) {
	if logicalOr := ctx.AST.LogicalOrExpression(); logicalOr != nil {
		analyzeLogicalOr(ctx.Child(logicalOr))
	}
}

func getEqualityOperator(ctx antlr.ParserRuleContext) string {
	if eqCtx, ok := ctx.(parser.IEqualityExpressionContext); ok {
		if len(eqCtx.AllEQ()) > 0 {
			return "=="
		}
		if len(eqCtx.AllNEQ()) > 0 {
			return "!="
		}
	}
	return "equality"
}

func getAdditiveOperator(ctx antlr.ParserRuleContext) string {
	if addCtx, ok := ctx.(parser.IAdditiveExpressionContext); ok {
		// A chain that mixes the operators reports '-', which takes fewer types.
		if len(addCtx.AllMINUS()) > 0 {
			return "-"
		}
		if len(addCtx.AllPLUS()) > 0 {
			return "+"
		}
	}
	return "additive"
}

func getMultiplicativeOperator(ctx antlr.ParserRuleContext) string {
	if mulCtx, ok := ctx.(parser.IMultiplicativeExpressionContext); ok {
		if len(mulCtx.AllSTAR()) > 0 {
			return "*"
		}
		if len(mulCtx.AllSLASH()) > 0 {
			return "/"
		}
		if len(mulCtx.AllPERCENT()) > 0 {
			return "%"
		}
	}
	return "multiplicative"
}

func getRelationalOperator(ctx antlr.ParserRuleContext) string {
	if relCtx, ok := ctx.(parser.IRelationalExpressionContext); ok {
		if len(relCtx.AllLT()) > 0 {
			return "<"
		}
		if len(relCtx.AllGT()) > 0 {
			return ">"
		}
		if len(relCtx.AllLEQ()) > 0 {
			return "<="
		}
		if len(relCtx.AllGEQ()) > 0 {
			return ">="
		}
	}
	return "comparison"
}

func validateType[T, N antlr.ParserRuleContext](
	ctx context.Context[N],
	items []T,
	opName string,
	infer func(ctx context.Context[T]) basetypes.Type,
	want operand,
) {
	if len(items) <= 1 {
		return
	}
	first := infer(ctx.Child(items[0]))
	firstType := first.Unwrap()

	// An invalid operand has no known type to check.
	if firstType.Kind == basetypes.KindInvalid {
		return
	}

	if !want.fits(ctx.Constraints, firstType, items[0]) {
		ctx.Diagnostics.Add(
			codes.InvalidOperand.Atf(
				ctx.AST,
				"cannot use %s in %s operation",
				firstType,
				opName,
			),
		)
		return
	}

	unit := firstType.Unit
	for i := 1; i < len(items); i++ {
		next := infer(ctx.Child(items[i]).WithTypeHint(firstType))
		nextType := next.Unwrap()

		if nextType.Kind == basetypes.KindInvalid {
			continue
		}

		var ok bool
		meets := firstType
		if firstType, ok = checkOperand(
			ctx,
			opName,
			want,
			first,
			firstType,
			next,
			unit,
			items[0],
			items[i],
		); !ok {
			return
		}
		if ctx.Config.UnitlessProducts {
			unit = firstType.Unit
		} else {
			unit = basetypes.CommonUnit(unit, nextType.Unit)
		}
		if basetypes.OperandUnit(opName, meets.Unit, nextType.Unit) != nil {
			reportOperands(ctx, items[0], items[i], meets, nextType)
		}
	}
	checkSeriesLengths(ctx)
}

// checkOperand checks next, the operand item of the opName operation, against first,
// the first operand, whose type is firstType so far, and against unit, the unit of the
// operands before it. It adds a diagnostic and returns false when the operand does not
// fit. It returns the type that the next operands must match: the concrete type of next
// when firstType is a type variable.
func checkOperand[T, N antlr.ParserRuleContext](
	ctx context.Context[N],
	opName string,
	want operand,
	first, firstType, next basetypes.Type,
	unit *basetypes.Unit,
	leftItem, item T,
) (basetypes.Type, bool) {
	nextType := next.Unwrap()
	// Check the units also for a type variable, because its unit is known at parse
	// time. analyzePower checks the units of '^'.
	if firstType.Unit != nil || nextType.Unit != nil {
		sum := basetypes.WithUnit(firstType, unit)
		if basetypes.OperandUnit(opName, unit, nextType.Unit) != nil &&
			basetypes.TemperaturesDiffer(unit, nextType.Unit) {
			if !checkTemperature(ctx, leftItem, first, next) ||
				!checkTemperature(ctx, item, next, first) {
				return firstType, false
			}
		} else if !units.ValidateBinaryOp(ctx, opName, sum, nextType) {
			return firstType, false
		}
		CheckOperandUnits(ctx, first, next)
	}
	if firstType.Kind != basetypes.KindVariable &&
		nextType.Kind != basetypes.KindVariable {
		if types.Compatible(firstType, nextType) {
			return firstType, true
		}
		// units.ValidateBinaryOp already checked unit compatibility.
		ctx.Diagnostics.Add(
			codes.TypeMismatch.Atf(
				ctx.AST,
				"type mismatch: cannot use %s and %s in %s operation",
				firstType,
				nextType,
				opName,
			),
		)
		return firstType, false
	}
	if !want.fits(ctx.Constraints, nextType, item) {
		ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
			ctx.AST,
			"cannot use %s in %s operation",
			nextType,
			opName,
		))
		return firstType, false
	}
	if err := ctx.Constraints.AddCompatible(
		firstType,
		nextType,
		item,
		opName+" operands must be compatible",
	); err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return firstType, false
	}
	// When the first operand is a literal (type variable) and we encounter a concrete
	// type, adopt it so subsequent operands are checked against the concrete type
	// rather than the permissive constraint. Without this, `1000.0 - f32_ch + f64_ch`
	// would pass because both f32 and f64 individually satisfy FloatConstraint, even
	// though f32 != f64.
	if firstType.Kind == basetypes.KindVariable &&
		nextType.Kind != basetypes.KindVariable {
		return nextType, true
	}
	return firstType, true
}

func analyzeLogicalOr(ctx context.Context[parser.ILogicalOrExpressionContext]) {
	logicalAnds := ctx.AST.AllLogicalAndExpression()
	for _, logicalAnd := range logicalAnds {
		analyzeLogicalAnd(ctx.Child(logicalAnd))
	}
	validateType(
		ctx,
		logicalAnds,
		"or",
		types.InferLogicalAnd,
		boolOperand,
	)
}

func analyzeLogicalAnd(ctx context.Context[parser.ILogicalAndExpressionContext]) {
	equalities := ctx.AST.AllEqualityExpression()
	for _, equality := range equalities {
		analyzeEquality(ctx.Child(equality))
	}
	validateType(ctx, equalities, "and", types.InferEquality, boolOperand)
}

func analyzeEquality(ctx context.Context[parser.IEqualityExpressionContext]) {
	relExpressions := ctx.AST.AllRelationalExpression()
	for _, relational := range relExpressions {
		analyzeRelational(ctx.Child(relational))
	}
	if chainedComparison(ctx, len(relExpressions)) {
		return
	}
	validateType(
		ctx,
		relExpressions,
		getEqualityOperator(ctx.AST),
		types.InferRelational,
		anyOperand,
	)
	checkNaNComparison(ctx, relExpressions, getEqualityOperator(ctx.AST))
}

// chainedComparison rejects a comparison with more than two operands, such as
// a < b < c, and reports whether it did.
func chainedComparison[T antlr.ParserRuleContext](
	ctx context.Context[T],
	operands int,
) bool {
	if operands <= 2 {
		return false
	}
	ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
		ctx.AST,
		"comparisons cannot be chained, join each comparison with 'and'",
	))
	return true
}

// checkNaNComparison rejects a comparison with operator op that has the NaN constant as
// an operand. Such a comparison always has the same result. The error names the
// constant as the code wrote it, and the module's is_nan when the module has one.
func checkNaNComparison[T, O antlr.ParserRuleContext](
	ctx context.Context[T],
	operands []O,
	op string,
) {
	if len(operands) != 2 {
		return
	}
	for i, operand := range operands {
		if value, ok := ctx.FloatConstant(operand); !ok || !math.IsNaN(value) {
			continue
		}
		primary, _ := parser.SoleOperand(operand)
		qid := primary.QualifiedIdentifier()
		head, _ := parser.QualifiedNameParts(qid)
		check, imported := "is_nan from the math module", false
		if module, err := ctx.Scope.Resolve(ctx, head); err == nil {
			if _, err := module.Resolve(ctx, "is_nan"); err == nil {
				check, imported = head+".is_nan", true
			}
		}
		if op == "!=" {
			check = "not " + check
		}
		d := codes.NaNComparison.Atf(
			ctx.AST,
			"%s with %s is always %t, use %s instead",
			op,
			qid.GetText(),
			op == "!=",
			check,
		)
		if imported && (op == "==" || op == "!=") {
			d = d.WithFix(ctx.AST, check+"("+sourceText(operands[1-i])+")")
		}
		ctx.Diagnostics.Add(d)
		return
	}
}

func analyzeRelational(ctx context.Context[parser.IRelationalExpressionContext]) {
	additives := ctx.AST.AllAdditiveExpression()
	for _, additive := range additives {
		analyzeAdditive(ctx.Child(additive))
	}
	if chainedComparison(ctx, len(additives)) {
		return
	}
	validateType(
		ctx,
		additives,
		getRelationalOperator(ctx.AST),
		types.InferAdditive,
		numericOperand,
	)
	checkNaNComparison(ctx, additives, getRelationalOperator(ctx.AST))
}

func analyzeAdditive(ctx context.Context[parser.IAdditiveExpressionContext]) {
	mults := ctx.AST.AllMultiplicativeExpression()
	for _, multiplicative := range mults {
		analyzeMultiplicative(ctx.Child(multiplicative))
	}
	// Only '+' accepts strings.
	op := getAdditiveOperator(ctx.AST)
	want := numericOperand
	if op == "+" {
		want = numericOrStringOperand
	}
	validateType(ctx, mults, op, types.InferMultiplicative, want)
}

func analyzeMultiplicative(
	ctx context.Context[parser.IMultiplicativeExpressionContext],
) {
	unaries := ctx.AST.AllUnaryExpression()
	for _, unary := range unaries {
		analyzeUnary(ctx.Child(unary))
	}
	validateType(
		ctx,
		unaries,
		getMultiplicativeOperator(ctx.AST),
		types.InferFromUnaryExpression,
		numericOperand,
	)
	checkOperators(ctx, unaries)
}

// checkReading reports operand, of type t, when it is a reading in °C or °F in a
// product or a power in the unit result. Such a unit does not count from absolute zero,
// so only a result in the same unit or in none is right.
func checkReading[N, O antlr.ParserRuleContext](
	ctx context.Context[N],
	operand O,
	t basetypes.Type,
	result *basetypes.Unit,
) {
	unit := t.Unwrap().Unit
	if !basetypes.UnitsIncompatible(unit, result) || !CountsFromOffset(unit) ||
		!IsReading(ctx, operand) {
		return
	}
	name := sourceText(operand)
	ctx.Diagnostics.Add(codes.DimensionMismatch.Atf(
		operand,
		"%s is a reading in %s, and a product or a power needs a difference, such as "+
			"(%s - 0%s), or an absolute temperature",
		name, unit.Name, name, basetypes.LiteralUnit(unit).Name,
	))
}

// CountsFromOffset reports whether unit is °C or °F.
func CountsFromOffset(unit *basetypes.Unit) bool {
	return unit != nil && unit.Scale == 0 &&
		unit.Dimensions.Equal(basetypes.DimTemperature)
}

// IsReading reports whether the value of node in °C or °F comes from a channel or a
// parameter. A difference does not.
func IsReading[N antlr.ParserRuleContext](
	ctx context.Context[N],
	node antlr.Tree,
) bool {
	switch n := node.(type) {
	case nil:
		return false
	case parser.IUnaryExpressionContext:
		if !CountsFromOffset(ctx.TypeMap[n].Unwrap().Unit) {
			return false
		}
	case parser.IAdditiveExpressionContext:
		if len(n.AllMINUS()) > 0 {
			return false
		}
	case parser.IPrimaryExpressionContext:
		if name := parser.PrimaryName(n); name.Head != "" {
			sym, err := ctx.Scope.ResolveName(ctx, name, symbol.WithoutUsageTracking)
			return err == nil && (sym.Reading || sym.Kind == symbol.KindInput ||
				tracksChannelRead(sym))
		}
	}
	return lo.SomeBy(node.GetChildren(), func(child antlr.Tree) bool {
		return IsReading(ctx, child)
	})
}

// checkOperators checks each operator of a chain of '*', '/', and '%'. The left operand
// of each has the unit of the chain to its left.
func checkOperators(
	ctx context.Context[parser.IMultiplicativeExpressionContext],
	unaries []parser.IUnaryExpressionContext,
) {
	chain := types.InferMultiplicative(ctx)
	hasProduct := len(ctx.AST.AllSTAR())+len(ctx.AST.AllSLASH()) > 0 &&
		!ctx.Config.UnitlessProducts
	operators := types.MultiplicativeOperators(ctx.AST)
	operands := lo.Map(
		unaries,
		func(unary parser.IUnaryExpressionContext, _ int) basetypes.Type {
			return types.InferFromUnaryExpression(ctx.Child(unary))
		},
	)
	left := operands[0].Unwrap()
	for i, op := range operators {
		right := operands[i+1].Unwrap()
		if op == "%" && hasProduct {
			if !units.ValidateBinaryOp(ctx, op, left, right) {
				return
			}
			reportOperands(ctx, unaries[0], unaries[i+1], left, right)
		}
		unit, from := types.OperatorUnit(ctx.Config, op, left.Unit, right.Unit)
		CheckCancelledUnits(ctx, chain, unit, from)
		left.Unit = unit
	}
	for i, operand := range operands {
		result := chain.Unwrap().Unit
		if hasProduct {
			// Beside a temperature in another unit, a reading is wrong in any result.
			result = lo.CoalesceOrEmpty(temperatureBeside(operand, operands), result)
		}
		checkReading(ctx, unaries[i], operand, result)
	}
}

// temperatureBeside returns the first unit of operands that holds a temperature in
// another unit than operand, such as K or 1/K beside °C. It returns nil when there is
// none.
func temperatureBeside(
	operand basetypes.Type,
	operands []basetypes.Type,
) *basetypes.Unit {
	for _, other := range operands {
		unit := other.Unwrap().Unit
		if unit != nil && unit.Dimensions.Temperature != 0 &&
			basetypes.UnitsIncompatible(operand.Unwrap().Unit, unit) {
			return unit
		}
	}
	return nil
}

func analyzePower(ctx context.Context[parser.IPowerExpressionContext]) {
	if postfix := ctx.AST.PostfixExpression(); postfix != nil {
		analyzePostfix(ctx.Child(postfix))
	}
	exponent := ctx.AST.UnaryExpression()
	if exponent != nil {
		analyzeUnary(ctx.Child(exponent))
	}

	if ctx.AST.CARET() == nil || exponent == nil {
		return
	}
	base := types.InferPostfix(ctx.Child(ctx.AST.PostfixExpression()))
	exp := types.InferFromUnaryExpression(ctx.Child(exponent)).UnwrapChan()
	for _, t := range []basetypes.Type{base.UnwrapChan(), exp} {
		invalid := t.Unwrap()
		// The runtimes have no element-wise power.
		if invalid.IsNumeric() && t.Kind == basetypes.KindSeries {
			invalid = t
		} else if !invalid.IsValid() || invalid.IsNumeric() {
			continue
		}
		ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
			ctx.AST,
			"cannot use %s in ^ operation",
			invalid,
		))
		return
	}
	if err := units.ValidatePowerOp(exp.Unwrap()); err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
	}
	checkReading(ctx, ctx.AST.PostfixExpression(), base, types.InferPower(ctx).Unit)
}

func analyzeUnary(ctx context.Context[parser.IUnaryExpressionContext]) {
	if innerUnary := ctx.AST.UnaryExpression(); innerUnary != nil {
		childCtx := ctx.Child(innerUnary)
		analyzeUnary(childCtx)
		checkUnaryOperand(ctx, types.InferFromUnaryExpression(childCtx))
		return
	}
	if power := ctx.AST.PowerExpression(); power != nil {
		analyzePower(ctx.Child(power))
	}
}

// checkUnaryOperand adds a diagnostic when operandType does not fit the operator of
// the unary expression: numeric for '-' and boolean for 'not'.
func checkUnaryOperand(
	ctx context.Context[parser.IUnaryExpressionContext],
	operandType basetypes.Type,
) {
	switch {
	case ctx.AST.MINUS() != nil:
		if !types.Numeric(ctx.Constraints, operandType, ctx.AST) {
			ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
				ctx.AST,
				"operator - not supported for type %s",
				operandType,
			))
		}
	case ctx.AST.NOT() != nil:
		if !types.Bool(ctx.Constraints, operandType, ctx.AST) {
			ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
				ctx.AST,
				"operator 'not' requires boolean operand, received %s",
				operandType,
			))
		}
	}
}

// AnalyzeIndex analyzes a series index or slice bound and reports an error if its type
// is not an integer. A literal index takes the type i32.
func AnalyzeIndex[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) {
	exprCtx := ctx.Child(expr)
	Analyze(exprCtx)
	t := types.InferFromExpression(exprCtx).UnwrapChan()
	if !t.IsValid() {
		return
	}
	if !resolveConstraint(t).IsInteger() {
		ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
			expr,
			"series index must be an integer type, got %s",
			t,
		))
		return
	}
	if t.Kind != basetypes.KindVariable || !parser.IsLiteral(expr) {
		return
	}
	// The series host functions take an i32, so a literal index needs no conversion.
	if err := ctx.Constraints.AddEquality(
		t,
		basetypes.I32(),
		expr,
		"series index",
	); err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, expr))
	}
}

func analyzePostfix(ctx context.Context[parser.IPostfixExpressionContext]) {
	if primary := ctx.AST.PrimaryExpression(); primary != nil {
		analyzePrimary(ctx.Child(primary))
	}
	for _, indexOrSlice := range ctx.AST.AllIndexOrSlice() {
		for _, expr := range indexOrSlice.AllExpression() {
			AnalyzeIndex(ctx, expr)
		}
	}
	checkIndexed(ctx)

	funcCalls := ctx.AST.AllFunctionCallSuffix()
	analyzeCallArguments(ctx, funcCalls)
	if len(funcCalls) == 0 {
		return
	}
	if call, callee := nonFunctionCall(ctx.AST); call != nil {
		ctx.Diagnostics.Add(codes.NotCallable.Atf(
			call,
			"cannot call non-function %s",
			callee,
		))
		return
	}
	primary := ctx.AST.PrimaryExpression()
	name := parser.PrimaryName(primary)
	funcName := name.String()
	scope, err := ctx.ResolveName(name)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, primary))
		return
	}
	if scope.Kind != symbol.KindFunction {
		ctx.Diagnostics.Add(codes.NotCallable.Atf(
			funcCalls[0],
			"cannot call non-function %s of type %s",
			funcName,
			scope.Type,
		))
		return
	}
	if RejectNamedArguments(ctx, funcCalls[0], funcName) {
		return
	}
	passed := symbol.CallArguments(funcCalls[0])
	fnType, args := structs.Expand(
		ctx,
		"func",
		funcName,
		basetypes.Freshen(scope.Type, ctx.ScopedKey("call", funcCalls[0])),
		passed,
		"",
	)
	analyzeStructFieldValues(ctx, fnType, args)
	AnalyzeCallSite(ctx, scope, funcName, fnType, args, passed, funcCalls[0])
}

// checkIndexed reports each index or slice in ctx of a value that is not a series.
func checkIndexed(ctx context.Context[parser.IPostfixExpressionContext]) {
	if len(ctx.AST.AllIndexOrSlice()) == 0 {
		return
	}
	types.InferIndexed(ctx, func(op parser.IIndexOrSliceContext, t basetypes.Type) {
		if t.Kind == basetypes.KindSeries || t.Kind == basetypes.KindVariable ||
			!t.IsValid() {
			return
		}
		operation := "index"
		if op.COLON() != nil {
			operation = "slice"
		}
		ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
			op, "cannot %s %s, only a series", operation, t,
		))
	})
}

// analyzeCallArguments analyzes each argument of funcCalls that is not a struct or a
// channel that a declared function takes.
func analyzeCallArguments(
	ctx context.Context[parser.IPostfixExpressionContext],
	funcCalls []parser.IFunctionCallSuffixContext,
) {
	for c, funcCall := range funcCalls {
		if argList := funcCall.ArgumentList(); argList != nil {
			for i, expr := range argList.AllExpression() {
				if c == 0 && analyzeParamArgument(ctx, i, expr) {
					continue
				}
				Analyze(ctx.Child(expr))
			}
		}
	}
}

// analyzeParamArgument checks expr, argument i of the call in ctx, when its parameter
// needs no analysis of it as a value, and reports whether it did.
func analyzeParamArgument(
	ctx context.Context[parser.IPostfixExpressionContext],
	i int,
	expr parser.IExpressionContext,
) bool {
	callee, param, ok := calleeParam(ctx, i)
	if !ok {
		return false
	}
	// The check of the call analyzes the fields of a struct argument.
	if param.Type.Kind == basetypes.KindStruct {
		return true
	}
	n := parser.ExpressionName(parser.Unparen(expr))
	if callee.AST == nil || param.Type.Kind != basetypes.KindChan || n.Head == "" {
		return false
	}
	// The declared function reads or writes the channel, not this call.
	sym, err := ctx.ResolveName(n)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, expr))
		return true
	}
	argCtx := ctx.Child(expr)
	if !argCtx.RejectStruct(sym, n.String()) {
		types.CheckChannel(argCtx, sym)
	}
	return true
}

// calleeParam returns the function that the call in ctx calls and its parameter i.
func calleeParam(
	ctx context.Context[parser.IPostfixExpressionContext],
	i int,
) (*symbol.Symbol, basetypes.Param, bool) {
	n := parser.PrimaryName(ctx.AST.PrimaryExpression())
	if n.Head == "" {
		return nil, basetypes.Param{}, false
	}
	callee, err := ctx.Scope.ResolveMember(ctx, n.Head, n.Tail)
	if err != nil || callee.Kind != symbol.KindFunction ||
		i >= len(callee.Type.Inputs) {
		return nil, basetypes.Param{}, false
	}
	return callee, callee.Type.Inputs[i], true
}

// analyzeStructFieldValues analyzes the values in args that a call gives to the fields
// of its struct parameters.
func analyzeStructFieldValues(
	ctx context.Context[parser.IPostfixExpressionContext],
	fnType basetypes.Type,
	args []symbol.Argument,
) {
	for _, arg := range args {
		if _, field := arg.AST.(parser.IStructFieldValueContext); !field {
			continue
		}
		if param, _ := fnType.Inputs.Get(
			arg.Name,
		); param.Type.Kind != basetypes.KindChan {
			Analyze(ctx.Child(arg.Expr))
			continue
		}
		// The function that takes the channel reads or writes it, not this call.
		if _, err := ctx.ResolveName(parser.ExpressionName(arg.Expr)); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, arg.Expr))
		}
	}
}

// RejectNamedArguments reports a call of the function name that names its arguments.
func RejectNamedArguments[T antlr.ParserRuleContext](
	ctx context.Context[T],
	call parser.IFunctionCallSuffixContext,
	name string,
) bool {
	values := call.NamedInputValues()
	if values == nil {
		return false
	}
	// SY-4390 adds named arguments for a function in an expression.
	ctx.Diagnostics.Add(codes.NotCallable.Atf(
		values, "function '%s' cannot take named arguments in an expression", name,
	).WithNote("pass the arguments by position"))
	return true
}

// nonFunctionCall returns the first call in postfix whose callee is not a name, and the
// callee's source text. Only a name can refer to a function. It returns nil when every
// call is valid.
func nonFunctionCall(
	postfix parser.IPostfixExpressionContext,
) (parser.IFunctionCallSuffixContext, string) {
	named := parser.PrimaryName(postfix.PrimaryExpression()).Head != ""
	var callee strings.Builder
	for i, child := range postfix.GetChildren() {
		rule, ok := child.(antlr.ParserRuleContext)
		if !ok {
			continue
		}
		if call, isCall := rule.(parser.IFunctionCallSuffixContext); isCall &&
			(i != 1 || !named) {
			return call, callee.String()
		}
		callee.WriteString(rule.GetText())
	}
	return nil, ""
}

// AnalyzeCallSite checks a call to callee and records the call edge. fnType may be a
// freshened copy of callee.Type.
func AnalyzeCallSite[T antlr.ParserRuleContext](
	ctx context.Context[T],
	callee *symbol.Symbol,
	funcName string,
	fnType basetypes.Type,
	args, passed []symbol.Argument,
	site antlr.ParserRuleContext,
) {
	callerFn, err := ctx.Scope.ClosestAncestorOfKind(symbol.KindFunction)
	if err != nil && !errors.Is(err, query.ErrNotFound) {
		panic(err)
	}
	if callerFn != nil && callee.Exec == symbol.ExecFlow {
		ctx.Diagnostics.Add(codes.NotCallable.Atf(
			ctx.AST,
			"function '%s' cannot be called inside a func block. Use it as a flow statement instead: %s().",
			funcName,
			funcName,
		))
		return
	}
	switch {
	case isBuiltinLen(callee, funcName):
		analyzeLen(ctx, funcName, fnType, args, site)
	case hasMultipleNamedOutputs(fnType):
		ctx.Diagnostics.Add(
			codes.NotCallable.Atf(
				site,
				"not callable: function %s has more than one named output",
				funcName,
			),
		)
	default:
		AnalyzeCall(
			ctx,
			"func",
			funcName,
			fnType,
			args,
			callee.AnalyzeArguments,
			site,
			"",
			callee.ReciprocalInput,
		)
	}
	if callerFn == nil {
		return
	}
	argChannels := buildArgChannels(ctx, callee, passed)
	propagateChannelsWithArgMap(callerFn, callee, argChannels)
	*ctx.CallEdges = append(*ctx.CallEdges, context.CallEdge{
		Caller:      callerFn,
		Callee:      callee,
		CallSite:    ctx.AST,
		ArgChannels: argChannels,
	})
}

// isBuiltinLen reports whether callee, called as funcName, is the builtin len. A
// declared function can take its name.
func isBuiltinLen(callee *symbol.Symbol, funcName string) bool {
	return callee.AST == nil && (funcName == "len" || funcName == "series.len")
}

// analyzeLen checks a call of the function len, which takes one series, or one string
// when funcName is len.
func analyzeLen[T antlr.ParserRuleContext](
	ctx context.Context[T],
	funcName string,
	fnType basetypes.Type,
	args []symbol.Argument,
	site antlr.ParserRuleContext,
) {
	signature := ir.FormatFunctionSignature(funcName, fnType)
	bound := bindArguments(ctx, "func", funcName, fnType, args, signature, "")
	if len(bound) == 0 {
		if len(args) == 0 && len(fnType.Inputs) > 0 {
			ctx.Diagnostics.Add(codes.FuncArgMissing.Atf(
				site,
				"missing required argument: parameter '%s' of func '%s'",
				fnType.Inputs[0].Name,
				funcName,
			).WithNote("signature: " + signature))
		}
		return
	}
	arg := bound[0].arg
	t := types.InferFromExpression(ctx.Child(arg.Expr)).UnwrapChan()
	switch {
	case t.Kind == basetypes.KindSeries,
		t.Kind == basetypes.KindString && funcName == "len",
		!t.IsValid(),
		t.Kind == basetypes.KindVariable && t.Constraint == nil:
		return
	}
	want := "a series or a str"
	if funcName != "len" {
		want = "a series"
	}
	ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
		arg.AST,
		"argument of '%s' must be %s, got %s",
		funcName,
		want,
		t,
	).WithNote("signature: " + signature))
}

// hasMultipleNamedOutputs reports whether t has multiple or non-default named outputs.
func hasMultipleNamedOutputs(t basetypes.Type) bool {
	_, hasDefault := t.Outputs.Get(ir.DefaultOutputParam)
	return len(t.Outputs) > 1 || (len(t.Outputs) == 1 && !hasDefault)
}

// inDeclaredFunction reports whether scope is in the body of a func declaration. A flow
// expression is also a function, but its variable reads become inputs.
func inDeclaredFunction(scope *symbol.Symbol) bool {
	fn, err := scope.ClosestAncestorOfKind(symbol.KindFunction)
	if err != nil {
		return false
	}
	_, ok := fn.AST.(parser.IFunctionDeclarationContext)
	return ok
}

func analyzeNamedPrimary(
	ctx context.Context[parser.IPrimaryExpressionContext],
	n parser.Name,
) {
	resolved, err := ctx.ResolveName(n)
	if err != nil {
		d := diagnostics.Error(err, ctx.AST)
		if _, ok := units.Resolve(n.String()); ok && !n.Callee &&
			isLaterFactor(ctx.AST) {
			d = d.WithFix(ctx.AST, "1"+n.String())
		}
		ctx.Diagnostics.Add(d)
		return
	}
	if ctx.RejectStruct(resolved, n.String()) {
		return
	}
	if !n.Callee && rejectNonValue(ctx, n, resolved) {
		return
	}
	if resolved.Kind == symbol.KindVariable && resolved.AST != nil &&
		resolved.IsComputed() && inDeclaredFunction(ctx.Scope) {
		*ctx.VarReads = append(
			*ctx.VarReads,
			context.VarRead{Var: resolved, Site: ctx.AST},
		)
	}
	if tracksChannelRead(resolved) {
		if !ctx.KeyOnly {
			types.CheckChannel(ctx, resolved)
		}
		recordChannelRead(ctx.Scope, resolved)
	}
}

// isLaterFactor reports whether an operator of a product comes before node, as before h
// in 50km/h.
func isLaterFactor(node antlr.Tree) bool {
	parent := node.GetParent()
	for parent != nil && parent.GetChild(0) == node {
		node, parent = parent, parent.GetParent()
	}
	_, ok := parent.(parser.IMultiplicativeExpressionContext)
	return ok
}

// rejectNonValue reports the name n of a function or a module that is read as a value,
// and reports whether it did.
func rejectNonValue(
	ctx context.Context[parser.IPrimaryExpressionContext],
	n parser.Name,
	resolved *symbol.Symbol,
) bool {
	switch resolved.Kind {
	case symbol.KindFunction:
		ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
			ctx.AST, "cannot use function '%s' as a value", n,
		).WithNote("call it with " + n.String() + "()"))
	case symbol.KindModule, symbol.KindModuleAlias:
		ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
			ctx.AST, "cannot use module '%s' as a value", n,
		))
	case symbol.KindVariable, symbol.KindStatefulVariable, symbol.KindChannel,
		symbol.KindBlock, symbol.KindInput, symbol.KindOutput, symbol.KindSequence,
		symbol.KindStage, symbol.KindConstant, symbol.KindLoop, symbol.KindLoopVariable,
		symbol.KindAmbient, symbol.KindStruct:
		return false
	default:
		panic("unknown symbol kind " + resolved.Kind.String())
	}
	return true
}

// recordChannelRead records that the function that encloses scope reads the channel
// resolved.
func recordChannelRead(scope, resolved *symbol.Symbol) {
	fn, fnErr := scope.ClosestAncestorOfKind(symbol.KindFunction)
	if fnErr != nil && !errors.Is(fnErr, query.ErrNotFound) {
		panic(fnErr)
	}
	if fn == nil {
		return
	}
	// Use SourceID if available, otherwise use symbol's own ID
	readID := uint32(resolved.ID)
	if resolved.SourceID != nil {
		readID = uint32(*resolved.SourceID)
	}
	fn.Channels.Read[readID] = resolved.Name
}

func analyzePrimary(ctx context.Context[parser.IPrimaryExpressionContext]) {
	if n := parser.PrimaryName(ctx.AST); n.Head != "" {
		analyzeNamedPrimary(ctx, n)
		return
	}
	if value := ctx.AST.StructValue(); value != nil {
		ctx.Diagnostics.Add(codes.StructValue.Atf(value,
			"a struct value is valid only as the whole value of a top-level variable "+
				"or as an argument for a struct parameter"))
		return
	}
	if lit := ctx.AST.Literal(); lit != nil {
		analyzeLiteral(ctx, lit)
		return
	}
	if expr := ctx.AST.Expression(); expr != nil {
		Analyze(ctx.Child(expr))
		return
	}
	if typeCast := ctx.AST.TypeCast(); typeCast != nil {
		if expr := typeCast.Expression(); expr != nil {
			analyzeTypeCast(ctx, expr, typeCast.Type_())
		}
	}
}

// analyzeLiteral checks the unit of a numeric literal and the format of a string
// literal, and analyzes the elements of a series literal.
func analyzeLiteral(
	ctx context.Context[parser.IPrimaryExpressionContext],
	lit parser.ILiteralContext,
) {
	if number := lit.NumericLiteral(); number != nil {
		checkLiteralUnit(ctx, number)
	}
	if strTerm := parser.StringTerminal(lit); strTerm != nil {
		analyzeFmtStrLiteral(ctx, strTerm)
	}
	if series := lit.SeriesLiteral(); series != nil &&
		series.ExpressionList() != nil {
		for _, element := range series.ExpressionList().AllExpression() {
			Analyze(ctx.Child(element))
		}
		reportElements(ctx, series.ExpressionList().AllExpression())
	}
}

// analyzeTypeCast analyzes expr, and checks its cast to the type of typeCtx when
// typeCtx is not nil.
func analyzeTypeCast(
	ctx context.Context[parser.IPrimaryExpressionContext],
	expr parser.IExpressionContext,
	typeCtx parser.ITypeContext,
) {
	Analyze(ctx.Child(expr))
	sourceType := types.InferFromExpression(ctx.Child(expr)).UnwrapChan()
	if typeCtx == nil {
		return
	}
	// bool casting is not allowed. User should explicitly define their numeric
	// comparison. E.g. `x != 0` or `y == 1.0001`
	if prim := typeCtx.PrimitiveType(); prim != nil && prim.BOOL() != nil {
		ctx.Diagnostics.Add(boolCastError(ctx, expr, sourceType))
		return
	}
	targetType, err := types.InferFromTypeContext(typeCtx)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, typeCtx))
		return
	}
	if !isValidCast(sourceType, targetType) {
		ctx.Diagnostics.Add(
			codes.InvalidCast.Atf(
				ctx.AST,
				"cannot cast %s to %s",
				sourceType,
				targetType,
			),
		)
		return
	}
	if basetypes.TemperaturesDiffer(sourceType.Unit, targetType.Unit) &&
		!checkTemperature(ctx, expr, sourceType, targetType) {
		return
	}
	ReportConversion(ctx, expr, sourceType, targetType)
	if _, ok := ctx.FloatConstant(expr); ok && targetType.IsInteger() {
		ctx.Diagnostics.Add(codes.InvalidCast.Atf(
			ctx.AST,
			"cannot cast %s to %s: NaN and infinity have no integer value",
			expr.GetText(),
			targetType,
		))
		return
	}
	if sourceType.Kind == basetypes.KindBool &&
		targetType.IsNumeric() &&
		targetType.Kind != basetypes.KindU8 {
		ctx.Diagnostics.Add(codes.BoolCast.Atf(
			ctx.AST,
			"bool to %s is experimental; a future release may only allow "+
				"bool to u8",
			targetType,
		).
			WithFix(expr, "u8("+sourceText(expr)+")"))
	}
}

// boolCastError returns the diagnostic of a cast of expr, of type sourceType, to bool.
// A numeric expr gets a fix that compares it explicitly.
func boolCastError(
	ctx context.Context[parser.IPrimaryExpressionContext],
	expr parser.IExpressionContext,
	sourceType basetypes.Type,
) diagnostics.Diagnostic {
	d := codes.InvalidCast.Atf(ctx.AST,
		"boolean conversions are not supported; define the "+
			"comparison explicitly")
	if !sourceType.IsNumeric() {
		return d
	}
	fix := func(text string) diagnostics.Diagnostic {
		if !wholeExpression(ctx.AST) {
			text = "(" + text + ")"
		}
		return d.WithFix(ctx.AST, text)
	}
	d = fix(sourceText(expr) + " != 0")
	if sourceType.IsFloat() {
		abs, imports := ctx.ModuleMember("math", "abs")
		d = fix(abs + "(" + sourceText(expr) + " - 1) < 0.01")
		last := &d.Fixes[len(d.Fixes)-1]
		last.Edits = slices.Concat(imports, last.Edits)
	}
	return d
}

// checkLiteralUnit reports the unit suffix of number when no unit has its name.
func checkLiteralUnit[T antlr.ParserRuleContext](
	ctx context.Context[T],
	number parser.INumericLiteralContext,
) {
	suffix := number.IDENTIFIER()
	if suffix == nil {
		return
	}
	if _, ok := units.Resolve(suffix.GetText()); !ok {
		ctx.Diagnostics.Add(codes.UnknownUnit.Atf(
			number,
			"unknown unit: %s",
			suffix.GetText(),
		))
	}
}

// buildArgChannels extracts channel argument mappings for chan-typed parameters at a
// function call site. Maps are keyed by parameter index (position in the callee's
// input list) so the mapping is valid even when the callee hasn't been fully analyzed
// yet (forward references). The param index is resolved to a symbol ID during
// propagation, when all scopes are guaranteed to exist.
func buildArgChannels[T antlr.ParserRuleContext](
	ctx context.Context[T],
	callee *symbol.Symbol,
	args []symbol.Argument,
) map[int]context.ChannelMapping {
	var (
		argChannels map[int]context.ChannelMapping
		flat        = symbol.FlatParams(callee.Type.Inputs)
	)
	bind := func(name string, channelID uint32, channelName string) {
		if argChannels == nil {
			argChannels = make(map[int]context.ChannelMapping)
		}
		argChannels[flat.GetIndex(name)] = context.ChannelMapping{
			ChannelID:   channelID,
			ChannelName: channelName,
		}
	}
	for _, arg := range args {
		i := arg.Index
		if arg.Name != "" {
			i = callee.Type.Inputs.GetIndex(arg.Name)
		}
		if i < 0 || i >= len(callee.Type.Inputs) {
			continue
		}
		param := callee.Type.Inputs[i]
		if param.Type.Kind == basetypes.KindStruct {
			bindFieldChannels(ctx, param, arg, bind)
			continue
		}
		if param.Type.Kind != basetypes.KindChan {
			continue
		}
		if channelID, channelName, ok := resolveChannelArg(ctx, arg.Expr); ok {
			bind(param.Name, channelID, channelName)
		}
	}
	return argChannels
}

// bindFieldChannels binds the channel that arg gives each chan field of param.
func bindFieldChannels[T antlr.ParserRuleContext](
	ctx context.Context[T],
	param basetypes.Param,
	arg symbol.Argument,
	bind func(name string, channelID uint32, channelName string),
) {
	var (
		holder = structs.Holder(ctx, arg.Expr)
		values = make(map[string]parser.IExpressionContext)
	)
	if value := parser.StructValueOf(arg.Expr); value != nil {
		for _, v := range value.AllStructFieldValue() {
			values[v.IDENTIFIER().GetText()] = v.Expression()
		}
	}
	for _, field := range param.Type.Inputs {
		if field.Type.Kind != basetypes.KindChan {
			continue
		}
		name := symbol.FieldName(param.Name, field.Name)
		if expr, given := values[field.Name]; given {
			if channelID, channelName, ok := resolveChannelArg(ctx, expr); ok {
				bind(name, channelID, channelName)
			}
			continue
		}
		if holder == nil {
			continue
		}
		if sym := holder.Field(field.Name); sym != nil {
			bind(name, channelSource(sym), sym.Name)
		}
	}
}

// resolveChannelArg extracts the channel ID and name from an argument expression.
func resolveChannelArg[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) (uint32, string, bool) {
	n := parser.ExpressionName(parser.Unparen(expr))
	if n.Head == "" {
		return 0, "", false
	}
	sym, err := ctx.Scope.ResolveName(ctx, n)
	if err != nil || sym.Type.Kind != basetypes.KindChan {
		return 0, "", false
	}
	return channelSource(sym), sym.Name, true
}

// channelSource returns the key of the channel that sym names or aliases.
func channelSource(sym *symbol.Symbol) uint32 {
	if sym.SourceID != nil {
		return uint32(*sym.SourceID)
	}
	return uint32(sym.ID)
}

// propagateChannelsWithArgMap copies callee channel accesses to the caller, remapping
// any accesses through chan-typed parameters to the actual channel IDs from the call
// site arguments. This is used during inline propagation at the call site.
// If the callee hasn't been fully analyzed yet (forward reference), inputScopes will
// be empty and no remapping occurs. The post-pass handles that case.
func propagateChannelsWithArgMap(
	caller, callee *symbol.Symbol,
	argChannels map[int]context.ChannelMapping,
) {
	paramMap := ResolveArgChannels(callee, argChannels)
	for id, name := range callee.Channels.Read {
		if mapping, ok := paramMap[int(id)]; ok {
			caller.Channels.Read[mapping.ChannelID] = mapping.ChannelName
		} else {
			caller.Channels.Read[id] = name
		}
	}
	for id, name := range callee.Channels.Write {
		if mapping, ok := paramMap[int(id)]; ok {
			caller.Channels.Write[mapping.ChannelID] = mapping.ChannelName
		} else {
			caller.Channels.Write[id] = name
		}
	}
}

func ResolveArgChannels(
	callee *symbol.Symbol,
	argChannels map[int]context.ChannelMapping,
) map[int]context.ChannelMapping {
	if len(argChannels) == 0 {
		return nil
	}
	inputScopes := lo.Filter(
		callee.FilterChildrenByKind(symbol.KindInput),
		func(input *symbol.Symbol, _ int) bool { return !input.HoldsStruct() },
	)
	resolved := make(map[int]context.ChannelMapping, len(argChannels))
	for paramIdx, mapping := range argChannels {
		if paramIdx < len(inputScopes) {
			resolved[inputScopes[paramIdx].ID] = mapping
		}
	}
	return resolved
}

func isValidCast(source, target basetypes.Type) bool {
	if source.Kind == basetypes.KindSeries || target.Kind == basetypes.KindSeries ||
		target.Kind == basetypes.KindChan {
		return false
	}
	// Constraint unification will handle type variables
	if source.Kind == basetypes.KindVariable || target.Kind == basetypes.KindVariable {
		return true
	}
	if source.Kind == target.Kind {
		return true
	}
	if target.Kind == basetypes.KindString &&
		(source.IsNumeric() || source.Kind == basetypes.KindBool) {
		return true
	}
	if source.Kind == basetypes.KindString || target.Kind == basetypes.KindString {
		return false
	}
	return (source.IsNumeric() || source.Kind == basetypes.KindBool) &&
		target.IsNumeric()
}

// TruthyCondition returns the warning for a non-boolean condition of type t, and false
// for a bool. expr is nil when the condition is not an expression.
func TruthyCondition(
	condition antlr.ParserRuleContext,
	expr parser.IExpressionContext,
	t basetypes.Type,
) (d diagnostics.Diagnostic, ok bool) {
	zero := "0"
	if t.Unwrap().Kind == basetypes.KindString {
		zero = `""`
	} else if !t.IsNumeric() {
		return d, false
	}
	fix, known := literalTruth(expr)
	if !known {
		fix = sourceText(condition) + " != " + zero
	}
	return codes.TruthyCondition.Atf(
		condition,
		"non-boolean condition: deprecated, use an explicit comparison like x != 0",
	).WithFix(condition, fix), true
}

// wholeExpression reports whether node is all of the expression that holds it.
func wholeExpression(node antlr.Tree) bool {
	for {
		parent := node.GetParent()
		if parent == nil || parent.GetChildCount() != 1 {
			return false
		}
		if _, ok := parent.(parser.IExpressionContext); ok {
			return true
		}
		node = parent
	}
}

func sourceText(node antlr.ParserRuleContext) string {
	start, stop := node.GetStart(), node.GetStop()
	return start.GetInputStream().GetText(start.GetStart(), stop.GetStop())
}

// literalTruth returns the bool that the literal expr always is, when it is known.
func literalTruth(expr parser.IExpressionContext) (truth string, ok bool) {
	if expr == nil || !parser.IsLiteral(expr) {
		return "", false
	}
	lit := parser.GetLiteral(expr)
	if number := lit.NumericLiteral(); number != nil {
		digits := number.INTEGER_LITERAL()
		if digits == nil {
			digits = number.FLOAT_LITERAL()
		}
		// A literal that is too large to parse has no known value.
		value, err := strconv.ParseFloat(digits.GetText(), 64)
		return strconv.FormatBool(value != 0), err == nil
	}
	if str := parser.StringTerminal(lit); str != nil {
		body, flags, ok := literal.StripQuotes(str.GetText())
		return strconv.FormatBool(body != ""), ok && !flags.Format
	}
	return "", false
}
