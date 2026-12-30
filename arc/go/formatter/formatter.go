// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package formatter formats Arc source text to a canonical layout. The Arc LSP uses it
// to format documents and to apply code actions.
package formatter

import (
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
)

const (
	indentWidth   = 4
	maxBlankLines = 2
	maxLineLength = 88
)

func SplitLines(content string) []string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	return strings.Split(content, "\n")
}

func Format(content string, cfgs ...parser.Config) string {
	content = fixLines(content, cfgs...)
	tokens := parser.NewLexer(content, parser.ConfigOf(cfgs...)).GetAllTokens()
	visible := slices.ContainsFunc(tokens, func(t antlr.Token) bool {
		tt := t.GetTokenType()
		return tt != parser.ArcLexerWS && tt != antlr.TokenEOF
	})
	if !visible {
		return content
	}

	p := newPrinter()
	p.markStructValues(tokens)
	p.markLeadingMinuses(content, tokens, cfgs...)
	// The printer puts each body item on its own line, which the hoist needs.
	return align(HoistDeclarations(p.print(tokens), nil, cfgs...), cfgs...)
}

// fixLines returns content with its lines as parser.FixLines puts them, or as they are
// when content does not parse as a program or as the body of a function.
func fixLines(content string, cfgs ...parser.Config) string {
	fixed, ok := parser.FixLines(content, cfgs...)
	if !ok {
		fixed, _ = parser.FixBodyLines(content, cfgs...)
	}
	return fixed
}

// FormatRange formats the top-level items that hold the lines from startLine to
// endLine, zero-based, and keeps the other lines as they are.
func FormatRange(
	content string,
	startLine, endLine int,
	cfgs ...parser.Config,
) string {
	lines := SplitLines(content)
	if startLine < 0 || endLine >= len(lines) || startLine > endLine {
		return content
	}
	itemStarts := topLevelItemStarts(content, len(lines), parser.ConfigOf(cfgs...))
	for !itemStarts[startLine] {
		startLine--
	}
	for endLine+1 < len(lines) && !itemStarts[endLine+1] {
		endLine++
	}
	rangeContent := strings.Join(lines[startLine:endLine+1], "\n")
	formatted := Format(rangeContent, cfgs...)
	formatted = strings.TrimSuffix(formatted, "\n")
	return strings.Join(
		slices.Concat(lines[:startLine], []string{formatted}, lines[endLine+1:]),
		"\n",
	)
}

// topLevelItemStarts reports, for each of the n lines of content, whether the line
// starts outside every open delimiter, string, and comment, so a top-level item can
// start there.
func topLevelItemStarts(content string, n int, cfg parser.Config) []bool {
	starts := make([]bool, n)
	depth, line := 0, 0
	for _, tok := range parser.NewLexer(content, cfg).GetAllTokens() {
		first := tok.GetLine() - 1
		for ; line <= first && line < n; line++ {
			starts[line] = depth == 0
		}
		switch tok.GetTokenType() {
		case parser.ArcLexerSTR_LITERAL_MULTI, parser.ArcLexerMULTI_LINE_COMMENT:
			// The lines after the first line of the token are inside it.
			line = max(line, first+1+strings.Count(tok.GetText(), "\n"))
		case parser.ArcLexerLBRACE, parser.ArcLexerLPAREN, parser.ArcLexerLBRACKET:
			depth++
		case parser.ArcLexerRBRACE, parser.ArcLexerRPAREN, parser.ArcLexerRBRACKET:
			depth = max(depth-1, 0)
		}
	}
	for ; line < n; line++ {
		starts[line] = depth == 0
	}
	return starts
}
