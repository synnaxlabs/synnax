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
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/set"
)

// castSharing finds the casts whose result a v0.62 Core shared with the operand, and
// where the text writes an element of one of the two, which changed both.
type castSharing struct {
	functions map[string]parser.IFunctionDeclarationContext
	// modules holds the names of the modules whose text is not known.
	modules set.Set[string]
	uses    map[antlr.Tree]seriesUses
	// checked holds the inputs that callWrites knows, and written the ones that their
	// function writes.
	checked, written set.Set[seriesParam]
}

func newCastSharing(a Analysis) castSharing {
	s := castSharing{
		functions: make(map[string]parser.IFunctionDeclarationContext),
		modules:   set.New[string](),
		uses:      make(map[antlr.Tree]seriesUses),
		checked:   set.New[seriesParam](),
		written:   set.New[seriesParam](),
	}
	for _, child := range a.Scope.Children() {
		if child.Kind == symbol.KindModuleAlias && child.Target == nil {
			s.modules.Add(child.Name)
		}
	}
	var find func(antlr.Tree)
	find = func(node antlr.Tree) {
		if fn, ok := node.(parser.IFunctionDeclarationContext); ok {
			if fn.IDENTIFIER() != nil {
				s.functions[fn.IDENTIFIER().GetText()] = fn
			}
			return
		}
		for _, child := range node.GetChildren() {
			find(child)
		}
	}
	find(a.AST)
	return s
}

// writes reports whether the text writes an element of the operand or of the result of
// cast while the two were one series.
func (s castSharing) writes(cast expression.Cast) bool {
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
		if _, ok := root.(parser.IFunctionDeclarationContext); ok {
			break
		}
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
		case parser.IArgumentListContext:
			arg, ok := root.(parser.IExpressionContext)
			if ok && seriesName(arg) != "" &&
				s.callWrites(p, slices.Index(p.AllExpression(), arg)) {
				return true
			}
		}
	}
	if !held {
		return false
	}
	uses := s.usesIn(root)
	shared := uses.shared(source)
	// Two series that both live between runs still share at the start of the next run.
	stateful := 0
	for _, name := range uses.stateful {
		if shared.Contains(name) {
			stateful++
		}
	}
	return slices.ContainsFunc(uses.writes, func(w elementWrite) bool {
		return shared.Contains(w.name) && (w.token > from || stateful > 1)
	})
}

// seriesUses holds how a function uses the names of its series.
type seriesUses struct {
	// links holds the two names of each statement that gives one series a second name.
	links    [][2]string
	stateful []string
	// writes holds each write to an element, also by a function that the series goes
	// to.
	writes []elementWrite
}

type elementWrite struct {
	name  string
	token int
}

// shared returns name and each other name that its series has.
func (u seriesUses) shared(name string) set.Set[string] {
	names := set.New(name)
	for grown := true; grown; {
		grown = false
		for _, l := range u.links {
			if names.Contains(l[0]) != names.Contains(l[1]) {
				names.Add(l[0], l[1])
				grown = true
			}
		}
	}
	return names
}

// usesIn returns how the function or text at root uses its series.
func (s castSharing) usesIn(root antlr.Tree) seriesUses {
	if uses, ok := s.uses[root]; ok {
		return uses
	}
	var uses seriesUses
	s.collect(root, &uses)
	s.uses[root] = uses
	return uses
}

func (s castSharing) collect(node antlr.Tree, uses *seriesUses) {
	link := func(id antlr.TerminalNode, value parser.IExpressionContext) {
		if name := seriesName(value); id != nil && name != "" {
			uses.links = append(uses.links, [2]string{id.GetText(), name})
		}
	}
	switch n := node.(type) {
	case parser.ILocalVariableContext:
		link(n.IDENTIFIER(), n.Expression())
	case parser.IStatefulVariableContext:
		link(n.IDENTIFIER(), n.Expression())
		uses.stateful = append(uses.stateful, n.IDENTIFIER().GetText())
	case parser.IAssignmentContext:
		if n.IDENTIFIER() != nil && n.IndexOrSlice() != nil {
			uses.writes = append(uses.writes, elementWrite{
				name: n.IDENTIFIER().GetText(), token: n.GetStart().GetTokenIndex(),
			})
		} else if n.CompoundOp() == nil {
			link(n.IDENTIFIER(), n.Expression())
		}
	case parser.IArgumentListContext:
		for i, arg := range n.AllExpression() {
			if name := seriesName(arg); name != "" && s.callWrites(n, i) {
				uses.writes = append(uses.writes, elementWrite{
					name: name, token: arg.GetStart().GetTokenIndex(),
				})
			}
		}
	}
	for _, child := range node.GetChildren() {
		s.collect(child, uses)
	}
}

// seriesParam is the input at index of the function named fn.
type seriesParam struct {
	fn    string
	index int
}

// callWrites reports whether the function that takes args can write an element of the
// one at index. A function of a module whose text is not known can.
func (s castSharing) callWrites(args parser.IArgumentListContext, index int) bool {
	postfix, ok := args.GetParent().GetParent().(parser.IPostfixExpressionContext)
	if !ok || postfix.PrimaryExpression() == nil {
		return false
	}
	callee := postfix.PrimaryExpression()
	if qualified := callee.QualifiedIdentifier(); qualified != nil {
		return s.modules.Contains(qualified.GetStart().GetText())
	}
	p := seriesParam{fn: callee.GetText(), index: index}
	fn, ok := s.functions[p.fn]
	if !ok || fn.InputList() == nil || index >= len(fn.InputList().AllInput()) {
		return false
	}
	// A function that calls itself adds no write of its own.
	if s.checked.Contains(p) {
		return s.written.Contains(p)
	}
	s.checked.Add(p)
	var uses seriesUses
	s.collect(fn, &uses)
	names := uses.shared(fn.InputList().Input(index).IDENTIFIER().GetText())
	if !slices.ContainsFunc(uses.writes, func(w elementWrite) bool {
		return names.Contains(w.name)
	}) {
		return false
	}
	s.written.Add(p)
	return true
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
