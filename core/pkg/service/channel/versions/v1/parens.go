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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
)

// TouchParens removes the space between each name and its paren, except after an arrow.
func TouchParens(src string, cfgs ...parser.Config) string {
	lexer := parser.NewLexer(src, parser.ConfigOf(cfgs...))
	lexer.RemoveErrorListeners()
	var tokens []antlr.Token
	for _, t := range lexer.GetAllTokens() {
		if t.GetChannel() == antlr.TokenDefaultChannel {
			tokens = append(tokens, t)
		}
	}
	var (
		runes  = []rune(src)
		out    strings.Builder
		copied = 0
	)
	for i := range tokens {
		if !gapBeforeParen(runes, tokens, i) {
			continue
		}
		out.WriteString(string(runes[copied : tokens[i].GetStop()+1]))
		copied = tokens[i+1].GetStart()
	}
	out.WriteString(string(runes[copied:]))
	return out.String()
}

// gapBeforeParen reports whether TouchParens removes the space after the name at i.
func gapBeforeParen(runes []rune, tokens []antlr.Token, i int) bool {
	if i+1 >= len(tokens) || tokens[i+1].GetTokenType() != parser.ArcLexerLPAREN {
		return false
	}
	gap := string(runes[tokens[i].GetStop()+1 : tokens[i+1].GetStart()])
	if gap == "" || strings.TrimSpace(gap) != "" {
		return false
	}
	before := antlr.TokenInvalidType
	if i > 0 {
		before = tokens[i-1].GetTokenType()
	}
	switch tokens[i].GetTokenType() {
	case parser.ArcLexerIDENTIFIER:
	case parser.ArcLexerFOR:
		if before != parser.ArcLexerDOT {
			return false
		}
	default:
		return false
	}
	switch before {
	case parser.ArcLexerFUNC:
		return true
	case parser.ArcLexerSTAGE, parser.ArcLexerSEQUENCE:
		// An empty list is an error that this rewrite does not fix.
		return i+2 < len(tokens) && tokens[i+2].GetTokenType() != parser.ArcLexerRPAREN
	}
	if tokens[i].GetLine() != tokens[i+1].GetLine() {
		return false
	}
	first := i
	for first >= 2 && tokens[first-1].GetTokenType() == parser.ArcLexerDOT &&
		tokens[first-2].GetTokenType() == parser.ArcLexerIDENTIFIER {
		first -= 2
	}
	if first == 0 {
		return true
	}
	switch tokens[first-1].GetTokenType() {
	case parser.ArcLexerARROW, parser.ArcLexerTRANSITION, parser.ArcLexerCOLON:
		return false
	}
	return true
}

// NewParenMigration returns the migration that runs TouchParens on each calculation.
func NewParenMigration(cfg parser.Config) gorp.Migration {
	return migrate.NewEntry(
		"v63_touch_calculation_parens",
		func(_ context.Context, c Channel) (Channel, error) {
			c.Expression = TouchParens(c.Expression, cfg)
			return c, nil
		},
	)
}
