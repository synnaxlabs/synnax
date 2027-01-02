// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package flow

import (
	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
)

// AnalyzeSingleExpression converts an inline expression into a synthetic function
// node, or into a constant when its value is known at compile time.
func AnalyzeSingleExpression(ctx acontext.Context[parser.IExpressionContext]) {
	// Re-analyzing an already-registered expression would duplicate its synth.
	if _, err := ctx.Scope.Root().GetChildByParserRule(ctx.AST); err == nil {
		return
	}
	if literal.IsConstant(ctx.AST) {
		analyzeConstantExpression(ctx)
		return
	}
	analyzeComputedExpression(ctx)
}

// analyzeConstantExpression registers a constant literal as a KindConstant.
func analyzeConstantExpression(ctx acontext.Context[parser.IExpressionContext]) {
	t := types.Function(types.FunctionProperties{})
	exprType := atypes.InferFromExpression(ctx).UnwrapChan()
	t.Outputs = types.Params{{Name: ir.DefaultOutputParam, Type: exprType}}
	t.Inputs = append(t.Inputs, types.Param{Name: "value", Type: exprType})
	scope, err := ctx.Scope.Root().Add(ctx, symbol.Symbol{
		Kind: symbol.KindConstant,
		Type: t,
		AST:  ctx.AST,
	})
	if err != nil {
		panic(err)
	}
	scope.AutoName("constant_")
}

// analyzeComputedExpression registers a complex expression as a synthetic function.
// The function takes no inputs: its body reads channel state through host calls, and
// stratum membership, not an input edge, activates it.
func analyzeComputedExpression(ctx acontext.Context[parser.IExpressionContext]) {
	fnScope, err := ctx.Scope.Root().Add(ctx, symbol.Symbol{
		Kind: symbol.KindFunction,
		Type: types.Function(types.FunctionProperties{}),
		AST:  ctx.AST,
	})
	if err != nil {
		panic(err)
	}
	fnScope = fnScope.AutoName("expression_")
	// Set on the function scope, not the block: the compiler resolves the
	// synth expression under fnScope, so the hook must live there too.
	fnScope.SetLexicalResolver(ctx.Scope)

	blockScope, err := fnScope.Add(ctx, symbol.Symbol{
		Kind: symbol.KindBlock,
		AST:  ctx.AST,
	})
	if err != nil {
		panic(err)
	}
	// Inferring in the body's scope gives the output and the body one type variable.
	body := ctx.WithScope(blockScope)
	fnScope.Type.Outputs = types.Params{{
		Name: ir.DefaultOutputParam,
		Type: atypes.InferFromExpression(body).UnwrapChan(),
	}}
	expression.Analyze(body)
	for _, pe := range parser.CollectNamedPrimaries(ctx.AST, ctx.FmtStrings) {
		n := parser.PrimaryName(pe)
		// The analysis of the body reports a name that does not resolve.
		if sym, err := ctx.Scope.ResolveName(ctx, n); err == nil &&
			rejectChanSeries(ctx, pe, sym, n.String()) {
			return
		}
	}
}

// AnalyzeComputedArgs registers a synthetic function for each instance argument
// that is not a constant literal, a float constant, or a bare name other than a
// channel that an input reads, so lowering can sample it per fire.
func AnalyzeComputedArgs[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	args []symbol.Argument,
	fnType types.Type,
	trigger string,
) {
	positional := fnType.Inputs.Positional(trigger)
	for _, arg := range args {
		if literal.IsConstant(arg.Expr) {
			continue
		}
		if n := parser.ExpressionName(arg.Expr); n.Head != "" {
			if !readsChannel(ctx, n, arg, fnType, positional) {
				continue
			}
		} else if _, ok := ctx.FloatConstant(arg.Expr); ok {
			continue
		}
		AnalyzeSingleExpression(ctx.Child(arg.Expr))
	}
}

// readsChannel reports whether n, the bare name of arg, passes a channel as a value.
func readsChannel[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	n parser.Name,
	arg symbol.Argument,
	fnType types.Type,
	positional types.Params,
) bool {
	var (
		param types.Param
		ok    bool
	)
	if arg.Name != "" {
		param, ok = fnType.Inputs.Get(arg.Name)
	} else if ok = arg.Index < len(positional); ok {
		param = positional[arg.Index]
	}
	if !ok || param.Type.Kind == types.KindChan {
		return false
	}
	sym, err := ctx.Scope.ResolveName(ctx, n)
	return err == nil && sym.Type.Kind == types.KindChan
}

// isExpressionCall reports whether fn is WASM-only or a full call that starts a flow.
func isExpressionCall(fn parser.IFunctionContext, callee *symbol.Symbol) bool {
	if callee.Exec == symbol.ExecWASM {
		return true
	}
	args := symbol.FunctionArguments(fn)
	if callee.Exec != symbol.ExecBoth || callee.Trigger.Target == "" ||
		len(args) != len(callee.Type.Inputs) {
		return false
	}
	stmt, ok := fn.GetParent().GetParent().(parser.IFlowStatementContext)
	if !ok || stmt.GetChild(0) != fn.GetParent() {
		return false
	}
	for _, arg := range args {
		if arg.Name != "" {
			return false
		}
	}
	return true
}

// analyzeExpressionCall registers a call in a flow as a synthetic expression node.
func analyzeExpressionCall(
	ctx acontext.Context[parser.IFunctionContext],
	callee *symbol.Symbol,
	name string,
) {
	enclosing := ctx.Scope
	freshType := types.Freshen(callee.Type, freshenKey(ctx.AST, name))
	t := types.Function(types.FunctionProperties{})
	if out, ok := freshType.Outputs.Get(ir.DefaultOutputParam); ok {
		t.Outputs = append(t.Outputs, out)
	}
	fnScope, err := ctx.Scope.Root().Add(ctx, symbol.Symbol{
		Kind: symbol.KindFunction,
		Type: t,
		AST:  ctx.AST,
	})
	if err != nil {
		panic(err)
	}
	fnScope = fnScope.AutoName("expression_")
	fnScope.SetLexicalResolver(enclosing)
	blockScope, err := fnScope.Add(ctx, symbol.Symbol{
		Kind: symbol.KindBlock,
		AST:  ctx.AST,
	})
	if err != nil {
		panic(err)
	}
	blockCtx := ctx.WithScope(blockScope)
	freshType, args := inputArguments(blockCtx, ctx.AST, "func", name, freshType, "")
	expression.AnalyzeCallSite(blockCtx, callee, name, freshType, args, args, ctx.AST)
}

// LiftVarReads lifts reassigned-variable reads in a synth expression into input
// params fed from the variable's node. Run after Reassigned flags are final.
func LiftVarReads[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	fn *symbol.Symbol,
	expr parser.IExpressionContext,
) {
	lift := func(name string, sym *symbol.Symbol) {
		if _, ok := fn.Type.Inputs.Get(name); ok {
			return
		}
		exprRead := sym.IsReactive() && sym.SourceID == nil
		if !sym.Reassigned && !exprRead && !sym.IsComputed() && !sym.IsSequenceInput() {
			return
		}
		// A channel-coupled var lifts as its value type. A channel parameter stays one.
		t := sym.Type
		if t.Kind == types.KindChan && !sym.IsSequenceInput() {
			t = t.Unwrap()
		}
		if _, err := fn.Add(ctx, symbol.Symbol{
			Name:     name,
			Kind:     symbol.KindInput,
			Type:     t,
			Internal: true,
			AST:      expr,
		}); err != nil {
			panic(err)
		}
		fn.Type.Inputs = append(fn.Type.Inputs, types.Param{Name: name, Type: t})
	}
	for _, pe := range parser.CollectNamedPrimaries(expr, ctx.FmtStrings) {
		n := parser.PrimaryName(pe)
		sym, err := fn.ResolveName(ctx, n)
		if err != nil {
			continue
		}
		if !sym.HoldsStruct() {
			lift(n.String(), sym)
			continue
		}
		// A call that takes the struct reads each field by the name of the field.
		for _, field := range passedFields(ctx, fn, expr, n.String(), sym.Struct) {
			if fieldSym := sym.Field(field.Name); fieldSym != nil {
				lift(symbol.FieldName(n.String(), field.Name), fieldSym)
			}
		}
	}
}

// passedFields returns the fields of decl that the calls in node take of holder.
func passedFields[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	scope *symbol.Symbol,
	node antlr.Tree,
	holder string,
	decl *symbol.Symbol,
) types.Params {
	var (
		used  = make(set.Set[string])
		known = true
		visit func(antlr.Tree)
	)
	visit = func(n antlr.Tree) {
		for _, child := range n.GetChildren() {
			visit(child)
		}
		postfix, ok := n.(parser.IPostfixExpressionContext)
		if !ok || len(postfix.AllFunctionCallSuffix()) == 0 {
			return
		}
		args := postfix.FunctionCallSuffix(0).ArgumentList()
		if args == nil {
			return
		}
		callee, err := scope.ResolveName(
			ctx,
			parser.PrimaryName(postfix.PrimaryExpression()),
			symbol.WithoutUsageTracking,
		)
		for i, arg := range args.AllExpression() {
			if parser.ExpressionName(parser.Unparen(arg)).String() != holder {
				continue
			}
			if err != nil || i >= len(callee.Type.Inputs) ||
				callee.Type.Inputs[i].Type.Kind != types.KindStruct {
				known = false
				continue
			}
			for _, field := range callee.Type.Inputs[i].Type.Inputs {
				used.Add(field.Name)
			}
		}
	}
	visit(node)
	if !known || len(used) == 0 {
		return decl.Type.Inputs
	}
	return lo.Filter(decl.Type.Inputs, func(f types.Param, _ int) bool {
		return used.Contains(f.Name)
	})
}

// BindOutput binds the output of the node registered for expr to t, the type of the
// variable it writes.
func BindOutput[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	expr parser.IExpressionContext,
	t types.Type,
) {
	expression.TakeUnit(ctx, expr, t.Unit)
	synth, err := ctx.Scope.Root().GetChildByParserRule(expr)
	if err != nil {
		return
	}
	out, ok := synth.Type.Outputs.Get(ir.DefaultOutputParam)
	if !ok || out.Type.Unwrap().Kind != types.KindVariable {
		return
	}
	if err := atypes.Check(
		ctx.Constraints,
		t,
		out.Type,
		expr,
		"assignment",
	); err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, expr))
	}
}
