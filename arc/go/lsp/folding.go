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

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/diagnostics"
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
	collectFoldingRanges(
		doc,
		strings.Split(doc.Content, "\n"),
		doc.IR.Symbols,
		&ranges,
	)
	return ranges, nil
}

func collectFoldingRanges(
	doc *document,
	lines []string,
	scope *symbol.Symbol,
	ranges *[]protocol.FoldingRange,
) {
	if scope.AST != nil && isFoldableKind(scope.Kind) && !isBlockBody(scope) {
		start := scope.AST.GetStart()
		stop := scope.AST.GetStop()
		if start != nil && stop != nil {
			startPos := utf16Position(
				lines, doc.toDocPosition(diagnostics.TokenStart(start)),
			)
			endPos := utf16Position(
				lines, doc.toDocPosition(diagnostics.TokenEnd(stop)),
			)
			if endPos.Line > startPos.Line {
				*ranges = append(*ranges, protocol.FoldingRange{
					StartLine:      startPos.Line,
					StartCharacter: new(startPos.Character),
					EndLine:        endPos.Line,
					EndCharacter:   new(endPos.Character),
					Kind:           protocol.FoldingRangeKindRegion,
				})
			}
		}
	}
	// An import's children are the module's members, positioned in the module's text.
	if scope.Kind == symbol.KindModuleAlias {
		return
	}
	for _, child := range scope.Children() {
		collectFoldingRanges(doc, lines, child, ranges)
	}
}

// isBlockBody reports whether scope is the function that holds the text of a block
// document. Its braces are not in the text.
func isBlockBody(scope *symbol.Symbol) bool {
	_, body := scope.AST.(parser.IBlockContext)
	return body && scope.Kind == symbol.KindFunction
}

func isFoldableKind(kind symbol.Kind) bool {
	switch kind {
	case symbol.KindFunction, symbol.KindSequence, symbol.KindStage, symbol.KindLoop:
		return true
	case symbol.KindVariable, symbol.KindStatefulVariable, symbol.KindChannel,
		symbol.KindBlock, symbol.KindInput, symbol.KindOutput, symbol.KindConstant,
		symbol.KindLoopVariable, symbol.KindModule, symbol.KindModuleAlias,
		symbol.KindAmbient, symbol.KindStruct:
		return false
	default:
		panic("unknown symbol kind " + kind.String())
	}
}
