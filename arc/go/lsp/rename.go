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
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
	"go.uber.org/zap"
)

func (s *Server) logUnexpectedSymbolError(sym *symbol.Symbol, err error) {
	if err != nil && !errors.Is(err, query.ErrNotFound) {
		s.cfg.L.Error(
			"unexpected failure resolving symbol",
			zap.Stringer("symbol", sym),
			zap.Error(err),
		)
	}
}

func isRenameable(sym *symbol.Symbol, err error) bool {
	if errors.Is(err, query.ErrNotFound) || sym == nil {
		return false
	}
	// A positional module alias (`import (math)`) carries the canonical
	// module name as its own — renaming the source text just breaks the
	// import, since no module by the new name exists. An `as` clause
	// (`import (math as t)`) introduces a user-chosen local name, which
	// is fair game to rename.
	if sym.Kind == symbol.KindModuleAlias &&
		sym.Target != nil &&
		sym.Name == sym.Target.Name {
		return false
	}
	// Source-defined symbols rename via text edits alone. Resolver-supplied
	// symbols opt in via Symbol.Renameable; the host's OnRename callback is
	// responsible for propagating the rename to the underlying resource.
	return sym.AST != nil || sym.Renameable
}

func (s *Server) PrepareRename(
	ctx context.Context,
	params *protocol.PrepareRenameParams,
) (protocol.PrepareRenameResult, error) {
	doc, ok := s.getDocument(params.TextDocument.URI)
	if !ok || doc.IR.Symbols == nil {
		return nil, nil
	}
	sym, err := doc.renameTarget(ctx, params.Position)
	if !isRenameable(sym, err) {
		return nil, nil
	}
	s.logUnexpectedSymbolError(sym, err)
	if r := doc.getWordRangeAtPosition(params.Position); r != nil {
		return r, nil
	}
	return nil, nil
}

func (s *Server) Rename(
	ctx context.Context,
	params *protocol.RenameParams,
) (*protocol.WorkspaceEdit, error) {
	doc, ok := s.getDocument(params.TextDocument.URI)
	if !ok || doc.IR.Symbols == nil {
		return nil, nil
	}
	targetSym, err := doc.renameTarget(ctx, params.Position)
	if !isRenameable(targetSym, err) {
		return nil, nil
	}
	s.logUnexpectedSymbolError(targetSym, err)
	// Reference matching for global symbols (no AST) re-resolves each identifier
	// through GlobalResolver, so it must run before OnRename — otherwise an
	// OnRename that renames the backing resource (e.g., a Synnax channel) makes
	// the old name unresolvable and renameTextEdits returns nothing.
	edits := s.renameTextEdits(ctx, doc, targetSym, params.NewName)
	if len(edits) == 0 {
		return nil, nil
	}
	if s.cfg.OnRename != nil {
		if err := s.cfg.OnRename(
			ctx,
			targetSym,
			targetSym.Name,
			params.NewName,
		); err != nil {
			return nil, err
		}
	}
	return &protocol.WorkspaceEdit{
		Changes: map[uri.URI][]protocol.TextEdit{
			params.TextDocument.URI: edits,
		},
	}, nil
}

// renameTextEdits walks every identifier token in doc, in code and in the placeholders
// of format strings, keeps the ones that resolve to the same symbol as targetSym, and
// emits a TextEdit per occurrence that replaces the token with newName.
func (s *Server) renameTextEdits(
	ctx context.Context,
	doc *document,
	targetSym *symbol.Symbol,
	newName string,
) []protocol.TextEdit {
	if doc.IR.Symbols == nil || targetSym == nil {
		return nil
	}
	lexed := doc.tokens.of(doc.Content)
	edits := s.tokenRenameEdits(ctx, doc, lexed.tokens, targetSym, newName)
	for _, inner := range lexed.placeholders {
		edits = append(
			edits,
			s.tokenRenameEdits(ctx, doc, inner, targetSym, newName)...,
		)
	}
	slices.SortFunc(edits, func(a, b protocol.TextEdit) int {
		return cmp.Or(
			cmp.Compare(a.Range.Start.Line, b.Range.Start.Line),
			cmp.Compare(a.Range.Start.Character, b.Range.Start.Character),
		)
	})
	return edits
}

// tokenRenameEdits returns the edits of renameTextEdits in tokens, the tokens of the
// code of doc or of one placeholder.
func (s *Server) tokenRenameEdits(
	ctx context.Context,
	doc *document,
	tokens []antlr.Token,
	targetSym *symbol.Symbol,
	newName string,
) []protocol.TextEdit {
	// Source-defined symbols match by AST identity. Global symbols (e.g.,
	// channels) have no AST and instead match by kind + name, since every
	// in-scope reference to the same name resolves to the same global symbol.
	matchByAST := targetSym.AST != nil
	// A bare name and a path can name one channel, so channels match by key, on the
	// channel's own name: the last segment of a path.
	channel := !matchByAST && targetSym.Kind == symbol.KindChannel
	name := targetSym.Name
	if channel {
		name = name[strings.LastIndexByte(name, '.')+1:]
	}
	imports := importContextIdents(tokens)
	channels := pathChannelIdents(ctx, tokens, imports, doc.IR)
	members := pathMemberIdents(ctx, tokens, imports, doc.IR.Symbols)
	var edits []protocol.TextEdit
	if channel {
		edits = pathRenameEdits(ctx, doc, tokens, imports, targetSym, name, newName)
	}
	for i, t := range tokens {
		// A segment of a dotted name that names a channel is part of that name.
		if t.GetTokenType() != parser.ArcLexerIDENTIFIER || channels.Contains(i) {
			continue
		}
		tokenText := t.GetText()
		if tokenText != name {
			continue
		}
		start := protocol.Position{
			Line:      uint32(t.GetLine() - 1),
			Character: uint32(t.GetColumn()),
		}
		sym, member := members[i]
		var err error
		if !member {
			sym, err = doc.findScopeAtPosition(start).ResolveName(
				ctx,
				parser.Name{Head: tokenText, Callee: calleeAt(tokens, i)},
				symbol.WithoutUsageTracking,
			)
		}
		if !isRenameable(sym, err) {
			continue
		}
		s.logUnexpectedSymbolError(sym, err)
		if matchByAST {
			if sym.AST != targetSym.AST {
				continue
			}
		} else if sym.Kind != targetSym.Kind || sym.AST != nil ||
			(channel && sym.ID != targetSym.ID) {
			continue
		}
		end := start
		end.Character += uint32(len(tokenText))
		edits = append(edits, protocol.TextEdit{
			Range:   protocol.Range{Start: start, End: end},
			NewText: newName,
		})
	}
	return edits
}

// pathRenameEdits returns an edit of the last segment of each dotted name in tokens
// that names the channel target, whose own name is name.
func pathRenameEdits(
	ctx context.Context,
	doc *document,
	tokens []antlr.Token,
	imports set.Set[int],
	target *symbol.Symbol,
	name string,
	newName string,
) []protocol.TextEdit {
	var edits []protocol.TextEdit
	for _, p := range barePaths(tokens, imports) {
		last := tokens[p.idents[len(p.idents)-1]]
		if last.GetText() != name {
			continue
		}
		first := tokens[p.idents[0]]
		scope := symbol.ScopeAt(doc.IR.Symbols, first.GetLine(), first.GetColumn())
		sym, err := scope.ResolveName(ctx, p.name, symbol.WithoutUsageTracking)
		if err != nil || sym.Kind != symbol.KindChannel || sym.ID != target.ID {
			continue
		}
		edits = append(
			edits,
			protocol.TextEdit{Range: tokenRange(last), NewText: newName},
		)
	}
	return edits
}

// renameTarget returns the symbol that a rename at pos renames. A segment of a dotted
// channel name other than the last names a folder, which a channel rename cannot
// rename, so it returns no symbol there.
func (d *document) renameTarget(
	ctx context.Context,
	pos protocol.Position,
) (*symbol.Symbol, error) {
	sym, err := d.resolveSymbolAtPosition(ctx, pos)
	if err != nil || sym == nil || sym.Kind != symbol.KindChannel {
		return sym, err
	}
	p, ok := d.pathAt(pos)
	if !ok {
		return sym, nil
	}
	path := p.name.String()
	last := uint32(utf8.RuneCountInString(path[strings.LastIndexByte(path, '.')+1:]))
	if pos.Character < p.rng.End.Character-last {
		return nil, nil
	}
	return sym, nil
}
