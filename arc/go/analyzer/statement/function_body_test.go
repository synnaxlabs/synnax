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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("AnalyzeFunctionBody", func() {
	createContextWithResolver := func(
		bCtx SpecContext,
		block parser.IBlockContext,
		resolver []symbol.Symbol,
	) context.Context[parser.IBlockContext] {
		return context.NewRoot(bCtx, block, NewRoot(nil, resolver...))
	}

	createContext := func(bCtx SpecContext, block parser.IBlockContext) context.Context[parser.IBlockContext] {
		return context.NewRoot(bCtx, block, NewRoot(nil))
	}

	analyzeBodySuccess := func(ctx context.Context[parser.IBlockContext]) types.Type {
		result := statement.AnalyzeFunctionBody(ctx)
		ExpectWithOffset(1, ctx.Diagnostics).To(HaveNoDiagnostics())
		return result
	}

	Context("when inferring return type from single return statement", func() {
		DescribeTable("explicit variable types",
			func(bCtx SpecContext, code string, expected types.Type) {
				block := MustSucceed(parser.ParseBlock(code))
				ctx := createContext(bCtx, block)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(expected))
			},
			Entry("i32 variable", `{
				x i32 := 42
				return x
			}`, types.I32()),
			Entry("f32 variable", `{
				x f32 := 1.5
				return x
			}`, types.F32()),
		)

		DescribeTable("literal returns",
			func(bCtx SpecContext, code string, expectedKind types.Kind) {
				block := MustSucceed(parser.ParseBlock(code))
				ctx := createContext(bCtx, block)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType.Kind).To(Equal(expectedKind))
			},
			Entry("integer literal", `{ return 42 }`, types.KindI64),
			Entry("float literal", `{ return 3.14 }`, types.KindF64),
		)

		It("should infer string from single string return", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{ return "hello" }`))
			ctx := createContext(bCtx, block)
			inferredType := analyzeBodySuccess(ctx)
			Expect(inferredType).To(Equal(types.String()))
		})

		DescribeTable(
			"channel type inference with integer constants",
			func(bCtx SpecContext, code, chanName string, chanType, expected types.Type) {
				globalResolver := []symbol.Symbol{
					{
						Name: "condition",
						Kind: symbol.KindVariable,
						Type: types.U8(),
					},
					{
						Name: "u8_channel",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
					},
					{
						Name: chanName,
						Kind: symbol.KindChannel,
						Type: chanType,
					},
				}
				block := MustSucceed(parser.ParseBlock(code))
				ctx := createContextWithResolver(bCtx, block, globalResolver)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(expected))
			},
			Entry("f32 channel with integer constant", `{
				if (u8_channel == 1) { return 0 }
				return f32_chan
			}`, "f32_chan", types.Chan(types.F32()), types.F32()),
			Entry("f64 channel with integer constant", `{
				if (condition == 1) { return 0 }
				return f64_chan
			}`, "f64_chan", types.Chan(types.F64()), types.F64()),
			Entry("i32 channel with integer constant", `{
				if (condition == 1) { return 0 }
				return i32_chan
			}`, "i32_chan", types.Chan(types.I32()), types.I32()),
		)

		It(
			"should infer f32 from integer constant and f32 series",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{
				if (condition == 1) { return 0 }
				return f32_series
			}`))
				globalResolver := []symbol.Symbol{
					{
						Name: "condition",
						Kind: symbol.KindVariable,
						Type: types.U8(),
					},
					{
						Name: "f32_series",
						Kind: symbol.KindVariable,
						Type: types.Series(types.F32()),
					},
				}
				ctx := createContextWithResolver(bCtx, block, globalResolver)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(types.F32()))
			},
		)

		It(
			"should infer f32 from integer constant and plain f32 variable",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{
				x f32 := 3.5
				if (x > 0) { return 0 }
				return x
			}`))
				ctx := createContext(bCtx, block)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(types.F32()))
			},
		)

		It(
			"should infer f32 from multiple integer constants and one f32 channel",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{
				if (a == 1) { return 0 }
				else if (a == 2) { return 1 }
				else if (a == 3) { return 2 }
				return f32_chan
			}`))
				globalResolver := []symbol.Symbol{
					{Name: "a", Kind: symbol.KindVariable, Type: types.U8()},
					{
						Name: "f32_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
					},
				}
				ctx := createContextWithResolver(bCtx, block, globalResolver)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(types.F32()))
			},
		)

		It(
			"should infer the correct type for channel and literal operations in power expressions",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{ return f32_chan ^ 2 }`))
				globalResolver := []symbol.Symbol{
					{
						Name: "f32_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
					},
				}
				ctx := createContextWithResolver(bCtx, block, globalResolver)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(types.F32()))
			},
		)

		It(
			"should infer f32 from float constant and f32 channel",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{
				if (condition == 1) { return 3.14 }
				return f32_chan
			}`))
				globalResolver := []symbol.Symbol{
					{
						Name: "condition",
						Kind: symbol.KindVariable,
						Type: types.U8(),
					},
					{
						Name: "f32_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
					},
				}
				ctx := createContextWithResolver(bCtx, block, globalResolver)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(types.F32()))
			},
		)

		It(
			"should infer f32 from channel and plain variable of same type",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{
				x f32 := 2.5
				if (x > 0) { return f32_chan }
				return x
			}`))
				globalResolver := []symbol.Symbol{
					{
						Name: "f32_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
					},
				}
				ctx := createContextWithResolver(bCtx, block, globalResolver)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(types.F32()))
			},
		)
	})

	Context("when unifying multiple return types", func() {
		DescribeTable("compatible numeric types",
			func(bCtx SpecContext, code string, expected types.Type) {
				block := MustSucceed(parser.ParseBlock(code))
				ctx := createContext(bCtx, block)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(expected))
			},
			Entry("matching i32 types", `{
				x i32 := 1
				y i32 := 2
				if x > 0 { return x }
				return y
			}`, types.I32()),
			Entry("i8 and i32 unify to i32", `{
				x i8 := 1
				y i32 := 100
				if x > 0 { return x }
				return y
			}`, types.I32()),
			Entry("u8 and u16 unify to u16", `{
				x u8 := 1
				y u16 := 100
				if x > 0 { return x }
				return y
			}`, types.U16()),
			Entry("i8 and u8 unify to i16 (signed and unsigned)", `{
				x i8 := 1
				y u8 := 2
				if x > 0 { return x }
				return y
			}`, types.I16()),
			Entry("f32 and f64 unify to f64", `{
				x f32 := 1.0
				y f64 := 2.0
				if x > 0 { return x }
				return y
			}`, types.F64()),
		)

		DescribeTable("incompatible types produce errors",
			func(bCtx SpecContext, code, expectedErrSubstring string) {
				block := MustSucceed(parser.ParseBlock(code))
				ctx := createContext(bCtx, block)
				statement.AnalyzeFunctionBody(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring(expectedErrSubstring))
			},
			Entry("i32 and string", `{
				x i32 := 1
				if x > 0 { return x }
				return "hello"
			}`, "incompatible return types"),
			Entry("i32 and f32 (mixed integer/float)", `{
				x i32 := 1
				y f32 := 1.0
				if x > 0 { return x }
				return y
			}`, "mixed integer and floating-point"),
		)
	})

	Context("when handling nested control flow", func() {
		DescribeTable("nested if statements",
			func(bCtx SpecContext, code string, expected types.Type) {
				block := MustSucceed(parser.ParseBlock(code))
				ctx := createContext(bCtx, block)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(expected))
			},
			Entry("nested if-else", `{
				a i32 := 1
				b i32 := 2
				if a > 0 {
					if b > 0 { return a }
					else { return b }
				} else { return 3 }
			}`, types.I32()),
			Entry("deeply nested if", `{
				a u8 := 1
				b u16 := 2
				c u32 := 3
				if a > 0 {
					if b > 0 {
						if c > 0 { return a }
						else { return b }
					} else { return c }
				}
				return 4
			}`, types.U32()),
		)

		DescribeTable("should infer the type of a return in a nested scope",
			func(bCtx SpecContext, code string, expected types.Type) {
				block := MustSucceed(parser.ParseBlock(code))
				inferredType := analyzeBodySuccess(createContext(bCtx, block))
				Expect(inferredType).To(Equal(expected))
			},
			Entry("variable declared in an if block", `{
				x f32 := 1.5
				if x > 1.0 {
					y := x
					return y
				}
				return 0
			}`, types.F32()),
			Entry("return in a range loop", `{
				x f32 := 1.5
				for i := range(3) {
					if x > 1.0 { return x }
				}
				return 0
			}`, types.F32()),
			Entry("loop variable of a series", `{
				s := [1.5, 2.5]
				for v := s { return v }
				return 0
			}`, types.F64()),
			Entry("return in a condition loop", `{
				x u8 := 1
				for x > 0 { return x }
				return 0
			}`, types.U8()),
			Entry("return in a loop with no condition", `{
				x i32 := 1
				for { return x }
			}`, types.I32()),
		)

		It("should handle if-else-if chains", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				x i32 := 1
				if x > 10 { return 1 }
				else if x > 5 { return 2 }
				else { return 3 }
			}`))
			ctx := createContext(bCtx, block)
			inferredType := analyzeBodySuccess(ctx)
			Expect(inferredType.Kind).To(Equal(types.KindI64))
		})
	})

	Context("when no return statements exist", func() {
		DescribeTable("returns invalid type",
			func(bCtx SpecContext, code string) {
				block := MustSucceed(parser.ParseBlock(code))
				ctx := createContext(bCtx, block)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType.IsValid()).To(BeFalse())
			},
			Entry("empty block", `{}`),
			Entry("block with only declarations", `{
				x i32 := 1
				y i32 := 2
			}`),
			Entry("block with only expressions", `{
				1 + 2
				3 * 4
			}`),
		)
	})

	Context("when some paths return but not all", func() {
		DescribeTable("partial returns",
			func(bCtx SpecContext, code string, expected types.Type) {
				block := MustSucceed(parser.ParseBlock(code))
				ctx := createContext(bCtx, block)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(expected))
			},
			Entry("only if branch returns", `{
				x i32 := 1
				if x > 0 { return x }
				y i32 := 2
			}`, types.I32()),
			Entry("multiple non-exhaustive branches", `{
				x i8 := 1
				y i16 := 2
				if x > 0 { return x }
				if y > 0 { return y }
			}`, types.I16()),
			Entry("mixed complete and partial paths", `{
				x i32 := 1
				if x > 10 { return 100 }
				else if x > 5 { y i32 := x * 2 }
				return x
			}`, types.I32()),
		)
	})

	Context("edge cases", func() {
		It(
			"should handle return with no expression (void return)",
			func(bCtx SpecContext) {
				block := MustSucceed(parser.ParseBlock(`{
				x i32 := 1
				if x > 0 { return }
			}`))
				ctx := createContext(bCtx, block)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType.IsValid()).To(BeFalse())
			},
		)

		It("should handle all same type returns", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{ return 1 }`))
			ctx := createContext(bCtx, block)
			inferredType := analyzeBodySuccess(ctx)
			Expect(
				inferredType.Kind,
			).To(Or(Equal(types.KindVariable), Equal(types.KindI64)))
		})

		DescribeTable("integer size unification",
			func(bCtx SpecContext, code string, expected types.Type) {
				block := MustSucceed(parser.ParseBlock(code))
				ctx := createContext(bCtx, block)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(expected))
			},
			Entry("complex signed integer sizes", `{
				a i8 := 1
				b i16 := 2
				c i32 := 3
				d i64 := 4
				if a > 0 { return a }
				else if b > 0 { return b }
				else if c > 0 { return c }
				else { return d }
			}`, types.I64()),
			Entry("large unsigned values", `{
				a u32 := 1
				b u64 := 2
				if a > 0 { return a }
				return b
			}`, types.U64()),
		)
	})

	Context("error handling", func() {
		It("should fail gracefully on undefined variable", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{ return undefined_var }`))
			ctx := createContext(bCtx, block)
			statement.AnalyzeFunctionBody(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).ToNot(BeEmpty())
			Expect(
				(*ctx.Diagnostics)[0].Message,
			).To(ContainSubstring("undefined symbol"))
		})

		DescribeTable("should report one error for the negation of an unsigned value",
			func(bCtx SpecContext, code string) {
				block := MustSucceed(parser.ParseBlock(code))
				ctx := createContextWithResolver(bCtx, block, []symbol.Symbol{{
					Name: "count",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.U8()),
					ID:   1,
				}})
				statement.AnalyzeFunctionBody(ctx)
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect((*ctx.Diagnostics)[0].Code).To(Equal(codes.InvalidOperand.Code))
			},
			Entry("a channel", `{ return -count }`),
			Entry("a variable", `{
				x u8 := 5
				return -x
			}`),
		)

		It("should report type incompatibility clearly", func(bCtx SpecContext) {
			block := MustSucceed(parser.ParseBlock(`{
				x i32 := 1
				y str := "hello"
				if x > 0 { return x }
				return y
			}`))
			ctx := createContext(bCtx, block)
			statement.AnalyzeFunctionBody(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect(
				(*ctx.Diagnostics)[0].Message,
			).To(ContainSubstring("incompatible return types"))
		})
	})

	Context("type preservation", func() {
		DescribeTable("preserves exact types when possible",
			func(bCtx SpecContext, code string, expected types.Type) {
				block := MustSucceed(parser.ParseBlock(code))
				ctx := createContext(bCtx, block)
				inferredType := analyzeBodySuccess(ctx)
				Expect(inferredType).To(Equal(expected))
			},
			Entry("matching i8 types", `{
				x i8 := 1
				y i8 := 2
				if x > 0 { return x }
				return y
			}`, types.I8()),
			Entry("smallest reasonable unsigned type", `{
				x u8 := 1
				y u8 := 2
				z u16 := 300
				if x > 0 { return x }
				else if y > 0 { return y }
				return z
			}`, types.U16()),
		)
	})
})
