// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/flow"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl/op"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
)

// StoredCalls is the result of ReplaceStoredCalls.
type StoredCalls struct {
	// Raw is the new text.
	Raw string
	// Compares is true when a comparison became a call of a declared function.
	Compares bool
	// Kept holds the name of each function that Raw still calls because the call has
	// no equal text, once each. A program with one does not compile.
	Kept []string
}

// ReplaceStoredCalls returns the text of t, which a release before v0.63 stored,
// with no call of a function that only the compiler can call now. A read or a write of
// a channel becomes the name of the channel. A comparison becomes a call of a function
// that the text declares at its end, which compares each sample as the call did. module
// says that t is a module. root must hold stl.NewStoredSymbols. ReplaceStoredCalls
// keeps a call that has no equal text: one whose inputs have no type, since the program
// does not compile, a read that another node feeds, and a write that feeds another
// node.
func ReplaceStoredCalls(
	ctx context.Context,
	t Text,
	root *symbol.Symbol,
	module bool,
	cfg parser.Config,
) StoredCalls {
	aCtx := acontext.NewRoot(ctx, t.AST, root).WithConfig(cfg).WithModule(module)
	analyzer.AnalyzeProgram(aCtx)
	c := callReplacer{
		ctx:   aCtx,
		src:   []rune(t.Raw),
		used:  make(set.Set[string]),
		names: make(map[string]string),
	}
	for _, ref := range References(t.Raw, cfg) {
		c.used.Add(ref.Name.Head)
	}
	antlr.ParseTreeWalkerDefault.Walk(&c, t.AST)
	src := Rewrite(t.Raw, c.edits)
	if len(c.functions) == 0 {
		return StoredCalls{Raw: src, Kept: c.kept}
	}
	return StoredCalls{
		Raw: strings.TrimRight(src, "\n") + "\n\n" +
			strings.Join(c.functions, "\n\n") + "\n",
		Compares: true,
		Kept:     c.kept,
	}
}

// callReplacer collects the edits of ReplaceStoredCalls.
type callReplacer struct {
	parser.BaseArcParserListener
	ctx   acontext.Context[parser.IProgramContext]
	src   []rune
	edits []Edit
	// used holds the names that src reads.
	used set.Set[string]
	// names maps each comparison and type to the function that functions declares.
	names     map[string]string
	functions []string
	// kept holds the names of the calls with no equal text.
	kept []string
}

// EnterFunction adds the edits for the call fn of a flow.
func (c *callReplacer) EnterFunction(fn *parser.FunctionContext) {
	var (
		start      = fn.GetStart()
		scope      = symbol.ScopeAt(c.ctx.Scope, start.GetLine(), start.GetColumn())
		head, tail = parser.FunctionNameParts(fn)
	)
	sym, err := scope.ResolveCallee(c.ctx, head, tail, symbol.WithoutUsageTracking)
	if err != nil || sym.Instead == "" {
		return
	}
	if op.IsComparison(sym.Name) {
		if c.undefined(fn) {
			return
		}
		typ := flow.CallInputType(c.ctx, fn, sym, ir.LHSInputParam)
		if typ.IsNumeric() && typ.Kind != types.KindVariable {
			c.replace(start, start, c.declare(sym.Name, typ))
		}
		return
	}
	before, after := neighbors(fn)
	if sym.Name == "on" && before || sym.Name == "write" && after {
		if !slices.Contains(c.kept, sym.Name) {
			c.kept = append(c.kept, sym.Name)
		}
		return
	}
	for _, arg := range symbol.FunctionArguments(fn) {
		if arg.Name == "channel" || arg.Name == "" {
			first, last := arg.Expr.GetStart(), arg.Expr.GetStop()
			c.replace(
				start,
				fn.GetStop(),
				string(c.src[first.GetStart():last.GetStop()+1]),
			)
			return
		}
	}
}

// undefined reports whether the flow of fn reads a name that nothing declares. The type
// of fn is then only a guess from its arguments.
func (c *callReplacer) undefined(fn *parser.FunctionContext) bool {
	var stmt antlr.ParserRuleContext = fn
	for {
		if _, ok := stmt.(parser.IFlowStatementContext); ok {
			break
		}
		parent, ok := stmt.GetParent().(antlr.ParserRuleContext)
		if !ok {
			return false
		}
		stmt = parent
	}
	first, last := stmt.GetStart().GetLine()-1, stmt.GetStop().GetLine()-1
	return slices.ContainsFunc(
		c.ctx.Diagnostics.Errors(),
		func(d diagnostics.Diagnostic) bool {
			line := int(d.Range.Start.Line)
			return d.Code == codes.SymbolUndefined.Code && first <= line && line <= last
		},
	)
}

func (c *callReplacer) replace(first, last antlr.Token, text string) {
	c.edits = append(
		c.edits, Edit{Start: first.GetStart(), End: last.GetStop() + 1, Text: text},
	)
}

// declare returns the name of the function that compares values of type typ as the
// comparison name does, and declares it once.
func (c *callReplacer) declare(name string, typ types.Type) string {
	call := name + " " + typ.String()
	if as, ok := c.names[call]; ok {
		return as
	}
	base := op.DeclarationName(name, typ)
	as := base
	for i := 1; c.taken(as); i++ {
		as = fmt.Sprintf("%s_%d", base, i)
	}
	c.used.Add(as)
	c.names[call] = as
	c.functions = append(c.functions, op.Declaration(name, as, typ))
	return as
}

// taken reports whether the text or its root already gives name to something.
func (c *callReplacer) taken(name string) bool {
	if c.used.Contains(name) {
		return true
	}
	_, err := c.ctx.Scope.Resolve(c.ctx, name, symbol.WithoutUsageTracking)
	return err == nil
}

// neighbors reports whether the flow of the node fn has a node before it and one after
// it. A table that fn leads to or comes from counts, as does what a table entry adds.
func neighbors(fn parser.IFunctionContext) (before, after bool) {
	var node antlr.Tree = fn.GetParent()
	for {
		parent := node.GetParent()
		switch parent.(type) {
		case parser.IFlowStatementContext, parser.IRoutingEntryContext,
			parser.IRoutingTableContext:
		default:
			return before, after
		}
		if _, table := parent.(parser.IRoutingTableContext); !table {
			passed := false
			for _, child := range parent.GetChildren() {
				if child == node {
					passed = true
					continue
				}
				switch child.(type) {
				case parser.IFlowNodeContext, parser.IRoutingTableContext:
					before = before || !passed
					after = after || passed
				}
			}
		}
		node = parent
	}
}
