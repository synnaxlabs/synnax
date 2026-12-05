// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lsp

import (
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"go.lsp.dev/protocol"
)

// pathToken is a dotted name on one line and its range.
type pathToken struct {
	name parser.Name
	rng  protocol.Range
}

// linePaths returns the dotted names of tokens that sit on one line, in order.
func linePaths(tokens []antlr.Token) []pathToken {
	paths := text.Paths(tokens, text.ImportNames(tokens))
	out := make([]pathToken, 0, len(paths))
	for _, p := range paths {
		first, last := tokens[p.Idents[0]], tokens[p.Idents[len(p.Idents)-1]]
		if first.GetLine() != last.GetLine() {
			continue
		}
		out = append(out, pathToken{
			name: p.Name,
			rng: protocol.Range{
				Start: tokenRange(first).Start,
				End:   tokenRange(last).End,
			},
		})
	}
	return out
}

// holds reports whether the one-line range r holds pos.
func holds(r protocol.Range, pos protocol.Position) bool {
	return pos.Line == r.Start.Line && pos.Character >= r.Start.Character &&
		pos.Character < r.End.Character
}

// tokenRange returns the range of a token that spans one line.
func tokenRange(t antlr.Token) protocol.Range {
	start := protocol.Position{
		Line:      uint32(t.GetLine() - 1),
		Character: uint32(t.GetColumn()),
	}
	end := start
	end.Character += uint32(utf8.RuneCountInString(t.GetText()))
	return protocol.Range{Start: start, End: end}
}
