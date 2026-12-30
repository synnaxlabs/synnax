// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package flow_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/flow"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("AnalyzeSingleExpression", func() {
	var root *symbol.Symbol
	BeforeEach(func() {
		testChannels := []symbol.Symbol{
			{
				Name: "temp_sensor",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   10,
			},
			{
				Name: "pressure",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   11,
			},
			{
				Name: "ox_pt_1",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   12,
			},
			{
				Name: "ox_pt_2",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   13,
			},
		}
		root = NewRoot(nil, testChannels...)
	})

	Describe("Pure Literals", func() {
		It("should create KindConstant for integer literal", func(bCtx SpecContext) {
			expr := MustSucceed(parser.ParseExpression(`42`))
			ctx := context.NewRoot(bCtx, expr, root)
			flow.AnalyzeSingleExpression(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			constSym := MustSucceed(ctx.Scope.Resolve(ctx, "constant_0"))
			Expect(constSym.Kind).To(Equal(symbol.KindConstant))
			Expect(constSym.Type.Kind).To(Equal(types.KindFunction))
			valueCfg := MustBeOK(constSym.Type.Inputs.Get("value"))
			Expect(
				valueCfg.Type.IsNumeric() || valueCfg.Type.Kind == types.KindVariable,
			).To(BeTrue())
			output := MustBeOK(constSym.Type.Outputs.Get(ir.DefaultOutputParam))
			Expect(
				output.Type.IsNumeric() || output.Type.Kind == types.KindVariable,
			).To(BeTrue())
		})

		It("should create KindConstant for float literal", func(bCtx SpecContext) {
			expr := MustSucceed(parser.ParseExpression(`3.14`))
			ctx := context.NewRoot(bCtx, expr, root)
			flow.AnalyzeSingleExpression(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			constSym := MustSucceed(ctx.Scope.Resolve(ctx, "constant_0"))
			Expect(constSym.Kind).To(Equal(symbol.KindConstant))
			Expect(constSym.Type.Kind).To(Equal(types.KindFunction))
			valueCfg := MustBeOK(constSym.Type.Inputs.Get("value"))
			Expect(
				valueCfg.Type.IsFloat() || valueCfg.Type.Kind == types.KindVariable,
			).To(BeTrue())
		})

		It("should create KindConstant for string literal", func(bCtx SpecContext) {
			expr := MustSucceed(parser.ParseExpression(`"hello"`))
			ctx := context.NewRoot(bCtx, expr, root)
			flow.AnalyzeSingleExpression(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			constSym := MustSucceed(ctx.Scope.Resolve(ctx, "constant_0"))
			Expect(constSym.Kind).To(Equal(symbol.KindConstant))
			Expect(constSym.Type.Kind).To(Equal(types.KindFunction))
			valueCfg := MustBeOK(constSym.Type.Inputs.Get("value"))
			Expect(valueCfg.Type).To(Equal(types.String()))
		})

		It(
			"should auto-increment constant names for multiple literals",
			func(bCtx SpecContext) {
				expr0 := MustSucceed(parser.ParseExpression(`42`))
				ctx := context.NewRoot(bCtx, expr0, root)
				flow.AnalyzeSingleExpression(ctx)

				expr1 := MustSucceed(parser.ParseExpression(`100`))
				ctx1 := context.Context[parser.IExpressionContext]{
					Context:     bCtx,
					Scope:       ctx.Scope,
					Diagnostics: ctx.Diagnostics,
					Constraints: ctx.Constraints,
					TypeMap:     ctx.TypeMap,
					FmtStrings:  ctx.FmtStrings,
					AST:         expr1,
				}
				flow.AnalyzeSingleExpression(ctx1)

				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				const0 := MustSucceed(ctx.Scope.Resolve(ctx, "constant_0"))
				const1 := MustSucceed(ctx.Scope.Resolve(ctx, "constant_1"))
				Expect(const0.Kind).To(Equal(symbol.KindConstant))
				Expect(const1.Kind).To(Equal(symbol.KindConstant))
			},
		)
	})

	Describe("Complex Expressions", func() {
		It(
			"should create KindFunction for binary expression with channel",
			func(bCtx SpecContext) {
				expr := MustSucceed(parser.ParseExpression(`ox_pt_1 > 100`))
				ctx := context.NewRoot(bCtx, expr, root)
				flow.AnalyzeSingleExpression(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				fnSym := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
				Expect(fnSym.Kind).To(Equal(symbol.KindFunction))
				Expect(fnSym.Type.Kind).To(Equal(types.KindFunction))
				output := MustBeOK(fnSym.Type.Outputs.Get(ir.DefaultOutputParam))
				Expect(output.Type).To(Equal(types.Bool()))
			},
		)

		It("should accumulate read channels from expression", func(bCtx SpecContext) {
			expr := MustSucceed(parser.ParseExpression(`ox_pt_1 > 100`))
			ctx := context.NewRoot(bCtx, expr, root)
			flow.AnalyzeSingleExpression(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			fnSym := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
			Expect(fnSym.Channels.Read).To(HaveLen(1))
			Expect(fnSym.Channels.Read[12]).To(Equal("ox_pt_1"))
		})

		It(
			"should accumulate multiple channels from arithmetic expression",
			func(bCtx SpecContext) {
				expr := MustSucceed(parser.ParseExpression(`ox_pt_1 + ox_pt_2`))
				ctx := context.NewRoot(bCtx, expr, root)
				flow.AnalyzeSingleExpression(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				fnSym := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
				Expect(fnSym.Channels.Read).To(HaveLen(2))
				Expect(fnSym.Channels.Read[12]).To(Equal("ox_pt_1"))
				Expect(fnSym.Channels.Read[13]).To(Equal("ox_pt_2"))
			},
		)

		It(
			"should create KindFunction for logical AND expression",
			func(bCtx SpecContext) {
				expr := MustSucceed(
					parser.ParseExpression(`ox_pt_1 > 100 and pressure > 50`),
				)
				ctx := context.NewRoot(bCtx, expr, root)
				flow.AnalyzeSingleExpression(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				fnSym := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
				Expect(fnSym.Kind).To(Equal(symbol.KindFunction))
				output := MustBeOK(fnSym.Type.Outputs.Get(ir.DefaultOutputParam))
				Expect(output.Type).To(Equal(types.Bool()))
			},
		)

		It("should auto-increment expression names", func(bCtx SpecContext) {
			expr0 := MustSucceed(parser.ParseExpression(`ox_pt_1 > 100`))
			ctx := context.NewRoot(bCtx, expr0, root)
			flow.AnalyzeSingleExpression(ctx)

			expr1 := MustSucceed(parser.ParseExpression(`pressure < 50`))
			ctx1 := context.Context[parser.IExpressionContext]{
				Context:     bCtx,
				Scope:       ctx.Scope,
				Diagnostics: ctx.Diagnostics,
				Constraints: ctx.Constraints,
				TypeMap:     ctx.TypeMap,
				FmtStrings:  ctx.FmtStrings,
				AST:         expr1,
			}
			flow.AnalyzeSingleExpression(ctx1)

			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			fn0 := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
			fn1 := MustSucceed(ctx.Scope.Resolve(ctx, "expression_1"))
			Expect(fn0.Kind).To(Equal(symbol.KindFunction))
			Expect(fn1.Kind).To(Equal(symbol.KindFunction))
		})

		It("should handle parenthesized expressions", func(bCtx SpecContext) {
			expr := MustSucceed(parser.ParseExpression(`(ox_pt_1 + ox_pt_2) * 2`))
			ctx := context.NewRoot(bCtx, expr, root)
			flow.AnalyzeSingleExpression(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			fnSym := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
			Expect(fnSym.Kind).To(Equal(symbol.KindFunction))
		})

		It("should handle type cast expressions", func(bCtx SpecContext) {
			expr := MustSucceed(parser.ParseExpression(`f64(temp_sensor)`))
			ctx := context.NewRoot(bCtx, expr, root)
			flow.AnalyzeSingleExpression(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			fnSym := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
			Expect(fnSym.Kind).To(Equal(symbol.KindFunction))
			output := MustBeOK(fnSym.Type.Outputs.Get(ir.DefaultOutputParam))
			Expect(output.Type).To(Equal(types.F64()))
		})
	})

	Describe("Raw String Format Literals", func() {
		It(
			"should create KindConstant for raw string without placeholders",
			func(bCtx SpecContext) {
				expr := MustSucceed(parser.ParseExpression(`f"static"`))
				ctx := context.NewRoot(bCtx, expr, root)
				flow.AnalyzeSingleExpression(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				constSym := MustSucceed(ctx.Scope.Resolve(ctx, "constant_0"))
				Expect(constSym.Kind).To(Equal(symbol.KindConstant))
			},
		)

		It(
			"should create an expression function for a format string with a placeholder",
			func(bCtx SpecContext) {
				expr := MustSucceed(parser.ParseExpression(`f"v={ox_pt_1}"`))
				ctx := context.NewRoot(bCtx, expr, root)
				flow.AnalyzeSingleExpression(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				fnSym := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
				Expect(fnSym.Kind).To(Equal(symbol.KindFunction))
				Expect(fnSym.Type.Kind).To(Equal(types.KindFunction))
				output := MustBeOK(fnSym.Type.Outputs.Get(ir.DefaultOutputParam))
				Expect(output.Type).To(Equal(types.String()))
			},
		)

		It(
			"should track placeholder channel reads on the synthetic function",
			func(bCtx SpecContext) {
				expr := MustSucceed(parser.ParseExpression(`f"v={ox_pt_1}"`))
				ctx := context.NewRoot(bCtx, expr, root)
				flow.AnalyzeSingleExpression(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				fnSym := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
				Expect(fnSym.Channels.Read).To(HaveLen(1))
				Expect(fnSym.Channels.Read[12]).To(Equal("ox_pt_1"))
			},
		)

		It("should track multiple placeholder channel reads", func(bCtx SpecContext) {
			expr := MustSucceed(parser.ParseExpression(`f"a={ox_pt_1} b={ox_pt_2}"`))
			ctx := context.NewRoot(bCtx, expr, root)
			flow.AnalyzeSingleExpression(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			fnSym := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
			Expect(fnSym.Channels.Read).To(HaveLen(2))
			Expect(fnSym.Channels.Read[12]).To(Equal("ox_pt_1"))
			Expect(fnSym.Channels.Read[13]).To(Equal("ox_pt_2"))
		})

		It(
			"should accept a numeric literal placeholder with format spec",
			func(bCtx SpecContext) {
				expr := MustSucceed(parser.ParseExpression(`f"x={42%05d}"`))
				ctx := context.NewRoot(bCtx, expr, root)
				flow.AnalyzeSingleExpression(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				fnSym := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
				Expect(fnSym.Kind).To(Equal(symbol.KindFunction))
			},
		)

		It(
			"should number the expression functions of two format strings",
			func(bCtx SpecContext) {
				expr0 := MustSucceed(parser.ParseExpression(`f"{ox_pt_1}"`))
				ctx := context.NewRoot(bCtx, expr0, root)
				flow.AnalyzeSingleExpression(ctx)

				expr1 := MustSucceed(parser.ParseExpression(`f"{ox_pt_2}"`))
				ctx1 := context.Context[parser.IExpressionContext]{
					Context:     bCtx,
					Scope:       ctx.Scope,
					Diagnostics: ctx.Diagnostics,
					Constraints: ctx.Constraints,
					TypeMap:     ctx.TypeMap,
					FmtStrings:  ctx.FmtStrings,
					AST:         expr1,
				}
				flow.AnalyzeSingleExpression(ctx1)

				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
				MustSucceed(ctx.Scope.Resolve(ctx, "expression_1"))
			},
		)

		It(
			"should report unmatched opening brace in raw string body",
			func(bCtx SpecContext) {
				expr := MustSucceed(parser.ParseExpression(`f"{x"`))
				ctx := context.NewRoot(bCtx, expr, root)
				flow.AnalyzeSingleExpression(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("unmatched"))
			},
		)

		It("should report empty placeholder", func(bCtx SpecContext) {
			expr := MustSucceed(parser.ParseExpression(`f"pre {} post"`))
			ctx := context.NewRoot(bCtx, expr, root)
			flow.AnalyzeSingleExpression(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.InvalidStringLiteral.Code))
			Expect(d.Message).To(ContainSubstring("must contain an expression"))
		})

		It("should report undefined identifier in placeholder", func(bCtx SpecContext) {
			expr := MustSucceed(parser.ParseExpression(`f"x={unknown_ch}"`))
			ctx := context.NewRoot(bCtx, expr, root)
			flow.AnalyzeSingleExpression(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(
				(*ctx.Diagnostics)[0].Message,
			).To(ContainSubstring("undefined symbol"))
		})

		It(
			"should report invalid format spec for placeholder type",
			func(bCtx SpecContext) {
				expr := MustSucceed(parser.ParseExpression(`f"x={ox_pt_1:s}"`))
				ctx := context.NewRoot(bCtx, expr, root)
				flow.AnalyzeSingleExpression(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("invalid format spec"))
			},
		)
	})

	Describe("Error Cases", func() {
		It("should report undefined symbol in expression", func(bCtx SpecContext) {
			expr := MustSucceed(parser.ParseExpression(`unknown_channel > 100`))
			ctx := context.NewRoot(bCtx, expr, root)
			flow.AnalyzeSingleExpression(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect(
				(*ctx.Diagnostics)[0].Message,
			).To(Equal("undefined symbol: unknown_channel"))
		})

		It("should report multiple undefined symbols", func(bCtx SpecContext) {
			expr := MustSucceed(parser.ParseExpression(`foo + bar`))
			ctx := context.NewRoot(bCtx, expr, root)
			flow.AnalyzeSingleExpression(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).To(HaveLen(2))
			Expect((*ctx.Diagnostics)[0].Message).To(Equal("undefined symbol: foo"))
			Expect((*ctx.Diagnostics)[1].Message).To(Equal("undefined symbol: bar"))
		})
	})
})

var _ = Describe("Series expressions in flows", func() {
	DescribeTable(
		"Should keep the series type of an expression",
		func(bCtx SpecContext, source string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(
				nil,
				symbol.Symbol{
					Name: "x",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.Bool()),
					ID:   1,
				},
				symbol.Symbol{
					Name: "s",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.Series(types.F32())),
					ID:   2,
				},
				symbol.Symbol{
					Name: "out",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.Series(types.F32())),
					ID:   3,
				},
			))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			var outputs []types.Type
			for _, sym := range ctx.Scope.Root().Children() {
				if out, ok := sym.Type.Outputs.Get(ir.DefaultOutputParam); ok &&
					sym.Kind == symbol.KindFunction {
					outputs = append(
						outputs,
						ctx.Constraints.ApplySubstitutions(out.Type),
					)
				}
			}
			Expect(outputs).To(ContainElement(types.Series(types.F32())))
		},
		Entry("a flow source", "s + 1.0 -> out"),
		Entry("a mid-flow node", "s -> s + 1.0 -> out"),
		Entry(
			"a stage flow",
			"sequence main() {\n stage a {\n s + 1.0 -> out\n }\n}\nx => main()",
		),
		Entry("a declaration read by a flow", "y := s + 1.0\ny -> out"),
		Entry(
			"a function trigger",
			"func consume() {v series f32} {\n}\n(s) -> consume()",
		),
		Entry(
			"a function trigger after a sum",
			"func consume() {v series f32} {\n}\ns + 1.0 -> consume()",
		),
	)
})

var _ = Describe("Expression type variables", func() {
	DescribeTable("Should give the output and the body one type variable",
		func(bCtx SpecContext, source string, sink types.Type) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(
				nil,
				symbol.Symbol{
					Name: "x",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.Bool()),
					ID:   1,
				},
				symbol.Symbol{
					Name: "out",
					Kind: symbol.KindChannel,
					Type: types.Chan(sink),
					ID:   2,
				},
			))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			var literals []types.Type
			for node, t := range ctx.TypeMap {
				if lit, ok := node.(parser.ILiteralContext); ok &&
					lit.NumericLiteral() != nil {
					literals = append(literals, t)
				}
			}
			Expect(literals).ToNot(BeEmpty())
			Expect(literals).To(HaveEach(sink))
		},
		Entry("integers to i32", "x -> 1 + 2 -> out", types.I32()),
		Entry("floats to f32", "x -> 1.5 + 2.5 -> out", types.F32()),
		Entry(
			"integers to i32 in a stage",
			"sequence main() {\n stage a {\n 1 + 2 -> out\n }\n}\nx => main()",
			types.I32(),
		),
	)
})

var _ = Describe("LiftVarReads", func() {
	var (
		root *symbol.Symbol
		fn   *symbol.Symbol
	)
	src := 12
	rwChan := func(elem types.Type) types.Type {
		t := types.Chan(elem)
		t.ChanDirection = types.ChanDirectionRead | types.ChanDirectionWrite
		return t
	}
	addVar := func(bCtx SpecContext, sym symbol.Symbol) {
		GinkgoHelper()
		MustSucceed(root.Add(bCtx, sym))
	}
	lift := func(bCtx SpecContext, code string) context.Context[parser.IExpressionContext] {
		GinkgoHelper()
		expr := MustSucceed(parser.ParseExpression(code))
		ctx := context.NewRoot(bCtx, expr, root)
		flow.LiftVarReads(ctx, fn, expr)
		return ctx
	}
	BeforeEach(func(bCtx SpecContext) {
		root = NewRoot(nil, symbol.Symbol{
			Name: "temp_sensor",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F32()),
			ID:   10,
		})
		fn = MustSucceed(root.Add(bCtx, symbol.Symbol{
			Name: "synth",
			Kind: symbol.KindFunction,
			Type: types.Function(types.FunctionProperties{}),
		}))
	})

	It("Should lift a reassigned variable as an input param", func(bCtx SpecContext) {
		addVar(bCtx, symbol.Symbol{
			Name: "x", Kind: symbol.KindVariable,
			Type: types.I32(), Reassigned: true,
		})
		ctx := lift(bCtx, "x + 1")
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		Expect(MustBeOK(fn.Type.Inputs.Get("x")).Type).To(Equal(types.I32()))
		child := fn.FindChild("x")
		Expect(child).ToNot(BeNil())
		Expect(child.Kind).To(Equal(symbol.KindInput))
		Expect(child.Internal).To(BeTrue())
	})

	Describe("a parameter of a sequence", func() {
		addParam := func(bCtx SpecContext, t types.Type) {
			GinkgoHelper()
			seq := MustSucceed(root.Add(bCtx, symbol.Symbol{
				Name: "main", Kind: symbol.KindSequence, Type: types.Sequence(),
			}))
			MustSucceed(seq.Add(bCtx, symbol.Symbol{
				Name: "x", Kind: symbol.KindInput, Type: t,
			}))
			fn.SetLexicalResolver(seq)
		}

		It("Should lift a value parameter as an input param", func(bCtx SpecContext) {
			addParam(bCtx, types.F64())
			ctx := lift(bCtx, "x + 1.0")
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(MustBeOK(fn.Type.Inputs.Get("x")).Type).To(Equal(types.F64()))
			Expect(fn.FindChild("x").Internal).To(BeTrue())
		})

		It("Should lift a channel parameter as a channel", func(bCtx SpecContext) {
			addParam(bCtx, types.Chan(types.F64()))
			ctx := lift(bCtx, "x + 1.0")
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(MustBeOK(fn.Type.Inputs.Get("x")).Type).
				To(Equal(types.Chan(types.F64())))
		})
	})

	It("Should not lift a never-reassigned literal variable", func(bCtx SpecContext) {
		addVar(bCtx, symbol.Symbol{
			Name: "x", Kind: symbol.KindVariable, Type: types.I32(),
			DefaultValue: int32(5),
		})
		lift(bCtx, "x + 1")
		Expect(fn.Type.Inputs).To(BeEmpty())
	})

	It("Should lift a computed variable as an input param", func(bCtx SpecContext) {
		addVar(bCtx, symbol.Symbol{
			Name: "x", Kind: symbol.KindVariable, Type: types.I32(),
		})
		ctx := lift(bCtx, "x + 1")
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		Expect(MustBeOK(fn.Type.Inputs.Get("x")).Type).To(Equal(types.I32()))
	})

	It(
		"Should lift a reactive variable with its unwrapped value type",
		func(bCtx SpecContext) {
			addVar(bCtx, symbol.Symbol{
				Name: "r", Kind: symbol.KindVariable,
				Type: types.ReadChan(types.F32()),
			})
			lift(bCtx, "r * 2.0")
			Expect(MustBeOK(fn.Type.Inputs.Get("r")).Type).To(Equal(types.F32()))
		},
	)

	It(
		"Should lift a reassigned alias with its unwrapped value type",
		func(bCtx SpecContext) {
			addVar(bCtx, symbol.Symbol{
				Name: "c", Kind: symbol.KindVariable,
				Type: rwChan(types.F32()), SourceID: &src, Reassigned: true,
			})
			lift(bCtx, "c + 1.0")
			Expect(MustBeOK(fn.Type.Inputs.Get("c")).Type).To(Equal(types.F32()))
		},
	)

	It("Should skip a name that is already an input param", func(bCtx SpecContext) {
		fn.Type.Inputs = types.Params{{Name: "x", Type: types.I32()}}
		addVar(bCtx, symbol.Symbol{
			Name: "x", Kind: symbol.KindVariable,
			Type: types.I32(), Reassigned: true,
		})
		lift(bCtx, "x + 1")
		Expect(fn.Type.Inputs).To(HaveLen(1))
		Expect(fn.FindChild("x")).To(BeNil())
	})

	It(
		"Should skip an unresolvable identifier without diagnostics",
		func(bCtx SpecContext) {
			ctx := lift(bCtx, "ghost + 1")
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(fn.Type.Inputs).To(BeEmpty())
		},
	)

	It("Should not lift a channel read", func(bCtx SpecContext) {
		lift(bCtx, "temp_sensor > 100.0")
		Expect(fn.Type.Inputs).To(BeEmpty())
	})

	It("Should lift multiple variables in source order", func(bCtx SpecContext) {
		addVar(bCtx, symbol.Symbol{
			Name: "y", Kind: symbol.KindVariable,
			Type: types.F64(), Reassigned: true,
		})
		addVar(bCtx, symbol.Symbol{
			Name: "x", Kind: symbol.KindVariable,
			Type: types.I32(), Reassigned: true,
		})
		lift(bCtx, "x * y")
		Expect(fn.Type.Inputs).To(HaveLen(2))
		Expect(fn.Type.Inputs[0].Name).To(Equal("x"))
		Expect(fn.Type.Inputs[1].Name).To(Equal("y"))
	})

	It("Should lift a reassigned stateful variable", func(bCtx SpecContext) {
		addVar(bCtx, symbol.Symbol{
			Name: "s", Kind: symbol.KindStatefulVariable,
			Type: types.I64(), Reassigned: true,
		})
		lift(bCtx, "s + 1")
		Expect(MustBeOK(fn.Type.Inputs.Get("s")).Type).To(Equal(types.I64()))
	})

	It(
		"Should not lift a read-only variable that is never reassigned, with a real channel",
		func(bCtx SpecContext) {
			addVar(bCtx, symbol.Symbol{
				Name: "r", Kind: symbol.KindVariable,
				Type: types.ReadChan(types.F32()), SourceID: &src,
			})
			lift(bCtx, "r * 2.0")
			Expect(fn.Type.Inputs).To(BeEmpty())
		},
	)
})

var _ = Describe("LiftVarReads in a format string", func() {
	var (
		root *symbol.Symbol
		fn   *symbol.Symbol
	)
	liftFmt := func(bCtx SpecContext, code string) context.Context[parser.IExpressionContext] {
		GinkgoHelper()
		expr := MustSucceed(parser.ParseExpression(code))
		ctx := context.NewRoot(bCtx, expr, root)
		// The flow analyzes the expression, and parses each placeholder, first.
		analysis := ctx
		analysis.Diagnostics = &diagnostics.Diagnostics{}
		expression.Analyze(analysis)
		flow.LiftVarReads(ctx, fn, expr)
		return ctx
	}
	BeforeEach(func(bCtx SpecContext) {
		root = NewRoot(nil)
		fn = MustSucceed(root.Add(bCtx, symbol.Symbol{
			Name: "fmt_fn",
			Kind: symbol.KindFunction,
			Type: types.Function(types.FunctionProperties{}),
		}))
		MustSucceed(root.Add(bCtx, symbol.Symbol{
			Name: "x", Kind: symbol.KindVariable,
			Type: types.I32(), Reassigned: true,
		}))
		MustSucceed(root.Add(bCtx, symbol.Symbol{
			Name: "y", Kind: symbol.KindVariable,
			Type: types.F64(), Reassigned: true,
		}))
	})

	It(
		"Should lift a reassigned variable read in a placeholder",
		func(bCtx SpecContext) {
			ctx := liftFmt(bCtx, `f"value: {x}"`)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(MustBeOK(fn.Type.Inputs.Get("x")).Type).To(Equal(types.I32()))
		},
	)

	It("Should lift from every placeholder", func(bCtx SpecContext) {
		liftFmt(bCtx, `f"{x} and {y}"`)
		Expect(fn.Type.Inputs).To(HaveLen(2))
	})

	It("Should lift variables inside a placeholder expression", func(bCtx SpecContext) {
		liftFmt(bCtx, `f"{x + 1}"`)
		Expect(MustBeOK(fn.Type.Inputs.Get("x")).Type).To(Equal(types.I32()))
	})

	It("Should lift a placeholder that carries a format spec", func(bCtx SpecContext) {
		liftFmt(bCtx, `f"{y:.2f}"`)
		Expect(MustBeOK(fn.Type.Inputs.Get("y")).Type).To(Equal(types.F64()))
	})

	It("Should lift from a raw-format string", func(bCtx SpecContext) {
		liftFmt(bCtx, `rf"path: {x}"`)
		Expect(MustBeOK(fn.Type.Inputs.Get("x")).Type).To(Equal(types.I32()))
	})

	It("Should be a no-op for a plain string literal", func(bCtx SpecContext) {
		liftFmt(bCtx, `"value: {x}"`)
		Expect(fn.Type.Inputs).To(BeEmpty())
	})

	It("Should be a no-op for a numeric literal", func(bCtx SpecContext) {
		liftFmt(bCtx, "42")
		Expect(fn.Type.Inputs).To(BeEmpty())
	})

	It("Should be a no-op for a malformed format body", func(bCtx SpecContext) {
		ctx := liftFmt(bCtx, `f"{x oops"`)
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		Expect(fn.Type.Inputs).To(BeEmpty())
	})

	It("Should skip an empty placeholder without panicking", func(bCtx SpecContext) {
		ctx := liftFmt(bCtx, `f"{}"`)
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		Expect(fn.Type.Inputs).To(BeEmpty())
	})

	It(
		"Should lift from a format string inside a larger expression",
		func(bCtx SpecContext) {
			liftFmt(bCtx, `f"{x}" + "!"`)
			Expect(MustBeOK(fn.Type.Inputs.Get("x")).Type).To(Equal(types.I32()))
		},
	)

	It(
		"Should skip an unparsable placeholder without diagnostics",
		func(bCtx SpecContext) {
			ctx := liftFmt(bCtx, `f"{x +} {y}"`)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			_, ok := fn.Type.Inputs.Get("x")
			Expect(ok).To(BeFalse())
			Expect(MustBeOK(fn.Type.Inputs.Get("y")).Type).To(Equal(types.F64()))
		},
	)
})

var _ = Describe("AnalyzeComputedArgs", func() {
	It("Should register a synth only for a computed argument", func(bCtx SpecContext) {
		root := NewRoot(nil, symbol.Symbol{
			Name: "one",
			Kind: symbol.KindFunction,
			Type: types.Function(types.FunctionProperties{
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I32()}},
			}),
		})
		MustSucceed(root.Add(bCtx, symbol.Symbol{
			Name: "x", Kind: symbol.KindVariable, Type: types.I32(),
		}))
		args := []symbol.Argument{
			{Expr: MustSucceed(parser.ParseExpression("1"))},
			{Expr: MustSucceed(parser.ParseExpression("x"))},
			{Expr: MustSucceed(parser.ParseExpression("x + 1"))},
			{Expr: MustSucceed(parser.ParseExpression("one()"))},
		}
		ctx := context.NewRoot(bCtx, args[2].Expr, root)
		flow.AnalyzeComputedArgs(ctx, args, types.Type{}, "")
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		var synths []*symbol.Symbol
		for _, c := range root.Children() {
			if c.Name != "one" &&
				(c.Kind == symbol.KindFunction || c.Kind == symbol.KindConstant) {
				synths = append(synths, c)
			}
		}
		Expect(synths).To(HaveLen(2))
		for _, s := range synths {
			Expect(s.Name).To(HavePrefix("expression_"))
		}
		Expect(MustSucceed(root.GetChildByParserRule(args[2].Expr))).To(
			BeIdenticalTo(synths[0]),
		)
		Expect(MustSucceed(root.GetChildByParserRule(args[3].Expr))).To(
			BeIdenticalTo(synths[1]),
		)
	})

	It("Should register no synth for a float constant", func(bCtx SpecContext) {
		root := symbol.NewRoot(nil, stl.NewSymbols())
		symbol.AutoImportModules(root)
		args := []symbol.Argument{
			{Expr: MustSucceed(parser.ParseExpression("math.inf"))},
			{Expr: MustSucceed(parser.ParseExpression("f32(-math.inf)"))},
			{Expr: MustSucceed(parser.ParseExpression("-math.nan"))},
		}
		ctx := context.NewRoot(bCtx, args[0].Expr, root)
		flow.AnalyzeComputedArgs(ctx, args, types.Type{}, "")
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		for _, arg := range args {
			Expect(root.GetChildByParserRule(arg.Expr)).Error().
				To(MatchError("could not find symbol matching parser rule"))
		}
	})
})

var _ = Describe("BindOutput", func() {
	var root *symbol.Symbol
	BeforeEach(func(bCtx SpecContext) {
		root = NewRoot(nil)
		MustSucceed(root.Add(bCtx, symbol.Symbol{
			Name: "x", Kind: symbol.KindVariable, Type: types.I32(),
		}))
	})

	It("Should bind the untyped output of a node to the type", func(bCtx SpecContext) {
		expr := MustSucceed(parser.ParseExpression("1.5 * 2.0"))
		ctx := context.NewRoot(bCtx, expr, root)
		flow.AnalyzeSingleExpression(ctx)
		flow.BindOutput(ctx, expr, types.F32())
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		Expect(ctx.Constraints.Unify()).To(Succeed())
		synth := MustSucceed(root.GetChildByParserRule(expr))
		out := MustBeOK(synth.Type.Outputs.Get(ir.DefaultOutputParam))
		Expect(ctx.Constraints.ApplySubstitutions(out.Type)).To(Equal(types.F32()))
	})

	It("Should report an output that does not fit the type", func(bCtx SpecContext) {
		expr := MustSucceed(parser.ParseExpression("1.5 * 2.0"))
		ctx := context.NewRoot(bCtx, expr, root)
		flow.AnalyzeSingleExpression(ctx)
		flow.BindOutput(ctx, expr, types.Bool())
		Expect(ctx.Diagnostics.Ok()).To(BeFalse())
		Expect(ctx.Diagnostics.String()).To(ContainSubstring("assignment"))
	})

	DescribeTable("Should do nothing",
		func(bCtx SpecContext, source string, registered bool) {
			expr := MustSucceed(parser.ParseExpression(source))
			ctx := context.NewRoot(bCtx, expr, root)
			if registered {
				flow.AnalyzeSingleExpression(ctx)
			}
			before := len(ctx.Constraints.Constraints)
			flow.BindOutput(ctx, expr, types.F32())
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(ctx.Constraints.Constraints).To(HaveLen(before))
		},
		Entry("with no registered node", "1.5 * 2.0", false),
		Entry("with a concrete output", "x + x", true),
	)
})

var _ = Describe("Struct fields in an expression", func() {
	const declarations = `
struct tank {
    pt    chan f32,
    out   chan i64,
    limit f32,
}

func level(t tank) f32 {
    return t.pt + t.limit
}

func over(t tank, by f32) f32 {
    return t.limit + by
}

func base() f32 {
    return 1
}
`
	inSequence := func(flow string) string {
		return "sequence fill(t tank) {\n    stage open {\n        " + flow +
			"\n    }\n}"
	}
	DescribeTable("Should give an expression the fields that it takes of a struct",
		func(bCtx SpecContext, body string, want []string) {
			prog := MustSucceed(parser.Parse(declarations + body))
			ctx := context.NewRoot(bCtx, prog, NewRoot(nil))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			fn := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
			inputs := make([]string, 0, len(want))
			for _, input := range fn.Type.Inputs {
				inputs = append(inputs, input.Name)
			}
			Expect(inputs).To(Equal(want))
		},
		Entry(
			"the fields that it names",
			inSequence("i64(t.pt + t.limit) -> t.out"),
			[]string{"t.pt", "t.limit"},
		),
		Entry(
			"each field of a function that takes the struct",
			inSequence("i64(level(t)) -> t.out"),
			[]string{"t.pt", "t.limit"},
		),
		Entry(
			"the one field of a function that takes the struct",
			inSequence("i64(over(t, 1)) -> t.out"),
			[]string{"t.limit"},
		),
		Entry(
			"the fields of two functions that take the struct",
			inSequence("i64(level(t) + over(t, 1)) -> t.out"),
			[]string{"t.pt", "t.limit"},
		),
		Entry(
			"the fields of a function that takes the struct in parentheses",
			inSequence("i64(level((t))) -> t.out"),
			[]string{"t.pt", "t.limit"},
		),
		Entry(
			"the fields of a function beside a call with no argument",
			inSequence("i64(level(t) + base()) -> t.out"),
			[]string{"t.pt", "t.limit"},
		),
		Entry(
			"the fields of a function in a stage with a struct parameter",
			"stage hold(t tank) {\n    i64(level(t)) -> t.out\n}",
			[]string{"t.pt", "t.limit"},
		),
	)
})
