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
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/debounce"
	"github.com/synnaxlabs/x/diagnostics"
	lsp "github.com/synnaxlabs/x/lsp"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

type documentMetadata struct {
	isFunctionBlock bool
	isModule        bool
}

func extractMetadataFromURI(docURI uri.URI) *documentMetadata {
	uriStr := string(docURI)
	return &documentMetadata{
		isFunctionBlock: strings.HasPrefix(uriStr, "arc://block/"),
		isModule:        strings.HasPrefix(uriStr, "arc://module/"),
	}
}

type document struct {
	metadata    *documentMetadata
	Content     string
	URI         uri.URI
	IR          ir.IR
	Diagnostics diagnostics.Diagnostics
	// analyzed is the content that IR and Diagnostics come from.
	analyzed  string
	Version   int32
	debouncer *debounce.Debouncer
	wordChars lsp.WordChars
	// tokens is shared by every snapshot of the document.
	tokens *tokenCache
}

// contentTokens are the tokens of one content and of the placeholders of its format
// strings, and the dotted names of each.
type contentTokens struct {
	tokens []antlr.Token
	paths  []pathToken
	// placeholders holds the tokens of each placeholder, placed in the content.
	placeholders     [][]antlr.Token
	placeholderPaths []pathToken
}

// tokenCache holds the tokens of one content until the content changes. The semantic
// tokens, a rename, and each lookup by position share them.
type tokenCache struct {
	// cfg is the lexer configuration of the content.
	cfg     parser.Config
	mu      sync.Mutex
	content string
	lexed   bool
	contentTokens
}

// of returns the tokens of content. Callers must not change them.
func (c *tokenCache) of(content string) contentTokens {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.lexed || c.content != content {
		tokens := tokenizeContent(content, c.cfg)
		placeholders := placeholderTokens(tokens, c.cfg)
		placeholderPaths := make([]pathToken, 0, len(placeholders))
		for _, inner := range placeholders {
			placeholderPaths = append(placeholderPaths, linePaths(inner)...)
		}
		c.content, c.lexed = content, true
		c.contentTokens = contentTokens{
			tokens:           tokens,
			paths:            linePaths(tokens),
			placeholders:     placeholders,
			placeholderPaths: placeholderPaths,
		}
	}
	return c.contentTokens
}

// pathAt returns the dotted name whose text holds pos, in code or in a placeholder of a
// format string.
func (d *document) pathAt(pos protocol.Position) (pathToken, bool) {
	lexed := d.tokens.of(d.displayContent())
	if p, ok := pathTokenAt(lexed.paths, pos); ok {
		return p, true
	}
	return pathTokenAt(lexed.placeholderPaths, pos)
}

// pathTokenAt returns the path of ps that holds pos. ps must be in order and must not
// overlap.
func pathTokenAt(ps []pathToken, pos protocol.Position) (pathToken, bool) {
	// Only the first path that ends after pos can hold it.
	i := sort.Search(len(ps), func(i int) bool {
		end := ps[i].rng.End
		return end.Line > pos.Line ||
			(end.Line == pos.Line && end.Character > pos.Character)
	})
	if i < len(ps) && holds(ps[i].rng, pos) {
		return ps[i], true
	}
	return pathToken{}, false
}

// importsModule reports whether name is an import alias in scope.
func importsModule(ctx context.Context, scope *symbol.Symbol, name string) bool {
	sym, err := scope.Resolve(ctx, name, symbol.WithoutUsageTracking)
	return err == nil && sym.Kind == symbol.KindModuleAlias
}

func (d *document) isBlock() bool {
	return d.metadata != nil && d.metadata.isFunctionBlock
}

func (d *document) displayContent() string {
	return d.Content
}

func (d *document) toDocPosition(pos protocol.Position) protocol.Position {
	if !d.isBlock() {
		return pos
	}
	return unwrapPosition(pos, blockEnd(d.Content))
}

// blockEnd returns the position of the end of content, the body of a block.
func blockEnd(content string) protocol.Position {
	return protocol.Position{
		Line: uint32(strings.Count(content, "\n")),
		Character: uint32(
			utf8.RuneCountInString(content[strings.LastIndexByte(content, '\n')+1:]),
		),
	}
}

// unwrapPosition moves a position in the block that parser.WrapBlock made from a
// document to its place in the document, whose end is end. The closing brace sits on a
// line past end, so a position on that line moves to end.
func unwrapPosition(pos, end protocol.Position) protocol.Position {
	if pos.Line > end.Line {
		return end
	}
	if pos.Line == 0 && pos.Character > 0 {
		pos.Character--
	}
	return pos
}

func unwrapPositions(r protocol.Range, end protocol.Position) protocol.Range {
	return protocol.Range{
		Start: unwrapPosition(r.Start, end),
		End:   unwrapPosition(r.End, end),
	}
}

// unwrapDiagnostics moves the positions of diags, from analysis of the block that
// parser.WrapBlock made from content, to their places in content. It modifies diags in
// place.
func unwrapDiagnostics(
	diags diagnostics.Diagnostics,
	content string,
) diagnostics.Diagnostics {
	end := blockEnd(content)
	for i := range diags {
		d := &diags[i]
		d.Range = unwrapPositions(d.Range, end)
		for j := range d.Notes {
			d.Notes[j].Location.Range = unwrapPositions(d.Notes[j].Location.Range, end)
		}
		for _, fix := range d.Fixes {
			for k := range fix.Edits {
				fix.Edits[k].Range = unwrapPositions(fix.Edits[k].Range, end)
			}
		}
	}
	return diags
}

func (d *document) toDocRange(r protocol.Range) protocol.Range {
	return protocol.Range{
		Start: d.toDocPosition(r.Start),
		End:   d.toDocPosition(r.End),
	}
}

func (d *document) toDocLocation(loc *protocol.Location) *protocol.Location {
	if loc == nil {
		return nil
	}
	return &protocol.Location{
		URI:   loc.URI,
		Range: d.toDocRange(loc.Range),
	}
}

func (d *document) toDocLocations(locs []protocol.Location) []protocol.Location {
	if locs == nil {
		return nil
	}
	result := make([]protocol.Location, len(locs))
	for i, loc := range locs {
		result[i] = *d.toDocLocation(&loc)
	}
	return result
}

func (d *document) getWordAtPosition(pos protocol.Position) string {
	return lsp.GetWordAtPosition(d.displayContent(), pos, d.wordChars)
}

func (d *document) getWordRangeAtPosition(pos protocol.Position) *protocol.Range {
	return lsp.GetWordRangeAtPosition(d.displayContent(), pos, d.wordChars)
}

func (d *document) findScopeAtPosition(pos protocol.Position) *symbol.Symbol {
	return findScopeAt(d.IR.Symbols, d.isBlock(), pos)
}

// findScopeAt is the snapshot-friendly form of (*Document).findScopeAtPosition:
// it operates on a symbol tree and isBlock flag passed in by the caller so
// handlers can snapshot doc fields under the server lock and then resolve a
// scope without touching the live Document.
func findScopeAt(
	symbols *symbol.Symbol,
	isBlock bool,
	pos protocol.Position,
) *symbol.Symbol {
	if symbols == nil {
		return nil
	}
	astPos := pos
	if isBlock && pos.Line == 0 {
		astPos.Character++
	}
	at := fromProtocol(astPos)
	return symbol.ScopeAt(symbols, at.Line, at.Col)
}

// symbolAt returns the symbol at pos, or nil when no symbol resolves there.
func (d *document) symbolAt(ctx context.Context, pos protocol.Position) *symbol.Symbol {
	sym, err := d.resolveSymbolAtPosition(ctx, pos)
	if err != nil {
		return nil
	}
	return sym
}

func (d *document) resolveSymbolAtPosition(
	ctx context.Context,
	pos protocol.Position,
) (*symbol.Symbol, error) {
	scope := d.findScopeAtPosition(pos)
	if scope == nil {
		return nil, nil
	}
	// A dotted name that names a channel is one symbol, whichever segment holds pos.
	if p, ok := d.pathAt(pos); ok {
		sym, err := scope.ResolveName(ctx, p.name, symbol.WithoutUsageTracking)
		if err == nil && sym.Kind == symbol.KindChannel {
			return sym, nil
		}
	}
	word := d.getWordAtPosition(pos)
	if word == "" {
		return nil, nil
	}
	return scope.ResolveName(
		ctx,
		parser.Name{Head: word, Callee: d.calleeAt(pos)},
		symbol.WithoutUsageTracking,
	)
}

// calleeAt reports whether a call follows the name of code that holds pos.
func (d *document) calleeAt(pos protocol.Position) bool {
	tokens := d.tokens.of(d.displayContent()).tokens
	for i, t := range tokens {
		if t.GetTokenType() != parser.ArcLexerIDENTIFIER {
			continue
		}
		start, end := diagnostics.TokenStart(t), diagnostics.TokenEnd(t)
		if start.Line == pos.Line && start.Character <= pos.Character &&
			pos.Character <= end.Character {
			return calleeAt(tokens, i)
		}
	}
	return false
}
