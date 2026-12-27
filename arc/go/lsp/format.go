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

	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/parser"
	"go.lsp.dev/protocol"
)

func (s *Server) Formatting(
	_ context.Context,
	params *protocol.DocumentFormattingParams,
) ([]protocol.TextEdit, error) {
	doc, ok := s.getDocument(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}
	formatted := formatter.Format(
		doc.Content,
		parser.Config{},
	)
	if formatted == doc.Content {
		return nil, nil
	}
	lines := formatter.SplitLines(doc.Content)
	endLine := len(lines) - 1
	endChar := 0
	if endLine >= 0 && len(lines) > 0 {
		endChar = len(lines[endLine])
	}
	return []protocol.TextEdit{
		{
			Range: protocol.Range{
				Start: protocol.Position{Line: 0, Character: 0},
				End: protocol.Position{
					Line:      uint32(endLine),
					Character: uint32(endChar),
				},
			},
			NewText: formatted,
		},
	}, nil
}

func (s *Server) RangeFormatting(
	_ context.Context,
	params *protocol.DocumentRangeFormattingParams,
) ([]protocol.TextEdit, error) {
	doc, ok := s.getDocument(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}
	startLine := int(params.Range.Start.Line)
	endLine := int(params.Range.End.Line)
	// The range end is exclusive, so a range that ends at the start of a line does
	// not select that line.
	if params.Range.End.Character == 0 && endLine > startLine {
		endLine--
	}
	formatted := formatter.FormatRange(
		doc.Content,
		startLine,
		endLine,
		parser.Config{},
	)
	if formatted == doc.Content {
		return nil, nil
	}
	lines := formatter.SplitLines(doc.Content)
	docEndLine := len(lines) - 1
	docEndChar := 0
	if docEndLine >= 0 && len(lines) > 0 {
		docEndChar = len(lines[docEndLine])
	}
	return []protocol.TextEdit{
		{
			Range: protocol.Range{
				Start: protocol.Position{Line: 0, Character: 0},
				End: protocol.Position{
					Line:      uint32(docEndLine),
					Character: uint32(docEndChar),
				},
			},
			NewText: formatted,
		},
	}, nil
}
