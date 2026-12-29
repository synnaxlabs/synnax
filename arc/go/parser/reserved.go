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
// parser
// reads. It returns nil when there is none.
func (f failure) neighbor(t antlr.Token, step int) antlr.Token {
	for i := t.GetTokenIndex() + step; i >= 0 && i < len(f.tokens); i += step {
		if f.tokens[i].GetChannel() == antlr.TokenDefaultChannel {
			return f.tokens[i]
		}
	}
	return nil
}

// canBeName reports whether word can be a name that its writer chose. A keyword after
// a line that is not complete, such as `return` after `x := 1 +`, is not one, although
// an identifier in its place completes that line.
func (f failure) canBeName(word antlr.Token) bool {
	if word.GetTokenType() == ArcLexerIDENTIFIER || !isWord(word.GetText()) {
		return false
	}
	before := f.neighbor(word, -1)
	if before == nil || before.GetLine() == word.GetLine() || endsLine(before) {
		return true
	}
	after := f.neighbor(word, 1)
	switch after.GetTokenType() {
	case ArcLexerDECLARE, ArcLexerSTATE_DECLARE, ArcLexerASSIGN, ArcLexerARROW,
		ArcLexerTRANSITION, ArcLexerCOLON:
		return true
	}
	// A type and a '(' is a cast, which can follow `return`.
	next := f.neighbor(after, 1)
	return startsType(after) && next.GetTokenType() != ArcLexerLPAREN &&
		next.GetTokenType() != ArcParserCALL_LPAREN
}

// endsLine reports whether a complete line can end with t.
func endsLine(t antlr.Token) bool {
	switch t.GetTokenType() {
	case ArcLexerIDENTIFIER, ArcLexerCHANNEL_PATH, ArcLexerINTEGER_LITERAL,
		ArcLexerFLOAT_LITERAL, ArcLexerSTR_LITERAL, ArcLexerSTR_LITERAL_MULTI,
		ArcLexerTRUE, ArcLexerFALSE, ArcLexerNEXT, ArcLexerBREAK, ArcLexerCONTINUE,
		ArcLexerRPAREN, ArcLexerRBRACKET, ArcLexerRBRACE, ArcLexerLBRACE:
		return true
	}
	return false
}

// startsType reports whether t is the first word of a type.
func startsType(t antlr.Token) bool {
	switch t.GetTokenType() {
	case ArcLexerI8, ArcLexerI16, ArcLexerI32, ArcLexerI64, ArcLexerU8, ArcLexerU16,
		ArcLexerU32, ArcLexerU64, ArcLexerF32, ArcLexerF64, ArcLexerSTR, ArcLexerBOOL,
		ArcLexerSERIES, ArcLexerCHAN:
		return true
	}
	return false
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
	words := []antlr.Token{f.token, f.neighbor(f.token, -1)}
	// Source that stops after a keyword is not complete, so the keyword is not a name.
	if t := f.token.GetTokenType(); t == antlr.TokenEOF || t == ArcLexerRBRACE {
		words = nil
	}
	for _, word := range words {
		if word == nil || !f.canBeName(word) {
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
			line := renamed[word.GetStop()+1 : next.token.GetStart()]
			if len(rest) == 0 && limit > 1 && !slices.Contains(line, '\n') {
				continue
			}
		}
		return append(
			diagnostics.Diagnostics{reservedError(source, word, next, parse)}, rest...,
		)
	}
	return nil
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
