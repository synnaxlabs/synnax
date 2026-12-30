// Copyright 2026 Synnax Labs, Inc.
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

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
)

// RateCast is a cast from a rate to a time span in text of a v0.62 Core, which kept the
// number of the rate: `i64 ms(10hz)` was 10 ms, not the period of 100 ms.
type RateCast struct {
	// Text is the cast, and NewText the text with the same value that the upgrade wrote
	// in its place. NewText is empty for a cast that the upgrade kept, since it has no
	// such text.
	Text    string `json:"text"`
	NewText string `json:"new_text,omitempty"`
	// Unit is the unit of the time span.
	Unit string `json:"unit"`
	// Line counts from 1, and Column counts characters from 0.
	Line   int `json:"-"`
	Column int `json:"-"`
}

// report returns the message and the description of the warning about c, which stands
// at
// at in the text that where names.
func (c RateCast) report(where, at string) (message, description string) {
	period := "For the period of a rate x, use time.interval(x)."
	if c.NewText == "" {
		return "Kept a cast from rates to time spans", fmt.Sprintf(
			"%s holds %s at %s. The cast gave wrong values, because it did not convert "+
				"the elements to the other number type. Arc no longer has it, and the "+
				"upgrade did not change the text. Write a series of time spans there. %s",
			where,
			c.Text,
			at,
			period,
		)
	}
	return "Kept the number of a rate in a cast to a time span", fmt.Sprintf(
		"%s holds %s at %s. The cast kept the number of the rate, so 10hz became 10 %s, "+
			"not 100 ms. The upgrade wrote %s, which gives the same value. %s",
		where,
		c.Text,
		at,
		c.Unit,
		c.NewText,
		period,
	)
}

// RateCasts rewrites each cast from a rate to a time span so that it keeps the number
// of the rate, as a v0.62 Core did: `i64 ms(rate)` becomes `i64 ms(i64(rate))`. Each
// Result has the casts to warn about in RateCasts. It runs after the dash pass.
type RateCasts struct {
	// Renames binds each name of the text to one channel.
	Renames *Renames
	// Ambient holds the global symbols beside the channels.
	Ambient []*symbol.Symbol
}

var _ TextRewriter = RateCasts{}

// RewriteAll implements TextRewriter. A text that does not parse stays as it is.
func (c RateCasts) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		results[i] = Result{Text: src.Text, Parsed: true}
		a, ok, err := Rewriter{Ambient: c.Ambient}.
			Analyze(ctx, src, names{renames: c.Renames})
		if err != nil {
			return nil, err
		}
		if !ok {
			results[i].Parsed = false
			continue
		}
		var (
			r     = rateCastWriter{shift: a.Shift, runes: []rune(src.Text)}
			edits []text.Edit
		)
		r.lines = lineStarts(r.runes)
		for _, cast := range a.RateCasts {
			start, end := r.span(cast.AST)
			own := r.edits(cast)
			line, column := position(src.Text, len(string(r.runes[:start])))
			site := RateCast{
				Text:   string(r.runes[start:end]),
				Unit:   cast.Target.Unwrap().Unit.Name,
				Line:   line,
				Column: column,
			}
			if len(own) > 0 {
				shifted := make([]text.Edit, len(own))
				for j, e := range own {
					shifted[j] = text.Edit{
						Start: e.Start - start, End: e.End - start, Text: e.Text,
					}
				}
				site.NewText = text.Rewrite(site.Text, shifted)
			}
			edits = append(edits, own...)
			results[i].RateCasts = append(results[i].RateCasts, site)
		}
		results[i].Text = text.Rewrite(src.Text, edits)
	}
	return results, nil
}

// rateCastWriter writes the edits of the rate casts of one text.
type rateCastWriter struct {
	runes []rune
	// lines holds the offset in runes of the start of each line.
	lines []int
	// shift is how many characters stand before the first line in the parsed text.
	shift int
}

// edits returns the edits that make cast keep the number of its operand, or none when
// no text does.
func (r rateCastWriter) edits(cast expression.RateCast) []text.Edit {
	operand := cast.AST.Expression()
	target := cast.Target.Unwrap()
	if cast.Target.Kind != types.KindSeries {
		return r.keepNumber(operand, types.WithUnit(target, nil).String())
	}
	castStart, castEnd := r.span(cast.AST)
	start, end := r.span(operand)
	if lit := parser.GetLiteral(operand); lit != nil && lit.SeriesLiteral() != nil {
		edits := []text.Edit{
			{Start: castStart, End: start},
			{Start: end, End: castEnd},
		}
		number := types.WithUnit(target, nil).String()
		for _, elem := range lit.SeriesLiteral().ExpressionList().AllExpression() {
			from, to := r.span(elem)
			edits = append(
				edits,
				text.Edit{
					Start: from, End: from, Text: target.String() + "(" + number + "(",
				},
				text.Edit{Start: to, End: to, Text: "))"},
			)
		}
		return edits
	}
	source := cast.Source.Unwrap()
	// A v0.62 Core read the bytes of the elements as the other type.
	if source.Kind != types.KindVariable && source.Kind != target.Kind {
		return nil
	}
	one := "1"
	if target.IsFloat() {
		one = "1.0"
	}
	open, shut := "(", ""
	if parser.GetPrimaryExpression(operand) == nil {
		open, shut = "((", ")"
	}
	return []text.Edit{
		{Start: castStart, End: start, Text: open},
		{Start: end, End: castEnd, Text: fmt.Sprintf(
			"%s / %s%s * %s%s)", shut, one, source.Unit.Name, one, target.Unit.Name,
		)},
	}
}

// keepNumber returns the edits that cast expr to the unitless type number.
func (r rateCastWriter) keepNumber(
	expr antlr.ParserRuleContext,
	number string,
) []text.Edit {
	start, end := r.span(expr)
	return []text.Edit{
		{Start: start, End: start, Text: number + "("},
		{Start: end, End: end, Text: ")"},
	}
}

// span returns the offsets in runes of the start and the end of node. A token of a
// placeholder has its position in the source, but not its offset.
func (r rateCastWriter) span(node antlr.ParserRuleContext) (start, end int) {
	at := func(t antlr.Token) int {
		column := t.GetColumn()
		if t.GetLine() == 1 {
			column -= r.shift
		}
		return r.lines[t.GetLine()-1] + column
	}
	last := node.GetStop()
	return at(node.GetStart()), at(last) + last.GetStop() - last.GetStart() + 1
}

// lineStarts returns the offset of the start of each line of text.
func lineStarts(text []rune) []int {
	starts := []int{0}
	for i, r := range text {
		if r == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}
