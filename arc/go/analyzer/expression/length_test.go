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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Series lengths", func() {
	analyze := func(ctx SpecContext, source string) diagnostics.Diagnostics {
		GinkgoHelper()
		aCtx := context.NewRoot(ctx, MustSucceed(parser.Parse(source)), NewRoot(
			nil,
			symbol.Symbol{
				Name: "ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
				ID:   10,
			},
		))
		analyzer.AnalyzeProgram(aCtx)
		return *aCtx.Diagnostics
	}
	const (
		before = `func pick() series i64 {
    return [1, 2, 3]
}
func f() {
    a := 1
    b := 2
    t := [1, 2, 3]
    s := `
		after = "\n}"
	)

	DescribeTable("an operation that always fails",
		// The operator to report has a « before it.
		func(ctx SpecContext, marked, op string, left, right int) {
			column := strings.Index(marked, "«")
			Expect(column).To(BeNumerically(">=", 0))
			diags := analyze(ctx, before+strings.Replace(marked, "«", "", 1)+after)
			Expect(diags).To(HaveLen(1), diags.String())
			Expect(diags[0].Code).To(Equal(codes.SeriesLengthMismatch.Code))
			Expect(diags[0].Message).To(Equal(fmt.Sprintf(
				"series length mismatch: cannot use a series of length %d and a "+
					"series of length %d in %s operation",
				left,
				right,
				op,
			)))
			start := diags[0].Range.Start
			Expect(start.Line).To(BeEquivalentTo(strings.Count(before, "\n")))
			Expect(start.Character).To(BeEquivalentTo(len("    s := ") + column))
			Expect(diags[0].Range.End.Character).
				To(BeEquivalentTo(int(start.Character) + len(op)))
		},
		Entry("addition", "[1, 2] «+ [1]", "+", 2, 1),
		Entry("subtraction", "[1] «- [1, 2]", "-", 1, 2),
		Entry("multiplication", "[1, 2] «* [1]", "*", 2, 1),
		Entry("division", "[1, 2] «/ [1]", "/", 2, 1),
		Entry("modulo", "[1, 2] «% [1]", "%", 2, 1),
		Entry("equal", "[1, 2] «== [1]", "==", 2, 1),
		Entry("not equal", "[1, 2] «!= [1]", "!=", 2, 1),
		Entry("less than", "[1, 2] «< [1]", "<", 2, 1),
		Entry("greater than or equal", "[1, 2] «>= [1]", ">=", 2, 1),
		Entry("and", "[true, false] «and [true]", "and", 2, 1),
		Entry("or", "[true, false] «or [true]", "or", 2, 1),
		Entry("floats", "[1.5, 2.5] «+ [1]", "+", 2, 1),
		Entry("strings", `["a", "b"] «== ["a"]`, "==", 2, 1),
		Entry("units", "[1s, 2s] «+ [1ms]", "+", 2, 1),
		Entry("elements that are not constant", "[a, b] «+ [1]", "+", 2, 1),
		Entry("parentheses", "([1, 2] + 1) «* ([3])", "*", 2, 1),
		Entry("negation", "-[1, 2] «+ -[1]", "+", 2, 1),
		Entry("not", "not [true, false] «and [true]", "and", 2, 1),
		Entry("the result of a comparison", "([1, 2] > 1) «and ([3] > 2)", "and", 2, 1),
		Entry("a later operand of a chain", "[1, 2] - [3, 4] «+ [1]", "+", 2, 1),
		Entry("a scalar first in a chain", "1 + [1, 2] «+ [1]", "+", 2, 1),
		Entry("a scalar between two series", "[1, 2] + a «+ [1]", "+", 2, 1),
		Entry("a variable between two series", "[1, 2] + t «+ [1]", "+", 2, 1),
		Entry("an empty series first", "[] «+ [1]", "+", 0, 1),
		Entry("an empty series second", "[1] «== []", "==", 1, 0),
		Entry("the inner operation only", "([1, 2] «+ [1]) * [1, 2, 3]", "+", 2, 1),
		Entry("an index", "t[([1, 2] «+ [1])[0]]", "+", 2, 1),
		Entry("an argument", "len([1, 2] «+ [1])", "+", 2, 1),
	)

	DescribeTable("an operation that can succeed",
		func(ctx SpecContext, expr string) {
			Expect(analyze(ctx, before+expr+after)).To(BeEmpty())
		},
		Entry("equal lengths", "[1, 2] + [3, 4]"),
		Entry("a scalar and a series", "1 + [1, 2]"),
		Entry("a series and a scalar", "[1, 2] > a"),
		Entry("a series and a channel", "[1, 2] + ch"),
		Entry("a bool and a series", "true and [true, false]"),
		Entry("two empty series", "[] + []"),
		Entry("an empty series and a scalar", "[] + 1"),
		Entry("a variable", "t + [1, 2]"),
		Entry("a slice", "[1, 2][0:1] + [1]"),
		Entry("an index", "[1, 2] + [1][0]"),
		Entry("a call", "pick() + [1, 2]"),
		Entry("a cast", "[1, 2] + i64([1][0])"),
		Entry("a series in an index", "[1, 2] + t[[1][0]]"),
		Entry("strings of different lengths", `"abc" == "ab"`),
	)

	DescribeTable("each place of an expression",
		func(ctx SpecContext, source string) {
			diags := analyze(ctx, source)
			Expect(diags).To(HaveLen(1), diags.String())
			Expect(diags[0].Code).To(Equal(codes.SeriesLengthMismatch.Code))
		},
		Entry("a flow", "ch -> ([1, 2] + [1])[0] > 1 -> f()\nfunc f() {}"),
		Entry("a typed declaration", "func f() {\n    s series i64 := [1, 2] + [1]\n}"),
		Entry("a return", "func f() series i64 {\n    return [1, 2] + [1]\n}"),
		Entry("a format string", "func f() {\n    s := f\"{([1, 2] + [1])[0]}\"\n}"),
	)

	It("Should report each operation that fails in one expression", func(
		ctx SpecContext,
	) {
		diags := analyze(ctx, before+"([1, 2] + [1]) * ([1] - [1, 2, 3])"+after)
		Expect(diags).To(HaveLen(2), diags.String())
		Expect(diags[0].Message).To(ContainSubstring("in + operation"))
		Expect(diags[1].Message).To(ContainSubstring("in - operation"))
	})

	It("Should report only the type mismatch when the types also differ", func(
		ctx SpecContext,
	) {
		diags := analyze(ctx, before+`[1, 2] + ["a"]`+after)
		Expect(diags).To(HaveLen(1), diags.String())
		Expect(diags[0].Code).ToNot(Equal(codes.SeriesLengthMismatch.Code))
	})
})
