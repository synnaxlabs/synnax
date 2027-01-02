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
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/set"
)

// castLoops writes a cast between a signed and an unsigned series of one size as a loop
// that casts each element. A v0.62 Core read the bytes of the elements as the other
// type, which gives the same values.
type castLoops struct {
	casts []expression.Cast
	// longest is the length of the longest series that the text can make, or 0 when a
	// series can come from outside the text. Arc makes a new series only from a
	// literal, so the loop fills one of this length, cut to the length of the operand.
	longest int
	taken   set.Set[string]
	scope   *symbol.Symbol
}

func newCastLoops(src Source, a Analysis, renames *Renames) castLoops {
	l := castLoops{
		casts:   a.Casts,
		longest: max(longestSeries(a.AST), 1),
		taken:   set.New(renames.given...),
		scope:   a.Scope,
	}
	for _, c := range renames.channels {
		l.taken.Add(c.Name)
	}
	l.taken.Add(src.graphNames()...)
	identifiers(src.Text, parser.Config{}, func(id identifier) { l.taken.Add(id.name) })
	outside := src.Form == FormModule
	for _, p := range src.Inputs {
		outside = outside || p.Type.Kind == types.KindSeries
	}
	for _, child := range a.Scope.Children() {
		outside = outside || fromStore(child)
	}
	if outside {
		l.longest = 0
	}
	return l
}

// longestSeries returns the length of the longest series literal under node.
func longestSeries(node antlr.Tree) int {
	longest := 0
	if lit, ok := node.(parser.ISeriesLiteralContext); ok &&
		lit.ExpressionList() != nil {
		longest = len(lit.ExpressionList().AllExpression())
	}
	for _, child := range node.GetChildren() {
		longest = max(longest, longestSeries(child))
	}
	return longest
}

// changesSign reports whether cast only read each integer of a series as the integer of
// the same size with the other sign. A cast of literals gave them the new type instead.
func changesSign(cast expression.Cast) bool {
	from, to, operand := cast.Source.Unwrap(), cast.Target.Unwrap(), cast.AST.Expression()
	lit := parser.GetLiteral(operand)
	return cast.Source.Kind == types.KindSeries &&
		cast.Target.Kind == types.KindSeries &&
		(lit == nil || lit.SeriesLiteral() == nil) && !onlyLiterals(operand) &&
		from.IsInteger() && to.IsInteger() && from.Kind != to.Kind &&
		from.Density() == to.Density()
}

// indexOf returns the index of the one element that the text reads of cast, which
// changes the sign of a series, or nil when it reads the series in another way.
func indexOf(cast expression.Cast) parser.IIndexOrSliceContext {
	postfix, ok := cast.AST.GetParent().GetParent().(parser.IPostfixExpressionContext)
	if !ok || postfix.GetChildCount() < 2 || !changesSign(cast) {
		return nil
	}
	index, ok := postfix.GetChild(1).(parser.IIndexOrSliceContext)
	if !ok || index.COLON() != nil {
		return nil
	}
	return index
}

// write returns the statements to put at the offset at, the name of the series that
// they make, and the text that casts one element. It reports false for a cast that it
// cannot move to a statement of its own without a change of the value.
func (l castLoops) write(w castWriter, cast expression.Cast) (
	loop text.Edit,
	name, element string,
	ok bool,
) {
	from, to := cast.Source.Unwrap(), cast.Target.Unwrap()
	if l.longest == 0 || !changesSign(cast) {
		return loop, "", "", false
	}
	stmt := l.statement(cast)
	if stmt == nil || hidesLen(l.scope, stmt) {
		return loop, "", "", false
	}
	free := func(base string) string {
		n := FreeName(base, l.taken.Contains)
		l.taken.Add(n)
		return n
	}
	in, out, index, value := free("cast_in"), free("cast_out"), free("cast_i"),
		free("cast_v")
	element = to.String() + "(" + value + ")"
	if drops(from.Unit, to.Unit) && to.Unit != nil {
		element = to.String() + "(" + unitless(to) + "(" + value + "))"
	}
	start, _ := w.span(stmt)
	line := w.lines[stmt.GetStart().GetLine()-1]
	indent := string(w.runes[line:start])
	if strings.TrimSpace(indent) != "" {
		indent = ""
	}
	opStart, opEnd := w.span(cast.AST.Expression())
	operand := string(w.runes[opStart:opEnd])
	if strings.Contains(operand, "\n") {
		// The parentheses of the cast let a line end in the operand.
		operand = "(" + operand + ")"
	}
	loop = text.Edit{Start: start, End: start, Text: strings.Join([]string{
		in + " := " + operand,
		out + " := [" + to.String() + "(0)" + strings.Repeat(", 0", l.longest-1) +
			"][0:len(" + in + ")]",
		"for " + index + ", " + value + " := " + in + " {",
		"    " + out + "[" + index + "] = " + element,
		"}",
		"",
	}, "\n"+indent)}
	return loop, out, element, true
}

// statement returns the statement that a loop for cast can stand before, or nil when
// the operand would then run at another time, or not hold the same values.
func (l castLoops) statement(cast expression.Cast) antlr.ParserRuleContext {
	operand := cast.AST.Expression()
	for _, c := range l.casts {
		inner := c.AST != cast.AST && isUnder(c.AST, operand)
		if inner && (c.Target.Kind == types.KindSeries ||
			types.UnitsReciprocal(c.Source.Unwrap().Unit, c.Target.Unwrap().Unit)) {
			return nil
		}
	}
	var (
		// conditional is true when the statement can skip the cast.
		conditional bool
		first       = true
		start       = cast.AST.GetStart().GetTokenIndex()
	)
	for node := antlr.Tree(cast.AST); node.GetParent() != nil; node = node.GetParent() {
		switch p := node.GetParent().(type) {
		case parser.IExpressionContext:
			first = p.GetStart().GetTokenIndex() == start
		case parser.ILogicalOrExpressionContext:
			conditional = conditional || p.LogicalAndExpression(0) != node
		case parser.ILogicalAndExpressionContext:
			conditional = conditional || p.EqualityExpression(0) != node
		case parser.IElseIfClauseContext:
			conditional = true
		case parser.IForClauseContext:
			// The loop checks a condition again after each pass.
			if p.DECLARE() == nil {
				return nil
			}
		case parser.IStatementContext:
			if _, ok := p.GetParent().(parser.IBlockContext); !ok {
				return nil
			}
			primary := parser.GetPrimaryExpression(operand)
			if conditional && (primary == nil || primary.IDENTIFIER() == nil) {
				return nil
			}
			// A function that runs before the cast can change what the operand reads.
			if callsBefore(p, start) || (!first && callsBefore(operand, -1)) {
				return nil
			}
			return p
		}
	}
	return nil
}

// hidesLen reports whether a name that the text declares hides the len of Arc at stmt.
func hidesLen(root *symbol.Symbol, stmt antlr.ParserRuleContext) bool {
	start := stmt.GetStart()
	at := symbol.ScopeAt(root, start.GetLine(), start.GetColumn())
	for ; at != nil && at.Kind != symbol.KindAmbient; at = at.Parent {
		if slices.ContainsFunc(at.Children(), func(s *symbol.Symbol) bool {
			return s.Name == "len"
		}) {
			return true
		}
	}
	return false
}

// isUnder reports whether node stands under root.
func isUnder(node, root antlr.Tree) bool {
	for ; node != nil; node = node.GetParent() {
		if node == root {
			return true
		}
	}
	return false
}

// callsBefore reports whether node has a call of a function other than len that runs
// before the token at index. With an index under 0, it reports any such call.
func callsBefore(node antlr.Tree, index int) bool {
	if call, ok := node.(parser.IPostfixExpressionContext); ok &&
		len(call.AllFunctionCallSuffix()) > 0 &&
		(index < 0 ||
			call.FunctionCallSuffix(0).GetStop().GetTokenIndex() < index) &&
		call.PrimaryExpression().GetText() != "len" {
		return true
	}
	for _, child := range node.GetChildren() {
		if callsBefore(child, index) {
			return true
		}
	}
	return false
}
