// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package statement_test

import (
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/resolve"
	"github.com/synnaxlabs/arc/compiler/statement"
	. "github.com/synnaxlabs/arc/compiler/testutil"
	. "github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func compileBlock(bCtx SpecContext, source string) []byte {
	GinkgoHelper()
	block := MustSucceed(parser.ParseBlock("{" + source + "}"))
	aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
	analyzer.AnalyzeBlock(aCtx)
	Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
	ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, resolve.NewResolver())
	for _, c := range resolve.Calculations() {
		ctx.Resolver.RegisterLocal(c.Name(), 0)
	}
	diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
	Expect(diverged).To(BeFalse())
	return FinalizeContext(ctx)
}

var _ = Describe("Statement Compiler", func() {
	Describe("Named Output Assignment", func() {
		compileWithOutputs := func(bCtx SpecContext, source string, outputs types.Params, memBase uint32) []byte {
			GinkgoHelper()
			block := MustSucceed(parser.ParseBlock("{" + source + "}"))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			fnScope := MustSucceed(aCtx.Scope.Add(aCtx, symbol.Symbol{
				Name: "testFunc",
				Kind: symbol.KindFunction,
			}))
			for _, o := range outputs {
				MustSucceed(fnScope.Add(aCtx, symbol.Symbol{
					Name: o.Name,
					Kind: symbol.KindOutput,
					Type: o.Type,
				}))
			}
			fn := MustSucceed(aCtx.Scope.Resolve(aCtx, "testFunc"))
			aCtx.Scope = fn
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(
				bCtx,
				aCtx.Scope,
				aCtx.TypeMap,
				resolve.NewResolver(),
			)
			ctx.Outputs = outputs
			ctx.OutputMemoryBase = memBase
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())
			return ctx.Writer.Bytes()
		}

		It(
			"Should compile string output assignment with i32 store",
			func(bCtx SpecContext) {
				outputs := types.Params{
					{Name: "label", Type: types.String()},
				}
				bytecode := compileWithOutputs(bCtx, `label = "hello"`, outputs, 0x100)
				Expect(bytecode).ToNot(BeEmpty())
			},
		)

		It(
			"Should compute correct offset when a preceding output is a string",
			func(bCtx SpecContext) {
				outputs := types.Params{
					{Name: "label", Type: types.String()},
					{Name: "value", Type: types.I64()},
				}
				bytecode := compileWithOutputs(bCtx, `
				label = "ok"
				value = 42
			`, outputs, 0x100)
				Expect(bytecode).ToNot(BeEmpty())
			},
		)

		It(
			"Should compute correct offset with mixed string and numeric outputs",
			func(bCtx SpecContext) {
				outputs := types.Params{
					{Name: "first", Type: types.String()},
					{Name: "second", Type: types.String()},
					{Name: "count", Type: types.I64()},
				}
				bytecode := compileWithOutputs(bCtx, `
				first = "a"
				second = "b"
				count = 10
			`, outputs, 0x200)
				Expect(bytecode).ToNot(BeEmpty())
			},
		)
	})

	Describe("Return Statements", func() {
		compileInFunction := func(bCtx SpecContext, source string, ret types.Type) []byte {
			GinkgoHelper()
			block := MustSucceed(parser.ParseBlock("{" + source + "}"))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			MustSucceed(aCtx.Scope.Add(aCtx, symbol.Symbol{
				Name: "testFunc",
				Kind: symbol.KindFunction,
				Type: types.Function(types.FunctionProperties{
					Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: ret}},
				}),
			}))
			aCtx.Scope = MustSucceed(aCtx.Scope.Resolve(aCtx, "testFunc"))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(
				bCtx,
				aCtx.Scope,
				aCtx.TypeMap,
				resolve.NewResolver(),
			)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeTrue())
			return ctx.Writer.Bytes()
		}

		It("Should return a value of the output type", func(bCtx SpecContext) {
			Expect(compileInFunction(bCtx, "return 42", types.I64())).To(MatchOpcodes(
				OpI64Const, int64(42),
				OpReturn,
			))
		})

		It("Should compile a series literal in the unit of the output", func(
			bCtx SpecContext,
		) {
			ms := MustBeOK(units.Resolve("ms"))
			Expect(compileInFunction(
				bCtx, "return [2s]", types.Series(types.WithUnit(types.I64(), ms)),
			)).To(ContainSubstring(string([]byte{byte(OpI64Const), 0xd0, 0x0f})))
		})

		It("Should return the error of an expression that does not compile", func(
			bCtx SpecContext,
		) {
			block := MustSucceed(parser.ParseBlock("{ return missing }"))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			aCtx.Scope = MustSucceed(aCtx.Scope.Add(aCtx, symbol.Symbol{
				Name: "testFunc",
				Kind: symbol.KindFunction,
			}))
			analyzer.AnalyzeBlock(aCtx)
			ctx := context.NewRoot(
				bCtx, aCtx.Scope, aCtx.TypeMap, resolve.NewResolver(),
			)
			Expect(statement.CompileBlock(ctx.Child(block))).Error().To(
				MatchError(ContainSubstring("failed to compile return expression")),
			)
		})
	})

	DescribeTable(
		"Single Statement Bytecode Values",
		func(bCtx SpecContext, source string, instructions ...any) {
			Expect(compileBlock(bCtx, source)).To(MatchOpcodes(instructions...))
		},
		Entry(
			"integer variable declaration with explicit type",
			"x i32 := 42",
			OpI32Const, int32(42),
			OpLocalSet, 0,
		),
		Entry(
			"floating point declaration with explicit type",
			"x f64 := 42.42",
			OpF64Const, 42.42,
			OpLocalSet, 0,
		),
		Entry(
			"f32 declaration with explicit type",
			"x f32 := 42.42",
			OpF32Const, float32(42.42),
			OpLocalSet, 0,
		),
		Entry(
			"f32 declaration with integer literal",
			"x f32 := 42",
			OpF32Const, float32(42),
			OpLocalSet, 0,
		),
		Entry(
			"variable declaration with inferred integer type",
			"x := 42",
			OpI64Const, int64(42),
			OpLocalSet, 0,
		),
		Entry(
			"variable declaration with inferred floating point type",
			"x := 42.0",
			OpF64Const, float64(42),
			OpLocalSet, 0,
		),
	)

	Describe("Stateful Variables", func() {
		DescribeTable(
			"Should convert the first value of a stateful variable to its unit",
			func(bCtx SpecContext, source string, opcodes ...any) {
				block := MustSucceed(parser.ParseBlock(source))
				fn := MustSucceed(NewRoot(nil).Add(bCtx, symbol.Symbol{
					Name: "f", Kind: symbol.KindFunction,
					Type: types.Function(types.FunctionProperties{}),
				}))
				aCtx := acontext.NewRoot(bCtx, block, fn)
				analyzer.AnalyzeBlock(aCtx)
				// A conversion to a larger integer unit warns that it truncates.
				Expect(*aCtx.Diagnostics).To(Or(
					BeEmpty(),
					HaveEach(HaveField("Code", codes.UnitPrecisionLoss.Code)),
				))
				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				for _, t := range []types.Type{types.I64(), types.U64(), types.F64()} {
					ctx.Resolver.RegisterLocal(resolve.BoundName(t), 0)
				}
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())
				Expect(FinalizeContext(ctx)).To(MatchOpcodes(opcodes...))
			},
			Entry("an integer in a larger unit",
				"{\nx i64 s := 5s\nd i64 ms $= x\n}",
				OpI64Const, int64(5), OpLocalSet, 0,
				OpI32Const, int32(1),
				OpLocalGet, 0, OpI64Const, int64(1000),
				OpI64Const, int64(-9223372036854775),
				OpI64Const, int64(9223372036854775),
				OpI64Const, int64(math.MinInt64), OpI64Const, int64(math.MaxInt64),
				OpCall, uint32(1),
				OpCall, uint32(0), OpLocalSet, 1,
			),
			Entry("an integer in a smaller unit",
				"{\nx i64 ms := 5000ms\nd i64 s $= x\n}",
				OpI64Const, int64(5000), OpLocalSet, 0,
				OpI32Const, int32(1),
				OpLocalGet, 0, OpI64Const, int64(1000), OpI64DivS,
				OpCall, uint32(0), OpLocalSet, 1,
			),
			Entry("a float",
				"{\nx f64 kPa := 250.0kPa\nd f64 bar $= x\n}",
				OpF64Const, float64(250), OpLocalSet, 0,
				OpI32Const, int32(1),
				OpLocalGet, 0, OpF64Const, float64(0.01), OpF64Mul,
				OpCall, uint32(0), OpLocalSet, 1,
			),
			Entry("a value in the same unit",
				"{\nx i64 ms := 5ms\nd i64 ms $= x\n}",
				OpI64Const, int64(5), OpLocalSet, 0,
				OpI32Const, int32(1),
				OpLocalGet, 0,
				OpCall, uint32(0), OpLocalSet, 1,
			),
		)

		It(
			"Should compile stateful variable declaration with explicit type",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock("{ count i64 $= 0 }"))
				fn := MustSucceed(NewRoot(nil).Add(bCtx, symbol.Symbol{
					Name: "f", Kind: symbol.KindFunction,
					Type: types.Function(types.FunctionProperties{}),
				}))
				aCtx := acontext.NewRoot(bCtx, block, fn)
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())

				Expect(FinalizeContext(ctx)).To(MatchOpcodes(
					OpI32Const, int32(0), // var ID (first stateful var)
					OpI64Const, int64(0), // init value
					OpCall, uint32(0),
					OpLocalSet, 0, // store in local
				))
			},
		)

		It(
			"Should compile stateful variable declaration with inferred type",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock("{ count $= 0 }"))
				fn := MustSucceed(NewRoot(nil).Add(bCtx, symbol.Symbol{
					Name: "f", Kind: symbol.KindFunction,
					Type: types.Function(types.FunctionProperties{}),
				}))
				aCtx := acontext.NewRoot(bCtx, block, fn)
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())

				Expect(FinalizeContext(ctx)).To(MatchOpcodes(
					OpI32Const, int32(0), // var ID
					OpI64Const, int64(0), // init value
					OpCall, uint32(0),
					OpLocalSet, 0, // store in local
				))
			},
		)

		It("Should compile stateful variable assignment", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				count i64 $= 0
				count = 5
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(
				bCtx,
				aCtx.Scope,
				aCtx.TypeMap,
				resolve.NewResolver(),
			)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			Expect(FinalizeContext(ctx)).To(MatchOpcodes(
				// Declaration: count $= 0
				OpI32Const, int32(0), // var ID
				OpI64Const, int64(0), // init value
				OpCall, uint32(0),
				OpLocalSet, 0, // store in local
				// Assignment: count = 5
				OpI64Const, int64(5), // new value
				OpLocalSet, 0, // store temporarily
				OpI32Const, int32(0), // var ID
				OpLocalGet, 0, // get value back
				OpCall, uint32(1),
			))
		})

		It(
			"Should compile stateful variable reference in expression",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{
				count i64 $= 0
				x i64 := count + 1
			}`))
				// A func-local stateful always loads its cell; without a function
				// ancestor the read would fold to the initial value instead.
				fn := MustSucceed(NewRoot(nil).Add(bCtx, symbol.Symbol{
					Name: "f", Kind: symbol.KindFunction,
					Type: types.Function(types.FunctionProperties{}),
				}))
				aCtx := acontext.NewRoot(bCtx, block, fn)
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())

				Expect(FinalizeContext(ctx)).To(MatchOpcodes(
					// Declaration: count $= 0
					OpI32Const, int32(0), // var ID
					OpI64Const, int64(0), // init value
					OpCall, uint32(0),
					OpLocalSet, 0, // store in local
					// Expression: count + 1
					OpI32Const, int32(0), // var ID
					OpI64Const, int64(0), // dummy init value
					OpCall, uint32(0),
					OpI64Const, int64(1), // literal 1
					OpI64Add,      // count + 1
					OpLocalSet, 1, // store in x's local
				))
			},
		)

		It("Should compile multiple stateful variables", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				a i64 $= 10
				b i64 $= 20
				c i64 := a + b
			}`))
			// A func-local stateful always loads its cell; without a function
			// ancestor the reads would fold to the initial values instead.
			fn := MustSucceed(NewRoot(nil).Add(bCtx, symbol.Symbol{
				Name: "f", Kind: symbol.KindFunction,
				Type: types.Function(types.FunctionProperties{}),
			}))
			aCtx := acontext.NewRoot(bCtx, block, fn)
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(
				bCtx,
				aCtx.Scope,
				aCtx.TypeMap,
				resolve.NewResolver(),
			)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			Expect(FinalizeContext(ctx)).To(MatchOpcodes(
				// Declaration: a $= 10
				OpI32Const, int32(0), // var ID for a
				OpI64Const, int64(10), // init value
				OpCall, uint32(0),
				OpLocalSet, 0, // store in a's local
				// Declaration: b $= 20
				OpI32Const, int32(1), // var ID for b
				OpI64Const, int64(20), // init value
				OpCall, uint32(0),
				OpLocalSet, 1, // store in b's local
				// Expression: a + b
				OpI32Const, int32(0), // var ID for a
				OpI64Const, int64(0), // dummy init value
				OpCall, uint32(0),
				OpI32Const, int32(1), // var ID for b
				OpI64Const, int64(0), // dummy init value
				OpCall, uint32(0),
				OpI64Add,      // a + b
				OpLocalSet, 2, // store in c's local
			))
		})

		It(
			"Should compile stateful variable with different types",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock("{ temperature f64 $= 20.5 }"))
				fn := MustSucceed(NewRoot(nil).Add(bCtx, symbol.Symbol{
					Name: "f", Kind: symbol.KindFunction,
					Type: types.Function(types.FunctionProperties{}),
				}))
				aCtx := acontext.NewRoot(bCtx, block, fn)
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())

				Expect(FinalizeContext(ctx)).To(MatchOpcodes(
					OpI32Const, int32(0), // var ID
					OpF64Const, 20.5, // init value
					OpCall, uint32(0),
					OpLocalSet, 0, // store in local
				))
			},
		)

		It(
			"Should compile stateful variable compound assignment",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{
				count i64 $= 10
				count += 5
			}`))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())

				Expect(FinalizeContext(ctx)).To(MatchOpcodes(
					OpI32Const, int32(0),
					OpI64Const, int64(10),
					OpCall, uint32(0),
					OpLocalSet, 0,

					OpLocalGet, 0,
					OpI64Const, int64(5),
					OpI64Add,
					OpLocalSet, 0,
					OpI32Const, int32(0),
					OpLocalGet, 0,
					OpCall, uint32(1),
				))
			},
		)

		It(
			"Should compile stateful variable compound subtraction",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{
				value f64 $= 100.0
				value -= 25.5
			}`))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())

				Expect(FinalizeContext(ctx)).To(MatchOpcodes(
					OpI32Const, int32(0),
					OpF64Const, 100.0,
					OpCall, uint32(0),
					OpLocalSet, 0,

					OpLocalGet, 0,
					OpF64Const, 25.5,
					OpF64Sub,
					OpLocalSet, 0,
					OpI32Const, int32(0),
					OpLocalGet, 0,
					OpCall, uint32(1),
				))
			},
		)

		It(
			"Should compile multiple compound assignments to stateful variable",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{
				n i32 $= 1
				n *= 2
				n *= 3
			}`))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())

				Expect(FinalizeContext(ctx)).To(MatchOpcodes(
					OpI32Const, int32(0),
					OpI32Const, int32(1),
					OpCall, uint32(0),
					OpLocalSet, 0,

					OpLocalGet, 0,
					OpI32Const, int32(2),
					OpI32Mul,
					OpLocalSet, 0,
					OpI32Const, int32(0),
					OpLocalGet, 0,
					OpCall, uint32(1),

					OpLocalGet, 0,
					OpI32Const, int32(3),
					OpI32Mul,
					OpLocalSet, 0,
					OpI32Const, int32(0),
					OpLocalGet, 0,
					OpCall, uint32(1),
				))
			},
		)
	})

	DescribeTable(
		"Multi Statement Bytecode Values",
		func(bCtx SpecContext, source string, instructions ...any) {
			Expect(compileBlock(bCtx, source)).To(MatchOpcodes(instructions...))
		},
		Entry("Dual Variable Declaration",
			`
				x := 12
				y := 14
			`,
			OpI64Const, int64(12),
			OpLocalSet, 0,
			OpI64Const, int64(14),
			OpLocalSet, 1,
		),
		Entry("Declaration through assignment",
			`
				x := 12
				y := x
			`,
			OpI64Const, int64(12),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpLocalSet, 1,
		),
		Entry("Assignment",
			`
				x := 12
				x = 5
			`,
			OpI64Const, int64(12),
			OpLocalSet, 0,
			OpI64Const, int64(5),
			OpLocalSet, 0,
		),
		Entry("Single if statement",
			`
			if 8 > 5 {
			}
			`,
			OpI64Const, int64(8),
			OpI64Const, int64(5),
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpEnd,
		),
		Entry("If statement with body",
			`
			x := 0
			if 8 > 5 {
				x = 10
			}
			`,
			OpI64Const, int64(0),
			OpLocalSet, 0,
			OpI64Const, int64(8),
			OpI64Const, int64(5),
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(10),
			OpLocalSet, 0,
			OpEnd,
		),
		Entry("If-else statement",
			`
			x := 0
			if 3 > 5 {
				x = 10
			} else {
				x = 20
			}
			`,
			OpI64Const, int64(0),
			OpLocalSet, 0,
			OpI64Const, int64(3),
			OpI64Const, int64(5),
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(10),
			OpLocalSet, 0,
			OpElse,
			OpI64Const, int64(20),
			OpLocalSet, 0,
			OpEnd,
		),
		Entry("If-else if statement",
			`
			x := 0
			if 3 > 5 {
				x = 10
			} else if 4 > 2 {
				x = 15
			}
			`,
			OpI64Const, int64(0),
			OpLocalSet, 0,
			OpI64Const, int64(3),
			OpI64Const, int64(5),
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(10),
			OpLocalSet, 0,
			OpElse,
			OpI64Const, int64(4),
			OpI64Const, int64(2),
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(15),
			OpLocalSet, 0,
			OpElse,
			OpEnd,
			OpEnd,
		),
		Entry("If-else if-else statement",
			`
			x := 0
			if 3 > 5 {
				x = 10
			} else if 2 > 4 {
				x = 15
			} else {
				x = 20
			}
			`,
			OpI64Const, int64(0),
			OpLocalSet, 0,
			OpI64Const, int64(3),
			OpI64Const, int64(5),
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(10),
			OpLocalSet, 0,
			OpElse,
			OpI64Const, int64(2),
			OpI64Const, int64(4),
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(15),
			OpLocalSet, 0,
			OpElse,
			OpI64Const, int64(20),
			OpLocalSet, 0,
			OpEnd,
			OpEnd,
		),
		Entry("Nested if statements",
			`
			x := 0
			if 8 > 5 {
				if 3 > 2 {
					x = 10
				}
			}
			`,
			OpI64Const, int64(0),
			OpLocalSet, 0,
			OpI64Const, int64(8),
			OpI64Const, int64(5),
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(3),
			OpI64Const, int64(2),
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(10),
			OpLocalSet, 0,
			OpEnd,
			OpEnd,
		),
		Entry("Multiple sequential if statements",
			`
			x := 0
			if 8 > 5 {
				x = 10
			}
			if 3 > 2 {
				x = 20
			}
			`,
			OpI64Const, int64(0),
			OpLocalSet, 0,
			OpI64Const, int64(8),
			OpI64Const, int64(5),
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(10),
			OpLocalSet, 0,
			OpEnd,
			OpI64Const, int64(3),
			OpI64Const, int64(2),
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(20),
			OpLocalSet, 0,
			OpEnd,
		),
		Entry("Complex condition with logical operators",
			`
			x := 0
			if 8 > 5 and 3 < 4 {
				x = 10
			}
			`,
			OpI64Const, int64(0),
			OpLocalSet, 0,
			OpI64Const, int64(8),
			OpI64Const, int64(5),
			OpI64GtS,
			OpI32Const, int32(0),
			OpI32Ne,
			OpI32Eqz,
			OpIf, BlockTypeI32,
			OpI32Const, int32(0),
			OpElse,
			OpI64Const, int64(3),
			OpI64Const, int64(4),
			OpI64LtS,
			OpI32Const, int32(0),
			OpI32Ne,
			OpEnd,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(10),
			OpLocalSet, 0,
			OpEnd,
		),
		Entry("If with variable condition",
			`
			x := 5
			y := 3
			if x > y {
				x = 10
			}
			`,
			OpI64Const, int64(5),
			OpLocalSet, 0,
			OpI64Const, int64(3),
			OpLocalSet, 1,
			OpLocalGet, 0,
			OpLocalGet, 1,
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(10),
			OpLocalSet, 0,
			OpEnd,
		),
		Entry("Multiple variable updates in if",
			`
			x := 5
			y := 3
			if x > y {
				x = 10
				y = 20
			}
			`,
			OpI64Const, int64(5),
			OpLocalSet, 0,
			OpI64Const, int64(3),
			OpLocalSet, 1,
			OpLocalGet, 0,
			OpLocalGet, 1,
			OpI64GtS,
			OpIf, BlockTypeEmpty,
			OpI64Const, int64(10),
			OpLocalSet, 0,
			OpI64Const, int64(20),
			OpLocalSet, 1,
			OpEnd,
		),
	)

	DescribeTable(
		"Compound assignment operators",
		func(bCtx SpecContext, source string, instructions ...any) {
			Expect(compileBlock(bCtx, source)).To(MatchOpcodes(instructions...))
		},
		Entry("i64 plus equals",
			`x i64 := 10
			x += 5`,
			OpI64Const, int64(10),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpI64Const, int64(5),
			OpI64Add,
			OpLocalSet, 0,
		),
		Entry("f64 minus equals",
			`x f64 := 10.0
			x -= 2.5`,
			OpF64Const, float64(10.0),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpF64Const, 2.5,
			OpF64Sub,
			OpLocalSet, 0,
		),
		Entry("i32 multiply equals",
			`x i32 := 3
			x *= 4`,
			OpI32Const, int32(3),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpI32Const, int32(4),
			OpI32Mul,
			OpLocalSet, 0,
		),
		Entry("f32 divide equals",
			`x f32 := 10.0
			x /= 2.0`,
			OpF32Const, float32(10.0),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpF32Const, float32(2.0),
			OpF32Div,
			OpLocalSet, 0,
		),
		Entry("i64 modulo equals",
			`x i64 := 17
			x %= 5`,
			OpI64Const, int64(17),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpI64Const, int64(5),
			OpI64RemS,
			OpLocalSet, 0,
		),
	)

	DescribeTable(
		"Compound assignment between units",
		func(bCtx SpecContext, op, t string, instructions ...any) {
			source := "a " + t + " s := 2\nb " + t + " ms := 7\nb " + op + " a"
			Expect(compileBlock(bCtx, source)).To(MatchOpcodes(instructions...))
		},
		Entry("a quotient of a narrow integer in i64", "/=", "i32",
			OpI32Const, int32(2), OpLocalSet, 0,
			OpI32Const, int32(7), OpLocalSet, 1,
			OpLocalGet, 1, OpI64ExtendI32S,
			OpLocalGet, 0, OpF64ConvertI32S, OpF64Const, float64(1000), OpF64Mul,
			OpI64TruncSatF64S,
			OpI64DivS, OpI32WrapI64, OpLocalSet, 1,
		),
		Entry("a remainder of a narrow integer in i64", "%=", "i32",
			OpI32Const, int32(2), OpLocalSet, 0,
			OpI32Const, int32(7), OpLocalSet, 1,
			OpLocalGet, 1, OpI64ExtendI32S,
			OpLocalGet, 0, OpF64ConvertI32S, OpF64Const, float64(1000), OpF64Mul,
			OpI64TruncSatF64S,
			OpI64RemS, OpI32WrapI64, OpLocalSet, 1,
		),
		Entry("a sum in the unit of the variable", "+=", "i64",
			OpI64Const, int64(2), OpLocalSet, 0,
			OpI64Const, int64(7), OpLocalSet, 1,
			OpLocalGet, 1, OpLocalGet, 0,
			OpI64Const, int64(1000), OpF64Const, float64(1000),
			OpI64Const, int64(math.MinInt64), OpI64Const, int64(math.MaxInt64),
			OpCall, uint32(0), OpLocalSet, 1,
		),
	)

	Describe("Compound string concatenation", func() {
		var sLit, sConcat uint64
		compileStr := func(bCtx SpecContext, source string) []byte {
			GinkgoHelper()
			block := MustSucceed(parser.ParseBlock("{" + source + "}"))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(
				bCtx,
				aCtx.Scope,
				aCtx.TypeMap,
				resolve.NewResolver(),
			)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())
			sLit = uint64(0)
			sConcat = uint64(1)
			return FinalizeContext(ctx)
		}

		It("Should compile string += with string literal", func(bCtx SpecContext) {
			Expect(compileStr(bCtx, `
				s str := "hello"
				s += " world"
			`)).To(MatchOpcodes(
				OpI32Const, int32(0),
				OpI32Const, int32(5),
				OpCall, sLit,
				OpLocalSet, 0,

				OpLocalGet, 0,
				OpI32Const, int32(5),
				OpI32Const, int32(6),
				OpCall, sLit,
				OpCall, sConcat,
				OpLocalSet, 0,
			))
		})

		It("Should compile string += with string variable", func(bCtx SpecContext) {
			Expect(compileStr(bCtx, `
				s str := "hello"
				suffix str := " world"
				s += suffix
			`)).To(MatchOpcodes(
				OpI32Const, int32(0),
				OpI32Const, int32(5),
				OpCall, sLit,
				OpLocalSet, 0,

				OpI32Const, int32(5),
				OpI32Const, int32(6),
				OpCall, sLit,
				OpLocalSet, 1,

				OpLocalGet, 0,
				OpLocalGet, 1,
				OpCall, sConcat,
				OpLocalSet, 0,
			))
		})

		It("Should compile multiple string += operations", func(bCtx SpecContext) {
			Expect(compileStr(bCtx, `
				s str := "a"
				s += "b"
				s += "c"
			`)).To(MatchOpcodes(
				OpI32Const, int32(0),
				OpI32Const, int32(1),
				OpCall, sLit,
				OpLocalSet, 0,

				OpLocalGet, 0,
				OpI32Const, int32(1),
				OpI32Const, int32(1),
				OpCall, sLit,
				OpCall, sConcat,
				OpLocalSet, 0,

				OpLocalGet, 0,
				OpI32Const, int32(2),
				OpI32Const, int32(1),
				OpCall, sLit,
				OpCall, sConcat,
				OpLocalSet, 0,
			))
		})
	})

	DescribeTable(
		"Variable casts",
		func(bCtx SpecContext, source string, instructions ...any) {
			Expect(compileBlock(bCtx, source)).To(MatchOpcodes(instructions...))
		},
		Entry("i32 variable to f32",
			`x i32 := 42
			y := f32(x)`,
			OpI32Const, int32(42),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpF32ConvertI32S,
			OpLocalSet, 1,
		),
		Entry("i64 variable to i32",
			`x i64 := 100
			y := i32(x)`,
			OpI64Const, int64(100),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpI32WrapI64,
			OpLocalSet, 1,
		),
		Entry("i32 variable to i64",
			`x i32 := 42
			y := i64(x)`,
			OpI32Const, int32(42),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpI64ExtendI32S,
			OpLocalSet, 1,
		),
		Entry("f32 variable to i32",
			`x f32 := 3.14
			y := i32(x)`,
			OpF32Const, float32(3.14),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpI32TruncSatF32S,
			OpLocalSet, 1,
		),
		Entry("u32 variable to f32",
			`x u32 := 42
			y := f32(x)`,
			OpI32Const, int32(42),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpF32ConvertI32U,
			OpLocalSet, 1,
		),
		Entry("f32 variable to f64",
			`x f32 := 3.14
			y := f64(x)`,
			OpF32Const, float32(3.14),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpF64PromoteF32,
			OpLocalSet, 1,
		),
		Entry("f64 variable to f32",
			`x f64 := 3.14159
			y := f32(x)`,
			OpF64Const, 3.14159,
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpF32DemoteF64,
			OpLocalSet, 1,
		),
		Entry("nested variable casts",
			`x i64 := 100
			y := f32(i32(x))`,
			OpI64Const, int64(100),
			OpLocalSet, 0,
			OpLocalGet, 0,
			OpI32WrapI64,
			OpF32ConvertI32S,
			OpLocalSet, 1,
		),
	)

	Describe("Indexed Assignment", func() {
		It("Should compile indexed assignment to series", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				data series i64 := [1, 2, 3]
				data[0] = 42
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))

			// Set up function scope BEFORE analysis (required for indexed assignment)
			fnScope := MustSucceed(aCtx.Scope.Add(aCtx, symbol.Symbol{
				Name: "testFunc",
				Kind: symbol.KindFunction,
			}))
			Expect(fnScope).ToNot(BeNil())
			fn := MustSucceed(aCtx.Scope.Resolve(aCtx, "testFunc"))
			aCtx.Scope = fn

			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			Expect(aCtx.Constraints.Unify()).To(Succeed())
			for node, t := range aCtx.TypeMap {
				aCtx.TypeMap[node] = aCtx.Constraints.ApplySubstitutions(t)
			}

			ctx := context.NewRoot(
				bCtx,
				aCtx.Scope,
				aCtx.TypeMap,
				resolve.NewResolver(),
			)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			// Verify that bytecode contains correct sequence for indexed assignment:
			// 1. Create series and store in local
			// 2. For indexed assignment: get local, push index, push value, call
			// 	  set_element
			bytecode := FinalizeContext(ctx)

			Expect(bytecode).To(ContainSubstring(string([]byte{byte(OpLocalGet)})))
		})
	})

	// importsOf compiles the statements of source and returns the host functions that
	// they import.
	importsOf := func(bCtx SpecContext, source string) []string {
		GinkgoHelper()
		block := MustSucceed(parser.ParseBlock("{\n" + source + "\n}"))
		aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
		MustSucceed(aCtx.Scope.Add(aCtx, symbol.Symbol{
			Name: "testFunc",
			Kind: symbol.KindFunction,
		}))
		aCtx.Scope = MustSucceed(aCtx.Scope.Resolve(aCtx, "testFunc"))
		analyzer.AnalyzeBlock(aCtx)
		Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
		Expect(aCtx.Constraints.Unify()).To(Succeed())
		for node, t := range aCtx.TypeMap {
			aCtx.TypeMap[node] = aCtx.Constraints.ApplySubstitutions(t)
		}
		ctx := context.NewRoot(
			bCtx,
			aCtx.Scope,
			aCtx.TypeMap,
			resolve.NewResolver(),
		)
		Expect(statement.CompileBlock(ctx.Child(block))).To(BeFalse())
		FinalizeContext(ctx)
		return ImportNames(bCtx, ctx.Module)
	}

	It("Should convert a series that a compound assignment adds", func(
		bCtx SpecContext,
	) {
		Expect(importsOf(bCtx, "a := [1s, 2s]\nm := [1ms, 2ms]\nm += a")).To(
			ContainElement("unit_series_add_i64"),
		)
	})

	DescribeTable("Should set an element of a stateful series in its state",
		func(bCtx SpecContext, write string) {
			names := importsOf(bCtx, "s series i64 $= [1, 2]\n"+write)
			Expect(names).To(ContainElement("set_series_element_i64"))
			Expect(names).ToNot(ContainElement("store_series_i64"))
		},
		Entry("assignment", "s[0] = 5"),
		Entry("compound assignment", "s[-1] += 5"),
	)

	Describe("Series Literals with Inferred Variables and Literal Coercion", func() {
		It(
			"Should compile inferred int variable with exact-integer float literal",
			func(bCtx SpecContext) {
				// a := 5 creates an i64 variable
				// 12.0 is an exact integer float that should coerce to i64
				// Result: series[i64] with elements [5, 12]
				block := MustSucceed(parser.ParseBlock(`{
				a := 5
				x := [a, 12.0]
			}`))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())

				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())

				Expect(FinalizeContext(ctx)).To(MatchOpcodes(
					// a := 5
					OpI64Const, int64(5),
					OpLocalSet, 0,
					// x := [a, 12.0] - create series[i64] with 2 elements
					OpI32Const, int32(2),
					OpCall, uint32(0),
					// set element 0 = a
					OpI32Const, int32(0),
					OpLocalGet, 0,
					OpCall, uint32(1),
					// set element 1 = 12 (12.0 coerced to i64)
					OpI32Const, int32(1),
					OpI64Const, int64(12),
					OpCall, uint32(1),
					// store series in x
					OpLocalSet, 1,
				))
			},
		)

		It(
			"Should compile inferred float variable with int literal",
			func(bCtx SpecContext) {
				// a := 12.0 creates an f64 variable
				// 5 is an int literal that should coerce to f64
				// Result: series[f64] with elements [12.0, 5.0]
				block := MustSucceed(parser.ParseBlock(`{
				a := 12.0
				x := [a, 5]
			}`))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())

				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())

				Expect(FinalizeContext(ctx)).To(MatchOpcodes(
					// a := 12.0
					OpF64Const, float64(12.0),
					OpLocalSet, 0,
					// x := [a, 5] - create series[f64] with 2 elements
					OpI32Const, int32(2),
					OpCall, uint32(0),
					// set element 0 = a
					OpI32Const, int32(0),
					OpLocalGet, 0,
					OpCall, uint32(1),
					// set element 1 = 5.0 (5 coerced to f64)
					OpI32Const, int32(1),
					OpF64Const, float64(5),
					OpCall, uint32(1),
					// store series in x
					OpLocalSet, 1,
				))
			},
		)

		It(
			"Should compile multiple inferred variables with mixed literals",
			func(bCtx SpecContext) {
				// a := 5, b := 10 creates i64 variables
				// 15.0 is an exact integer float that should coerce to i64
				// Result: series[i64] with elements [5, 10, 15]
				block := MustSucceed(parser.ParseBlock(`{
				a := 5
				b := 10
				x := [a, b, 15.0]
			}`))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())

				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())

				Expect(FinalizeContext(ctx)).To(MatchOpcodes(
					// a := 5
					OpI64Const, int64(5),
					OpLocalSet, 0,
					// b := 10
					OpI64Const, int64(10),
					OpLocalSet, 1,
					// x := [a, b, 15.0] - create series[i64] with 3 elements
					OpI32Const, int32(3),
					OpCall, uint32(0),
					// set element 0 = a
					OpI32Const, int32(0),
					OpLocalGet, 0,
					OpCall, uint32(1),
					// set element 1 = b
					OpI32Const, int32(1),
					OpLocalGet, 1,
					OpCall, uint32(1),
					// set element 2 = 15 (15.0 coerced to i64)
					OpI32Const, int32(2),
					OpI64Const, int64(15),
					OpCall, uint32(1),
					// store series in x
					OpLocalSet, 2,
				))
			},
		)
	})

	Describe("Channel Operations", func() {
		compileWithChannels := func(bCtx SpecContext, source string, resolver []symbol.Symbol) []byte {
			GinkgoHelper()
			block := MustSucceed(parser.ParseBlock("{" + source + "}"))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil, resolver...))
			fnScope := MustSucceed(aCtx.Scope.Add(aCtx, symbol.Symbol{
				Name: "testFunc",
				Kind: symbol.KindFunction,
			}))
			Expect(fnScope).ToNot(BeNil())
			fnScope.Channels = types.NewChannels()
			fn := MustSucceed(aCtx.Scope.Resolve(aCtx, "testFunc"))
			aCtx.Scope = fn
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(
				bCtx,
				aCtx.Scope,
				aCtx.TypeMap,
				resolve.NewResolver(),
			)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())
			return FinalizeContext(ctx)
		}

		Describe("Channel Writes", func() {
			DescribeTable(
				"Should compile channel write for numeric types",
				func(bCtx SpecContext, typeName string, arcType types.Type, valueCode string, expectedValueOps ...any) {
					resolver := []symbol.Symbol{
						{
							Name: "test_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(arcType),
							ID:   100,
						},
					}
					source := "test_ch = " + valueCode
					bytecode := compileWithChannels(bCtx, source, resolver)
					expected := slices.Concat(
						[]any{OpI32Const, int32(100)},
						expectedValueOps,
						[]any{OpCall, uint32(0)},
					)
					Expect(bytecode).To(MatchOpcodes(expected...))
				},
				Entry("i8", "i8", types.I8(), "42", OpI32Const, int32(42)),
				Entry("i16", "i16", types.I16(), "42", OpI32Const, int32(42)),
				Entry("i32", "i32", types.I32(), "42", OpI32Const, int32(42)),
				Entry("i64", "i64", types.I64(), "42", OpI64Const, int64(42)),
				Entry("u8", "u8", types.U8(), "42", OpI32Const, int32(42)),
				Entry("u16", "u16", types.U16(), "42", OpI32Const, int32(42)),
				Entry("u32", "u32", types.U32(), "42", OpI32Const, int32(42)),
				Entry("u64", "u64", types.U64(), "42", OpI64Const, int64(42)),
				Entry("f32", "f32", types.F32(), "3.14", OpF32Const, float32(3.14)),
				Entry(
					"f64",
					"f64",
					types.F64(),
					"3.14159",
					OpF64Const,
					float64(3.14159),
				),
			)

			It(
				"Should compile f64 channel write with float literal",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "f64_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   200,
						},
					}
					bytecode := compileWithChannels(bCtx, "f64_ch = 3.14159", resolver)

					Expect(bytecode).To(MatchOpcodes(
						OpI32Const, int32(200), // channel ID
						OpF64Const, float64(3.14159), // value
						OpCall, uint32(0), // channel_write_f64
					))
				},
			)

			It(
				"Should compile f32 channel write with float literal",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "f32_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F32()),
							ID:   300,
						},
					}
					bytecode := compileWithChannels(bCtx, "f32_ch = 2.718", resolver)

					Expect(bytecode).To(MatchOpcodes(
						OpI32Const, int32(300), // channel ID
						OpF32Const, float32(2.718), // value
						OpCall, uint32(0), // channel_write_f32
					))
				},
			)

			It(
				"Should compile channel write with variable value",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "output_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   400,
						},
					}
					bytecode := compileWithChannels(bCtx, `
					x i32 := 42
					output_ch = x
				`, resolver)

					Expect(bytecode).To(MatchOpcodes(
						// x := 42
						OpI32Const, int32(42),
						OpLocalSet, 0,
						// output_ch = x
						OpI32Const, int32(400), // channel ID
						OpLocalGet, 0, // get x
						OpCall, uint32(0), // channel_write_i32
					))
				},
			)

			It(
				"Should compile channel write with expression value",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "result_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I64()),
							ID:   500,
						},
					}
					bytecode := compileWithChannels(bCtx, `
					a i64 := 10
					b i64 := 20
					result_ch = a + b
				`, resolver)

					Expect(bytecode).To(MatchOpcodes(
						// a := 10
						OpI64Const, int64(10),
						OpLocalSet, 0,
						// b := 20
						OpI64Const, int64(20),
						OpLocalSet, 1,
						// result_ch = a + b
						OpI32Const, int32(500), // channel ID pushed first
						OpLocalGet, 0, // a
						OpLocalGet, 1, // b
						OpI64Add,          // a + b
						OpCall, uint32(0), // channel_write_i64
					))
				},
			)

			It("Should compile multiple channel writes", func(bCtx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "ch1",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   600,
					},
					{
						Name: "ch2",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   700,
					},
				}
				bytecode := compileWithChannels(bCtx, `
					ch1 = 100
					ch2 = 3.14
				`, resolver)

				Expect(bytecode).To(MatchOpcodes(
					// ch1 = 100
					OpI32Const, int32(600),
					OpI32Const, int32(100),
					OpCall, uint32(0),
					// ch2 = 3.14
					OpI32Const, int32(700),
					OpF64Const, float64(3.14),
					OpCall, uint32(1),
				))
			})

			It(
				"Should compile channel write to timestamp channel via write_i64",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "ts_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.TimeStamp()),
							ID:   800,
						},
					}
					// Value chosen so that any narrowing through float32 would round
					// to a different integer (float32 ULP at this magnitude is 2^37).
					bytecode := compileWithChannels(
						bCtx,
						"ts_ch = 1778020940471336961",
						resolver,
					)

					Expect(bytecode).To(MatchOpcodes(
						OpI32Const, int32(800),
						OpI64Const, int64(1778020940471336961),
						OpCall, uint32(0),
					))
				},
			)
		})

		Describe("Channel Reads", func() {
			It(
				"Should compile channel read in variable declaration",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   100,
						},
					}
					bytecode := compileWithChannels(bCtx, `
					x f64 := sensor
				`, resolver)

					Expect(bytecode).To(MatchOpcodes(
						OpI32Const, int32(100), // channel ID
						OpCall, uint32(0), // channel_read_f64
						OpLocalSet, 0, // store in x
					))
				},
			)

			DescribeTable("Should compile channel read for numeric types",
				func(bCtx SpecContext, typeName string, arcType types.Type) {
					resolver := []symbol.Symbol{
						{
							Name: "test_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(arcType),
							ID:   100,
						},
					}
					source := "x " + typeName + " := test_ch"
					bytecode := compileWithChannels(bCtx, source, resolver)

					Expect(bytecode).To(MatchOpcodes(
						OpI32Const, int32(100), // channel ID
						OpCall, uint32(0), // channel_read_<type>
						OpLocalSet, 0, // store in local
					))
				},
				Entry("i8", "i8", types.I8()),
				Entry("i16", "i16", types.I16()),
				Entry("i32", "i32", types.I32()),
				Entry("i64", "i64", types.I64()),
				Entry("u8", "u8", types.U8()),
				Entry("u16", "u16", types.U16()),
				Entry("u32", "u32", types.U32()),
				Entry("u64", "u64", types.U64()),
				Entry("f32", "f32", types.F32()),
				Entry("f64", "f64", types.F64()),
			)

			It("Should compile channel read in expression", func(bCtx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "pressure",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   200,
					},
				}
				bytecode := compileWithChannels(bCtx, `
					threshold f64 := 100.0
					result f64 := pressure * 2.0
				`, resolver)

				Expect(bytecode).To(MatchOpcodes(
					// threshold := 100.0
					OpF64Const, float64(100.0),
					OpLocalSet, 0,
					// result := pressure * 2.0
					OpI32Const, int32(200), // channel ID
					OpCall, uint32(0), // channel_read_f64
					OpF64Const, float64(2.0),
					OpF64Mul,
					OpLocalSet, 1,
				))
			})

			It("Should compile channel read in comparison", func(bCtx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "temp",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   300,
					},
				}
				bytecode := compileWithChannels(bCtx, `
					x i32 := 0
					if temp > 100 {
						x = 1
					}
				`, resolver)

				Expect(bytecode).To(MatchOpcodes(
					// x := 0
					OpI32Const, int32(0),
					OpLocalSet, 0,
					// if temp > 100
					OpI32Const, int32(300), // channel ID
					OpCall, uint32(0), // channel_read_i32
					OpI32Const, int32(100),
					OpI32GtS,
					OpIf, BlockTypeEmpty,
					// x = 1
					OpI32Const, int32(1),
					OpLocalSet, 0,
					OpEnd,
				))
			})

			It("Should compile multiple channel reads", func(bCtx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "ch1",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   400,
					},
					{
						Name: "ch2",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   500,
					},
				}
				bytecode := compileWithChannels(bCtx, `
					sum i32 := ch1 + ch2
				`, resolver)

				Expect(bytecode).To(MatchOpcodes(
					OpI32Const, int32(400), // ch1 ID
					OpCall, uint32(0), // channel_read_i32
					OpI32Const, int32(500), // ch2 ID
					OpCall, uint32(0), // channel_read_i32
					OpI32Add,
					OpLocalSet, 0,
				))
			})
		})

		Describe("Channel Alias Reads", func() {
			It(
				"Should compile channel read/write read assigned to f64 scalar",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   100,
						},
					}
					bytecode := compileWithChannels(bCtx, `
					local_ref := sensor
					value f64 := 0.0
					value = local_ref
				`, resolver)

					Expect(bytecode).To(MatchOpcodes(
						// local_ref := sensor (stores channel ID in local)
						OpI32Const, int32(100),
						OpLocalSet, 0,
						// value := 0.0
						OpF64Const, float64(0.0),
						OpLocalSet, 1,
						// value = local_ref (get channel ID from local, read channel)
						OpLocalGet, 0,
						OpCall, uint32(0),
						OpLocalSet, 1,
					))
				},
			)

			It(
				"Should compile a channel read/write of a chan-typed local variable",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   100,
						},
					}
					bytecode := compileWithChannels(bCtx, `
					first_ref := sensor
					second_ref := first_ref
					value f64 := 0.0
					value = second_ref
				`, resolver)

					Expect(bytecode).To(MatchOpcodes(
						// first_ref := sensor (global channel → store channel ID in
						// local 0)
						OpI32Const, int32(100),
						OpLocalSet, 0,
						// second_ref := first_ref (chan-typed variable → copy channel
						// ID, local 1)
						OpLocalGet, 0,
						OpLocalSet, 1,
						// value := 0.0 (local 2)
						OpF64Const, float64(0.0),
						OpLocalSet, 2,
						// value = second_ref (read channel via alias)
						OpLocalGet, 1,
						OpCall, uint32(0),
						OpLocalSet, 2,
					))
				},
			)

			It(
				"Should compile channel read/write read assigned to stateful f64 scalar",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   100,
						},
					}
					bytecode := compileWithChannels(bCtx, `
					local_ref := sensor
					value f64 $= 0.0
					value = local_ref
				`, resolver)

					Expect(bytecode).To(MatchOpcodes(
						// local_ref := sensor (stores channel ID)
						OpI32Const, int32(100),
						OpLocalSet, 0,
						// value f64 $= 0.0 (state ID = 1 because local_ref takes slot
						// 0)
						OpI32Const, int32(1),
						OpF64Const, float64(0.0),
						OpCall, uint32(0),
						OpLocalSet, 1,
						// value = local_ref (read channel via alias, store + persist)
						OpLocalGet, 0,
						OpCall, uint32(1),
						OpLocalSet, 1,
						OpI32Const, int32(1),
						OpLocalGet, 1,
						OpCall, uint32(2),
					))
				},
			)

			It(
				"Should compile i32 channel read/write read assigned to i32 scalar",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "int_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   200,
						},
					}
					bytecode := compileWithChannels(bCtx, `
					ref := int_ch
					result i32 := 0
					result = ref
				`, resolver)

					Expect(bytecode).To(MatchOpcodes(
						// ref := int_ch (stores channel ID)
						OpI32Const, int32(200),
						OpLocalSet, 0,
						// result := 0
						OpI32Const, int32(0),
						OpLocalSet, 1,
						// result = ref (get channel ID, read, store)
						OpLocalGet, 0,
						OpCall, uint32(0),
						OpLocalSet, 1,
					))
				},
			)

			It(
				"Should compile channel read/write read written to another channel",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   100,
						},
						{
							Name: "output_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   200,
						},
					}
					bytecode := compileWithChannels(bCtx, `
					sensor_ref := sensor
					output_ch = sensor_ref
				`, resolver)

					Expect(bytecode).To(MatchOpcodes(
						// sensor_ref := sensor (stores channel ID)
						OpI32Const, int32(100),
						OpLocalSet, 0,
						// output_ch = sensor_ref (push output ID, read alias, write)
						OpI32Const, int32(200),
						OpLocalGet, 0,
						OpCall, uint32(0),
						OpCall, uint32(1),
					))
				},
			)

			It(
				"Should compile conditional channel read/write read with scalar assignment",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   100,
						},
					}
					bytecode := compileWithChannels(bCtx, `
					ref := sensor
					value f64 := 0.0
					if ref > 100.0 { value = ref }
				`, resolver)

					Expect(bytecode).To(MatchOpcodes(
						// ref := sensor (stores channel ID)
						OpI32Const, int32(100),
						OpLocalSet, 0,
						// value := 0.0
						OpF64Const, float64(0.0),
						OpLocalSet, 1,
						// if ref > 100.0
						OpLocalGet, 0,
						OpCall, uint32(0),
						OpF64Const, float64(100.0),
						OpF64Gt,
						OpIf, BlockTypeEmpty,
						// value = ref
						OpLocalGet, 0,
						OpCall, uint32(0),
						OpLocalSet, 1,
						OpEnd,
					))
				},
			)
		})

		Describe("Channel Read and Write Combined", func() {
			It(
				"Should compile reading from one channel and writing to another",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "input_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   100,
						},
						{
							Name: "output_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
							ID:   200,
						},
					}
					bytecode := compileWithChannels(bCtx, `
					output_ch = input_ch * 2.0
				`, resolver)

					Expect(bytecode).To(MatchOpcodes(
						// Push output channel ID first (before expression)
						OpI32Const, int32(200),
						// Read from input_ch
						OpI32Const, int32(100),
						OpCall, uint32(0),
						// Multiply by 2.0
						OpF64Const, float64(2.0),
						OpF64Mul,
						// Write to output_ch
						OpCall, uint32(1),
					))
				},
			)

			It(
				"Should compile conditional channel write based on channel read",
				func(bCtx SpecContext) {
					resolver := []symbol.Symbol{
						{
							Name: "sensor",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   100,
						},
						{
							Name: "alarm",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   200,
						},
					}
					bytecode := compileWithChannels(bCtx, `
					if sensor > 50 {
						alarm = 1
					}
				`, resolver)

					Expect(bytecode).To(MatchOpcodes(
						// if sensor > 50
						OpI32Const, int32(100),
						OpCall, uint32(0),
						OpI32Const, int32(50),
						OpI32GtS,
						OpIf, BlockTypeEmpty,
						// alarm = 1
						OpI32Const, int32(200),
						OpI32Const, int32(1),
						OpCall, uint32(1),
						OpEnd,
					))
				},
			)
		})
	})

	Describe("Chan-typed Input Parameter Operations", func() {
		// compileWithChanInput compiles source in a function with a chan-typed input
		// "ch".
		compileWithChanInput := func(
			bCtx SpecContext,
			source string,
			inputType types.Type,
		) []byte {
			GinkgoHelper()
			block := MustSucceed(parser.ParseBlock("{" + source + "}"))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			fnScope := MustSucceed(aCtx.Scope.Add(aCtx, symbol.Symbol{
				Name: "testFunc",
				Kind: symbol.KindFunction,
			}))
			Expect(fnScope).ToNot(BeNil())
			fnScope.Channels = types.NewChannels()
			fn := MustSucceed(aCtx.Scope.Resolve(aCtx, "testFunc"))
			aCtx.Scope = fn
			MustSucceed(aCtx.Scope.Add(aCtx, symbol.Symbol{
				Name: "ch",
				Kind: symbol.KindInput,
				Type: inputType,
			}))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(
				bCtx,
				aCtx.Scope,
				aCtx.TypeMap,
				resolve.NewResolver(),
			)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())
			return FinalizeContext(ctx)
		}

		It(
			"Should compile f32 channel write through chan-typed input param",
			func(bCtx SpecContext) {
				bytecode := compileWithChanInput(bCtx,
					`ch = 77.0`,
					types.Chan(types.F32()),
				)
				Expect(bytecode).To(MatchOpcodes(
					OpLocalGet, 0,
					OpF32Const, float32(77.0),
					OpCall, uint32(0),
				))
			},
		)

		It(
			"Should compile f64 channel write through chan-typed input param",
			func(bCtx SpecContext) {
				bytecode := compileWithChanInput(bCtx,
					`ch = 3.14`,
					types.Chan(types.F64()),
				)
				Expect(bytecode).To(MatchOpcodes(
					OpLocalGet, 0,
					OpF64Const, float64(3.14),
					OpCall, uint32(0),
				))
			},
		)

		It(
			"Should compile i32 channel write through chan-typed input param",
			func(bCtx SpecContext) {
				bytecode := compileWithChanInput(bCtx,
					`ch = 42`,
					types.Chan(types.I32()),
				)
				Expect(bytecode).To(MatchOpcodes(
					OpLocalGet, 0,
					OpI32Const, int32(42),
					OpCall, uint32(0),
				))
			},
		)

		It(
			"Should compile channel read from chan-typed input param",
			func(bCtx SpecContext) {
				bytecode := compileWithChanInput(bCtx,
					`x f32 := ch`,
					types.Chan(types.F32()),
				)
				Expect(bytecode).To(MatchOpcodes(
					OpLocalGet, 0,
					OpCall, uint32(0),
					OpLocalSet, 1,
				))
			},
		)

		It(
			"Should compile read and write through chan-typed input param",
			func(bCtx SpecContext) {
				bytecode := compileWithChanInput(bCtx,
					`value f64 := ch
				ch = value * 2.0`,
					types.Chan(types.F64()),
				)
				Expect(bytecode).To(MatchOpcodes(
					OpLocalGet, 0,
					OpCall, uint32(0),
					OpLocalSet, 1,
					OpLocalGet, 0,
					OpLocalGet, 1,
					OpF64Const, float64(2.0),
					OpF64Mul,
					OpCall, uint32(1),
				))
			},
		)
	})
	Describe("For Loops", func() {
		It("Should compile range loop with 1 arg", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				for i := range(3) {
					x := i
				}
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			Expect(ctx.Writer.Bytes()).To(MatchOpcodes(
				// i = 0 (default start)
				OpI64Const, int64(0),
				OpLocalSet, 0, // i
				// __for_limit = 3
				OpI64Const, int64(3),
				OpLocalSet, 1, // __for_limit
				// block $break
				OpBlock, BlockTypeEmpty,
				// loop $loop_header
				OpLoop, BlockTypeEmpty,
				LoopBudget(),
				// i >= limit => br $break
				OpLocalGet, 0, // i
				OpLocalGet, 1, // __for_limit
				OpI64GeS,
				OpBrIf, uint32(1),
				// block $continue
				OpBlock, BlockTypeEmpty,
				// x := i
				OpLocalGet, 0,
				OpLocalSet, 2, // x
				// end block $continue
				OpEnd,
				// i = i + 1
				OpLocalGet, 0,
				OpI64Const, int64(1),
				OpI64Add,
				OpLocalSet, 0,
				// br $loop_header
				OpBr, uint32(0),
				// end loop
				OpEnd,
				// end block $break
				OpEnd,
			))
		})

		It("Should compile range loop with 2 args", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				for i := range(5, 10) {
					x := i
				}
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			Expect(ctx.Writer.Bytes()).To(MatchOpcodes(
				// i = 5 (start)
				OpI64Const, int64(5),
				OpLocalSet, 0, // i
				// __for_limit = 10
				OpI64Const, int64(10),
				OpLocalSet, 1, // __for_limit
				// block $break
				OpBlock, BlockTypeEmpty,
				// loop $loop_header
				OpLoop, BlockTypeEmpty,
				LoopBudget(),
				// i >= limit => br $break
				OpLocalGet, 0,
				OpLocalGet, 1,
				OpI64GeS,
				OpBrIf, uint32(1),
				// block $continue
				OpBlock, BlockTypeEmpty,
				// x := i
				OpLocalGet, 0,
				OpLocalSet, 2,
				// end block $continue
				OpEnd,
				// i = i + 1
				OpLocalGet, 0,
				OpI64Const, int64(1),
				OpI64Add,
				OpLocalSet, 0,
				// br $loop_header
				OpBr, uint32(0),
				OpEnd,
				OpEnd,
			))
		})

		It("Should compile conditional (while-style) for loop", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				running i32 := 1
				for running {
					running = 0
				}
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			Expect(ctx.Writer.Bytes()).To(MatchOpcodes(
				// running = 1
				OpI32Const, int32(1),
				OpLocalSet, 0,
				// block $break
				OpBlock, BlockTypeEmpty,
				// loop $continue
				OpLoop, BlockTypeEmpty,
				LoopBudget(),
				// condition: running
				OpLocalGet, 0,
				OpI32Eqz,
				OpBrIf, uint32(1),
				// running = 0
				OpI32Const, int32(0),
				OpLocalSet, 0,
				// br $continue
				OpBr, uint32(0),
				OpEnd,
				OpEnd,
			))
		})

		It("Should compile infinite loop with break", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				for {
					break
				}
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			Expect(ctx.Writer.Bytes()).To(MatchOpcodes(
				// block $break
				OpBlock, BlockTypeEmpty,
				// loop $continue
				OpLoop, BlockTypeEmpty,
				LoopBudget(),
				// break → br $break (label 1 from inside loop)
				OpBr, uint32(1),
				// br $continue (unreachable but emitted)
				OpBr, uint32(0),
				OpEnd,
				OpEnd,
			))
		})

		It(
			"Should compile break inside if inside for (correct label depth)",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{
				x i32 := 1
				for x {
					if x {
						break
					}
					x = 0
				}
			}`))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				analyzer.AnalyzeBlock(aCtx)
				Expect(*aCtx.Diagnostics).To(ConsistOf(
					HaveField("Code", codes.TruthyCondition.Code),
				))
				ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())

				Expect(ctx.Writer.Bytes()).To(MatchOpcodes(
					// x = 1
					OpI32Const, int32(1),
					OpLocalSet, 0,
					// block $break (depth 1)
					OpBlock, BlockTypeEmpty,
					// loop $continue (depth 2)
					OpLoop, BlockTypeEmpty,
					LoopBudget(),
					// condition: x
					OpLocalGet, 0,
					OpI32Eqz,
					OpBrIf, uint32(1),
					// if x (depth 3)
					OpLocalGet, 0,
					OpIf, BlockTypeEmpty,
					// break → br 2 (skip if block + loop to reach block $break)
					OpBr, uint32(2),
					OpEnd,
					// x = 0
					OpI32Const, int32(0),
					OpLocalSet, 0,
					// br $continue
					OpBr, uint32(0),
					OpEnd,
					OpEnd,
				))
			},
		)

		It("Should compile continue inside for loop", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				for i := range(10) {
					continue
				}
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			Expect(ctx.Writer.Bytes()).To(MatchOpcodes(
				// i = 0
				OpI64Const, int64(0),
				OpLocalSet, 0,
				// __for_limit = 10
				OpI64Const, int64(10),
				OpLocalSet, 1,
				// block $break
				OpBlock, BlockTypeEmpty,
				// loop $loop_header
				OpLoop, BlockTypeEmpty,
				LoopBudget(),
				// i >= limit
				OpLocalGet, 0,
				OpLocalGet, 1,
				OpI64GeS,
				OpBrIf, uint32(1),
				// block $continue
				OpBlock, BlockTypeEmpty,
				// continue → br $continue (label 0, exits to increment)
				OpBr, uint32(0),
				// end block $continue
				OpEnd,
				// i = i + 1
				OpLocalGet, 0,
				OpI64Const, int64(1),
				OpI64Add,
				OpLocalSet, 0,
				// br $loop_header
				OpBr, uint32(0),
				OpEnd,
				OpEnd,
			))
		})

		It("Should compile range loop with 3 args (step)", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				for i := range(0, 10, 2) {
					x := i
				}
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			// i=0, __for_limit=1, __for_step=2, x=3
			Expect(ctx.Writer.Bytes()).To(MatchOpcodes(
				// i = 0 (start)
				OpI64Const, int64(0),
				OpLocalSet, 0, // i
				// __for_limit = 10
				OpI64Const, int64(10),
				OpLocalSet, 1, // __for_limit
				// __for_step = 2
				OpI64Const, int64(2),
				OpLocalSet, 2, // __for_step
				// block $break
				OpBlock, BlockTypeEmpty,
				// loop $loop_header
				OpLoop, BlockTypeEmpty,
				LoopBudget(),
				// direction-aware exit condition
				OpLocalGet, 2, // step
				OpI64Const, int64(0),
				OpI64GtS, // step > 0?
				OpIf, BlockTypeI32,
				OpLocalGet, 0, // i
				OpLocalGet, 1, // limit
				OpI64GeS, // ascending: i >= limit
				OpElse,
				OpLocalGet, 0, // i
				OpLocalGet, 1, // limit
				OpI64LeS, // descending: i <= limit
				OpEnd,
				OpBrIf, uint32(1),
				// block $continue
				OpBlock, BlockTypeEmpty,
				// x := i
				OpLocalGet, 0,
				OpLocalSet, 3, // x
				// end block $continue
				OpEnd,
				// exit when one more step reaches the limit
				OpLocalGet, 2, // step
				OpI64Const, int64(0),
				OpI64GtS, // step > 0?
				OpIf, BlockTypeI32,
				OpLocalGet, 1, // limit
				OpLocalGet, 0, // i
				OpI64Sub,
				OpLocalGet, 2, // step
				OpI64LeU, // ascending: limit - i <= step
				OpElse,
				OpLocalGet, 0, // i
				OpLocalGet, 1, // limit
				OpI64Sub,
				OpI64Const, int64(0),
				OpLocalGet, 2, // step
				OpI64Sub,
				OpI64LeU, // descending: i - limit <= -step
				OpEnd,
				OpBrIf, uint32(1),
				// i = i + step
				OpLocalGet, 0,
				OpLocalGet, 2, // __for_step
				OpI64Add,
				OpLocalSet, 0,
				// br $loop_header
				OpBr, uint32(0),
				OpEnd,
				OpEnd,
			))
		})

		It("Should compile range loop with negative bounds", func(bCtx SpecContext) {
			// Negative literals compile as unary negation (not a single
			// i64.const -5), so exact opcode matching is impractical.
			// We verify compilation succeeds and key structural opcodes
			// are present.
			block := MustSucceed(parser.ParseBlock(`{
				for i := range(-5, 5) {
					x := i
				}
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			bytecode := ctx.Writer.Bytes()
			Expect(
				slices.Contains(bytecode, byte(OpBlock)),
			).To(BeTrue(), "missing block")
			Expect(slices.Contains(bytecode, byte(OpLoop))).To(BeTrue(), "missing loop")
			Expect(
				slices.Contains(bytecode, byte(OpI64GeS)),
			).To(BeTrue(), "missing exit condition")
			Expect(
				slices.Contains(bytecode, byte(OpI64Add)),
			).To(BeTrue(), "missing increment")
		})

		It("Should compile range loop with explicit i32 type", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				for i := range(i32(5)) {
					x := i
				}
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			Expect(ctx.Writer.Bytes()).To(MatchOpcodes(
				// i = 0 (i32)
				OpI32Const, int32(0),
				OpLocalSet, 0,
				// __for_limit = 5 (i32)
				OpI32Const, int32(5),
				OpLocalSet, 1,
				// block $break
				OpBlock, BlockTypeEmpty,
				// loop $loop_header
				OpLoop, BlockTypeEmpty,
				LoopBudget(),
				// i >= limit
				OpLocalGet, 0,
				OpLocalGet, 1,
				OpI32GeS,
				OpBrIf, uint32(1),
				// block $continue
				OpBlock, BlockTypeEmpty,
				// x := i
				OpLocalGet, 0,
				OpLocalSet, 2,
				// end block $continue
				OpEnd,
				// i = i + 1 (i32)
				OpLocalGet, 0,
				OpI32Const, int32(1),
				OpI32Add,
				OpLocalSet, 0,
				// br $loop_header
				OpBr, uint32(0),
				OpEnd,
				OpEnd,
			))
		})

		It("Should compile conditional loop with block body", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				x i32 := 10
				sum i32 := 0
				for x > 0 {
					sum = sum + x
					x = x - 1
				}
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			bytecode := ctx.Writer.Bytes()
			Expect(
				slices.Contains(bytecode, byte(OpBlock)),
			).To(BeTrue(), "missing block")
			Expect(slices.Contains(bytecode, byte(OpLoop))).To(BeTrue(), "missing loop")
			Expect(
				slices.Contains(bytecode, byte(OpI32Eqz)),
			).To(BeTrue(), "missing condition eqz")
			Expect(
				slices.Contains(bytecode, byte(OpI32Sub)),
			).To(BeTrue(), "missing decrement")
		})

		It("Should compile infinite loop with continue", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				x i32 := 0
				for {
					x = x + 1
					if x > 10 {
						break
					}
					if x == 5 {
						continue
					}
				}
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())

			bytecode := ctx.Writer.Bytes()
			Expect(
				slices.Contains(bytecode, byte(OpBlock)),
			).To(BeTrue(), "missing block")
			Expect(slices.Contains(bytecode, byte(OpLoop))).To(BeTrue(), "missing loop")
			Expect(
				slices.Contains(bytecode, byte(OpI32Add)),
			).To(BeTrue(), "missing increment")
			// break and continue both emit br instructions
			Expect(
				slices.Contains(bytecode, byte(OpBr)),
			).To(BeTrue(), "missing br for break/continue")
		})

		// Series iteration compiles to WASM that calls external functions
		// (series.len, series.index_*). The byte values for those Call
		// instructions change depending on import order, so we can't do an
		// exact byte-for-byte match like the range loop tests. Instead we
		// check that key opcodes are present in the output.

		It("Should compile series iteration (single-ident)", func(bCtx SpecContext) {
			compileForLoop := func(source string) []byte {
				GinkgoHelper()
				block := MustSucceed(parser.ParseBlock("{" + source + "}"))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
				ctx := context.NewRoot(
					bCtx, aCtx.Scope, aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())
				return FinalizeContext(ctx)
			}
			bytecode := compileForLoop(`
				data series i32 := [1, 2, 3]
				sum i32 := 0
				for x := data {
					sum = sum + x
				}
			`)
			// block/loop/end structure for the for loop
			Expect(
				slices.Contains(bytecode, byte(OpBlock)),
			).To(BeTrue(), "missing block opcode")
			Expect(
				slices.Contains(bytecode, byte(OpLoop)),
			).To(BeTrue(), "missing loop opcode")
			// idx >= len exit condition
			Expect(
				slices.Contains(bytecode, byte(OpI32GeS)),
			).To(BeTrue(), "missing i32.ge_s for exit condition")
			// idx increment: idx + 1
			Expect(
				slices.Contains(bytecode, byte(OpI32Add)),
			).To(BeTrue(), "missing i32.add for index increment")
			// i32.wrap_i64 to convert series.len result
			Expect(
				slices.Contains(bytecode, byte(OpI32WrapI64)),
			).To(BeTrue(), "missing i32.wrap_i64 for len conversion")
			// Call instructions for series.len and series.index
			Expect(
				slices.Contains(bytecode, byte(OpCall)),
			).To(BeTrue(), "missing call opcode for host functions")
		})

		It("Should compile series iteration (two-ident)", func(bCtx SpecContext) {
			compileForLoop := func(source string) []byte {
				GinkgoHelper()
				block := MustSucceed(parser.ParseBlock("{" + source + "}"))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
				ctx := context.NewRoot(
					bCtx, aCtx.Scope, aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())
				return FinalizeContext(ctx)
			}
			bytecode := compileForLoop(`
				data series i32 := [10, 20, 30]
				sum i32 := 0
				for i, x := data {
					sum = sum + x * (i + 1)
				}
			`)
			Expect(
				slices.Contains(bytecode, byte(OpBlock)),
			).To(BeTrue(), "missing block opcode")
			Expect(
				slices.Contains(bytecode, byte(OpLoop)),
			).To(BeTrue(), "missing loop opcode")
			Expect(
				slices.Contains(bytecode, byte(OpI32GeS)),
			).To(BeTrue(), "missing i32.ge_s for exit condition")
			Expect(
				slices.Contains(bytecode, byte(OpI32Add)),
			).To(BeTrue(), "missing i32.add for index increment")
			Expect(
				slices.Contains(bytecode, byte(OpI32WrapI64)),
			).To(BeTrue(), "missing i32.wrap_i64 for len conversion")
			Expect(
				slices.Contains(bytecode, byte(OpCall)),
			).To(BeTrue(), "missing call opcode for host functions")
			// Two-ident form should also have i32.mul for the weighted sum body
			Expect(
				slices.Contains(bytecode, byte(OpI32Mul)),
			).To(BeTrue(), "missing i32.mul for weighted sum")
		})

		It("Should compile series iteration with f64 elements", func(bCtx SpecContext) {
			compileForLoop := func(source string) []byte {
				GinkgoHelper()
				block := MustSucceed(parser.ParseBlock("{" + source + "}"))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				analyzer.AnalyzeBlock(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
				ctx := context.NewRoot(
					bCtx, aCtx.Scope, aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())
				return FinalizeContext(ctx)
			}
			bytecode := compileForLoop(`
				data series f64 := [1.0, 2.0, 3.0]
				sum f64 := 0.0
				for x := data {
					sum = sum + x
				}
			`)
			Expect(
				slices.Contains(bytecode, byte(OpBlock)),
			).To(BeTrue(), "missing block opcode")
			Expect(
				slices.Contains(bytecode, byte(OpLoop)),
			).To(BeTrue(), "missing loop opcode")
			Expect(
				slices.Contains(bytecode, byte(OpI32GeS)),
			).To(BeTrue(), "missing i32.ge_s for exit condition")
			// f64 addition in the loop body
			Expect(
				slices.Contains(bytecode, byte(OpF64Add)),
			).To(BeTrue(), "missing f64.add for sum")
		})

		It("Should compile nested range loops", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				count i32 := 0
				for i := range(i32(3)) {
					for j := range(i32(4)) {
						count = count + 1
					}
				}
			}`))
			aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
			analyzer.AnalyzeBlock(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			ctx := context.NewRoot(bCtx, aCtx.Scope, aCtx.TypeMap, nil)
			diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
			Expect(diverged).To(BeFalse())
			Expect(ctx.Writer.Bytes()).ToNot(BeEmpty())
		})
	})

	Describe("channelRead Variables", func() {
		It(
			"Should skip compiling a channelRead variable declaration",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock("{ r := 5 }"))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				blockScope := MustSucceed(aCtx.Scope.Add(aCtx, symbol.Symbol{
					Kind: symbol.KindBlock,
					AST:  block,
				}))
				MustSucceed(blockScope.Add(aCtx, symbol.Symbol{
					Name: "r",
					Kind: symbol.KindVariable,
					Type: types.ReadChan(types.I64()),
				}))
				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())
				Expect(FinalizeContext(ctx)).To(BeEmpty())
			},
		)

		It(
			"Should skip compiling a channelRead variable reassignment to a literal",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock("{ r = 5 }"))
				aCtx := acontext.NewRoot(bCtx, block, NewRoot(nil))
				blockScope := MustSucceed(aCtx.Scope.Add(aCtx, symbol.Symbol{
					Kind: symbol.KindBlock,
					AST:  block,
				}))
				MustSucceed(blockScope.Add(aCtx, symbol.Symbol{
					Name: "r",
					Kind: symbol.KindVariable,
					Type: types.ReadChan(types.I64()),
				}))
				ctx := context.NewRoot(
					bCtx,
					aCtx.Scope,
					aCtx.TypeMap,
					resolve.NewResolver(),
				)
				diverged := MustSucceed(statement.CompileBlock(ctx.Child(block)))
				Expect(diverged).To(BeFalse())
				Expect(FinalizeContext(ctx)).To(BeEmpty())
			},
		)
	})
})
