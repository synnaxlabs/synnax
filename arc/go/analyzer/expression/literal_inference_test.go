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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Literal Type Inference", func() {
	var baseExtras []symbol.Symbol
	BeforeEach(func() {
		baseExtras = []symbol.Symbol{
			{Name: "abc", Kind: symbol.KindVariable, Type: types.F32()},
			{Name: "xyz", Kind: symbol.KindVariable, Type: types.I32()},
			{Name: "sensor", Kind: symbol.KindChannel, Type: types.Chan(types.F64())},
			{
				Name: "integer_sensor",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I8()),
			},
		}
	})

	Describe("Mixed float and integer literals", func() {
		DescribeTable("Should resolve to a float",
			func(specCtx SpecContext, expr string, expected types.Type) {
				ast := MustSucceed(parser.Parse("func f() {\n    " + expr + "\n}"))
				ctx := acontext.NewRoot(specCtx, ast, buildExpressionRoot(nil))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				fn := MustSucceed(ctx.Scope.Resolve(ctx, "f"))
				a := MustSucceed(fn.Children()[0].Resolve(ctx, "a"))
				Expect(ctx.Constraints.ApplySubstitutions(a.Type)).To(Equal(expected))
			},
			Entry("float first", "a := 3.2 + 2", types.F64()),
			Entry("integer first", "a := 2 + 3.2", types.F64()),
			Entry("three operands", "a := 2 + 3.2 + 1", types.F64()),
			Entry("declared f32", "a f32 := 3.2 + 2", types.F32()),
		)

		It("Should still reject a typed integer", func(ctx SpecContext) {
			expectFailure(ctx, `
			func f() {
				x := 10
				y := x + 3.2
			}`, nil, "not compatible")
		})
	})

	Describe("Numeric literals should adapt to context", func() {
		var (
			testExtras []symbol.Symbol
			root       *symbol.Symbol
		)
		BeforeEach(func() {
			testExtras = baseExtras
			root = NewRoot(nil, testExtras...)
		})

		It(
			"Should allow comparison of f32 variable with integer literal",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func testFunc() {
					x f32 := 10
					z := x > 5
				}
			`, nil)
			},
		)

		It(
			"Should reject comparison of i32 variable with non-exact-integer float literal",
			func(ctx SpecContext) {
				expectFailure(ctx, `
				func testFunc() {
					x i32 := 10
					z := x > 5.5
				}
			`, nil, "type mismatch")
			},
		)

		It(
			"Should allow comparison of i32 variable with exact-integer float literal",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func testFunc() {
					x i32 := 10
					z := x > 5.0
				}
			`, nil)
			},
		)

		It("should allow 2 + abc where abc is f32", func(ctx SpecContext) {
			expectSuccess(ctx, `
				func test() f32 {
					return 2 + abc
				}
			`, testExtras)
		})

		It("should allow abc + 2 where abc is f32", func(ctx SpecContext) {
			expectSuccess(ctx, `
				func test() f32 {
					return abc + 2
				}
			`, testExtras)
		})

		It("should allow 2.5 + abc where abc is f32", func(ctx SpecContext) {
			expectSuccess(ctx, `
				func test() f32 {
					return 2.5 + abc
				}
			`, testExtras)
		})

		It("should allow 5 + xyz where xyz is i32", func(ctx SpecContext) {
			expectSuccess(ctx, `
				func test() i32 {
					return 5 + xyz
				}
			`, testExtras)
		})

		It(
			"should infer correct type for expressions with multiple literals",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() f32 {
					return 2 + abc + 3
				}
			`, testExtras)
			},
		)

		It(
			"Should infer the correct type for channel and literal operations",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func cat() f64 {
					return 2 * sensor
				}
			`, testExtras)
			},
		)

		It(
			"Should infer the correct type for channel and literal operations in power expressions",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func cat() f64 {
					return sensor ^ 2
				}
			`, testExtras)
			},
		)

		It(
			"Should infer the correct type for channel and several literal operations",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func cat() f64 {
					return 2 * sensor * 3.0 * sensor
				}
			`, testExtras)
			},
		)

		It(
			"Should reject float literal with incompatible integer channel type",
			func(specCtx SpecContext) {
				program := MustSucceed(parser.Parse(`
				func cat() f64 {
					return 2.2 * integer_sensor
				}
			`))
				ctx := acontext.NewRoot(specCtx, program, root)
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				errorMsg := ctx.Diagnostics.Error()
				Expect(errorMsg).To(Or(
					ContainSubstring("is not compatible with"),
					ContainSubstring("type mismatch"),
				))
			},
		)

		It(
			"Should infer the correct type for the direct return of a channel as an i8",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func cat() i8 {
					return integer_sensor
				}
			`, testExtras)
			},
		)
	})

	Describe("Literal-left expression regression tests", func() {
		var (
			testExtras []symbol.Symbol
			root       *symbol.Symbol
		)
		BeforeEach(func() {
			testExtras = append(
				baseExtras,
				symbol.Symbol{
					Name: "f32_ch",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
				},
				symbol.Symbol{
					Name: "f64_ch",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
				},
			)
			root = NewRoot(nil, testExtras...)
		})

		It(
			"Should accept integer literal minus f32 channel with f32 return type",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() f32 {
					return 1000 - f32_ch
				}
			`, testExtras)
			},
		)

		It(
			"Should accept float literal divided by f32 channel with f32 return type",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() f32 {
					return 1000.0 / f32_ch
				}
			`, testExtras)
			},
		)

		It(
			"Should accept integer literal divided by f32 channel with f32 return type",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() f32 {
					return 1000 / f32_ch
				}
			`, testExtras)
			},
		)

		It(
			"Should accept float literal minus f32 channel with f32 return type",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() f32 {
					return 1000.0 - f32_ch
				}
			`, testExtras)
			},
		)

		It(
			"Should accept float literal divided by expression of f32 channels",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() f32 {
					return 1000.0 / (f32_ch + abc)
				}
			`, testExtras)
			},
		)

		It(
			"Should reject mixed f32 and f64 channels with literal on left",
			func(ctx SpecContext) {
				expectFailure(ctx, `
				func test() f64 {
					return 1000.0 - f32_ch + f64_ch
				}
			`, testExtras, "type mismatch")
			},
		)

		It(
			"Should infer f32 return type for literal-left expression in type inference mode",
			func(ctx SpecContext) {
				program := MustSucceed(parser.Parse(`
				func test() f32 {
					return 1000 - f32_ch
				}
			`))
				aCtx := acontext.NewRoot(ctx, program, root)
				analyzer.AnalyzeProgram(aCtx)
				Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
			},
		)
	})

	Describe("Power operator regression tests (SY-3207)", func() {
		var testExtras []symbol.Symbol
		BeforeEach(func() {
			testExtras = append(
				baseExtras,
				symbol.Symbol{
					Name: "f32_sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
				},
				symbol.Symbol{
					Name: "f64_sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
				},
				symbol.Symbol{
					Name: "i32_sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I32()),
				},
			)
		})

		It(
			"Should infer integer literal as f32 in power expression with f32 channel",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() f32 {
					return f32_sensor ^ 2
				}
			`, testExtras)
			},
		)

		It(
			"Should infer integer literal as f64 in power expression with f64 channel",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() f64 {
					return f64_sensor ^ 3
				}
			`, testExtras)
			},
		)

		It(
			"Should infer integer literal as i32 in power expression with i32 channel",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() i32 {
					return i32_sensor ^ 2
				}
			`, testExtras)
			},
		)

		It(
			"Should handle float literal as exponent with float channel",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() f64 {
					return f64_sensor ^ 2.5
				}
			`, testExtras)
			},
		)

		It(
			"Should handle chained power operations with literals",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() f32 {
					return f32_sensor ^ 2 ^ 3
				}
			`, testExtras)
			},
		)

		It(
			"Should handle power in complex expression with literals",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func test() f32 {
					return 2 * f32_sensor ^ 2 + 3
				}
			`, testExtras)
			},
		)
	})
})
