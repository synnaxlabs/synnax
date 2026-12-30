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
	"context"
	"strconv"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
)

// ChannelKeys rewrites the text of an automation that a v0.62 Core stored, which could
// give a chan parameter a channel by its key. It writes the path of the channel in
// place
// of the key.
type ChannelKeys struct {
	// Paths holds the path of each channel.
	Paths map[Key]string
	// Ambient holds the global symbols beside the channels.
	Ambient []*symbol.Symbol
}

var _ TextRewriter = ChannelKeys{}

// RewriteAll implements TextRewriter.
func (c ChannelKeys) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		var err error
		if results[i], err = c.Rewrite(ctx, src); err != nil {
			return nil, err
		}
	}
	return results, nil
}

// Rewrite writes the path of the channel in place of each key that a call in a flow
// gives a chan parameter. It also does so in a function, but only for a parameter that
// the called function never uses: a v0.62 Core did not start a program that used one,
// so
// the new text would write to channels that the program never wrote. A key with no
// channel stays, and so does every key of a text that is not an automation or does not
// parse.
func (c ChannelKeys) Rewrite(ctx context.Context, src Source) (Result, error) {
	res := Result{Text: src.Text}
	if src.Form != FormProgram {
		return res, nil
	}
	a, parsed, err := Rewriter{Ambient: c.Ambient}.Analyze(ctx, src, &Renames{})
	if err != nil || !parsed {
		return res, err
	}
	res.Parsed = true
	var edits []text.Edit
	keyArguments(ctx, a, func(expr parser.IExpressionContext) {
		key, err := strconv.ParseUint(expr.GetText(), 10, 32)
		if err != nil {
			return
		}
		path, ok := c.Paths[Key(key)]
		if !ok {
			return
		}
		start := expr.GetStart()
		at := symbol.ScopeAt(a.Scope, start.GetLine(), start.GetColumn())
		edits = append(edits, text.Edit{
			Start: start.GetStart(),
			End:   expr.GetStop().GetStop() + 1,
			Text:  parser.ChannelText(path, at.Captures),
		})
	})
	res.Text = text.Rewrite(src.Text, edits)
	return res, nil
}

// keyArguments calls found with each argument of a that a chan parameter takes and that
// Rewrite can write as a path.
func keyArguments(
	ctx context.Context,
	a Analysis,
	found func(parser.IExpressionContext),
) {
	visit := func(name parser.Name, args []symbol.Argument, inFlow bool) {
		fn, err := a.Scope.ResolveCallee(ctx, name.Head, name.Tail)
		// A name that is no function takes no channel.
		if err != nil || fn.Kind != symbol.KindFunction {
			return
		}
		positional := fn.Type.Inputs.Positional(fn.Trigger.Target)
		for _, arg := range args {
			param, ok := fn.Type.Inputs.Get(arg.Name)
			if arg.Name == "" {
				if ok = arg.Index < len(positional); ok {
					param = positional[arg.Index]
				}
			}
			if ok && param.Type.Kind == types.KindChan &&
				(inFlow || !usesParameter(fn, param.Name)) {
				found(arg.Expr)
			}
		}
	}
	var walk func(antlr.Tree)
	walk = func(t antlr.Tree) {
		switch node := t.(type) {
		case parser.IFunctionContext:
			head, tail := parser.FunctionNameParts(node)
			visit(
				parser.Name{Head: head, Tail: tail},
				symbol.FunctionArguments(node),
				true,
			)
		case parser.IPostfixExpressionContext:
			calls := node.AllFunctionCallSuffix()
			if len(calls) == 1 && node.PrimaryExpression() != nil {
				visit(
					parser.PrimaryName(node.PrimaryExpression()),
					symbol.CallArguments(calls[0]),
					false,
				)
			}
		}
		for _, child := range t.GetChildren() {
			walk(child)
		}
	}
	walk(a.AST)
}

// usesParameter reports whether the body of fn can name its parameter name. It is true
// for a function with no body in the text, such as a built-in one.
func usesParameter(fn *symbol.Symbol, name string) bool {
	decl, ok := fn.AST.(parser.IFunctionDeclarationContext)
	if !ok || decl.Block() == nil {
		return true
	}
	start, stop := decl.Block().GetStart(), decl.Block().GetStop()
	used := false
	body := start.GetInputStream().GetText(start.GetStart(), stop.GetStop())
	identifiers(body, parser.Config{}, func(id identifier) {
		used = used || id.name == name
	})
	return used
}
