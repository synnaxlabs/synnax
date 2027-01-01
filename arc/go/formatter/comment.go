// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package formatter

import (
	"github.com/antlr4-go/antlr/v4"
)

// commentAttacher binds each comment to a visible token by source position. It binds
// before the printer reorders tokens, so a comment moves with its token.
type commentAttacher struct {
	leading   map[antlr.Token][]antlr.Token
	trailing  map[antlr.Token]antlr.Token
	remaining []antlr.Token
}

// newCommentAttacher binds comments to tokens, which must be in source order. A
// comment on a line before a token leads that token. A comment after the last token
// on a line trails that token. Other comments remain for the end of the output.
func newCommentAttacher(tokens, comments []antlr.Token) *commentAttacher {
	ca := &commentAttacher{
		leading:  make(map[antlr.Token][]antlr.Token),
		trailing: make(map[antlr.Token]antlr.Token),
	}
	next := 0
	for i, tok := range tokens {
		if tok.GetTokenType() == antlr.TokenEOF {
			break
		}
		start := next
		for next < len(comments) && comments[next].GetLine() < tok.GetLine() {
			next++
		}
		if next > start {
			ca.leading[tok] = comments[start:next]
		}
		if next < len(comments) && isLastTokenOnLine(tok, i, tokens) {
			comment := comments[next]
			if comment.GetLine() == lastLine(tok) &&
				comment.GetStart() > tok.GetStop() {
				ca.trailing[tok] = comment
				next++
			}
		}
	}
	ca.remaining = comments[next:]
	return ca
}

func (ca *commentAttacher) getLeadingComments(tok antlr.Token) []antlr.Token {
	leading := ca.leading[tok]
	delete(ca.leading, tok)
	return leading
}

func (ca *commentAttacher) getTrailingComment(tok antlr.Token) antlr.Token {
	trailing := ca.trailing[tok]
	delete(ca.trailing, tok)
	return trailing
}

func (ca *commentAttacher) getRemainingComments() []antlr.Token {
	remaining := ca.remaining
	ca.remaining = nil
	return remaining
}
