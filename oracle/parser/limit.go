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
	// maxRules is the deepest that grammar rules can nest in a parse. A bracket nests
	// at most three rules, so valid source within maxDepth does not reach it.
	maxRules = 4 * maxDepth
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

// closers maps each opening bracket to the token that closes it.
var closers = map[int]int{
	OracleLexerLBRACE:   OracleLexerRBRACE,
	OracleLexerLBRACKET: OracleLexerRBRACKET,
	OracleLexerLT:       OracleLexerGT,
}

// checkNesting returns the first bracket past maxDepth, or nil. A closer that does not
// match the newest open bracket closes nothing. Prediction reads the whole of a nest
// before the parse enters it, so a deep nest is slow long before it reaches maxRules.
func checkNesting(stream *antlr.CommonTokenStream) *depthExceeded {
	var open []int
	for _, t := range stream.GetAllTokens() {
		typ := t.GetTokenType()
		if closer, ok := closers[typ]; ok {
			if len(open) == maxDepth {
				return &depthExceeded{token: t}
			}
			open = append(open, closer)
		} else if len(open) > 0 && open[len(open)-1] == typ {
			open = open[:len(open)-1]
		}
	}
	return nil
}

// depthExceeded is the panic value of depthLimit. parseWithinLimit recovers it.
type depthExceeded struct{ token antlr.Token }

func (d depthExceeded) diagnostic() diagnostics.Diagnostic {
	line := xmath.MustNarrow[uint32](d.token.GetLine() - 1)
	column := xmath.MustNarrow[uint32](d.token.GetColumn())
	return diagnostics.Diagnostic{
		Severity: protocol.DiagnosticSeverityError,
		Range: protocol.Range{
			Start: protocol.Position{Line: line, Character: column},
			End:   protocol.Position{Line: line, Character: column + 1},
		},
		Message: fmt.Sprintf("nesting is deeper than the limit of %d", maxDepth),
	}
}

// depthLimit stops a parse whose rules nest deeper than maxRules. The parser recurses
// once for each rule, and its error recovery can drop a closer and recurse again, so
// source with few open brackets can nest too. A Go stack overflow ends the process.
type depthLimit struct {
	*antlr.BaseParseTreeListener
	depth int
}

func (l *depthLimit) EnterEveryRule(ctx antlr.ParserRuleContext) {
	if l.depth++; l.depth > maxRules {
		panic(depthExceeded{token: ctx.GetStart()})
	}
}

func (l *depthLimit) ExitEveryRule(antlr.ParserRuleContext) { l.depth-- }

// parseWithinLimit runs parseFn, returning the panic of the depth limit as exceeded.
func parseWithinLimit[T any](
	parser *OracleParser,
	parseFn func(*OracleParser) T,
) (result T, exceeded *depthExceeded) {
	defer func() {
		if r := recover(); r != nil {
			d, ok := r.(depthExceeded)
			if !ok {
				panic(r)
			}
			exceeded = &d
		}
	}()
	parser.AddParseListener(&depthLimit{})
	return parseFn(parser), nil
}
