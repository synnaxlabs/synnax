// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Str series", func() {
	// run runs body as the body of a function that x triggers with v, one time for each
	// input, and returns what each run sent to out.
	run := func(ctx SpecContext, body string, inputs ...string) []string {
		GinkgoHelper()
		h := newFlowHarness(ctx, `
			func join(s series str) str {
				r := ""
				for e := s { r = r + e + ";" }
				return r
			}
			func pair() series str { return ["g", "h"] }
			func f() {v str} str {
				`+body+`
			}
			x -> f() -> out`, telem.StringT, telem.StringT)
		defer h.Close(ctx)
		var results []string
		for _, input := range inputs {
			h.Step(ctx, 100, telem.NewSeriesV(input))
			if out, ok := h.Flush(); ok {
				results = append(results, readAll[string](out, 200)...)
			}
		}
		return results
	}

	DescribeTable(
		"Should run each operation",
		func(ctx SpecContext, body, expected string) {
			Expect(run(ctx, body, "v")).To(Equal([]string{expected}))
		},
		Entry("a literal", `return join(["a", "", "日本"])`, "a;;日本;"),
		Entry("a channel value in a literal", `return join([x, v])`, "v;v;"),
		Entry("an empty literal that a write types", `s := []
			s = ["a"]
			return join(s)`, "a;"),
		Entry("a read", `s := ["a", "b"]
			return s[1] + s[-2]`, "ba"),
		Entry("a read of a call", `return pair()[1]`, "h"),
		Entry("a write", `s := ["a", "b", "c"]
			s[0] = "long"
			s[-1] = ""
			return join(s)`, "long;b;;"),
		Entry("a compound write", `s := ["a", "b"]
			s[1] += "c"
			return join(s)`, "a;bc;"),
		Entry("a slice", `s := ["a", "bb", "ccc"]
			return join(s[1:]) + join(s[:-1]) + join(s[1:2])`, "bb;ccc;a;bb;bb;"),
		Entry("a slice that does not share samples", `s := ["a", "b"]
			t := s[:]
			t[0] = "c"
			return join(s)`, "a;b;"),
		Entry("a loop with an index", `r := ""
			for i, e := ["a", "b"] { r = r + f"{i}{e}" }
			return r`, "0a1b"),
		Entry("len", `s := ["a", "", "c"]
			return f"{len(s)}"`, "3"),
		Entry("a placeholder of an element", `s := ["a", "b"]
			return f"<{s[1]}>"`, "<b>"),
		Entry("== of a series", `m := ["a", "b"] == ["a", "c"]
			return f"{m[0]} {m[1]}"`, "true false"),
		Entry("!= of a series", `m := ["a", "b"] != ["a", "c"]
			return f"{m[0]} {m[1]}"`, "false true"),
		Entry("== of a scalar", `m := ["a", "b"] == "a"
			return f"{m[0]} {m[1]}"`, "true false"),
		Entry("!= of a scalar on the left", `m := "a" != ["a", "b"]
			return f"{m[0]} {m[1]}"`, "false true"),
		Entry(
			"+ of series and scalars",
			`return join("<" + ["a", "b"] + ["1", "2"] + ">")`,
			"<a1>;<b2>;",
		),
		Entry("+= of a series", `s := ["a", "b"]
			s += ["c", "d"]
			return join(s)`, "ac;bd;"),
		Entry("+= of a scalar", `s := ["a", "b"]
			s += "c"
			return join(s)`, "ac;bc;"),
	)

	DescribeTable("Should keep a stateful series",
		func(ctx SpecContext, body string, expected ...string) {
			Expect(run(ctx, body, "1", "2", "3")).To(Equal(expected))
		},
		Entry("through element writes", `s series str $= ["a", "b"]
			s[0] = s[0] + v
			return join(s)`, "a1;b;", "a12;b;", "a123;b;"),
		Entry("through compound element writes", `s series str $= ["a", "b"]
			s[-1] += v
			return join(s)`, "a;b1;", "a;b12;", "a;b123;"),
		Entry("through assignments", `s series str $= []
			before := join(s)
			s = [v]
			return before`, "", "1;", "2;"),
		Entry("through +=", `s series str $= ["a"]
			s += v
			return join(s)`, "a1;", "a12;", "a123;"),
	)

	DescribeTable("Should end the cycle of the node",
		func(ctx SpecContext, body string) {
			Expect(run(ctx, body, "v")).To(BeEmpty())
		},
		Entry("for a read out of bounds", `s := ["a"]
			return s[1]`),
		Entry("for a write out of bounds", `s := ["a"]
			s[-2] = "b"
			return s[0]`),
		Entry("for + of different lengths", `s := ["c"]
			return join(["a", "b"] + s)`),
		Entry("for == of different lengths", `s := ["c"]
			m := ["a", "b"] == s
			return f"{m[0]}"`),
	)
})
