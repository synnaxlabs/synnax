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
// place of the key.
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

// Rewrite writes the path of the channel in place of each key that a v0.62 Core took
// for a chan parameter. That Core started a program that gave a key by name to a
// function in a flow. By position, or in a function, it started only when the called
// function never used the parameter, and a key for a built-in function was an error.
// Those keys stay, so that the new text cannot write to channels that the program never
// wrote. A key with no channel stays, and so does every key of a text that is not an
// automation or does not parse.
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
	args, started := chanArguments(ctx, a)
	if !started {
		return res, nil
	}
	var edits []text.Edit
	for _, expr := range args {
		key, isKey := channelKeyOf(expr)
		if !isKey {
			continue
		}
		path, ok := c.Paths[key]
		if !ok {
			continue
		}
		start := expr.GetStart()
		at := symbol.ScopeAt(a.Scope, start.GetLine(), start.GetColumn())
		edits = append(edits, text.Edit{
			Start: start.GetStart(),
			End:   expr.GetStop().GetStop() + 1,
			Text:  parser.ChannelText(path, at.Captures),
		})
	}
	res.Text = text.Rewrite(src.Text, edits)
	return res, nil
}

// chanArguments returns each argument of a that a v0.62 Core took for a chan parameter
// as a name or a key. started is false when that Core did not start the program: a flow
// gives a channel by position, or a function gives a key, to a function that uses it. A
// function that gives the name of a channel did start.
func chanArguments(
	ctx context.Context,
	a Analysis,
) (args []parser.IExpressionContext, started bool) {
	started = true
	visit := func(name parser.Name, given []symbol.Argument, inFlow bool) {
		fn, err := a.Scope.ResolveCallee(ctx, name.Head, name.Tail)
		// A name that is no function takes no channel.
		if err != nil || fn.Kind != symbol.KindFunction {
			return
		}
		decl, ok := fn.AST.(parser.IFunctionDeclarationContext)
		if !ok || decl.Block() == nil {
			return
		}
		for _, arg := range given {
			param, ok := chanParam(fn, arg)
			if !ok {
				continue
			}
			_, isKey := channelKeyOf(arg.Expr)
			switch {
			case !usesName(decl.Block(), param.Name), inFlow && arg.Name != "":
				args = append(args, arg.Expr)
			case inFlow || isKey:
				started = false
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
	return args, started
}

// chanParam returns the chan parameter of fn that takes arg.
func chanParam(fn *symbol.Symbol, arg symbol.Argument) (types.Param, bool) {
	param, ok := fn.Type.Inputs.Get(arg.Name)
	if arg.Name == "" {
		positional := fn.Type.Inputs.Positional(fn.Trigger.Target)
		if arg.Index >= len(positional) {
			return types.Param{}, false
		}
		param, ok = positional[arg.Index], true
	}
	return param, ok && param.Type.Kind == types.KindChan
}

// channelKeyOf returns the channel key that expr writes as a whole number.
func channelKeyOf(expr parser.IExpressionContext) (Key, bool) {
	key, err := strconv.ParseUint(expr.GetText(), 10, 32)
	return Key(key), err == nil
}

// usesName reports whether block can use the name name.
func usesName(block parser.IBlockContext, name string) bool {
	start, stop := block.GetStart(), block.GetStop()
	used := false
	body := start.GetInputStream().GetText(start.GetStart(), stop.GetStop())
	identifiers(body, parser.Config{}, func(id identifier) {
		used = used || id.name == name
	})
	return used
}
