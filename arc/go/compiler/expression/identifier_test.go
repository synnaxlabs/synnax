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
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	aexpression "github.com/synnaxlabs/arc/analyzer/expression"
	ccontext "github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/expression"
	"github.com/synnaxlabs/arc/compiler/resolve"
	. "github.com/synnaxlabs/arc/compiler/testutil"
	. "github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Identifier Compilation", func() {
	Context("Local Variables", func() {
		It("Should compile local variable references", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			Expect(ctx.Scope.Add(
				ctx,
				symbol.Symbol{Name: "x", Kind: symbol.KindVariable, Type: types.I32()},
			)).ToNot(BeNil())
			byteCode, exprType := compileWithCtx(ctx, "x")
			Expect(byteCode).To(MatchOpcodes(OpLocalGet, 0))
			Expect(exprType).To(Equal(types.I32()))
		})

		It(
			"Should compile expressions using multiple local variables",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				scopeA := MustSucceed(
					ctx.Scope.Add(
						ctx,
						symbol.Symbol{
							Name: "a",
							Kind: symbol.KindVariable,
							Type: types.I32(),
						},
					),
				)
				Expect(scopeA).ToNot(BeNil())
				scopeB := MustSucceed(
					ctx.Scope.Add(
						ctx,
						symbol.Symbol{
							Name: "b",
							Kind: symbol.KindVariable,
							Type: types.I32(),
						},
					),
				)
				Expect(scopeB).ToNot(BeNil())
				// Compile expression using both variables
				expr := MustSucceed(parser.ParseExpression("a + b"))
				exprType := MustSucceed(expression.Compile(ctx.Child(expr)))
				bytecode := ctx.Writer.Bytes()
				Expect(bytecode).To(MatchOpcodes(
					OpLocalGet, 0, // Resolve 'a'
					OpLocalGet, 1, // Resolve 'b'
					OpI32Add, // Add them
				))
				Expect(exprType).To(Equal(types.I32()))
			},
		)

		It(
			"Should compile complex expressions with local variables",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				// Add variables with different types
				scopeX := MustSucceed(
					ctx.Scope.Add(
						ctx,
						symbol.Symbol{
							Name: "x",
							Kind: symbol.KindVariable,
							Type: types.F64(),
						},
					),
				)
				Expect(scopeX).ToNot(BeNil())
				scopeY := MustSucceed(
					ctx.Scope.Add(
						ctx,
						symbol.Symbol{
							Name: "y",
							Kind: symbol.KindVariable,
							Type: types.F64(),
						},
					),
				)
				Expect(scopeY).ToNot(BeNil())
				scopeZ := MustSucceed(
					ctx.Scope.Add(
						ctx,
						symbol.Symbol{
							Name: "z",
							Kind: symbol.KindVariable,
							Type: types.F64(),
						},
					),
				)
				Expect(scopeZ).ToNot(BeNil())
				bytecode, exprType := compileWithCtx(ctx, "(x + y) * z")
				Expect(bytecode).To(MatchOpcodes(
					OpLocalGet, 0, // Resolve 'x'
					OpLocalGet, 1, // Resolve 'y'
					OpF64Add,      // x + y
					OpLocalGet, 2, // Resolve 'z'
					OpF64Mul, // (x + y) * z
				))
				Expect(exprType).To(Equal(types.F64()))
			},
		)

		It("Should compile comparisons using local variables", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			scopeLimit := MustSucceed(
				ctx.Scope.Add(
					ctx,
					symbol.Symbol{
						Name: "limit",
						Kind: symbol.KindVariable,
						Type: types.I32(),
					},
				),
			)
			Expect(scopeLimit).ToNot(BeNil())
			scopeValue := MustSucceed(
				ctx.Scope.Add(
					ctx,
					symbol.Symbol{
						Name: "value",
						Kind: symbol.KindVariable,
						Type: types.I32(),
					},
				),
			)
			Expect(scopeValue).ToNot(BeNil())
			bytecode, exprType := compileWithCtx(ctx, "value > limit")
			Expect(bytecode).To(MatchOpcodes(
				OpLocalGet, 1, // Resolve 'value'
				OpLocalGet, 0, // Resolve 'limit'
				OpI32GtS, // value > limit
			))
			Expect(exprType).To(Equal(types.Bool())) // Comparisons return boolean
		})

		It(
			"Should compile logical operations with local variables",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				scopeEnabled := MustSucceed(
					ctx.Scope.Add(
						ctx,
						symbol.Symbol{
							Name: "enabled",
							Kind: symbol.KindVariable,
							Type: types.U8(),
						},
					),
				)
				Expect(scopeEnabled).ToNot(BeNil())
				scopeReady := MustSucceed(
					ctx.Scope.Add(
						ctx,
						symbol.Symbol{
							Name: "ready",
							Kind: symbol.KindVariable,
							Type: types.U8(),
						},
					),
				)
				Expect(scopeReady).ToNot(BeNil())
				bytecode, exprType := compileWithCtx(ctx, "enabled and ready")
				Expect(bytecode).To(MatchOpcodes(
					// Load 'enabled'
					OpLocalGet, 0,
					// Normalize to boolean (0 or 1)
					OpI32Const, int32(0),
					OpI32Ne,
					// Check if zero for short-circuit
					OpI32Eqz,
					OpIf, byte(I32), // If enabled is false (0)
					OpI32Const, int32(0), // Result is 0
					OpElse,
					// enabled was true, evaluate 'ready'
					OpLocalGet, 1,
					// Normalize to boolean
					OpI32Const, int32(0),
					OpI32Ne,
					OpEnd,
				))
				Expect(exprType).To(Equal(types.Bool()))
			},
		)
	})

	Context("Channel Reads", func() {
		It("Should compile a channel read", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			scope := MustSucceed(
				ctx.Scope.Add(
					ctx,
					symbol.Symbol{
						Name: "x",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
					},
				),
			)
			Expect(scope).ToNot(BeNil())
			byteCode, exprType := compileWithCtx(ctx, "x")
			Expect(exprType).To(Equal(types.I32()))
			Expect(byteCode).To(MatchOpcodes(
				OpI32Const, int32(0),
				OpCall, uint32(0),
			))
		})

		It(
			"Should correctly compile a channel read inside of an addition expression",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				scope := MustSucceed(
					ctx.Scope.Add(
						ctx,
						symbol.Symbol{
							Name: "x",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
						},
					),
				)
				Expect(scope).ToNot(BeNil())
				byteCode, exprType := compileWithCtx(ctx, "x + 1")
				Expect(exprType).To(Equal(types.I32()))
				Expect(byteCode).To(MatchOpcodes(
					OpI32Const, int32(0),
					OpCall, uint32(0),
					OpI32Const, int32(1),
					OpI32Add,
				))
			},
		)

		It(
			"Should correctly compile a channel read inside of a comparison expression",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				MustSucceed(
					ctx.Scope.Add(
						ctx,
						symbol.Symbol{
							Name: "press_pt",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
						},
					),
				)
				byteCode, exprType := compileWithCtx(ctx, "press_pt > 1")
				Expect(exprType).To(Equal(types.Bool()))
				Expect(byteCode).To(MatchOpcodes(
					OpI32Const, int32(0),
					OpCall, uint32(0),
					OpI32Const, int32(1),
					OpI32GtS,
				))
			},
		)

		It(
			"Should compile a reactive variable as a channel read",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
					Name: "r",
					Kind: symbol.KindVariable,
					Type: types.ReadChan(types.I32()),
				}))
				byteCode, exprType := compileWithCtx(ctx, "r")
				Expect(exprType).To(Equal(types.I32()))
				Expect(byteCode).ToNot(BeEmpty())
			},
		)

		It(
			"Should fold a never-reassigned enclosing-scope variable to its initial value",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
					Name: "shared", Kind: symbol.KindVariable, Type: types.I32(),
					DefaultValue: int32(7),
				}))
				byteCode, exprType := compileWithCtx(ctx, "shared")
				Expect(exprType).To(Equal(types.I32()))
				Expect(byteCode).To(MatchOpcodes(OpI32Const, int32(7)))
			},
		)

		It(
			"Should reject a variable whose initializer did not fold",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
					Name: "shared", Kind: symbol.KindVariable, Type: types.I32(),
				}))
				expr := MustSucceed(parser.ParseExpression("shared"))
				Expect(expression.Compile(ctx.Child(expr))).Error().
					To(MatchError(ContainSubstring("not a compile-time constant")))
			},
		)

		It(
			"Should read a channel read/write alias from another unit by its source key",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				src := 77
				aliasType := types.Chan(types.I32())
				aliasType.ChanDirection = types.ChanDirectionRead | types.ChanDirectionWrite
				MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
					Name:     "cpu",
					Kind:     symbol.KindVariable,
					Type:     aliasType,
					SourceID: &src,
				}))
				byteCode, exprType := compileWithCtx(ctx, "cpu")
				Expect(exprType).To(Equal(types.I32()))
				Expect(byteCode).To(MatchOpcodes(OpI32Const, int32(77), OpCall, 0))
			},
		)

		It(
			"Should keep an inherited channel alias as a channel under a channel hint",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				src := 88
				aliasType := types.Chan(types.I32())
				aliasType.ChanDirection = types.ChanDirectionRead | types.ChanDirectionWrite
				MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
					Name:     "cpu",
					Kind:     symbol.KindVariable,
					Type:     aliasType,
					SourceID: &src,
				}))
				byteCode, exprType := compileWithCtx(
					ctx.WithHint(types.Chan(types.I32())),
					"cpu",
				)
				Expect(exprType.Kind).To(Equal(types.KindChan))
				Expect(byteCode).To(MatchOpcodes(OpI32Const, int32(88)))
			},
		)
	})

	Context("Constant Folding", func() {
		DescribeTable(
			"Should fold a never-reassigned enclosing-scope initial value by type",
			func(bCtx SpecContext, varType types.Type, value any, expected []any) {
				ctx := NewContext(bCtx)
				MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
					Name: "shared", Kind: symbol.KindVariable, Type: varType,
					DefaultValue: value,
				}))
				byteCode, exprType := compileWithCtx(ctx, "shared")
				Expect(exprType).To(Equal(varType))
				Expect(byteCode).To(MatchOpcodes(expected...))
			},
			Entry("i8", types.I8(), int8(5), []any{OpI32Const, int32(5)}),
			Entry("i16", types.I16(), int16(-3), []any{OpI32Const, int32(-3)}),
			Entry("i32 from a plain int", types.I32(), 7, []any{OpI32Const, int32(7)}),
			Entry("u8", types.U8(), uint8(9), []any{OpI32Const, int32(9)}),
			Entry("u16", types.U16(), uint16(10), []any{OpI32Const, int32(10)}),
			Entry("u32", types.U32(), uint32(11), []any{OpI32Const, int32(11)}),
			Entry(
				"u32 above the i32 maximum",
				types.U32(),
				uint32(4000000000),
				[]any{OpI32Const, int32(-294967296)},
			),
			Entry("i64", types.I64(), int64(42), []any{OpI64Const, int64(42)}),
			Entry("u64", types.U64(), uint64(43), []any{OpI64Const, int64(43)}),
			Entry(
				"u64 above the i64 maximum",
				types.U64(),
				uint64(math.MaxUint64),
				[]any{OpI64Const, int64(-1)},
			),
			Entry("f32", types.F32(), float32(1.5), []any{OpF32Const, float32(1.5)}),
			Entry("f64", types.F64(), 2.5, []any{OpF64Const, 2.5}),
			Entry(
				"f32 from an integer",
				types.F32(),
				int64(3),
				[]any{OpF32Const, float32(3)},
			),
			Entry(
				"stored f32 infinity",
				types.F32(),
				"Infinity",
				[]any{OpF32Const, float32(math.Inf(1))},
			),
			Entry(
				"stored f64 negative infinity",
				types.F64(),
				"-Infinity",
				[]any{OpF64Const, math.Inf(-1)},
			),
			Entry("bool true", types.Bool(), true, []any{OpI32Const, int32(1)}),
			Entry("bool false", types.Bool(), false, []any{OpI32Const, int32(0)}),
		)

		DescribeTable(
			"Should reject an initial value that cannot fold",
			func(bCtx SpecContext, varType types.Type, value any, msg string) {
				ctx := NewContext(bCtx)
				MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
					Name: "shared", Kind: symbol.KindVariable, Type: varType,
					DefaultValue: value,
				}))
				expr := MustSucceed(parser.ParseExpression("shared"))
				Expect(expression.Compile(ctx.Child(expr))).Error().
					To(MatchError(ContainSubstring(msg)))
			},
			Entry("string type, non-string value", types.String(), 5, "cannot fold"),
			Entry("i32 type, string value", types.I32(), "x", "cannot fold"),
			Entry("i64 type, string value", types.I64(), "x", "cannot fold"),
			Entry("f32 type, string value", types.F32(), "x", "cannot fold"),
			Entry("f64 type, string value", types.F64(), "x", "cannot fold"),
			Entry("i8 type, out-of-range value", types.I8(), int64(300), "cannot fold"),
			Entry(
				"i16 type, out-of-range value",
				types.I16(),
				int64(math.MinInt16)-1,
				"cannot fold",
			),
			Entry(
				"i32 type, out-of-range value",
				types.I32(),
				int64(1<<40),
				"cannot fold",
			),
			Entry("u8 type, out-of-range value", types.U8(), int64(256), "cannot fold"),
			Entry(
				"u16 type, out-of-range value",
				types.U16(),
				int64(70000),
				"cannot fold",
			),
			Entry("u32 type, negative value", types.U32(), int64(-1), "cannot fold"),
			Entry(
				"unfoldable series type",
				types.Series(types.F64()),
				5,
				"cannot fold",
			),
		)

		It(
			"Should keep float text in a string variable as text",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
					Name: "label", Kind: symbol.KindVariable, Type: types.String(),
					DefaultValue: "NaN",
				}))
				byteCode, exprType := compileWithCtx(ctx, "label")
				Expect(exprType).To(Equal(types.String()))
				Expect(byteCode).ToNot(ContainElement(byte(OpF64Const)))
			},
		)

		It(
			"Should fold a never-reassigned string variable to its initial value",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
					Name: "greeting", Kind: symbol.KindVariable, Type: types.String(),
					DefaultValue: "hi",
				}))
				byteCode, exprType := compileWithCtx(ctx, "greeting")
				Expect(exprType).To(Equal(types.String()))
				Expect(byteCode).ToNot(BeEmpty())
			},
		)

		It(
			"Should fold a never-written flow-level stateful variable to its initial value",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
					Name:         "counter",
					Kind:         symbol.KindStatefulVariable,
					Type:         types.I32(),
					DefaultValue: int32(3),
				}))
				byteCode, exprType := compileWithCtx(ctx, "counter")
				Expect(exprType).To(Equal(types.I32()))
				Expect(byteCode).To(MatchOpcodes(OpI32Const, int32(3)))
			},
		)

		It(
			"Should read an inherited channel-read variable by its own key",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				sc := MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
					Name: "r",
					Kind: symbol.KindVariable,
					Type: types.ReadChan(types.I32()),
				}))
				byteCode, exprType := compileWithCtx(ctx, "r")
				Expect(exprType).To(Equal(types.I32()))
				Expect(
					byteCode,
				).To(MatchOpcodes(OpI32Const, int32(sc.ID), OpCall, uint32(0)))
			},
		)
	})

	Context("Function Parameters", func() {
		It("Should compile parameter references", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			scope := MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
				Name: "value",
				Kind: symbol.KindInput,
				Type: types.F64(),
			}))
			Expect(scope).ToNot(BeNil())
			bytecode, exprType := compileWithCtx(ctx, "value")
			Expect(bytecode).To(MatchOpcodes(OpLocalGet, 0))
			Expect(exprType).To(Equal(types.F64()))
		})

		It(
			"Should compile chan-typed input parameter read as channel_read",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				scope := MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
					Name: "ch",
					Kind: symbol.KindInput,
					Type: types.Chan(types.F32()),
				}))
				Expect(scope).ToNot(BeNil())
				bytecode, exprType := compileWithCtx(ctx, "ch")
				Expect(exprType).To(Equal(types.F32()))
				Expect(bytecode).To(MatchOpcodes(
					OpLocalGet, 0,
					OpCall, uint32(0),
				))
			},
		)
	})

	Context("Stateful Variables", func() {
		It("Should compile i32 stateful variable load", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
				Name: "counter",
				Kind: symbol.KindStatefulVariable,
				Type: types.I32(),
			}))
			bytecode, exprType := compileWithCtx(ctx, "counter")
			Expect(bytecode).To(MatchOpcodes(
				OpI32Const, int32(0),
				OpI32Const, int32(0),
				OpCall, uint32(0),
			))
			Expect(exprType).To(Equal(types.I32()))
		})

		It("Should compile i64 stateful variable load", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
				Name: "total",
				Kind: symbol.KindStatefulVariable,
				Type: types.I64(),
			}))
			bytecode, exprType := compileWithCtx(ctx, "total")
			Expect(bytecode).To(MatchOpcodes(
				OpI32Const, int32(0),
				OpI64Const, int64(0),
				OpCall, uint32(0),
			))
			Expect(exprType).To(Equal(types.I64()))
		})

		It("Should compile f32 stateful variable load", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
				Name: "rate",
				Kind: symbol.KindStatefulVariable,
				Type: types.F32(),
			}))
			bytecode, exprType := compileWithCtx(ctx, "rate")
			Expect(bytecode).To(MatchOpcodes(
				OpI32Const, int32(0),
				OpF32Const, float32(0),
				OpCall, uint32(0),
			))
			Expect(exprType).To(Equal(types.F32()))
		})

		It("Should compile f64 stateful variable load", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
				Name: "accumulator",
				Kind: symbol.KindStatefulVariable,
				Type: types.F64(),
			}))
			bytecode, exprType := compileWithCtx(ctx, "accumulator")
			Expect(bytecode).To(MatchOpcodes(
				OpI32Const, int32(0),
				OpF64Const, float64(0),
				OpCall, uint32(0),
			))
			Expect(exprType).To(Equal(types.F64()))
		})

		It(
			"Should compile stateful variable in binary expression",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
					Name: "count",
					Kind: symbol.KindStatefulVariable,
					Type: types.I64(),
				}))
				bytecode, exprType := compileWithCtx(ctx, "count + 1")
				Expect(bytecode).To(MatchOpcodes(
					OpI32Const, int32(0),
					OpI64Const, int64(0),
					OpCall, uint32(0),
					OpI64Const, int64(1),
					OpI64Add,
				))
				Expect(exprType).To(Equal(types.I64()))
			},
		)

		It(
			"Should compile multiple stateful variables with correct IDs",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
					Name: "first",
					Kind: symbol.KindStatefulVariable,
					Type: types.I64(),
				}))
				MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
					Name: "second",
					Kind: symbol.KindStatefulVariable,
					Type: types.I64(),
				}))
				bytecode, exprType := compileWithCtx(ctx, "first + second")
				Expect(bytecode).To(MatchOpcodes(
					OpI32Const, int32(0),
					OpI64Const, int64(0),
					OpCall, uint32(0),
					OpI32Const, int32(1),
					OpI64Const, int64(0),
					OpCall, uint32(0),
					OpI64Add,
				))
				Expect(exprType).To(Equal(types.I64()))
			},
		)

		It("Should compile stateful variable in comparison", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
				Name: "iterations",
				Kind: symbol.KindStatefulVariable,
				Type: types.I64(),
			}))
			bytecode, exprType := compileWithCtx(ctx, "iterations > 10")
			Expect(bytecode).To(MatchOpcodes(
				OpI32Const, int32(0),
				OpI64Const, int64(0),
				OpCall, uint32(0),
				OpI64Const, int64(10),
				OpI64GtS,
			))
			Expect(exprType).To(Equal(types.Bool()))
		})
	})

	Context("User-Defined Function Calls", func() {
		It(
			"Should compile a simple function call with no arguments",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				ctx.Resolver.RegisterLocal("getVal", 5)

				funcType := types.Function(types.FunctionProperties{
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.I64()},
					},
				})
				MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
					Name: "getVal",
					Kind: symbol.KindFunction,
					Type: funcType,
				}))

				byteCode, exprType := compileWithCtx(ctx, "getVal()")
				Expect(byteCode).To(MatchOpcodes(OpCall, uint32(5)))
				Expect(exprType).To(Equal(types.I64()))
			},
		)

		It("Should compile a function call with arguments", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			ctx.Resolver.RegisterLocal("add", 3)

			funcType := types.Function(types.FunctionProperties{
				Inputs: types.Params{
					{Name: "a", Type: types.I64()},
					{Name: "b", Type: types.I64()},
				},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
			})
			MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
				Name: "add",
				Kind: symbol.KindFunction,
				Type: funcType,
			}))

			byteCode, exprType := compileWithCtx(ctx, "add(10, 32)")
			Expect(byteCode).To(MatchOpcodes(
				OpI64Const, int64(10),
				OpI64Const, int64(32),
				OpCall, uint32(3),
			))
			Expect(exprType).To(Equal(types.I64()))
		})

		It("Should compile nested function calls", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			ctx.Resolver.RegisterLocal("inner", 2)
			ctx.Resolver.RegisterLocal("outer", 3)

			innerType := types.Function(types.FunctionProperties{
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
			})
			outerType := types.Function(types.FunctionProperties{
				Inputs:  types.Params{{Name: "x", Type: types.I64()}},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
			})
			MustSucceed(
				ctx.Scope.Add(
					ctx,
					symbol.Symbol{
						Name: "inner",
						Kind: symbol.KindFunction,
						Type: innerType,
					},
				),
			)
			MustSucceed(
				ctx.Scope.Add(
					ctx,
					symbol.Symbol{
						Name: "outer",
						Kind: symbol.KindFunction,
						Type: outerType,
					},
				),
			)

			byteCode, exprType := compileWithCtx(ctx, "outer(inner())")
			Expect(byteCode).To(MatchOpcodes(
				OpCall, uint32(2),
				OpCall, uint32(3),
			))
			Expect(exprType).To(Equal(types.I64()))
		})

		It("Should compile function call in binary expression", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			ctx.Resolver.RegisterLocal("getValue", 7)

			funcType := types.Function(types.FunctionProperties{
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
			})
			MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
				Name: "getValue",
				Kind: symbol.KindFunction,
				Type: funcType,
			}))

			byteCode, exprType := compileWithCtx(ctx, "getValue() + 5")
			Expect(byteCode).To(MatchOpcodes(
				OpCall, uint32(7),
				OpI64Const, int64(5),
				OpI64Add,
			))
			Expect(exprType).To(Equal(types.I64()))
		})
	})

	Context("Qualified Function Calls", func() {
		It("Should compile time.now() via qualified name", func(ctx SpecContext) {
			bytecode, exprType := compileWithAnalyzer(
				ctx,
				"time.now()",
				nil,
			)
			Expect(exprType).To(Equal(types.TimeStamp()))
			Expect(bytecode).To(MatchOpcodes(
				OpCall, uint32(0),
			))
		})

		It("Should compile bare now() (deprecated)", func(ctx SpecContext) {
			bytecode, exprType := compileWithAnalyzer(
				ctx,
				"now()",
				nil,
			)
			Expect(exprType).To(Equal(types.TimeStamp()))
			Expect(bytecode).To(MatchOpcodes(
				OpCall, uint32(0),
			))
		})

		It(
			"Should rewrite aliased calls to canonical module names",
			func(bCtx SpecContext) {
				expr := MustSucceed(parser.ParseExpression("t.now()"))
				analyzerCtx := acontext.NewRoot(bCtx, expr, NewRoot(nil))
				timeMod := analyzerCtx.Scope.Parent.FindChild("time")
				MustSucceed(analyzerCtx.Scope.Add(bCtx, symbol.Symbol{
					Name: "t", Kind: symbol.KindModuleAlias, Target: timeMod,
				}))
				aexpression.Analyze(analyzerCtx)
				Expect(
					analyzerCtx.Diagnostics.Ok(),
				).To(BeTrue(), analyzerCtx.Diagnostics.String())

				compilerCtx := ccontext.NewRoot(
					bCtx,
					analyzerCtx.Scope,
					analyzerCtx.TypeMap,
					resolve.NewResolver(),
				)
				exprType := MustSucceed(expression.Compile(compilerCtx.Child(expr)))
				Expect(exprType).To(Equal(types.TimeStamp()))
				Expect(FinalizeContext(compilerCtx)).To(MatchOpcodes(OpCall, uint32(0)))
			},
		)

		It(
			"Should compile ^ operator with type variable resolution",
			func(ctx SpecContext) {
				channels := []symbol.Symbol{
					{Name: "x", Kind: symbol.KindVariable, Type: types.F64(), ID: 0},
				}
				_, exprType := compileWithAnalyzer(ctx, "x ^ 2.0", channels)
				Expect(exprType).To(Equal(types.F64()))
			},
		)
	})
})

var _ = Describe("Channel keys", func() {
	Describe("SameFunction", func() {
		It(
			"Should match symbols of one function or of the module level",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				root := ctx.Scope.Root()
				local := MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
					Name: "l", Kind: symbol.KindVariable, Type: types.I32(),
				}))
				top := MustSucceed(root.Add(ctx, symbol.Symbol{
					Name: "t", Kind: symbol.KindVariable, Type: types.I32(),
				}))
				other := MustSucceed(root.Add(ctx, symbol.Symbol{
					Name: "g", Kind: symbol.KindFunction,
				}))
				otherLocal := MustSucceed(other.Add(ctx, symbol.Symbol{
					Name: "o", Kind: symbol.KindVariable, Type: types.I32(),
				}))
				Expect(expression.SameFunction(ctx.Scope, local)).To(BeTrue())
				Expect(expression.SameFunction(ctx.Scope, top)).To(BeFalse())
				Expect(expression.SameFunction(local, otherLocal)).To(BeFalse())
				Expect(expression.SameFunction(top, root)).To(BeTrue())
			},
		)
	})

	Describe("EmitChannelKey", func() {
		It(
			"Should load the key of a channel variable of the function from its local",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				a := MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
					Name: "a", Kind: symbol.KindVariable, Type: types.Chan(types.U8()),
				}))
				expression.EmitChannelKey(ctx, a)
				Expect(ctx.Writer.Bytes()).To(MatchOpcodes(OpLocalGet, a.ID))
			},
		)

		It(
			"Should push the key of an alias declared outside the function",
			func(bCtx SpecContext) {
				ctx := NewContext(bCtx)
				key := 7
				alias := MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
					Name:     "a",
					Kind:     symbol.KindVariable,
					Type:     types.Chan(types.U8()),
					SourceID: &key,
				}))
				expression.EmitChannelKey(ctx, alias)
				Expect(ctx.Writer.Bytes()).To(MatchOpcodes(OpI32Const, int32(7)))
			},
		)

		It("Should push the key of a channel", func(bCtx SpecContext) {
			ctx := NewContext(bCtx)
			ch := &symbol.Symbol{
				Name: "ch",
				Kind: symbol.KindChannel,
				ID:   42,
				Type: types.Chan(types.U8()),
			}
			expression.EmitChannelKey(ctx, ch)
			Expect(ctx.Writer.Bytes()).To(MatchOpcodes(OpI32Const, int32(42)))
		})
	})
})
