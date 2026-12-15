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
		node := structFieldNode(decl, field)
		// The declaration of a struct of a module is in the text of the module.
		if node == nil || decl.Root() != doc.IR.Symbols {
			return nil, nil
		}
		return protocol.LocationSlice(doc.toDocLocations([]protocol.Location{{
			URI:   params.TextDocument.URI,
			Range: tokenRange(node.IDENTIFIER().GetSymbol()),
		}})), nil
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
	location := s.symbolToLocation(params.TextDocument.URI, sym)
	if location == nil {
		return nil, nil
	}
	locations := doc.toDocLocations([]protocol.Location{*location})
	return protocol.LocationSlice(locations), nil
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
