// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package body analyzes the sequences and stages of an Arc program. It declares them in
// the symbol table and checks their bodies.
package body

import (
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/flow"
	"github.com/synnaxlabs/arc/analyzer/function"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"go.lsp.dev/protocol"
)

// RejectReactiveAssignment reports that '=' cannot write to target in a reactive scope.
// A flow must be used instead.
func RejectReactiveAssignment(
	ctx context.Context[parser.IAssignmentContext],
	target *symbol.Symbol,
) {
	assign := ctx.AST
	name := parser.AssignmentName(assign).String()
	diag := codes.AssignmentTarget.Atf(
		assign,
		"use '<value> -> %s' to write to '%s'",
		name,
		name,
	)
	ctx.Diagnostics.Add(withFlowWrite(ctx, target, diag))
}

// withFlowWrite gives diag the fix that changes the assignment of ctx to a flow that
// writes target.
func withFlowWrite(
	ctx context.Context[parser.IAssignmentContext],
	target *symbol.Symbol,
	diag diagnostics.Diagnostic,
) diagnostics.Diagnostic {
	assign := ctx.AST
	// A module cannot have a top-level flow, so it gets no fix.
	if ctx.Module || assign.IndexOrSlice() != nil {
		return diag
	}
	name := parser.AssignmentName(assign).String()
	value := parser.GetExpressionText(assign.Expression())
	if compound := assign.CompoundOp(); compound != nil {
		op := strings.TrimSuffix(compound.GetText(), "=")
		// A flow that reads the channel that it writes triggers itself.
		if !target.IsLiteral() ||
			!takesOperator(ctx.Constraints.ApplySubstitutions(target.Type), op) {
			return diag
		}
		if !isOperand(assign.Expression()) {
			value = "(" + value + ")"
		}
		value = name + " " + op + " " + value
	}
	write := value + " -> " + name
	return diag.WithEdits("Change to `"+write+"`", formatter.Replace(assign, write))
}

// takesOperator reports whether the arithmetic operator op works on a value of type t.
func takesOperator(t types.Type, op string) bool {
	switch {
	case t.Kind == types.KindSeries:
		// A flow cannot write a series to a variable.
		return false
	case t.Kind == types.KindString:
		return op == "+"
	case t.IsFloat() || untypedFloat(t):
		// The compiler has no modulo for a float that is not in a series.
		return op != "%"
	default:
		return t.IsNumeric()
	}
}

// untypedFloat reports whether t is the type of a literal that defaults to a float.
func untypedFloat(t types.Type) bool {
	return t.Kind == types.KindVariable && t.Constraint != nil &&
		t.Constraint.Kind != types.KindIntegerConstant
}

// isOperand reports whether node is one operand with no operator outside it.
func isOperand(node antlr.Tree) bool {
	for {
		if _, ok := node.(parser.IPostfixExpressionContext); ok {
			return true
		}
		if node.GetChildCount() != 1 {
			return false
		}
		node = node.GetChild(0)
	}
}

// analyzeReactiveAssignment type-checks an '=' reassignment by the target's kind.
func analyzeReactiveAssignment[T antlr.ParserRuleContext](
	ctx context.Context[T],
	assign parser.IAssignmentContext,
) {
	sym, err := ctx.ResolveName(parser.AssignmentName(assign))
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, assign))
		return
	}
	if assign.CompoundOp() != nil || assign.IndexOrSlice() != nil {
		kind := "variable"
		if sym.Kind == symbol.KindChannel || sym.IsChannelReadWrite() {
			kind = "channel"
		}
		statement := "compound"
		if assign.IndexOrSlice() != nil {
			statement = "indexed"
		}
		diag := codes.AssignmentTarget.Atf(assign,
			"%s assignment to a %s is not supported", statement, kind)
		ctx.Diagnostics.Add(withFlowWrite(ctx.Child(assign), sym, diag))
		return
	}
	switch {
	case sym.IsSequenceInput() && sym.Type.Kind != types.KindChan:
		ctx.Diagnostics.Add(codes.AssignmentTarget.Atf(assign,
			"cannot reassign parameter '%s'", sym.Name))
	case sym.IsChannelReadWrite():
		target, ok := channelRebindTarget(ctx, assign.Expression())
		if !ok {
			RejectReactiveAssignment(ctx.Child(assign), sym)
			return
		}
		analyzeRebind(ctx.Child(assign), sym, target)
	case sym.IsValueVariable():
		statement.AnalyzeAssignment(ctx.Child(assign))
		if expr := assign.Expression(); expr != nil &&
			statement.CastConstValue(ctx, expr, sym.Type) == nil {
			flow.AnalyzeSingleExpression(ctx.Child(expr))
			flow.BindOutput(ctx, expr, sym.Type.UnwrapChan())
		}
	default:
		RejectReactiveAssignment(ctx.Child(assign), sym)
	}
}

// analyzeRebind re-points a channel alias at the channel rhs, recording rhs for read
// and write routing. It rejects a top-level alias and a channel of another type.
func analyzeRebind(
	ctx context.Context[parser.IAssignmentContext],
	alias, rhs *symbol.Symbol,
) {
	if ctx.RejectTopLevel(alias, alias.Name) {
		return
	}
	if !types.Equal(alias.Type.Unwrap(), rhs.Type.Unwrap()) {
		ctx.Diagnostics.Add(codes.TypeMismatch.Atf(ctx.AST,
			"type mismatch: cannot rebind '%s' (%s) to '%s' (%s)",
			alias.Name, alias.Type, rhs.Name, rhs.Type))
		return
	}
	alias.Reassigned = true
	if alias.Channels.Write == nil {
		alias.Channels = types.NewChannels()
	}
	key := uint32(rhs.ID)
	if rhs.SourceID != nil {
		key = uint32(*rhs.SourceID)
	}
	alias.Channels.Read[key] = rhs.Name
	alias.Channels.Write[key] = rhs.Name
}

// channelRebindTarget resolves expr to the global channel a channel read/write rebind
// targets, reporting ok=false when expr is not a bare reference to a channel.
func channelRebindTarget[T antlr.ParserRuleContext](
	ctx context.Context[T],
	expr parser.IExpressionContext,
) (*symbol.Symbol, bool) {
	if expr == nil {
		return nil, false
	}
	n := parser.ExpressionName(expr)
	if n.Head == "" {
		return nil, false
	}
	sym, err := ctx.ResolveName(n)
	if err != nil {
		return nil, false
	}
	if sym.Kind != symbol.KindChannel || sym.Type.Kind != types.KindChan {
		return nil, false
	}
	return sym, true
}

// CollectDeclarations registers all sequences and their children in the symbol table.
// This is called during the first pass of AnalyzeProgram to establish scopes before
// analyzing function bodies that may reference sequences or stages.
func CollectDeclarations(ctx context.Context[parser.IProgramContext]) {
	var bodies []func()
	for _, item := range ctx.AST.AllTopLevelItem() {
		decl := parser.DeclarationOf(item)
		if scope := collectDecl(ctx, decl, ctx.Scope); scope != nil {
			bodies = append(bodies, func() { collectBodies(ctx, decl.Body(), scope) })
		}
	}
	// A name in a body conflicts with a top-level name above or below it.
	for _, collect := range bodies {
		collect()
	}
	desugarAnonymousDecls(ctx)
}

// desugarAnonymousDecls registers a synth scope under the lexically enclosing
// scope for each anonymous stage/sequence body used as a flow target.
func desugarAnonymousDecls(ctx context.Context[parser.IProgramContext]) {
	counter := 0
	var walk func(enclosing *symbol.Symbol, node antlr.Tree)
	walk = func(enclosing *symbol.Symbol, node antlr.Tree) {
		if fn, ok := node.(parser.IFlowNodeContext); ok {
			if decl := parser.DeclarationOf(fn); decl != nil {
				if synth := registerAnonymousBody(
					ctx,
					enclosing,
					decl,
					&counter,
				); synth != nil {
					walk(synth, decl)
				}
				return
			}
		}
		next := enclosing
		var decl antlr.ParserRuleContext
		switch n := node.(type) {
		case parser.ISequenceDeclarationContext:
			decl = n
		case parser.IStageDeclarationContext:
			decl = n
		}
		if decl != nil {
			if c, err := enclosing.GetChildByParserRule(decl); err == nil {
				next = c
			}
		}
		for i := range node.GetChildCount() {
			walk(next, node.GetChild(i))
		}
	}
	walk(ctx.Scope, ctx.AST)
}

// registerAnonymousBody registers a synth scope under parentScope for an anonymous
// routing case body; named bodies emit a diagnostic and return nil.
func registerAnonymousBody(
	ctx context.Context[parser.IProgramContext],
	parentScope *symbol.Symbol,
	decl parser.Declaration,
	counter *int,
) *symbol.Symbol {
	kind := "sequence"
	if _, ok := decl.(parser.IStageDeclarationContext); ok {
		kind = "stage"
	}
	collectParameters(ctx, decl, "", "", "a "+kind+" in a flow")
	if decl.IDENTIFIER() != nil {
		ctx.Diagnostics.Add(namedFlowBody(decl))
		return nil
	}
	synth, err := parentScope.Add(ctx, symbol.Symbol{
		Name: ir.AnonymousPrefix + strconv.Itoa(*counter),
		Kind: symbol.KindSequence,
		Type: types.Sequence(),
		AST:  decl,
	})
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, decl))
		return nil
	}
	*counter++
	collectBodies(ctx, decl.Body(), synth)
	return synth
}

// CollectParameterTypes resolves the name in each stage or sequence parameter type.
func CollectParameterTypes(ctx context.Context[parser.IProgramContext]) {
	for _, item := range ctx.AST.AllTopLevelItem() {
		decl := parser.DeclarationOf(item)
		if decl == nil || decl.InputList() == nil {
			continue
		}
		// A declaration with an error has no scope.
		if scope, err := ctx.Scope.GetChildByParserRule(decl); err == nil {
			collectBodyTypes(ctx, decl, scope)
		}
	}
}

// collectBodyTypes keeps on scope what the type of each parameter of decl names.
func collectBodyTypes(
	ctx context.Context[parser.IProgramContext],
	decl parser.Declaration,
	scope *symbol.Symbol,
) {
	if len(scope.Type.Inputs) == 0 {
		return
	}
	for _, input := range decl.InputList().AllInput() {
		var (
			t        = input.BodyType()
			bodyType *symbol.Symbol
		)
		switch {
		case t == nil:
		case t.MemberList() != nil:
			bodyType = memberListType(ctx, t, scope)
		case t.Identifier() != nil:
			bodyType = namedBodyType(ctx, t)
		}
		if bodyType == nil {
			continue
		}
		if scope.BodyTypes == nil {
			scope.BodyTypes = make(map[string]*symbol.Symbol)
		}
		scope.BodyTypes[input.IDENTIFIER().GetText()] = bodyType
	}
}

// namedBodyType returns the stage or sequence that the name in t names, or nil.
func namedBodyType(
	ctx context.Context[parser.IProgramContext],
	t parser.IBodyTypeContext,
) *symbol.Symbol {
	n := parser.IdentifierName(t.Identifier())
	named, err := ctx.Scope.ResolveMember(ctx, n.Head, n.Tail)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, t.Identifier()))
		return nil
	}
	if kind := bodyKeyword(t); !named.IsTemplate() || flow.BodyNoun(named) != kind {
		ctx.Diagnostics.Add(codes.BodyDeclaration.Atf(
			t.Identifier(), "'%s' is not a %s", n.String(), kind,
		))
		return nil
	}
	return named
}

// memberListType returns the list of members in t, for a parameter of holder, or nil.
func memberListType(
	ctx context.Context[parser.IProgramContext],
	t parser.IBodyTypeContext,
	holder *symbol.Symbol,
) *symbol.Symbol {
	if t.STAGE() != nil {
		ctx.Diagnostics.Add(codes.BodyDeclaration.Atf(
			t.MemberList(), "a stage parameter cannot have a list of members",
		))
		return nil
	}
	// The list is no child of holder, so no name resolves to it.
	list := &symbol.Symbol{
		Kind:   symbol.KindSequence,
		Type:   types.Sequence(),
		AST:    t.MemberList(),
		Parent: holder,
	}
	addListedMembers(ctx, t.MemberList(), list)
	return list
}

// addListedMembers adds each member that list names to holder.
func addListedMembers(
	ctx context.Context[parser.IProgramContext],
	list parser.IMemberListContext,
	holder *symbol.Symbol,
) {
	for _, m := range list.AllMemberType() {
		name := m.IDENTIFIER().GetText()
		if existing := holder.FindChild(name); existing != nil {
			ctx.Diagnostics.Add(diagnostics.Error(existing.NameConflict(), m))
			continue
		}
		member := &symbol.Symbol{
			Name: name,
			Kind: symbol.KindStage,
			Type: types.Stage(),
			AST:  m,
		}
		if m.SEQUENCE() != nil {
			member.Kind, member.Type = symbol.KindSequence, types.Sequence()
		}
		holder.AddChild(member)
		if nested := m.MemberList(); nested != nil {
			addListedMembers(ctx, nested, member)
		}
	}
}

// bodyKeyword returns the word stage or sequence that starts the parameter type t.
func bodyKeyword(t parser.IBodyTypeContext) string {
	if t.STAGE() != nil {
		return "stage"
	}
	return "sequence"
}

// collectBodies registers each stage and sequence that body declares under scope.
func collectBodies[T antlr.ParserRuleContext](
	ctx context.Context[T],
	body parser.IBodyContext,
	scope *symbol.Symbol,
) {
	for _, item := range parser.BodyItems(body) {
		decl := parser.DeclarationOf(item)
		if nested := collectDecl(ctx, decl, scope); nested != nil {
			collectBodies(ctx, decl.Body(), nested)
		}
	}
}

// collectDecl registers the stage or sequence decl under parent and returns its scope.
func collectDecl[T antlr.ParserRuleContext](
	ctx context.Context[T],
	decl parser.Declaration,
	parent *symbol.Symbol,
) *symbol.Symbol {
	switch decl := decl.(type) {
	case parser.IStageDeclarationContext:
		return collectStageDecl(ctx.Child(decl), parent)
	case parser.ISequenceDeclarationContext:
		return collectSequenceDecl(ctx.Child(decl), parent)
	}
	return nil
}

// namedFlowBody returns the diagnostic for decl, with the fix that removes its name.
func namedFlowBody(decl parser.Declaration) diagnostics.Diagnostic {
	return codes.NamedFlowBody.At(decl).WithEdits(
		"Remove name", formatter.RemoveToken(decl.IDENTIFIER().GetSymbol()),
	)
}

// AnalyzeAnonymous analyzes every synth anonymous scope in the tree; must run
// after the top-level analyze loop so bodies can resolve forward references.
func AnalyzeAnonymous(ctx context.Context[parser.IProgramContext]) {
	var walk func(parent *symbol.Symbol)
	walk = func(parent *symbol.Symbol) {
		for _, child := range parent.Children() {
			if strings.HasPrefix(child.Name, ir.AnonymousPrefix) {
				switch decl := child.AST.(type) {
				case parser.IStageDeclarationContext:
					AnalyzeTopLevelStage(ctx.Child(decl).WithScope(parent))
				case parser.ISequenceDeclarationContext:
					AnalyzeSequence(ctx.Child(decl).WithScope(parent))
				}
			}
			walk(child)
		}
	}
	walk(ctx.Scope)
}

// parentheses returns the range of the parentheses of decl, and the range that also
// has the blanks between the name and the parentheses.
func parentheses(decl parser.Declaration) (list, withBlanks protocol.Range) {
	open, closed := decl.LPAREN().GetSymbol(), decl.RPAREN().GetSymbol()
	list.Start = protocol.Position{
		Line:      uint32(open.GetLine() - 1),
		Character: uint32(open.GetColumn()),
	}
	list.End = protocol.Position{
		Line:      uint32(closed.GetLine() - 1),
		Character: uint32(closed.GetColumn() + 1),
	}
	withBlanks = list
	for input, i := open.GetInputStream(), open.GetStart()-1; i >= 0; i-- {
		if c := input.GetText(i, i); c != " " && c != "\t" {
			break
		}
		withBlanks.Start.Character--
	}
	return list, withBlanks
}

// emptyParameters returns the diagnostic for the empty parentheses of decl.
func emptyParameters(decl parser.Declaration) diagnostics.Diagnostic {
	list, withBlanks := parentheses(decl)
	return codes.BodyDeclaration.Atf(decl, "a parameter list cannot be empty").
		WithRange(list.Start, list.End).
		WithNote("add a parameter or remove the parentheses").
		WithEdits("Remove the empty parentheses", protocol.TextEdit{Range: withBlanks})
}

// extraParameters returns the diagnostic for the parameters of decl, which who cannot
// declare, with the fix that removes them.
func extraParameters(decl parser.Declaration, who string) diagnostics.Diagnostic {
	_, withBlanks := parentheses(decl)
	return codes.BodyDeclaration.Atf(
		decl.InputList(), "%s cannot declare parameters", who,
	).WithEdits("Remove the parameters", protocol.TextEdit{Range: withBlanks})
}

// collectParameters returns the parameters of a named top-level sequence or stage. A
// declaration that is not at the top level gives holder, which names what holds it.
func collectParameters[T antlr.ParserRuleContext](
	ctx context.Context[T],
	decl parser.Declaration,
	kind, name, holder string,
) types.Params {
	if decl == nil {
		return nil
	}
	inputList := decl.InputList()
	if inputList == nil {
		if decl.LPAREN() != nil {
			ctx.Diagnostics.Add(emptyParameters(decl))
		}
		return nil
	}
	if holder != "" {
		ctx.Diagnostics.Add(extraParameters(decl, holder))
		return nil
	}
	if name == "" {
		ctx.Diagnostics.Add(codes.BodyDeclaration.Atf(inputList,
			"a %s with parameters needs a name", kind))
		return nil
	}
	for _, input := range inputList.AllInput() {
		lit := input.Literal()
		if lit == nil {
			continue
		}
		var noun string
		if t := input.Type_(); t != nil && t.ChannelType() != nil {
			noun = "channel"
		} else if t := input.BodyType(); t != nil {
			noun = bodyKeyword(t)
		} else {
			continue
		}
		ctx.Diagnostics.Add(codes.BodyDeclaration.Atf(
			lit,
			"%s parameter '%s' cannot have a default",
			noun,
			input.IDENTIFIER().GetText(),
		))
	}
	var inputs types.Params
	function.CollectInputs(ctx, inputList, &inputs)
	return inputs
}

// memberHolder names the members of the stage or sequence parent, or is empty for top.
func memberHolder(top, parent *symbol.Symbol) string {
	if parent == top {
		return ""
	}
	return flow.BodyNoun(parent) + " members"
}

// collectSequenceDecl registers a sequence and returns its scope, nil on an error.
// Anonymous sequences (no IDENTIFIER) get a synthetic name from
// AutoName so the scope is still addressable via GetChildByParserRule.
func collectSequenceDecl(
	ctx context.Context[parser.ISequenceDeclarationContext],
	parentScope *symbol.Symbol,
) *symbol.Symbol {
	name := ""
	if id := ctx.AST.IDENTIFIER(); id != nil {
		name = id.GetText()
	}
	t := types.Sequence()
	t.Inputs = collectParameters(
		ctx, ctx.AST, "sequence", name, memberHolder(ctx.Scope, parentScope),
	)
	seqScope, err := parentScope.Add(ctx, symbol.Symbol{
		Name: name,
		Kind: symbol.KindSequence,
		Type: t,
		AST:  ctx.AST,
	})
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return nil
	}
	if name == "" {
		seqScope.AutoName("seq_")
	}
	return seqScope
}

// collectStageDecl registers a stage and returns its scope, nil on an error.
// Anonymous stages get a synthetic name so they remain addressable.
func collectStageDecl(
	ctx context.Context[parser.IStageDeclarationContext],
	parentScope *symbol.Symbol,
) *symbol.Symbol {
	stageName := ""
	if id := ctx.AST.IDENTIFIER(); id != nil {
		stageName = id.GetText()
	}
	t := types.Stage()
	t.Inputs = collectParameters(
		ctx, ctx.AST, "stage", stageName, memberHolder(ctx.Scope, parentScope),
	)
	stageScope, err := parentScope.Add(ctx, symbol.Symbol{
		Name: stageName,
		Kind: symbol.KindStage,
		Type: t,
		AST:  ctx.AST,
	})
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return nil
	}
	if stageName == "" {
		stageScope.AutoName("stage_")
	}
	return stageScope
}

// analyzeBody analyzes the items of a stage or sequence body in ctx.Scope, and flags
// each declaration that follows a step.
func analyzeBody[T antlr.ParserRuleContext](
	ctx context.Context[T],
	body parser.IBodyContext,
) {
	sawStep := false
	for _, item := range parser.BodyItems(body) {
		varDecl := item.VariableDeclaration()
		if varDecl == nil {
			sawStep = true
		} else {
			statement.AnalyzeVariableDeclaration(ctx.Child(varDecl))
			if sawStep {
				ctx.Diagnostics.Add(codes.DeclarationAfterStep.At(varDecl))
			}
		}
		decl := parser.DeclarationOf(item)
		switch decl := decl.(type) {
		case parser.IStageDeclarationContext:
			analyzeStage(ctx.Child(decl))
		case parser.ISequenceDeclarationContext:
			AnalyzeSequence(ctx.Child(decl))
		}
		if assign := item.Assignment(); assign != nil {
			analyzeReactiveAssignment(ctx, assign)
		}
		if flowStmt := item.FlowStatement(); flowStmt != nil {
			flow.Analyze(ctx.Child(flowStmt))
		}
		if single := item.SingleInvocation(); single != nil {
			analyzeSingleInvocation(ctx.Child(single))
		}
	}
}

// AnalyzeSequence performs second-pass semantic analysis on a sequence declaration.
func AnalyzeSequence(ctx context.Context[parser.ISequenceDeclarationContext]) {
	seqScope, err := context.ResolveOwnScope(ctx)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return
	}
	ctx = ctx.WithScope(seqScope)
	function.AddInputsToScope(ctx, ctx.AST.InputList(), seqScope)
	analyzeBody(ctx, ctx.AST.Body())
}

// AnalyzeTopLevelStage performs semantic analysis on a top-level stage declaration.
func AnalyzeTopLevelStage(ctx context.Context[parser.IStageDeclarationContext]) {
	analyzeStage(ctx)
}

func analyzeStage(ctx context.Context[parser.IStageDeclarationContext]) {
	// Top-level stages have no owned child scope; keep ctx.Scope when absent.
	if stageScope, err := context.ResolveOwnScope(ctx); err == nil {
		ctx = ctx.WithScope(stageScope)
		function.AddInputsToScope(ctx, ctx.AST.InputList(), stageScope)
	}
	analyzeBody(ctx, ctx.AST.Body())
}

func analyzeSingleInvocation(ctx context.Context[parser.ISingleInvocationContext]) {
	if fn := ctx.AST.Function(); fn != nil {
		flow.AnalyzeSingleFunction(ctx.Child(fn))
		return
	}
	if expr := ctx.AST.Expression(); expr != nil {
		if flow.AnalyzeBodyName(ctx.Child(expr)) {
			return
		}
		flow.AnalyzeSingleExpression(ctx.Child(expr))
	}
}
