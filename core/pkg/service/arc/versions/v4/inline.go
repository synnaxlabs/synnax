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

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
)

// AddInline puts inline in front of each anonymous stage or sequence in src that has
// none. Comments, strings and layout are kept, and a second run changes nothing. cfgs
// sets how names lex, as in parser.Parse.
func AddInline(src string, cfgs ...parser.Config) string {
	var (
		tokens = visibleTokens(src, parser.ConfigOf(cfgs...))
		runes  = []rune(src)
		out    strings.Builder
		copied = 0
	)
	for i, tok := range tokens {
		if !anonymousBody(tokens, i) {
			continue
		}
		out.WriteString(string(runes[copied:tok.GetStart()]))
		out.WriteString(parser.LiteralINLINE + " ")
		copied = tok.GetStart()
	}
	out.WriteString(string(runes[copied:]))
	return out.String()
}

// anonymousBody reports whether tokens[i] starts a stage or sequence that has no name
// and no inline in front of it.
func anonymousBody(tokens []antlr.Token, i int) bool {
	t := tokens[i].GetTokenType()
	if t != parser.ArcLexerSTAGE && t != parser.ArcLexerSEQUENCE {
		return false
	}
	if i+1 >= len(tokens) || tokens[i+1].GetTokenType() != parser.ArcLexerLBRACE {
		return false
	}
	if i == 0 {
		return true
	}
	prev := tokens[i-1].GetTokenType()
	// An export with no name is an error that inline does not fix.
	return prev != parser.ArcLexerINLINE && prev != parser.ArcLexerEXPORT
}
