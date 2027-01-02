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
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/x/diagnostics"
	lsp "github.com/synnaxlabs/x/lsp"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

type documentMetadata struct {
	isFunctionBlock bool
	isModule        bool
	// stored is true when the document is the live text of a stored record, which the
	// host edits when it renames a channel. A URI marks it with a stored query.
	stored bool
}

func extractMetadataFromURI(docURI uri.URI) *documentMetadata {
	uriStr := string(docURI)
	u, err := url.Parse(uriStr)
	return &documentMetadata{
		isFunctionBlock: strings.HasPrefix(uriStr, "arc://block/"),
		isModule:        strings.HasPrefix(uriStr, "arc://module/"),
		stored:          err == nil && u.Query().Has("stored"),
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
		tokens := tokenizeContent(content, parser.Config{})
		holders := text.Placeholders(tokens, parser.Config{})
		placeholders := make([][]antlr.Token, 0, len(holders))
		placeholderPaths := make([]pathToken, 0, len(holders))
		for _, holder := range holders {
			placeholders = append(placeholders, holder.Tokens)
			placeholderPaths = append(placeholderPaths, linePaths(holder.Tokens)...)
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

// inText reports whether pos is in a comment or in the text of a string, outside the
// placeholders of a format string.
func (d *document) inText(pos protocol.Position) bool {
	lexed := d.tokens.of(d.Content)
	for _, t := range lexed.tokens {
		switch t.GetTokenType() {
		case parser.ArcLexerSTR_LITERAL, parser.ArcLexerSTR_LITERAL_MULTI,
			parser.ArcLexerSINGLE_LINE_COMMENT, parser.ArcLexerMULTI_LINE_COMMENT:
		default:
			continue
		}
		// A caret at the end of a line comment is still in the comment.
		if !spans(t, pos, t.GetTokenType() == parser.ArcLexerSINGLE_LINE_COMMENT) {
			continue
		}
		// A caret just after the last name of a placeholder is still on that name.
		return !slices.ContainsFunc(lexed.placeholders, func(p []antlr.Token) bool {
			return slices.ContainsFunc(
				p,
				func(t antlr.Token) bool { return spans(t, pos, true) },
			)
		})
	}
	return false
}

// spans reports whether the text of t holds pos. When endHeld is true, a pos at the end
// of t counts as held.
func spans(t antlr.Token, pos protocol.Position, endHeld bool) bool {
	start, end := diagnostics.TokenStart(t), diagnostics.TokenEnd(t)
	before := func(a, b protocol.Position) bool {
		return a.Line < b.Line || (a.Line == b.Line && a.Character < b.Character)
	}
	return !before(pos, start) && (before(pos, end) || endHeld && pos == end)
}

// pathAt returns the dotted or quoted name whose text holds pos, in code or in a
// placeholder of a format string.
func (d *document) pathAt(pos protocol.Position) (pathToken, bool) {
	lexed := d.tokens.of(d.Content)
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

func (d *document) stored() bool {
	return d.metadata != nil && d.metadata.stored
}

func (d *document) toDocPosition(pos protocol.Position) protocol.Position {
	if !d.isBlock() {
		return pos
	}
	return parser.UnwrapPosition(pos, d.Content)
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

func (d *document) getWordAtPosition(pos protocol.Position) string {
	return lsp.GetWordAtPosition(d.Content, pos, d.wordChars)
}

func (d *document) getWordRangeAtPosition(pos protocol.Position) *protocol.Range {
	return lsp.GetWordRangeAtPosition(d.Content, pos, d.wordChars)
}

func (d *document) findScopeAtPosition(pos protocol.Position) *symbol.Symbol {
	return findScopeAt(d.IR.Symbols, d.isBlock(), pos)
}

// findScopeAt returns the scope of symbols at pos, in a block document when isBlock is
// true.
func findScopeAt(
	symbols *symbol.Symbol,
	isBlock bool,
	pos protocol.Position,
) *symbol.Symbol {
	if symbols == nil {
		return nil
	}
	at := fromProtocol(astPosition(isBlock, pos))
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

// declaredHere returns sym, or nil when sym is nil or has its declaration in the text
// of a module.
func (d *document) declaredHere(sym *symbol.Symbol) *symbol.Symbol {
	if sym == nil || sym.Root() != d.IR.Symbols {
		return nil
	}
	return sym
}

// toRunes converts the character of pos from the UTF-16 units that LSP clients count to
// the runes that ANTLR counts.
func (d *document) toRunes(pos protocol.Position) protocol.Position {
	return runePosition(d.Content, pos)
}

// runeRange converts the characters of r in content from UTF-16 units to runes.
func runeRange(content string, r protocol.Range) protocol.Range {
	return protocol.Range{
		Start: runePosition(content, r.Start),
		End:   runePosition(content, r.End),
	}
}

// runePosition is the inverse of utf16Position, and also keeps the distance of a
// position past the end of its line.
func runePosition(content string, pos protocol.Position) protocol.Position {
	line, ok := lsp.GetLine(content, pos.Line)
	if !ok {
		return pos
	}
	var units, extra uint32
	for _, r := range line {
		if units >= pos.Character {
			break
		}
		n := uint32(utf16.RuneLen(r))
		units += n
		extra += n - 1
	}
	pos.Character -= extra
	return pos
}

// resolveSymbolAtPosition returns the symbol at pos, a position of an LSP client.
func (d *document) resolveSymbolAtPosition(
	ctx context.Context,
	pos protocol.Position,
) (*symbol.Symbol, error) {
	at := d.toRunes(pos)
	scope := d.findScopeAtPosition(at)
	if scope == nil || d.inText(at) {
		return nil, nil
	}
	if param, argument := d.argumentAt(ctx, at); argument {
		return d.declaredHere(param), nil
	}
	// A dotted name that names a channel is one symbol, whichever segment holds pos.
	if p, ok := d.pathAt(at); ok {
		sym, err := scope.ResolveName(ctx, p.name, symbol.WithoutUsageTracking)
		// The words of a quoted name are no names of their own.
		if p.name.Quoted {
			return sym, err
		}
		if err == nil && sym.Kind == symbol.KindChannel {
			return sym, nil
		}
		if member := copyMember(ctx, scope, p.prefixAt(at)); member != nil {
			return d.declaredHere(member), nil
		}
		if member := structMember(ctx, scope, p.prefixAt(at)); member != nil {
			return d.declaredHere(member), nil
		}
	}
	word := d.getWordAtPosition(pos)
	if word == "" {
		return nil, nil
	}
	return scope.ResolveName(
		ctx,
		parser.Name{Head: word, Callee: d.calleeAt(at)},
		symbol.WithoutUsageTracking,
		symbol.AsDeclared,
	)
}

// channelReads returns the range of each token of lexed, in code and in the
// placeholders of format strings, that reads a channel by the bare name. analysis is
// the analysis of the content of lexed, a block when block is true.
func channelReads(
	ctx context.Context,
	lexed contentTokens,
	analysis ir.IR,
	block bool,
	name string,
) []protocol.Range {
	var ranges []protocol.Range
	for _, tokens := range append([][]antlr.Token{lexed.tokens}, lexed.placeholders...) {
		paths := pathChannelIdents(ctx, tokens, text.ImportNames(tokens), analysis)
		for i, t := range tokens {
			if t.GetTokenType() != parser.ArcLexerIDENTIFIER || t.GetText() != name ||
				paths.Contains(i) {
				continue
			}
			if _, argument := text.ArgumentCallee(tokens, i); argument {
				continue
			}
			start := diagnostics.TokenStart(t)
			scope := findScopeAt(analysis.Symbols, block, start)
			at := parser.Name{Head: name, Callee: text.CalleeAt(tokens, i)}
			sym, err := scope.ResolveName(ctx, at, symbol.WithoutUsageTracking)
			// A read above a local of the name reads what the scopes above hold.
			for err == nil && declaredBelow(sym, block, start) {
				sym, err = sym.Parent.Parent.
					ResolveName(ctx, at, symbol.WithoutUsageTracking)
			}
			if err == nil && sym.Kind == symbol.KindChannel {
				ranges = append(
					ranges,
					protocol.Range{Start: start, End: diagnostics.TokenEnd(t)},
				)
			}
		}
	}
	return ranges
}

// declaredBelow reports whether sym is a local variable whose declaration comes after
// pos in the document.
func declaredBelow(sym *symbol.Symbol, isBlock bool, pos protocol.Position) bool {
	if !sym.IsValueVariable() || sym.AST == nil || sym.Parent == nil ||
		sym.Parent.Parent == nil {
		return false
	}
	declared := diagnostics.TokenStart(sym.AST.GetStart())
	at := astPosition(isBlock, pos)
	return declared.Line > at.Line ||
		declared.Line == at.Line && declared.Character > at.Character
}

// astPosition returns the position in the parsed text of pos in the document. A block
// parses inside a brace, which moves its first line by one character.
func astPosition(isBlock bool, pos protocol.Position) protocol.Position {
	if isBlock && pos.Line == 0 {
		pos.Character++
	}
	return pos
}

// calleeAt reports whether a call follows the name that holds pos.
func (d *document) calleeAt(pos protocol.Position) bool {
	tokens, i := d.identifierAt(pos)
	return i >= 0 && text.CalleeAt(tokens, i)
}

// argumentAt reports whether the name that holds pos names an argument of a call, and
// returns the parameter that it names, or nil when the callee has no such parameter.
func (d *document) argumentAt(
	ctx context.Context,
	pos protocol.Position,
) (*symbol.Symbol, bool) {
	tokens, i := d.identifierAt(pos)
	if i < 0 {
		return nil, false
	}
	return argumentParam(ctx, tokens, i, d.IR.Symbols, d.isBlock())
}

// identifierAt returns the identifier that holds pos or ends there, as its index in the
// tokens of the code or of a placeholder of a format string, or -1 when none does.
func (d *document) identifierAt(pos protocol.Position) ([]antlr.Token, int) {
	lexed := d.tokens.of(d.Content)
	for _, tokens := range append([][]antlr.Token{lexed.tokens}, lexed.placeholders...) {
		for i, t := range tokens {
			if t.GetTokenType() != parser.ArcLexerIDENTIFIER {
				continue
			}
			start, end := diagnostics.TokenStart(t), diagnostics.TokenEnd(t)
			if start.Line == pos.Line && start.Character <= pos.Character &&
				pos.Character <= end.Character {
				return tokens, i
			}
		}
	}
	return nil, -1
}

// argumentParam reports whether the identifier at i names an argument of a call, and
// returns the parameter that it names, or nil when the callee has no such parameter. A
// parameter of the standard library has no declaration, so its symbol has no AST.
func argumentParam(
	ctx context.Context,
	tokens []antlr.Token,
	i int,
	root *symbol.Symbol,
	block bool,
) (*symbol.Symbol, bool) {
	call, argument := text.ArgumentCallee(tokens, i)
	if !argument || len(call.Idents) == 0 || root == nil {
		return nil, argument
	}
	start := diagnostics.TokenStart(tokens[call.Idents[0]])
	callee, err := findScopeAt(root, block, start).
		ResolveName(ctx, call.Name, symbol.WithoutUsageTracking)
	if err != nil {
		return nil, true
	}
	name := tokens[i].GetText()
	for _, param := range callee.FilterChildrenByKind(symbol.KindInput) {
		if param.Name == name {
			return param, true
		}
	}
	if param, ok := callee.Type.Inputs.Get(name); ok {
		return &symbol.Symbol{
			Name: name, Kind: symbol.KindInput, Type: param.Type,
		}, true
	}
	return nil, true
}
