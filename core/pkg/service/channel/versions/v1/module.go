// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// ModuleReads returns each two-segment name in the text of src that no call follows and
// whose head names a module in the scope that a v0.62 Core gave src: an import of a
// program, or each module of ambient for a graph body. It parses src and each format
// string placeholder with cfg as a v0.62 Core parsed them. A text that does not parse
// reads nothing, and a calculation reads no module, since a v0.62 Core imported none
// for it.
func ModuleReads(
	src Source,
	cfg parser.Config,
	ambient []*symbol.Symbol,
) ([]parser.Name, error) {
	reads := &memberReads{modules: make(set.Set[string]), cfg: cfg}
	var tree antlr.Tree
	switch src.Form {
	case FormCalculation:
	case FormBody:
		if block, diag := parser.ParseBlock(src.Text, cfg); diag == nil {
			tree = block
		}
		for _, s := range ambient {
			if s.Kind == symbol.KindModule && !s.Internal {
				reads.modules.Add(s.Name)
			}
		}
	case FormProgram, FormModule:
		if t, diag := text.Parse(text.Text{Raw: src.Text}, cfg); diag == nil {
			tree = t.AST
			for _, imp := range parser.Imports(t.AST) {
				reads.modules.Add(imp.Alias)
			}
		}
	default:
		return nil, errors.Newf("unknown text form %d", src.Form)
	}
	if tree != nil {
		antlr.ParseTreeWalkerDefault.Walk(reads, tree)
	}
	return reads.names, nil
}

type memberReads struct {
	parser.BaseArcParserListener
	modules set.Set[string]
	cfg     parser.Config
	names   []parser.Name
}

func (m *memberReads) EnterQualifiedIdentifier(qid *parser.QualifiedIdentifierContext) {
	switch p := qid.GetParent().(type) {
	case parser.IFunctionContext:
		return
	case parser.IPrimaryExpressionContext:
		if parser.PrimaryName(p).Callee {
			return
		}
	}
	head, tail := parser.QualifiedNameParts(qid)
	if !strings.Contains(tail, ".") && m.modules.Contains(head) {
		m.names = append(m.names, parser.Name{Head: head, Tail: tail})
	}
}

// VisitTerminal walks the expression of each placeholder of a format string, which the
// parse tree holds only as the text of its token.
func (m *memberReads) VisitTerminal(node antlr.TerminalNode) {
	switch node.GetSymbol().GetTokenType() {
	case parser.ArcLexerSTR_LITERAL, parser.ArcLexerSTR_LITERAL_MULTI:
	default:
		return
	}
	body, flags, ok := literal.StripQuotes(node.GetText())
	if !ok || !flags.Format {
		return
	}
	segments, err := literal.FmtStrSplit(body, flags)
	if err != nil {
		return
	}
	for _, seg := range segments {
		if !seg.IsPlaceholder {
			continue
		}
		if expr, diag := parser.ParseExpression(seg.Text, m.cfg); diag == nil {
			antlr.ParseTreeWalkerDefault.Walk(m, expr)
		}
	}
}
