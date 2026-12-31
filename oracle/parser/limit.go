// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package parser

import (
	"fmt"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/x/diagnostics"
	xmath "github.com/synnaxlabs/x/math"
	"go.lsp.dev/protocol"
)

const (
	// maxSourceSize is the most bytes of source that a parse accepts.
	maxSourceSize = 1 << 20
	// maxDepth is the most brackets that can be open at one place in a source.
	maxDepth = 100
)

// checkSize returns an error when source is larger than a parse accepts.
func checkSize(source string) *diagnostics.Diagnostics {
	if len(source) <= maxSourceSize {
		return nil
	}
	return &diagnostics.Diagnostics{{
		Severity: protocol.DiagnosticSeverityError,
		Message: fmt.Sprintf(
			"source is %d bytes, more than the limit of %d", len(source), maxSourceSize,
		),
	}}
}

// checkNesting returns an error at the first bracket past maxDepth. The parser recurses
// only at a bracket. A Go stack overflow ends the process, so the parse must not start.
func checkNesting(stream *antlr.CommonTokenStream) *diagnostics.Diagnostics {
	depth := 0
	for _, t := range stream.GetAllTokens() {
		switch t.GetTokenType() {
		case OracleLexerLBRACE, OracleLexerLBRACKET, OracleLexerLT:
			if depth++; depth <= maxDepth {
				continue
			}
			line := xmath.MustNarrow[uint32](t.GetLine() - 1)
			column := xmath.MustNarrow[uint32](t.GetColumn())
			return &diagnostics.Diagnostics{{
				Severity: protocol.DiagnosticSeverityError,
				Range: protocol.Range{
					Start: protocol.Position{Line: line, Character: column},
					End:   protocol.Position{Line: line, Character: column + 1},
				},
				Message: fmt.Sprintf(
					"nesting is deeper than the limit of %d", maxDepth,
				),
			}}
		case OracleLexerRBRACE, OracleLexerRBRACKET, OracleLexerGT:
			depth = max(depth-1, 0)
		}
	}
	return nil
}
