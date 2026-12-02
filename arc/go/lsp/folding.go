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
	xmath "github.com/synnaxlabs/x/math"
	"go.lsp.dev/protocol"
)

func (s *Server) FoldingRanges(
	_ context.Context,
	params *protocol.FoldingRangeParams,
) ([]protocol.FoldingRange, error) {
	doc, ok := s.getDocument(params.TextDocument.URI)
	if !ok || doc.IR.Symbols == nil {
		return []protocol.FoldingRange{}, nil
	}
	var ranges []protocol.FoldingRange
	collectFoldingRanges(doc.IR.Symbols, &ranges)
	return ranges, nil
}

func collectFoldingRanges(scope *symbol.Symbol, ranges *[]protocol.FoldingRange) {
	if scope.AST != nil && isFoldableKind(scope.Kind) {
		start := scope.AST.GetStart()
		stop := scope.AST.GetStop()
		if start != nil && stop != nil {
			startLine := start.GetLine() - 1
			endLine := stop.GetLine() - 1
			if endLine > startLine {
				*ranges = append(*ranges, protocol.FoldingRange{
					StartLine:      xmath.MustNarrow[uint32](startLine),
					StartCharacter: new(xmath.MustNarrow[uint32](start.GetColumn())),
					EndLine:        xmath.MustNarrow[uint32](endLine),
					EndCharacter: new(
						xmath.MustNarrow[uint32](
							stop.GetColumn() + len(stop.GetText()),
						),
					),
					Kind: protocol.FoldingRangeKindRegion,
				})
			}
		}
	}
	// An import's children are the module's members, positioned in the module's text.
	if scope.Kind == symbol.KindModuleAlias {
		return
	}
	for _, child := range scope.Children() {
		collectFoldingRanges(child, ranges)
	}
}

func isFoldableKind(kind symbol.Kind) bool {
	switch kind {
	case symbol.KindFunction, symbol.KindSequence, symbol.KindStage, symbol.KindLoop:
		return true
	case symbol.KindVariable, symbol.KindStatefulVariable, symbol.KindChannel,
		symbol.KindBlock, symbol.KindInput, symbol.KindOutput, symbol.KindConstant,
		symbol.KindLoopVariable, symbol.KindModule, symbol.KindModuleAlias,
		symbol.KindAmbient:
		return false
	}
	panic("unknown symbol kind " + kind.String())
}
