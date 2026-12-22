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
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"go.lsp.dev/protocol"
)

// analyzeBodyCall checks a call of a sequence or stage, if ctx is one.
func analyzeBodyCall(ctx context.Context[parser.IFunctionContext]) bool {
	head, tail := parser.FunctionNameParts(ctx.AST)
	// ResolveQualified would warn about a deprecated callee a second time.
	body, err := ctx.Scope.ResolveMember(ctx, head, tail)
	if err != nil ||
		(body.Kind != symbol.KindSequence && body.Kind != symbol.KindStage) {
		return false
	}
	args := inputArguments(ctx, ctx.AST, body.Type, "")
	checkBodyCall(ctx, body, parser.FunctionName(ctx.AST), args)
	return true
}

// checkBodyCall checks the arguments args of a call of body, written as name.
func checkBodyCall[T antlr.ParserRuleContext](
	ctx context.Context[T],
	body *symbol.Symbol,
	name string,
	args []symbol.Argument,
) {
	if !body.IsTemplate() {
		ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
			ctx.AST, "%s is not a top-level stage or sequence", name,
		).WithNote("use " + name + " with no parentheses"))
		return
	}
	var (
		noun   = BodyNoun(body)
		values []symbol.Argument
		valid  = true
	)
	for _, arg := range args {
		param, ok := bodyParam(body, arg)
		if !ok {
			continue
		}
		valid = checkBodyArgument(ctx, noun, name, param, arg) && valid
		// Neither a negative literal nor a stage or sequence argument gets a node.
		if param.Type.Kind != types.KindChan && !isBodyType(param.Type) &&
			!parser.IsNegatedLiteral(arg.Expr) {
			values = append(values, arg)
		}
	}
	if valid {
		AnalyzeComputedArgs(ctx, values, body.Type, "")
		expression.AnalyzeCall(ctx, noun, name, body.Type, args, nil, ctx.AST, "", "")
	}
}

// CopiedBody returns the stage or sequence that expr names or calls, or a nil body.
func CopiedBody[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) (*symbol.Symbol, parser.Name, parser.IFunctionCallSuffixContext) {
	name, call := parser.ExpressionCall(expr)
	if call == nil {
		name = parser.ExpressionName(expr)
	}
	// A quoted name is a channel.
	if name.Head == "" || name.Quoted {
		return nil, name, nil
	}
	// ResolveQualified would warn about a deprecated name a second time.
	body, err := ctx.Scope.ResolveMember(ctx, name.Head, name.Tail)
	if err != nil || !body.IsTemplate() {
		return nil, name, nil
	}
	return body, name, call
}

// AnalyzeBodyCopy checks ctx if it names or calls a stage or sequence, and returns it.
func AnalyzeBodyCopy(ctx context.Context[parser.IExpressionContext]) *symbol.Symbol {
	body, name, call := CopiedBody(ctx, ctx.AST)
	if body == nil {
		return nil
	}
	if call == nil {
		ctx.Diagnostics.Add(needsCall(ctx.AST, name.String()))
		return body
	}
	args := symbol.CallArguments(call)
	for _, arg := range args {
		if param, ok := bodyParam(body, arg); ok && isBodyType(param.Type) {
			continue
		}
		expression.Analyze(ctx.Child(arg.Expr))
	}
	checkBodyCall(ctx, body, name.String(), args)
	return body
}

// UsedBody returns the named stage or sequence that node uses, or nil. The node is a
// name or a call, in a flow or as an item of a stage or sequence.
func UsedBody[T antlr.ParserRuleContext](
	ctx context.Context[T],
	node antlr.ParserRuleContext,
) *symbol.Symbol {
	var name parser.Name
	switch n := node.(type) {
	case parser.IIdentifierContext:
		name = parser.IdentifierName(n)
	case parser.IFunctionContext:
		name.Head, name.Tail = parser.FunctionNameParts(n)
	case parser.IExpressionContext:
		name = parser.ExpressionName(n)
	}
	// A quoted name is a channel.
	if name.Head == "" || name.Quoted {
		return nil
	}
	// ResolveQualified would warn about a deprecated name a second time.
	body, err := ctx.Scope.ResolveMember(ctx, name.Head, name.Tail)
	if err != nil || !body.IsTemplate() {
		return nil
	}
	return body
}

// AnalyzeBodyName reports an item that is the name of a stage or sequence.
func AnalyzeBodyName(ctx context.Context[parser.IExpressionContext]) bool {
	n := parser.ExpressionName(ctx.AST)
	// A quoted name is a channel.
	if n.Head == "" || n.Quoted {
		return false
	}
	name := parser.GetExpressionText(ctx.AST)
	// SY-7475 makes a bare name legal. Until then it needs a trigger or inline.
	variable, _, err := ctx.Scope.CopyVariable(ctx, n)
	if err == nil && variable != nil {
		sym, err := ctx.Scope.ResolveName(ctx, n)
		if err != nil || sym.Kind == symbol.KindChannel {
			return false
		}
		d, partial := partialStart(ctx, ctx.AST, n)
		if !partial {
			d = codes.InlineRequired.Atf(
				ctx.AST,
				"'%s' needs a trigger or inline",
				name,
			)
		}
		ctx.Diagnostics.Add(d)
		return true
	}
	// A parameter alone on a line needs a trigger or inline. SY-7475 will allow it.
	if ctx.Scope.BodyInput(n) != nil {
		ctx.Diagnostics.Add(codes.InlineRequired.Atf(
			ctx.AST, "'%s' needs a trigger or inline", name,
		))
		return true
	}
	// ResolveQualified would warn about a deprecated name a second time.
	body, err := ctx.Scope.ResolveMember(ctx, n.Head, n.Tail)
	if err != nil ||
		(body.Kind != symbol.KindSequence && body.Kind != symbol.KindStage) {
		return false
	}
	if !body.IsTemplate() {
		ctx.Diagnostics.Add(
			codes.TransitionTarget.Atf(ctx.AST, "'%s' needs a trigger", name),
		)
		return true
	}
	diag := MissingInline(ctx.AST, "'%s' needs a trigger or inline", name)
	// A top-level body needs a call, so the fix writes it too.
	diag.Fixes[0].Edits[0] = formatter.Replace(ctx.AST, "inline "+name+"()")
	ctx.Diagnostics.Add(diag)
	return true
}

// MissingInline returns the diagnostic for node, with the fix that adds inline.
func MissingInline(
	node antlr.ParserRuleContext,
	format string,
	args ...any,
) diagnostics.Diagnostic {
	start := node.GetStart()
	at := protocol.Position{
		Line:      uint32(start.GetLine() - 1),
		Character: uint32(start.GetColumn()),
	}
	return codes.InlineRequired.Atf(node, format, args...).WithEdits(
		"Add inline",
		protocol.TextEdit{
			Range:   protocol.Range{Start: at, End: at},
			NewText: "inline ",
		},
	)
}

// AnalyzeInline checks the name or the call that inline holds. It must name a stage
// or sequence that is declared at the top level or in a module.
func AnalyzeInline(ctx context.Context[parser.IInlineBodyContext]) {
	if fn := ctx.AST.Function(); fn != nil {
		if inlineTarget(ctx, fn, parser.FunctionName(fn)) != nil {
			analyzeBodyCall(ctx.Child(fn))
		}
		return
	}
	id := ctx.AST.Identifier()
	if id == nil {
		return
	}
	name := parser.IdentifierName(id).String()
	if body := inlineTarget(ctx, id, name); body != nil {
		ctx.Diagnostics.Add(needsCall(id, name))
	}
}

// notInlinable is the message for a name after inline that is not a body.
const notInlinable = "cannot inline '%s', which is not a stage or sequence"

// inlineTarget returns the external stage or sequence that node names after inline, or
// reports why it names none.
func inlineTarget(
	ctx context.Context[parser.IInlineBodyContext],
	node antlr.ParserRuleContext,
	name string,
) *symbol.Symbol {
	var target parser.Name
	switch n := node.(type) {
	case parser.IIdentifierContext:
		target = parser.IdentifierName(n)
	case parser.IFunctionContext:
		target.Head, target.Tail = parser.FunctionNameParts(n)
	}
	if target.Quoted {
		if _, err := ctx.ResolveName(target); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, node))
			return nil
		}
		ctx.Diagnostics.Add(codes.TransitionTarget.Atf(node, notInlinable, name))
		return nil
	}
	if param := ctx.Scope.BodyInput(target); param != nil {
		// Only a call knows the stage or sequence, so the call checks the member.
		if _, call := node.(parser.IFunctionContext); call {
			ctx.Diagnostics.Add(NotCallable(node, param, target.Head))
		}
		return nil
	}
	variable, path, err := ctx.Scope.CopyVariable(ctx, target)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, node))
		return nil
	}
	if variable != nil {
		checkInlineCopy(ctx, node, variable, target, path)
		return nil
	}
	// ResolveQualified would warn about a deprecated name a second time.
	sym, err := ctx.Scope.ResolveMember(ctx, target.Head, target.Tail)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, node))
		return nil
	}
	if sym.IsTemplate() {
		return sym
	}
	detail := notInlinable
	if sym.Kind == symbol.KindSequence || sym.Kind == symbol.KindStage {
		detail = "cannot inline '%s', which is not declared at the top level or in a " +
			"module"
	}
	ctx.Diagnostics.Add(codes.TransitionTarget.Atf(node, detail, name))
	return nil
}

// checkInlineCopy reports a call of variable or a name that is no member of its body.
func checkInlineCopy(
	ctx context.Context[parser.IInlineBodyContext],
	node antlr.ParserRuleContext,
	variable *symbol.Symbol,
	name parser.Name,
	path string,
) {
	if _, call := node.(parser.IFunctionContext); call {
		written := strings.TrimSuffix(name.String(), "."+path)
		ctx.Diagnostics.Add(NotCallable(node, variable, written))
		return
	}
	if path == "" {
		return
	}
	member, err := ctx.Scope.ResolveName(ctx, name)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, node))
		return
	}
	if member.Kind != symbol.KindSequence && member.Kind != symbol.KindStage {
		ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
			node, notInlinable, name,
		))
		return
	}
	if d, ok := partialStart(ctx, node, name); ok {
		ctx.Diagnostics.Add(d)
	}
}

// partialStart returns the diagnostic for name if it names a member inside a stage.
func partialStart[T antlr.ParserRuleContext](
	ctx context.Context[T],
	node antlr.ParserRuleContext,
	name parser.Name,
) (diagnostics.Diagnostic, bool) {
	if name.Tail == "" {
		return diagnostics.Diagnostic{}, false
	}
	variable, tail, err := ctx.Scope.CopyVariable(ctx, name)
	if err != nil || variable == nil {
		return diagnostics.Diagnostic{}, false
	}
	return PartialStart(
		node, strings.TrimSuffix(name.String(), "."+tail), variable.Target, tail,
	)
}

// PartialStart returns the diagnostic if tail is inside a stage of body, named use.
func PartialStart(
	node antlr.ParserRuleContext,
	use string,
	body *symbol.Symbol,
	tail string,
) (diagnostics.Diagnostic, bool) {
	stage, to := body.StageHolder(tail)
	if stage == nil {
		return diagnostics.Diagnostic{}, false
	}
	rest := tail
	if to != "" {
		use, rest = use+"."+to, strings.TrimPrefix(tail, to+".")
	}
	member, _, _ := strings.Cut(rest, ".")
	return codes.PartialStart.Atf(
		node, "'%s.%s' is inside the stage '%s'", use, member, stage.Name,
	).WithNote(
		"sequence steps can be reached at any depth, but a stage must start as a " +
			"whole. Use " + use,
	), true
}

// analyzeMemberStart checks the member path that follows the call fn in a flow.
func analyzeMemberStart(
	ctx context.Context[parser.IFlowNodeContext],
	fn parser.IFunctionContext,
	path parser.IMemberPathContext,
) {
	var (
		name   = parser.FunctionName(fn)
		member = parser.MemberPathName(path)
		body   = UsedBody(ctx, fn)
	)
	if body == nil {
		head, tail := parser.FunctionNameParts(fn)
		callee, err := ctx.Scope.ResolveCallee(
			ctx, head, tail, symbol.WithoutUsageTracking,
		)
		// Each other callee has an error of its own for the call.
		if err == nil && callee.Kind == symbol.KindFunction {
			ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
				path, "'%s' is a function, so no member can follow its call", name,
			))
		}
		return
	}
	if body.BodyMember(member) == nil {
		ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
			path, "%s '%s' has no stage or sequence '%s'", BodyNoun(body), name, member,
		))
		return
	}
	if d, ok := PartialStart(path, name+"()", body, member); ok {
		ctx.Diagnostics.Add(d)
	}
}

// reportMemberCall reports a call of a member of a variable of a copy of a body.
func reportMemberCall[T antlr.ParserRuleContext](
	ctx context.Context[T],
	node antlr.ParserRuleContext,
	name parser.Name,
) bool {
	variable, member, err := ctx.Scope.CopyVariable(ctx, name)
	if err != nil || variable == nil || member == "" {
		return false
	}
	written := strings.TrimSuffix(name.String(), "."+member)
	ctx.Diagnostics.Add(NotCallable(node, variable, written))
	return true
}

// NotCallable returns the diagnostic for a call of name, which names sym.
func NotCallable(
	node antlr.ParserRuleContext,
	sym *symbol.Symbol,
	name string,
) diagnostics.Diagnostic {
	if sym.IsBodyInput() {
		return codes.NotCallable.Atf(
			node,
			"'%s' names a parameter of a %s and takes no arguments",
			name,
			sym.Type,
		)
	}
	if !sym.NamesBodyCopy() {
		return codes.NotCallable.Atf(node, "%s is not a function", name)
	}
	return codes.NotCallable.Atf(
		node,
		"'%s' names a variable of a %s and takes no arguments",
		name,
		BodyNoun(sym.Target),
	)
}

// InlinedBody returns the body, the variable, and the start member that use names.
func InlinedBody[T antlr.ParserRuleContext](
	ctx context.Context[T],
	use antlr.ParserRuleContext,
) (body, variable *symbol.Symbol, start string) {
	id, ok := use.(parser.IIdentifierContext)
	if !ok {
		return UsedBody(ctx, use), nil, ""
	}
	name := parser.IdentifierName(id)
	variable, start, err := ctx.Scope.CopyVariable(ctx, name)
	if err != nil || variable == nil {
		return UsedBody(ctx, use), nil, ""
	}
	if start != "" {
		member, err := ctx.Scope.ResolveName(ctx, name)
		if err != nil ||
			(member.Kind != symbol.KindSequence && member.Kind != symbol.KindStage) {
			return nil, nil, ""
		}
	}
	return variable.Target, variable, start
}

// needsCall returns the diagnostic for the bare name of a top-level body.
func needsCall(node antlr.ParserRuleContext, name string) diagnostics.Diagnostic {
	end := diagnostics.TokenEnd(node.GetStop())
	return codes.TransitionTarget.Atf(node, "%s needs parentheses", name).
		WithNote("use "+name+"()").
		WithEdits(
			"Add the parentheses",
			protocol.TextEdit{
				Range:   protocol.Range{Start: end, End: end},
				NewText: "()",
			},
		)
}

// BodyNoun returns the word that names body in a diagnostic: "stage" or "sequence".
func BodyNoun(body *symbol.Symbol) string {
	if _, ok := body.AST.(parser.IStageDeclarationContext); ok {
		return "stage"
	}
	return "sequence"
}

// enclosingBody returns the top-level sequence or stage that holds scope, or nil.
func enclosingBody(scope *symbol.Symbol) *symbol.Symbol {
	root := scope.Root()
	for s := scope; s != nil && s != root; s = s.Parent {
		if s.Parent == root &&
			(s.Kind == symbol.KindSequence || s.Kind == symbol.KindStage) {
			return s
		}
	}
	return nil
}

// bodyParam returns the parameter of body that arg binds, by name or by position.
func bodyParam(body *symbol.Symbol, arg symbol.Argument) (types.Param, bool) {
	if arg.Name != "" {
		return body.Type.Inputs.Get(arg.Name)
	}
	if arg.Index >= len(body.Type.Inputs) {
		return types.Param{}, false
	}
	return body.Type.Inputs[arg.Index], true
}

// isBodyType reports whether t is the type of a stage or sequence parameter.
func isBodyType(t types.Type) bool {
	return t.Kind == types.KindStage || t.Kind == types.KindSequence
}

// variableNote returns the note that tells the user to pass a variable of body.
func variableNote(body string, args bool) string {
	call := "()"
	if args {
		call = "(...)"
	}
	return "declare a variable, such as x := " + body + call +
		", and pass the variable"
}

// checkPassedBody reports an argument that is not the stage or sequence param takes.
func checkPassedBody[T antlr.ParserRuleContext](
	ctx context.Context[T],
	noun, name string,
	param types.Param,
	arg symbol.Argument,
) bool {
	var passed types.Type
	if d, ok := partialStart(ctx, arg.AST, parser.ExpressionName(arg.Expr)); ok {
		ctx.Diagnostics.Add(d)
		return false
	}
	if body, bodyName, call := CopiedBody(ctx, arg.Expr); body != nil {
		// A copy of a body with no variable has no name for a line to reach or stop.
		if body.Type.Kind == param.Type.Kind {
			declared := bodyName.String()
			args := call != nil && len(symbol.CallArguments(call)) > 0
			ctx.Diagnostics.Add(codes.FuncArgValue.Atf(arg.AST,
				"argument for parameter '%s' of %s '%s' cannot be the top-level "+
					"%s '%s'",
				param.Name, noun, name, BodyNoun(body), declared,
			).WithNote(variableNote(declared, args)))
			return false
		}
		passed = body.Type
	} else if n := parser.ExpressionName(arg.Expr); n.Head != "" {
		sym, err := ctx.Scope.ResolveName(ctx, n)
		if err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, arg.AST))
			return false
		}
		if sym.IsBodyInput() && n.Tail != "" {
			// Only a call knows the stage or sequence, so the call checks the member.
			return true
		}
		passed = sym.Type
	}
	if passed.Kind != param.Type.Kind {
		ctx.Diagnostics.Add(codes.FuncArgValue.Atf(arg.AST,
			"argument for parameter '%s' of %s '%s' must be a %s",
			param.Name, noun, name, param.Type,
		))
		return false
	}
	return true
}

// checkBodyArgument reports a channel that is not fixed or a wrong kind of argument.
func checkBodyArgument[T antlr.ParserRuleContext](
	ctx context.Context[T],
	noun, name string,
	param types.Param,
	arg symbol.Argument,
) bool {
	if isBodyType(param.Type) {
		return checkPassedBody(ctx, noun, name, param, arg)
	}
	channel, fixed := channelArgument(ctx, arg.Expr)
	isChan := param.Type.Kind == types.KindChan
	if channel && isChan && !fixed {
		ctx.Diagnostics.Add(codes.NotConstant.Atf(arg.AST,
			"argument for parameter '%s' of %s '%s' is not fixed at compile time",
			param.Name, noun, name,
		).WithNote("use a channel, a top-level alias, or a channel parameter"))
		return false
	}
	if channel != isChan {
		kind, must := codes.FuncArgValue, "cannot be"
		if isChan {
			kind, must = codes.ChannelExpected, "must be"
		}
		ctx.Diagnostics.Add(kind.Atf(arg.AST,
			"argument for parameter '%s' of %s '%s' %s a channel",
			param.Name, noun, name, must,
		))
		return false
	}
	return true
}

// channelArgument reports whether expr names a channel and if a call can bind it.
func channelArgument[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) (channel, fixed bool) {
	n := parser.ExpressionName(expr)
	if n.Head == "" {
		return false, false
	}
	sym, err := ctx.Scope.ResolveName(ctx, n)
	if err != nil {
		return false, false
	}
	switch {
	case sym.Kind == symbol.KindChannel:
		return true, true
	case sym.IsSequenceInput():
		return sym.Type.Kind == types.KindChan, sym.Parent == enclosingBody(ctx.Scope)
	case sym.IsValueVariable() && sym.Type.Kind == types.KindChan && sym.SourceID != nil:
		// A top-level alias is never rebound.
		return true, sym.Parent == sym.Root()
	default:
		return false, false
	}
}
