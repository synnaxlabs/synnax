// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package flow implements semantic analysis for Arc flow statements connecting channels
// and functions into reactive data pipelines.
package flow

import (
	"fmt"
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/structs"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"go.lsp.dev/protocol"
)

// freshenKey derives a unique freshening prefix from a call site's AST node so
// each invocation of a polymorphic function gets its own set of type variables.
// Without this, two calls to math.avg with different concrete types would unify
// against a single shared T and conflict.
func freshenKey(node antlr.ParserRuleContext, name string) string {
	tok := node.GetStart()
	return fmt.Sprintf("%s_%d_%d", name, tok.GetLine(), tok.GetColumn())
}

func AnalyzeSingleFunction(ctx context.Context[parser.IFunctionContext]) {
	if analyzeBodyCall(ctx) {
		return
	}
	funcType, name := resolveFunc(ctx, ctx.AST)
	if funcType == nil {
		return
	}
	if isExpressionCall(ctx.AST, funcType) {
		analyzeExpressionCall(ctx, funcType, name)
		return
	}
	freshType := types.Freshen(funcType.Type, freshenKey(ctx.AST, name))
	freshType, args := inputArguments(
		ctx, ctx.AST, "func", name, freshType, funcType.Trigger.Target,
	)
	AnalyzeComputedArgs(ctx, args, freshType, funcType.Trigger.Target)
	expression.AnalyzeCall(
		ctx,
		"func",
		name,
		freshType,
		args,
		funcType.AnalyzeArguments,
		ctx.AST,
		funcType.Trigger.Target,
		funcType.ReciprocalInput,
	)
}

// Analyze validates a flow statement's node chain and routing tables.
func Analyze(ctx context.Context[parser.IFlowStatementContext]) {
	nodes := ctx.AST.AllFlowNode()
	for i, node := range nodes {
		var prevNode parser.IFlowNodeContext
		if i != 0 {
			prevNode = nodes[i-1]
		}
		isLastNode := i == len(nodes)-1
		analyzeNode(ctx.Child(node), prevNode, isLastNode)
	}
	for _, routingTable := range ctx.AST.AllRoutingTable() {
		analyzeRoutingTable(ctx.Child(routingTable))
	}
	rejectTransitionIntoBranch(ctx)
	rejectArrowIntoBody(ctx)
	warnTruthyTransitions(ctx)
}

// rejectTransitionIntoBranch blocks a `=>` feeding a routing table or select().
func rejectTransitionIntoBranch[T antlr.ParserRuleContext](ctx context.Context[T]) {
	children := ctx.AST.GetChildren()
	for i, child := range children {
		op, ok := child.(parser.IFlowOperatorContext)
		if !ok || op.TRANSITION() == nil || i+1 >= len(children) {
			continue
		}
		fix := formatter.ReplaceToken(op.TRANSITION().GetSymbol(), "->")
		switch next := children[i+1].(type) {
		case parser.IRoutingTableContext:
			ctx.Diagnostics.Add(codes.FlowOperator.Atf(op,
				"'=>' cannot feed a routing table, use '->'",
			).WithEdits("Change to `->`", fix))
		case parser.IFlowNodeContext:
			fn := next.Function()
			if fn == nil || parser.FunctionName(fn) != "select" {
				continue
			}
			ctx.Diagnostics.Add(codes.FlowOperator.Atf(op,
				"'=>' cannot feed select(), use '->'",
			).WithEdits("Change to `->`", fix))
		}
	}
}

// rejectArrowIntoBody blocks a `->` in front of a stage, a sequence, or `next`.
func rejectArrowIntoBody[T antlr.ParserRuleContext](ctx context.Context[T]) {
	children := ctx.AST.GetChildren()
	for i, child := range children {
		op, ok := child.(parser.IFlowOperatorContext)
		if !ok || op.ARROW() == nil || i+1 >= len(children) {
			continue
		}
		next, ok := children[i+1].(parser.IFlowNodeContext)
		if !ok {
			continue
		}
		action := "start a stage or sequence"
		if next.NEXT() != nil {
			action = "go to next"
		} else if !isBody(ctx, next) {
			continue
		}
		ctx.Diagnostics.Add(codes.FlowOperator.Atf(
			op, "'->' cannot %s, use '=>'", action,
		).WithEdits(
			"Change to `=>`",
			formatter.ReplaceToken(op.ARROW().GetSymbol(), "=>"),
		))
	}
}

// isBody reports whether the flow node is a stage or sequence, by name or in place.
func isBody[T antlr.ParserRuleContext](
	ctx context.Context[T],
	node parser.IFlowNodeContext,
) bool {
	if isBodyInPlace(node) {
		return true
	}
	var name parser.Name
	switch {
	case node.Identifier() != nil:
		name = parser.IdentifierName(node.Identifier())
	case node.Function() != nil:
		name.Head, name.Tail = parser.FunctionNameParts(node.Function())
	default:
		return false
	}
	if name.Quoted {
		return false
	}
	if variable, _, err := ctx.Scope.CopyVariable(ctx, name); err == nil &&
		variable != nil {
		// The rest of the name can be the path of a channel, which is no member.
		sym, err := ctx.Scope.ResolveName(ctx, name, symbol.WithoutUsageTracking)
		return err == nil && sym.Kind != symbol.KindChannel
	}
	sym, err := ctx.Scope.ResolveMember(ctx, name.Head, name.Tail)
	return err == nil &&
		(sym.Kind == symbol.KindStage || sym.Kind == symbol.KindSequence)
}

// warnTruthyTransitions flags a non-boolean value feeding a `=>` transition. That is
// deprecated, and a future release accepts only a bool.
func warnTruthyTransitions[T antlr.ParserRuleContext](ctx context.Context[T]) {
	children := ctx.AST.GetChildren()
	for i, child := range children {
		op, ok := child.(parser.IFlowOperatorContext)
		if !ok || i == 0 || op.TRANSITION() == nil {
			continue
		}
		// Function nodes are skipped: resolving their output reports its own
		// errors, so asking again would duplicate them.
		node, ok := children[i-1].(parser.IFlowNodeContext)
		if !ok || node.Function() != nil {
			continue
		}
		t := inferFlowNodeOutputType(ctx.Child(node))
		if d, ok := expression.TruthyCondition(node, node.Expression(), t); ok {
			ctx.Diagnostics.Add(d)
		}
	}
}

func analyzeNode(
	ctx context.Context[parser.IFlowNodeContext],
	prevNode parser.IFlowNodeContext,
	isLastNode bool,
) {
	if id := ctx.AST.Identifier(); id != nil {
		analyzeIdentifier(ctx.Child(id), prevNode, ir.DefaultOutputParam, isLastNode)
		return
	}
	if fn := ctx.AST.Function(); fn != nil {
		parseFunction(ctx.Child(fn), prevNode)
		if path := ctx.AST.MemberPath(); path != nil {
			analyzeMemberStart(ctx, fn, path)
		}
		return
	}
	if expr := ctx.AST.Expression(); expr != nil {
		analyzeNodeExpression(ctx, expr)
		return
	}
	// NEXT and the declaration of an anonymous stage or sequence are resolved during
	// sequence analysis, not here.
}

func parseFunction(
	ctx context.Context[parser.IFunctionContext],
	prevNode parser.IFlowNodeContext,
) {
	if analyzeBodyCall(ctx) {
		return
	}
	funcType, name := resolveFunc(ctx, ctx.AST)
	if funcType == nil {
		return
	}
	if isExpressionCall(ctx.AST, funcType) {
		analyzeExpressionCall(ctx, funcType, name)
		return
	}

	freshType := types.Freshen(funcType.Type, freshenKey(ctx.AST, name))
	freshType, args := inputArguments(
		ctx, ctx.AST, "func", name, freshType, funcType.Trigger.Target,
	)
	AnalyzeComputedArgs(ctx, args, freshType, funcType.Trigger.Target)

	expression.AnalyzeCall(
		ctx,
		"func",
		name,
		freshType,
		args,
		funcType.AnalyzeArguments,
		ctx.AST,
		funcType.Trigger.Target,
		funcType.ReciprocalInput,
		inputsFromFlow(ctx, prevNode, funcType, freshType)...,
	)

	if prevNode == nil {
		return
	}
	// TriggerOnly: the upstream is pure activation, so there is no input to
	// type-check against its value (or absence).
	if funcType.Trigger.Target == "" {
		return
	}
	upstreamType, ok := resolveUpstreamType(ctx, prevNode, name)
	if !ok {
		return
	}
	consultTrigger(
		ctx,
		funcType,
		freshType,
		name,
		upstreamType,
		suppliedNames(args, freshType, funcType.Trigger.Target),
	)
}

// inputsFromFlow returns the names of the inputs of the func node in ctx that the flow
// supplies, not the arguments of the call.
func inputsFromFlow(
	ctx context.Context[parser.IFunctionContext],
	prevNode parser.IFlowNodeContext,
	funcType *symbol.Symbol,
	freshType types.Type,
) []string {
	var inputs []string
	if prevNode != nil && funcType.Trigger.Target != "" {
		inputs = append(inputs, funcType.Trigger.Target)
	}
	if isFedByRoutingTable(ctx) {
		// Inputs are bound by the routing table; defer to the routing/edge checks.
		for _, p := range freshType.Inputs {
			inputs = append(inputs, p.Name)
		}
	}
	return inputs
}

// resolveUpstreamType returns the value type flowing from prevNode into the func
// node, and whether the trigger consult should proceed.
func resolveUpstreamType(
	ctx context.Context[parser.IFunctionContext],
	prevNode parser.IFlowNodeContext,
	name string,
) (types.Type, bool) {
	if prevIDNode := prevNode.Identifier(); prevIDNode != nil {
		return identifierUpstreamType(ctx, prevIDNode)
	}
	if prevExpr := prevNode.Expression(); prevExpr != nil {
		return expressionType(ctx, prevExpr), true
	}
	if prevFuncNode := prevNode.Function(); prevFuncNode != nil {
		return funcUpstreamType(ctx, prevFuncNode, name)
	}
	return types.Type{}, false
}

func identifierUpstreamType(
	ctx context.Context[parser.IFunctionContext],
	prevIDNode parser.IIdentifierContext,
) (types.Type, bool) {
	idName := parser.IdentifierName(prevIDNode).String()
	// The identifier's own node reports what resolving its name finds.
	idSym, err := ctx.Scope.ResolveName(ctx, parser.IdentifierName(prevIDNode))
	if err != nil {
		return types.Type{}, false
	}
	if t, ok := identifierOutputType(ctx, prevIDNode, idSym); ok {
		return t, true
	}
	if idSym.Kind != symbol.KindChannel && !isChanVariable(idSym) {
		ctx.Diagnostics.Add(
			codes.ChannelExpected.Atf(prevIDNode, "%s is not a channel", idName),
		)
		return types.Type{}, false
	}
	ctx.Diagnostics.Add(
		codes.ChannelExpected.Atf(ctx.AST, "%s is not a valid channel", idName),
	)
	return types.Type{}, false
}

// identifierOutputType returns the value type that sym, the name at the flow node id,
// sends to the next node. It returns false when sym sends no value.
func identifierOutputType[T antlr.ParserRuleContext](
	ctx context.Context[T],
	id parser.IIdentifierContext,
	sym *symbol.Symbol,
) (types.Type, bool) {
	switch {
	case isFloatConstant(sym):
		return constantType(ctx, id, sym), true
	// A register-backed value variable feeds its current value.
	case sym.IsLiteral():
		return sym.Type, true
	case sym.IsSequenceInput() && sym.Type.Kind != types.KindChan:
		return sym.Type, true
	case (sym.Kind == symbol.KindChannel || isChanVariable(sym)) &&
		sym.Type.Kind == types.KindChan:
		return sym.Type.Unwrap(), true
	default:
		return types.Type{}, false
	}
}

// isChanVariable reports whether sym is a variable or a parameter that holds a channel.
func isChanVariable(sym *symbol.Symbol) bool {
	return (sym.Kind == symbol.KindVariable || sym.IsSequenceInput()) &&
		sym.Type.Kind == types.KindChan
}

func funcUpstreamType(
	ctx context.Context[parser.IFunctionContext],
	prevFuncNode parser.IFunctionContext,
	name string,
) (types.Type, bool) {
	if isFedByRoutingTable(ctx) {
		return types.Type{}, false
	}
	prevFuncType, prevFuncName := lookupFunc(ctx, prevFuncNode)
	if prevFuncType == nil {
		return types.Type{}, false
	}
	prevFreshType := types.Freshen(
		prevFuncType.Type,
		freshenKey(prevFuncNode, prevFuncName),
	)
	prevOutputType := resolveFuncOutput(ctx, prevFreshType, prevFuncName,
		"'"+name+"' expects an input parameter")
	if !prevOutputType.IsValid() {
		return types.Type{}, false
	}
	return prevOutputType, true
}

// isFedByRoutingTable reports whether ctx's func node is the first func after a
// routing table, whose entries bind its inputs.
func isFedByRoutingTable(ctx context.Context[parser.IFunctionContext]) bool {
	parent := ctx.AST.GetParent()
	if parent == nil {
		return false
	}
	grandparent := parent.GetParent()
	if grandparent == nil {
		return false
	}
	flowStmt, ok := grandparent.(parser.IFlowStatementContext)
	if !ok {
		return false
	}
	sawTable := false
	for _, child := range flowStmt.GetChildren() {
		if _, ok := child.(parser.IRoutingTableContext); ok {
			sawTable = true
			continue
		}
		flowNode, ok := child.(parser.IFlowNodeContext)
		if !ok {
			continue
		}
		if sawTable {
			if fn := flowNode.Function(); fn != nil {
				return fn == ctx.AST
			}
		}
	}
	return false
}

// consultTrigger type-checks an upstream wire's value against funcType's trigger
// param; a param also bound at the call site is a conflict.
func consultTrigger[T antlr.ParserRuleContext](
	ctx context.Context[T],
	funcType *symbol.Symbol,
	callSig types.Type,
	name string,
	upstreamType types.Type,
	suppliedAtCallSite set.Set[string],
) {
	target := funcType.Trigger.Target
	switch {
	case target == "":
		// TriggerOnly: the wire is pure activation; do not type-check its value.
	case suppliedAtCallSite.Contains(target):
		ctx.Diagnostics.Add(codes.TriggerBinding.Atf(
			ctx.AST,
			"parameter '%s' of func '%s' is bound by both a call-site argument and an upstream wire",
			target,
			name,
		))
	default:
		targetParam, ok := callSig.Inputs.Get(target)
		if !ok {
			ctx.Diagnostics.Add(codes.TriggerBinding.Atf(
				ctx.AST,
				"func '%s' declares trigger target '%s' but has no such parameter",
				name,
				target,
			))
			return
		}
		mismatch := codes.TypeMismatch.Atf(
			ctx.AST,
			"upstream value type %s does not match func '%s' trigger parameter '%s' type %s",
			upstreamType,
			name,
			target,
			targetParam.Type,
		)
		// A constraint lets a number take a series, as in `s + 1`, so it cannot reject
		// a series for a generic parameter.
		if gives := upstreamType.Kind == types.KindSeries; upstreamType.IsValid() &&
			gives != (targetParam.Type.Kind == types.KindSeries) {
			note := "the edge gives one value at a time, not a series"
			if gives {
				note = "the function gets the whole series, not one item at a time"
			}
			ctx.Diagnostics.Add(mismatch.WithNote(note))
			return
		}
		if err := atypes.Check(ctx.Constraints, targetParam.Type, upstreamType, ctx.AST,
			"upstream connection to func '"+name+"'"); err != nil {
			d := mismatch
			var hinted diagnostics.HintProvider
			if errors.As(err, &hinted) && hinted.GetHint() != "" {
				d.Notes = append(
					d.Notes,
					protocol.DiagnosticRelatedInformation{Message: hinted.GetHint()},
				)
			}
			ctx.Diagnostics.Add(d)
		}
	}
}

func isFloatConstant(sym *symbol.Symbol) bool {
	_, ok := sym.DefaultValue.(float64)
	return sym.Kind == symbol.KindConstant && ok
}

// constantType returns the type of the module constant sym at flow node id, giving
// each use its own type variable so it takes the type of the node it feeds.
func constantType[T antlr.ParserRuleContext](
	ctx context.Context[T],
	id parser.IIdentifierContext,
	sym *symbol.Symbol,
) types.Type {
	if t, ok := ctx.TypeMap[id]; ok {
		return t
	}
	t := types.Freshen(sym.Type, ctx.ScopedKey("const", id))
	ctx.Constraints.AddVariable(t)
	ctx.TypeMap[id] = t
	return t
}

// analyzeIdentifier analyzes a name that output prevOutput of prevNode feeds.
func analyzeIdentifier(
	ctx context.Context[parser.IIdentifierContext],
	prevNode parser.IFlowNodeContext,
	prevOutput string,
	isLastNode bool,
) {
	name := parser.IdentifierName(ctx.AST).String()
	sym, err := ctx.ResolveName(parser.IdentifierName(ctx.AST))
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return
	}
	if d, ok := partialStart(ctx, ctx.AST, parser.IdentifierName(ctx.AST)); ok {
		ctx.Diagnostics.Add(d)
		return
	}
	if ctx.RejectStruct(sym, name) {
		return
	}

	// A module constant sends its value, as a compile-time variable does.
	if isFloatConstant(sym) && !isLastNode {
		constantType(ctx, ctx.AST, sym)
		return
	}
	if sym.IsTemplate() {
		ctx.Diagnostics.Add(bareTemplate(ctx, prevNode, sym, name))
		return
	}
	if prevNode != nil &&
		!checkGoTo(ctx, ctx.AST, parser.IdentifierName(ctx.AST), sym) {
		return
	}
	// The flow starts the copy of a body that sym names. It writes no variable.
	if sym.NamesBodyCopy() && prevNode != nil {
		return
	}
	if sym.IsBodyInput() {
		// After an arrow, the flow goes to what the call passes to the parameter.
		if prevNode == nil {
			ctx.Diagnostics.Add(
				codes.ChannelExpected.Atf(ctx.AST, "%s is not a channel", name),
			)
		}
		return
	}
	// Any other symbol would lower to a read or write of a channel that does not exist.
	if !isFlowNode(sym) {
		ctx.Diagnostics.Add(notFlowNode(ctx.AST, sym, name))
		return
	}
	if !atypes.CheckChannel(ctx, sym) || rejectChanSeries(ctx, ctx.AST, sym, name) {
		return
	}
	if prevNode != nil && !checkFlowTarget(ctx, sym, name) {
		return
	}

	if isLastNode && prevNode != nil {
		analyzeFlowEnd(ctx, prevNode, prevOutput, sym, name)
	}
}

// analyzeFlowEnd analyzes the write of output prevOutput of prevNode to sym, the last
// node of a flow. It does nothing when a flow cannot write sym.
func analyzeFlowEnd(
	ctx context.Context[parser.IIdentifierContext],
	prevNode parser.IFlowNodeContext,
	prevOutput string,
	sym *symbol.Symbol,
	name string,
) {
	if sym.Kind != symbol.KindChannel && !sym.IsValueVariable() &&
		!sym.IsSequenceInput() {
		return
	}
	if !atypes.CheckWritable(ctx, sym) {
		return
	}
	checkFlowSink(ctx, prevNode, prevOutput, sym, name)
}

// bareTemplate returns the diagnostic of a node that prevNode feeds and that names the
// template sym with no call.
func bareTemplate(
	ctx context.Context[parser.IIdentifierContext],
	prevNode parser.IFlowNodeContext,
	sym *symbol.Symbol,
	name string,
) diagnostics.Diagnostic {
	if holder := enclosingBody(ctx.Scope); holder != nil && prevNode != nil {
		return goToNeedsCall(ctx.AST, name, holder, sym)
	}
	return needsCall(ctx.AST, name)
}

// isFlowNode reports whether the name of sym can be a node of a flow.
func isFlowNode(sym *symbol.Symbol) bool {
	return sym.Kind == symbol.KindChannel || sym.Kind == symbol.KindStage ||
		sym.Kind == symbol.KindSequence || sym.Kind == symbol.KindVariable ||
		sym.Kind == symbol.KindStatefulVariable || sym.IsSequenceInput()
}

// rejectChanSeries reports whether sym, which the flow at ast names, is a parameter or
// a variable of a chan series, and adds an error when it is. A flow already takes each
// sample, so only a function reads and writes the samples of a cycle as a series.
func rejectChanSeries[T antlr.ParserRuleContext](
	ctx context.Context[T],
	ast antlr.ParserRuleContext,
	sym *symbol.Symbol,
	name string,
) bool {
	if !sym.IsSequenceInput() && sym.SourceID == nil ||
		sym.Type.Kind != types.KindChan || sym.Type.Unwrap().Kind != types.KindSeries {
		return false
	}
	ctx.Diagnostics.Add(codes.TypeMismatch.Atf(ast,
		"a flow cannot use '%s' of type %s", name, sym.Type,
	).WithNote("pass it to a function, or declare it as " +
		types.Chan(sym.Type.Unwrap().Unwrap()).String()))
	return true
}

// notFlowNode returns the diagnostic of the name of sym, which is neither a channel nor
// a body, as a node of a flow.
func notFlowNode(
	id parser.IIdentifierContext,
	sym *symbol.Symbol,
	name string,
) diagnostics.Diagnostic {
	d := codes.ChannelExpected.Atf(id, "%s is not a channel", name)
	if sym.Kind == symbol.KindFunction {
		call := id.GetText() + "()"
		d = d.WithNote("use "+name+"() to instantiate the function").
			WithEdits("Change to `"+call+"`", formatter.Replace(id, call))
	}
	return d
}

// checkFlowTarget reports whether a flow can write to sym, and says why when it cannot.
// It marks a value variable that the flow writes as reassigned.
func checkFlowTarget(
	ctx context.Context[parser.IIdentifierContext],
	sym *symbol.Symbol,
	name string,
) bool {
	if sym.IsReactive() {
		ctx.Diagnostics.Add(codes.ReadOnlyWrite.Atf(ctx.AST,
			"cannot write to channel-read variable %s; it is read-only", name))
		return false
	}
	if (sym.Kind == symbol.KindVariable || sym.Kind == symbol.KindStatefulVariable) &&
		sym.Type.Kind != types.KindChan {
		if ctx.RejectTopLevel(sym, name) {
			return false
		}
		sym.Reassigned = true
	}
	if sym.IsSequenceInput() && sym.Type.Kind != types.KindChan {
		ctx.Diagnostics.Add(codes.AssignmentTarget.Atf(ctx.AST,
			"cannot reassign parameter '%s'", name))
		return false
	}
	return true
}

// checkFlowUnits checks the unit of source, the type of the value that flows from
// prevNode, against the unit of sym. converts is true when the write converts the
// value. ok is false when it reports an error.
func checkFlowUnits(
	ctx context.Context[parser.IIdentifierContext],
	prevNode parser.IFlowNodeContext,
	source types.Type,
	sym *symbol.Symbol,
	name string,
) (converts, ok bool) {
	target := sym.Type.Unwrap()
	isVariable := sym.IsValueVariable()
	// A channel and its value go together when one of them has no unit.
	if !isVariable && (source.Unwrap().Unit == nil || target.Unit == nil) {
		return false, true
	}
	write := expression.Write{
		AST:           ctx.AST,
		Expr:          prevNode.Expression(),
		Value:         prevNode.Identifier(),
		Source:        source,
		Target:        target,
		Subject:       "'" + name + "'",
		SameDimension: !isVariable,
	}
	// A fix cannot change a declaration in another module.
	if sym.Root() == ctx.Scope.Root() {
		write.Declaration = sym.AST
	}
	if converts, ok = expression.CheckUnits(ctx, write); !ok {
		return false, false
	}
	if converts && source.Kind == types.KindSeries {
		ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
			ctx.AST, "cannot write %s to '%s' (%s)",
			source, name, sym.Type.UnwrapChan(),
		).WithNote("give the series in " + target.Unwrap().Unit.Name))
		return false, false
	}
	return converts, true
}

// checkFlowSink type-checks the value flowing from prevNode against the channel or
// value variable sym it writes to.
func checkFlowSink(
	ctx context.Context[parser.IIdentifierContext],
	prevNode parser.IFlowNodeContext,
	prevOutput string,
	sym *symbol.Symbol,
	name string,
) {
	srcType, srcDesc := flowSourceType(ctx, prevNode, prevOutput)
	chanValueType := sym.Type.Unwrap()
	source := ctx.Constraints.ApplySubstitutions(srcType)
	isVariable := sym.IsValueVariable()
	converts, ok := checkFlowUnits(ctx, prevNode, source, sym, name)
	if !ok {
		return
	}
	if !srcType.IsValid() {
		return
	}
	// A write of a series to a channel writes each of its elements.
	if srcType.Kind == types.KindSeries && !sym.IsValueVariable() &&
		chanValueType.Kind != types.KindSeries {
		srcType = srcType.Unwrap()
	}
	// A literal takes the type of the variable it is written to.
	expected, actual, check := srcType, chanValueType, atypes.Check
	if isVariable {
		expected, actual = chanValueType, srcType
	}
	if converts {
		check = atypes.CheckConverted
		// The lowering converts from this type. The type of a generic block's own node
		// is not known until every node has a type.
		ctx.TypeMap[ctx.AST] = source.Unwrap()
	}
	err := check(
		ctx.Constraints,
		expected,
		actual,
		ctx.AST,
		"flow to channel sink",
	)
	// The type of an untyped variable is a constraint, and a constraint takes a series.
	isSeries := srcType.Kind == types.KindSeries
	if err != nil || isSeries != (chanValueType.Kind == types.KindSeries) {
		ctx.Diagnostics.Add(
			codes.TypeMismatch.Atf(
				ctx.AST,
				"%s does not match channel %s value type %s",
				srcDesc,
				name,
				chanValueType,
			),
		)
	}
}

// flowSourceType returns the value type flowing out of prevNode into a channel
// sink, with a source descriptor for diagnostics; invalid type if unresolvable.
func flowSourceType[T antlr.ParserRuleContext](
	ctx context.Context[T],
	prevNode parser.IFlowNodeContext,
	output string,
) (types.Type, string) {
	if prevExpr := prevNode.Expression(); prevExpr != nil {
		exprType := expressionType(ctx, prevExpr)
		return exprType, fmt.Sprintf("expression type %s", exprType)
	}
	if prevID := prevNode.Identifier(); prevID != nil {
		srcName := parser.IdentifierName(prevID).String()
		srcSym, err := ctx.Scope.ResolveName(ctx, parser.IdentifierName(prevID))
		if err != nil {
			return types.Type{}, ""
		}
		if isFloatConstant(srcSym) {
			t := constantType(ctx, prevID, srcSym)
			return t, fmt.Sprintf("%s value type %s", srcName, t)
		}
		srcValueType := srcSym.Type.Unwrap()
		return srcValueType, fmt.Sprintf("%s value type %s", srcName, srcValueType)
	}
	if prevFn := prevNode.Function(); prevFn != nil {
		// Resolve through Scope, not ctx: the call node already resolved this name, and
		// resolving it again would duplicate deprecation warnings.
		head, tail := parser.FunctionNameParts(prevFn)
		fnName := parser.FunctionName(prevFn)
		fnSym, err := ctx.Scope.ResolveCallee(ctx, head, tail)
		if err != nil || fnSym.Kind != symbol.KindFunction {
			return types.Type{}, ""
		}
		// Same key as parseFunction, so the sink check binds this call's own variable.
		fresh := types.Freshen(fnSym.Type, freshenKey(prevFn, fnName))
		if out, ok := fresh.Outputs.Get(output); ok {
			return out.Type, fmt.Sprintf(
				"func %s output type %s",
				fnName,
				ctx.Constraints.ApplySubstitutions(out.Type),
			)
		}
	}
	return types.Type{}, ""
}

func resolveFunc[T antlr.ParserRuleContext](
	ctx context.Context[T],
	fn parser.IFunctionContext,
) (*symbol.Symbol, string) {
	head, tail := parser.FunctionNameParts(fn)
	name := head
	if tail != "" {
		name = head + "." + tail
	}
	if reportMemberCall(ctx, ctx.AST, parser.Name{Head: head, Tail: tail}) {
		return nil, name
	}
	sym, err := ctx.ResolveCallee(head, tail)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return nil, name
	}
	if sym.Kind != symbol.KindFunction {
		ctx.Diagnostics.Add(NotCallable(ctx.AST, sym, name))
		return nil, name
	}
	return sym, name
}

// lookupFunc returns the func that fn calls and its name, or nil when fn calls no func.
// fn's own analysis reports its callee, so lookupFunc reports only a stage or sequence
// call, which is valid on its own but cannot feed the next node.
func lookupFunc[T antlr.ParserRuleContext](
	ctx context.Context[T],
	fn parser.IFunctionContext,
) (*symbol.Symbol, string) {
	head, tail := parser.FunctionNameParts(fn)
	name := parser.FunctionName(fn)
	sym, err := ctx.Scope.ResolveCallee(ctx, head, tail)
	if err != nil {
		return nil, name
	}
	if sym.Kind == symbol.KindStage || sym.Kind == symbol.KindSequence {
		ctx.Diagnostics.Add(
			codes.NotCallable.Atf(ctx.AST, "%s is not a function", name),
		)
	}
	if sym.Kind != symbol.KindFunction {
		return nil, name
	}
	return sym, name
}

// resolveFuncOutput returns fn's default output type for chained use, emitting
// a diagnostic when fn has named outputs or no return value. downstreamDesc
// is embedded in the no-return message to describe the unsatisfied consumer.
func resolveFuncOutput[T antlr.ParserRuleContext](
	ctx context.Context[T],
	fnType types.Type,
	fnName string,
	downstreamDesc string,
) types.Type {
	if out, ok := fnType.Outputs.Get(ir.DefaultOutputParam); ok {
		return out.Type
	}
	if len(fnType.Outputs) > 0 {
		ctx.Diagnostics.Add(codes.FlowConnection.Atf(ctx.AST,
			"func '%s' has named outputs and requires a routing table",
			fnName))
	} else {
		ctx.Diagnostics.Add(codes.FlowConnection.Atf(ctx.AST,
			"func '%s' has no return value but %s",
			fnName, downstreamDesc))
	}
	return types.Type{}
}

// inputArguments analyzes each argument of a flow function node of type fnType and
// returns them. trigger is the parameter that positional arguments skip.
func inputArguments[T antlr.ParserRuleContext](
	ctx context.Context[T],
	fn parser.IFunctionContext,
	noun, fnName string,
	fnType types.Type,
	trigger string,
) (types.Type, []symbol.Argument) {
	fnType, args := structs.Expand(
		ctx, noun, fnName, fnType, symbol.FunctionArguments(fn), trigger,
	)
	positional := fnType.Inputs.Positional(trigger)
	for _, arg := range args {
		name := arg.Name
		if name == "" && arg.Index < len(positional) {
			name = positional[arg.Index].Name
		}
		// An argument that names a stage or a sequence is no value expression.
		if param, ok := fnType.Inputs.Get(name); ok && isBodyType(param.Type) {
			continue
		}
		argCtx := ctx.Child(arg.Expr)
		argCtx.KeyOnly = parser.ExpressionName(arg.Expr).Head != "" &&
			atypes.KeyOnly(fnType, name)
		expression.Analyze(argCtx)
	}
	return fnType, args
}

// suppliedNames returns the set of param names bound by args, resolving positional
// args over the non-trigger params (accounting for the trigger).
func suppliedNames(
	args []symbol.Argument,
	fnType types.Type,
	trigger string,
) set.Set[string] {
	supplied := set.New[string]()
	positional := fnType.Inputs.Positional(trigger)
	for _, arg := range args {
		if arg.Name != "" {
			supplied.Add(arg.Name)
		} else if arg.Index < len(positional) {
			supplied.Add(positional[arg.Index].Name)
		}
	}
	return supplied
}

func analyzeRoutingTable(ctx context.Context[parser.IRoutingTableContext]) {
	flowStmt, ok := ctx.AST.GetParent().(parser.IFlowStatementContext)
	if !ok {
		ctx.Diagnostics.Add(codes.RoutingTable.Atf(
			ctx.AST,
			"routing table must be part of a flow statement",
		))
		return
	}

	tables := flowStmt.AllRoutingTable()

	if len(tables) != 1 || tables[0] != ctx.AST {
		ctx.Diagnostics.Add(codes.RoutingTable.Atf(
			ctx.AST,
			"unexpected routing table configuration",
		))
		return
	}

	var nodesBefore, nodesAfter []parser.IFlowNodeContext
	foundRoutingTable := false

	for _, child := range flowStmt.GetChildren() {
		if rt, ok := child.(parser.IRoutingTableContext); ok && rt == ctx.AST {
			foundRoutingTable = true
			continue
		}
		if flowNode, ok := child.(parser.IFlowNodeContext); ok {
			if foundRoutingTable {
				nodesAfter = append(nodesAfter, flowNode)
			} else {
				nodesBefore = append(nodesBefore, flowNode)
			}
		}
	}

	for _, entry := range ctx.AST.AllRoutingEntry() {
		rejectTransitionIntoBranch(ctx.Child(entry))
		rejectArrowIntoBody(ctx.Child(entry))
	}

	switch {
	case len(nodesBefore) == 0 && len(nodesAfter) > 0:
		analyzeInputRoutingTable(ctx, nodesAfter)
	case len(nodesBefore) > 0:
		analyzeOutputRoutingTable(ctx, nodesBefore, nodesAfter)
	default:
		ctx.Diagnostics.Add(
			codes.RoutingTable.Atf(
				ctx.AST,
				"routing table must have associated flow nodes",
			),
		)
	}
	// An entry's types are known once the table's flow nodes are analyzed.
	for _, entry := range ctx.AST.AllRoutingEntry() {
		warnTruthyTransitions(ctx.Child(entry))
	}
}

func analyzeOutputRoutingTable(
	ctx context.Context[parser.IRoutingTableContext],
	nodesBefore []parser.IFlowNodeContext,
	nodesAfter []parser.IFlowNodeContext,
) {
	var prevNode parser.IFlowNodeContext
	for _, n := range slices.Backward(nodesBefore) {
		if n.Function() != nil {
			prevNode = n
			break
		}
	}
	if prevNode == nil {
		ctx.Diagnostics.Add(
			codes.RoutingTable.Atf(
				ctx.AST,
				"output routing table must follow a func invocation",
			),
		)
		return
	}
	fnType, fnName := lookupFunc(ctx, prevNode.Function())
	if fnType == nil {
		return
	}
	if !hasNamedOutputs(fnType.Type) {
		ctx.Diagnostics.Add(
			codes.RoutingTable.Atf(
				ctx.AST,
				"func '%s' does not have named outputs, cannot use routing table",
				fnName,
			),
		)
		return
	}
	nextFunc, nextFuncType := resolveNextFunc(ctx, nodesAfter)
	for _, entry := range ctx.AST.AllRoutingEntry() {
		analyzeOutputRoutingEntry(
			ctx, entry, prevNode, fnType, fnName, nextFunc, nextFuncType,
		)
	}
}

func hasNamedOutputs(t types.Type) bool {
	_, hasDefaultOutput := t.Outputs.Get(ir.DefaultOutputParam)
	return len(t.Outputs) > 1 || (len(t.Outputs) == 1 && !hasDefaultOutput)
}

// resolveNextFunc returns the first func in nodes and its type. The type is invalid
// when the func does not resolve.
func resolveNextFunc(
	ctx context.Context[parser.IRoutingTableContext],
	nodes []parser.IFlowNodeContext,
) (parser.IFunctionContext, types.Type) {
	for _, node := range nodes {
		fn := node.Function()
		if fn == nil {
			continue
		}
		head, tail := parser.FunctionNameParts(fn)
		scope, err := ctx.Scope.ResolveCallee(ctx, head, tail)
		if err == nil && scope.Kind == symbol.KindFunction {
			return fn, scope.Type
		}
		return fn, types.Type{}
	}
	return nil, types.Type{}
}

func analyzeOutputRoutingEntry(
	ctx context.Context[parser.IRoutingTableContext],
	entry parser.IRoutingEntryContext,
	prevNode parser.IFlowNodeContext,
	fnType *symbol.Symbol,
	fnName string,
	nextFunc parser.IFunctionContext,
	nextFuncType types.Type,
) {
	outputName := entry.RoutingKey().GetText()
	if _, exists := fnType.Type.Outputs.Get(outputName); !exists {
		ctx.Diagnostics.Add(
			codes.RoutingName.Atf(entry, "func '%s' does not have output '%s'", fnName,
				outputName,
			),
		)
		return
	}
	targetParamName, ok := entryTargetParam(ctx, entry, nextFunc, nextFuncType)
	if !ok {
		return
	}
	flowNodes := entry.AllFlowNode()
	if len(flowNodes) == 0 {
		return
	}
	if len(flowNodes) != 1 || targetParamName != "" || isBodyInPlace(flowNodes[0]) {
		analyzeRoutingEntryChain(
			ctx, flowNodes, prevNode, outputName, nextFuncType, targetParamName,
		)
		return
	}
	// A bare value has no target to receive it.
	if flowNodes[0].Expression() != nil {
		ctx.Diagnostics.Add(
			codes.RoutingTable.Atf(
				entry,
				"routing entry must be a full statement, e.g. '%s: true => next' "+
					"to transition or '%s: false -> some_chan' to send false",
				outputName,
				outputName,
			),
		)
		return
	}
	analyzeBareRoutingTarget(ctx.Child(flowNodes[0]), prevNode, outputName)
}

// analyzeBareRoutingTarget analyzes a routing entry that is only a target.
func analyzeBareRoutingTarget(
	ctx context.Context[parser.IFlowNodeContext],
	prevNode parser.IFlowNodeContext,
	output string,
) {
	if id := ctx.AST.Identifier(); id != nil {
		analyzeIdentifier(ctx.Child(id), prevNode, output, true)
		return
	}
	sourceType, _ := flowSourceType(ctx, prevNode, output)
	analyzeRoutingTargetWithParam(ctx, prevNode, false, sourceType, types.Type{}, nil)
}

// entryTargetParam returns the entry's `: param` target, or "" if it has none. It
// returns false after reporting a target the func after the table cannot take.
//
// SY-5483: the `: param` suffix is unsupported. The lowering never wires the func
// after the table, so these checks only shape the diagnostics.
func entryTargetParam(
	ctx context.Context[parser.IRoutingTableContext],
	entry parser.IRoutingEntryContext,
	nextFunc parser.IFunctionContext,
	nextFuncType types.Type,
) (string, bool) {
	if entry.IDENTIFIER() == nil {
		return "", true
	}
	targetParamName := entry.IDENTIFIER().GetText()
	if nextFunc == nil {
		ctx.Diagnostics.Add(
			codes.RoutingTable.Atf(
				entry,
				"parameter mapping requires a func after the routing table",
			),
		)
		return "", false
	}
	if _, exists := nextFuncType.Inputs.Get(targetParamName); !exists {
		ctx.Diagnostics.Add(
			codes.RoutingName.Atf(
				entry,
				"func '%s' does not have parameter '%s'",
				parser.FunctionName(nextFunc),
				targetParamName,
			),
		)
		return "", false
	}
	return targetParamName, true
}

// analyzeRoutingEntryChain analyzes the flow nodes of one routing entry. The first
// node is the head of the entry's flow statement and feeds the rest of the chain. The
// output named output of prevNode feeds a head func with a free trigger.
func analyzeRoutingEntryChain(
	ctx context.Context[parser.IRoutingTableContext],
	flowNodes []parser.IFlowNodeContext,
	prevNode parser.IFlowNodeContext,
	output string,
	nextFuncType types.Type,
	targetParamName string,
) {
	var nodeSourceType types.Type
	for i, flowNode := range flowNodes {
		isLastNode := i == len(flowNodes)-1
		child := ctx.Child(flowNode)
		if i == 0 {
			if !isLastNode && hasFreeTrigger(child) {
				analyzeBareRoutingTarget(child, prevNode, output)
			} else {
				analyzeNode(child, nil, false)
			}
			if isLastNode {
				checkEntryHeadParamMapping(child, nextFuncType, targetParamName)
			} else {
				nodeSourceType = inferFlowNodeOutputType(child)
			}
			continue
		}
		var targetParam *string
		if isLastNode && targetParamName != "" {
			targetParam = &targetParamName
		}
		analyzeRoutingTargetWithParam(
			child,
			flowNodes[i-1],
			isLastNode,
			nodeSourceType,
			nextFuncType,
			targetParam,
		)
		if !isLastNode {
			nodeSourceType = inferFlowNodeOutputType(child)
		}
	}
}

// hasFreeTrigger reports whether node is a func call that does not bind its trigger.
func hasFreeTrigger(ctx context.Context[parser.IFlowNodeContext]) bool {
	fn := ctx.AST.Function()
	if fn == nil {
		return false
	}
	head, tail := parser.FunctionNameParts(fn)
	sym, err := ctx.Scope.ResolveCallee(ctx, head, tail)
	if err != nil || sym.Kind != symbol.KindFunction || sym.Trigger.Target == "" {
		return false
	}
	args := symbol.FunctionArguments(fn)
	return !suppliedNames(args, sym.Type, sym.Trigger.Target).Contains(
		sym.Trigger.Target,
	)
}

// isBodyInPlace reports whether the flow node is a stage or sequence that runs in
// place, which is a self-contained routing target.
func isBodyInPlace(node parser.IFlowNodeContext) bool {
	return node.StageDeclaration() != nil || node.SequenceDeclaration() != nil
}

// checkEntryHeadParamMapping type-checks a single-node routing entry's head
// against the parameter it maps to on the func after the table.
func checkEntryHeadParamMapping(
	ctx context.Context[parser.IFlowNodeContext],
	nextFuncType types.Type,
	targetParamName string,
) {
	if targetParamName == "" {
		return
	}
	param, exists := nextFuncType.Inputs.Get(targetParamName)
	if !exists {
		return
	}
	headType := inferFlowNodeOutputType(ctx)
	if err := atypes.Check(ctx.Constraints, headType, param.Type, ctx.AST,
		"routing table parameter mapping"); err != nil {
		ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
			ctx.AST,
			"type mismatch: output type %s does not match target parameter %s type %s",
			headType,
			targetParamName,
			param.Type,
		))
	}
}

// SY-5483: input tables are unsupported. The lowering rejects every one, so this
// only shapes the diagnostics.
func analyzeInputRoutingTable(
	ctx context.Context[parser.IRoutingTableContext],
	nodes []parser.IFlowNodeContext,
) {
	var nextFunc parser.IFunctionContext
	for i := range nodes {
		if fn := nodes[i].Function(); fn != nil {
			nextFunc = fn
			break
		}
	}

	if nextFunc == nil {
		ctx.Diagnostics.Add(
			codes.RoutingTable.Atf(
				ctx.AST,
				"input routing table must precede a func invocation",
			),
		)
		return
	}

	fnType, fnName := lookupFunc(ctx, nextFunc)
	if fnType == nil {
		return
	}

	for _, entry := range ctx.AST.AllRoutingEntry() {
		analyzeInputRoutingEntry(ctx.Child(entry), fnType, fnName)
	}
}

func analyzeInputRoutingEntry(
	ctx context.Context[parser.IRoutingEntryContext],
	fnType *symbol.Symbol,
	fnName string,
) {
	flowNodes := ctx.AST.AllFlowNode()
	if len(flowNodes) == 0 {
		ctx.Diagnostics.Add(
			codes.RoutingTable.Atf(
				ctx.AST,
				"routing entry must have at least one target",
			),
		)
		return
	}

	lastNode := flowNodes[len(flowNodes)-1]
	if lastNode.Identifier() == nil ||
		parser.IdentifierName(lastNode.Identifier()).Quoted {
		ctx.Diagnostics.Add(codes.RoutingTable.Atf(
			lastNode,
			"last element in input routing entry must be a parameter name (identifier)",
		))
		return
	}

	paramName := parser.IdentifierName(lastNode.Identifier()).String()

	if !fnType.Type.Inputs.Has(paramName) {
		ctx.Diagnostics.Add(codes.RoutingName.Atf(
			lastNode,
			"func '%s' does not have parameter '%s'",
			fnName,
			paramName,
		))
		return
	}

	// SY-3176: nothing checks the output type of the chain against the parameter yet.
	for i := range len(flowNodes) - 1 {
		analyzeNode(ctx.Child(flowNodes[i]), nil, false)
	}
}

func analyzeRoutingTargetWithParam(
	ctx context.Context[parser.IFlowNodeContext],
	prevNode parser.IFlowNodeContext,
	isLastNode bool,
	sourceType types.Type,
	nextFuncType types.Type,
	targetParam *string,
) {
	if fn := ctx.AST.Function(); fn != nil {
		analyzeRoutingTargetFunc(ctx, fn, sourceType, nextFuncType, targetParam)
	} else if idNode := ctx.AST.Identifier(); idNode != nil {
		analyzeIdentifier(
			ctx.Child(idNode),
			prevNode,
			ir.DefaultOutputParam,
			isLastNode,
		)
	} else if expr := ctx.AST.Expression(); expr != nil {
		analyzeNodeExpression(ctx, expr)
	}
}

// analyzeRoutingTargetFunc analyzes fn, the func of ctx, which a value of sourceType
// feeds. targetParam is the input of nextFuncType that fn feeds, or nil.
func analyzeRoutingTargetFunc(
	ctx context.Context[parser.IFlowNodeContext],
	fn parser.IFunctionContext,
	sourceType types.Type,
	nextFuncType types.Type,
	targetParam *string,
) {
	if path := ctx.AST.MemberPath(); path != nil {
		analyzeMemberStart(ctx, fn, path)
	}
	if analyzeBodyCall(ctx.Child(fn)) {
		return
	}
	fnType, fnName := resolveFunc(ctx, fn)
	if fnType == nil {
		return
	}
	if isExpressionCall(fn, fnType) {
		analyzeExpressionCall(ctx.Child(fn), fnType, fnName)
		return
	}

	freshType := types.Freshen(fnType.Type, freshenKey(fn, fnName))
	freshType, args := inputArguments(
		ctx, fn, "func", fnName, freshType, fnType.Trigger.Target,
	)
	AnalyzeComputedArgs(ctx, args, freshType, fnType.Trigger.Target)
	var externallySatisfied []string
	if fnType.Trigger.Target != "" {
		externallySatisfied = append(externallySatisfied, fnType.Trigger.Target)
	}
	expression.AnalyzeCall(
		ctx,
		"func",
		fnName,
		freshType,
		args,
		fnType.AnalyzeArguments,
		fn,
		fnType.Trigger.Target,
		fnType.ReciprocalInput,
		externallySatisfied...,
	)

	if targetParam != nil {
		checkRoutingParam(ctx, fnName, freshType, nextFuncType, *targetParam)
		return
	}
	consultTrigger(
		ctx,
		fnType,
		freshType,
		fnName,
		sourceType,
		suppliedNames(args, freshType, fnType.Trigger.Target),
	)
}

// checkRoutingParam checks the output of the func name, of type fnType, against the
// input targetParam of nextFuncType, when it has that input.
func checkRoutingParam(
	ctx context.Context[parser.IFlowNodeContext],
	name string,
	fnType types.Type,
	nextFuncType types.Type,
	targetParam string,
) {
	var outputType types.Type
	if outType, ok := fnType.Outputs.Get(ir.DefaultOutputParam); ok {
		outputType = outType.Type
	} else if len(fnType.Outputs) > 0 {
		ctx.Diagnostics.Add(codes.FlowConnection.Atf(
			ctx.AST,
			"func '%s' has named outputs and requires explicit output selection",
			name,
		))
		return
	}

	param, exists := nextFuncType.Inputs.Get(targetParam)
	if !exists {
		return
	}
	if err := atypes.Check(ctx.Constraints, outputType, param.Type, ctx.AST,
		"routing table parameter mapping"); err != nil {
		ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
			ctx.AST,
			"type mismatch: func %s output type %s does not match target parameter %s type %s",
			name,
			outputType,
			targetParam,
			param,
		))
	}
}

// analyzeNodeExpression analyzes expr, which is a node of a flow.
func analyzeNodeExpression(
	ctx context.Context[parser.IFlowNodeContext],
	expr parser.IExpressionContext,
) {
	name, call := parser.ExpressionCall(expr)
	if call != nil && reportMemberCall(ctx, expr, name) {
		return
	}
	AnalyzeSingleExpression(ctx.Child(expr))
}

// inferFlowNodeOutputType returns the type a flow node emits to the next node
// in a routing-entry chain.
func inferFlowNodeOutputType(ctx context.Context[parser.IFlowNodeContext]) types.Type {
	if expr := ctx.AST.Expression(); expr != nil {
		return expressionType(ctx, expr)
	}
	if fn := ctx.AST.Function(); fn != nil {
		fnName := parser.FunctionName(fn)
		head, tail := parser.FunctionNameParts(fn)
		sym, err := ctx.Scope.ResolveCallee(ctx, head, tail)
		if err != nil || sym.Kind != symbol.KindFunction {
			return types.Type{}
		}
		fresh := types.Freshen(sym.Type, freshenKey(fn, fnName))
		return resolveFuncOutput(ctx, fresh, fnName,
			"the next node in the chain expects an input")
	}
	if idNode := ctx.AST.Identifier(); idNode != nil {
		sym, err := ctx.Scope.ResolveName(ctx, parser.IdentifierName(idNode))
		if err != nil {
			return types.Type{}
		}
		t, _ := identifierOutputType(ctx, idNode, sym)
		return t
	}
	return types.Type{}
}

// expressionType returns the output type of the node AnalyzeSingleExpression
// registered for expr, or an invalid type if it registered none.
func expressionType[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) types.Type {
	sym, err := ctx.Scope.Root().GetChildByParserRule(expr)
	if err != nil {
		return types.Type{}
	}
	out, _ := sym.Type.Outputs.Get(ir.DefaultOutputParam)
	return out.Type
}
