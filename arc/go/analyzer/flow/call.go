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
	"github.com/synnaxlabs/arc/analyzer/structs"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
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
	if !body.IsParameterized() {
		ctx.Diagnostics.Add(
			codes.TransitionTarget.Atf(ctx.AST, "%s has no parameters", name).
				WithNote("use " + name + " with no parentheses"),
		)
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
		valid = checkBodyArgument(ctx, body, name, param, arg) && valid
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
	if name.Head == "" {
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
		if body.IsParameterized() {
			ctx.Diagnostics.Add(needsCall(ctx.AST, name.String()))
		}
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
	if name.Head == "" {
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
	if n.Head == "" {
		return false
	}
	name := parser.GetExpressionText(ctx.AST)
	variable, path, err := ctx.Scope.CopyVariable(ctx, n)
	if err == nil && variable != nil {
		sym, err := ctx.Scope.ResolveName(ctx, n)
		if err != nil || sym.Kind == symbol.KindChannel {
			return false
		}
		if path != "" {
			ctx.Diagnostics.Add(PlacedMember(ctx.AST, name))
		} else if checkGoTo(ctx, ctx.AST, n, sym) {
			checkPlace(ctx, variable, name)
		}
		return true
	}
	if param := ctx.Scope.BodyInput(n.Head); param != nil {
		if n.Tail != "" {
			ctx.Diagnostics.Add(PlacedMember(ctx.AST, name))
		} else {
			checkPlace(ctx, param, name)
		}
		return true
	}
	// ResolveQualified would warn about a deprecated name a second time.
	body, err := ctx.Scope.ResolveMember(ctx, n.Head, n.Tail)
	if err != nil ||
		(body.Kind != symbol.KindSequence && body.Kind != symbol.KindStage) {
		return false
	}
	switch {
	case !body.IsTemplate():
		ctx.Diagnostics.Add(placedAt(ctx.AST, name, body.AST))
	case body.IsParameterized():
		ctx.Diagnostics.Add(needsCall(ctx.AST, name))
	}
	return true
}

// PlacedMember returns the diagnostic for name, a member of a variable, as a place.
func PlacedMember(node antlr.ParserRuleContext, name string) diagnostics.Diagnostic {
	return codes.TransitionTarget.Atf(
		node, "'%s' already has its place, in '%s'",
		name, name[:strings.LastIndex(name, ".")],
	).WithNote("did you mean 'cond => " + name + "'?")
}

// placedAt returns the diagnostic for name alone on a line, with its place at first.
func placedAt(
	node antlr.ParserRuleContext,
	name string,
	first antlr.ParserRuleContext,
) diagnostics.Diagnostic {
	return codes.TransitionTarget.Atf(
		node, "'%s' already has its place at line %d", name, first.GetStart().GetLine(),
	).WithNote("did you mean 'cond => " + name + "'?")
}

// checkPlace reports a name alone on a line that cannot be the place of sym.
func checkPlace(
	ctx context.Context[parser.IExpressionContext],
	sym *symbol.Symbol,
	name string,
) {
	if sym.Parent != ctx.Scope {
		ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
			ctx.AST, "'%s' can have its place only in the %s that declares it",
			name, BodyNoun(sym.Parent),
		))
		return
	}
	var body parser.IBodyContext
	for n := ctx.AST.GetParent(); n != nil && body == nil; n = n.GetParent() {
		body, _ = n.(parser.IBodyContext)
	}
	for _, item := range parser.BodyItems(body) {
		if item.GetStart().GetTokenIndex() >= ctx.AST.GetStart().GetTokenIndex() {
			return
		}
		n := parser.PlacedName(item)
		variable, path, err := ctx.Scope.CopyVariable(
			ctx,
			n,
			symbol.WithoutUsageTracking,
		)
		if err != nil || path != "" {
			continue
		}
		if variable == sym || (variable == nil && ctx.Scope.BodyInput(n.Head) == sym) {
			ctx.Diagnostics.Add(placedAt(ctx.AST, sym.Name, item))
			return
		}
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
	if err != nil {
		return diagnostics.Diagnostic{}, false
	}
	if variable == nil {
		// With no type, only a call knows the stage or sequence and checks the path.
		if body := ctx.Scope.BodyInput(name.Head).BodyType(); body != nil {
			return PartialStart(node, name.Head, body, name.Tail)
		}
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
	ctx.Diagnostics.Add(notCallable(node, variable, written))
	return true
}

// notCallable returns the diagnostic for a call of name, which names sym.
func notCallable(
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

// needsCall returns the diagnostic for the bare name of a body with parameters.
func needsCall(node antlr.ParserRuleContext, name string) diagnostics.Diagnostic {
	return codes.TransitionTarget.Atf(node, "%s has parameters", name).
		WithNote("use " + name + "()")
}

// BodyNoun returns the word that names body in a diagnostic: "stage" or "sequence".
func BodyNoun(body *symbol.Symbol) string {
	if _, ok := body.AST.(parser.IStageDeclarationContext); ok {
		return "stage"
	}
	return "sequence"
}

// BodyName returns the words that name body in a diagnostic, with its name if it has
// one.
func BodyName(body *symbol.Symbol) string {
	if body.IsTemplate() {
		return BodyNoun(body) + " '" + body.Name + "'"
	}
	return "this " + BodyNoun(body)
}

// checkGoToCall reports a call after an arrow of a stage or sequence that is no member
// of the stage or sequence that holds the line. It returns false after a report.
func checkGoToCall(ctx context.Context[parser.IFunctionContext]) bool {
	head, tail := parser.FunctionNameParts(ctx.AST)
	body, err := ctx.Scope.ResolveMember(ctx, head, tail)
	if err != nil {
		return true
	}
	return checkGoTo(ctx, ctx.AST, parser.Name{Head: head, Tail: tail}, body)
}

// checkGoTo reports sym, written as name after an arrow, if it is no member of the
// stage or sequence that holds the line. It returns false after a report. A line at
// the top level starts what it names.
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
	noun, where := BodyNoun(holder), BodyName(holder)
	if sym.IsTemplate() {
		d := codes.TransitionTarget.Atf(
			node, "'%s' is not a member of %s", name, where,
		)
		switch {
		case sym != holder:
			start, stop := node.GetStart(), node.GetStop()
			text := start.GetInputStream().GetText(start.GetStart(), stop.GetStop())
			d = d.WithNote("declare a variable in the " + noun + ", such as 'x := " +
				text + "', and go to 'x'")
		case noun == "sequence":
			d = d.WithNote("go to the first step of the sequence to run it again")
		}
		ctx.Diagnostics.Add(d)
		return false
	}
	variable, tail, err := ctx.Scope.CopyVariable(
		ctx, name, symbol.WithoutUsageTracking,
	)
	if err != nil || variable == nil || sym.Kind == symbol.KindChannel ||
		enclosingBody(variable.Parent) != nil {
		return true
	}
	written := strings.TrimSuffix(name.String(), "."+tail)
	ctx.Diagnostics.Add(codes.TransitionTarget.Atf(
		node, "top-level variable '%s' is not a member of %s", written, where,
	).WithNote("declare the variable in the " + noun +
		", or pass it to a stage or sequence parameter"))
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

// variableNote returns the note that tells the user to pass a variable of body.
func variableNote(body string, called bool) string {
	if called {
		body += "(...)"
	}
	return "declare a variable, such as x := " + body + ", and pass the variable"
}

// BodyTypeMismatch returns the diagnostic if the type of param does not take got.
func BodyTypeMismatch(
	node antlr.ParserRuleContext,
	body *symbol.Symbol,
	name string,
	param types.Param,
	got *symbol.Symbol,
	text string,
) (diagnostics.Diagnostic, bool) {
	var (
		want = body.BodyTypes[param.Name]
		need string
	)
	switch {
	case want == nil || got == want:
		return diagnostics.Diagnostic{}, false
	case !want.IsMemberList():
		need = "must be a '" + want.QualifiedName() + "' " + param.Type.String()
	case got == nil:
		// No line can reach a member of a step.
		need = "cannot be a step"
	default:
		member, path, missing := missingMember(want, got, "")
		if !missing {
			return diagnostics.Diagnostic{}, false
		}
		need = "must have " + member.String() + " '" + path + "'"
	}
	note := "'" + text + "' is no copy of a top-level stage or sequence"
	switch {
	case got == nil:
	case got.IsMemberList():
		note = "the type of '" + text + "' is a list of members"
	case got.IsTemplate():
		note = "'" + text + "' is a '" + got.QualifiedName() + "' " + BodyNoun(got)
	}
	return codes.FuncArgValue.Atf(node,
		"argument for parameter '%s' of %s '%s' %s",
		param.Name, BodyNoun(body), name, need,
	).WithNote(note), true
}

// missingMember returns the kind and path of the first member of want that got lacks.
func missingMember(
	want, got *symbol.Symbol,
	prefix string,
) (types.Type, string, bool) {
	for _, m := range want.BodyMembers() {
		have := got.BodyMember(m.Name)
		if have == nil || have.Type.Kind != m.Type.Kind {
			return m.Type, prefix + m.Name, true
		}
		if t, path, missing := missingMember(m, have, prefix+m.Name+"."); missing {
			return t, path, true
		}
	}
	return types.Type{}, "", false
}

// noteParamMember records that a body does verb with n, a member through param.
func noteParamMember[T antlr.ParserRuleContext](
	ctx context.Context[T],
	param *symbol.Symbol,
	n parser.Name,
	verb string,
) {
	if n.Tail == "" || param.BodyType() != nil {
		return
	}
	*ctx.ParamMembers = append(
		*ctx.ParamMembers,
		context.ParamMember{Param: param, Verb: verb, Path: n.String()},
	)
}

// passedCopy returns what n names through sym, what it copies, and true with no type.
func passedCopy(
	sym *symbol.Symbol,
	n parser.Name,
) (*symbol.Symbol, *symbol.Symbol, bool) {
	switch {
	case sym.NamesBodyCopy() || (!sym.IsBodyInput() && n.Tail != ""):
		return sym, sym.CopiedBody(), false
	case !sym.IsBodyInput():
		// Only a name with no member is a step.
		return sym, nil, false
	case sym.BodyType() == nil:
		return sym, nil, true
	case n.Tail == "":
		return sym, sym.BodyType(), false
	}
	member := sym.BodyType().BodyMember(n.Tail)
	return member, member.CopiedBody(), false
}

// checkPassedBody reports an argument that is not the stage or sequence param takes.
func checkPassedBody[T antlr.ParserRuleContext](
	ctx context.Context[T],
	body *symbol.Symbol,
	name string,
	param types.Param,
	arg symbol.Argument,
) bool {
	var (
		passed types.Type
		// got is what the argument is a copy of, nil for a step.
		got *symbol.Symbol
		// unknown is true for a parameter with no type, which each call checks.
		unknown bool
		noun    = BodyNoun(body)
	)
	if d, ok := partialStart(ctx, arg.AST, parser.ExpressionName(arg.Expr)); ok {
		ctx.Diagnostics.Add(d)
		return false
	}
	if copied, copiedName, call := CopiedBody(ctx, arg.Expr); copied != nil {
		// A copy of a body with no variable has no name for a line to reach or stop.
		if copied.Type.Kind == param.Type.Kind {
			declared := copiedName.String()
			ctx.Diagnostics.Add(codes.FuncArgValue.Atf(arg.AST,
				"argument for parameter '%s' of %s '%s' cannot be the top-level "+
					"%s '%s'",
				param.Name, noun, name, BodyNoun(copied), declared,
			).WithNote(variableNote(declared, call != nil)))
			return false
		}
		passed = copied.Type
	} else if n := parser.ExpressionName(arg.Expr); n.Head != "" {
		sym, err := ctx.Scope.ResolveName(ctx, n)
		if err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, arg.AST))
			return false
		}
		sym, got, unknown = passedCopy(sym, n)
		// With no type, only a call knows the stage or sequence and its members.
		if unknown && n.Tail != "" {
			noteParamMember(ctx, sym, n, "passes")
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
	if unknown {
		return true
	}
	d, mismatch := BodyTypeMismatch(
		arg.AST, body, name, param, got, parser.GetExpressionText(arg.Expr),
	)
	if mismatch {
		ctx.Diagnostics.Add(d)
	}
	return !mismatch
}

// checkBodyArgument reports a channel that is not fixed or a wrong kind of argument.
func checkBodyArgument[T antlr.ParserRuleContext](
	ctx context.Context[T],
	body *symbol.Symbol,
	name string,
	param types.Param,
	arg symbol.Argument,
) bool {
	if isBodyType(param.Type) {
		return checkPassedBody(ctx, body, name, param, arg)
	}
	noun := BodyNoun(body)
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
