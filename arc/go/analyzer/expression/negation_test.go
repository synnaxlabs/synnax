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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Negation of an unsigned series", func() {
	channels := []symbol.Symbol{
		{
			Name: "samples",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.Series(types.U8())),
			ID:   10,
		},
		{Name: "count", Kind: symbol.KindChannel, Type: types.Chan(types.U8()), ID: 11},
		{Name: "out", Kind: symbol.KindChannel, Type: types.Chan(types.I64()), ID: 12},
	}

	analyze := func(bCtx SpecContext, source string) diagnostics.Diagnostics {
		GinkgoHelper()
		ctx := context.NewRoot(
			bCtx, MustSucceed(parser.Parse(source)), NewRoot(nil, channels...),
		)
		analyzer.AnalyzeProgram(ctx)
		return *ctx.Diagnostics
	}

	DescribeTable("Should reject the operator at its position",
		func(bCtx SpecContext, source, position, series, signed string) {
			diags := analyze(bCtx, source)
			Expect(diags).To(HaveLen(1), diags.String())
			Expect(diags.String()).To(HavePrefix(
				position + " error [E2004]: invalid operand: " +
					"operator - not supported for type " + series + "\n",
			))
			d := diags[0]
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal(
				"a series has no cast: negate each element as a signed type, such as -" +
					signed + "(x[i])",
			))
		},
		Entry("a u8 variable",
			"func f(x series u8) {\ny := -x\n}", "2:5", "series u8", "i16"),
		Entry("a u16 variable",
			"func f(x series u16) {\ny := -x\n}", "2:5", "series u16", "i32"),
		Entry("a u32 variable",
			"func f(x series u32) {\ny := -x\n}", "2:5", "series u32", "i64"),
		Entry("a u64 variable",
			"func f(x series u64) {\ny := -x\n}", "2:5", "series u64", "i64"),
		Entry("a slice",
			"func f(x series u8) {\ny := -x[0:2]\n}", "2:5", "series u8", "i16"),
		Entry("a series with a unit",
			"func f(x series u16 ms) {\ny := -x\n}", "2:5", "series u16 ms", "i32"),
		Entry("a calculation in parentheses",
			"func f(x series u8) {\ny := 1 + -(x + 2)\n}", "2:9", "series u8", "i16"),
		Entry("an argument",
			"func f(x series u8) i64 {\nreturn len(-x)\n}", "2:11", "series u8", "i16"),
		Entry("a double negation",
			"func f(x series u8) {\ny := --x\n}", "2:6", "series u8", "i16"),
		Entry("a literal that takes its type from the variable",
			"func f() {\ny series u8 := -[0]\n}", "2:15", "series u8", "i16"),
		Entry(
			"a struct field",
			"struct rig {\ndata series u8\n}\nfunc f(r rig) i64 {\nreturn len(-r.data)\n}",
			"5:11",
			"series u8",
			"i16",
		),
	)

	DescribeTable("Should reject a series channel one time",
		func(bCtx SpecContext, source, position string) {
			diags := analyze(bCtx, source)
			Expect(diags).To(HaveLen(1), diags.String())
			Expect(diags.String()).To(HavePrefix(
				position + " error [E2004]: invalid operand: " +
					"operator - not supported for type chan series u8",
			))
			Expect(diags.String()).To(ContainSubstring("such as -i16(x[i])"))
		},
		Entry("in a function", "func f() i64 {\nreturn len(-samples)\n}", "2:11"),
		Entry("in a flow", "len(-samples) -> out", "1:4"),
	)

	It(
		"Should report each operator in the order of the source",
		func(bCtx SpecContext) {
			diags := analyze(
				bCtx,
				"func f(x series u8, z series u16) {\na := -z\nb := len(-x) + len(-z)\n}",
			)
			positions := make([]string, len(diags))
			for i, d := range diags {
				positions[i] = fmt.Sprintf(
					"%d:%d", d.Range.Start.Line+1, d.Range.Start.Character,
				)
			}
			Expect(positions).To(Equal([]string{"2:5", "3:9", "3:19"}))
		},
	)

	DescribeTable("Should accept another operand",
		func(bCtx SpecContext, source string) {
			Expect(analyze(bCtx, source)).To(BeEmpty())
		},
		Entry("a signed series", "func f(x series i8) {\ny := -x\n}"),
		Entry("a float series", "func f(x series f32) {\ny := -x\n}"),
		Entry("an element of an unsigned series",
			"func f(x series u8) {\ny := -i16(x[0])\n}"),
		Entry("a scalar", "func f(x u8) {\ny := -x\n}"),
		Entry("a scalar channel in a flow", "i64(-count) -> out"),
	)
})
