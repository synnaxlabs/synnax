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
