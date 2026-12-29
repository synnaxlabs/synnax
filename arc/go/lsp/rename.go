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
	"unicode/utf16"
	"unicode/utf8"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/query"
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
	if p, ok := doc.pathAt(doc.toRunes(params.Position)); ok && p.name.Quoted {
		return &protocol.PrepareRenamePlaceholder{
			Range:       utf16Range(strings.Split(doc.Content, "\n"), p.last),
			Placeholder: lastSegment(p.name),
		}, nil
	}
	if r := doc.getWordRangeAtPosition(params.Position); r != nil {
		return r, nil
	}
	return nil, nil
}

// Rename renames the symbol at the position of params to its new name, and returns the
// edits of the document. A channel renames through OnRename even when no name in the
// document can take the new name. For a channel in a document that a stored query
// marks, it returns no edits, since the host edits the stored text on the rename.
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
	// The edits resolve each name again through the root, so they must come before
	// OnRename. An OnRename that renames the backing resource (e.g., a Synnax channel)
	// makes the old name unresolvable.
	channel := targetSym.AST == nil && targetSym.Kind == symbol.KindChannel
	var edits []protocol.TextEdit
	if channel {
		if edits, err = s.channelRenameEdits(
			ctx,
			doc,
			targetSym,
			params.NewName,
		); err != nil {
			return nil, err
		}
	} else {
		edits = s.renameTextEdits(ctx, doc, targetSym, params.NewName)
	}
	if len(edits) == 0 && !channel {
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
	if channel && (doc.stored() || len(edits) == 0) {
		return &protocol.WorkspaceEdit{}, nil
	}
	return &protocol.WorkspaceEdit{
		Changes: map[uri.URI][]protocol.TextEdit{
			params.TextDocument.URI: edits,
		},
	}, nil
}

// lastSegment returns the segment of n after its last dot.
func lastSegment(n parser.Name) string {
	path := n.String()
	return path[strings.LastIndexByte(path, '.')+1:]
}

// channelRenameEdits returns an edit of each name in doc that names the channel target,
// to newName: of the last segment, or of the whole name when its old or its new text
// has quotes. It follows the rule that the host edits stored text by: a name in a raw
// format string that cannot hold the new text gets no edit. It returns the error of a
// lookup that fails.
func (s *Server) channelRenameEdits(
	ctx context.Context,
	doc *document,
	target *symbol.Symbol,
	newName string,
) ([]protocol.TextEdit, error) {
	// lasts holds the length in runes of the last segment of each name with no quotes,
	// by its end.
	lasts := make(map[int]int)
	edits, _, err := text.EditPaths(
		ctx,
		doc.Content,
		parser.Config{},
		func(line, column int) *symbol.Symbol {
			return findScopeAt(doc.IR.Symbols, doc.isBlock(), protocol.Position{
				Line:      xmath.MustNarrow[uint32](line - 1),
				Character: xmath.MustNarrow[uint32](column),
			})
		},
		true,
		func(ref text.Reference, ch *symbol.Symbol) (string, bool) {
			if ch == nil || ch.ID != target.ID {
				return "", false
			}
			last := lastSegment(ref.Name)
			if !ref.Name.Quoted {
				lasts[ref.End] = utf8.RuneCountInString(last)
			}
			return strings.TrimSuffix(ref.Name.String(), last) + newName, true
		},
	)
	if err != nil {
		return nil, err
	}
	for i, e := range edits {
		if last, ok := lasts[e.End]; ok && !strings.HasPrefix(e.Text, "'") {
			edits[i].Start, edits[i].Text = e.End-last, newName
		}
	}
	return positionEdits(doc.Content, edits), nil
}

// positionEdits returns edits, whose offsets count the runes of content in the order of
// the text, as edits of positions in content, in the UTF-16 units of LSP clients.
func positionEdits(content string, edits []text.Edit) []protocol.TextEdit {
	var (
		out   = make([]protocol.TextEdit, 0, len(edits))
		runes = []rune(content)
		pos   protocol.Position
		off   int
	)
	advance := func(to int) protocol.Position {
		for ; off < to; off++ {
			if runes[off] == '\n' {
				pos.Line++
				pos.Character = 0
			} else {
				pos.Character += uint32(utf16.RuneLen(runes[off]))
			}
		}
		return pos
	}
	for _, e := range edits {
		out = append(out, protocol.TextEdit{
			Range:   protocol.Range{Start: advance(e.Start), End: advance(e.End)},
			NewText: e.Text,
		})
	}
	return out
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
	lines := strings.Split(doc.Content, "\n")
	for i := range edits {
		edits[i].Range = utf16Range(lines, edits[i].Range)
	}
	return edits
}

// utf16Range converts the characters of r from the runes of lines, as ANTLR counts
// them, to the UTF-16 units that LSP clients count.
func utf16Range(lines []string, r protocol.Range) protocol.Range {
	return protocol.Range{
		Start: utf16Position(lines, r.Start),
		End:   utf16Position(lines, r.End),
	}
}

// utf16Position keeps the distance of a position past the end of its line, as an error
// at the end of the text has.
func utf16Position(lines []string, pos protocol.Position) protocol.Position {
	if int(pos.Line) < len(lines) {
		var extra uint32
		for i, r := range []rune(lines[pos.Line]) {
			if i >= int(pos.Character) {
				break
			}
			// Only a rune of two units moves the position.
			extra += uint32(utf16.RuneLen(r) - 1)
		}
		pos.Character += extra
	}
	return pos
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
	// Source-defined symbols match by AST identity. Global symbols have no AST and
	// instead match by kind + name, since every in-scope reference to the same name
	// resolves to the same global symbol.
	matchByAST := targetSym.AST != nil
	name := targetSym.Name
	imports := text.ImportNames(tokens)
	channels := pathChannelIdents(ctx, tokens, imports, doc.IR)
	members := pathMemberIdents(ctx, tokens, imports, doc.IR.Symbols)
	listed := listedMembers(doc.IR.Symbols)
	var edits []protocol.TextEdit
	for i, t := range tokens {
		// A segment of a dotted name that names a channel is part of that name.
		if t.GetTokenType() != parser.ArcLexerIDENTIFIER || channels.Contains(i) {
			continue
		}
		tokenText := t.GetText()
		if tokenText != name {
			continue
		}
		start := diagnostics.TokenStart(t)
		sym, resolved := members[i]
		if !resolved {
			sym, resolved = listed[start]
		}
		var err error
		if !resolved {
			sym, resolved = argumentParam(ctx, tokens, i, doc.IR.Symbols, doc.isBlock())
		}
		if !resolved {
			sym, err = doc.findScopeAtPosition(start).ResolveName(
				ctx,
				parser.Name{Head: tokenText, Callee: text.CalleeAt(tokens, i)},
				symbol.WithoutUsageTracking,
				symbol.AsDeclared,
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
		} else if sym.Kind != targetSym.Kind || sym.AST != nil {
			continue
		}
		edits = append(edits, protocol.TextEdit{
			Range:   protocol.Range{Start: start, End: diagnostics.TokenEnd(t)},
			NewText: newName,
		})
	}
	return edits
}

// renameTarget returns the symbol that a rename at pos, a position of an LSP client,
// renames. A segment of a dotted channel name other than the last names a folder, which
// a channel rename cannot rename, so it returns no symbol there.
func (d *document) renameTarget(
	ctx context.Context,
	pos protocol.Position,
) (*symbol.Symbol, error) {
	sym, err := d.resolveSymbolAtPosition(ctx, pos)
	if err != nil || sym == nil || sym.Kind != symbol.KindChannel {
		return sym, err
	}
	at := d.toRunes(pos)
	p, ok := d.pathAt(at)
	if ok && at.Character < p.last.Start.Character &&
		lastSegment(p.name) != p.name.String() {
		return nil, nil
	}
	return sym, nil
}
