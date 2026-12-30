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
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/x/diagnostics"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/set"
	"go.lsp.dev/protocol"
)

// pathToken is a dotted or a quoted name on one line.
type pathToken struct {
	name parser.Name
	rng  protocol.Range
	// last is the range of the last segment.
	last protocol.Range
}

// linePaths returns the dotted and the quoted names of tokens that sit on one line, in
// order.
func linePaths(tokens []antlr.Token) []pathToken {
	paths := text.Paths(tokens, text.ImportNames(tokens))
	out := make([]pathToken, 0, len(paths))
	for _, p := range paths {
		first, last := tokens[p.Idents[0]], tokens[p.Idents[len(p.Idents)-1]]
		if first.GetLine() != last.GetLine() {
			continue
		}
		if p.Name.Quoted {
			out = append(out, quotedPathToken(p.Name, first))
			continue
		}
		out = append(out, pathToken{
			name: p.Name,
			rng: protocol.Range{
				Start: tokenRange(first).Start,
				End:   tokenRange(last).End,
			},
			last: tokenRange(last),
		})
	}
	return out
}

// quotedPathToken returns the path of the CHANNEL_PATH token t. The last segment is
// inside the quotes.
func quotedPathToken(name parser.Name, t antlr.Token) pathToken {
	var (
		raw = t.GetText()
		// In a format string, an escape is longer in the source than in the text.
		width = xmath.MustNarrow[uint32](t.GetStop() - t.GetStart() + 1)
		rng   = tokenRange(t)
	)
	rng.End.Character = rng.Start.Character + width
	last := protocol.Range{Start: rng.Start, End: rng.End}
	last.Start.Character++
	last.End.Character--
	if dot := strings.LastIndexByte(raw, '.'); dot >= 0 &&
		utf8.RuneCountInString(raw) == int(width) {
		last.Start.Character = rng.Start.Character +
			xmath.MustNarrow[uint32](utf8.RuneCountInString(raw[:dot+1]))
	}
	return pathToken{name: name, rng: rng, last: last}
}

// prefixAt returns the name of p up to the end of the segment that holds pos.
func (p pathToken) prefixAt(pos protocol.Position) parser.Name {
	if p.name.Quoted {
		return p.name
	}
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

// copyMember returns the member that name names through a variable or a parameter.
func copyMember(
	ctx context.Context,
	scope *symbol.Symbol,
	name parser.Name,
) *symbol.Symbol {
	name.Callee = false
	if body := scope.BodyInput(name).BodyType(); body != nil && name.Tail != "" {
		return body.BodyMember(name.Tail)
	}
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

// listedMembers returns the member that the name at each position declares in a list.
func listedMembers(root *symbol.Symbol) map[protocol.Position]*symbol.Symbol {
	if root == nil {
		return nil
	}
	out := make(map[protocol.Position]*symbol.Symbol)
	var add func(holder *symbol.Symbol)
	add = func(holder *symbol.Symbol) {
		for _, m := range holder.BodyMembers() {
			if decl, ok := m.AST.(parser.IMemberTypeContext); ok {
				out[diagnostics.TokenStart(decl.IDENTIFIER().GetSymbol())] = m
				add(m)
			}
		}
	}
	for _, decl := range root.Children() {
		for _, t := range decl.BodyTypes {
			if t.IsMemberList() {
				add(t)
			}
		}
	}
	return out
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
	for _, p := range text.Paths(tokens, imports) {
		first := tokens[p.Idents[0]]
		scope := symbol.ScopeAt(root, first.GetLine(), first.GetColumn())
		name := parser.Name{Head: p.Name.Head}
		for i := 1; i < len(p.Idents); i++ {
			if i > 1 {
				name.Tail += "."
			}
			name.Tail += tokens[p.Idents[i]].GetText()
			member := copyMember(ctx, scope, name)
			if member == nil {
				continue
			}
			if out == nil {
				out = make(map[int]*symbol.Symbol)
			}
			out[p.Idents[i]] = member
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
	return protocol.Range{
		Start: diagnostics.TokenStart(t),
		End:   diagnostics.TokenEnd(t),
	}
}
