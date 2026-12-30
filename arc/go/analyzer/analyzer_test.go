// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer_test

import (
	"fmt"

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

// chResolver is the most common resolver used across tests: a single float32 channel
// "ch".
var chResolver = []symbol.Symbol{
	{Name: "ch", Kind: symbol.KindChannel, Type: types.Chan(types.F32()), ID: 10},
}

// analyzeAndExpect analyzes source and expects no diagnostics.
func analyzeAndExpect(
	bCtx SpecContext,
	source string,
) context.Context[parser.IProgramContext] {
	GinkgoHelper()
	return analyzeAndExpectWithResolver(bCtx, source, nil)
}

// analyzeAndExpectWithResolver analyzes source against resolver and expects no
// diagnostics.
func analyzeAndExpectWithResolver(
	bCtx SpecContext,
	source string,
	resolver []symbol.Symbol,
) context.Context[parser.IProgramContext] {
	GinkgoHelper()
	prog := MustSucceed(parser.Parse(source))
	ctx := context.NewRoot(bCtx, prog, NewRoot(nil, resolver...))
	analyzer.AnalyzeProgram(ctx)
	Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
	return ctx
}

func analyzeAndExpectErrorWithResolver(
	bCtx SpecContext,
	source string,
	resolver []symbol.Symbol,
) context.Context[parser.IProgramContext] {
	GinkgoHelper()
	prog := MustSucceed(parser.Parse(source))
	ctx := context.NewRoot(bCtx, prog, NewRoot(nil, resolver...))
	analyzer.AnalyzeProgram(ctx)
	Expect(ctx.Diagnostics.Ok()).To(BeFalse())
	return ctx
}

var _ = Describe("Analyzer Integration", func() {
	Describe("Cross-Scope Symbol Resolution", func() {
		It(
			"Should diagnose a variable declaration that shadows a function name",
			func(bCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`
				func dog() {
					dog := 1
				}
			`))
				ctx := context.NewRoot(bCtx, prog, nil)
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				diagnostic := (*ctx.Diagnostics)[0]
				Expect(
					diagnostic.Message,
				).To(Equal("name conflict: name dog conflicts with existing function at line 2, col 4"))
			},
		)

		It(
			"Should allow variable declaration from a function parameter",
			func(bCtx SpecContext) {
				_ = analyzeAndExpect(bCtx, `
				func testFunc() {a i64} {
					b := a
				}
			`)
			},
		)

		It("Should resolve variables across nested scopes", func(bCtx SpecContext) {
			_ = analyzeAndExpect(bCtx, `
				func outer() i64 {
					x i64 := 10
					if x > 5 {
						y := x + 1
						return y
					}
					return x
				}
			`)
		})
	})

	Describe("Global Shadowing Resolution", func() {
		It("Should allow shadowing built-in function names", func(bCtx SpecContext) {
			globalResolver := []symbol.Symbol{
				{Name: "min", Kind: symbol.KindFunction, Type: types.F64()},
			}
			prog := MustSucceed(parser.Parse(`
				func test() i64 {
					min i64 := 10
					return min
				}
			`))
			ctx := context.NewRoot(bCtx, prog, NewRoot(nil, globalResolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		It(
			"Should resolve to local variable when shadowing global",
			func(bCtx SpecContext) {
				globalResolver := []symbol.Symbol{
					{Name: "value", Kind: symbol.KindInput, Type: types.F64()},
				}
				prog := MustSucceed(parser.Parse(`
				func test() i32 {
					value i32 := 42
					return value
				}
			`))
				ctx := context.NewRoot(bCtx, prog, NewRoot(nil, globalResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				funcScope := MustSucceed(ctx.Scope.Resolve(ctx, "test"))
				blockScope := MustSucceed(FirstChildOfKind(funcScope, symbol.KindBlock))
				varScope := MustSucceed(blockScope.Resolve(ctx, "value"))
				Expect(varScope.Type).To(Equal(types.I32()))
			},
		)

		It("Should use shadowed local in expressions", func(bCtx SpecContext) {
			globalResolver := []symbol.Symbol{
				{Name: "x", Kind: symbol.KindInput, Type: types.F64()},
			}
			prog := MustSucceed(parser.Parse(`
				func test() i64 {
					x i64 := 5
					y := x + 10
					return y
				}
			`))
			ctx := context.NewRoot(bCtx, prog, NewRoot(nil, globalResolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			funcScope := MustSucceed(ctx.Scope.Resolve(ctx, "test"))
			blockScope := MustSucceed(FirstChildOfKind(funcScope, symbol.KindBlock))
			yScope := MustSucceed(blockScope.Resolve(ctx, "y"))
			Expect(yScope.Type).To(Equal(types.I64()))
		})
	})

	Describe("Type Unification Results", func() {
		type unificationCase struct {
			expectedType types.Type
			source       string
			funcName     string
			varName      string
		}

		DescribeTable("literal type inference",
			func(bCtx SpecContext, tc unificationCase) {
				ctx := analyzeAndExpect(bCtx, tc.source)
				funcScope := MustSucceed(ctx.Scope.Resolve(ctx, tc.funcName))
				blockScope := MustSucceed(FirstChildOfKind(funcScope, symbol.KindBlock))
				varScope := MustSucceed(blockScope.Resolve(ctx, tc.varName))
				Expect(varScope.Type).To(Equal(tc.expectedType))
			},
			Entry("integer literal resolves to i64",
				unificationCase{
					source: `
						func testFunc() {
							x := 42
						}
					`,
					funcName:     "testFunc",
					varName:      "x",
					expectedType: types.I64(),
				}),
			Entry("float literal resolves to f64",
				unificationCase{
					source: `
						func testFunc() {
							x := 42.0
						}
					`,
					funcName:     "testFunc",
					varName:      "x",
					expectedType: types.F64(),
				}),
			Entry("integer literal unifies with explicit f32 type",
				unificationCase{
					source: `
						func testFunc() {
							x f32 := 42
						}
					`,
					funcName:     "testFunc",
					varName:      "x",
					expectedType: types.F32(),
				}),
		)
	})

	Describe("Symbol Table Structure", func() {
		It(
			"Should build correct symbol table for if-else statement",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpect(bCtx, `
				func dog() i64 {
					if 3 > 5 {
						return 1
					} else {
						return 2
					}
				}
			`)

				funcScope := MustSucceed(ctx.Scope.Resolve(ctx, "dog"))
				Expect(funcScope.Name).To(Equal("dog"))
				blockScope := MustSucceed(FirstChildOfKind(funcScope, symbol.KindBlock))
				blocks := blockScope.FilterChildrenByKind(symbol.KindBlock)
				Expect(blocks).To(HaveLen(2))
				Expect(blocks[0].Children()).To(BeEmpty())
				Expect(blocks[1].Children()).To(BeEmpty())
			},
		)

		It(
			"Should build correct symbol table for variables in nested blocks",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpect(bCtx, `
				func dog() i64 {
					a f32 := 2.0
					if (a > 5) {
						b := 2
						return b
					}
					return 2
				}
			`)

				funcScope := MustSucceed(ctx.Scope.Resolve(ctx, "dog"))
				blockScope := MustSucceed(FirstChildOfKind(funcScope, symbol.KindBlock))
				blocks := blockScope.FilterChildrenByKind(symbol.KindBlock)
				Expect(blocks).To(HaveLen(1))
				Expect(blocks[0].Children()).To(HaveLen(1))
				Expect(blocks[0].Children()[0].Name).To(Equal("b"))
			},
		)

		It(
			"Should build correct symbol table for if-else-if chain",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpect(bCtx, `
				func dog() {b i64} i64 {
					a i64 := 2
					if b == a {
						return 2
					} else if a > b {
						c i64 := 5
						return c
					} else {
						return 3
					}
				}
			`)

				funcScope := MustSucceed(ctx.Scope.Resolve(ctx, "dog"))
				blockScope := MustSucceed(FirstChildOfKind(funcScope, symbol.KindBlock))
				blocks := blockScope.FilterChildrenByKind(symbol.KindBlock)
				Expect(blocks).To(HaveLen(3))
				Expect(blocks[0].Children()).To(BeEmpty())
				Expect(blocks[1].Children()).To(HaveLen(1))
				Expect(blocks[1].Children()[0].Name).To(Equal("c"))
				Expect(blocks[2].Children()).To(BeEmpty())
			},
		)
	})

	Describe("Multi-Function Programs", func() {
		It("Should analyze program with multiple functions", func(bCtx SpecContext) {
			ctx := analyzeAndExpect(bCtx, `
				func add() {x i64, y i64} i64 {
					return x + y
				}

				func multiply() {a i64, b i64} i64 {
					return a * b
				}
			`)

			addFunc := MustSucceed(ctx.Scope.Resolve(ctx, "add"))
			Expect(addFunc.Name).To(Equal("add"))
			mulFunc := MustSucceed(ctx.Scope.Resolve(ctx, "multiply"))
			Expect(mulFunc.Name).To(Equal("multiply"))
		})

		It(
			"Should detect undefined function in call expression",
			func(bCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`
				func caller() i64 {
					return unknownFunc(5)
				}
			`))
				ctx := context.NewRoot(bCtx, prog, nil)
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("undefined symbol: unknownFunc"))
			},
		)
	})

	Describe("Statement analysis", func() {
		It(
			"Should analyze a valid variable declaration statement",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock("{ x := 42 }"))
				ctx := context.NewRoot(bCtx, block, nil)
				analyzer.AnalyzeBlock(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())

				blocks := ctx.Scope.FilterChildrenByKind(symbol.KindBlock)
				Expect(blocks).To(HaveLen(1))
				Expect(blocks[0].FindChild("x").Type).To(Equal(types.I64()))
			},
		)

		It("Should diagnose undefined symbol in statement", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock("{ x := undefined_var }"))
			ctx := context.NewRoot(bCtx, block, nil)
			analyzer.AnalyzeBlock(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect(
				(*ctx.Diagnostics)[0].Message,
			).To(ContainSubstring("undefined symbol: undefined_var"))
		})

		It(
			"Should diagnose a series operand with an invalid element type",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func test() series i64 {
					s series i64 := [1, 2, 3]
					return s + [undefined_var]
				}
				`, nil)
				Expect(*ctx.Diagnostics).To(HaveLen(2))
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring(
					"undefined symbol: undefined_var",
				))
				Expect((*ctx.Diagnostics)[1].Message).To(ContainSubstring(
					"cannot return series invalid from 'test': expected series i64",
				))
			},
		)

		It(
			"Should type a range() literal from the typed argument",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpect(bCtx, `
				func test(n i32) i32 {
					acc i32 := 0
					for i := range(7, n) {
						acc = acc + i
					}
					return acc
				}
				`)
				var lit parser.ILiteralContext
				var find func(node antlr.Tree)
				find = func(node antlr.Tree) {
					l, ok := node.(parser.ILiteralContext)
					if ok && l.GetText() == "7" {
						lit = l
						return
					}
					for _, child := range node.GetChildren() {
						find(child)
					}
				}
				find(ctx.AST)
				Expect(lit).ToNot(BeNil())
				Expect(ctx.TypeMap[lit]).To(Equal(types.I32()))
			},
		)

		It(
			"Should handle type unification in statement analysis",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock("{ x f32 := 100 }"))
				ctx := context.NewRoot(bCtx, block, nil)
				analyzer.AnalyzeBlock(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())

				blocks := ctx.Scope.FilterChildrenByKind(symbol.KindBlock)
				Expect(blocks).To(HaveLen(1))
				Expect(blocks[0].FindChild("x").Type).To(Equal(types.F32()))
			},
		)
	})

	Describe("AnalyzeBlock", func() {
		It(
			"Should analyze a valid block without return statements",
			func(bCtx SpecContext) {
				// Note: AnalyzeBlock analyzes blocks in isolation without function
				// context, so return statements may fail without proper scope setup.
				prog := MustSucceed(parser.Parse(`
				func test() {
					x := 1
					y := 2
					z := x + y
				}
			`))
				funcDecl := prog.TopLevelItem(0).FunctionDeclaration()
				block := funcDecl.Block()
				progCtx := context.NewRoot(bCtx, prog, nil)
				blockCtx := progCtx.Child(block)
				analyzer.AnalyzeBlock(blockCtx)
				Expect(blockCtx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It("Should diagnose error in block and stop analysis", func(bCtx SpecContext) {
			prog := MustSucceed(parser.Parse(`
				func test() {
					x := undefined_var
					y := 2
				}
			`))
			funcDecl := prog.TopLevelItem(0).FunctionDeclaration()
			block := funcDecl.Block()
			progCtx := context.NewRoot(bCtx, prog, nil)
			blockCtx := progCtx.Child(block)
			analyzer.AnalyzeBlock(blockCtx)
			Expect(blockCtx.Diagnostics.Ok()).To(BeFalse())
			Expect(*blockCtx.Diagnostics).To(HaveLen(1))
			Expect(
				(*blockCtx.Diagnostics)[0].Message,
			).To(ContainSubstring("undefined symbol: undefined_var"))
		})

		It(
			"Should handle type unification across block statements",
			func(bCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`
				func test() {
					x f64 := 1
					y := x + 2.0
				}
			`))
				funcDecl := prog.TopLevelItem(0).FunctionDeclaration()
				block := funcDecl.Block()
				progCtx := context.NewRoot(bCtx, prog, nil)
				blockCtx := progCtx.Child(block)
				analyzer.AnalyzeBlock(blockCtx)
				Expect(blockCtx.Diagnostics).To(HaveNoDiagnostics())
			},
		)
	})

	Describe("Top-Level Variables", func() {
		It(
			"Should analyze a top-level variable with inferred type",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpect(bCtx, `
				MAX_VALUE := 100
			`)
				varScope := MustSucceed(ctx.Scope.Resolve(ctx, "MAX_VALUE"))
				Expect(varScope.Kind).To(Equal(symbol.KindVariable))
				Expect(varScope.Type).To(Equal(types.I64()))
			},
		)

		It(
			"Should analyze a top-level variable with explicit type",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpect(bCtx, `
				THRESHOLD f32 := 50.5
			`)
				varScope := MustSucceed(ctx.Scope.Resolve(ctx, "THRESHOLD"))
				Expect(varScope.Kind).To(Equal(symbol.KindVariable))
				Expect(varScope.Type).To(Equal(types.F32()))
			},
		)

		It(
			"Should allow using a top-level variable inside a function",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpect(bCtx, `
				LIMIT := 10

				func check() {x i64} i64 {
					return x + LIMIT
				}
			`)
				varScope := MustSucceed(ctx.Scope.Resolve(ctx, "LIMIT"))
				Expect(varScope.Kind).To(Equal(symbol.KindVariable))
				Expect(varScope.Type).To(Equal(types.I64()))
			},
		)

		It("Should reject reassigning a top-level variable", func(bCtx SpecContext) {
			prog := MustSucceed(parser.Parse(`
				COUNT := 0
				COUNT = 1
			`))
			ctx := context.NewRoot(bCtx, prog, nil)
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring(
				"cannot reassign top-level variable 'COUNT'",
			))
		})
	})

	Describe("Channel Propagation Through Function Calls", func() {
		It(
			"Should propagate callee channels to caller when callee is declared first",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectWithResolver(bCtx, `
				func callee() {
					ch = 1.0
				}
				func caller() {
					callee()
				}
			`, chResolver)
				caller := MustSucceed(ctx.Scope.Resolve(ctx, "caller"))
				Expect(caller.Channels.Write[10]).To(Equal("ch"))
			},
		)

		It(
			"Should propagate callee channels to caller for forward references",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectWithResolver(bCtx, `
				func caller() {
					callee()
				}
				func callee() {
					ch = 1.0
				}
			`, chResolver)
				caller := MustSucceed(ctx.Scope.Resolve(ctx, "caller"))
				Expect(caller.Channels.Write[10]).To(Equal("ch"))
			},
		)

		It(
			"Should propagate channels through multi-level forward reference chains",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectWithResolver(bCtx, `
				func a() {
					b()
				}
				func b() {
					c()
				}
				func c() {
					ch = 1.0
				}
			`, chResolver)
				a := MustSucceed(ctx.Scope.Resolve(ctx, "a"))
				Expect(a.Channels.Write[10]).To(Equal("ch"))
				b := MustSucceed(ctx.Scope.Resolve(ctx, "b"))
				Expect(b.Channels.Write[10]).To(Equal("ch"))
			},
		)

		It("Should propagate both read and write channels", func(bCtx SpecContext) {
			resolver := []symbol.Symbol{
				{
					Name: "sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   10,
				},
				{
					Name: "valve",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   20,
				},
			}
			ctx := analyzeAndExpectWithResolver(bCtx, `
				func caller() {
					callee()
				}
				func callee() {
					valve = sensor * 2
				}
			`, resolver)
			caller := MustSucceed(ctx.Scope.Resolve(ctx, "caller"))
			Expect(caller.Channels.Read[10]).To(Equal("sensor"))
			Expect(caller.Channels.Write[20]).To(Equal("valve"))
		})

		It("Should error on mutual recursion", func(bCtx SpecContext) {
			resolver := []symbol.Symbol{
				{
					Name: "ch1",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   10,
				},
				{
					Name: "ch2",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   20,
				},
			}
			ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					ch1 = 1.0
					b()
				}
				func b() {
					ch2 = 2.0
					a()
				}
			`, resolver)
			diag := (*ctx.Diagnostics)[0]
			Expect(diag.Message).To(ContainSubstring("a"))
			Expect(diag.Message).To(ContainSubstring("b"))
			Expect(diag.Range.Start.Line).To(Equal(uint32(7)))
		})

		It("Should error on self-recursion", func(bCtx SpecContext) {
			ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					ch = 1.0
					a()
				}
			`, chResolver)
			diag := (*ctx.Diagnostics)[0]
			Expect(diag.Message).To(ContainSubstring("a -> a"))
			Expect(diag.Range.Start.Line).To(Equal(uint32(3)))
		})

		It("Should error on circular dependency chain", func(bCtx SpecContext) {
			resolver := []symbol.Symbol{
				{
					Name: "ch_a",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   10,
				},
				{
					Name: "ch_d",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   40,
				},
			}
			ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					ch_a = 1.0
					b()
				}
				func b() {
					c()
				}
				func c() {
					d()
				}
				func d() {
					ch_d = 4.0
					a()
				}
			`, resolver)
			diag := (*ctx.Diagnostics)[0]
			Expect(diag.Message).To(ContainSubstring("a"))
			Expect(diag.Message).To(ContainSubstring("b"))
			Expect(diag.Message).To(ContainSubstring("c"))
			Expect(diag.Message).To(ContainSubstring("d"))
			Expect(diag.Range.Start.Line).To(Equal(uint32(13)))
		})

		It("Should error on diamond with back edge to root", func(bCtx SpecContext) {
			analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					ch = 1.0
					b()
					c()
				}
				func b() {
					a()
				}
				func c() {
					a()
				}
			`, chResolver)
		})

		It(
			"Should error on cycle buried in a larger call tree",
			func(bCtx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "ch1",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10,
					},
					{
						Name: "ch2",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   20,
					},
					{
						Name: "ch3",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   30,
					},
				}
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func leaf1() { ch1 = 1.0 }
				func leaf2() { ch2 = 2.0 }
				func leaf3() { ch3 = 3.0 }
				func safe_mid() {
					leaf1()
					leaf2()
				}
				func cycle_a() {
					ch3 = 3.0
					cycle_b()
				}
				func cycle_b() {
					cycle_a()
					leaf3()
				}
				func top() {
					safe_mid()
					cycle_a()
				}
			`, resolver)
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("cycle_a"))
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("cycle_b"))
			},
		)

		It("Should error on multiple independent cycles", func(bCtx SpecContext) {
			resolver := []symbol.Symbol{
				{
					Name: "ch1",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   10,
				},
				{
					Name: "ch2",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   20,
				},
			}
			ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func ping() {
					ch1 = 1.0
					pong()
				}
				func pong() {
					ping()
				}
				func tick() {
					ch2 = 2.0
					tock()
				}
				func tock() {
					tick()
				}
			`, resolver)
			Expect(len(*ctx.Diagnostics)).To(BeNumerically(">=", 2))
		})

		It(
			"Should not false-positive on a deep acyclic call tree",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectWithResolver(bCtx, `
				func d() { ch = 1.0 }
				func c() { d() }
				func b() { c() }
				func a() { b() }
			`, chResolver)
				a := MustSucceed(ctx.Scope.Resolve(ctx, "a"))
				Expect(a.Channels.Write[10]).To(Equal("ch"))
			},
		)

		It(
			"Should error when a function both self-recurses and participates in a mutual cycle",
			func(bCtx SpecContext) {
				analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					ch = 1.0
					a()
					b()
				}
				func b() {
					a()
				}
			`, chResolver)
			},
		)

		It(
			"Should not false-positive on a non-cyclic caller that reaches a cycle",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func cycle_a() {
					ch = 1.0
					cycle_b()
				}
				func cycle_b() {
					cycle_a()
				}
				func wrapper() {
					cycle_a()
				}
			`, chResolver)
				for _, d := range *ctx.Diagnostics {
					Expect(d.Message).ToNot(ContainSubstring("wrapper"))
				}
			},
		)

		It("Should allow self-recursion with if guard", func(bCtx SpecContext) {
			analyzeAndExpectWithResolver(bCtx, `
				func a() {
					if ch > 0 {
						ch = 1.0
						a()
					}
				}
			`, chResolver)
		})

		It(
			"Should allow mutual recursion when one edge is guarded",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a() {
					ch = 1.0
					if ch > 0 {
						b()
					}
				}
				func b() {
					a()
				}
			`, chResolver)
			},
		)

		It("Should allow self-recursion in a for loop body", func(bCtx SpecContext) {
			analyzeAndExpectWithResolver(bCtx, `
				func a(n i64) i64 {
					total i64 := 0
					for i := range(n) {
						total = total + a(n - 1)
					}
					return total
				}
			`, chResolver)
		})

		It(
			"Should allow self-recursion in the right operand of and",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a(n i64) bool {
					x := n > 0 and a(n - 1)
					return x
				}
			`, chResolver)
			},
		)

		It("Should error on self-recursion in an if condition", func(bCtx SpecContext) {
			ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a(n i64) i64 {
					if a(n) > 0 {
						return 1
					}
					return 0
				}
			`, chResolver)
			Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("a -> a"))
		})

		It("Should error on self-recursion in a return value", func(bCtx SpecContext) {
			ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a(n i64) i64 {
					return a(n - 1) + 1
				}
			`, chResolver)
			Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("a -> a"))
		})

		It(
			"Should error on self-recursion in the left operand of or",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a(n i64) bool {
					x := a(n) or n > 0
					return x
				}
			`, chResolver)
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("a -> a"))
			},
		)

		It(
			"Should error on self-recursion in a for loop clause",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a(n i64) i64 {
					total i64 := 0
					for i := range(a(n)) {
						total = total + i
					}
					return total
				}
			`, chResolver)
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("a -> a"))
			},
		)

		It(
			"Should error on self-recursion at the start of a loop with no clause",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a(n i64) {
					for {
						a(n)
					}
				}
			`, chResolver)
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("a -> a"))
			},
		)

		It(
			"Should allow self-recursion after a break in a loop with no clause",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a(n i64) {
					for {
						if n > 0 {
							break
						}
						a(n)
					}
				}
			`, chResolver)
			},
		)

		It(
			"Should allow self-recursion after a loop that can return",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a(n i64) i64 {
					for i := range(n) {
						if i > 2 {
							return i
						}
					}
					return a(n + 1)
				}
			`, chResolver)
			},
		)

		It(
			"Should allow self-recursion after a nested if that can return",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a(n i64) i64 {
					if n > 0 {
						if n > 1 {
							return 0
						}
					}
					return a(n - 1)
				}
			`, chResolver)
			},
		)

		It(
			"Should error on self-recursion in the right operand of a series and",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a(s series f64) f64 {
					x := s > 0 and a(s) > 0
					return 1.0
				}
			`, chResolver)
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("a -> a"))
			},
		)

		It(
			"Should error on self-recursion in an else-if condition",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a(n i64) i64 {
					if n > 0 {
						a(n)
					} else if a(n) > 0 {
						return 1
					}
					return 0
				}
			`, chResolver)
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("a -> a"))
			},
		)

		It(
			"Should error on self-recursion in the right operand of a series or",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a(s series f64) f64 {
					x := s > 0 or a(s) > 0
					return 1.0
				}
			`, chResolver)
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("a -> a"))
			},
		)

		It(
			"Should allow self-recursion after a continue in a loop with no clause",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a(n i64) {
					for {
						if n > 0 {
							continue
						}
						a(n)
					}
				}
			`, chResolver)
			},
		)

		It("Should allow self-recursion in else-if block", func(bCtx SpecContext) {
			analyzeAndExpectWithResolver(bCtx, `
				func a() {
					if ch > 0 {
						ch = 1.0
					} else if ch < 0 {
						a()
					}
				}
			`, chResolver)
		})

		It(
			"Should allow self-recursion when else branch is safe in if/else-if/else",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a() {
					if ch > 10 {
						a()
					} else if ch > 0 {
						a()
					} else {
						ch = 1.0
					}
				}
			`, chResolver)
			},
		)

		It(
			"Should allow self-recursion when else-if branch is safe in if/else-if/else",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a() {
					if ch > 10 {
						a()
					} else if ch > 0 {
						ch = 1.0
					} else {
						a()
					}
				}
			`, chResolver)
			},
		)

		It(
			"Should allow self-recursion when if branch is safe in if/else-if/else",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a() {
					if ch > 10 {
						ch = 1.0
					} else if ch > 0 {
						a()
					} else {
						a()
					}
				}
			`, chResolver)
			},
		)

		It(
			"Should error when call is in all branches of if-else",
			func(bCtx SpecContext) {
				analyzeAndExpectErrorWithResolver(bCtx, `
				func ping() {
					ch = 1.0
					if ch > 0 {
						pong()
					} else {
						pong()
					}
				}
				func pong() {
					ping()
				}
			`, chResolver)
			},
		)

		It(
			"Should allow recursion when nested if has outer guard without else",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a() {
					if ch > 0 {
						if ch > 10 {
							a()
						} else {
							a()
						}
					}
				}
			`, chResolver)
			},
		)

		It(
			"Should error when all paths through nested ifs call callee",
			func(bCtx SpecContext) {
				analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					ch = 1.0
					if ch > 0 {
						if ch > 10 {
							a()
						} else {
							a()
						}
					} else {
						a()
					}
				}
			`, chResolver)
			},
		)

		It(
			"Should error on tangled web of 5 functions with no exit path",
			func(bCtx SpecContext) {
				analyzeAndExpectErrorWithResolver(bCtx, `
				func init_seq() {
					ch = 1.0
					if ch > 50 {
						ch = ch + 20.0
					} else if ch > 20 {
						ch = ch + 5.0
					}
					proc_alpha()
				}
				func proc_alpha() {
					if ch > 80 {
						ch = ch - 30.0
					} else {
						ch = ch + 10.0
					}
					xform()
				}
				func xform() {
					ch = ch + 15.0
					if ch > 120 {
						ch = 100.0
					} else {
						ch = ch + 20.0
					}
					route_beta()
				}
				func route_beta() {
					if ch > 90 {
						ch = ch - 40.0
					} else if ch > 60 {
						ch = ch + 15.0
					}
					commit()
				}
				func commit() {
					ch = 50.0
					init_seq()
				}
			`, chResolver)
			},
		)

		It(
			"Should allow tangled web when route_beta has a single exit condition",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func init_seq() {
					ch = 1.0
					if ch > 50 {
						ch = ch + 20.0
					} else if ch > 20 {
						ch = ch + 5.0
					}
					proc_alpha()
				}
				func proc_alpha() {
					if ch > 80 {
						ch = ch - 30.0
					} else {
						ch = ch + 10.0
					}
					xform()
				}
				func xform() {
					ch = ch + 15.0
					if ch > 120 {
						ch = 100.0
					} else {
						ch = ch + 20.0
					}
					route_beta()
				}
				func route_beta() {
					if ch > 0 {
						if ch > 90 {
							ch = ch - 40.0
						} else if ch > 60 {
							ch = ch + 15.0
						}
						commit()
					}
				}
				func commit() {
					ch = 50.0
					init_seq()
				}
			`, chResolver)
			},
		)

		It(
			"Should error when a guarded call coexists with an unconditional recursive cycle",
			func(bCtx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "ch1",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10,
					},
				}
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					if ch1 > 0 {
						b()
					} else {
						ch1 = 0
					}
					c()
				}
				func b() {
					a()
				}
				func c() {
					a()
				}
			`, resolver)
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				msg := (*ctx.Diagnostics)[0].Message
				Expect(msg).To(ContainSubstring("circular function call"))
				Expect(msg).To(ContainSubstring("a"))
				Expect(msg).To(ContainSubstring("c"))
			},
		)

		It(
			"Should error when guard only covers one of two recursive paths from the same function",
			func(bCtx SpecContext) {
				analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					if ch > 100 {
						b()
					}
					c()
				}
				func b() {
					ch = ch + 1.0
					c()
				}
				func c() {
					ch = ch - 1.0
					a()
				}
			`, chResolver)
			},
		)

		It(
			"Should error when every branch calls a different function but all lead back",
			func(bCtx SpecContext) {
				analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					if ch > 0 {
						b()
					} else {
						c()
					}
				}
				func b() {
					ch = ch + 1.0
					a()
				}
				func c() {
					ch = ch - 1.0
					a()
				}
			`, chResolver)
			},
		)

		It(
			"Should error when deep chain has one guarded link but another path bypasses it",
			func(bCtx SpecContext) {
				analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					if ch > 50 {
						b()
					}
					d()
				}
				func b() {
					ch = ch + 10.0
					c()
				}
				func c() {
					ch = ch - 5.0
					d()
				}
				func d() {
					ch = ch + 1.0
					a()
				}
			`, chResolver)
			},
		)

		It(
			"Should error on self-recursion hidden after a guarded call to another function",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					if ch > 0 {
						helper()
					}
					a()
				}
				func helper() {
					ch = 0
				}
			`, chResolver)
				msg := (*ctx.Diagnostics)[0].Message
				Expect(msg).To(ContainSubstring("a"))
			},
		)

		It(
			"Should allow self-recursion guarded by early return",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a() {
					if ch <= 0 {
						return
					}
					a()
				}
			`, chResolver)
			},
		)

		It(
			"Should allow recursion guarded by early return with value",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func factorial() {n i64} i64 {
					if n <= 1 {
						return 1
					}
					return n * factorial(n - 1)
				}
				func main() i64 {
					return factorial(5)
				}
			`, nil)
			},
		)

		It(
			"Should allow recursion when if/else always returns before call",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a() {
					if ch > 0 {
						ch = 1.0
						return
					} else {
						ch = 2.0
						return
					}
					a()
				}
			`, chResolver)
			},
		)

		It(
			"Should allow recursion when if/else-if/else always returns before call",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a() {
					if ch > 10 {
						return
					} else if ch > 0 {
						return
					} else {
						return
					}
					a()
				}
			`, chResolver)
			},
		)

		It(
			"Should allow mutual recursion guarded by early return",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a() {
					if ch <= 0 {
						return
					}
					b()
				}
				func b() {
					a()
				}
			`, chResolver)
			},
		)

		It(
			"Should allow recursion when nested if/else always returns before call",
			func(bCtx SpecContext) {
				analyzeAndExpectWithResolver(bCtx, `
				func a() {
					if ch > 100 {
						if ch > 200 {
							return
						} else {
							return
						}
					} else {
						return
					}
					a()
				}
			`, chResolver)
			},
		)

		It(
			"Should error when return comes after recursive call",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectErrorWithResolver(bCtx, `
				func a() {
					a()
					return
				}
			`, chResolver)
				diag := (*ctx.Diagnostics)[0]
				Expect(diag.Range.Start.Line).To(Equal(uint32(2)))
			},
		)

		It(
			"Should handle diamond dependency without duplication",
			func(bCtx SpecContext) {
				ctx := analyzeAndExpectWithResolver(bCtx, `
				func d() {
					ch = 1.0
				}
				func b() {
					d()
				}
				func c() {
					d()
				}
				func a() {
					b()
					c()
				}
			`, chResolver)
				a := MustSucceed(ctx.Scope.Resolve(ctx, "a"))
				Expect(a.Channels.Write).To(HaveLen(1))
				Expect(a.Channels.Write[10]).To(Equal("ch"))
			},
		)

		It("Should merge channels from multiple callees", func(bCtx SpecContext) {
			resolver := []symbol.Symbol{
				{
					Name: "ch1",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   10,
				},
				{
					Name: "ch2",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   20,
				},
			}
			ctx := analyzeAndExpectWithResolver(bCtx, `
				func helper1() {
					ch1 = 1.0
				}
				func helper2() {
					ch2 = 2.0
				}
				func caller() {
					helper1()
					helper2()
				}
			`, resolver)
			caller := MustSucceed(ctx.Scope.Resolve(ctx, "caller"))
			Expect(caller.Channels.Write).To(HaveLen(2))
			Expect(caller.Channels.Write[10]).To(Equal("ch1"))
			Expect(caller.Channels.Write[20]).To(Equal("ch2"))
		})

		It(
			"Should deduplicate when multiple callees write the same channel",
			func(bCtx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "ch1",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10,
					},
				}
				ctx := analyzeAndExpectWithResolver(bCtx, `
				func helper1() {
					ch1 = 1.0
				}
				func helper2() {
					ch1 = 2.0
				}
				func caller() {
					helper1()
					helper2()
				}
			`, resolver)
				caller := MustSucceed(ctx.Scope.Resolve(ctx, "caller"))
				Expect(caller.Channels.Write).To(HaveLen(1))
				Expect(caller.Channels.Write[10]).To(Equal("ch1"))
			},
		)

		It(
			"Should propagate when callee both reads and writes the same channel",
			func(bCtx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "sensor",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10,
					},
				}
				ctx := analyzeAndExpectWithResolver(bCtx, `
				func callee() {
					sensor = sensor + 1
				}
				func caller() {
					callee()
				}
			`, resolver)
				caller := MustSucceed(ctx.Scope.Resolve(ctx, "caller"))
				Expect(caller.Channels.Read[10]).To(Equal("sensor"))
				Expect(caller.Channels.Write[10]).To(Equal("sensor"))
			},
		)
	})

	Describe("Complete Analysis", func() {
		It(
			"Should report multiple independent errors in different functions",
			func(bCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`
				func a() { x := undefined1 }
				func b() { y := undefined2 }
			`))
				ctx := context.NewRoot(bCtx, prog, nil)
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(2))
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("undefined1"))
				Expect((*ctx.Diagnostics)[1].Message).To(ContainSubstring("undefined2"))
			},
		)

		It(
			"Should not cascade undefined errors for poisoned symbols",
			func(bCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`
				func test() {
					x := undefined_var
					y := x + 1
				}
			`))
				ctx := context.NewRoot(bCtx, prog, nil)
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				// Only the original error - no "undefined x" cascade
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("undefined_var"))
			},
		)

		It(
			"Should not cascade type errors when operands are Invalid",
			func(bCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`
				func test() {
					x := undefined_var
					y := x + "string"
				}
			`))
				ctx := context.NewRoot(bCtx, prog, nil)
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				// Only the original error - no type mismatch cascade
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("undefined_var"))
			},
		)

		It("Should report all errors in if/else branches", func(bCtx SpecContext) {
			prog := MustSucceed(parser.Parse(`
				func test() {
					if 1 > 0 {
						x := undefined1
					} else {
						y := undefined2
					}
				}
			`))
			ctx := context.NewRoot(bCtx, prog, nil)
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).To(HaveLen(2))
		})
	})
})

var _ = Describe("Lifted reads in WASM call nodes", func() {
	It(
		"Should lift a reassigned stage variable read by an argument",
		func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
sequence main() {
    stage start {
        s str := "a"
        label -> s
        len(s) -> count
    }
}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil,
				symbol.Symbol{
					Name: "label",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
				},
				symbol.Symbol{
					Name: "count",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I64()),
				},
			))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			var fn *symbol.Symbol
			for _, c := range ctx.Scope.Children() {
				if _, ok := c.AST.(parser.IFunctionContext); ok {
					fn = c
				}
			}
			Expect(fn).ToNot(BeNil())
			Expect(MustBeOK(fn.Type.Inputs.Get("s")).Type).To(Equal(types.String()))
			Expect(fn.FindChild("s").Internal).To(BeTrue())
		},
	)
})

var _ = Describe("Declaration order", func() {
	DescribeTable("Should report a variable below another line",
		func(bCtx SpecContext, source, noun string, line int) {
			ctx := analyzeAndExpectErrorWithResolver(bCtx, source, nil)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.DeclarationAfterStep.Code))
			Expect(d.Severity).To(Equal(protocol.DiagnosticSeverityError))
			Expect(d.Message).To(Equal(
				"variable declared after other lines: declare 'x' at the top of the " +
					noun,
			))
			Expect(d.Range.Start.Line).To(BeEquivalentTo(line))
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal(
				"'x' gets its value when the " + noun + " starts, not at this line",
			))
		},
		Entry("after a step of a sequence", `
			import time
			sequence main() {
			    stage a {
			        true => next
			    }
			    x := time.now()
			    stage b {
			        time.wait(1s)
			    }
			}
			true => main()`, "sequence", 6),
		Entry("after a line of a stage", `
			import time
			stage main() {
			    time.wait(1s)
			    x := 1
			}
			true => main()`, "stage", 4),
		Entry("a stateful variable after a step of a sequence", `
			sequence main() {
			    stage a {
			        true => next
			    }
			    x $= 0
			}
			true => main()`, "sequence", 5),
	)

	It("Should report a variable of a call in a stage one time", func(
		bCtx SpecContext,
	) {
		ctx := analyzeAndExpectErrorWithResolver(bCtx, `
			import time
			stage vent() {
			}
			stage main() {
			    time.wait(1s)
			    v := vent()
			}
			true => main()`, nil)
		Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
		Expect((*ctx.Diagnostics)[0].Code).To(Equal(codes.AssignmentTarget.Code))
	})

	It("Should report each late declaration one time", func(bCtx SpecContext) {
		ctx := analyzeAndExpectErrorWithResolver(bCtx, `
			import time
			sequence main() {
			    base := 1
			    stage a {
			        true => next
			    }
			    t0 := time.now()
			    stage b {
			        time.wait(1s)
			        n := 2
			        true => next
			    }
			    count $= 0
			    stage c {
			        time.wait(1s)
			    }
			}
			true => main()`, nil)
		Expect(*ctx.Diagnostics).To(HaveLen(3))
		for _, d := range *ctx.Diagnostics {
			Expect(d.Code).To(Equal(codes.DeclarationAfterStep.Code))
		}
	})

	DescribeTable("Should accept a variable that is a step of a sequence",
		func(bCtx SpecContext, declaration string) {
			ctx := analyzeAndExpect(bCtx, `
			stage vent() {
			}
			sequence main() {
			    stage a {
			        true => next
			    }
			    `+declaration+`
			    stage b {
			    }
			}
			true => main()`)
			Expect(*ctx.Diagnostics).To(BeEmpty(), ctx.Diagnostics.String())
		},
		Entry("a call", "v := vent()"),
		Entry("a stage in braces", "v := stage {\n}"),
		Entry("a sequence in braces", "v := sequence {\nstage c {\n}\n}"),
	)

	It("Should report a declaration after a variable that is a step", func(
		bCtx SpecContext,
	) {
		ctx := analyzeAndExpectErrorWithResolver(bCtx, `
			stage vent() {
			}
			sequence main() {
			    v := vent()
			    count $= 0
			    w := v
			}
			true => main()`, nil)
		Expect(*ctx.Diagnostics).To(HaveLen(2), ctx.Diagnostics.String())
		for _, d := range *ctx.Diagnostics {
			Expect(d.Code).To(Equal(codes.DeclarationAfterStep.Code))
		}
	})

	It("Should accept declarations before the steps", func(bCtx SpecContext) {
		ctx := analyzeAndExpect(bCtx, `
			import time
			sequence main() {
			    t0 := time.now()
			    count $= 0
			    stage a {
			        x := 1
			        true => next
			    }
			    stage b {
			        time.wait(1s)
			    }
			}
			true => main()`)
		Expect(*ctx.Diagnostics).To(BeEmpty())
	})
})

var _ = DescribeTable("Name conflicts with an earlier nested declaration",
	func(bCtx SpecContext, source, expected string) {
		ctx := analyzeAndExpectErrorWithResolver(bCtx, source, nil)
		Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring(expected))
	},
	Entry("a top-level variable after a function variable", `
		func scale(v f64) f64 {
			limit := 1.0
			return v * limit
		}
		limit := 5.0
	`, "name limit conflicts with existing variable"),
	Entry("a top-level variable after a function parameter", `
		func scale(limit f64) f64 {
			return limit * 2.0
		}
		limit := 5.0
	`, "name limit conflicts with existing variable"),
)

var _ = It("Should report each declaration that shadows an outer variable",
	func(bCtx SpecContext) {
		ctx := analyzeAndExpectErrorWithResolver(bCtx, `foo := 1.0
sequence main() {
    limit := 1.0
    foo := 2.0
}
stage other() {
    limit := 1.0
    foo := 2.0
}
func f() {
    limit := 1.0
    foo := 2.0
}
limit := 5.0
`, nil)
		lines := lo.Map(*ctx.Diagnostics, func(d diagnostics.Diagnostic, _ int) int {
			return int(d.Range.Start.Line) + 1
		})
		Expect(lines).To(ConsistOf(3, 4, 7, 8, 11, 12))
	},
)

var _ = It("Should accept a function variable after a nested block variable",
	func(bCtx SpecContext) {
		analyzeAndExpect(bCtx, `
			func scale(v f64) f64 {
				if v > 0 {
					limit := 1.0
				}
				limit := 5.0
				return v * limit
			}
		`)
	},
)

var _ = Describe("Channel reads through later declarations", func() {
	rawResolver := []symbol.Symbol{
		{Name: "raw", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 10},
	}

	It(
		"Should classify a local reactive through a later callee",
		func(bCtx SpecContext) {
			ctx := analyzeAndExpectWithResolver(bCtx, `
			x := rd() + 1.0
			func rd() f64 {
			    return raw * 2.0
			}`, rawResolver)
			Expect(MustSucceed(ctx.Scope.Resolve(ctx, "x")).IsReactive()).To(BeTrue())
		},
	)

	It(
		"Should let a func read a local that a later callee makes reactive",
		func(bCtx SpecContext) {
			analyzeAndExpectWithResolver(bCtx, `
			x := rd() + 1.0
			func f() f64 {
			    return x
			}
			func rd() f64 {
			    return raw * 2.0
			}`, rawResolver)
		},
	)

	It("Should classify a copy of a promoted local reactive", func(bCtx SpecContext) {
		ctx := analyzeAndExpectWithResolver(bCtx, `
			x := rd() + 1.0
			y := x
			func rd() f64 {
			    return raw * 2.0
			}`, rawResolver)
		Expect(MustSucceed(ctx.Scope.Resolve(ctx, "y")).IsReactive()).To(BeTrue())
	})

	It("Should reject a stateful that reads a reactive local", func(bCtx SpecContext) {
		ctx := analyzeAndExpectErrorWithResolver(bCtx, `
			s := raw * 2.0
			sequence main() {
			    y $= s + 1.0
			}`, rawResolver)
		Expect(ctx.Diagnostics.String()).To(
			ContainSubstring("cannot be assigned to stateful"),
		)
	})
})

var _ = Describe("Stages and sequences that name each other", func() {
	DescribeTable("Should reject a body that holds a copy of itself",
		func(bCtx SpecContext, source, message string) {
			ctx := analyzeAndExpectErrorWithResolver(bCtx, source, chResolver)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			Expect((*ctx.Diagnostics)[0].Message).To(MatchRegexp(message))
		},
		Entry("a sequence", `
			sequence main() {
				main()
			}
		`, `^circular function call: sequence 'main' cannot hold a copy of itself$`),
		Entry("a stage", `
			stage hold() {
				hold()
			}
		`, `^circular function call: stage 'hold' cannot hold a copy of itself$`),
		Entry("a sequence with parameters", `
			sequence main(valve chan f32) {
				stage press {
					main(valve)
				}
			}
		`, `^circular function call: sequence 'main' cannot hold a copy of itself$`),
		Entry("two stages that hold each other", `
			stage one() {
				two()
			}
			stage two() {
				one()
			}
		`, `^circular function call: stage '(one|two)' cannot hold a copy of itself$`),
		Entry("a copy in an anonymous sequence", `
			sequence main() {
				stage run {
					ch > 0 => sequence {
						main()
					}
				}
			}
		`, `^circular function call: sequence 'main' cannot hold a copy of itself$`),
		Entry("a stage in braces in the stage, with a call of the stage", `
			stage holder() {
				stage {
					ch > 0 => holder()
				}
			}
		`, `^circular function call: stage 'holder' cannot hold a copy of itself$`),
		Entry("a variable that names a copy of the sequence", `
			sequence main() {
				a := main()
				stage run {
				}
			}
		`, `^circular function call: sequence 'main' cannot hold a copy of itself$`),
		Entry("two sequences with a variable that names a copy of the other", `
			sequence one() {
				a := two()
				stage run {
				}
			}
			sequence two() {
				b := one()
				stage run {
				}
			}
		`, `^circular function call: sequence '(one|two)' cannot hold a copy of itself$`),
		Entry("a call of the stage after a trigger", `
			stage hold() {
				ch > 0 => hold()
			}
		`, `^circular function call: stage 'hold' cannot hold a copy of itself$`),
		Entry("a call of the sequence after a trigger in one of its stages", `
			sequence main() {
				stage run {
					ch > 0 => main()
				}
			}
		`, `^circular function call: sequence 'main' cannot hold a copy of itself$`),
		Entry("a member after a call of the sequence after a trigger", `
			sequence main() {
				stage run {
					ch > 0 => main().run
				}
			}
		`, `^circular function call: sequence 'main' cannot hold a copy of itself$`),
		Entry("two stages that call each other after a trigger", `
			stage fill() {
				ch > 0 => drain()
			}
			stage drain() {
				ch > 0 => fill()
			}
		`, `^circular function call: stage '(fill|drain)' cannot hold a copy of `+
			`itself$`),
	)

	It("Should show the chain of a cycle of copies", func(bCtx SpecContext) {
		ctx := analyzeAndExpectErrorWithResolver(bCtx, `
			sequence fill(valve chan f32) {
				stage open {
					drain(valve)
				}
			}
			sequence drain(valve chan f32) {
				stage open {
					fill(valve)
				}
			}
		`, chResolver)
		Expect(*ctx.Diagnostics).To(HaveLen(1))
		d := (*ctx.Diagnostics)[0]
		Expect(d.Message).To(MatchRegexp(
			`^circular function call: sequence '(fill|drain)' cannot hold a ` +
				`copy of itself$`,
		))
		Expect(d.Notes).To(HaveLen(1))
		Expect(d.Notes[0].Message).To(MatchRegexp(
			`^call chain: (fill -> drain -> fill|drain -> fill -> drain)$`,
		))
	})

	It("Should reject a step with the name of a stage that holds the sequence", func(
		bCtx SpecContext,
	) {
		ctx := analyzeAndExpectErrorWithResolver(bCtx, `
			sequence main() {
				sequence inner {
					stage abort {}
					stage run {
						ch > 0 => abort
					}
				}
			}
			stage abort() {
				main()
			}
		`, chResolver)
		Expect((*ctx.Diagnostics)[0].Message).To(
			ContainSubstring("name abort conflicts with existing stage"),
		)
	})

	DescribeTable("Should accept the name of a body alone on a line",
		func(bCtx SpecContext, source string) {
			analyzeAndExpectWithResolver(bCtx, source, chResolver)
		},
		Entry("a stage in a stage", `
			stage abort() {}
			stage main() {
				abort()
			}
		`),
		Entry("a sequence in a sequence", `
			sequence purge() {
				stage open {}
			}
			sequence main() {
				purge()
			}
		`),
		Entry("a call in a stage", `
			stage watch(valve chan f32) {}
			stage main() {
				watch(ch)
			}
		`),
	)

	It(
		"Should reject the name of a sibling step with no arrow",
		func(bCtx SpecContext) {
			ctx := analyzeAndExpectErrorWithResolver(bCtx, `
			sequence main() {
				stage press {}
				press
			}
		`, chResolver)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			Expect((*ctx.Diagnostics)[0].Code).To(Equal(codes.TransitionTarget.Code))
			Expect((*ctx.Diagnostics)[0].Message).
				To(Equal("invalid transition target: 'press' already runs at line 3"))
		},
	)
})

var _ = DescribeTable("Reads of a top-level variable that is not a constant",
	func(bCtx SpecContext, source, message string) {
		ctx := analyzeAndExpectErrorWithResolver(bCtx, source, nil)
		Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
		Expect(ctx.Diagnostics.String()).To(ContainSubstring(message))
	},
	Entry(
		"a computed initializer",
		"k := 1 + 2\nfunc f() i64 {\n    return k\n}",
		"3:11 error [E2006]: not a constant: cannot read 'k': its initializer is not a compile-time "+
			"constant",
	),
	Entry("an initializer with an undefined name",
		"k := undefined_name\nfunc f() i64 {\n    return k\n}",
		"1:5 error [E4004]: undefined symbol: undefined_name",
	),
	Entry("an initializer that overflows its type",
		"k i8 := 300\nfunc f() i64 {\n    return i64(k)\n}",
		"1:8 error [E2007]: constant overflow: 300 overflows i8",
	),
)

var _ = Describe("Value fields of a struct", func() {
	resolver := []symbol.Symbol{
		{Name: "a_pt", Kind: symbol.KindChannel, Type: types.Chan(types.F32()), ID: 10},
	}
	const program = `
struct tank {
    pt    chan f32,
    limit f32,
}

func report(t tank) {
}

func limit_of(t tank) f32 {
    return t.limit
}

func double() f32 {
    return a_pt * 2
}
`
	const later = `
func late() f32 {
    return double()
}
`
	// expectError expects one error, for the field `limit`, in source.
	expectError := func(ctx SpecContext, source string) {
		GinkgoHelper()
		aCtx := analyzeAndExpectErrorWithResolver(ctx, program+source+later, resolver)
		Expect(aCtx.Diagnostics.Errors()).To(HaveLen(1), aCtx.Diagnostics.String())
		d := aCtx.Diagnostics.Errors()[0]
		Expect(d.Code).To(Equal(codes.StructValue.Code))
		Expect(d.Message).To(HaveSuffix(
			"field 'limit' of struct 'tank' has the type f32, " +
				"which cannot follow a channel",
		))
		Expect(d.Notes).To(HaveLen(1))
		Expect(d.Notes[0].Message).To(Equal(
			"declare the field as `chan f32` and give it a channel",
		))
	}

	DescribeTableSubtree("A value that follows a channel",
		func(value string) {
			// A line of the top level is a variable or a flow, not a call.
			DescribeTable("Should get one error at the top level",
				func(ctx SpecContext, use string) {
					expectError(ctx,
						"p := a_pt * 2\nq := late()\n"+fmt.Sprintf(use, value)+"\n")
				},
				Entry("in a variable", "tank_a := tank{pt = a_pt, limit = %s}"),
				Entry(
					"in an argument in a calculation",
					"y := limit_of(tank{pt = a_pt, limit = %s}) + 1",
				),
			)

			DescribeTableSubtree(
				"Should get one error",
				func(use string) {
					DescribeTable("In",
						func(ctx SpecContext, start, end string) {
							expectError(ctx, start+
								"p := a_pt * 2\nq := late()\n"+
								fmt.Sprintf(use, value)+"\n"+end)
						},
						Entry("a stage", "stage hold() {\n", "}\n"),
						Entry("a sequence", "sequence hold() {\n", "}\n"),
					)
				},
				Entry("in a variable", "tank_a := tank{pt = a_pt, limit = %s}"),
				Entry(
					"in an argument of a function",
					"report(tank{pt = a_pt, limit = %s})",
				),
				Entry(
					"in an argument in a calculation",
					"y := limit_of(tank{pt = a_pt, limit = %s}) + 1",
				),
			)
		},
		Entry("from a channel", "a_pt"),
		Entry("from a channel in parentheses", "(a_pt)"),
		Entry("from a calculation", "a_pt * 2"),
		Entry("from a variable", "p"),
		Entry("from a calculation with a variable", "p + 1"),
		Entry("from a function", "double()"),
		Entry("from a function that a later line declares", "late()"),
		Entry("from a variable of such a function", "q"),
	)

	It("Should get only the error of the constant at the top level", func(
		ctx SpecContext,
	) {
		aCtx := analyzeAndExpectErrorWithResolver(
			ctx, program+"tank_a := tank{pt = a_pt, limit = a_pt * 2}\n", resolver,
		)
		Expect(aCtx.Diagnostics.Errors()).To(HaveLen(1), aCtx.Diagnostics.String())
		Expect(aCtx.Diagnostics.Errors()[0].Message).To(HaveSuffix(
			"the value of field 'limit' of struct 'tank' must be a constant",
		))
	})

	DescribeTable("Should accept",
		func(ctx SpecContext, source string) {
			analyzeAndExpectWithResolver(ctx, program+source, resolver)
		},
		Entry(
			"a value that reads a channel in a function",
			"func f() {\n    report(tank{pt = a_pt, limit = a_pt * 2})\n"+
				"    report(tank{pt = a_pt, limit = a_pt})\n}",
		),
	)
})
