// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("LoneValues", func() {
	rewrite := func(ctx SpecContext, form v1.Form, text string) v1.Result {
		GinkgoHelper()
		channels := map[v1.Key]v1.TextChannel{
			1: {Name: "pt", DataType: telem.Float32T},
		}
		l := v1.LoneValues{
			Renames: v1.PathRename(channels, nil),
			Ambient: stl.NewSymbols(),
		}
		return MustSucceed(l.RewriteAll(ctx, []v1.Source{{Text: text, Form: form}}))[0]
	}

	DescribeTable("Should put a value with no effect in a comment",
		func(ctx SpecContext, form v1.Form, text, want string) {
			res := rewrite(ctx, form, text)
			Expect(res.Text).To(Equal(want))
			Expect(res.Rejected).To(BeNil())
		},
		Entry("in a program", v1.FormProgram,
			"func f(x f64) {\n    x * 2\n}", "func f(x f64) {\n    /* x * 2 */\n}"),
		Entry("over two lines", v1.FormProgram,
			"func f(x f64) {\n    (x *\n        2)\n}",
			"func f(x f64) {\n    /* (x *\n        2) */\n}"),
		Entry("in a block on one line", v1.FormProgram,
			"func f(x f64) {\n    if x > 1 { x }\n}",
			"func f(x f64) {\n    if x > 1 { /* x */ }\n}"),
		Entry(
			"before a comment",
			v1.FormProgram,
			"func f(x f64) {\n    x // old\n}",
			"func f(x f64) {\n    /* x */ // old\n}",
		),
		Entry("with a unit", v1.FormProgram,
			"func f() {\n    5ms\n}", "func f() {\n    /* 5ms */\n}"),
		Entry("in a calculation", v1.FormCalculation,
			"y := 2\ny + 1\nreturn pt * y", "y := 2\n/* y + 1 */\nreturn pt * y"),
		Entry("in the body of a graph function", v1.FormBody,
			"{\n    1 + 2\n    return 3\n}", "{\n    /* 1 + 2 */\n    return 3\n}"),
	)

	DescribeTable("Should keep a value that can have an effect, and report it",
		func(ctx SpecContext, form v1.Form, text string, line, column int) {
			res := rewrite(ctx, form, text)
			Expect(res.Text).To(Equal(text))
			Expect(res.Rejected).To(HaveValue(Equal(v1.Rejection{
				Line: line, Column: column, Message: "this value has no effect",
			})))
		},
		Entry("that reads a channel", v1.FormProgram,
			"func f() {\n    pt * 2\n}", 2, 4),
		Entry("that reads a channel through a variable", v1.FormProgram,
			"func f(c chan f32) {\n    c\n}", 2, 4),
		Entry("with a call", v1.FormProgram,
			"import math\nfunc f(x f64) {\n    math.abs(x) + 1\n}", 3, 4),
		Entry("with a division", v1.FormProgram,
			"func f(x i64) {\n    1 / x\n}", 2, 4),
		Entry("with an index", v1.FormProgram,
			"func f(x series i64) {\n    x[9]\n}", 2, 4),
		Entry("with a name that names nothing", v1.FormProgram,
			"func f() {\n    gone\n}", 2, 4),
		Entry("in the first line of a calculation", v1.FormCalculation,
			"pt\nreturn pt", 1, 0),
	)

	DescribeTable("Should leave",
		func(ctx SpecContext, text string, parsed bool) {
			res := rewrite(ctx, v1.FormProgram, text)
			Expect(res).To(Equal(v1.Result{Text: text, Parsed: parsed}))
		},
		Entry("a lone call", "func f() {\n    g()\n}", true),
		Entry("a gate of a sequence", "sequence s {\n    pt > 1\n}", true),
		Entry("a value alone in a stage", "stage s {\n    pt > 1\n}", true),
		Entry("a text that did not parse before", "func f( {", false),
	)
})
