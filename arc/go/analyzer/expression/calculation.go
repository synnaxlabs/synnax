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
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
)

// Write is a value that goes to a variable, a channel, a parameter, or a function
// result.
type Write struct {
	// AST is where a diagnostic goes.
	AST antlr.ParserRuleContext
	// Expr is the value. It is nil for a value that is not an expression.
	Expr parser.IExpressionContext
	// Source and Target are the types of the value and of the target.
	Source, Target types.Type
	// Subject names the target in a message.
	Subject string
	// Value is a value that is not an expression.
	Value antlr.ParserRuleContext
	// Declaration is where the source types the target. It is nil for no fix.
	Declaration antlr.ParserRuleContext
	// Lowered is set when lowering gives the truncation warning.
	Lowered bool
	// SameDimension is set when the target takes no value in the reciprocal unit.
	SameDimension bool
	// RoundsToZero is set when the known value of a rate has a period that rounds to 0.
	RoundsToZero bool
}

// CheckUnits applies the unit rules to w. ok is false when it reports an error, and
// converts is set when the value converts at run time.
func CheckUnits[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	w Write,
) (converts, ok bool) {
	from, to := w.Source.Unwrap().Unit, w.Target.Unwrap().Unit
	if types.TemperaturesDiffer(from, to) {
		if !checkTemperature(ctx, valueOf(w), w.Source, w.Target) {
			return false, false
		}
	} else if types.UnitsIncompatible(from, to) &&
		(w.SameDimension || w.Target.Kind == types.KindSeries ||
			!types.UnitsReciprocal(from, to)) {
		refuseUnit(ctx, w, codes.DimensionMismatch.Atf(
			w.AST,
			"cannot write %s to %s (%s)",
			from.Name,
			w.Subject,
			to.Name,
		).WithNote(units.KindNote(from, to)))
		return false, false
	}
	if from != nil && to == nil && w.Target.IsNumeric() {
		d := codes.UnitMissing.Atf(
			w.AST, "%s has no unit and cannot take a value in %s", w.Subject, from.Name,
		)
		if inUnit := types.SourceUnit(from); inUnit != nil {
			t := types.Concrete(ctx.Constraints.ApplySubstitutions(w.Target))
			if r, ok := retyped(w, types.WithUnit(t, inUnit)); ok {
				d = d.WithReplacements(r)
			} else {
				d = d.WithNote("hint: declare " + w.Subject + " in " + inUnit.Name)
			}
		}
		refuseUnit(ctx, w, d)
		return false, false
	}
	if from == nil && to != nil && w.Expr != nil {
		warnDroppedUnit(ctx, w, to)
	}
	if !types.WriteConverts(from, to) {
		return false, true
	}
	isLiteral := w.Expr != nil && parser.IsLiteral(w.Expr)
	if w.Expr != nil {
		warnConvertedTwice(ctx, w.Expr, from, to)
		TakeUnit(ctx, w.Expr, to)
	}
	reportWrite(ctx, w)
	if !w.Lowered && truncates(ctx, w, isLiteral) {
		ctx.Diagnostics.Add(truncationOf(ctx, w, from, to, isLiteral))
	}
	return !isLiteral, true
}

// refuseUnit adds d, the error of the write w to a target that does not take the unit
// of its value.
func refuseUnit[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	w Write,
	d diagnostics.Diagnostic,
) {
	t := types.Concrete(ctx.Constraints.ApplySubstitutions(w.Target))
	t.Unit = nil
	// A cast with no unit drops the unit of its value. A series has no cast.
	if value := valueOf(w); value != nil && (t.IsInteger() || t.IsFloat()) {
		d = d.WithFix(value, t.String()+"("+sourceText(value)+")")
	}
	// A literal still takes the number type of the target.
	if err := atypes.CheckConverted(
		ctx.Constraints, w.Target, w.Source, w.AST, "",
	); err != nil {
		d = d.WithNote(err.Error())
	}
	ctx.Diagnostics.Add(d)
}

// truncationOf returns the warning for the write w, which truncates an integer on its
// way from the unit from to to, with each fix that the declaration of the target
// allows.
func truncationOf[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	w Write,
	from, to *types.Unit,
	isLiteral bool,
) diagnostics.Diagnostic {
	d := truncation(w.AST, from, to)
	t := types.Concrete(ctx.Constraints.ApplySubstitutions(w.Target))
	decl, ok := redeclarable(w)
	from, to = types.SourceUnit(from), types.SourceUnit(to)
	if !ok || !t.IsInteger() || from == nil || to == nil {
		return d
	}
	float := diagnostics.Replacement{Node: decl, Text: redeclared(
		decl,
		types.Type{Kind: types.KindF64, Unit: to}.String(),
		sourceText(decl.Expression()),
	)}
	// A value that is not a literal needs a cast that keeps its unit.
	if isLiteral {
		d = d.WithReplacements(float)
	} else if value := valueOf(w); value != nil {
		d = d.WithReplacements(float, diagnostics.Replacement{
			Node: value,
			Text: types.Type{Kind: types.KindF64, Unit: from}.String() +
				"(" + sourceText(value) + ")",
		})
	}
	// A time span has no unit that holds a rate as written.
	if types.UnitsReciprocal(from, to) {
		return d
	}
	init, ok := converted(decl.Expression(), t, to, from)
	if !ok {
		return d
	}
	typ := ""
	if decl.Type_() != nil {
		t.Unit = from
		typ = t.String()
	}
	return d.WithFix(decl, redeclared(decl, typ, init))
}

// warnDroppedUnit warns when the value of w is a cast with no unit of a value in
// another unit of the dimension of to.
func warnDroppedUnit[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	w Write,
	to *types.Unit,
) {
	primary := parser.GetPrimaryExpression(w.Expr)
	if primary == nil || primary.TypeCast() == nil {
		return
	}
	cast := primary.TypeCast()
	value := cast.Expression()
	castType, err := atypes.InferFromTypeContext(cast.Type_())
	if value == nil || err != nil {
		return
	}
	from := ctx.Constraints.ApplySubstitutions(
		atypes.InferFromExpression(ctx.Child(value)),
	).Unwrap().Unit
	if !types.WriteConverts(from, to) {
		return
	}
	d := codes.UnitDropped.Atf(
		w.AST,
		"the cast to %s removes the unit %s, so %s takes the number in %s",
		castType, from.Name, w.Subject, to.Name,
	)
	noFix := types.TemperaturesDiffer(from, to) && !statesReading(ctx, value)
	if to = types.SourceUnit(to); to == nil || noFix {
		ctx.Diagnostics.Add(d)
		return
	}
	castType.Unit = to
	var number parser.INumericLiteralContext
	if parser.IsLiteral(value) {
		number = parser.GetLiteral(value).NumericLiteral()
	}
	// A float literal does not go to an integer without a cast.
	if number == nil || number.INTEGER_LITERAL() == nil && !castType.IsFloat() {
		d = d.WithFix(w.Expr, castType.String()+"("+sourceText(value)+")")
		ctx.Diagnostics.Add(d)
		return
	}
	d = d.WithFix(w.Expr, sourceText(value))
	if to = types.LiteralUnit(to); to != nil {
		digits := strings.TrimSuffix(sourceText(value), number.IDENTIFIER().GetText())
		d = d.WithFix(w.Expr, digits+to.Name)
	}
	ctx.Diagnostics.Add(d)
}

type declaration interface {
	antlr.ParserRuleContext
	IDENTIFIER() antlr.TerminalNode
	Type_() parser.ITypeContext
	Expression() parser.IExpressionContext
}

// redeclarable returns the declaration of the target of w when a literal sets it.
func redeclarable(w Write) (declaration, bool) {
	decl, ok := w.Declaration.(declaration)
	return decl, ok && parser.IsLiteral(decl.Expression())
}

// retyped returns the replacement that gives the target of w the type t.
func retyped(w Write, t types.Type) (r diagnostics.Replacement, ok bool) {
	if typ, ok := w.Declaration.(parser.ITypeContext); ok {
		return diagnostics.Replacement{Node: typ, Text: t.String()}, true
	}
	decl, ok := redeclarable(w)
	if !ok {
		return r, false
	}
	text := redeclared(decl, t.String(), sourceText(decl.Expression()))
	return diagnostics.Replacement{Node: decl, Text: text}, true
}

// valueOf returns the node of the value of w, or nil for a value with no node.
func valueOf(w Write) antlr.ParserRuleContext {
	if w.Expr != nil {
		return w.Expr
	}
	return w.Value
}

// redeclared returns the source of decl with typ and init in place of its own.
func redeclared(decl declaration, typ, init string) string {
	var (
		start = decl.GetStart()
		input = start.GetInputStream()
		name  = decl.IDENTIFIER().GetSymbol()
		rest  = name.GetStop() + 1
	)
	if declared := decl.Type_(); declared != nil {
		rest = declared.GetStop().GetStop() + 1
	}
	if typ != "" {
		typ = " " + typ
	}
	return input.GetText(start.GetStart(), name.GetStop()) + typ +
		input.GetText(rest, decl.Expression().GetStart().GetStart()-1) + init
}

// converted returns the literal init in the unit to, when the number is whole.
func converted(
	init parser.IExpressionContext,
	t types.Type,
	from, to *types.Unit,
) (string, bool) {
	lit := parser.GetLiteral(init)
	if lit == nil || lit.NumericLiteral() == nil {
		return "", false
	}
	if lit.NumericLiteral().IDENTIFIER() != nil {
		t.Unit = to
		parsed, err := literal.ParseConst(init, t)
		inUnit := types.LiteralUnit(to)
		if err != nil || parsed.Truncated || inUnit == nil {
			return "", false
		}
		return fmt.Sprintf("%d%s", parsed.Value, inUnit.Name), true
	}
	number, err := strconv.ParseFloat(sourceText(init), 64)
	if err != nil {
		return "", false
	}
	number = types.ConvertReading(number, from, to)
	if !literal.IsExactInteger(number) {
		return "", false
	}
	return strconv.FormatInt(int64(math.Round(number)), 10), true
}

// truncates reports whether w drops a part of a unit from an integer.
func truncates[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	w Write,
	isLiteral bool,
) bool {
	from, to := w.Source.Unwrap().Unit, w.Target.Unwrap().Unit
	// The period of a rate rounds, so only a known value that rounds to 0 loses it.
	if types.UnitsReciprocal(from, to) {
		return w.RoundsToZero || isLiteral && literalTruncates(ctx, w)
	}
	if !integersTruncate(ctx, w.Source, w.Target) {
		return false
	}
	return !isLiteral || seriesToSeries(w) || literalTruncates(ctx, w)
}

func literalTruncates[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	w Write,
) bool {
	parsed, err := literal.ParseConst(
		w.Expr,
		ctx.Constraints.ApplySubstitutions(w.Target),
	)
	return err == nil && parsed.Truncated
}

func integersTruncate[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	from, to types.Type,
) bool {
	fromUnit, toUnit := from.Unwrap().Unit, to.Unwrap().Unit
	if !types.UnitsConvertible(fromUnit, toUnit) &&
		!types.TemperaturesDiffer(fromUnit, toUnit) {
		return false
	}
	// When 1 stays whole in the new unit, every integer does.
	one := types.ConvertReading(1, fromUnit, toUnit)
	if one == math.Trunc(one) {
		return false
	}
	for _, t := range []types.Type{from, to} {
		t = types.Concrete(ctx.Constraints.ApplySubstitutions(t).Unwrap())
		if !t.IsInteger() {
			return false
		}
	}
	return true
}

// truncation returns the warning for an integer that converts from the unit from to to.
func truncation(
	ast antlr.ParserRuleContext,
	from, to *types.Unit,
) diagnostics.Diagnostic {
	if types.UnitsReciprocal(from, to) {
		return codes.UnitPrecisionLoss.Atf(
			ast, "the period of a rate in %s rounds to 0 %s", from.Name, to.Name,
		)
	}
	return codes.UnitPrecisionLoss.Atf(
		ast,
		"unit conversion from %s to %s truncates an integer toward zero",
		from.Name, to.Name,
	)
}

// CheckOperandUnits checks the operand that converts to the unit of the other operand
// of a calculation. It warns when the conversion truncates an integer. Two temperatures
// compare as f64, so they lose nothing.
func CheckOperandUnits[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	left, right types.Type,
) {
	from, to := left.Unwrap().Unit, right.Unwrap().Unit
	if from != nil && to != nil && from.Scale < to.Scale {
		left, right, from, to = right, left, to, from
	}
	if !types.TemperaturesDiffer(from, to) && integersTruncate(ctx, left, right) {
		ctx.Diagnostics.Add(truncation(ctx.AST, from, to))
	}
}

// CheckCancelledUnits checks the result of an operator, of type t, in which units
// cancel. unit and from are what types.OperatorUnit returns for the operator.
func CheckCancelledUnits[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	t types.Type,
	unit, from *types.Unit,
) {
	to := types.PlainNumber()
	if unit != nil {
		to.Name = unit.Name
	}
	source, target := types.WithUnit(t, from), types.WithUnit(t, to)
	ReportConversion(ctx, ctx.AST, source, target)
	if integersTruncate(ctx, source, target) {
		ctx.Diagnostics.Add(truncation(ctx.AST, from, to))
	}
}

func seriesToSeries(w Write) bool {
	return w.Source.Kind == types.KindSeries && w.Target.Kind == types.KindSeries
}
