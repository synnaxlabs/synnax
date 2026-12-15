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

	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/diagnostics"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

func (s *Server) Definition(
	ctx context.Context,
	params *protocol.DefinitionParams,
) (protocol.DefinitionResult, error) {
	doc, ok := s.getDocument(params.TextDocument.URI)
	if !ok || doc.IR.Symbols == nil {
		return nil, nil
	}

	if decl, field := doc.valueField(ctx, params.Position); decl != nil {
		return s.fieldDefinition(ctx, doc, params.TextDocument.URI, decl, field)
	}

	if module := doc.importedModuleAt(params.Position); module != nil &&
		s.cfg.ModuleURI != nil {
		moduleURI, err := s.cfg.ModuleURI(ctx, module.Name)
		if err != nil {
			return nil, err
		}
		return protocol.LocationSlice{{URI: moduleURI}}, nil
	}

	if sym := doc.moduleSymbolAt(ctx, params.Position); sym != nil {
		if decl, field := fieldOf(sym); decl != nil {
			return s.fieldDefinition(ctx, doc, params.TextDocument.URI, decl, field)
		}
		if s.cfg.ModuleURI == nil {
			return nil, nil
		}
		moduleURI, err := s.cfg.ModuleURI(ctx, sym.Root().Name)
		if err != nil {
			return nil, err
		}
		location := s.symbolToLocation(moduleURI, sym)
		if location == nil {
			return nil, nil
		}
		return protocol.LocationSlice{*location}, nil
	}

	sym := doc.symbolAt(ctx, params.Position)
	if sym == nil {
		return nil, nil
	}
	if decl, field := fieldOf(sym); decl != nil {
		return s.fieldDefinition(ctx, doc, params.TextDocument.URI, decl, field)
	}
	location := s.symbolToLocation(params.TextDocument.URI, sym)
	if location == nil {
		return nil, nil
	}
	locations := doc.toDocLocations([]protocol.Location{*location})
	return protocol.LocationSlice(locations), nil
}

// fieldDefinition returns where the struct decl declares the field name.
func (s *Server) fieldDefinition(
	ctx context.Context,
	doc *document,
	docURI uri.URI,
	decl *symbol.Symbol,
	name string,
) (protocol.DefinitionResult, error) {
	node := structFieldNode(decl, name)
	if node == nil {
		return nil, nil
	}
	location := protocol.Location{
		URI: docURI, Range: tokenRange(node.IDENTIFIER().GetSymbol()),
	}
	root := decl.Root()
	if root == doc.IR.Symbols {
		return protocol.LocationSlice(
			doc.toDocLocations([]protocol.Location{location}),
		), nil
	}
	if !root.UserDefined || s.cfg.ModuleURI == nil {
		return nil, nil
	}
	var err error
	if location.URI, err = s.cfg.ModuleURI(ctx, root.Name); err != nil {
		return nil, err
	}
	return protocol.LocationSlice{location}, nil
}

// importedModuleAt returns the module from Arc text that the import at pos imports, or
// nil.
func (d *document) importedModuleAt(pos protocol.Position) *symbol.Symbol {
	for _, alias := range d.IR.Symbols.Children() {
		if alias.Kind != symbol.KindModuleAlias || alias.Target == nil ||
			!alias.Target.UserDefined {
			continue
		}
		item := protocol.Range{
			Start: diagnostics.TokenStart(alias.AST.GetStart()),
			End:   diagnostics.TokenEnd(alias.AST.GetStop()),
		}
		if holds(item, pos) {
			return alias.Target
		}
	}
	return nil
}

// moduleSymbolAt returns the symbol that the dotted name at pos names in the text of
// an imported module, or nil.
func (d *document) moduleSymbolAt(
	ctx context.Context,
	pos protocol.Position,
) *symbol.Symbol {
	p, ok := d.pathAt(pos)
	if !ok {
		return nil
	}
	scope, name := d.findScopeAtPosition(pos), p.prefixAt(pos)
	sym := copyMember(ctx, scope, name)
	if sym == nil {
		name.Callee = d.calleeAt(pos)
		var err error
		sym, err = scope.ResolveName(ctx, name, symbol.WithoutUsageTracking)
		if err != nil {
			return nil
		}
	}
	if root := sym.Root(); root == d.IR.Symbols || !root.UserDefined {
		return nil
	}
	return sym
}
