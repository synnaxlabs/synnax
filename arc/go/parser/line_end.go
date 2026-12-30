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

	"github.com/antlr4-go/antlr/v4"
)

// markLineEnds ends the item above each line that starts with '-' or '[' outside
// brackets, which could else continue into that line: `f()` and then `-1 -> cmd`. It
// gives the type LINE_END to the hidden token before the line, so no other token moves.
// Every other line end needs no mark, because the layout check rejects an item that
// continues past it.
func markLineEnds(tokens []antlr.Token) {
	var (
		prev antlr.Token
		// open holds, for each open bracket, whether an expression can hold it.
		open []bool
	)
	for i, t := range tokens {
		if t.GetChannel() != antlr.TokenDefaultChannel {
			continue
		}
		kind := t.GetTokenType()
		if (kind == ArcLexerMINUS || kind == ArcLexerLBRACKET) && prev != nil &&
			endsItem(prev.GetTokenType()) && endLine(prev) < t.GetLine() &&
			(len(open) == 0 || !open[len(open)-1]) {
			tokens[i-1] = lineEnd(tokens[i-1])
		}
		switch kind {
		case ArcLexerLBRACE:
			open = append(open, false)
		case ArcLexerLPAREN, ArcParserCALL_LPAREN, ArcParserSTRUCT_LBRACE,
			ArcLexerLBRACKET:
			open = append(open, true)
		case ArcLexerRBRACE, ArcLexerRPAREN, ArcLexerRBRACKET:
			open = open[:max(len(open)-1, 0)]
		}
		prev = t
	}
}

// hasLineEnd reports whether markLineEnds marked a token of tokens.
func hasLineEnd(tokens []antlr.Token) bool {
	return slices.ContainsFunc(tokens, func(t antlr.Token) bool {
		return t.GetTokenType() == ArcParserLINE_END
	})
}

// lineEnd returns the hidden token t as a LINE_END that the parser reads.
func lineEnd(t antlr.Token) antlr.Token {
	marked := antlr.CommonTokenFactoryDEFAULT.Create(
		t.GetSource(),
		ArcParserLINE_END,
		"",
		antlr.TokenDefaultChannel,
		t.GetStart(),
		t.GetStop(),
		t.GetLine(),
		t.GetColumn(),
	)
	marked.SetTokenIndex(t.GetTokenIndex())
	return marked
}

// endsItem reports whether an item can end with a token of the type kind.
func endsItem(kind int) bool {
	switch kind {
	case ArcLexerIDENTIFIER, ArcLexerCHANNEL_PATH, ArcLexerINTEGER_LITERAL,
		ArcLexerFLOAT_LITERAL, ArcLexerSTR_LITERAL, ArcLexerSTR_LITERAL_MULTI,
		ArcLexerTRUE, ArcLexerFALSE, ArcLexerRPAREN, ArcLexerRBRACKET, ArcLexerRBRACE,
		ArcLexerNEXT, ArcLexerBREAK, ArcLexerCONTINUE:
		return true
	}
	return false
}
