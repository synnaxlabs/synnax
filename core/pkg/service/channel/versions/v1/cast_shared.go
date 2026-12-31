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
	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/set"
)

// writesShared reports whether the text writes an element that the result of cast
// shared with its operand in a v0.62 Core. Such a write changed both series.
func writesShared(cast expression.Cast) bool {
	source := seriesName(cast.AST.Expression())
	if source == "" {
		return false
	}
	var (
		root antlr.Tree = cast.AST
		// from is the first token from which a write can run after the cast.
		from = cast.AST.GetStart().GetTokenIndex()
		held bool
	)
	for ; root.GetParent() != nil; root = root.GetParent() {
		switch p := root.GetParent().(type) {
		case parser.ILocalVariableContext:
			held = seriesName(p.Expression()) != ""
		case parser.IStatefulVariableContext:
			held = seriesName(p.Expression()) != ""
		case parser.IAssignmentContext:
			held = seriesName(p.Expression()) != ""
		case parser.IForClauseContext:
			held = seriesName(p.Expression()) != ""
		case parser.IForStatementContext:
			from = p.GetStart().GetTokenIndex()
		}
		if _, ok := root.(parser.IFunctionDeclarationContext); ok {
			break
		}
	}
	if !held {
		return false
	}
	var s seriesNames
	s.collect(root)
	shared := set.New(source)
	for grown := true; grown; {
		grown = false
		for _, l := range s.links {
			if shared.Contains(l[0]) != shared.Contains(l[1]) {
				shared.Add(l[0], l[1])
				grown = true
			}
		}
	}
	// Two series that both live between runs still share at the start of the next run.
	stateful := 0
	for _, name := range s.stateful {
		if shared.Contains(name) {
			stateful++
		}
	}
	for _, w := range s.writes {
		if shared.Contains(w.name) && (w.token > from || stateful > 1) {
			return true
		}
	}
	return false
}

// seriesNames holds how a function uses the names of its series.
type seriesNames struct {
	// links holds the two names of each statement that gives one series a second name.
	links    [][2]string
	stateful []string
	// writes holds each write to an element.
	writes []elementWrite
}

type elementWrite struct {
	name  string
	token int
}

func (s *seriesNames) collect(node antlr.Tree) {
	link := func(id antlr.TerminalNode, value parser.IExpressionContext) {
		if name := seriesName(value); id != nil && name != "" {
			s.links = append(s.links, [2]string{id.GetText(), name})
		}
	}
	switch n := node.(type) {
	case parser.ILocalVariableContext:
		link(n.IDENTIFIER(), n.Expression())
	case parser.IStatefulVariableContext:
		link(n.IDENTIFIER(), n.Expression())
		s.stateful = append(s.stateful, n.IDENTIFIER().GetText())
	case parser.IAssignmentContext:
		if n.IDENTIFIER() != nil && n.IndexOrSlice() != nil {
			s.writes = append(s.writes, elementWrite{
				name: n.IDENTIFIER().GetText(), token: n.GetStart().GetTokenIndex(),
			})
		} else if n.CompoundOp() == nil {
			link(n.IDENTIFIER(), n.Expression())
		}
	}
	for _, child := range node.GetChildren() {
		s.collect(child)
	}
}

// seriesName returns the name that expr is, without its parentheses and casts, or an
// empty string for another expression.
func seriesName(expr parser.IExpressionContext) string {
	for expr != nil {
		primary := parser.GetPrimaryExpression(expr)
		switch {
		case primary == nil:
			return ""
		case primary.IDENTIFIER() != nil:
			return primary.IDENTIFIER().GetText()
		case primary.TypeCast() != nil:
			expr = primary.TypeCast().Expression()
		default:
			expr = primary.Expression()
		}
	}
	return ""
}
