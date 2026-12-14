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
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/set"
)

// TouchParens removes each gap between a name and its paren, except after an arrow.
func TouchParens(src string, cfgs ...parser.Config) string {
	s := newStream(src, parser.ConfigOf(cfgs...))
	e := editor{
		src:     []rune(src),
		replace: map[int]rune{},
		insert:  map[int]string{},
		drop:    make(set.Set[int]),
	}
	for i := range s.tokens {
		if paren := s.gapParen(i); paren != -1 {
			e.moveGap(s.tokens[i], s.tokens[paren], s.tokens[s.match[paren]])
		}
	}
	return e.apply()
}

// gapParen returns the index of the paren to move to the name at i, or -1.
func (s stream) gapParen(i int) int {
	var (
		tokens = s.tokens
		before = -1
		paren  = i + 1
	)
	if i > 0 {
		before = tokens[i-1].GetTokenType()
	}
	switch tokens[i].GetTokenType() {
	case parser.ArcLexerIDENTIFIER:
	case parser.ArcLexerFOR:
		if before != parser.ArcLexerDOT {
			return -1
		}
	default:
		return -1
	}
	if paren >= len(tokens) || tokens[paren].GetTokenType() != parser.ArcLexerLPAREN ||
		adjacent(tokens[i], tokens[paren]) || s.match[paren] == -1 {
		return -1
	}
	switch before {
	case parser.ArcLexerFUNC:
		return paren
	case parser.ArcLexerSTAGE, parser.ArcLexerSEQUENCE:
		// An empty list is an error that this rewrite does not fix.
		if s.match[paren] == paren+1 {
			return -1
		}
		return paren
	}
	if tokens[i].GetLine() != tokens[paren].GetLine() {
		return -1
	}
	first := i
	for first >= 2 && tokens[first-1].GetTokenType() == parser.ArcLexerDOT &&
		tokens[first-2].GetTokenType() == parser.ArcLexerIDENTIFIER {
		first -= 2
	}
	if first > 0 {
		switch tokens[first-1].GetTokenType() {
		case parser.ArcLexerARROW, parser.ArcLexerTRANSITION:
			return -1
		}
	}
	return paren
}
