// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package expression_test

import (
	"context"
	"testing"

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	aexpression "github.com/synnaxlabs/arc/analyzer/expression"
	ccontext "github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/expression"
	"github.com/synnaxlabs/arc/compiler/resolve"
	. "github.com/synnaxlabs/arc/compiler/testutil"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func expectExpression(
	bCtx SpecContext,
	expression string,
	expectedType types.Type,
	expectedOpcodes ...any,
) {
	GinkgoHelper()
	bytecode, exprType := compileExpression(bCtx, expression)
	Expect(bytecode).To(MatchOpcodes(expectedOpcodes...))
	Expect(exprType).To(Equal(expectedType))
}

func compileExpression(bCtx context.Context, source string) ([]byte, types.Type) {
	return compileWithCtx(NewContext(bCtx), source)
}

// expectCompileError compiles source in a scope holding series "s" (i64), "b"
// (bool), and "f" (f64), asserting the compile fails with a message containing substr.
func expectCompileError(bCtx SpecContext, source, substr string) {
	GinkgoHelper()
	ctx := NewContext(bCtx)
	MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
		Name: "s",
		Kind: symbol.KindVariable,
		Type: types.Series(types.I64()),
	}))
	MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
		Name: "b",
		Kind: symbol.KindVariable,
		Type: types.Series(types.Bool()),
	}))
	MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
		Name: "f",
		Kind: symbol.KindVariable,
		Type: types.Series(types.F64()),
	}))
	expr := MustSucceed(parser.ParseExpression(source))
	Expect(expression.Compile(ctx.Child(expr))).Error().
		To(MatchError(ContainSubstring(substr)))
}

func compileWithCtx(
	ctx ccontext.Context[antlr.ParserRuleContext],
	source string,
) ([]byte, types.Type) {
	var (
		expr = MustSucceedWithOffset[parser.IExpressionContext](
			2,
		)(
			parser.ParseExpression(source),
		)
		exprType = MustSucceedWithOffset[types.Type](
			2,
		)(expression.Compile(ctx.Child(expr)))
	)
	return FinalizeContext(ctx), exprType
}

func compileWithCtxAndHint(
	ctx ccontext.Context[antlr.ParserRuleContext],
	source string,
	hint types.Type,
) ([]byte, types.Type) {
	expr := MustSucceedWithOffset[parser.IExpressionContext](
		2,
	)(
		parser.ParseExpression(source),
	)
	if hint.Kind == types.KindSeries {
		if lit := parser.GetLiteral(expr); lit != nil {
			if series := lit.SeriesLiteral(); series != nil {
				ctx.TypeMap[series] = hint
			}
		}
	}
	exprType := MustSucceedWithOffset[types.Type](
		2,
	)(expression.Compile(ctx.Child(expr)))
	return FinalizeContext(ctx), exprType
}

// autoImportSTL adds a KindModuleAlias child to root for every module in
// the ambient prelude, so expression-level tests can reference module
// members like `time.now()` without an explicit import statement.
func autoImportSTL(bCtx context.Context, root *symbol.Symbol) {
	GinkgoHelper()
	if root.Parent == nil || root.Parent.Kind != symbol.KindAmbient {
		return
	}
	for _, child := range root.Parent.Children() {
		if child.Kind != symbol.KindModule {
			continue
		}
		MustSucceed(root.Add(bCtx, symbol.Symbol{
			Name: child.Name, Kind: symbol.KindModuleAlias, Target: child,
		}))
	}
}

// compileWithAnalyzer compiles exprSource and expects its analysis to raise one
// diagnostic of each of warnings and no other.
func compileWithAnalyzer(
	bCtx context.Context,
	exprSource string,
	channels []symbol.Symbol,
	warnings ...diagnostics.Kind,
) ([]byte, types.Type) {
	GinkgoHelper()
	return compileWithAnalyzerAndHint(
		bCtx, exprSource, types.Type{}, channels, warnings...,
	)
}

// newResolver returns a resolver that has each generated helper function.
func newResolver() *resolve.Resolver {
	resolver := resolve.NewResolver()
	orders := resolve.Orders()
	helpers := make([]string, 0, 7+len(orders))
	helpers = append(
		helpers,
		resolve.IndexFromName(types.I64()),
		resolve.IndexFromName(types.U64()),
		resolve.AbsName(types.I32()),
		resolve.AbsName(types.I64()),
	)
	for _, o := range orders {
		helpers = append(helpers, o.Name())
	}
	for _, t := range []types.Type{types.I64(), types.U64(), types.F64()} {
		helpers = append(helpers, resolve.BoundName(t))
	}
	for _, c := range resolve.Calculations() {
		helpers = append(helpers, c.Name())
	}
	for i, name := range helpers {
		resolver.RegisterLocal(name, uint32(i))
	}
	return resolver
}

// compileWithAnalyzerAndHint does the work of compileWithAnalyzer with an outer hint.
func compileWithAnalyzerAndHint(
	bCtx context.Context,
	exprSource string,
	hint types.Type,
	channels []symbol.Symbol,
	warnings ...diagnostics.Kind,
) ([]byte, types.Type) {
	GinkgoHelper()
	expr := MustSucceed(parser.ParseExpression(exprSource))
	root := symbol.NewRoot(nil, stl.NewSymbols())
	for i := range channels {
		s := channels[i]
		root.Parent.AddChild(&s)
	}
	analyzerCtx := acontext.NewRoot(bCtx, expr, root)
	autoImportSTL(bCtx, analyzerCtx.Scope)
	aexpression.Analyze(analyzerCtx)
	if len(warnings) == 0 {
		Expect(analyzerCtx.Diagnostics).To(HaveNoDiagnostics())
	} else {
		matchers := make([]any, len(warnings))
		for i, w := range warnings {
			matchers[i] = HaveField("Code", w.Code)
		}
		Expect(*analyzerCtx.Diagnostics).To(ConsistOf(matchers...))
	}
	if analyzerCtx.Constraints.HasTypeVariables() {
		Expect(analyzerCtx.Constraints.Unify()).To(Succeed())
		for node, typ := range analyzerCtx.TypeMap {
			analyzerCtx.TypeMap[node] = analyzerCtx.Constraints.ApplySubstitutions(typ)
		}
	}
	compilerCtx := ccontext.NewRoot(
		bCtx,
		analyzerCtx.Scope,
		analyzerCtx.TypeMap,
		newResolver(),
	)
	compilerCtx.FmtStrings = analyzerCtx.FmtStrings
	exprType := MustSucceed(expression.Compile(
		compilerCtx.Child(expr).WithHint(hint),
	))
	return FinalizeContext(compilerCtx), exprType
}

// expectAnalyzedExpression analyzes and compiles expression, asserting its type and
// opcodes.
func expectAnalyzedExpression(
	bCtx SpecContext,
	expression string,
	expectedType types.Type,
	expectedOpcodes ...any,
) {
	GinkgoHelper()
	bytecode, exprType := compileWithAnalyzer(bCtx, expression, nil)
	Expect(bytecode).To(MatchOpcodes(expectedOpcodes...))
	Expect(exprType).To(Equal(expectedType))
}

// expectSeriesExpression is a test helper for series operations that require symbol
// resolution.
func expectSeriesExpression(
	bCtx SpecContext,
	expr string,
	extras []symbol.Symbol,
	expectedType types.Type,
	expectedOpcodes ...any,
) {
	GinkgoHelper()
	bytecode, exprType := compileWithAnalyzer(bCtx, expr, extras)
	Expect(exprType).To(Equal(expectedType))
	Expect(bytecode).To(MatchOpcodes(expectedOpcodes...))
}

// seriesSymbol creates a symbol for a series variable.
func seriesSymbol(name string, elemType types.Type, id int) symbol.Symbol {
	return symbol.Symbol{
		Name: name,
		Kind: symbol.KindVariable,
		Type: types.Series(elemType),
		ID:   id,
	}
}

func scalarSymbol(name string, t types.Type, id int) symbol.Symbol {
	return symbol.Symbol{
		Name: name,
		Kind: symbol.KindVariable,
		Type: t,
		ID:   id,
	}
}

// funcSymbol creates a symbol for a function with one default output of type out.
func funcSymbol(name string, out types.Type, inputs ...types.Param) symbol.Symbol {
	return symbol.Symbol{
		Name: name,
		Kind: symbol.KindFunction,
		Type: types.Function(types.FunctionProperties{
			Inputs:  inputs,
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: out}},
		}),
	}
}

func expectSeriesWithFunctions(
	bCtx SpecContext,
	expr string,
	funcIndices map[string]uint32,
	funcSymbols []symbol.Symbol,
	hint types.Type,
	expectedOpcodes ...any,
) {
	GinkgoHelper()
	ctx := NewContext(bCtx)
	for name, idx := range funcIndices {
		ctx.Resolver.RegisterLocal(name, idx)
	}
	for _, sym := range funcSymbols {
		MustSucceed(ctx.Scope.Add(ctx, sym))
	}
	bytecode, exprType := compileWithCtxAndHint(ctx, expr, hint)
	Expect(bytecode).To(MatchOpcodes(expectedOpcodes...))
	Expect(exprType).To(Equal(hint))
}

func expectSeriesLiteralWithHint(
	bCtx SpecContext,
	expr string,
	extras []symbol.Symbol,
	hint types.Type,
	expectedOpcodes ...any,
) {
	GinkgoHelper()
	parsedExpr := MustSucceed(parser.ParseExpression(expr))
	root := symbol.NewRoot(nil, stl.NewSymbols())
	for i := range extras {
		s := extras[i]
		root.Parent.AddChild(&s)
	}
	analyzerCtx := acontext.NewRoot(bCtx, parsedExpr, root)
	aexpression.Analyze(analyzerCtx)
	Expect(analyzerCtx.Diagnostics).To(HaveNoDiagnostics())

	if analyzerCtx.Constraints.HasTypeVariables() {
		Expect(analyzerCtx.Constraints.Unify()).To(Succeed())
		for node, typ := range analyzerCtx.TypeMap {
			analyzerCtx.TypeMap[node] = analyzerCtx.Constraints.ApplySubstitutions(typ)
		}
	}

	if hint.IsValid() && hint.Kind == types.KindSeries {
		if lit := parser.GetLiteral(parsedExpr); lit != nil {
			if series := lit.SeriesLiteral(); series != nil {
				analyzerCtx.TypeMap[series] = hint
			}
		}
	}

	compilerCtx := ccontext.NewRoot(
		bCtx,
		analyzerCtx.Scope,
		analyzerCtx.TypeMap,
		resolve.NewResolver(),
	)
	exprType := MustSucceed(expression.Compile(compilerCtx.Child(parsedExpr)))
	Expect(FinalizeContext(compilerCtx)).To(MatchOpcodes(expectedOpcodes...))
	Expect(exprType).To(Equal(hint))
}

func TestExpression(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Compiler Expression Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
