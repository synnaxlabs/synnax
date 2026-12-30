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

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
)

// Negations rewrites text of a v0.62 Core, which accepted '-' on a value of an unsigned
// type and wrapped the result. It writes `-x` as `(0 - x)`, which wraps to the same
// value. It keeps a negated literal with a unit that is a whole value, such as
// `y u16 s := -5000ms`, so Arc reports it. It runs after the dash pass.
type Negations struct {
	// Renames binds each name of the text to one channel.
	Renames *Renames
	// Ambient holds the global symbols beside the channels.
	Ambient []*symbol.Symbol
}

var _ TextRewriter = Negations{}

// RewriteAll implements TextRewriter. A text that does not parse stays as it is.
func (n Negations) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		results[i] = Result{Text: src.Text, Parsed: true}
		a, ok, err := Rewriter{Ambient: n.Ambient}.
			Analyze(ctx, src, names{renames: n.Renames})
		if err != nil {
			return nil, err
		}
		if !ok {
			results[i].Parsed = false
			continue
		}
		var (
			edits []text.Edit
			lines = lineOffsets(src.Text)
		)
		for _, negation := range a.Negations {
			// A v0.62 Core could not compile the negation of a series.
			if negation.Type.Kind == types.KindSeries || convertsFirst(negation.AST) {
				continue
			}
			// A token of a placeholder has its position in the source, but not its
			// offset.
			at := func(line, column int) int {
				if line == 1 {
					column -= a.Shift
				}
				return lines[line-1] + column
			}
			minus := negation.AST.MINUS().GetSymbol()
			start := at(minus.GetLine(), minus.GetColumn())
			last := negation.AST.GetStop()
			end := at(last.GetLine(), last.GetColumn()) +
				last.GetStop() - last.GetStart() + 1
			edits = append(edits,
				text.Edit{Start: start, End: start + 1, Text: "(0 - "},
				text.Edit{Start: end, End: end, Text: ")"},
			)
		}
		results[i].Text = text.Rewrite(src.Text, edits)
	}
	return results, nil
}

// convertsFirst reports whether negation is a literal with a unit that is a whole
// value.
// Arc converts such a literal to the unit of its target before the '-', but converts a
// subtraction after it. The two can wrap to different values.
func convertsFirst(negation parser.IUnaryExpressionContext) bool {
	lit := parser.GetLiteralNode(negation.UnaryExpression())
	if lit == nil || lit.NumericLiteral() == nil ||
		lit.NumericLiteral().IDENTIFIER() == nil {
		return false
	}
	for node := negation.GetParent(); node != nil; node = node.GetParent() {
		if node.GetChildCount() != 1 {
			return false
		}
		if _, ok := node.(parser.IExpressionContext); ok {
			return true
		}
	}
	return false
}

// lineOffsets returns the offset in characters of the start of each line of src.
func lineOffsets(src string) []int {
	offsets, at := []int{0}, 0
	for _, r := range src {
		at++
		if r == '\n' {
			offsets = append(offsets, at)
		}
	}
	return offsets
}
