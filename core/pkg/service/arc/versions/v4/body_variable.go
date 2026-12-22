// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"strings"
	"unicode"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
)

// DeclareBodyVariables declares a variable for each named top-level body with no ().
func DeclareBodyVariables(src string) string {
	var (
		tokens = visibleTokens(src, channelv1.StoredConfig(src))
		runes  = []rune(src)
		out    strings.Builder
		copied = 0
		depth  = 0
	)
	for i, tok := range tokens {
		switch tok.GetTokenType() {
		case parser.ArcLexerLBRACE:
			depth++
		case parser.ArcLexerRBRACE:
			depth = max(depth-1, 0)
		case parser.ArcLexerSTAGE, parser.ArcLexerSEQUENCE:
			if depth > 0 || !namesBareBody(tokens, i) {
				continue
			}
			name := tokens[i+1]
			// SY-7905: migration fix needs to happen, for a use above the variable.
			out.WriteString(string(runes[copied:tok.GetStart()]))
			out.WriteString(name.GetText() + " := " + tok.GetText())
			// A comment between the keyword and the name stays after the keyword.
			out.WriteString(strings.TrimRightFunc(
				string(runes[tok.GetStop()+1:name.GetStart()]), unicode.IsSpace,
			))
			copied = name.GetStop() + 1
		}
	}
	if copied == 0 {
		return src
	}
	out.WriteString(string(runes[copied:]))
	return out.String()
}

// namesBareBody reports whether the keyword at i names a body with no parentheses.
func namesBareBody(tokens []antlr.Token, i int) bool {
	// A name on a body that a flow or a variable holds is an error of its own.
	return kindAt(tokens, i+1) == parser.ArcLexerIDENTIFIER &&
		kindAt(tokens, i+2) == parser.ArcLexerLBRACE &&
		!takesBody(kindAt(tokens, i-1))
}

// takesBody reports whether a token of type t can have a stage or sequence after it.
func takesBody(t int) bool {
	switch t {
	case parser.ArcLexerARROW, parser.ArcLexerTRANSITION, parser.ArcLexerCOLON,
		parser.ArcLexerDECLARE:
		return true
	}
	return false
}

// kindAt returns the type of tokens[i], or antlr.TokenInvalidType past either end.
func kindAt(tokens []antlr.Token, i int) int {
	if i < 0 || i >= len(tokens) {
		return antlr.TokenInvalidType
	}
	return tokens[i].GetTokenType()
}
