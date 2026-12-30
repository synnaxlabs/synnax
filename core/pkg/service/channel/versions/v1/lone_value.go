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
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
)

// LoneValues rewrites text of a v0.62 Core, which accepted a line of a function that is
// only a value, such as `x * 2`. It puts the value in a comment when it can have no
// effect: it calls nothing, it reads no channel, and it cannot stop the program. It
// runs after the line pass and the dash pass.
type LoneValues struct {
	// Renames binds each name of the text to one channel.
	Renames *Renames
	// Ambient holds the global symbols beside the channels.
	Ambient []*symbol.Symbol
}

var _ TextRewriter = LoneValues{}

// RewriteAll implements TextRewriter. The result of a text with a line that Arc still
// rejects has it in Rejected. A text that a v0.62 Core could not parse stays as it is.
func (l LoneValues) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		results[i] = Result{Text: src.Text, Parsed: true}
		if parseErrors(src.Form, src.Text) == nil {
			continue
		}
		a, ok, err := Rewriter{Ambient: l.Ambient}.
			Analyze(ctx, src, names{renames: l.Renames})
		if err != nil {
			return nil, err
		}
		if !ok {
			results[i].Parsed = false
			continue
		}
		var (
			runes = []rune(src.Text)
			edits []text.Edit
		)
		for _, value := range parser.LoneValues(a.AST) {
			start := value.GetStart().GetStart() - a.Shift
			end := value.GetStop().GetStop() + 1 - a.Shift
			// The "*/" of a comment or a string in the value would end the new comment.
			if strings.Contains(string(runes[start:end]), "*/") {
				continue
			}
			unused, err := hasNoEffect(ctx, a.Scope, value)
			if err != nil {
				return nil, err
			}
			if !unused {
				continue
			}
			edits = append(edits,
				text.Edit{Start: start, End: start, Text: "/* "},
				text.Edit{Start: end, End: end, Text: " */"},
			)
		}
		results[i].Text = text.Rewrite(src.Text, edits)
		if diag := parseErrors(src.Form, results[i].Text); diag != nil {
			results[i].Rejected = &(*diag)[0]
		}
	}
	return results, nil
}

// parseErrors returns the errors that Arc now gives for the syntax of raw, or nil.
func parseErrors(form Form, raw string) *diagnostics.Diagnostics {
	switch form {
	case FormCalculation:
		_, diag := parser.ParseBody(raw)
		if diag == nil {
			return nil
		}
		return parser.UnwrapDiagnostics(diag, raw)
	case FormBody:
		_, diag := parser.ParseBlock(raw)
		return diag
	default:
		_, diag := parser.Parse(raw)
		return diag
	}
}

// hasNoEffect reports whether the text under scope does the same without node, a part
// of a value. It allows only what is known to be safe: literals, variables that hold
// one
// number, bool, or string, and operators that cannot stop the program with them. An
// operator on two series of different lengths stops it.
func hasNoEffect(
	ctx context.Context,
	scope *symbol.Symbol,
	node antlr.Tree,
) (bool, error) {
	leaf, ok := node.(antlr.TerminalNode)
	if !ok {
		for _, child := range node.GetChildren() {
			if ok, err := hasNoEffect(ctx, scope, child); !ok || err != nil {
				return false, err
			}
		}
		return true, nil
	}
	token := leaf.GetSymbol()
	switch token.GetTokenType() {
	case parser.ArcLexerINTEGER_LITERAL, parser.ArcLexerFLOAT_LITERAL,
		parser.ArcLexerTRUE, parser.ArcLexerFALSE,
		parser.ArcLexerPLUS, parser.ArcLexerMINUS, parser.ArcLexerSTAR,
		parser.ArcLexerEQ, parser.ArcLexerNEQ, parser.ArcLexerLT, parser.ArcLexerGT,
		parser.ArcLexerLEQ, parser.ArcLexerGEQ,
		parser.ArcLexerAND, parser.ArcLexerOR, parser.ArcLexerNOT,
		parser.ArcLexerLPAREN, parser.ArcLexerRPAREN:
		return true, nil
	case parser.ArcLexerSTR_LITERAL:
		// A format string can read a channel.
		return !strings.Contains(token.GetText(), "{"), nil
	case parser.ArcLexerIDENTIFIER:
	default:
		return false, nil
	}
	if _, unit := leaf.GetParent().(parser.INumericLiteralContext); unit {
		return true, nil
	}
	at := symbol.ScopeAt(scope, token.GetLine(), token.GetColumn())
	sym, err := lookup(ctx, at, token.GetText())
	if err != nil || sym == nil {
		return false, err
	}
	switch sym.Kind {
	case symbol.KindVariable, symbol.KindStatefulVariable, symbol.KindInput,
		symbol.KindOutput, symbol.KindConstant, symbol.KindLoopVariable:
		t := sym.Type
		if t.Kind == types.KindChan || t.Kind == types.KindSeries {
			return false, nil
		}
		return t.IsNumeric() || t.IsBool() || t.Kind == types.KindString, nil
	}
	return false, nil
}
