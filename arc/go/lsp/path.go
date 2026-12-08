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
	"context"
	"strings"
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/set"
	"go.lsp.dev/protocol"
)

// barePath is a dotted name in a token stream: an identifier, then one or more pairs of
// a dot and an identifier.
type barePath struct {
	// idents holds the index of each identifier of the path in the token stream.
	idents []int
	name   parser.Name
}

// barePaths returns the dotted names of tokens in order, skipping the identifiers in
// skip, which hold the paths of imports.
func barePaths(tokens []antlr.Token, skip set.Set[int]) []barePath {
	var (
		paths []barePath
		run   []int
	)
	end := func() {
		if len(run) > 1 {
			paths = append(paths, barePath{idents: run, name: pathName(tokens, run)})
		}
		run = nil
	}
	expectDot := false
	for i, t := range tokens {
		if t.GetChannel() != antlr.TokenDefaultChannel {
			continue
		}
		switch tt := t.GetTokenType(); {
		case expectDot && tt == parser.ArcLexerDOT:
			expectDot = false
		case !expectDot && tt == parser.ArcLexerIDENTIFIER && !skip.Contains(i):
			run, expectDot = append(run, i), true
		default:
			// A dot that no identifier follows ends the path before it.
			end()
			expectDot = false
			if tt == parser.ArcLexerIDENTIFIER && !skip.Contains(i) {
				run, expectDot = []int{i}, true
			}
		}
	}
	end()
	return paths
}

func pathName(tokens []antlr.Token, idents []int) parser.Name {
	var tail strings.Builder
	for i, idx := range idents[1:] {
		if i > 0 {
			tail.WriteByte('.')
		}
		tail.WriteString(tokens[idx].GetText())
	}
	return parser.Name{
		Head:   tokens[idents[0]].GetText(),
		Tail:   tail.String(),
		Callee: callFollows(tokens, idents[len(idents)-1]),
	}
}

// callFollows reports whether the next token after i that the parser reads opens a
// call.
func callFollows(tokens []antlr.Token, i int) bool {
	for _, t := range tokens[i+1:] {
		if t.GetChannel() == antlr.TokenDefaultChannel {
			return t.GetTokenType() == parser.ArcLexerLPAREN
		}
	}
	return false
}

// calleeAt reports whether a call follows the name that the identifier at i is a
// segment of, as in `len(x)` or `math.avg(x)`.
func calleeAt(tokens []antlr.Token, i int) bool {
	for i+2 < len(tokens) && tokens[i+1].GetTokenType() == parser.ArcLexerDOT &&
		tokens[i+2].GetTokenType() == parser.ArcLexerIDENTIFIER {
		i += 2
	}
	return callFollows(tokens, i)
}

// pathToken is a dotted name on one line and its range.
type pathToken struct {
	name parser.Name
	rng  protocol.Range
}

// linePaths returns the dotted names of tokens that sit on one line, in order.
func linePaths(tokens []antlr.Token) []pathToken {
	paths := barePaths(tokens, importContextIdents(tokens))
	out := make([]pathToken, 0, len(paths))
	for _, p := range paths {
		first, last := tokens[p.idents[0]], tokens[p.idents[len(p.idents)-1]]
		if first.GetLine() != last.GetLine() {
			continue
		}
		out = append(out, pathToken{
			name: p.name,
			rng: protocol.Range{
				Start: tokenRange(first).Start,
				End:   tokenRange(last).End,
			},
		})
	}
	return out
}

// prefixAt returns the name of p up to the end of the segment that holds pos.
func (p pathToken) prefixAt(pos protocol.Position) parser.Name {
	runes := []rune(p.name.String())
	// A path with a space in it has no column for each segment.
	if len(runes) != int(p.rng.End.Character-p.rng.Start.Character) {
		return p.name
	}
	end := int(pos.Character - p.rng.Start.Character)
	for end < len(runes) && runes[end] != '.' {
		end++
	}
	head, tail, _ := strings.Cut(string(runes[:end]), ".")
	return parser.Name{Head: head, Tail: tail}
}

// copyMember returns the stage or sequence that name names in the body of a variable.
func copyMember(
	ctx context.Context,
	scope *symbol.Symbol,
	name parser.Name,
) *symbol.Symbol {
	name.Callee = false
	variable, tail, err := scope.CopyVariable(ctx, name, symbol.WithoutUsageTracking)
	if err != nil || variable == nil || tail == "" {
		return nil
	}
	sym, err := scope.ResolveName(ctx, name, symbol.WithoutUsageTracking)
	if err != nil || (sym.Kind != symbol.KindStage && sym.Kind != symbol.KindSequence) {
		return nil
	}
	return sym
}

// pathMemberIdents returns the member of a body that each identifier in tokens names.
func pathMemberIdents(
	ctx context.Context,
	tokens []antlr.Token,
	imports set.Set[int],
	root *symbol.Symbol,
) map[int]*symbol.Symbol {
	if root == nil {
		return nil
	}
	var out map[int]*symbol.Symbol
	for _, p := range barePaths(tokens, imports) {
		first := tokens[p.idents[0]]
		scope := symbol.ScopeAt(root, first.GetLine(), first.GetColumn())
		for i := 1; i < len(p.idents); i++ {
			member := copyMember(ctx, scope, pathName(tokens, p.idents[:i+1]))
			if member == nil {
				continue
			}
			if out == nil {
				out = make(map[int]*symbol.Symbol)
			}
			out[p.idents[i]] = member
		}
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

// placeholderTokens returns the tokens of each placeholder of the format strings in
// tokens, each at its line and column in the content.
func placeholderTokens(tokens []antlr.Token, cfg parser.Config) [][]antlr.Token {
	var out [][]antlr.Token
	for _, t := range tokens {
		switch t.GetTokenType() {
		case parser.ArcLexerSTR_LITERAL, parser.ArcLexerSTR_LITERAL_MULTI:
		default:
			continue
		}
		prefixLen, segs, ok := fmtStrSegments(t.GetText())
		if !ok {
			continue
		}
		at, bodyOff := tokenPositions(t), prefixLen+fmtStrDelimLen
		for _, seg := range segs {
			if seg.IsPlaceholder {
				out = append(out, placedTokens(seg, at, bodyOff, cfg))
			}
		}
	}
	return out
}

// placedTokens returns the tokens of the placeholder seg, each at its line and column
// in the content. at holds the position of each byte of the string token, whose body
// starts at bodyOff.
func placedTokens(
	seg literal.FmtStrSegment,
	at []protocol.Position,
	bodyOff int,
	cfg parser.Config,
) []antlr.Token {
	inner := tokenizeContent(seg.Text, cfg)
	// A token counts runes, and the offsets of a segment count bytes.
	runeStart := make([]int, 0, len(seg.Text)+1)
	for i := range seg.Text {
		runeStart = append(runeStart, i)
	}
	runeStart = append(runeStart, len(seg.Text))
	placed := make([]antlr.Token, 0, len(inner))
	for _, t := range inner {
		if t.GetTokenType() == antlr.TokenEOF {
			continue
		}
		p := at[bodyOff+seg.Offsets[runeStart[t.GetStart()]]]
		placed = append(placed, antlr.CommonTokenFactoryDEFAULT.Create(
			t.GetSource(),
			t.GetTokenType(),
			t.GetText(),
			t.GetChannel(),
			t.GetStart(),
			t.GetStop(),
			int(p.Line)+1,
			int(p.Character),
		))
	}
	return placed
}
