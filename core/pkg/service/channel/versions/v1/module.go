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
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// ModuleReads returns each two-segment name in the text of src that no call follows
// and whose head names a module in the scope that a v0.62 Core gave src: an import of a
// program, or each module of ambient for a graph body. It parses src with cfg as a
// v0.62 Core parsed it, and returns nil when src does not parse. A calculation reads no
// module, since a v0.62 Core imported none for it.
func ModuleReads(
	src Source,
	cfg parser.Config,
	ambient []*symbol.Symbol,
) ([]parser.Name, error) {
	modules := make(set.Set[string])
	var tree antlr.Tree
	switch src.Form {
	case FormCalculation:
		return nil, nil
	case FormBody:
		block, diag := parser.ParseBlock(src.Text, cfg)
		if diag != nil {
			return nil, nil
		}
		tree = block
		for _, s := range ambient {
			if s.Kind == symbol.KindModule && !s.Internal {
				modules.Add(s.Name)
			}
		}
	case FormProgram:
		t, diag := text.Parse(text.Text{Raw: src.Text}, cfg)
		if diag != nil {
			return nil, nil
		}
		tree = t.AST
		for _, imp := range parser.Imports(t.AST) {
			modules.Add(imp.Alias)
		}
	default:
		return nil, errors.Newf("unknown text form %d", src.Form)
	}
	reads := &memberReads{modules: modules}
	antlr.ParseTreeWalkerDefault.Walk(reads, tree)
	return reads.names, nil
}

type memberReads struct {
	parser.BaseArcParserListener
	modules set.Set[string]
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
