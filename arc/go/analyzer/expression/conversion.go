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
	"math"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
)

// twiceTolerance is how close a factor in the source comes to the factor of a unit
// conversion to be the same one, since people round such factors.
const twiceTolerance = 0.01

// reportedDigits is the number of digits of a number in a report.
const reportedDigits = 6

// ReportConversion adds a warning that value, of type from, converts to the unit of to.
// It adds none when the value does not convert, or when the root of ctx does not report
// conversions (symbol.WithConversionsReported).
func ReportConversion[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	value antlr.ParserRuleContext,
	from, to types.Type,
) {
	if !ctx.Scope.ConversionsReported() {
		return
	}
	source, target := from.Unwrap().Unit, to.Unwrap().Unit
	if !types.WriteConverts(source, target) {
		return
	}
	written := sourceText(value)
	number, ok := numberIn(value, target)
	if !ok {
		ctx.Diagnostics.Add(codes.UnitConverted.Atf(
			value, "%s converts from %s to %s", written, source.Name, target.Name,
		))
		return
	}
	d := codes.UnitConverted.Atf(value, "%s is %s %s", written, number, target.Name)
	if target = types.LiteralUnit(target); target == nil {
		ctx.Diagnostics.Add(d)
		return
	}
	if kept, isUnit := strings.CutSuffix(written, unitOf(value)); isUnit {
		d = d.WithFix(value, kept+target.Name)
	}
	if !to.Unwrap().IsInteger() || !strings.Contains(number, ".") {
		d = d.WithFix(value, number+target.Name)
	}
	ctx.Diagnostics.Add(d)
}

// statesReading reports whether value is one reading whose unit the source states: a
// number, the name of a channel, a parameter, or a typed variable, or a cast of one.
// Math is not one, because it can give a difference.
func statesReading[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	value antlr.ParserRuleContext,
) bool {
	var name parser.Name
	if id, ok := value.(parser.IIdentifierContext); ok {
		name = parser.IdentifierName(id)
	} else if primary, negated := parser.SoleOperand(value); primary == nil {
		return false
	} else if primary.Literal() != nil {
		return true
	} else if name = parser.PrimaryName(primary); negated {
		return false
	} else if cast := primary.TypeCast(); cast != nil {
		return statesReading(ctx, cast.Expression())
	}
	sym, err := ctx.Scope.ResolveName(ctx, name, symbol.WithoutUsageTracking)
	if err != nil {
		return false
	}
	decl, ok := sym.AST.(declaration)
	_, isField := sym.AST.(parser.IStructFieldValueContext)
	return isField || sym.Kind == symbol.KindInput || tracksChannelRead(sym) ||
		ok && (decl.Type_() != nil || parser.IsLiteral(decl.Expression()))
}

// checkTemperature reports value, of type from, when it cannot convert to the
// temperature of to, and returns whether it can.
func checkTemperature[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	value antlr.ParserRuleContext,
	from, to types.Type,
) bool {
	if value == nil {
		value = ctx.AST
	} else if from.Kind != types.KindSeries && to.Kind != types.KindSeries &&
		statesReading(ctx, value) {
		return true
	}
	source, target := from.Unwrap().Unit, to.Unwrap().Unit
	ctx.Diagnostics.Add(codes.DimensionMismatch.Atf(
		value,
		"only one reading converts from %s to %s, because math can give a difference",
		source.Name, target.Name,
	).WithNote("hint: convert each reading first, such as f64 " +
		types.SourceUnit(target).Name + "(reading)"))
	return false
}

// reportWrite reports the conversion of the value of w to the unit of its target.
func reportWrite[T antlr.ParserRuleContext](ctx acontext.Context[T], w Write) {
	if value := valueOf(w); value != nil {
		ReportConversion(ctx, value, w.Source, w.Target)
		return
	}
	if ctx.Scope.ConversionsReported() {
		ctx.Diagnostics.Add(codes.UnitConverted.Atf(
			w.AST,
			"the value for %s converts from %s to %s",
			w.Subject, w.Source.Unwrap().Unit.Name, w.Target.Unwrap().Unit.Name,
		))
	}
}

// reportOperands checks two operands that meet in one unit. It reports the conversion
// of the first one when only that one is a literal, else of the second one.
func reportOperands[T, O antlr.ParserRuleContext](
	ctx acontext.Context[T],
	first, second O,
	firstType, secondType types.Type,
) {
	from, to := firstType.Unwrap().Unit, secondType.Unwrap().Unit
	warnConvertedTwice(ctx, first, from, to)
	warnConvertedTwice(ctx, second, to, from)
	if parser.GetLiteralNode(first) != nil && parser.GetLiteralNode(second) == nil {
		ReportConversion(ctx, first, firstType, secondType)
		return
	}
	ReportConversion(ctx, second, secondType, firstType)
}

// reportElements reports the conversion of each of elements, the values of a series
// literal, to the one unit of the series.
func reportElements(
	ctx acontext.Context[parser.IPrimaryExpressionContext],
	elements []parser.IExpressionContext,
) {
	if !ctx.Scope.ConversionsReported() {
		return
	}
	var (
		unit  *types.Unit
		found = make([]types.Type, len(elements))
	)
	for i, element := range elements {
		found[i] = atypes.InferFromExpression(ctx.Child(element)).UnwrapChan()
		unit = types.CommonUnit(unit, found[i].Unit)
	}
	for i, element := range elements {
		ReportConversion(ctx, element, found[i], types.WithUnit(found[i], unit))
	}
}

// numberIn returns the number of the literal value in the unit target, rounded. It
// returns false for a value that is not a number literal.
func numberIn(value antlr.ParserRuleContext, target *types.Unit) (string, bool) {
	lit := parser.GetLiteralNode(value)
	if lit == nil || lit.NumericLiteral() == nil {
		return "", false
	}
	signs, _, _ := strings.Cut(sourceText(value), sourceText(lit))
	parsed, err := literal.ParseNumericSigned(
		lit.NumericLiteral(),
		strings.Count(signs, "-")%2 == 1,
		types.WithUnit(types.F64(), target),
	)
	number, isFloat := parsed.Value.(float64)
	if err != nil || !isFloat {
		return "", false
	}
	return roundedText(number), true
}

// roundedText returns number with at most reportedDigits digits and no exponent.
func roundedText(number float64) string {
	rounded, err := strconv.ParseFloat(
		strconv.FormatFloat(number, 'g', reportedDigits, 64), 64,
	)
	if err != nil {
		rounded = number
	}
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

// unitOf returns the text of the unit of the number literal value.
func unitOf(value antlr.ParserRuleContext) string {
	id := parser.GetLiteralNode(value).NumericLiteral().IDENTIFIER()
	if id == nil {
		return ""
	}
	return id.GetText()
}

// warnConvertedTwice warns when value already multiplies by the factor that converts it
// from the unit from to the unit to.
func warnConvertedTwice[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	value antlr.ParserRuleContext,
	from, to *types.Unit,
) {
	product := parser.GetMultiplicative(value)
	if product == nil || !types.UnitsConvertible(from, to) {
		return
	}
	scaled, factor, ok := scaledValue(product)
	if !ok || math.Abs(factor/types.UnitFactor(from, to)-1) > twiceTolerance {
		return
	}
	ctx.Diagnostics.Add(codes.UnitConvertedTwice.Atf(
		product,
		"%s converts from %s to %s on its own",
		sourceText(scaled), from.Name, to.Name,
	).WithFix(product, sourceText(scaled)))
}

// scaledValue returns the value that product multiplies or divides by a number with no
// unit, and the factor that does the same as a multiplication.
func scaledValue(
	product parser.IMultiplicativeExpressionContext,
) (value antlr.ParserRuleContext, factor float64, ok bool) {
	if len(product.AllUnaryExpression()) != 2 {
		return nil, 0, false
	}
	left, right := product.UnaryExpression(0), product.UnaryExpression(1)
	if len(product.AllSLASH()) == 1 {
		factor, ok = plainNumber(right)
		return left, 1 / factor, ok && factor != 0
	}
	if len(product.AllSTAR()) != 1 {
		return nil, 0, false
	}
	if factor, ok = plainNumber(right); ok {
		return left, factor, true
	}
	factor, ok = plainNumber(left)
	return right, factor, ok
}

// plainNumber returns the value of node when it is a positive number literal with no
// unit. A negative factor never does what a unit conversion does.
func plainNumber(node antlr.ParserRuleContext) (float64, bool) {
	lit := parser.GetLiteralNode(node)
	if lit == nil || lit.NumericLiteral() == nil ||
		lit.NumericLiteral().IDENTIFIER() != nil ||
		strings.HasPrefix(sourceText(node), "-") {
		return 0, false
	}
	number, err := strconv.ParseFloat(lit.NumericLiteral().GetText(), 64)
	return number, err == nil
}
