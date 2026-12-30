// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package statement implements semantic analysis for Arc statements including variable
// declarations, assignments, conditionals, and channel operations.
package statement

import (
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/flow"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"go.lsp.dev/protocol"
)

// AnalyzeBlock validates a block of statements in a new scope.
func AnalyzeBlock(ctx context.Context[parser.IBlockContext]) {
	blockScope, err := ctx.Scope.Add(ctx, symbol.Symbol{
		Kind: symbol.KindBlock,
		AST:  ctx.AST,
	})
	if err != nil {
		panic(err)
	}
	for _, stmt := range ctx.AST.AllStatement() {
		Analyze(ctx.Child(stmt).WithScope(blockScope))
	}
}

// Analyze validates a statement and dispatches to specialized handlers based on
// statement type.
func Analyze(ctx context.Context[parser.IStatementContext]) {
	switch {
	case ctx.AST.VariableDeclaration() != nil:
		if decl := ctx.Child(ctx.AST.VariableDeclaration()); !declareStruct(decl) {
			analyzeVariableDeclaration(decl)
		}
	case ctx.AST.IfStatement() != nil:
		analyzeIfStatement(ctx.Child(ctx.AST.IfStatement()))
	case ctx.AST.ForStatement() != nil:
		analyzeForStatement(ctx.Child(ctx.AST.ForStatement()))
	case ctx.AST.BreakStatement() != nil:
		analyzeBreakStatement(ctx.Child(ctx.AST.BreakStatement()))
	case ctx.AST.ContinueStatement() != nil:
		analyzeContinueStatement(ctx.Child(ctx.AST.ContinueStatement()))
	case ctx.AST.ReturnStatement() != nil:
		analyzeReturnStatement(ctx.Child(ctx.AST.ReturnStatement()))
	case ctx.AST.Assignment() != nil:
		analyzeAssignment(ctx.Child(ctx.AST.Assignment()))
	case ctx.AST.Expression() != nil:
		expression.Analyze(ctx.Child(ctx.AST.Expression()))
	}
}

// AnalyzeVariableDeclaration registers and type-checks a `:=`/`$=` declaration in
// ctx.Scope, letting sequences and stages declare scoped variables.
func AnalyzeVariableDeclaration(
	ctx context.Context[parser.IVariableDeclarationContext],
) {
	if declareStruct(ctx) {
		return
	}
	switch {
	case !declareBodyCopy(ctx):
		analyzeVariableDeclaration(ctx)
		inferVarKind(ctx)
	case parser.InStage(ctx.AST) && DeclaresCopy(ctx):
		ctx.Diagnostics.Add(stageCopy(ctx))
	}
	reportShadowers(ctx)
}

// DeclaresCopy reports whether ctx declares a variable with a call of a stage or
// sequence or with a body in braces. The declaration makes a copy of that body.
func DeclaresCopy(ctx context.Context[parser.IVariableDeclarationContext]) bool {
	local := ctx.AST.LocalVariable()
	if local == nil || local.Type_() != nil {
		return false
	}
	if local.VariableBody() != nil {
		return true
	}
	body, _, call := flow.CopiedBody(ctx, local.Expression())
	return body != nil && call != nil
}

// declaresStep reports whether ctx declares a variable with a call or a body in braces
// in a sequence. The copy that the declaration makes is a step of that sequence.
func declaresStep(ctx context.Context[parser.IVariableDeclarationContext]) bool {
	return parser.InSequence(ctx.AST) && DeclaresCopy(ctx)
}

// stageCopy returns the diagnostic for ctx, a variable of a copy that a stage declares.
func stageCopy(
	ctx context.Context[parser.IVariableDeclarationContext],
) diagnostics.Diagnostic {
	var (
		local = ctx.AST.LocalVariable()
		name  = local.IDENTIFIER().GetText()
		noun  = "sequence"
	)
	if _, ok := parser.VariableBody(ctx.AST).(parser.IStageDeclarationContext); ok {
		noun = "stage"
	}
	use := "the " + noun + " with no variable"
	if expr := local.Expression(); expr != nil {
		body, _, _ := flow.CopiedBody(ctx, expr)
		noun = flow.BodyNoun(body)
		call := parser.GetExpressionText(expr)
		use = "'" + call + "' or 'cond => " + call + "'"
	}
	return codes.AssignmentTarget.Atf(
		local, "a variable in a stage cannot hold a %s", noun,
	).WithNote("to run it in this stage, write " + use + ". To go to it by name, " +
		"declare '" + name + "' at the top level")
}

// DeclareStep declares the variable of ctx if ctx declares a step. A sequence calls it
// for each of its declarations first, so each line of the sequence can name the step.
func DeclareStep(ctx context.Context[parser.IVariableDeclarationContext]) {
	if !declaresStep(ctx) {
		return
	}
	local := ctx.AST.LocalVariable()
	if local.VariableBody() != nil {
		declareBodyVariable(ctx, local)
		return
	}
	body, _, _ := flow.CopiedBody(ctx, local.Expression())
	addBodyCopy(ctx, local, body, nil)
}

// declareBodyCopy declares the variable of ctx if it names a copy of a body.
func declareBodyCopy(ctx context.Context[parser.IVariableDeclarationContext]) bool {
	local := ctx.AST.LocalVariable()
	if local == nil || local.Type_() != nil {
		return false
	}
	// DeclareStep declares the variable of a step.
	step := declaresStep(ctx)
	if local.VariableBody() != nil {
		if !step {
			declareBodyVariable(ctx, local)
		}
		return true
	}
	body := flow.AnalyzeBodyCopy(ctx.Child(local.Expression()))
	origin, member := copyOrigin(ctx, local.Expression(), body)
	if body == nil && origin == nil {
		called, name, call := calledCopy(ctx, local.Expression())
		if called == nil {
			return false
		}
		ctx.Diagnostics.Add(flow.NotCallable(call, called, name.String()))
		origin = called
	}
	if member != "" {
		name := parser.ExpressionName(local.Expression()).String()
		ctx.Diagnostics.Add(codes.AssignmentTarget.Atf(
			local,
			"'%s' cannot name the member '%s'",
			local.IDENTIFIER().GetText(),
			name,
		).WithNote(
			"a variable names a whole stage or sequence. Use " + name + " in the line",
		))
	}
	if !step {
		addBodyCopy(ctx, local, body, origin)
	}
	return true
}

// declareBodyVariable declares the variable of declared, which names the body in it.
func declareBodyVariable(
	ctx context.Context[parser.IVariableDeclarationContext],
	declared parser.ILocalVariableContext,
) {
	decl := parser.VariableBody(ctx.AST)
	if decl.IDENTIFIER() != nil {
		return
	}
	if body, err := ctx.Scope.GetChildByParserRule(decl); err == nil {
		addBodyCopy(ctx, declared, body, nil)
	}
}

// addBodyCopy declares the variable of local, which names body or the copy of origin.
func addBodyCopy[T antlr.ParserRuleContext](
	ctx context.Context[T],
	local parser.ILocalVariableContext,
	body, origin *symbol.Symbol,
) {
	sym := symbol.Symbol{
		Name:   local.IDENTIFIER().GetText(),
		Kind:   symbol.KindVariable,
		AST:    local,
		Origin: origin,
	}
	if origin != nil {
		sym.Type, sym.Target = origin.Type, origin.Target
	} else {
		sym.Type, sym.Target = body.Type, body
	}
	if _, err := ctx.Scope.Add(ctx, sym); err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, local))
	}
}

// calledCopy returns the variable of a copy of a body that expr calls, and the call.
func calledCopy[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) (*symbol.Symbol, parser.Name, parser.IFunctionCallSuffixContext) {
	name, call := parser.ExpressionCall(expr)
	if call == nil {
		return nil, name, nil
	}
	name.Callee = false
	variable, member, err := ctx.Scope.CopyVariable(ctx, name)
	if err != nil || member != "" {
		return nil, name, nil
	}
	return variable, name, call
}

// copyOrigin returns the variable of a copy of a body that starts expr, and the rest.
func copyOrigin[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
	body *symbol.Symbol,
) (*symbol.Symbol, string) {
	name := parser.ExpressionName(expr)
	if body != nil || name.Head == "" {
		return nil, ""
	}
	variable, member, err := ctx.Scope.CopyVariable(ctx, name)
	if err != nil {
		return nil, ""
	}
	if variable == nil {
		// Only a call knows the stage or sequence that a parameter names.
		if param := ctx.Scope.BodyInput(name); param != nil {
			return param, name.Tail
		}
		return nil, ""
	}
	if member == "" {
		return variable, ""
	}
	// A rest that is no stage or sequence of the body can be a channel path.
	sym, err := ctx.Scope.ResolveName(ctx, name, symbol.WithoutUsageTracking)
	if err != nil || (sym.Kind != symbol.KindStage && sym.Kind != symbol.KindSequence) {
		return nil, ""
	}
	return variable, member
}

// reportShadowers reports each nested declaration that reuses the name ctx declares.
func reportShadowers(ctx context.Context[parser.IVariableDeclarationContext]) {
	decl, ok := ctx.AST.GetChild(0).(antlr.ParserRuleContext)
	if !ok {
		return
	}
	sym, err := ctx.Scope.GetChildByParserRule(decl)
	if err != nil {
		return
	}
	for _, shadower := range sym.Shadowers() {
		ctx.Diagnostics.Add(diagnostics.Error(sym.NameConflict(), shadower.AST))
	}
}

// inferVarKind classifies the just-declared value variable from its RHS and
// records the kind on its symbol, registering a channel-read `:=` initializer's flow.
func inferVarKind(ctx context.Context[parser.IVariableDeclarationContext]) {
	var (
		ident string
		expr  parser.IExpressionContext
	)
	stateful := false
	local := ctx.AST.LocalVariable()
	switch {
	case local != nil:
		ident = local.IDENTIFIER().GetText()
		expr = local.Expression()
	case ctx.AST.StatefulVariable() != nil:
		stateful = true
		ident = ctx.AST.StatefulVariable().IDENTIFIER().GetText()
		expr = ctx.AST.StatefulVariable().Expression()
	default:
		return
	}
	sym, err := ctx.Scope.Resolve(ctx, ident)
	if err != nil {
		return
	}
	if stateful {
		bindStatefulInit(ctx, sym, expr)
		return
	}
	// Channel read/write and folded initializers already carry their value.
	if sym.SourceID != nil || sym.Type.Kind == types.KindChan {
		return
	}
	if expr == nil || sym.DefaultValue != nil {
		return
	}
	// A lone name bound to a reactive variable is itself reactive; one bound to a
	// value variable is a computed copy and registers below.
	if n := parser.ExpressionName(expr); n.Head != "" {
		ref, rerr := ctx.Scope.ResolveName(ctx, n)
		if rerr != nil {
			return
		}
		if ref.Kind == symbol.KindStatefulVariable {
			ctx.Diagnostics.Add(codes.StatefulVariable.Atf(ctx.AST,
				"stateful variables cannot be assigned to ':=' variables"))
			return
		}
		if ref.IsReactive() {
			followChannel(ctx, sym, local)
			return
		}
		if !ref.IsValueVariable() && !ref.IsSequenceInput() {
			// A name with no type is an alias of its channel, and is not here.
			if ref.Kind == symbol.KindChannel || ref.Type.Kind == types.KindChan {
				rejectTypedChannelRead(ctx, sym, local)
			}
			return
		}
	}
	// A complex initializer that reads channels is reactive: retype it as a
	// read-only channel. One that reads none is computed once per scope entry.
	if local != nil {
		flow.AnalyzeSingleExpression(ctx.Child(expr))
		flow.BindOutput(ctx, expr, sym.Type)
		if synth, serr := ctx.Scope.Root().GetChildByParserRule(expr); serr == nil &&
			len(synth.Channels.Read) > 0 {
			followChannel(ctx, sym, local)
		}
	}
}

// followChannel retypes sym, the variable of decl, as a read of the channel that its
// value reads. It reports an error when decl has a type.
func followChannel[T antlr.ParserRuleContext](
	ctx context.Context[T],
	sym *symbol.Symbol,
	decl parser.ILocalVariableContext,
) {
	if decl.Type_() != nil {
		rejectTypedChannelRead(ctx, sym, decl)
	}
	sym.Type = types.ReadChan(sym.Type)
}

// rejectTypedChannelRead reports that sym, which decl gives a type, reads a channel.
// The fix removes the type. It adds a cast when the value has a different unit.
func rejectTypedChannelRead[T antlr.ParserRuleContext](
	ctx context.Context[T],
	sym *symbol.Symbol,
	decl parser.ILocalVariableContext,
) {
	if !sym.Type.IsValid() {
		return
	}
	expr := decl.Expression()
	d := codes.LiveValue.Atf(
		decl, "'%s' has the type %s, which cannot follow a channel", sym.Name, sym.Type,
	).WithNote("a variable with no type follows the channel")
	removeType := protocol.TextEdit{Range: protocol.Range{
		Start: diagnostics.TokenStart(decl.Type_().GetStart()),
		End:   diagnostics.TokenStart(decl.DECLARE().GetSymbol()),
	}}
	value := ctx.Constraints.ApplySubstitutions(
		atypes.InferFromExpression(ctx.Child(expr)),
	).UnwrapChan()
	switch {
	case types.Equal(value, sym.Type):
		d = d.WithEdits("Remove the type", removeType)
	case sym.Type.Kind != types.KindSeries:
		start, end := expr.GetStart(), expr.GetStop()
		cast := sym.Type.String() + "(" +
			start.GetInputStream().GetText(start.GetStart(), end.GetStop()) + ")"
		d = d.WithEdits(
			"Change the type to a cast", removeType, formatter.Replace(expr, cast),
		)
	}
	ctx.Diagnostics.Add(d)
}

// bindStatefulInit binds the output of the initializer expr of the stateful variable
// sym, and rejects an initializer that binds a channel.
func bindStatefulInit(
	ctx context.Context[parser.IVariableDeclarationContext],
	sym *symbol.Symbol,
	expr parser.IExpressionContext,
) {
	if expr == nil || sym.DefaultValue != nil {
		return
	}
	if bound, _ := rhsBindsChannel(ctx, expr); bound {
		rejectStatefulChannelInit(ctx.Diagnostics, ctx.AST.StatefulVariable())
		return
	}
	flow.AnalyzeSingleExpression(ctx.Child(expr))
	flow.BindOutput(ctx, expr, sym.Type)
}

// rhsTracksChannel reports whether expr binds a channel or reads one via a
// channel-read expression: the reactive-RHS test.
func rhsTracksChannel[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) bool {
	if expr == nil {
		return false
	}
	if literal.IsConstant(expr) {
		return false
	}
	if bound, bare := rhsBindsChannel(ctx, expr); bare {
		return bound
	}
	// A compound expression that reads one or more channels is channel-read.
	flow.AnalyzeSingleExpression(ctx.Child(expr))
	synth, err := ctx.Scope.Root().GetChildByParserRule(expr)
	return err == nil && len(synth.Channels.Read) > 0
}

// rhsBindsChannel reports whether a bare-identifier expr names a channel,
// channel-read/write, or channel-read variable. bare is false for any other expr.
func rhsBindsChannel[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) (bound, bare bool) {
	n := parser.ExpressionName(expr)
	if n.Head == "" {
		return false, false
	}
	ref, err := ctx.Scope.ResolveName(ctx, n)
	if err != nil {
		return false, true
	}
	return ref.Kind == symbol.KindChannel || ref.Type.Kind == types.KindChan, true
}

const statefulChannelInitMsg = "channels and channel-read expressions cannot be " +
	"assigned to stateful variables"

// CheckStatefulInitializers rejects a `$=` initializer that reads a channel. Run
// it after call-graph channels are propagated so a later-declared callee counts.
func CheckStatefulInitializers[T antlr.ParserRuleContext](ctx context.Context[T]) {
	for _, c := range ctx.Scope.Root().Children() {
		expr, ok := c.AST.(parser.IExpressionContext)
		if !ok || c.Kind != symbol.KindFunction || !synthReadsChannel(ctx, c, expr) {
			continue
		}
		if decl, ok := expr.GetParent().(parser.IStatefulVariableContext); ok {
			rejectStatefulChannelInit(ctx.Diagnostics, decl)
		}
	}
}

func rejectStatefulChannelInit(
	d *diagnostics.Diagnostics,
	decl parser.IStatefulVariableContext,
) {
	d.Add(codes.StatefulVariable.Atf(decl, statefulChannelInitMsg).WithEdits(
		"Change to `:=`",
		formatter.ReplaceToken(decl.STATE_DECLARE().GetSymbol(), ":="),
	))
}

// PromoteChannelReadLocals retypes a computed `:=` local as reactive when its
// initializer reads a channel through a later callee or a reactive local. Run it
// after call channels propagate and before variable reads are lifted.
func PromoteChannelReadLocals[T antlr.ParserRuleContext](ctx context.Context[T]) {
	for changed := true; changed; {
		changed = false
		for _, c := range ctx.Scope.Root().Children() {
			expr, ok := c.AST.(parser.IExpressionContext)
			if !ok || c.Kind != symbol.KindFunction {
				continue
			}
			decl, ok := expr.GetParent().(parser.ILocalVariableContext)
			if !ok {
				continue
			}
			sym, err := c.Resolve(ctx, decl.IDENTIFIER().GetText())
			if err != nil || !sym.IsComputed() || !synthReadsChannel(ctx, c, expr) {
				continue
			}
			followChannel(ctx.WithScope(c), sym, decl)
			changed = true
		}
	}
}

// CheckAssignedReads rejects a new value that reads a channel for a variable that holds
// a plain value, outside a function. Run it after PromoteChannelReadLocals, so a callee
// that a later line declares counts.
func CheckAssignedReads[T antlr.ParserRuleContext](ctx context.Context[T]) {
	for _, c := range ctx.Scope.Root().Children() {
		expr, ok := c.AST.(parser.IExpressionContext)
		if !ok || c.Kind != symbol.KindFunction {
			continue
		}
		assign, ok := expr.GetParent().(parser.IAssignmentContext)
		if !ok || !synthReadsChannel(ctx, c, expr) {
			continue
		}
		sym, err := c.ResolveName(ctx, parser.AssignmentName(assign))
		if err != nil || !sym.Type.IsValid() || sym.Type.Kind == types.KindChan {
			continue
		}
		ctx.Diagnostics.Add(codes.LiveValue.Atf(
			assign, "'%s' holds a value of type %s, which cannot follow a channel",
			sym.Name, ctx.Constraints.ApplySubstitutions(sym.Type),
		).WithNote("to write each new value to '" + sym.Name + "', use a flow: `<value> -> " +
			sym.Name + "`"))
	}
}

// synthReadsChannel reports whether synth's expression reads a channel directly,
// through a callee, or through a reactive local.
func synthReadsChannel[T antlr.ParserRuleContext](
	ctx context.Context[T],
	synth *symbol.Symbol,
	expr parser.IExpressionContext,
) bool {
	if len(synth.Channels.Read) > 0 {
		return true
	}
	for _, pe := range parser.CollectNamedPrimaries(expr, ctx.FmtStrings) {
		n := parser.PrimaryName(pe)
		if ref, err := synth.ResolveName(ctx, n); err == nil &&
			ref.IsReactive() {
			return true
		}
	}
	return false
}

// rhsReadsVariable reports whether expr references a variable or input symbol.
func rhsReadsVariable[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) bool {
	for _, pe := range parser.CollectNamedPrimaries(expr, ctx.FmtStrings) {
		n := parser.PrimaryName(pe)
		sym, err := ctx.Scope.ResolveName(ctx, n)
		if err != nil {
			continue
		}
		if sym.IsValueVariable() || sym.Kind == symbol.KindInput {
			return true
		}
	}
	return false
}

// AnalyzeAssignment validates an `=` or compound assignment against the variable or
// channel it targets, letting sequences and stages reassign in-scope variables.
func AnalyzeAssignment(ctx context.Context[parser.IAssignmentContext]) {
	analyzeAssignment(ctx)
}

func analyzeVariableDeclaration(
	ctx context.Context[parser.IVariableDeclarationContext],
) {
	if parser.VariableBody(ctx.AST) != nil {
		ctx.Diagnostics.Add(codes.BodyDeclaration.Atf(
			ctx.AST, "a function cannot declare a stage or sequence",
		))
		return
	}
	if local := ctx.AST.LocalVariable(); local != nil {
		analyzeLocalVariable(ctx.Child(local))
		return
	}
	if stateful := ctx.AST.StatefulVariable(); stateful != nil {
		analyzeStatefulVariable(ctx.Child(stateful))
	}
}

func analyzeVariableDeclarationType[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	name string,
	expr parser.IExpressionContext,
	typeCtx parser.ITypeContext,
) types.Type {
	if typeCtx == nil {
		if expr != nil {
			return atypes.InferFromExpression(ctx.Child(expr))
		}
		ctx.Diagnostics.Add(
			codes.UnresolvedType.Atf(ctx.AST, "no type declaration found"),
		)
		return types.Type{}
	}
	varType, err := atypes.InferFromTypeContext(typeCtx)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return types.Type{}
	}
	if expr == nil {
		return varType
	}
	exprType := atypes.InferFromExpression(ctx.Child(expr))
	if !exprType.IsValid() || !varType.IsValid() {
		return varType
	}
	// A declaration with no unit takes the unit of its value.
	if value := varType.Unwrap(); value.IsNumeric() && value.Unit == nil {
		varType = types.WithUnit(varType, exprType.Unwrap().Unit)
	}
	if !checkDeclaredValue(ctx, name, expr, varType, exprType) {
		return types.Type{}
	}
	return varType
}

// checkDeclaredValue reports whether a value of exprType can initialize the variable
// name of varType, and adds a diagnostic when it cannot.
func checkDeclaredValue[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	name string,
	expr parser.IExpressionContext,
	varType, exprType types.Type,
) bool {
	if _, ok := checkUnits(ctx, name, ctx.AST, expr, exprType, varType); !ok {
		return false
	}
	// Check magnitude safety for unit conversions (warnings only)
	if varType.Unit != nil && exprType.Unit != nil {
		units.CheckAssignmentScaleSafety(ctx, exprType, varType, nil)
	}
	mismatch := func() diagnostics.Diagnostic {
		return codes.TypeMismatch.Atf(
			ctx.AST,
			"type mismatch: cannot assign %s to '%s' (type %s)",
			exprType,
			name,
			varType,
		)
	}
	return checkValueType(
		ctx, varType, exprType, expr, "assignment type compatibility", mismatch,
	)
}

// checkValueType reports whether a value of type value, from expr, can go into
// target, and adds a diagnostic when it cannot. A type variable on either side adds a
// constraint named by reason instead of a direct check. mismatch builds the diagnostic
// of a failed direct check.
func checkValueType[T antlr.ParserRuleContext](
	ctx context.Context[T],
	target, value types.Type,
	expr parser.IExpressionContext,
	reason string,
	mismatch func() diagnostics.Diagnostic,
) bool {
	if !sameShape(target, value) {
		ctx.Diagnostics.Add(mismatch())
		return false
	}
	if value.Kind == types.KindVariable || target.Kind == types.KindVariable {
		if err := atypes.Check(
			ctx.Constraints,
			target,
			value,
			ctx.AST,
			reason,
		); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
			return false
		}
		return true
	}
	var fits bool
	if isLiteralExpression(ctx.Child(expr)) || isUntypedSeries(ctx, value) {
		fits = atypes.LiteralAssignmentCompatible(
			ctx.Constraints,
			target,
			value,
			ctx.AST,
		)
	} else {
		fits = atypes.Compatible(target, value)
	}
	if !fits {
		ctx.Diagnostics.Add(mismatch())
	}
	return fits
}

// sameShape reports whether value and target are both series or both scalars. Unlike
// atypes.Compatible and a constraint on a literal, it rejects a series for a scalar and
// a scalar for a series.
func sameShape(target, value types.Type) bool {
	return types.StructuralMatch(target.UnwrapChan(), value.UnwrapChan())
}

func isLiteralExpression(ctx context.Context[parser.IExpressionContext]) bool {
	primary := parser.GetPrimaryExpression(ctx.AST)
	return primary != nil && primary.Literal() != nil
}

// isUntypedSeries reports whether t is a series of untyped numbers, such as the type
// of `[1] + 1`. The open element of an empty series is not one.
func isUntypedSeries[T antlr.ParserRuleContext](
	ctx context.Context[T],
	t types.Type,
) bool {
	if t.Kind != types.KindSeries {
		return false
	}
	elem := ctx.Constraints.ApplySubstitutions(*t.Elem)
	if elem.Kind != types.KindVariable || elem.Constraint == nil {
		return false
	}
	kind := elem.Constraint.Kind
	return kind == types.KindIntegerConstant || kind == types.KindFloatConstant ||
		kind == types.KindExactIntegerFloatConstant
}

// constDefaultValue folds a literal or cast-of-literal initializer into its value,
// returning nil when expr is absent or not a compile-time constant.
func constDefaultValue[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
	varType types.Type,
) any {
	if expr == nil {
		return nil
	}
	if parsed, err := literal.ParseConst(expr, varType); err == nil {
		return parsed.Value
	}
	return CastConstValue(ctx, expr, varType)
}

// CastConstValue folds a cast-of-literal or module-constant expression to its value for
// t, returning nil when expr is not that shape. Foldable expressions lower as
// constants, so they must not register synthetic expression functions.
func CastConstValue[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
	t types.Type,
) any {
	if expr == nil {
		return nil
	}
	if value, ok := ctx.FloatConstant(expr); ok {
		return types.EncodeFloat(value)
	}
	if p := parser.GetPrimaryExpression(expr); p != nil {
		if cast := p.TypeCast(); cast != nil && cast.Expression() != nil {
			return castValue(cast, t)
		}
	}
	return nil
}

// castValue returns the value that cast of a literal gives a target of type t, or nil
// when cast is not a constant.
func castValue(cast parser.ITypeCastContext, t types.Type) any {
	castType, err := atypes.InferFromTypeContext(cast.Type_())
	if err != nil {
		return nil
	}
	parsed, err := literal.ParseConst(cast.Expression(), castType)
	if err != nil {
		return nil
	}
	if types.WriteConverts(castType.Unit, t.Unit) {
		parsed, err = literal.Convert(
			parsed.Value, castType.Unit, t,
		)
		if err != nil {
			return nil
		}
	}
	return parsed.Value
}

func analyzeLocalVariable(ctx context.Context[parser.ILocalVariableContext]) {
	declareLocal(
		ctx, ctx.AST.IDENTIFIER().GetText(), ctx.AST.Type_(), ctx.AST.Expression(),
	)
}

// declareLocal declares the variable name with the type of typeCtx and the value expr.
func declareLocal[T antlr.ParserRuleContext](
	ctx context.Context[T],
	name string,
	typeCtx parser.ITypeContext,
	expr parser.IExpressionContext,
) {
	rejectParameterAlias(ctx, expr)

	if expr != nil && typeCtx == nil && declareChannelAlias(ctx, name, expr) {
		return
	}
	if expr != nil {
		expression.Analyze(ctx.Child(expr))
	}
	varType := analyzeVariableDeclarationType(
		ctx,
		name,
		expr,
		typeCtx,
	)
	if !varType.IsValid() {
		if _, err := ctx.Scope.Add(ctx, symbol.Symbol{
			Name: name,
			Type: types.Type{},
			AST:  ctx.AST,
		}); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		}
		return
	}

	// If assigning from a symbol with channel type, propagate its SourceID
	var sourceID *int
	if varType.Kind == types.KindChan && expr != nil {
		sourceID = getChannelSourceFromExpr(ctx, expr)
		if sourceID != nil {
			varType.ChanDirection = types.ChanDirectionRead | types.ChanDirectionWrite
		}
	}

	defaultValue := constDefaultValue(ctx, expr, varType)

	_, err := ctx.Scope.Add(ctx, symbol.Symbol{
		Name:         name,
		Type:         varType,
		AST:          ctx.AST,
		SourceID:     sourceID,
		DefaultValue: defaultValue,
	})
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
	}
}

// declareChannelAlias declares name as a variable that holds the key of the global
// channel that expr names. It reports false when expr names no global channel.
func declareChannelAlias[T antlr.ParserRuleContext](
	ctx context.Context[T],
	name string,
	expr parser.IExpressionContext,
) bool {
	childCtx := ctx.Child(expr)
	chanSym := getChannelSymbol(childCtx)
	if chanSym == nil {
		return false
	}
	// Use KindVariable so it gets a WASM local assigned
	sourceID := chanSym.ID
	chanType := chanSym.Type
	chanType.ChanDirection = types.ChanDirectionRead | types.ChanDirectionWrite
	if _, err := childCtx.Scope.Add(ctx, symbol.Symbol{
		Name:     name,
		Kind:     symbol.KindVariable,
		Type:     chanType,
		AST:      ctx.AST,
		SourceID: &sourceID,
	}); err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
	}
	return true
}

// rejectParameterAlias reports a declaration that aliases a channel parameter.
func rejectParameterAlias[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) {
	if expr == nil {
		return
	}
	n := parser.ExpressionName(expr)
	if n.Head == "" {
		return
	}
	ref, err := ctx.Scope.ResolveName(ctx, n)
	if err != nil || !ref.IsSequenceInput() || ref.Type.Kind != types.KindChan {
		return
	}
	ctx.Diagnostics.Add(codes.AssignmentTarget.Atf(ctx.AST,
		"a channel parameter cannot have an alias, use '%s' directly", ref.Name))
}

// getChannelSymbol checks if an expression is a simple identifier referencing
// a global channel symbol (KindChannel). Returns the symbol if so, nil otherwise.
func getChannelSymbol(ctx context.Context[parser.IExpressionContext]) *symbol.Symbol {
	n := parser.ExpressionName(ctx.AST)
	if n.Head == "" {
		return nil
	}
	sym, err := ctx.ResolveName(n)
	if err != nil {
		return nil
	}
	// Must be an actual channel symbol (KindChannel), not just a symbol with channel
	// type. Input params with channel type (KindInput) should be read from, not
	// aliased.
	if sym.Kind == symbol.KindChannel && sym.Type.Kind == types.KindChan {
		return sym
	}
	return nil
}

// getChannelSourceFromExpr extracts the source ID from an expression that references
// a symbol with channel type. Returns a pointer to the source ID, or nil if not found.
func getChannelSourceFromExpr[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	expr parser.IExpressionContext,
) *int {
	n := parser.ExpressionName(expr)
	if n.Head == "" {
		return nil
	}
	sym, err := ctx.Scope.ResolveName(ctx, n)
	if err != nil {
		return nil
	}
	if sym.Type.Kind != types.KindChan {
		return nil
	}
	// If the symbol already has a SourceID, propagate it
	if sym.SourceID != nil {
		return sym.SourceID
	}
	// Otherwise, this symbol IS the source (e.g., an input param)
	id := sym.ID
	return &id
}

func analyzeStatefulVariable(ctx context.Context[parser.IStatefulVariableContext]) {
	if ctx.Scope == ctx.Scope.Root() {
		ctx.Diagnostics.Add(codes.StatefulVariable.Atf(ctx.AST,
			"stateful variables cannot be declared at the top level",
		).WithEdits(
			"Change to `:=`",
			formatter.ReplaceToken(ctx.AST.STATE_DECLARE().GetSymbol(), ":="),
		))
		return
	}
	name := ctx.AST.IDENTIFIER().GetText()
	expr := ctx.AST.Expression()
	varType := analyzeVariableDeclarationType(
		ctx,
		name,
		expr,
		ctx.AST.Type_(),
	)
	if !varType.IsValid() {
		if expr != nil {
			expression.Analyze(ctx.Child(expr))
		}
		if _, err := ctx.Scope.Add(ctx, symbol.Symbol{
			Name: name,
			Kind: symbol.KindStatefulVariable,
			Type: types.Type{},
			AST:  ctx.AST,
		}); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		}
		return
	}
	// Stateful variables store VALUES, not channel references.
	// If initialized from a channel, unwrap to get the value type.
	if varType.Kind == types.KindChan {
		varType = varType.Unwrap()
	}
	defaultValue := constDefaultValue(ctx, expr, varType)
	_, err := ctx.Scope.Add(ctx, symbol.Symbol{
		Name:         name,
		Kind:         symbol.KindStatefulVariable,
		Type:         varType,
		AST:          ctx.AST,
		DefaultValue: defaultValue,
	})
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return
	}
	if expr != nil {
		expression.Analyze(ctx.Child(expr))
	}
}

// analyzeCondition validates an if or else-if condition. A non-boolean condition is
// deprecated, and a future release accepts only a bool.
func analyzeCondition(ctx context.Context[parser.IExpressionContext]) {
	expression.Analyze(ctx)
	t := atypes.InferFromExpression(ctx)
	if rejectSeriesCondition(ctx, t) {
		return
	}
	if d, ok := expression.TruthyCondition(ctx.AST, ctx.AST, t); ok {
		ctx.Diagnostics.Add(d)
	}
}

// rejectSeriesCondition reports whether the condition of type t is a series, and adds
// a diagnostic when it is. A series has no truth value of its own.
func rejectSeriesCondition(
	ctx context.Context[parser.IExpressionContext],
	t types.Type,
) bool {
	if t.UnwrapChan().Kind != types.KindSeries {
		return false
	}
	ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
		ctx.AST, "type mismatch: a condition must be a bool, got %s", t,
	))
	return true
}

func analyzeIfStatement(ctx context.Context[parser.IIfStatementContext]) {
	if expr := ctx.AST.Expression(); expr != nil {
		analyzeCondition(ctx.Child(expr))
	}

	if block := ctx.AST.Block(); block != nil {
		AnalyzeBlock(ctx.Child(block))
	}

	for _, elseIfClause := range ctx.AST.AllElseIfClause() {
		if expr := elseIfClause.Expression(); expr != nil {
			analyzeCondition(ctx.Child(expr))
		}
		if block := elseIfClause.Block(); block != nil {
			AnalyzeBlock(ctx.Child(block))
		}
	}

	if elseClause := ctx.AST.ElseClause(); elseClause != nil {
		if block := elseClause.Block(); block != nil {
			AnalyzeBlock(ctx.Child(block))
		}
	}
}

func analyzeForStatement(ctx context.Context[parser.IForStatementContext]) {
	clause := ctx.AST.ForClause()
	if clause == nil {
		return
	}

	loopScope, err := ctx.Scope.Add(ctx, symbol.Symbol{
		Kind: symbol.KindLoop,
		AST:  ctx.AST,
	})
	if err != nil {
		panic(err)
	}
	loopScope.Name = "__loop"
	loopCtx := ctx.WithScope(loopScope)

	idents := clause.AllIDENTIFIER()
	hasDeclare := clause.DECLARE() != nil
	hasComma := clause.COMMA() != nil
	expr := clause.Expression()

	switch {
	case hasComma && len(idents) == 2:
		analyzeForTwoIdent(loopCtx, clause, idents, expr)
	case hasDeclare && len(idents) == 1:
		analyzeForSingleIdent(loopCtx, clause, idents[0], expr)
	case expr != nil:
		condCtx := loopCtx.Child(expr)
		expression.Analyze(condCtx)
		rejectSeriesCondition(condCtx, atypes.InferFromExpression(condCtx))
	}

	if block := ctx.AST.Block(); block != nil {
		AnalyzeBlock(loopCtx.Child(block))
	}
}

func isRangeCall(
	expr parser.IExpressionContext,
) (parser.IFunctionCallSuffixContext, bool) {
	primary := parser.GetPrimaryExpression(expr)
	if primary == nil || primary.IDENTIFIER() == nil {
		return nil, false
	}
	if primary.IDENTIFIER().GetText() != "range" {
		return nil, false
	}
	postfix := expr.LogicalOrExpression().
		AllLogicalAndExpression()[0].
		AllEqualityExpression()[0].
		AllRelationalExpression()[0].
		AllAdditiveExpression()[0].
		AllMultiplicativeExpression()[0].
		AllUnaryExpression()[0].
		PowerExpression().
		PostfixExpression()
	if postfix == nil {
		return nil, false
	}
	calls := postfix.AllFunctionCallSuffix()
	if len(calls) != 1 || len(postfix.AllIndexOrSlice()) > 0 {
		return nil, false
	}
	return calls[0], true
}

func analyzeForSingleIdent(
	ctx context.Context[parser.IForStatementContext],
	clause parser.IForClauseContext,
	ident antlr.TerminalNode,
	expr parser.IExpressionContext,
) {
	name := ident.GetText()

	if funcCall, ok := isRangeCall(expr); ok {
		analyzeForRange(ctx, clause, name, funcCall)
		return
	}

	expression.Analyze(ctx.Child(expr))
	exprType := atypes.InferFromExpression(ctx.Child(expr))

	if exprType.Kind == types.KindSeries && exprType.Elem != nil {
		elemType := *exprType.Elem
		_, err := ctx.Scope.Add(ctx, symbol.Symbol{
			Name: name,
			Kind: symbol.KindLoopVariable,
			Type: elemType,
			AST:  clause,
		})
		if err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
			return
		}
		addHiddenLocals(ctx, clause)
		return
	}

	text := parser.GetExpressionText(expr)
	d := codes.InvalidOperand.Atf(
		ctx.AST, "cannot iterate over %s; did you mean range(%s)?", exprType, text,
	)
	if exprType.IsInteger() || isIntegerLiteral(exprType) {
		call := "range(" + text + ")"
		d = d.WithEdits("Change to `"+call+"`", formatter.Replace(expr, call))
	}
	ctx.Diagnostics.Add(d)
}

func analyzeForTwoIdent(
	ctx context.Context[parser.IForStatementContext],
	clause parser.IForClauseContext,
	idents []antlr.TerminalNode,
	expr parser.IExpressionContext,
) {
	indexName := idents[0].GetText()
	elemName := idents[1].GetText()

	expression.Analyze(ctx.Child(expr))
	exprType := atypes.InferFromExpression(ctx.Child(expr))

	if exprType.Kind != types.KindSeries || exprType.Elem == nil {
		ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
			ctx.AST,
			"two-variable for loop requires a series, got %s",
			exprType,
		))
		return
	}

	elemType := *exprType.Elem

	_, err := ctx.Scope.Add(ctx, symbol.Symbol{
		Name: indexName,
		Kind: symbol.KindLoopVariable,
		Type: types.I32(),
		AST:  clause,
	})
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return
	}

	_, err = ctx.Scope.Add(ctx, symbol.Symbol{
		Name: elemName,
		Kind: symbol.KindLoopVariable,
		Type: elemType,
		AST:  clause,
	})
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return
	}

	addHiddenLocals(ctx, clause)
}

func analyzeForRange(
	ctx context.Context[parser.IForStatementContext],
	clause parser.IForClauseContext,
	name string,
	funcCall parser.IFunctionCallSuffixContext,
) {
	if expression.RejectNamedArguments(ctx, funcCall, "range") {
		return
	}
	args := funcCall.ArgumentList()
	if args == nil {
		ctx.Diagnostics.Add(codes.FuncArgMissing.Atf(
			ctx.AST, "range() requires 1 to 3 arguments",
		))
		return
	}

	argExprs := args.AllExpression()
	if len(argExprs) < 1 || len(argExprs) > 3 {
		kind := codes.FuncArgMissing
		if len(argExprs) > 3 {
			kind = codes.FuncArgExtra
		}
		ctx.Diagnostics.Add(kind.Atf(
			ctx.AST, "range() requires 1 to 3 arguments, got %d",
			len(argExprs),
		))
		return
	}

	loopVarType, ok := rangeLoopType(ctx, argExprs)
	if !ok {
		return
	}
	_, err := ctx.Scope.Add(ctx, symbol.Symbol{
		Name: name,
		Kind: symbol.KindLoopVariable,
		Type: loopVarType,
		AST:  clause,
	})
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return
	}

	addHiddenLocal(ctx, clause, "__for_limit", loopVarType)
	if len(argExprs) >= 3 {
		addHiddenLocal(ctx, clause, "__for_step", loopVarType)
	}
}

// rangeLoopType returns the type of the loop variable of a range() call with the
// arguments argExprs, and false when an argument is not an integer.
func rangeLoopType(
	ctx context.Context[parser.IForStatementContext],
	argExprs []parser.IExpressionContext,
) (types.Type, bool) {
	argTypes := make([]types.Type, 0, len(argExprs))
	var loopVarType types.Type
	for i, argExpr := range argExprs {
		expression.Analyze(ctx.Child(argExpr))
		argType := atypes.InferFromExpression(ctx.Child(argExpr))
		if !argType.IsValid() {
			return types.Type{}, false
		}
		if !argType.IsInteger() && !isIntegerLiteral(argType) {
			ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
				ctx.AST,
				"range() argument %d must be an integer type, got %s",
				i+1, argType,
			))
			return types.Type{}, false
		}
		argTypes = append(argTypes, argType)
		if !argType.IsInteger() {
			continue
		}
		if !loopVarType.IsValid() {
			loopVarType = argType
		} else if !atypes.Compatible(loopVarType, argType) {
			ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
				ctx.AST,
				"type mismatch: cannot use %s and %s in range()",
				loopVarType, argType,
			))
		}
	}
	if !loopVarType.IsValid() {
		loopVarType = types.I64()
	}
	for i, argType := range argTypes {
		if argType.IsInteger() {
			continue
		}
		if err := ctx.Constraints.AddEquality(
			argType, loopVarType, argExprs[i], "range() arguments must share one type",
		); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
			return types.Type{}, false
		}
	}
	return loopVarType, true
}

func isIntegerLiteral(t types.Type) bool {
	return t.Kind == types.KindVariable &&
		t.Constraint != nil &&
		(t.Constraint.Kind == types.KindIntegerConstant ||
			t.Constraint.Kind == types.KindNumericConstant)
}

func addHiddenLocals(
	ctx context.Context[parser.IForStatementContext],
	clause parser.IForClauseContext,
) {
	addHiddenLocal(ctx, clause, "__for_handle", types.I32())
	addHiddenLocal(ctx, clause, "__for_len", types.I32())
	addHiddenLocal(ctx, clause, "__for_idx", types.I32())
}

func addHiddenLocal(
	ctx context.Context[parser.IForStatementContext],
	clause parser.IForClauseContext,
	name string,
	t types.Type,
) {
	// Add with an empty name so Scope.Add skips the parent-scope name conflict
	// check. Without this, nested loops fail because the inner loop's hidden local
	// (e.g. __for_limit) conflicts with the identically-named local in the outer
	// loop scope, causing Add to silently fail and the inner loop to share the
	// outer loop's limit variable.
	child, err := ctx.Scope.Add(ctx, symbol.Symbol{
		Kind: symbol.KindVariable,
		Type: t,
		AST:  clause,
	})
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, clause))
		return
	}
	child.Name = name
}

func analyzeBreakStatement(ctx context.Context[parser.IBreakStatementContext]) {
	_, err := ctx.Scope.ClosestAncestorOfKind(symbol.KindLoop)
	if err != nil {
		ctx.Diagnostics.Add(codes.BreakOutsideLoop.Atf(
			ctx.AST,
			"break can only be used inside a for loop",
		).WithEdits("Remove break", formatter.RemoveStatement(ctx.AST)))
	}
}

func analyzeContinueStatement(ctx context.Context[parser.IContinueStatementContext]) {
	_, err := ctx.Scope.ClosestAncestorOfKind(symbol.KindLoop)
	if err != nil {
		ctx.Diagnostics.Add(codes.BreakOutsideLoop.Atf(
			ctx.AST,
			"continue can only be used inside a for loop",
		).WithEdits("Remove continue", formatter.RemoveStatement(ctx.AST)))
	}
}

// typeSource returns the source text of t, with the default type for a literal. It
// returns false for a type that has no source text.
func typeSource(t types.Type) (string, bool) {
	prefix := ""
	if t.Kind == types.KindSeries && t.Elem != nil {
		prefix, t = "series ", *t.Elem
	}
	unit := t.Unit
	t = defaultLiteralType(t)
	t.Unit = unit
	if t.Kind == types.KindVariable || t.Unit != nil && t.Unit.Name == "" {
		return "", false
	}
	if !t.IsNumeric() && t.Kind != types.KindBool && t.Kind != types.KindString {
		return "", false
	}
	return prefix + t.String(), true
}

func analyzeReturnStatement(ctx context.Context[parser.IReturnStatementContext]) {
	enclosingScope, err := ctx.Scope.ClosestAncestorOfKind(symbol.KindFunction)
	if err != nil {
		panic(errors.New("return statement can only be used inside a function body"))
	}
	funcName := enclosingScope.Name
	var expectedReturnType types.Type
	// A function with named outputs writes them and returns no value.
	outputs := enclosingScope.Type.Outputs
	if len(outputs) == 1 && outputs[0].Name == ir.DefaultOutputParam {
		expectedReturnType = outputs[0].Type
	}
	returnExpr := ctx.AST.Expression()
	if returnExpr != nil {
		analyzeReturnValue(ctx, enclosingScope, returnExpr, expectedReturnType)
		return
	}
	if expectedReturnType.IsValid() {
		ctx.Diagnostics.Add(codes.ReturnValue.Atf(ctx.AST,
			"return statement in '%s' missing value of type %s",
			funcName,
			expectedReturnType,
		))
	}
}

// analyzeReturnValue checks the value that a return statement in fn returns against
// the expected return type of fn.
func analyzeReturnValue(
	ctx context.Context[parser.IReturnStatementContext],
	fn *symbol.Symbol,
	returnExpr parser.IExpressionContext,
	expected types.Type,
) {
	expression.Analyze(ctx.Child(returnExpr))
	actual := atypes.InferFromExpression(
		ctx.Child(returnExpr).WithTypeHint(expected),
	).UnwrapChan()
	// Check for void function first - this error applies even in type inference mode
	if !expected.IsValid() && !ctx.InTypeInferenceMode {
		rejectVoidReturn(ctx, fn, actual)
		return
	}
	// Skip type compatibility validation in type inference mode - we're just
	// collecting types
	if ctx.InTypeInferenceMode || !actual.IsValid() || !expected.IsValid() {
		return
	}
	write := expression.Write{
		AST:     ctx.AST,
		Expr:    returnExpr,
		Source:  actual,
		Target:  expected,
		Subject: "the result of '" + fn.Name + "'",
	}
	if decl, ok := fn.AST.(parser.IFunctionDeclarationContext); ok &&
		decl.OutputType() != nil {
		write.Declaration = decl.OutputType().Type_()
	}
	if _, ok := expression.CheckUnits(ctx, write); !ok {
		return
	}
	checkValueType(
		ctx, expected, actual, returnExpr, "return type compatibility",
		func() diagnostics.Diagnostic {
			return codes.TypeMismatch.Atf(ctx.AST,
				"cannot return %s from '%s': expected %s",
				actual,
				fn.Name,
				expected,
			)
		},
	)
}

// rejectVoidReturn reports a value of type actual returned from fn, which has no
// return type, with edits that remove the value or add the return type.
func rejectVoidReturn(
	ctx context.Context[parser.IReturnStatementContext],
	fn *symbol.Symbol,
	actual types.Type,
) {
	decl, ok := fn.AST.(parser.IFunctionDeclarationContext)
	// A return type that is no value type has its own error at the declaration.
	if ok && decl.OutputType() != nil && decl.OutputType().StructType() != nil {
		return
	}
	d := codes.ReturnValue.Atf(
		ctx.AST,
		"cannot return a value from a function with no return type",
	).WithEdits("Remove value", formatter.Replace(ctx.AST, "return"))
	if ok && decl.OutputType() == nil {
		if source, ok := typeSource(actual); ok {
			d = d.WithEdits(
				"Add return type `"+source+"`",
				formatter.InsertBefore(decl.Block(), source+" "),
			)
		}
	}
	ctx.Diagnostics.Add(d)
}

// analyzeExprReadReassignment re-points an expression-read variable at a new
// derivation, requiring a channel- or variable-fed RHS of the variable's value type.
func analyzeExprReadReassignment(
	ctx context.Context[parser.IAssignmentContext],
	sym *symbol.Symbol,
) {
	expr := ctx.AST.Expression()
	if expr == nil {
		return
	}
	expression.Analyze(ctx.Child(expr))
	if !rhsTracksChannel(ctx, expr) && !rhsReadsVariable(ctx, expr) {
		ctx.Diagnostics.Add(codes.TypeMismatch.Atf(ctx.AST,
			"type mismatch: cannot reassign '%s' (%s) from a constant value",
			sym.Name, sym.Type.Unwrap()))
		return
	}
	exprType := atypes.InferFromExpression(ctx.Child(expr)).UnwrapChan()
	if exprType.IsValid() && !types.StructuralMatch(sym.Type.Unwrap(), exprType) {
		ctx.Diagnostics.Add(codes.TypeMismatch.Atf(ctx.AST,
			"type mismatch: cannot reassign '%s' (%s) from a %s expression",
			sym.Name, sym.Type.Unwrap(), exprType))
		return
	}
	sym.Reassigned = true
}

func analyzeChannelAssignment(
	ctx context.Context[parser.IAssignmentContext],
	channelSym *symbol.Symbol,
) {
	if !atypes.CheckChannel(ctx, channelSym) ||
		!atypes.CheckWritable(ctx, channelSym) {
		return
	}
	// Validate we're in a function context (channel writes only allowed in imperative
	// context)
	fn, fnErr := ctx.Scope.ClosestAncestorOfKind(symbol.KindFunction)
	if errors.Skip(fnErr, query.ErrNotFound) != nil {
		panic(fnErr)
	}
	if fn != nil {
		// Use SourceID if available (for variables assigned from input params),
		// otherwise use the symbol's own ID
		writeID := uint32(channelSym.ID)
		if channelSym.SourceID != nil {
			writeID = uint32(*channelSym.SourceID)
		}
		fn.Channels.Write[writeID] = channelSym.Name
	}

	// Track this as a channel write in the function

	// Analyze and type-check the expression
	expr := ctx.AST.Expression()
	if expr == nil {
		return
	}
	expression.Analyze(ctx.Child(expr))

	exprType := atypes.InferFromExpression(ctx.Child(expr))
	chanValueType := channelSym.Type.Unwrap()

	if !exprType.IsValid() || !chanValueType.IsValid() {
		return
	}

	// Check magnitude safety for unit conversions (warnings only)
	if chanValueType.Unit != nil && exprType.Unit != nil {
		units.CheckAssignmentScaleSafety(ctx, exprType, chanValueType, nil)
	}

	checkValueType(
		ctx, chanValueType, exprType, expr, "channel write type compatibility",
		func() diagnostics.Diagnostic {
			return codes.TypeMismatch.Atf(
				ctx.AST, "type mismatch: cannot write %s to channel '%s' (type %s)",
				exprType,
				parser.AssignmentName(ctx.AST).String(),
				chanValueType,
			)
		},
	)
}

// analyzeIndexedAssignment validates indexed assignment statements (series[i] = value).
func analyzeIndexedAssignment(
	ctx context.Context[parser.IAssignmentContext],
	varScope *symbol.Symbol,
	indexOrSlice parser.IIndexOrSliceContext,
) {
	// 1. Verify base is a series type
	if varScope.Type.Kind != types.KindSeries {
		ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
			ctx.AST,
			"indexed assignment only supported on series types",
		))
		return
	}

	// 2. Only support single index (not slices) for now
	if indexOrSlice.COLON() != nil {
		ctx.Diagnostics.Add(
			codes.AssignmentTarget.Atf(ctx.AST, "slice assignment not supported"),
		)
		return
	}

	// 3. Analyze index expression
	indexExprs := indexOrSlice.AllExpression()
	if len(indexExprs) != 1 {
		return
	}
	expression.AnalyzeIndex(ctx, indexExprs[0])

	// 4. Analyze value expression and check type compatibility
	valueExpr := ctx.AST.Expression()
	expression.Analyze(ctx.Child(valueExpr))

	elemType := *varScope.Type.Elem
	exprType := atypes.InferFromExpression(ctx.Child(valueExpr))

	if !exprType.IsValid() || !elemType.IsValid() {
		return
	}
	if _, ok := checkUnits(
		ctx,
		varScope.Name,
		nil,
		valueExpr,
		exprType,
		elemType,
	); !ok {
		return
	}

	checkValueType(
		ctx, elemType, exprType, valueExpr, "indexed assignment type compatibility",
		func() diagnostics.Diagnostic {
			return codes.TypeMismatch.Atf(
				ctx.AST,
				"type mismatch: cannot assign %s to series element of type %s",
				exprType,
				elemType,
			)
		},
	)
}

// analyzeIndexedCompoundAssignment validates indexed compound assignment statements
// (series[i] += value).
func analyzeIndexedCompoundAssignment(
	ctx context.Context[parser.IAssignmentContext],
	varScope *symbol.Symbol,
	indexOrSlice parser.IIndexOrSliceContext,
	compoundOp parser.ICompoundOpContext,
) {
	if varScope.Type.Kind != types.KindSeries {
		ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
			ctx.AST,
			"indexed compound assignment only supported on series types",
		))
		return
	}

	if indexOrSlice.COLON() != nil {
		ctx.Diagnostics.Add(
			codes.AssignmentTarget.Atf(
				ctx.AST,
				"slice compound assignment not supported",
			),
		)
		return
	}

	elemType := *varScope.Type.Elem
	if !checkCompoundElem(ctx, elemType, compoundOp, "string series elements") {
		return
	}

	indexExpressions := indexOrSlice.AllExpression()
	if len(indexExpressions) != 1 {
		return
	}
	expression.AnalyzeIndex(ctx, indexExpressions[0])

	expr := ctx.AST.Expression()
	if expr == nil {
		return
	}
	expression.Analyze(ctx.Child(expr))

	exprType := atypes.InferFromExpression(ctx.Child(expr))
	if !exprType.IsValid() || !elemType.IsValid() {
		return
	}
	if !checkCompoundUnits(ctx, varScope, nil, compoundOp, expr, exprType, elemType) {
		return
	}

	checkValueType(
		ctx, elemType, exprType, expr, "indexed compound assignment type compatibility",
		func() diagnostics.Diagnostic {
			return codes.TypeMismatch.Atf(
				ctx.AST,
				"type mismatch: cannot use %s in compound assignment to series element of type %s",
				exprType,
				elemType,
			)
		},
	)
}

// checkCompoundElem reports whether the compound operator op applies to a series
// element of type elemType, and adds a diagnostic when it does not. A string element
// takes only +=, and subject names a string series in that diagnostic.
func checkCompoundElem(
	ctx context.Context[parser.IAssignmentContext],
	elemType types.Type,
	op parser.ICompoundOpContext,
	subject string,
) bool {
	if elemType.Kind == types.KindString {
		if op.PLUS_ASSIGN() == nil {
			ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
				ctx.AST, "%s only support += operator", subject,
			))
			return false
		}
		return true
	}
	if !atypes.Numeric(ctx.Constraints, elemType, ctx.AST) {
		ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
			ctx.AST,
			"compound assignment requires numeric element type, got %s",
			elemType,
		))
		return false
	}
	return true
}

// analyzeSeriesCompoundAssignment validates whole-series compound assignment (series +=
// value), both series += scalar (broadcast) and series += series (element-wise).
func analyzeSeriesCompoundAssignment(
	ctx context.Context[parser.IAssignmentContext],
	varScope *symbol.Symbol,
	compoundOp parser.ICompoundOpContext,
) {
	elemType := *varScope.Type.Elem
	if !checkCompoundElem(ctx, elemType, compoundOp, "string series") {
		return
	}

	expr := ctx.AST.Expression()
	if expr == nil {
		return
	}
	expression.Analyze(ctx.Child(expr))

	exprType := atypes.InferFromExpression(ctx.Child(expr))
	if !exprType.IsValid() || !elemType.IsValid() {
		return
	}
	if !checkCompoundUnits(
		ctx, varScope, nil, compoundOp, expr, exprType, varScope.Type,
	) {
		return
	}

	checkSeriesCompoundValue(ctx, varScope, expr, exprType)
}

// checkSeriesCompoundValue checks that a scalar or a series of type exprType, from
// expr, can go into a compound assignment to the series varScope.
func checkSeriesCompoundValue(
	ctx context.Context[parser.IAssignmentContext],
	varScope *symbol.Symbol,
	expr parser.IExpressionContext,
	exprType types.Type,
) {
	elemType := *varScope.Type.Elem
	valueType := exprType
	if exprType.Kind == types.KindSeries {
		valueType = *exprType.Elem
	}
	if !sameShape(elemType, valueType) {
		addCompoundMismatch(ctx, varScope.Type, exprType)
		return
	}
	if valueType.Kind == types.KindVariable || elemType.Kind == types.KindVariable {
		if err := atypes.Check(ctx.Constraints, elemType, valueType, ctx.AST,
			"series compound assignment type compatibility"); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		}
		return
	}

	// Type compatibility: RHS must be scalar or series with matching element type
	if exprType.Kind == types.KindSeries {
		rhsElemType := *exprType.Elem
		if !atypes.Compatible(elemType, rhsElemType) {
			ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
				ctx.AST,
				"type mismatch: cannot use %s in compound assignment to %s",
				exprType,
				varScope.Type,
			))
		}
	} else {
		isLiteral := isLiteralExpression(ctx.Child(expr))
		if (isLiteral && !atypes.LiteralAssignmentCompatible(ctx.Constraints, elemType, exprType, ctx.AST)) ||
			(!isLiteral && !atypes.Compatible(elemType, exprType)) {
			ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
				ctx.AST,
				"type mismatch: cannot use %s in compound assignment to series of %s",
				exprType,
				elemType,
			))
		}
	}
}

func analyzeCompoundAssignment(
	ctx context.Context[parser.IAssignmentContext],
	varScope *symbol.Symbol,
	compoundOp parser.ICompoundOpContext,
) {
	if indexOrSlice := ctx.AST.IndexOrSlice(); indexOrSlice != nil {
		analyzeIndexedCompoundAssignment(ctx, varScope, indexOrSlice, compoundOp)
		return
	}

	varType := varScope.Type

	if varType.Kind == types.KindChan {
		ctx.Diagnostics.Add(
			codes.AssignmentTarget.Atf(
				ctx.AST,
				"compound assignment not supported on channels",
			),
		)
		return
	}

	if varType.Kind == types.KindSeries {
		analyzeSeriesCompoundAssignment(ctx, varScope, compoundOp)
		return
	}

	if varType.Kind == types.KindString {
		if compoundOp.PLUS_ASSIGN() == nil {
			ctx.Diagnostics.Add(
				codes.InvalidOperand.Atf(ctx.AST, "strings only support += operator"),
			)
			return
		}
	} else if !varType.IsNumeric() {
		ctx.Diagnostics.Add(codes.InvalidOperand.Atf(
			ctx.AST,
			"compound assignment requires numeric type, got %s",
			varType,
		))
		return
	}

	expr := ctx.AST.Expression()
	if expr == nil {
		return
	}
	expression.Analyze(ctx.Child(expr))
	exprType := atypes.InferFromExpression(ctx.Child(expr))
	if !exprType.IsValid() || !varType.IsValid() {
		return
	}
	if !checkCompoundUnits(
		ctx, varScope, varScope.AST, compoundOp, expr, exprType, varType,
	) {
		return
	}
	checkCompoundValue(ctx, varType, exprType)
}

// checkCompoundValue checks that a value of type exprType can go into a compound
// assignment to a variable of type varType.
func checkCompoundValue(
	ctx context.Context[parser.IAssignmentContext],
	varType, exprType types.Type,
) {
	if !sameShape(varType, exprType) {
		addCompoundMismatch(ctx, varType, exprType)
		return
	}
	if exprType.Kind == types.KindVariable || varType.Kind == types.KindVariable {
		if err := atypes.Check(
			ctx.Constraints,
			varType,
			exprType,
			ctx.AST,
			"compound assignment type compatibility",
		); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		}
		return
	}
	if !atypes.Compatible(varType, exprType) {
		addCompoundMismatch(ctx, varType, exprType)
	}
}

func addCompoundMismatch(
	ctx context.Context[parser.IAssignmentContext],
	target, value types.Type,
) {
	ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
		ctx.AST,
		"type mismatch: cannot use %s in compound assignment to %s",
		value,
		target,
	))
}

// checkCompoundUnits applies the unit rules to the compound assignment op of expr.
func checkCompoundUnits[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	varScope *symbol.Symbol,
	declaration antlr.ParserRuleContext,
	op parser.ICompoundOpContext,
	expr parser.IExpressionContext,
	source, target types.Type,
) bool {
	if (op.STAR_ASSIGN() != nil || op.SLASH_ASSIGN() != nil) &&
		!expression.CheckOperandUnits(ctx, target, source) {
		return false
	}
	_, ok := checkUnits(
		ctx,
		varScope.Name,
		declaration,
		expr,
		compoundSource(op, source, target),
		target,
	)
	return ok
}

// compoundSource returns value in the unit of the result that op writes to target.
func compoundSource(
	op parser.ICompoundOpContext,
	value, target types.Type,
) types.Type {
	left, right := target.Unwrap().Unit, value.Unwrap().Unit
	switch {
	case op.STAR_ASSIGN() != nil:
		return types.WithUnit(value, types.ProductUnit(left, right))
	case op.SLASH_ASSIGN() != nil:
		return types.WithUnit(value, types.QuotientUnit(left, right))
	}
	return value
}

// checkUnits applies the unit rules to a write of expr to the variable name.
func checkUnits[ASTNode antlr.ParserRuleContext](
	ctx context.Context[ASTNode],
	name string,
	declaration antlr.ParserRuleContext,
	expr parser.IExpressionContext,
	source, target types.Type,
) (converts, ok bool) {
	return expression.CheckUnits(ctx, expression.Write{
		AST:         ctx.AST,
		Expr:        expr,
		Source:      source,
		Target:      target,
		Subject:     "'" + name + "'",
		Declaration: declaration,
	})
}

func analyzeAssignment(ctx context.Context[parser.IAssignmentContext]) {
	target := parser.AssignmentName(ctx.AST)
	name := target.String()
	varScope, err := ctx.ResolveName(target)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return
	}

	// The declaration of a struct variable below the top level has the error.
	if varScope.IsField() && varScope.Kind == symbol.KindVariable &&
		varScope.Parent != varScope.Root() {
		return
	}
	if target.Tail != "" && varScope.Kind != symbol.KindChannel &&
		(!varScope.IsField() || varScope.Root() != ctx.Scope.Root()) {
		ctx.Diagnostics.Add(codes.AssignmentTarget.Atf(
			ctx.AST, "cannot assign to module member '%s'", name,
		))
		return
	}
	if varScope.IsField() && varScope.Type.Kind != types.KindChan {
		if ctx.RejectTopLevel(varScope, name) {
			return
		}
		ctx.Diagnostics.Add(codes.StructValue.Atf(
			ctx.AST, "cannot assign to '%s': a value field can only be read", name,
		))
		return
	}

	if varScope.Kind == symbol.KindLoopVariable {
		ctx.Diagnostics.Add(codes.AssignmentTarget.Atf(
			ctx.AST, "cannot assign to loop variable '%s'", name,
		))
		return
	}

	// Assigning to an alias writes its channel.
	isAlias := varScope.Type.Kind == types.KindChan && varScope.SourceID != nil
	if !isAlias && ctx.RejectTopLevel(varScope, name) {
		return
	}

	if compoundOp := ctx.AST.CompoundOp(); compoundOp != nil {
		analyzeCompoundAssignment(ctx, varScope, compoundOp)
		return
	}

	if indexOrSlice := ctx.AST.IndexOrSlice(); indexOrSlice != nil {
		analyzeIndexedAssignment(ctx, varScope, indexOrSlice)
		return
	}

	if varScope.Type.Kind == types.KindChan {
		if varScope.Kind == symbol.KindVariable && varScope.SourceID == nil {
			analyzeExprReadReassignment(ctx, varScope)
			return
		}
		analyzeChannelAssignment(ctx, varScope)
		return
	}

	if varScope.IsValueVariable() && !varScope.IsReactive() {
		if _, fnErr := varScope.ClosestAncestorOfKind(
			symbol.KindFunction,
		); errors.Is(
			fnErr,
			query.ErrNotFound,
		) {
			varScope.Reassigned = true
		}
	}

	analyzeValueAssignment(ctx, varScope, name)
}

// analyzeValueAssignment checks the value assigned to the variable varScope, named
// name, against the type of the variable.
func analyzeValueAssignment(
	ctx context.Context[parser.IAssignmentContext],
	varScope *symbol.Symbol,
	name string,
) {
	expr := ctx.AST.Expression()
	if expr == nil {
		return
	}
	expression.Analyze(ctx.Child(expr))
	exprType := atypes.InferFromExpression(ctx.Child(expr)).UnwrapChan()
	if !exprType.IsValid() || !varScope.Type.IsValid() {
		return
	}
	varType := varScope.Type
	converted, ok := checkUnits(ctx, name, varScope.AST, expr, exprType, varType)
	if !ok {
		return
	}
	if varType.Unit != nil && exprType.Unit != nil {
		// Check magnitude safety for unit conversions (warnings only)
		units.CheckAssignmentScaleSafety(ctx, exprType, varType, nil)
	}
	// Check structural compatibility (series/channel structure must match)
	if !types.StructuralMatch(varType, exprType) {
		ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
			ctx.AST,
			"type mismatch: cannot assign %s to '%s' (type %s)",
			exprType,
			name,
			varType,
		))
		return
	}
	target := ctx.Constraints.ApplySubstitutions(varType)
	if !atypes.AssignmentCompatible(target, exprType) {
		ctx.Diagnostics.Add(codes.TypeMismatch.Atf(
			ctx.AST,
			"type mismatch: cannot assign %s to '%s' (type %s)",
			exprType,
			name,
			target,
		))
		return
	}
	// A type variable, which a series holds in its element, binds through a constraint.
	if exprType.Unwrap().Kind == types.KindVariable ||
		varType.Unwrap().Kind == types.KindVariable {
		check := atypes.Check
		if converted {
			check = atypes.CheckConverted
		}
		if err := check(
			ctx.Constraints,
			varType,
			exprType,
			ctx.AST,
			"assignment type compatibility",
		); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		}
	}
}

// AnalyzeFunctionBody analyzes a block and infers its return type by examining
// all return statements across control flow paths.
// Returns the inferred return type (invalid if error occurred).
func AnalyzeFunctionBody(ctx context.Context[parser.IBlockContext]) types.Type {
	ctx.InTypeInferenceMode = true
	funcScope, err := ctx.Scope.Add(ctx, symbol.Symbol{
		Kind: symbol.KindFunction,
		Type: types.Function(types.FunctionProperties{}),
		AST:  ctx.AST,
	})
	if err != nil {
		panic(err)
	}
	blockScope, err := funcScope.Add(ctx, symbol.Symbol{
		Kind: symbol.KindBlock,
		AST:  ctx.AST,
	})
	if err != nil {
		panic(err)
	}
	var collectedReturnTypes []types.Type
	for _, stmt := range ctx.AST.AllStatement() {
		Analyze(ctx.Child(stmt).WithScope(blockScope))
		returnTypes := collectStatementReturnTypes(
			ctx.Child(stmt).WithScope(blockScope),
		)
		for _, rt := range returnTypes {
			if rt.IsValid() {
				collectedReturnTypes = append(collectedReturnTypes, rt)
			}
		}
	}
	inferredType, err := unifyReturnTypes(collectedReturnTypes)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return types.Type{}
	}
	return inferredType.Unwrap()
}

// collectStatementReturnTypes extracts all return types from a statement.
// Returns a slice of types (empty if no returns).
func collectStatementReturnTypes(
	ctx context.Context[parser.IStatementContext],
) []types.Type {
	switch {
	case ctx.AST.ReturnStatement() != nil:
		returnStmt := ctx.AST.ReturnStatement()
		returnExpr := returnStmt.Expression()
		if returnExpr == nil {
			// Return statement with no expression (void return)
			return []types.Type{{}}
		}
		returnType := atypes.InferFromExpression(ctx.Child(returnExpr))
		if returnType.IsValid() {
			return []types.Type{returnType}
		}
		return []types.Type{}

	case ctx.AST.IfStatement() != nil:
		_, returnTypes := getIfStatementReturnTypes(ctx.Child(ctx.AST.IfStatement()))
		return returnTypes

	case ctx.AST.ForStatement() != nil:
		return getForStatementReturnTypes(ctx.Child(ctx.AST.ForStatement()))

	default:
		return []types.Type{}
	}
}

// getIfStatementReturnTypes recursively extracts return types from if/else branches.
// Returns (allPathsReturn bool, returnTypes []types.Type).
func getIfStatementReturnTypes(
	ctx context.Context[parser.IIfStatementContext],
) (bool, []types.Type) {
	blocks := []parser.IBlockContext{ctx.AST.Block()}
	for _, elseIfClause := range ctx.AST.AllElseIfClause() {
		blocks = append(blocks, elseIfClause.Block())
	}
	elseClause := ctx.AST.ElseClause()
	if elseClause != nil {
		blocks = append(blocks, elseClause.Block())
	}
	// No else clause means not all paths return
	allPathsReturn := elseClause != nil
	var returnTypes []types.Type
	for _, block := range blocks {
		if block == nil {
			continue
		}
		hasReturn, blockTypes := getBlockReturnTypes(ctx.Child(block))
		if hasReturn {
			returnTypes = append(returnTypes, blockTypes...)
		} else {
			allPathsReturn = false
		}
	}
	return allPathsReturn, returnTypes
}

// getBlockReturnTypes extracts all return types from a block's statements.
// Returns (hasReturn bool, returnTypes []types.Type).
func getBlockReturnTypes(
	ctx context.Context[parser.IBlockContext],
) (bool, []types.Type) {
	ctx = withChildScope(ctx)
	var returnTypes []types.Type
	for _, stmt := range ctx.AST.AllStatement() {
		stmtTypes := collectStatementReturnTypes(ctx.Child(stmt))
		for _, rt := range stmtTypes {
			if rt.IsValid() {
				returnTypes = append(returnTypes, rt)
			}
		}
	}
	return len(returnTypes) > 0, returnTypes
}

// getForStatementReturnTypes extracts all return types from the body of a for loop.
func getForStatementReturnTypes(
	ctx context.Context[parser.IForStatementContext],
) []types.Type {
	block := ctx.AST.Block()
	if block == nil {
		return nil
	}
	_, returnTypes := getBlockReturnTypes(withChildScope(ctx).Child(block))
	return returnTypes
}

// withChildScope returns ctx in the scope that analysis gave its AST, so a return reads
// the variables that the scope declares. It returns ctx unchanged when there is none.
func withChildScope[T antlr.ParserRuleContext](
	ctx context.Context[T],
) context.Context[T] {
	if scope, err := ctx.Scope.GetChildByParserRule(ctx.AST); err == nil {
		return ctx.WithScope(scope)
	}
	return ctx
}

// unifyReturnTypes unifies multiple return types to find the smallest reasonable common
// type.
func unifyReturnTypes(
	returnTypes []types.Type,
) (types.Type, error) {
	if len(returnTypes) == 0 {
		return types.Type{}, nil
	}

	// Unwrap all types first (Chan(T) -> T, Series(T) -> T) for consistent handling
	unwrappedTypes := make([]types.Type, len(returnTypes))
	for i, t := range returnTypes {
		unwrappedTypes[i] = t.Unwrap()
	}
	if len(unwrappedTypes) == 1 {
		return defaultLiteralType(unwrappedTypes[0]), nil
	}

	var concreteTypes []types.Type
	var typeVariables []types.Type
	for _, t := range unwrappedTypes {
		if t.Kind == types.KindVariable {
			typeVariables = append(typeVariables, t)
		} else {
			concreteTypes = append(concreteTypes, t)
		}
	}
	if len(concreteTypes) == 0 {
		return defaultLiteralType(typeVariables[0]), nil
	}

	resolvedTypes := make([]types.Type, 0, len(unwrappedTypes))
	for _, t := range unwrappedTypes {
		resolvedTypes = append(
			resolvedTypes,
			resolveTypeVariableWithContext(t, concreteTypes),
		)
	}
	if allTypesEqual(resolvedTypes) {
		return resolvedTypes[0], nil
	}
	return unifyNumericTypes(returnTypes, resolvedTypes)
}

// defaultLiteralType resolves a literal's type variable to its default concrete type:
// i64 for integer literals and f64 for other numeric literals. It returns any other
// type unchanged.
func defaultLiteralType(t types.Type) types.Type {
	if t.Kind != types.KindVariable || t.Constraint == nil {
		return t
	}
	switch t.Constraint.Kind {
	case types.KindIntegerConstant:
		return types.I64()
	case types.KindFloatConstant,
		types.KindNumericConstant,
		types.KindExactIntegerFloatConstant:
		return types.F64()
	case types.KindInvalid, types.KindU8, types.KindU16, types.KindU32,
		types.KindU64, types.KindI8, types.KindI16, types.KindI32, types.KindI64,
		types.KindF32, types.KindF64, types.KindString, types.KindChan, types.KindSeries,
		types.KindVariable, types.KindFunction, types.KindSequence, types.KindStage,
		types.KindVarRef, types.KindBool, types.KindStruct:
	default:
		panic("unknown type kind " + t.Constraint.Kind.String())
	}
	return t
}

func allTypesEqual(ts []types.Type) bool {
	for _, t := range ts[1:] {
		if !types.Equal(ts[0], t) {
			return false
		}
	}
	return true
}

type numericClass struct {
	hasFloat    bool
	hasSigned   bool
	hasUnsigned bool
	maxBits     int
}

func classifyNumericTypes(ts []types.Type) (numericClass, bool) {
	var c numericClass
	for _, t := range ts {
		if !t.IsNumeric() {
			return c, false
		}
		unwrapped := t.Unwrap()
		if unwrapped.IsFloat() {
			c.hasFloat = true
			bits := 64
			if unwrapped.Kind == types.KindF32 {
				bits = 32
			}
			c.maxBits = max(c.maxBits, bits)
		} else if unwrapped.IsInteger() {
			if unwrapped.IsSignedInteger() {
				c.hasSigned = true
			} else if unwrapped.IsUnsignedInteger() {
				c.hasUnsigned = true
			}
			c.maxBits = max(c.maxBits, getTypeBits(unwrapped))
		}
	}
	return c, true
}

// unifyNumericTypes finds the smallest numeric type that holds every one of
// resolvedTypes. returnTypes are the original types, used for error messages.
func unifyNumericTypes(
	returnTypes []types.Type,
	resolvedTypes []types.Type,
) (types.Type, error) {
	c, ok := classifyNumericTypes(resolvedTypes)
	if !ok {
		return types.Type{}, codes.TypeMismatch.Errorf(
			"incompatible return types: cannot unify %s and %s",
			returnTypes[0],
			returnTypes[1],
		)
	}
	if c.hasFloat {
		if slices.ContainsFunc(returnTypes, types.Type.IsInteger) {
			return types.Type{}, codes.TypeMismatch.Errorf(
				"mixed integer and floating-point returns are not allowed",
			)
		}
		if c.maxBits > 32 {
			return types.F64(), nil
		}
		return types.F32(), nil
	}
	if c.hasSigned && c.hasUnsigned {
		// A signed type twice as wide holds every value of both.
		return smallestSignedType(2 * c.maxBits), nil
	}
	if c.hasSigned {
		return smallestSignedType(c.maxBits), nil
	}
	return smallestUnsignedType(c.maxBits), nil
}

func smallestSignedType(bits int) types.Type {
	switch {
	case bits <= 8:
		return types.I8()
	case bits <= 16:
		return types.I16()
	case bits <= 32:
		return types.I32()
	default:
		return types.I64()
	}
}

func smallestUnsignedType(bits int) types.Type {
	switch {
	case bits <= 8:
		return types.U8()
	case bits <= 16:
		return types.U16()
	case bits <= 32:
		return types.U32()
	default:
		return types.U64()
	}
}

func getTypeBits(t types.Type) int {
	switch t.Kind {
	case types.KindI8, types.KindU8:
		return 8
	case types.KindI16, types.KindU16:
		return 16
	case types.KindI32, types.KindU32:
		return 32
	case types.KindI64, types.KindU64:
		return 64
	case types.KindF32:
		return 32
	case types.KindF64:
		return 64
	case types.KindInvalid, types.KindString, types.KindChan, types.KindSeries,
		types.KindVariable, types.KindNumericConstant, types.KindIntegerConstant,
		types.KindFloatConstant, types.KindExactIntegerFloatConstant,
		types.KindFunction, types.KindSequence, types.KindStage, types.KindVarRef,
		types.KindBool, types.KindStruct:
	default:
		panic("unknown type kind " + t.Kind.String())
	}
	return 0
}

func resolveTypeVariableWithContext(
	tv types.Type,
	concreteTypes []types.Type,
) types.Type {
	if tv.Kind != types.KindVariable || tv.Constraint == nil {
		return tv
	}
	switch tv.Constraint.Kind {
	case types.KindIntegerConstant:
		return resolveIntegerLiteral(concreteTypes)
	case types.KindFloatConstant:
		return firstTypeOr(concreteTypes, types.Type.IsFloat, types.F64())
	case types.KindNumericConstant:
		return types.F64()
	case types.KindExactIntegerFloatConstant:
		return firstTypeOr(concreteTypes, types.Type.IsNumeric, types.F64())
	case types.KindInvalid, types.KindU8, types.KindU16, types.KindU32,
		types.KindU64, types.KindI8, types.KindI16, types.KindI32, types.KindI64,
		types.KindF32, types.KindF64, types.KindString, types.KindChan, types.KindSeries,
		types.KindVariable, types.KindFunction, types.KindSequence, types.KindStage,
		types.KindVarRef, types.KindBool, types.KindStruct:
	default:
		panic("unknown type kind " + tv.Constraint.Kind.String())
	}
	return tv
}

// resolveIntegerLiteral picks the type of an integer literal that sits alongside
// concreteTypes. A float wins, since an integer literal coerces to it.
func resolveIntegerLiteral(concreteTypes []types.Type) types.Type {
	if i := slices.IndexFunc(concreteTypes, types.Type.IsFloat); i >= 0 {
		return concreteTypes[i]
	}
	maxBits := 0
	for _, t := range concreteTypes {
		if !t.IsInteger() || t.IsSignedInteger() {
			return types.I32()
		}
		maxBits = max(maxBits, getTypeBits(t))
	}
	return smallestUnsignedType(maxBits)
}

func firstTypeOr(
	ts []types.Type,
	match func(types.Type) bool,
	fallback types.Type,
) types.Type {
	if i := slices.IndexFunc(ts, match); i >= 0 {
		return ts[i]
	}
	return fallback
}
