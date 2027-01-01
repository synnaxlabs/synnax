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
	"github.com/antlr4-go/antlr/v4"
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

// typesOf returns the type of each node that the analysis of ctx typed, by its text.
func typesOf[T antlr.ParserRuleContext](ctx acontext.Context[T]) map[string]string {
	found := make(map[string]string, len(ctx.TypeMap))
	for node, t := range ctx.TypeMap {
		found[node.GetText()] = ctx.Constraints.ApplySubstitutions(t).String()
	}
	return found
}

var _ = Describe("Type map", func() {
	It("Should hold the type of each operand, also the base of a power", func(
		bCtx SpecContext,
	) {
		ast := MustSucceed(parser.Parse("func f(d f64 m) { y := d ^ 2 * 3.0s }"))
		ctx := acontext.NewRoot(bCtx, ast, buildExpressionRoot(nil))
		analyzer.AnalyzeProgram(ctx)
		Expect(typesOf(ctx)).To(Equal(map[string]string{
			"d": "f64 m", "d^2": "f64", "2": "i64", "3.0s": "f64 s",
			"d^2*3.0s": "f64 s",
		}))
	})

	It("Should give a literal the type that its calculation gives it", func(
		bCtx SpecContext,
	) {
		ast := MustSucceed(parser.ParseBlock("{ return f32(1) * (10 / 4s) }"))
		ctx := acontext.NewRoot(bCtx, ast, buildExpressionRoot(nil))
		statement.AnalyzeFunctionBody(ctx)
		Expect(typesOf(ctx)).To(HaveKeyWithValue("10/4s", "f32"))
	})
})
