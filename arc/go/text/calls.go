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
	// Newest holds each channel, as the text names it, whose read another node starts.
	// The read became a call of a declared function that gives only the newest value of
	// the channel, where the read gave each sample of the last batch.
	Newest []string
	// Counts holds each channel, as the text names it, whose write feeds another node.
	// The channel gets the same samples at the same times, and the other node gets a
	// call of a declared function that gives one 1 for each sample, where the write
	// gave one for each batch.
	Counts []string
	// Kept holds the name of each function that Raw still calls because its values have
	// no type, once each. A program with one does not compile, also when its missing
	// channels exist again.
	Kept []string
	// Unsplit holds each channel, as the text names it, whose write Raw still calls
	// because the flow cannot split there: the write feeds a routing table, or stands
	// after another node in an entry of one or after another such write. A program with
	// one does not compile.
	Unsplit []string
}

// ReplaceStoredCalls returns the text of t, which a release before v0.63 stored,
// with no call of a function that only the compiler can call now. A read or a write of
// a channel becomes the name of the channel. A comparison becomes a call of a function
// that the text declares at its end, which compares each sample as the call did. A read
// that another node starts, and a write that feeds another node, have no equal text, so
// each one becomes a call of a declared function that comes closest. module says that t
// is a module. root must hold stl.NewStoredSymbols. ReplaceStoredCalls keeps a call
// whose inputs have no type, such as one that reads a channel that does not exist, and
// a write that feeds a routing table or comes after another node in an entry of one.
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
		ctx:    aCtx,
		src:    []rune(t.Raw),
		used:   make(set.Set[string]),
		names:  make(map[string]string),
		fanned: make(set.Set[antlr.Tree]),
	}
	for _, ref := range References(t.Raw, cfg) {
		c.used.Add(ref.Name.Head)
	}
	for _, declared := range aCtx.Scope.Children() {
		c.used.Add(declared.Name)
	}
	antlr.ParseTreeWalkerDefault.Walk(&c, t.AST)
	c.out.Raw = Rewrite(t.Raw, c.edits)
	if c.importsTime {
		entry := "import time"
		if c.time != "time" {
			entry += " as " + c.time
		}
		c.out.Raw = entry + "\n\n" + c.out.Raw
	}
	if len(c.functions) > 0 {
		c.out.Raw = strings.TrimRight(c.out.Raw, "\n") + "\n\n" +
			strings.Join(c.functions, "\n\n") + "\n"
	}
	return c.out
}

// callReplacer collects the edits of ReplaceStoredCalls.
type callReplacer struct {
	parser.BaseArcParserListener
	ctx   acontext.Context[parser.IProgramContext]
	src   []rune
	edits []Edit
	// used holds the names that src reads.
	used set.Set[string]
	// names maps each call and type to the function that functions declares.
	names     map[string]string
	functions []string
	// fanned holds each flow statement and table entry that got a table or an entry
	// for a write.
	fanned set.Set[antlr.Tree]
	// time is the name of the time module in the new text, or empty when no function
	// uses it. importsTime says that the text must import it.
	time        string
	importsTime bool
	out         StoredCalls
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
		typ := flow.CallInputType(c.ctx, fn, sym, ir.LHSInputParam)
		if c.undefined(fn) || !typ.IsNumeric() || typ.Kind == types.KindVariable {
			addOnce(&c.out.Kept, sym.Name)
			return
		}
		c.replace(start, start, c.declare(sym.Name, typ))
		c.out.Compares = true
		return
	}
	ch, ok := channelArgument(fn)
	if !ok {
		addOnce(&c.out.Kept, sym.Name)
		return
	}
	name := string(c.src[ch.GetStart().GetStart() : ch.GetStop().GetStop()+1])
	before, after := neighbors(fn)
	reads, writes := sym.Name == "on" && before, sym.Name == "write" && after
	if !reads && !writes {
		c.replace(start, fn.GetStop(), name)
		return
	}
	typ := flow.CallInputType(c.ctx, fn, sym, "channel").Unwrap()
	if typ.Kind == types.KindVariable {
		addOnce(&c.out.Kept, sym.Name)
		return
	}
	if writes && !c.fanOut(fn, name, typ) {
		addOnce(&c.out.Unsplit, name)
		return
	}
	if writes {
		addOnce(&c.out.Counts, name)
		return
	}
	addOnce(&c.out.Newest, name)
	c.useTime()
	c.replace(start, fn.GetStop(), c.declare(sym.Name, typ)+"(c="+name+")")
}

// fanOut makes the node before fn, a write to channel, feed both the channel and the
// nodes after fn, which get a declared function first. It reports false, and changes
// nothing, when that needs a table in a table.
func (c *callReplacer) fanOut(
	fn *parser.FunctionContext,
	channel string,
	typ types.Type,
) bool {
	node := fn.GetParent()
	flowed := node.GetParent()
	if c.fanned.Contains(flowed) {
		return false
	}
	at := slices.Index(flowed.GetChildren(), node)
	var last antlr.ParserRuleContext
	for _, child := range flowed.GetChildren()[at+1:] {
		switch child := child.(type) {
		case parser.IRoutingTableContext:
			return false
		case parser.IFlowNodeContext:
			last = child
		}
	}
	if last == nil {
		return false
	}
	var open, end string
	switch flowed := flowed.(type) {
	case parser.IRoutingEntryContext:
		if flowed.FlowNode(0) != node {
			return false
		}
		open = channel + ", " + flowed.RoutingKey().GetText() + ": "
	case parser.IFlowStatementContext:
		// The children are nodes with an operator between two of them.
		if at < 2 {
			return false
		}
		source, ok := flowed.GetChild(at - 2).(parser.IFlowNodeContext)
		if !ok {
			return false
		}
		key, named := c.outputOf(source)
		if !named {
			// A table must follow a function with a named output.
			key = passOutput
			open = c.declare("pass", typ) + "() -> "
		}
		open += "{" + key + ": " + channel + ", " + key + ": "
		end = "}"
	default:
		return false
	}
	c.fanned.Add(flowed)
	c.replace(fn.GetStart(), fn.GetStop(), open+c.declare("write", typ)+"()")
	if end != "" {
		stop := last.GetStop().GetStop() + 1
		c.edits = append(c.edits, Edit{Start: stop, End: stop, Text: end})
	}
	return true
}

// passOutput is the name of the output of the function that only passes its input on.
const passOutput = "value"

// outputOf returns the key of a table for the output of node that a flow with no table
// takes. It reports false when a table cannot follow node.
func (c *callReplacer) outputOf(node parser.IFlowNodeContext) (string, bool) {
	fn := node.Function()
	if fn == nil {
		return "", false
	}
	start := fn.GetStart()
	head, tail := parser.FunctionNameParts(fn)
	sym, err := symbol.ScopeAt(c.ctx.Scope, start.GetLine(), start.GetColumn()).
		ResolveCallee(c.ctx, head, tail, symbol.WithoutUsageTracking)
	if err != nil || len(sym.Type.Outputs) == 0 {
		return "", false
	}
	first := sym.Type.Outputs[0].Name
	return first, len(sym.Type.Outputs) > 1 || first != ir.DefaultOutputParam
}

// useTime sets the name by which the new text reads the time module.
func (c *callReplacer) useTime() {
	if c.time != "" {
		return
	}
	for _, child := range c.ctx.Scope.Children() {
		if child.Kind == symbol.KindModuleAlias &&
			child.Target != nil && child.Target.Name == "time" {
			c.time = child.Name
			return
		}
	}
	c.importsTime = true
	c.time = "time"
	for i := 1; c.used.Contains(c.time); i++ {
		c.time = fmt.Sprintf("time_%d", i)
	}
}

// addOnce adds name to names unless names holds it.
func addOnce(names *[]string, name string) {
	if !slices.Contains(*names, name) {
		*names = append(*names, name)
	}
}

// channelArgument returns the channel that fn, a call of on or write, names.
func channelArgument(fn *parser.FunctionContext) (parser.IExpressionContext, bool) {
	for _, arg := range symbol.FunctionArguments(fn) {
		if arg.Name == "channel" || arg.Name == "" {
			return arg.Expr, true
		}
	}
	return nil, false
}

// undefined reports whether the flow of fn reads a name that nothing declares before
// fn. The type of fn is then only a guess from its arguments.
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
	first := stmt.GetStart().GetLine() - 1
	line, column := fn.GetStart().GetLine()-1, fn.GetStart().GetColumn()
	return slices.ContainsFunc(
		c.ctx.Diagnostics.Errors(),
		func(d diagnostics.Diagnostic) bool {
			at := d.Range.Start
			return d.Code == codes.SymbolUndefined.Code && int(at.Line) >= first &&
				(int(at.Line) < line || int(at.Line) == line && int(at.Character) < column)
		},
	)
}

func (c *callReplacer) replace(first, last antlr.Token, text string) {
	c.edits = append(
		c.edits, Edit{Start: first.GetStart(), End: last.GetStop() + 1, Text: text},
	)
}

// declare returns the name of the function that does for values of type typ what the
// call name did, or what comes closest, and declares it once.
func (c *callReplacer) declare(name string, typ types.Type) string {
	call := name + " " + typ.String()
	if as, ok := c.names[call]; ok {
		return as
	}
	base, source := c.replacement(name, typ)
	as := base
	for i := 1; c.taken(as); i++ {
		as = fmt.Sprintf("%s_%d", base, i)
	}
	c.used.Add(as)
	c.names[call] = as
	c.functions = append(c.functions, source(as))
	return as
}

// replacement returns the name for the function that replaces the call name for values
// of type typ, and its source for the name that it gets.
func (c *callReplacer) replacement(
	name string,
	typ types.Type,
) (string, func(as string) string) {
	suffix := "_" + types.WithUnit(typ, nil).String()
	switch name {
	case "on":
		// A read of a channel with no sample gives zero, and the call gave nothing.
		return "newest" + suffix, func(as string) string {
			return fmt.Sprintf(
				"func %s(c chan %s) (v %s) {\n\tif %s.of(c) > 0 {\n\t\tv = c\n\t}\n}",
				as, typ, typ, c.time,
			)
		}
	case "pass":
		return "pass" + suffix, func(as string) string {
			return fmt.Sprintf(
				"func %s() {v %s} (%s %s) {\n\t%s = v\n}",
				as, typ, passOutput, typ, passOutput,
			)
		}
	case "write":
		return "one" + suffix, func(as string) string {
			return fmt.Sprintf("func %s() {v %s} u8 {\n\treturn 1\n}", as, typ)
		}
	default:
		return op.DeclarationName(name, typ), func(as string) string {
			return op.Declaration(name, as, typ)
		}
	}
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
	node := fn.GetParent()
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
