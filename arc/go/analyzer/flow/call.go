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
	"fmt"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/structs"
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
	name := parser.FunctionName(ctx.AST)
	fnType, args := inputArguments(ctx, ctx.AST, BodyNoun(body), name, body.Type, "")
	checkBodyCall(ctx, body, name, fnType, args)
	return true
}

// checkBodyCall checks the arguments args of a call of body, written as name.
func checkBodyCall[T antlr.ParserRuleContext](
	ctx context.Context[T],
	body *symbol.Symbol,
	name string,
	fnType types.Type,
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
		param, ok := bodyParam(fnType, arg)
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
		AnalyzeComputedArgs(ctx, values, fnType, "")
		expression.AnalyzeCall(ctx, noun, name, fnType, args, nil, ctx.AST, "", "")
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
	fnType, args := structs.Expand(
		ctx, BodyNoun(body), name.String(), body.Type, symbol.CallArguments(call), "",
	)
	for _, arg := range args {
		if param, ok := bodyParam(fnType, arg); ok && isBodyType(param.Type) {
			continue
		}
		expression.Analyze(ctx.Child(arg.Expr))
	}
	checkBodyCall(ctx, body, name.String(), fnType, args)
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

// AnalyzeBodyName checks an item that is the name of a stage or sequence, if it is one.
func AnalyzeBodyName(ctx context.Context[parser.IExpressionContext]) bool {
	n := parser.ExpressionName(ctx.AST)
	// A quoted name is a channel.
	if n.Head == "" || n.Quoted {
		return false
	}
	name := parser.GetExpressionText(ctx.AST)
	variable, path, err := ctx.Scope.CopyVariable(ctx, n)
	if err == nil && variable != nil {
		sym, err := ctx.Scope.ResolveName(ctx, n)
		if err != nil || sym.Kind == symbol.KindChannel {
			return false
		}
		switch {
		case variable.IsBodyInput():
			ctx.Diagnostics.Add(labelAlone(ctx.AST, name))
		case path != "":
			ctx.Diagnostics.Add(placedPart(ctx.AST, name))
		case !checkGoTo(ctx, ctx.AST, n, sym):
		case parser.InSequence(variable.AST):
			// The declaration of the variable is the step that runs its copy.
			ctx.Diagnostics.Add(runsAt(ctx.AST, name, variable.AST))
		default:
			ctx.Diagnostics.Add(labelAlone(ctx.AST, name))
		}
		return true
	}
	if ctx.Scope.BodyInput(n) != nil {
		ctx.Diagnostics.Add(labelAlone(ctx.AST, name))
		return true
	}
	// ResolveQualified would warn about a deprecated name a second time.
	body, err := ctx.Scope.ResolveMember(ctx, n.Head, n.Tail)
	if err != nil ||
		(body.Kind != symbol.KindSequence && body.Kind != symbol.KindStage) {
		return false
	}
	if body.IsTemplate() {
		ctx.Diagnostics.Add(needsCall(ctx.AST, name))
	} else {
		ctx.Diagnostics.Add(runsAt(ctx.AST, name, body.AST))
	}
	return true
}

// placedPart returns the diagnostic for name, a part of a variable, alone on a line.
func placedPart(node antlr.ParserRuleContext, name string) diagnostics.Diagnostic {
	return codes.TransitionTarget.Atf(
		node, "'%s' already runs in '%s'",
		name, name[:strings.LastIndex(name, ".")],
	).WithNote("did you mean 'cond => " + name + "'?")
}

// labelAlone returns the diagnostic for name, a label with no go to, alone on a line.
func labelAlone(node antlr.ParserRuleContext, name string) diagnostics.Diagnostic {
	return codes.TransitionTarget.Atf(
		node, "'%s' is a label and runs nothing alone on a line", name,
	).WithNote("did you mean 'cond => " + name + "'?")
}

// runsAt returns the diagnostic for name alone on a line, which already runs at first.
func runsAt(
	node antlr.ParserRuleContext,
	name string,
	first antlr.ParserRuleContext,
) diagnostics.Diagnostic {
	return codes.TransitionTarget.Atf(
		node, "'%s' already runs at line %d", name, first.GetStart().GetLine(),
	).WithNote("did you mean 'cond => " + name + "'?")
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
			"whole. Use " + use + ".",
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

// goToNeedsCall is needsCall with no fix, for a line of holder that goes to body.
func goToNeedsCall(
	node antlr.ParserRuleContext,
	name string,
	holder, body *symbol.Symbol,
) diagnostics.Diagnostic {
	runs := fmt.Sprintf(
		"'=> %[1]s()' runs %[1]s and this stage keeps running. To end the stage and "+
			"go to %[1]s, ",
		name,
	)
	if parser.InSequence(node) {
		runs = fmt.Sprintf(
			"'=> %[1]s()' runs %[1]s as this step, and the sequence goes on when "+
				"%[1]s ends. To go to %[1]s, ",
			name,
		)
	}
	write := fmt.Sprintf(
		"pass a variable of %s to a %s parameter of this stage and go to the parameter",
		name, BodyNoun(body),
	)
	if !holder.IsTemplate() {
		write = fmt.Sprintf(
			"declare this stage with a name and a %s parameter, pass a variable of %s "+
				"to it, and go to the parameter",
			BodyNoun(body), name,
		)
	}
	if BodyNoun(holder) == "sequence" {
		write = fmt.Sprintf(
			"declare 'a := %s()' as the last step of the sequence and write '=> a'",
			name,
		)
	}
	return codes.TransitionTarget.Atf(node, "%s needs parentheses", name).
		WithNote(runs + write)
}

// BodyNoun returns the word that names body in a diagnostic: "stage" or "sequence".
func BodyNoun(body *symbol.Symbol) string {
	if _, ok := body.AST.(parser.IStageDeclarationContext); ok {
		return "stage"
	}
	return "sequence"
}

// bodyName returns the words that name body in a diagnostic, with its name if it has
// one.
func bodyName(body *symbol.Symbol) string {
	if body.IsTemplate() {
		return BodyNoun(body) + " '" + body.Name + "'"
	}
	return "this " + BodyNoun(body)
}

// checkGoTo reports sym, a top-level variable written as name, in a line of a stage or
// sequence. It returns false after a report. A line at the top level starts what it
// names.
func checkGoTo[T antlr.ParserRuleContext](
	ctx context.Context[T],
	node antlr.ParserRuleContext,
	name parser.Name,
	sym *symbol.Symbol,
) bool {
	holder := enclosingBody(ctx.Scope)
	if holder == nil {
		return true
	}
	noun, where := BodyNoun(holder), bodyName(holder)
	variable, tail, err := ctx.Scope.CopyVariable(
		ctx, name, symbol.WithoutUsageTracking,
	)
	if err != nil || variable == nil || sym.Kind == symbol.KindChannel ||
		enclosingBody(variable.Parent) != nil {
		return true
	}
	written := strings.TrimSuffix(name.String(), "."+tail)
	note := "pass it to a stage or sequence parameter"
	if noun == "sequence" {
		note = "declare the variable in the sequence, or " + note
	}
	ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
		node, "a line of %s cannot go to the top-level variable '%s'", where, written,
	).WithNote(note))
	return false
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
func bodyParam(fnType types.Type, arg symbol.Argument) (types.Param, bool) {
	if arg.Name != "" {
		return fnType.Inputs.Get(arg.Name)
	}
	if arg.Index >= len(fnType.Inputs) {
		return types.Param{}, false
	}
	return fnType.Inputs[arg.Index], true
}

// isBodyType reports whether t is the type of a stage or sequence parameter.
func isBodyType(t types.Type) bool {
	return t.Kind == types.KindStage || t.Kind == types.KindSequence
}

// checkPassedBody reports an argument that is not the stage or sequence param takes.
func checkPassedBody[T antlr.ParserRuleContext](
	ctx context.Context[T],
	noun, name string,
	param types.Param,
	arg symbol.Argument,
) bool {
	var (
		passed types.Type
		errs   = len(ctx.Diagnostics.Errors())
	)
	if d, ok := partialStart(ctx, arg.AST, parser.ExpressionName(arg.Expr)); ok {
		ctx.Diagnostics.Add(d)
		return false
	}
	if body := AnalyzeBodyCopy(ctx.Child(arg.Expr)); body != nil {
		if len(ctx.Diagnostics.Errors()) > errs {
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
		d := kind.Atf(arg.AST,
			"argument for parameter '%s' of %s '%s' %s a channel",
			param.Name, noun, name, must,
		)
		if isChan {
			d = d.WithNote(codes.ChannelNameNote)
		}
		ctx.Diagnostics.Add(d)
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
