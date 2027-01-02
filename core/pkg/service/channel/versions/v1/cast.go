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
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
)

// Cast is a cast in text of a v0.62 Core that the upgrade warns about.
type Cast struct {
	// Text is the cast, and NewText the text with the same value that the upgrade wrote
	// in its place. NewText is empty for a cast that the upgrade kept, since it has no
	// such text.
	Text    string `json:"text"`
	NewText string `json:"new_text,omitempty"`
	// From is the unit that the cast dropped, and To the unit that it gave to the same
	// number, or empty for none. Both are empty for a cast that dropped no unit.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Rate is true for a cast from a rate to a time span.
	Rate bool `json:"rate,omitempty"`
	// Shared is true when the result of the cast was the same series as its operand,
	// the new text makes a copy, and the text writes an element of one of the two.
	Shared bool `json:"shared,omitempty"`
	// Number is true for a kept cast between a series and a number.
	Number bool `json:"number,omitempty"`
	// Unread is true for a kept cast to the time span To, in a text with a failed
	// import, whose operand has no known type.
	Unread bool `json:"unread,omitempty"`
	// Line counts from 1, and Column counts characters from 0.
	Line   int `json:"-"`
	Column int `json:"-"`
}

// report returns the message and the description of the warning about c, which stands
// at the position at in the text that where names.
func (c Cast) report(where, at string) (message, description string) {
	if c.Unread {
		return "Could not check a cast to a time span", fmt.Sprintf(
			"%s holds %s at %s. The cast reads a value of unknown type, since an "+
				"import of the Arc failed. If the value is a rate, the result "+
				"changes: 10hz became 10%s, and now becomes 100ms. To keep the "+
				"number of a rate x, write a cast such as i64 %s(i64(x)).",
			where, c.Text, at, c.To, c.To,
		)
	}
	if c.NewText == "" {
		did := "did not convert the elements: it read their bytes as the other type"
		if c.Number {
			did = "went between a series and a number, so it gave a wrong value"
		}
		return "Kept a cast that Arc no longer has", fmt.Sprintf(
			"%s holds %s at %s. The cast %s. Arc no longer does this, and the update "+
				"has no text with the same value. The Arc does not compile with the "+
				"cast. Write the value that you need there.",
			where, c.Text, at, did,
		)
	}
	if c.From == "" {
		return "Replaced a cast with a copy of the series", fmt.Sprintf(
			"%s holds %s at %s. %s The update wrote %s.",
			where, c.Text, at, sharedNote, c.NewText,
		)
	}
	became := "1 with no unit"
	if c.To != "" {
		became = "1" + c.To
	}
	change, advice := fmt.Sprintf("1%s became %s", c.From, became), ""
	if c.Rate {
		change = fmt.Sprintf("10hz became 10%s, not 100ms", c.To)
		advice = " To run a flow at a rate x, use time.interval(x)."
	}
	if c.Shared {
		advice += " " + sharedNote
	}
	return "Kept the number of a cast to another unit", fmt.Sprintf(
		"%s holds %s at %s. The cast dropped the unit and kept the number, so %s. The "+
			"update wrote %s, which gives the same value.%s",
		where, c.Text, at, change, c.NewText, advice,
	)
}

const sharedNote = "The result of the cast was the same series as its operand, so a " +
	"write to an element of one changed both. It is now a copy, so such a write " +
	"changes only one."

// Casts rewrites each cast of a v0.62 Core that Arc now reads in another way or
// refuses, to a text with the value that it had: a cast from a rate to a time span, and
// a cast to a series. `i64 ms(rate)` becomes `i64 ms(i64(rate))`, which keeps the
// number of the rate. Each Result has the casts to warn about in Casts: the ones that
// dropped a unit, the ones whose new text makes a copy of a series that the text
// writes, and the ones that it keeps because it cannot replace them or cannot read the
// type of the operand. Before that, it writes a cast around each operator that gave no
// unit in a v0.62 Core and can give one now, as in `f64(volts * amps)`, and around each
// operand of a sum or a remainder that such a Core read as a bare number. It runs after
// the dash pass.
type Casts struct {
	// Renames binds each name of the text to one channel.
	Renames *Renames
	// Ambient holds the global symbols beside the channels.
	Ambient []*symbol.Symbol
	// Modules returns a new resolver of the modules that one text imports. May be nil.
	Modules func() symbol.ModuleResolver
}

// ModuleSource returns the text of the module at an import path, or an error when the
// path holds none.
type ModuleSource = func(ctx context.Context, path string) (string, error)

// NewStoredCasts returns Casts for the texts that a v0.62 Core stored, whose modules
// source reads. It rewrites the text of each module before it reads its members, since
// the analysis refuses a module with a cast that Casts rewrites.
func NewStoredCasts(
	renames *Renames,
	ambient []*symbol.Symbol,
	source ModuleSource,
) Casts {
	c, rewritten := Casts{Renames: renames, Ambient: ambient}, map[string]string{}
	load := func(ctx context.Context, path string) (text.Module, error) {
		if _, ok := rewritten[path]; !ok {
			raw, err := source(ctx, path)
			if err != nil {
				return text.Module{}, err
			}
			// A cycle of imports reads the stored text, and does not compile.
			rewritten[path] = raw
			res, err := c.rewrite(ctx, Source{Text: raw, Form: FormModule})
			if err != nil {
				return text.Module{}, err
			}
			rewritten[path] = res.Text
		}
		return text.Module{
			Text:     text.Text{Raw: rewritten[path]},
			Channels: names{renames: renames},
		}, nil
	}
	c.Modules = func() symbol.ModuleResolver {
		return text.NewLoader(text.LoaderConfig{
			Source:  load,
			Ambient: func() []*symbol.Symbol { return ambient },
			Config:  Rewriter{}.stored(),
		})
	}
	return c
}

// fromStore reports whether s is the import of a module that is not a built-in one.
func fromStore(s *symbol.Symbol) bool {
	return s.Kind == symbol.KindModuleAlias && (s.Target == nil || s.Target.AST != nil)
}

var _ TextRewriter = Casts{}

// RewriteAll implements TextRewriter. A text that does not parse stays as it is.
func (c Casts) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		var err error
		if results[i], err = c.rewrite(ctx, src); err != nil {
			return nil, err
		}
	}
	return results, nil
}

func (c Casts) rewrite(ctx context.Context, src Source) (Result, error) {
	src, a, ok, err := c.dropUnit(ctx, src)
	if err != nil || !ok {
		return Result{Text: src.Text}, err
	}
	w := newCastWriter(src.Text, a.Shift, newCastSharing(a))
	w.failedImport = slices.ContainsFunc(
		a.Scope.Children(),
		func(s *symbol.Symbol) bool {
			return s.Kind == symbol.KindModuleAlias && s.Target == nil
		},
	)
	loops := newCastLoops(src, a, c.Renames)
	var (
		// before holds the loops, which stand before the statement of their cast.
		before, edits []text.Edit
		warned        []Cast
		// first holds the position in edits of the first edit of each of warned.
		first []int
	)
	for _, cast := range a.Casts {
		var (
			own     []text.Edit
			warning *Cast
		)
		if index := indexOf(cast); index != nil {
			own, warning = w.element(cast, index)
		} else if loop, name, element, ok := loops.write(w, cast); ok {
			before = append(before, loop)
			own, warning = w.replace(cast, name, element)
		} else {
			own, warning = w.rewrite(cast)
		}
		if warning != nil {
			warned = append(warned, *warning)
			first = append(first, len(edits))
		}
		edits = append(edits, own...)
	}
	// The rewrite of a cast holds the rewrite of each cast in its operand.
	for j := range warned {
		if warned[j].NewText == warned[j].Text {
			warned[j].NewText = w.within(warned[j], edits[first[j]:])
		}
		warned[j] = w.below(warned[j], before)
	}
	return Result{
		Text:   text.Rewrite(src.Text, joined(append(before, edits...))),
		Parsed: true,
		Casts:  warned,
	}, nil
}

// joined returns edits with one edit for each offset where several start. The first of
// them only inserts, since it belongs to the cast around the others.
func joined(edits []text.Edit) []text.Edit {
	at := make(map[int]int, len(edits))
	out := make([]text.Edit, 0, len(edits))
	for _, e := range edits {
		if i, ok := at[e.Start]; ok {
			out[i].Text += e.Text
			out[i].End = max(out[i].End, e.End)
			continue
		}
		at[e.Start] = len(out)
		out = append(out, e)
	}
	return out
}

// castWriter writes the edits of the casts of one text.
type castWriter struct {
	src   string
	runes []rune
	// lines holds the offset in runes of the start of each line.
	lines []int
	// shift is how many characters stand before the first line in the parsed text.
	shift   int
	sharing castSharing
	// failedImport is true when the text imports a module that the analysis could not
	// read, so a cast can have an operand of no known type.
	failedImport bool
}

func newCastWriter(src string, shift int, sharing castSharing) castWriter {
	w := castWriter{
		src:     src,
		runes:   []rune(src),
		lines:   []int{0},
		shift:   shift,
		sharing: sharing,
	}
	for i, r := range w.runes {
		if r == '\n' {
			w.lines = append(w.lines, i+1)
		}
	}
	return w
}

// rewrite returns the edits that keep the v0.62 value of cast, and the warning about
// it, or nil for none. The NewText of a warning about a cast with edits is not empty,
// and within gives its final text.
func (w castWriter) rewrite(cast expression.Cast) ([]text.Edit, *Cast) {
	from, to := cast.Source.Unwrap(), cast.Target.Unwrap()
	series := cast.Target.Kind == types.KindSeries
	if !series && cast.Source.Kind != types.KindSeries {
		if w.failedImport && from.Kind == types.KindInvalid && to.Unit != nil &&
			to.Unit.Dimensions.Equal(types.DimTime) {
			start, end := w.span(cast.AST)
			return nil, w.at(start, Cast{
				Text: string(w.runes[start:end]), To: to.Unit.Name, Unread: true,
			})
		}
		if !types.UnitsReciprocal(from.Unit, to.Unit) {
			return nil, nil
		}
		return w.wrap(cast.AST.Expression(), unitless(to)), w.warning(cast)
	}
	numbers := from.IsNumeric() || from.Kind == types.KindBool ||
		from.Kind == types.KindVariable
	if !numbers || !to.IsNumeric() {
		// A v0.62 Core refused it too.
		return nil, nil
	}
	if lit := parser.GetLiteral(cast.AST.Expression()); series && lit != nil &&
		lit.SeriesLiteral() != nil {
		edits := w.elements(cast, lit.SeriesLiteral())
		if types.UnitsConvertible(from.Unit, to.Unit) || !drops(from.Unit, to.Unit) {
			return edits, nil
		}
		return edits, w.warning(cast)
	}
	untyped := onlyLiterals(cast.AST.Expression())
	if !series || cast.Source.Kind != types.KindSeries ||
		(from.Kind != to.Kind && !untyped) {
		start, end := w.span(cast.AST)
		return nil, w.at(start, Cast{
			Text:   string(w.runes[start:end]),
			Number: !series || cast.Source.Kind != types.KindSeries,
		})
	}
	if untyped {
		edits := w.literals(cast)
		if types.UnitsConvertible(from.Unit, to.Unit) {
			return edits, nil
		}
		return edits, w.copied(cast, false)
	}
	edits := w.scale(cast)
	copied := drops(from.Unit, to.Unit) || drops(to.Unit, from.Unit)
	return edits, w.copied(cast, copied && w.sharing.writes(cast))
}

// copied returns the warning about cast, whose new text can make a copy of the series,
// or nil when the cast dropped no unit and shared is false.
func (w castWriter) copied(cast expression.Cast, shared bool) *Cast {
	if !shared && !drops(cast.Source.Unwrap().Unit, cast.Target.Unwrap().Unit) {
		return nil
	}
	warning := w.warning(cast)
	warning.Shared = shared
	return warning
}

// element returns the edits that cast only the element at index, for a cast to the
// other sign that the text reads one element of, and the warning about cast, or nil for
// none.
func (w castWriter) element(
	cast expression.Cast,
	index parser.IIndexOrSliceContext,
) ([]text.Edit, *Cast) {
	from, to := cast.Source.Unwrap(), cast.Target.Unwrap()
	open, shut := to.String()+"(", ")"
	if drops(from.Unit, to.Unit) && to.Unit != nil {
		open, shut = open+unitless(to)+"(", "))"
	}
	var end string
	if parser.GetPrimaryExpression(cast.AST.Expression()) == nil {
		open, end = open+"(", ")"
	}
	start, stop := w.span(cast.AST)
	operand, operandEnd := w.span(cast.AST.Expression())
	at, after := w.span(index)
	edits := []text.Edit{
		{Start: start, End: operand, Text: open},
		{Start: operandEnd, End: stop, Text: end},
		{Start: after, End: after, Text: shut},
	}
	warning := w.copied(cast, false)
	if warning != nil {
		warning.NewText = open + string(w.runes[operand:operandEnd]) + end +
			string(w.runes[at:after]) + shut
	}
	return edits, warning
}

// replace returns the edit that writes name, the series that a loop fills with element,
// in the place of cast, and the warning about cast, or nil for none.
func (w castWriter) replace(
	cast expression.Cast,
	name, element string,
) ([]text.Edit, *Cast) {
	start, end := w.span(cast.AST)
	edits := []text.Edit{{Start: start, End: end, Text: name}}
	warning := w.copied(cast, w.sharing.writes(cast))
	if warning != nil {
		warning.NewText = element + " for each element"
	}
	return edits, warning
}

// drops reports whether a value in from loses its unit on the way to to.
func drops(from, to *types.Unit) bool {
	return from != nil && (to == nil || !from.Equal(*to))
}

// onlyLiterals reports whether each value in expr is a literal.
func onlyLiterals(expr antlr.Tree) bool {
	if primary, ok := expr.(parser.IPrimaryExpressionContext); ok &&
		primary.Literal() == nil && primary.LPAREN() == nil {
		return false
	}
	return !slices.ContainsFunc(expr.GetChildren(), func(child antlr.Tree) bool {
		return !onlyLiterals(child)
	})
}

func unitless(t types.Type) string { return types.WithUnit(t, nil).String() }

// elements returns the edits that write the cast of the series literal lit as a literal
// of cast elements. A v0.62 Core converted an element only to another unit of its
// dimension.
func (w castWriter) elements(
	cast expression.Cast,
	lit parser.ISeriesLiteralContext,
) []text.Edit {
	to := cast.Target.Unwrap()
	start, end := w.span(cast.AST)
	list := lit.ExpressionList()
	if list == nil {
		// Only the element gives an empty series its type.
		return []text.Edit{
			{Start: start, End: end, Text: "[" + to.String() + "(0)][0:0]"},
		}
	}
	from, stop := w.span(cast.AST.Expression())
	edits := []text.Edit{{Start: start, End: from}}
	casts := []string{to.String()}
	if types.UnitsIncompatible(cast.Source.Unwrap().Unit, to.Unit) {
		casts = append(casts, unitless(to))
	}
	for _, elem := range list.AllExpression() {
		edits = append(edits, w.wrap(elem, casts...)...)
	}
	return append(edits, text.Edit{Start: stop, End: end})
}

// literals returns the edits that give the type of the cast of a series of literals to
// the literals. A v0.62 Core made each one in that type. It converted a unit of the
// same dimension, and kept the number of another one.
func (w castWriter) literals(cast expression.Cast) []text.Edit {
	to := cast.Target.Unwrap()
	start, end := w.span(cast.AST)
	operand, stop := w.span(cast.AST.Expression())
	var open, shut string
	if parser.GetPrimaryExpression(cast.AST.Expression()) == nil {
		open, shut = "(", ")"
	}
	if cast.Source.Unwrap().Unit == nil && to.Unit != nil {
		open, shut = "("+open, shut+" * "+to.String()+"(1))"
	}
	edits := []text.Edit{{Start: start, End: operand, Text: open}}
	var walk func(antlr.Tree)
	walk = func(node antlr.Tree) {
		switch n := node.(type) {
		case parser.ISeriesLiteralContext:
			if n.ExpressionList() == nil {
				return
			}
			for _, elem := range n.ExpressionList().AllExpression() {
				if hasUnit(elem) {
					walk(elem)
				} else {
					edits = append(edits, w.wrap(elem, unitless(to))...)
				}
			}
			return
		case parser.INumericLiteralContext:
			if !hasUnit(n) {
				return
			}
			casts := []string{to.String()}
			unit, _ := units.Resolve(n.IDENTIFIER().GetText())
			if types.UnitsIncompatible(unit, to.Unit) {
				casts = append(casts, unitless(to))
			}
			edits = append(edits, w.wrap(n, casts...)...)
			return
		}
		for _, child := range node.GetChildren() {
			walk(child)
		}
	}
	walk(cast.AST.Expression())
	return append(edits, text.Edit{Start: stop, End: end, Text: shut})
}

// hasUnit reports whether a number under node has a unit.
func hasUnit(node antlr.Tree) bool {
	if n, ok := node.(parser.INumericLiteralContext); ok {
		return n.IDENTIFIER() != nil
	}
	return slices.ContainsFunc(node.GetChildren(), hasUnit)
}

// scale returns the edits that write the cast of a series as an operation with a 1 in
// each unit. It takes away the unit of the series and gives the unit of the target to
// the same numbers. The two have one number type.
func (w castWriter) scale(cast expression.Cast) []text.Edit {
	from, to := cast.Source.Unwrap(), cast.Target.Unwrap()
	one := func(u *types.Unit) string {
		if to.IsFloat() {
			return "1.0" + u.Name
		}
		return "1" + u.Name
	}
	var after string
	if drops(from.Unit, to.Unit) {
		after = " / " + one(from.Unit)
	}
	if to.Unit != nil && (from.Unit == nil || !from.Unit.Equal(*to.Unit)) {
		after += " * " + one(to.Unit)
	}
	var open, shut string
	if parser.GetPrimaryExpression(cast.AST.Expression()) == nil {
		open, shut = "(", ")"
	}
	if after != "" {
		open, shut = "("+open, shut+after+")"
	}
	start, end := w.span(cast.AST)
	operand, stop := w.span(cast.AST.Expression())
	return []text.Edit{
		{Start: start, End: operand, Text: open},
		{Start: stop, End: end, Text: shut},
	}
}

// wrap returns the edits that cast expr to each of casts, the outermost first.
func (w castWriter) wrap(expr antlr.ParserRuleContext, casts ...string) []text.Edit {
	open := strings.Join(casts, "(") + "("
	shut := strings.Repeat(")", len(casts))
	start, end := w.span(expr)
	return []text.Edit{
		{Start: start, End: start, Text: open},
		{Start: end, End: end, Text: shut},
	}
}

// warning returns the warning about cast, which has edits.
func (w castWriter) warning(cast expression.Cast) *Cast {
	from, to := cast.Source.Unwrap().Unit, cast.Target.Unwrap().Unit
	start, end := w.span(cast.AST)
	c := Cast{Text: string(w.runes[start:end])}
	c.NewText = c.Text
	if !drops(from, to) {
		return w.at(start, c)
	}
	c.From = from.Name
	if to != nil {
		c.To, c.Rate = to.Name, types.UnitsReciprocal(from, to)
	}
	return w.at(start, c)
}

// at returns c with the position of the character at offset start.
func (w castWriter) at(start int, c Cast) *Cast {
	c.Line, c.Column = position(w.src, len(string(w.runes[:start])))
	return &c
}

// below returns c with the position that it has in the text after loops, the edits that
// put a loop before a statement.
func (w castWriter) below(c Cast, loops []text.Edit) Cast {
	at := w.offset(c.Line, c.Column)
	start := at
	for _, e := range loops {
		if e.Start <= at {
			start += len([]rune(e.Text))
		}
	}
	after := text.Rewrite(w.src, joined(loops))
	c.Line, c.Column = position(after, len(string([]rune(after)[:start])))
	return c
}

// within returns the text of c after those of edits that are in it.
func (w castWriter) within(c Cast, edits []text.Edit) string {
	start := w.offset(c.Line, c.Column)
	end := start + len([]rune(c.Text))
	var own []text.Edit
	for _, e := range edits {
		if e.Start >= start && e.End <= end {
			own = append(own, text.Edit{
				Start: e.Start - start, End: e.End - start, Text: e.Text,
			})
		}
	}
	return text.Rewrite(c.Text, joined(own))
}

// span returns the offsets of the start and the end of node. A token of a placeholder
// has its position in the source, but not its offset.
func (w castWriter) span(node antlr.ParserRuleContext) (start, end int) {
	at := func(t antlr.Token) int {
		column := t.GetColumn()
		if t.GetLine() == 1 {
			column -= w.shift
		}
		return w.offset(t.GetLine(), column)
	}
	last := node.GetStop()
	return at(node.GetStart()), at(last) + last.GetStop() - last.GetStart() + 1
}

// offset returns the offset of the character at line and column.
func (w castWriter) offset(line, column int) int { return w.lines[line-1] + column }
