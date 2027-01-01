// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package expression_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/parser"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Casts", func() {
	It("Should return each cast with its types, in order", func(bCtx SpecContext) {
		ast := MustSucceed(parser.Parse(`func f() {
    xs := [1s, 2s]
    y := i64 ms(i32(xs[0])) + 5ms
    zs := series i64 hz(xs)
    a := i64 blob(y)
}`))
		ctx := acontext.NewRoot(bCtx, ast, buildExpressionRoot(nil))
		analyzer.AnalyzeProgram(ctx)
		found := lo.Map(expression.Casts(ctx), func(c expression.Cast, _ int) string {
			return c.Source.String() + " to " + c.Target.String()
		})
		Expect(found).To(Equal([]string{
			"i32 to i64 ms",
			"i64 s to i32",
			"series i64 s to series i64 hz",
		}))
	})
})

var _ = Describe("Types", func() {
	It("Should return the type of each operand, also the base of a power", func(
		bCtx SpecContext,
	) {
		ast := MustSucceed(parser.Parse("func f(d f64 m) { y := d ^ 2 * 3.0s }"))
		ctx := acontext.NewRoot(bCtx, ast, buildExpressionRoot(nil))
		analyzer.AnalyzeProgram(ctx)
		found := make(map[string]string)
		for node, t := range expression.Types(ctx) {
			found[node.GetText()] = t.String()
		}
		Expect(found).To(Equal(map[string]string{
			"d": "f64 m", "d^2": "f64 m²", "2": "i64", "3.0s": "f64 s",
			"d^2*3.0s": "f64 m²·s",
		}))
	})

	DescribeTable(
		"Should give a power the unit of its base when its exponent is a literal",
		func(bCtx SpecContext, exponent, expected string) {
			ast := MustSucceed(parser.Parse(
				"func f(d f64 m, inf f64) { y := d ^ " + exponent + " * 1.0 }",
			))
			ctx := acontext.NewRoot(bCtx, ast, buildExpressionRoot(nil))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
			found := make(map[string]string)
			for node, t := range expression.Types(ctx) {
				found[node.GetText()] = t.String()
			}
			power := "d^" + strings.ReplaceAll(exponent, " ", "")
			Expect(found).To(HaveKeyWithValue(power, expected))
		},
		Entry("a whole number", "2", "f64 m²"),
		Entry("a number with a fraction", "0.5", "f64 m^0.5"),
		Entry("a negative number", "-1", "f64 1/m"),
		Entry("a number in parentheses", "(2)", "f64 m²"),
		Entry("a negative number in parentheses", "(-2)", "f64 1/m²"),
		Entry("zero", "0", "f64"),
		Entry("one", "1", "f64 m"),
		Entry("a variable", "inf", "f64"),
		Entry("a calculation", "(1 + 1)", "f64"),
		Entry("a percent", "50pct", "f64"),
	)

	DescribeTable(
		"Should give a product and a power no unit with UnitlessProducts",
		func(bCtx SpecContext, source, expected string) {
			cfg := parser.Config{UnitlessProducts: true}
			ast := MustSucceed(parser.Parse(
				"func f(d f64 m, t f64 s, n f64) { y := "+source+" }", cfg,
			))
			ctx := acontext.NewRoot(bCtx, ast, buildExpressionRoot(nil)).
				WithConfig(cfg)
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
			found := make(map[string]string)
			for node, t := range expression.Types(ctx) {
				found[node.GetText()] = t.String()
			}
			Expect(found).To(HaveKeyWithValue(
				strings.ReplaceAll(source, " ", ""), expected,
			))
		},
		Entry("a product of two units", "d * t", "f64"),
		Entry("a quotient of two units", "d / t", "f64"),
		Entry("a quotient of a number and a unit", "n / t", "f64"),
		Entry("a power", "d ^ 2", "f64"),
		Entry("a product of a unit and a number", "d * n", "f64 m"),
		Entry("a product of a number and a unit", "n * d", "f64 m"),
		Entry("a quotient of a unit and a number", "d / n", "f64 m"),
		Entry("a remainder", "d % d", "f64 m"),
		Entry("a remainder after a quotient", "d / t % t", "f64 s"),
	)

	It("Should allow a compound product with UnitlessProducts", func(
		bCtx SpecContext,
	) {
		cfg := parser.Config{UnitlessProducts: true}
		ast := MustSucceed(parser.Parse(
			"func f(d f64 m, t f64 s) { x := d\n x *= t\n x /= t }", cfg,
		))
		ctx := acontext.NewRoot(bCtx, ast, buildExpressionRoot(nil)).WithConfig(cfg)
		analyzer.AnalyzeProgram(ctx)
		Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
	})

	It("Should solve the types of the literals of a calculation", func(
		bCtx SpecContext,
	) {
		ast := MustSucceed(parser.ParseBlock("{ return f32(1) * (10 / 4s) }"))
		ctx := acontext.NewRoot(bCtx, ast, buildExpressionRoot(nil))
		statement.AnalyzeFunctionBody(ctx)
		found := make(map[string]string)
		for node, t := range expression.Types(ctx) {
			found[node.GetText()] = t.String()
		}
		Expect(found).To(HaveKeyWithValue("10/4s", "f32 1/s"))
	})

	DescribeTable(
		"Should give a literal the number type of a target that refuses it",
		func(bCtx SpecContext, source string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := acontext.NewRoot(bCtx, ast, buildExpressionRoot(nil))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			found := make(map[string]string)
			for node, t := range expression.Types(ctx) {
				found[node.GetText()] = t.String()
			}
			Expect(found).To(HaveKeyWithValue("3/2s", "f64 1/s"))
			Expect(found).To(HaveKeyWithValue("3", "f64"))
		},
		Entry("a result with no unit", "func f() f64 { return 3 / 2s }"),
		Entry(
			"a variable with no unit",
			"func f() {\n    x f64 := 0\n    x = 3 / 2s\n}",
		),
		Entry("a variable in another unit", "func f() { x f64 psi := 3 / 2s }"),
	)
})
