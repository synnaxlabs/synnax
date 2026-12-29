// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package analyzer checks the semantics of a parsed Arc program. It resolves symbols,
// infers types, and reports diagnostics before compilation.
package analyzer

import (
	"slices"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/body"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/constant"
	"github.com/synnaxlabs/arc/analyzer/constraints"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/flow"
	"github.com/synnaxlabs/arc/analyzer/function"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/analyzer/structs"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/graph"
	"github.com/synnaxlabs/x/set"
	"go.lsp.dev/protocol"
)

func AnalyzeProgram(ctx acontext.Context[parser.IProgramContext]) {
	checkImportOrder(ctx)
	checkModuleRules(ctx)
	collectImports(ctx)
	collectDeclarations(ctx)
	analyzeDeclarations(ctx)
	markExports(ctx)
	propagateCallChannels(ctx.CallEdges)
	statement.PromoteChannelReadLocals(ctx)
	statement.CheckStatefulInitializers(ctx)
	liftReassignedVarReads(ctx)
	detectCallCycles(ctx.CallEdges, ctx.TypeMap, ctx.Diagnostics)
	rejectBodyCallCycles(ctx)
	reportUnusedImports(ctx)
	if ctx.Constraints.HasTypeVariables() {
		if err := ctx.Constraints.Unify(); err != nil {
			addUnificationError(ctx.Diagnostics, err, ctx.AST)
			return
		}
		applyTypeSubstitutionsToSymbols(ctx, ctx.Scope)
		substituteTypeMap(ctx)
	}
	constant.Check(ctx)
	checkFieldValues(ctx)
	checkComputedReads(ctx)
}

// checkFieldValues rejects a field of a struct variable whose value the compiler does
// not fold, because a function cannot read it. It runs after constant.Check, so it can
// skip a value that already has an error.
func checkFieldValues(ctx acontext.Context[parser.IProgramContext]) {
	for _, variable := range ctx.Scope.Children() {
		if !variable.HoldsStruct() {
			continue
		}
		for _, param := range variable.Struct.Type.Inputs {
			field := variable.Field(param.Name)
			if field == nil || !field.IsComputed() || !field.Type.IsValid() {
				continue
			}
			value, ok := field.AST.(parser.IStructFieldValueContext)
			if !ok || hasError(*ctx.Diagnostics, value) {
				continue
			}
			if d, ok := overflow(value.Expression(), field.Type); ok {
				ctx.Diagnostics.Add(d)
				continue
			}
			ctx.Diagnostics.Add(codes.StructValue.Atf(
				value, "the value of field '%s' of struct '%s' must be a constant",
				param.Name, variable.Struct.Name,
			))
		}
	}
}

// overflow returns the error of a literal, or of a cast of one, that is out of the
// range
// of its type, t for a bare literal.
func overflow(
	expr parser.IExpressionContext,
	t types.Type,
) (diagnostics.Diagnostic, bool) {
	if primary := parser.GetPrimaryExpression(expr); primary != nil {
		if cast := primary.TypeCast(); cast != nil {
			if castType, err := atypes.InferFromTypeContext(cast.Type_()); err == nil {
				expr, t = cast.Expression(), castType
			}
		}
	}
	_, err := literal.ParseConst(expr, t)
	if err == nil {
		return diagnostics.Diagnostic{}, false
	}
	d := diagnostics.Error(err, expr)
	return d, d.Code == codes.ConstantOverflow.Code
}

// checkComputedReads rejects a func that reads a computed top-level variable. It runs
// last, so it can skip a variable whose declaration already has an error.
func checkComputedReads(ctx acontext.Context[parser.IProgramContext]) {
	for _, read := range *ctx.VarReads {
		// Lowering rejects a variable with no zero value at its declaration.
		if !read.Var.IsComputed() || types.Zero(read.Var.Type) == nil ||
			hasError(*ctx.Diagnostics, read.Var.AST) {
			continue
		}
		ctx.Diagnostics.Add(codes.NotConstant.Atf(
			read.Site,
			"cannot read '%s': its initializer is not a compile-time constant",
			parser.PrimaryName(read.Site).String(),
		))
	}
}

// hasError reports whether an error diagnostic lies inside node.
func hasError(diags diagnostics.Diagnostics, node antlr.ParserRuleContext) bool {
	span := diagnostics.Errorf(node, "").Range
	return slices.ContainsFunc(diags.Errors(), func(d diagnostics.Diagnostic) bool {
		return !before(d.Range.Start, span.Start) && !before(span.End, d.Range.End)
	})
}

func before(a, b protocol.Position) bool {
	return a.Line < b.Line || (a.Line == b.Line && a.Character < b.Character)
}

// liftReassignedVarReads lifts reassigned-variable reads in synth expressions
// into input params.
func liftReassignedVarReads(ctx acontext.Context[parser.IProgramContext]) {
	for _, c := range ctx.Scope.Root().Children() {
		if c.Kind != symbol.KindFunction || c.AST == nil {
			continue
		}
		switch ast := c.AST.(type) {
		case parser.IExpressionContext:
			flow.LiftVarReads(ctx, c, ast)
		case parser.IFunctionContext:
			for _, arg := range symbol.FunctionArguments(ast) {
				flow.LiftVarReads(ctx, c, arg.Expr)
			}
		}
	}
}

func substituteTypeMap(ctx acontext.Context[parser.IProgramContext]) {
	for node, typ := range ctx.TypeMap {
		ctx.TypeMap[node] = ctx.Constraints.ResolveExpression(typ)
	}
}

func collectDeclarations(ctx acontext.Context[parser.IProgramContext]) {
	structs.CollectDeclarations(ctx)
	function.CollectDeclarations(ctx)
	body.CollectDeclarations(ctx)
}

// propagateCallChannels runs a fixpoint loop over recorded call edges to ensure
// that callee channel accesses are propagated to callers even when the callee is
// declared after the caller in source order (forward references). When a callee
// accesses channels through chan-typed parameters, the ArgChannels on the edge
// remaps those accesses to the actual channels passed at the call site.
//
// ArgChannels is keyed by param index (position), which is resolved to param symbol
// IDs here since all functions are guaranteed to be fully analyzed at this point.
// O(N * C * E) where N = functions, C = channels, E = call edges.
func propagateCallChannels(edges *[]acontext.CallEdge) {
	type resolvedEdge struct {
		acontext.CallEdge
		paramMap map[int]acontext.ChannelMapping
	}
	resolved := make([]resolvedEdge, len(*edges))
	for i, edge := range *edges {
		resolved[i] = resolvedEdge{
			CallEdge: edge,
			paramMap: expression.ResolveArgChannels(edge.Callee, edge.ArgChannels),
		}
	}
	changed := true
	for changed {
		changed = false
		for _, edge := range resolved {
			for id, name := range edge.Callee.Channels.Read {
				if mapping, ok := edge.paramMap[int(id)]; ok {
					id, name = mapping.ChannelID, mapping.ChannelName
				}
				if !lo.HasKey(edge.Caller.Channels.Read, id) {
					edge.Caller.Channels.Read[id] = name
					changed = true
				}
			}
			for id, name := range edge.Callee.Channels.Write {
				if mapping, ok := edge.paramMap[int(id)]; ok {
					id, name = mapping.ChannelID, mapping.ChannelName
				}
				if !lo.HasKey(edge.Caller.Channels.Write, id) {
					edge.Caller.Channels.Write[id] = name
					changed = true
				}
			}
		}
	}
}

type callEdgeInfo struct {
	callee   string
	callSite antlr.ParserRuleContext
}

// detectCallCycles finds strongly connected components in the call graph and reports
// an error for any SCC where no node has an exit path. A node is "safe" if its
// function body has at least one execution path that calls no other SCC member.
// O(V + E) for SCC detection, then O(|SCC| * S * K * D) per SCC for exit-path
// analysis where S = statements, K = call sites, D = AST depth.
func detectCallCycles(
	edges *[]acontext.CallEdge,
	typeMap map[antlr.ParserRuleContext]types.Type,
	diag *diagnostics.Diagnostics,
) {
	callGraph := buildCallGraph(*edges)
	adj := make(map[string][]string)
	for name, edgeList := range callGraph {
		for _, e := range edgeList {
			adj[name] = append(adj[name], e.callee)
		}
	}
	for _, scc := range graph.TarjanSCC(adj) {
		if len(scc) == 1 && !hasSelfLoop(callGraph, scc[0]) {
			continue
		}
		sccSet := set.New(scc...)
		if sccHasExit(scc, sccSet, *edges, typeMap) {
			continue
		}
		cycle, closingSite := findCycleInSCC(scc, sccSet, callGraph)
		diag.Add(codes.CircularCall.Atf(
			closingSite,
			"circular function call: %s",
			strings.Join(cycle, " -> "),
		))
	}
}

// buildCallGraph maps each caller to its outgoing edges, sorted by callee name. It keys
// each function by its qualified name, so a call to a module member never matches a
// local function of the same name.
func buildCallGraph(edges []acontext.CallEdge) map[string][]callEdgeInfo {
	callGraph := make(map[string][]callEdgeInfo)
	for _, edge := range edges {
		caller := edge.Caller.QualifiedName()
		callGraph[caller] = append(callGraph[caller], callEdgeInfo{
			callee:   edge.Callee.QualifiedName(),
			callSite: edge.CallSite,
		})
	}
	for _, edgeList := range callGraph {
		slices.SortFunc(edgeList, func(a, b callEdgeInfo) int {
			return strings.Compare(a.callee, b.callee)
		})
	}
	return callGraph
}

func hasSelfLoop(callGraph map[string][]callEdgeInfo, name string) bool {
	for _, e := range callGraph[name] {
		if e.callee == name {
			return true
		}
	}
	return false
}

// sccHasExit returns true if any function in the SCC has an execution path that calls
// no other member of the SCC.
func sccHasExit(
	scc []string,
	sccSet set.Set[string],
	edges []acontext.CallEdge,
	typeMap map[antlr.ParserRuleContext]types.Type,
) bool {
	for _, node := range scc {
		var sites []antlr.ParserRuleContext
		for _, e := range edges {
			if e.Caller.QualifiedName() == node &&
				sccSet.Contains(e.Callee.QualifiedName()) {
				sites = append(sites, e.CallSite)
			}
		}
		if len(sites) == 0 {
			return true
		}
		body := findFuncBody(sites[0])
		if body == nil || !blockAlwaysCalls(body, sites, typeMap, false) {
			return true
		}
	}
	return false
}

// rejectBodyCallCycles reports a named stage or sequence that uses itself, directly
// or through other named stages and sequences.
func rejectBodyCallCycles(ctx acontext.Context[parser.IProgramContext]) {
	var (
		root      = ctx.Scope.Root()
		callGraph = make(map[string][]callEdgeInfo)
		adj       = make(map[string][]string)
		keys      = make(map[*symbol.Symbol]string)
		bodies    = make(map[string]*symbol.Symbol)
	)
	// Two bodies that variables declare can have one name, so a key is a number.
	key := func(body *symbol.Symbol) string {
		k, ok := keys[body]
		if !ok {
			k = strconv.Itoa(len(keys))
			keys[body], bodies[k] = k, body
		}
		return k
	}
	bodyUses(ctx, root, nil, ctx.AST, func(
		holder, callee *symbol.Symbol,
		site antlr.ParserRuleContext,
	) {
		if holder == nil ||
			(callee.Parent != root && parser.BodyVariable(callee.AST) == nil) {
			return
		}
		from, to := key(holder), key(callee)
		callGraph[from] = append(
			callGraph[from],
			callEdgeInfo{callee: to, callSite: site},
		)
		adj[from] = append(adj[from], to)
	})
	for _, scc := range graph.TarjanSCC(adj) {
		cycle, site := findCycleInSCC(scc, set.New(scc...), callGraph)
		if site == nil {
			continue
		}
		names := lo.Map(cycle, func(k string, _ int) string {
			return bodyName(bodies[k])
		})
		d := codes.CircularCall.Atf(
			site, "%s '%s' cannot hold a copy of itself",
			flow.BodyNoun(bodies[cycle[0]]), names[0],
		)
		if len(cycle) > 2 {
			d = d.WithNote("call chain: " + strings.Join(names, " -> "))
		}
		ctx.Diagnostics.Add(d)
	}
}

// bodyName returns the name that an error shows for body.
func bodyName(body *symbol.Symbol) string {
	if declared := parser.BodyVariable(body.AST); declared != nil {
		return declared.IDENTIFIER().GetText()
	}
	return body.Name
}

// bodyUses calls visit with each named stage or sequence that a line under node holds
// a copy of, and the node of the use. A name resolves in the stage or sequence that
// holds it. A variable or a step after an arrow is no use, because the line goes to it.
func bodyUses(
	ctx acontext.Context[parser.IProgramContext],
	scope, holder *symbol.Symbol,
	node antlr.Tree,
	visit func(holder, callee *symbol.Symbol, site antlr.ParserRuleContext),
) {
	var (
		use    antlr.ParserRuleContext
		passed []symbol.Argument
	)
	switch n := node.(type) {
	case parser.IFunctionDeclarationContext:
		return
	case parser.IFunctionContext:
		use, passed = n, symbol.FunctionArguments(n)
	case parser.IFunctionCallSuffixContext:
		passed = symbol.CallArguments(n)
	case parser.ISequenceDeclarationContext:
		scope, holder = declaredBody(scope, holder, n)
	case parser.IStageDeclarationContext:
		scope, holder = declaredBody(scope, holder, n)
	case parser.ISingleInvocationContext:
		if expr := n.Expression(); expr != nil {
			use = expr
		}
	case parser.ILocalVariableContext:
		if n.Expression() == nil {
			break
		}
		callee, _, _ := flow.CopiedBody(ctx.WithScope(scope), n.Expression())
		if callee != nil {
			visit(holder, callee, n)
		}
	}
	if use != nil {
		if callee := flow.UsedBody(ctx.WithScope(scope), use); callee != nil {
			visit(holder, callee, use)
		}
	}
	for _, arg := range passed {
		// The line holds the copy of a call that is an argument, through its callee.
		callee, _, _ := flow.CopiedBody(ctx.WithScope(scope), arg.Expr)
		if callee != nil {
			visit(holder, callee, arg.Expr)
		}
	}
	for i := range node.GetChildCount() {
		bodyUses(ctx, scope, holder, node.GetChild(i), visit)
	}
}

// declaredBody returns the scope of decl, and the body that holds the lines in it.
func declaredBody(
	scope, holder *symbol.Symbol,
	decl antlr.ParserRuleContext,
) (*symbol.Symbol, *symbol.Symbol) {
	own := declaredScope(scope, decl)
	// A named body in a body is a part of its holder.
	if own != scope &&
		(own.IsTemplate() || holder == nil && parser.BodyVariable(decl) != nil) {
		holder = own
	}
	return own, holder
}

// declaredScope returns the scope that decl declares under scope, or scope when it
// declares none.
func declaredScope(scope *symbol.Symbol, decl antlr.ParserRuleContext) *symbol.Symbol {
	if own, err := scope.GetChildByParserRule(decl); err == nil {
		return own
	}
	return scope
}

// findCycleInSCC finds a simple cycle within the SCC for error reporting and returns
// the cycle as a list of names (ending with the start node) and the closing call site.
// O(|SCC| + edges within SCC). Only called for error SCCs.
func findCycleInSCC(
	scc []string,
	sccSet set.Set[string],
	graph map[string][]callEdgeInfo,
) ([]string, antlr.ParserRuleContext) {
	start := scc[0]

	if len(scc) == 1 {
		for _, e := range graph[start] {
			if e.callee == start {
				return []string{start, start}, e.callSite
			}
		}
		return []string{start, start}, nil
	}

	visited := make(set.Set[string])
	var path []string
	var closingSite antlr.ParserRuleContext

	var dfs func(node string) bool
	dfs = func(node string) bool {
		visited.Add(node)
		path = append(path, node)
		for _, e := range graph[node] {
			if !sccSet.Contains(e.callee) {
				continue
			}
			if e.callee == start && len(path) > 1 {
				path = append(path, start)
				closingSite = e.callSite
				return true
			}
			if !visited.Contains(e.callee) {
				if dfs(e.callee) {
					return true
				}
			}
		}
		path = path[:len(path)-1]
		visited.Remove(node)
		return false
	}

	dfs(start)
	return path, closingSite
}

// blockAlwaysCalls returns true if every execution path through the block reaches at
// least one of the given call sites. When loop is true, the block is the body of a
// loop, and a 'break' or 'continue' also ends the path. O(S * K * D) where S =
// statements, K = call sites, D = AST depth.
func blockAlwaysCalls(
	block parser.IBlockContext,
	sites []antlr.ParserRuleContext,
	typeMap map[antlr.ParserRuleContext]types.Type,
	loop bool,
) bool {
	if block == nil {
		return false
	}
	for _, stmt := range block.AllStatement() {
		if stmt.ReturnStatement() != nil {
			return containsSite(stmt, sites, typeMap)
		}
		if stmt.BreakStatement() != nil || stmt.ContinueStatement() != nil {
			return false
		}
		if ifStmt := stmt.IfStatement(); ifStmt != nil {
			if containsSite(ifStmt.Expression(), sites, typeMap) ||
				ifAlwaysCalls(ifStmt, sites, typeMap, loop) {
				return true
			}
			if canExit(ifStmt, loop) {
				return false
			}
			continue
		}
		if forStmt := stmt.ForStatement(); forStmt != nil {
			if forAlwaysCalls(forStmt, sites, typeMap) {
				return true
			}
			if canExit(forStmt, false) {
				return false
			}
			continue
		}
		if containsSite(stmt, sites, typeMap) {
			return true
		}
	}
	return false
}

// forAlwaysCalls returns true if the for-statement always reaches a call site in its
// clause, or in its body when the body always runs.
func forAlwaysCalls(
	forStmt parser.IForStatementContext,
	sites []antlr.ParserRuleContext,
	typeMap map[antlr.ParserRuleContext]types.Type,
) bool {
	clause := forStmt.ForClause()
	if containsSite(clause, sites, typeMap) {
		return true
	}
	// A loop with no clause runs its body at least once. Any other loop can run its
	// body zero times.
	return (clause == nil || clause.GetChildCount() == 0) &&
		blockAlwaysCalls(forStmt.Block(), sites, typeMap, true)
}

// ifAlwaysCalls returns true if all branches of the if-statement always reach a call
// site.
func ifAlwaysCalls(
	ifStmt parser.IIfStatementContext,
	sites []antlr.ParserRuleContext,
	typeMap map[antlr.ParserRuleContext]types.Type,
	loop bool,
) bool {
	if !blockAlwaysCalls(ifStmt.Block(), sites, typeMap, loop) {
		return false
	}
	for _, elseIf := range ifStmt.AllElseIfClause() {
		if containsSite(elseIf.Expression(), sites, typeMap) {
			return true
		}
		if !blockAlwaysCalls(elseIf.Block(), sites, typeMap, loop) {
			return false
		}
	}
	return ifStmt.ElseClause() != nil &&
		blockAlwaysCalls(ifStmt.ElseClause().Block(), sites, typeMap, loop)
}

// canExit returns true if node holds a 'return' at any depth. When loop is true, a
// 'break' or 'continue' at any depth also counts.
func canExit(node antlr.Tree, loop bool) bool {
	switch node.(type) {
	case parser.IReturnStatementContext:
		return true
	case parser.IBreakStatementContext, parser.IContinueStatementContext:
		if loop {
			return true
		}
	}
	for i := range node.GetChildCount() {
		if canExit(node.GetChild(i), loop) {
			return true
		}
	}
	return false
}

// containsSite returns true if node always evaluates at least one call site when it
// runs. A site in a right operand of a boolean 'and' or 'or' does not count, since
// short-circuit evaluation can skip it.
func containsSite(
	node antlr.Tree,
	sites []antlr.ParserRuleContext,
	typeMap map[antlr.ParserRuleContext]types.Type,
) bool {
	if node == nil {
		return false
	}
	for _, site := range sites {
		if alwaysEvaluated(site, node, typeMap) {
			return true
		}
	}
	return false
}

// alwaysEvaluated returns true if child is a descendant of ancestor in the AST and
// no short-circuit operator between them can skip child. O(D).
func alwaysEvaluated(
	child, ancestor antlr.Tree,
	typeMap map[antlr.ParserRuleContext]types.Type,
) bool {
	prev, node := child, child.GetParent()
	for node != nil {
		switch node.(type) {
		case parser.ILogicalOrExpressionContext, parser.ILogicalAndExpressionContext:
			if node.GetChild(0) != prev && !leftIsSeries(node, typeMap) {
				return false
			}
		}
		if node == ancestor {
			return true
		}
		prev, node = node, node.GetParent()
	}
	return false
}

// leftIsSeries returns true if the left operand of an 'and' or 'or' is a series. The
// compiler evaluates every operand of a series 'and' or 'or'.
func leftIsSeries(
	node antlr.Tree,
	typeMap map[antlr.ParserRuleContext]types.Type,
) bool {
	var eqs []parser.IEqualityExpressionContext
	switch n := node.(type) {
	case parser.ILogicalOrExpressionContext:
		eqs = n.LogicalAndExpression(0).AllEqualityExpression()
	case parser.ILogicalAndExpressionContext:
		eqs = []parser.IEqualityExpressionContext{n.EqualityExpression(0)}
	}
	for _, eq := range eqs {
		for _, rel := range eq.AllRelationalExpression() {
			if typeMap[rel].Kind == types.KindSeries {
				return true
			}
		}
	}
	return false
}

// findFuncBody walks up from a call site to the enclosing function declaration and
// returns its body block. O(D).
func findFuncBody(callSite antlr.ParserRuleContext) parser.IBlockContext {
	node := callSite.GetParent()
	for node != nil {
		if funcDecl, ok := node.(parser.IFunctionDeclarationContext); ok {
			return funcDecl.Block()
		}
		node = node.GetParent()
	}
	return nil
}

func analyzeTopLevelAssignment(ctx acontext.Context[parser.IAssignmentContext]) {
	target := parser.AssignmentName(ctx.AST)
	name := target.String()
	sym, err := ctx.ResolveName(target)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return
	}
	if !ctx.RejectTopLevel(sym, name) {
		body.RejectReactiveAssignment(ctx, sym)
	}
}

func analyzeDeclarations(ctx acontext.Context[parser.IProgramContext]) {
	for _, item := range ctx.AST.AllTopLevelItem() {
		if funcDecl := item.FunctionDeclaration(); funcDecl != nil {
			function.Analyze(ctx.Child(funcDecl))
		} else if flowStmt := item.FlowStatement(); flowStmt != nil {
			flow.Analyze(ctx.Child(flowStmt))
		} else if decl := parser.DeclarationOf(item); decl != nil {
			switch decl := decl.(type) {
			case parser.ISequenceDeclarationContext:
				body.AnalyzeSequence(ctx.Child(decl))
			case parser.IStageDeclarationContext:
				body.AnalyzeTopLevelStage(ctx.Child(decl))
			}
		} else if varDecl := item.VariableDeclaration(); varDecl != nil {
			body.AnalyzeVariableDeclaration(ctx.Child(varDecl))
		} else if assign := item.Assignment(); assign != nil {
			analyzeTopLevelAssignment(ctx.Child(assign))
		}
	}
	body.AnalyzeAnonymous(ctx)
}

func AnalyzeBlock(ctx acontext.Context[parser.IBlockContext]) {
	statement.AnalyzeBlock(ctx)
	if ctx.Constraints.HasTypeVariables() {
		if err := ctx.Constraints.Unify(); err != nil {
			addUnificationError(ctx.Diagnostics, err, ctx.AST)
			return
		}
		applyTypeSubstitutionsToSymbols(ctx, ctx.Scope)
	}
}

func applyTypeSubstitutionsToSymbols[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	scope *symbol.Symbol,
) {
	if scope.Type.IsValid() {
		scope.Type = ctx.Constraints.ApplySubstitutions(scope.Type)
	}
	for _, child := range scope.Children() {
		applyTypeSubstitutionsToSymbols(ctx, child)
	}
}

func addUnificationError(
	diag *diagnostics.Diagnostics,
	err error,
	fallbackCtx antlr.ParserRuleContext,
) {
	ue, ok := errors.AsType[*constraints.UnificationError](err)
	if ok && ue.Constraint != nil && ue.Constraint.Source != nil {
		diag.Add(diagnostics.Error(err, ue.Constraint.Source))
	} else {
		diag.Add(diagnostics.Error(err, fallbackCtx))
	}
}
