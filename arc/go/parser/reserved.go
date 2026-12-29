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
	// before is the token before it, nil at the start of the source.
	before antlr.Token
}

// failureAt returns the failure at token, which is in tokens.
func failureAt(token antlr.Token, tokens []antlr.Token) failure {
	f := failure{token: token}
	if token == nil {
		return f
	}
	for i := token.GetTokenIndex() - 1; i >= 0; i-- {
		if tokens[i].GetChannel() == antlr.TokenDefaultChannel {
			f.before = tokens[i]
			break
		}
	}
	return f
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
	words := []antlr.Token{f.token, f.before}
	// Source that stops after a keyword is not complete, so the keyword is not a name.
	if t := f.token.GetTokenType(); t == antlr.TokenEOF || t == ArcLexerRBRACE {
		words = nil
	}
	for _, word := range words {
		if word == nil || word.GetTokenType() == ArcLexerIDENTIFIER ||
			!isWord(word.GetText()) {
			continue
		}
		// An identifier of the same length keeps the position of each other token.
		renamed := replaceToken(source, word, strings.Repeat("_", len(word.GetText())))
		ok, next := parse(string(renamed))
		var rest diagnostics.Diagnostics
		if !ok {
			if next.token == nil || next.before == nil ||
				next.token.GetTokenIndex() <= word.GetTokenIndex() ||
				next.before.GetTokenIndex() == word.GetTokenIndex() {
				continue
			}
			rest = findReserved(renamed, next, parse, limit-1)
			line := renamed[word.GetStop()+1 : next.token.GetStart()]
			if len(rest) == 0 && !slices.Contains(line, '\n') {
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
