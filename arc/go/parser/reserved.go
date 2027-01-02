// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package parser

import (
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/x/diagnostics"
	"go.lsp.dev/protocol"
)

// maxReservedNames is the most reserved words that one parse reports as names. Each one
// costs a parse of the source.
const maxReservedNames = 10

// failure is the place of the first syntax error of a parse.
type failure struct {
	// token is the token that the parser does not accept, nil when the parse has no
	// syntax error at a token.
	token antlr.Token
	// tokens is every token of the source.
	tokens []antlr.Token
}

// neighbor returns the first token before t, or after it when step is 1, that the
// parser reads. It returns nil when there is none.
func (f failure) neighbor(t antlr.Token, step int) antlr.Token {
	for i := t.GetTokenIndex() + step; i >= 0 && i < len(f.tokens); i += step {
		if f.tokens[i].GetChannel() == antlr.TokenDefaultChannel {
			return f.tokens[i]
		}
	}
	return nil
}

// inOpenList reports whether word is in a list in brackets that has no end before the
// failure. Such a list takes in the lines after it.
func (f failure) inOpenList(word antlr.Token) bool {
	// open holds the type of each bracket that has no end yet.
	var open []int
	scan := func(tokens []antlr.Token) {
		for _, t := range tokens {
			switch t.GetTokenType() {
			case ArcLexerLPAREN, ArcParserCALL_LPAREN, ArcLexerLBRACKET, ArcLexerLBRACE,
				ArcParserSTRUCT_LBRACE:
				open = append(open, t.GetTokenType())
			case ArcLexerRPAREN, ArcLexerRBRACKET, ArcLexerRBRACE:
				open = open[:max(0, len(open)-1)]
			}
		}
	}
	scan(f.tokens[:word.GetTokenIndex()])
	list := len(open)
	// A block is not a list.
	if list == 0 || open[list-1] == ArcLexerLBRACE {
		return false
	}
	for i := word.GetTokenIndex(); i < f.token.GetTokenIndex(); i++ {
		scan(f.tokens[i : i+1])
		if len(open) < list {
			return false
		}
	}
	return true
}

// reservedNames returns an error for each reserved word that source uses as a name, for
// a parse of source that fails at f. A word is such a name when the source from the
// word to the end of its line is correct with an identifier in its place. parse returns
// whether a source has no error, and its failure.
func reservedNames(
	source string,
	f failure,
	parse func(source string) (bool, failure),
) diagnostics.Diagnostics {
	return findReserved([]rune(source), f, parse, maxReservedNames)
}

func findReserved(
	source []rune,
	f failure,
	parse func(source string) (bool, failure),
	limit int,
) diagnostics.Diagnostics {
	if f.token == nil || limit == 0 {
		return nil
	}
	// Source that stops after a keyword is not complete, so the keyword is not a name.
	if stops(f.token) {
		return nil
	}
	for _, word := range []antlr.Token{f.token, f.neighbor(f.token, -1)} {
		if word == nil || word.GetTokenType() == ArcLexerIDENTIFIER ||
			!isWord(word.GetText()) || followsUnfinishedLine(source, f, word, parse) {
			continue
		}
		// An identifier of the same length keeps the position of each other token.
		renamed := replaceToken(source, word, strings.Repeat("_", len(word.GetText())))
		ok, next := parse(string(renamed))
		var rest diagnostics.Diagnostics
		if !ok {
			if next.token == nil || next.token.GetTokenIndex() <=
				next.neighbor(word, 1).GetTokenIndex() {
				continue
			}
			rest = findReserved(renamed, next, parse, limit-1)
			sameLine := !slices.Contains(
				renamed[word.GetStop()+1:next.token.GetStart()], '\n',
			)
			open := stops(next.token) && next.inOpenList(word)
			if len(rest) == 0 && limit > 1 && (sameLine || open) {
				continue
			}
		}
		return append(
			diagnostics.Diagnostics{reservedError(source, word, next, parse)}, rest...,
		)
	}
	return nil
}

// stops reports whether t ends a block or the source.
func stops(t antlr.Token) bool {
	return t.GetTokenType() == antlr.TokenEOF || t.GetTokenType() == ArcLexerRBRACE
}

// followsUnfinishedLine reports whether word is a correct keyword at the start of a
// line and the line before it has no end, such as `return y` after `x := 1 +`. A number
// before word then makes both lines correct.
func followsUnfinishedLine(
	source []rune,
	f failure,
	word antlr.Token,
	parse func(source string) (bool, failure),
) bool {
	before := f.neighbor(word, -1)
	if before == nil || before.GetLine() == word.GetLine() {
		return false
	}
	const operand = "0 "
	finished := slices.Insert(slices.Clone(source), word.GetStart(), []rune(operand)...)
	ok, next := parse(string(finished))
	if ok || next.token == nil {
		return ok
	}
	end := word.GetStop() + 1 + len(operand)
	return next.token.GetStart() > end &&
		slices.Contains(finished[end:next.token.GetStart()], '\n')
}

// reservedError returns the error for word, a name in source. next is the failure of
// source with an identifier in place of word.
func reservedError(
	source []rune,
	word antlr.Token,
	next failure,
	parse func(source string) (bool, failure),
) diagnostics.Diagnostic {
	var (
		text  = word.GetText()
		start = protocol.Position{
			Line: uint32(word.GetLine() - 1), Character: uint32(word.GetColumn()),
		}
		end = protocol.Position{
			Line: start.Line, Character: start.Character + uint32(len(text)),
		}
		d = codes.Syntax.Atf(
			nil, "'%s' is a reserved word and cannot be a name", text,
		).WithRange(start, end)
	)
	// The hint is right only where a channel can stand. The grammar accepts a call of a
	// channel, and the analyzer rejects it.
	if after := word.GetStop() + 1; after < len(source) && source[after] == '(' {
		return d
	}
	ok, quoted := parse(string(replaceToken(source, word, QuotePath(text))))
	if ok || (quoted.token != nil && next.token != nil &&
		quoted.token.GetTokenIndex() == next.token.GetTokenIndex()) {
		d = d.WithNote(QuoteHint(text))
	}
	return d
}

// replaceToken returns source with text in place of token.
func replaceToken(source []rune, token antlr.Token, text string) []rune {
	return slices.Concat(
		source[:token.GetStart()], []rune(text), source[token.GetStop()+1:],
	)
}
