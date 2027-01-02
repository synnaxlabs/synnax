// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
)

// Unused is what the upgrade did to a line that was only a value and that can have an
// effect.
type Unused string

const (
	// UnusedKept is a value that has the same effect as before under a new name.
	UnusedKept Unused = "kept"
	// UnusedSampled is a value of a stage that names a channel. It ran in each cycle,
	// and it now runs when a channel that it reads gets new samples.
	UnusedSampled Unused = "sampled"
)

// UnusedLine is the place of a line that was only a value.
type UnusedLine struct {
	Unused Unused
	// Line counts from 1, and Column counts characters from 0.
	Line, Column int
}

// LoneValues rewrites text of a v0.62 Core, which accepted a line of a function or a
// stage that is only a value, such as `x * 2`. A value with no effect goes in a
// comment. Another value goes to a variable in a function, and to a function that does
// nothing in a stage. It runs after the line pass and the dash pass.
type LoneValues struct {
	// Renames binds each name of the text to one channel.
	Renames *Renames
	// Ambient holds the global symbols beside the channels.
	Ambient []*symbol.Symbol
	// Modules returns a new resolver of the modules that one text imports. May be nil.
	Modules func() symbol.ModuleResolver
}

// NewStoredLoneValues returns LoneValues for the texts that a v0.62 Core stored, whose
// modules source reads. It rewrites the lone values and the casts of each module before
// it reads its members, since the analysis refuses a module with one of them.
func NewStoredLoneValues(
	renames *Renames,
	ambient []*symbol.Symbol,
	source ModuleSource,
) LoneValues {
	l := LoneValues{Renames: renames, Ambient: ambient}
	c := Casts{Renames: renames, Ambient: ambient}
	l.Modules = newStoredModules(
		renames, ambient, source,
		func(ctx context.Context, src Source) (string, error) {
			res, err := l.rewrite(ctx, src)
			if err != nil {
				return "", err
			}
			src.Text = res.Text
			res, err = c.rewrite(ctx, src)
			return res.Text, err
		},
	)
	c.Modules = l.Modules
	return l
}

var _ TextRewriter = LoneValues{}

// RewriteAll implements TextRewriter. The result of a text with a line that Arc still
// rejects has it in Rejected. A text that a v0.62 Core could not parse stays as it is.
func (l LoneValues) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		var err error
		if results[i], err = l.rewrite(ctx, src); err != nil {
			return nil, err
		}
	}
	return results, nil
}

func (l LoneValues) rewrite(ctx context.Context, src Source) (Result, error) {
	r := Rewriter{Ambient: l.Ambient}
	if l.Modules != nil {
		r.Modules = l.Modules()
	}
	a, ok, err := r.Analyze(ctx, src, names{renames: l.Renames})
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{Text: src.Text}, nil
	}
	w := loneValueRewrite{Analysis: a, source: src.Text, runes: []rune(src.Text)}
	for _, value := range parser.LoneValues(a.AST) {
		if err = w.rewrite(ctx, value); err != nil {
			return Result{}, err
		}
	}
	res := Result{Text: w.text(), Parsed: true, Unused: w.unused}
	if diag := parseErrors(src.Form, res.Text); diag != nil {
		res.Rejected = &(*diag)[0]
	}
	return res, nil
}

// parseErrors returns the errors that Arc now gives for the syntax of raw, or nil.
func parseErrors(form Form, raw string) *diagnostics.Diagnostics {
	if form == FormCalculation {
		_, diag := parser.ParseBody(raw)
		if diag == nil {
			return nil
		}
		return parser.UnwrapDiagnostics(diag, raw)
	}
	if form == FormBody {
		_, diag := parser.ParseBlock(raw)
		return diag
	}
	_, diag := parser.Parse(raw)
	return diag
}

// loneValueRewrite holds the changes of LoneValues to one text.
type loneValueRewrite struct {
	Analysis
	source string
	runes  []rune
	edits  []text.Edit
	unused []UnusedLine
	// taken holds the new names of the text.
	taken set.Set[string]
	// sinks holds the name of the new function that takes each type, and types holds
	// the types in the order of their first use.
	sinks map[string]string
	types []string
}

// text returns the source with the changes made.
func (w *loneValueRewrite) text() string {
	var b strings.Builder
	if len(w.types) > 0 && !strings.HasSuffix(w.source, "\n") {
		b.WriteString("\n")
	}
	for _, t := range w.types {
		b.WriteString("\nfunc " + w.sinks[t] + "() {v " + t + "} {}\n")
	}
	if b.Len() > 0 {
		end := len(w.runes)
		w.edits = append(w.edits, text.Edit{Start: end, End: end, Text: b.String()})
	}
	return text.Rewrite(w.source, w.edits)
}

// rewrite adds the change of value, a line that is only a value.
func (w *loneValueRewrite) rewrite(
	ctx context.Context,
	value parser.IExpressionContext,
) error {
	var (
		first    = value.GetStart()
		start    = first.GetStart() - w.Shift
		end      = value.GetStop().GetStop() + 1 - w.Shift
		stage    = parser.InStage(value)
		inner    = w.inner(value)
		harmless bool
		err      error
	)
	// The "*/" of a comment or a string in the value would end the new comment.
	if !strings.Contains(string(w.runes[start:end]), "*/") {
		if harmless, err = w.hasNoEffect(ctx, value, stage); err != nil {
			return err
		}
	}
	if harmless {
		w.wrap(start, end, "/* ", " */")
		return nil
	}
	line := UnusedLine{
		Unused: UnusedKept,
		Line:   first.GetLine(),
		Column: first.GetColumn(),
	}
	if line.Line == 1 {
		line.Column -= w.Shift
	}
	switch {
	case stage:
		valueType, reads, ok := w.stageValue(value)
		if !ok {
			return nil
		}
		if reads {
			line.Unused = UnusedSampled
		}
		w.wrap(start, end, "", " -> "+w.sink(valueType.String())+"()")
	case parser.IsCall(inner):
		w.unwrap(value, inner)
		return nil
	default:
		declared, err := w.channelType(ctx, inner)
		if err != nil {
			return err
		}
		w.wrap(start, end, w.name("unused")+declared+" := ", "")
	}
	w.unused = append(w.unused, line)
	return nil
}

// stageValue returns the type of value, a line of a stage, and whether value names a
// channel or calls a function that reads one. It returns false for a value that a v0.62
// Core could not analyze and for the name of a function. Neither compiled.
func (w *loneValueRewrite) stageValue(
	value parser.IExpressionContext,
) (t types.Type, reads, ok bool) {
	fn, err := w.Scope.Root().GetChildByParserRule(value)
	if err != nil || len(fn.Type.Outputs) == 0 {
		return types.Type{}, false, false
	}
	t = fn.Type.Outputs[0].Type
	ok = t.Kind != types.KindFunction && t.Unwrap().Kind != types.KindInvalid
	return t, len(fn.Channels.Read) > 0, ok
}

func (w *loneValueRewrite) wrap(start, end int, before, after string) {
	w.edits = append(w.edits,
		text.Edit{Start: start, End: start, Text: before},
		text.Edit{Start: end, End: end, Text: after},
	)
}

// inner returns the value in the parentheses around value, or value when it has none.
func (w *loneValueRewrite) inner(
	value parser.IExpressionContext,
) parser.IExpressionContext {
	var node antlr.Tree = value
	for node.GetChildCount() == 1 {
		node = node.GetChild(0)
	}
	primary, ok := node.(parser.IPrimaryExpressionContext)
	if !ok || primary.LPAREN() == nil || primary.Expression() == nil {
		return value
	}
	return w.inner(primary.Expression())
}

// unwrap removes each parenthesis between value and inner.
func (w *loneValueRewrite) unwrap(value, inner parser.IExpressionContext) {
	for node := inner.GetParent(); node != nil && node != value.GetParent(); {
		if primary, ok := node.(parser.IPrimaryExpressionContext); ok {
			for _, paren := range []antlr.TerminalNode{
				primary.LPAREN(),
				primary.RPAREN(),
			} {
				at := paren.GetSymbol().GetStart() - w.Shift
				w.edits = append(w.edits, text.Edit{Start: at, End: at + 1})
			}
		}
		node = node.GetParent()
	}
}

// channelType returns the type to declare for a variable that takes value, after a
// space, when value is only the name of a channel. Without it, the variable is another
// name of the channel, and nothing reads the channel. It returns "" for another value.
func (w *loneValueRewrite) channelType(
	ctx context.Context,
	value parser.IExpressionContext,
) (string, error) {
	n := parser.ExpressionName(value)
	if n.Head == "" || n.Tail != "" {
		return "", nil
	}
	at := symbol.ScopeAt(
		w.Scope,
		value.GetStart().GetLine(),
		value.GetStart().GetColumn(),
	)
	sym, err := lookup(ctx, at, n.Head)
	if err != nil || sym == nil || sym.Type.Kind != types.KindChan {
		return "", err
	}
	return " " + sym.Type.UnwrapChan().String(), nil
}

// sink returns the name of the new function that takes a value of the type t.
func (w *loneValueRewrite) sink(t string) string {
	if name, ok := w.sinks[t]; ok {
		return name
	}
	if w.sinks == nil {
		w.sinks = make(map[string]string)
	}
	w.sinks[t] = w.name("unused_value")
	w.types = append(w.types, t)
	return w.sinks[t]
}

// name returns a name that starts with base, and that nothing in the text holds.
func (w *loneValueRewrite) name(base string) string {
	if w.taken == nil {
		w.taken = make(set.Set[string])
	}
	name := base
	for i := 2; strings.Contains(w.source, name) || w.taken.Contains(name); i++ {
		name = base + "_" + strconv.Itoa(i)
	}
	w.taken.Add(name)
	return name
}

// hasNoEffect reports whether the text under scope does the same without node, a part
// of a value. It allows only what is known to be safe: literals, variables that hold
// one number, bool, or string, and operators that give no error with them. An operator
// on two series of different lengths gives one. In a stage, a read of a channel is safe
// too, since it starts nothing there.
func (w *loneValueRewrite) hasNoEffect(
	ctx context.Context,
	node antlr.Tree,
	stage bool,
) (bool, error) {
	if _, ok := node.(parser.INumericLiteralContext); ok {
		return true, nil
	}
	if m, ok := node.(parser.IMultiplicativeExpressionContext); ok &&
		len(m.AllSLASH())+len(m.AllPERCENT()) > 0 && !w.dividesFloats(m) {
		return false, nil
	}
	leaf, ok := node.(antlr.TerminalNode)
	if !ok {
		for _, child := range node.GetChildren() {
			if ok, err := w.hasNoEffect(ctx, child, stage); !ok || err != nil {
				return false, err
			}
		}
		return true, nil
	}
	token := leaf.GetSymbol()
	switch token.GetTokenType() {
	case parser.ArcLexerTRUE, parser.ArcLexerFALSE,
		parser.ArcLexerPLUS, parser.ArcLexerMINUS, parser.ArcLexerSTAR,
		parser.ArcLexerSLASH, parser.ArcLexerPERCENT,
		parser.ArcLexerEQ, parser.ArcLexerNEQ, parser.ArcLexerLT, parser.ArcLexerGT,
		parser.ArcLexerLEQ, parser.ArcLexerGEQ,
		parser.ArcLexerAND, parser.ArcLexerOR, parser.ArcLexerNOT,
		parser.ArcLexerLPAREN, parser.ArcLexerRPAREN:
		return true, nil
	case parser.ArcLexerSTR_LITERAL:
		// A format string can read a channel.
		return !strings.Contains(token.GetText(), "{"), nil
	case parser.ArcLexerIDENTIFIER:
	default:
		return false, nil
	}
	at := symbol.ScopeAt(w.Scope, token.GetLine(), token.GetColumn())
	sym, err := lookup(ctx, at, token.GetText())
	if err != nil || sym == nil {
		return false, err
	}
	if stage && sym.Kind == symbol.KindChannel {
		return true, nil
	}
	if !slices.Contains([]symbol.Kind{
		symbol.KindVariable, symbol.KindStatefulVariable, symbol.KindInput,
		symbol.KindOutput, symbol.KindConstant, symbol.KindLoopVariable,
	}, sym.Kind) {
		return false, nil
	}
	t := sym.Type
	if stage {
		t = t.UnwrapChan()
	}
	if t.Kind == types.KindChan || t.Kind == types.KindSeries {
		return false, nil
	}
	return t.IsNumeric() || t.IsBool() || t.Kind == types.KindString, nil
}

// dividesFloats reports whether the operands of node are floats. A division or a
// remainder by zero then gives a value, where an integer one is an error.
func (w *loneValueRewrite) dividesFloats(
	node parser.IMultiplicativeExpressionContext,
) bool {
	// The analysis gives a type to each operand, but not to node.
	return slices.ContainsFunc(
		node.AllUnaryExpression(),
		func(operand parser.IUnaryExpressionContext) bool {
			t := w.ctx.TypeMap[operand].Unwrap()
			return t.IsFloat() || t.Kind == types.KindVariable && t.Constraint != nil &&
				t.Constraint.Kind == types.KindFloatConstant
		},
	)
}
