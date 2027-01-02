// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var callChannels = StaticResolver{
	{Name: "x", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 1},
	{Name: "y", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 2},
	{Name: "z", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 3},
	{Name: "n", Kind: symbol.KindChannel, Type: types.Chan(types.I32()), ID: 4},
	{Name: "k", Kind: symbol.KindChannel, Type: types.Chan(types.Bool()), ID: 5},
	{Name: "u", Kind: symbol.KindChannel, Type: types.Chan(types.U8()), ID: 6},
}

var _ = Describe("Stored calls", func() {
	const (
		gtF64     = "\n\nfunc gt_f64(b f64) {a f64} bool {\n\treturn a > b\n}\n"
		newestF64 = "\n\nfunc newest_f64(c chan f64) (v f64) {\n\tif time.of(c) > 0 {" +
			"\n\t\tv = c\n\t}\n}\n"
		twoWay = "func split() {v f64} (high f64, low f64) {\n\tif v > 2.0 {\n\t\t" +
			"high = v\n\t} else {\n\t\tlow = v\n\t}\n}\n"
		forwardF64 = "\n\nfunc pass_f64() {v f64} (value f64) {\n\tvalue = v\n}"
		oneF64     = "\n\nfunc one_f64() {v f64} u8 {\n\treturn 1\n}\n"
	)

	replace := func(ctx SpecContext, raw string, module bool) text.StoredCalls {
		GinkgoHelper()
		parsed := MustSucceed(text.Parse(text.Text{Raw: raw}))
		return text.ReplaceStoredCalls(
			ctx, parsed, NewStoredRoot(callChannels), module, parser.Config{},
		)
	}

	DescribeTable(
		"Should write a call as equal text",
		func(ctx SpecContext, stored, want string, compared bool) {
			got := replace(ctx, stored, false)
			Expect(got).To(Equal(text.StoredCalls{Raw: want, Compares: compared}))
			_, diag := text.Analyze(
				ctx,
				MustSucceed(text.Parse(text.Text{Raw: got.Raw})),
				NewRoot(callChannels),
			)
			Expect(diag.Ok()).To(BeTrue(), diag.String())
		},
		Entry("a read with a named channel",
			"on(channel=x) -> y\n", "x -> y\n", false),
		Entry("a read with a channel by position", "on(x) -> y\n", "x -> y\n", false),
		Entry("a write", "x -> write(channel=y)\n", "x -> y\n", false),
		Entry(
			"a write with a channel by position",
			"x -> write(y)\n",
			"x -> y\n",
			false,
		),
		Entry("a comparison",
			"x -> gt(b=3.0) -> k\n", "x -> gt_f64(b=3.0) -> k"+gtF64, true),
		Entry("two calls of one comparison, with one function",
			"x -> gt(b=3.0) -> k\nz -> gt(b=5.0) -> k\n",
			"x -> gt_f64(b=3.0) -> k\nz -> gt_f64(b=5.0) -> k"+gtF64, true),
		Entry("a comparison of another type",
			"n -> ne(b=3) -> k\n",
			"n -> ne_i32(b=3) -> k\n\n"+
				"func ne_i32(b i32) {a i32} bool {\n\treturn a != b\n}\n", true),
		Entry("a comparison whose function name is taken",
			"func gt_f64() f64 {\n\treturn 1.0\n}\nx -> gt(b=3.0) -> k\n",
			"func gt_f64() f64 {\n\treturn 1.0\n}\nx -> gt_f64_1(b=3.0) -> k\n\n"+
				"func gt_f64_1(b f64) {a f64} bool {\n\treturn a > b\n}\n", true),
		Entry("calls in a stage of a sequence",
			"main := sequence {\n\tstage {\n\t\ton(channel=x) -> y\n"+
				"\t\tx -> gt(b=3.0) => next\n\t}\n}\nu => main\n",
			"main := sequence {\n\tstage {\n\t\tx -> y\n"+
				"\t\tx -> gt_f64(b=3.0) => next\n\t}\n}\nu => main"+gtF64, true),
	)

	DescribeTable(
		"Should write a call with no equal text as the closest form",
		func(ctx SpecContext, stored string, want text.StoredCalls) {
			got := replace(ctx, stored, false)
			Expect(got).To(Equal(want))
			_, diag := text.Analyze(
				ctx,
				MustSucceed(text.Parse(text.Text{Raw: got.Raw})),
				NewRoot(callChannels),
			)
			Expect(diag.Ok()).To(BeTrue(), diag.String())
		},
		Entry("a read that another node starts",
			"z -> on(channel=x) -> y\n", text.StoredCalls{
				Raw:    "import time\n\nz -> newest_f64(c=x) -> y" + newestF64,
				Newest: []string{"x"},
			}),
		Entry("a read that a transition starts",
			"z => on(x) -> y\n", text.StoredCalls{
				Raw:    "import time\n\nz => newest_f64(c=x) -> y" + newestF64,
				Newest: []string{"x"},
			}),
		Entry("a read between a node and a write",
			"z -> on(channel=x) -> write(channel=y)\n", text.StoredCalls{
				Raw:    "import time\n\nz -> newest_f64(c=x) -> y" + newestF64,
				Newest: []string{"x"},
			}),
		Entry("a write that feeds another node",
			"x -> write(channel=y) -> u\n", text.StoredCalls{
				Raw: "x -> pass_f64() -> {value: y, value: one_f64() -> u}" +
					forwardF64 + oneF64,
				Counts: []string{"y"},
			}),
		Entry("two writes that feed a node, with one function",
			"x -> write(y) -> u\nz -> write(y) -> u\n", text.StoredCalls{
				Raw: "x -> pass_f64() -> {value: y, value: one_f64() -> u}\n" +
					"z -> pass_f64() -> {value: y, value: one_f64() -> u}" +
					forwardF64 + oneF64,
				Counts: []string{"y"},
			}),
		Entry("a write between two writes",
			"x -> write(channel=y) -> write(channel=u)\n", text.StoredCalls{
				Raw: "x -> pass_f64() -> {value: y, value: one_f64() -> u}" +
					forwardF64 + oneF64,
				Counts: []string{"y"},
			}),
		Entry("a write after a function with a named output",
			"func f() {v f64} (half f64) {\n\thalf = v / 2.0\n}\n"+
				"x -> f() -> write(channel=y) -> u\n", text.StoredCalls{
				Raw: "func f() {v f64} (half f64) {\n\thalf = v / 2.0\n}\n" +
					"x -> f() -> {half: y, half: one_f64() -> u}" + oneF64,
				Counts: []string{"y"},
			}),
		Entry("a write at the start of a table entry",
			twoWay+"x -> split() -> {high: write(channel=y) -> u, low: z}\n",
			text.StoredCalls{
				Raw: twoWay + "x -> split() -> {high: y, high: one_f64() -> u, low: z}" +
					oneF64,
				Counts: []string{"y"},
			}),
		Entry("a write before a transition",
			"sequence run() {\n\tstage {\n\t\tx -> write(channel=y) => next\n\t}\n"+
				"\tstage {\n\t\t1 -> u\n\t}\n}\nu => run()\n", text.StoredCalls{
				Raw: "sequence run() {\n\tstage {\n\t\tx -> pass_f64() -> {value: y, " +
					"value: one_f64() => next}\n\t}\n\tstage {\n\t\t1 -> u\n\t}\n}\n" +
					"u => run()" + forwardF64 + oneF64,
				Counts: []string{"y"},
			}),
		Entry("a read in a program that imports time by another name",
			"import time as clock\nz -> on(channel=x) -> y\n", text.StoredCalls{
				Raw: "import time as clock\nz -> newest_f64(c=x) -> y" +
					strings.ReplaceAll(newestF64, "time.of", "clock.of"),
				Newest: []string{"x"},
			}),
		Entry("a read in a program that uses the name time",
			"func time() f64 {\n\treturn 1.0\n}\nz -> on(channel=x) -> y\n",
			text.StoredCalls{
				Raw: "import time as time_1\n\nfunc time() f64 {\n\treturn 1.0\n}\n" +
					"z -> newest_f64(c=x) -> y" +
					strings.ReplaceAll(newestF64, "time.of", "time_1.of"),
				Newest: []string{"x"},
			}),
		Entry("two reads of one channel",
			"z -> on(channel=x) -> y\nu -> on(channel=x) -> y\n", text.StoredCalls{
				Raw: "import time\n\nz -> newest_f64(c=x) -> y\n" +
					"u -> newest_f64(c=x) -> y" + newestF64,
				Newest: []string{"x"},
			}),
		Entry("a read of a channel that a sequence takes",
			"sequence run(c chan f64) {\n\tstage {\n\t\tz -> on(channel=c) -> y\n"+
				"\t}\n}\nu => run(c=x)\n", text.StoredCalls{
				Raw: "import time\n\nsequence run(c chan f64) {\n\tstage {\n\t\tz -> newest_f64(c=c) " +
					"-> y\n\t}\n}\nu => run(c=x)" + newestF64,
				Newest: []string{"c"},
			}),
	)

	DescribeTable(
		"Should keep",
		func(ctx SpecContext, stored string, kept []string) {
			Expect(replace(ctx, stored, false)).
				To(Equal(text.StoredCalls{Raw: stored, Kept: kept}))
		},
		Entry("a function that the program declares",
			"func gt(b f64) {a f64} bool {\n\treturn a > b\n}\nx -> gt(b=3.0) -> k\n",
			nil),
		Entry("a channel name", "x -> y\n", nil),
		Entry("a comparison whose input has no type",
			"gone -> gt(b=3.0) -> k\n", []string{"gt"}),
		Entry("a read of nothing", "on() -> y\n", []string{"on"}),
		Entry("a read of no channel that another node starts",
			"z -> on(channel=gone) -> gone\n", []string{"on"}),
		Entry("a write to no channel that feeds another node",
			"gone -> write(channel=gone) -> u\n", []string{"write"}),
	)

	DescribeTable(
		"Should keep a write where the flow cannot split, and name its channel",
		func(ctx SpecContext, stored string) {
			Expect(replace(ctx, stored, false)).
				To(Equal(text.StoredCalls{Raw: stored, Unsplit: []string{"y"}}))
		},
		Entry("before a table", "x -> write(channel=y) -> {output: u}\n"),
		Entry("after a node in a table entry",
			twoWay+"x -> split() -> {high: split() -> write(channel=y) -> u}\n"),
	)

	It("Should keep a second write in the middle of one flow", func(ctx SpecContext) {
		Expect(replace(
			ctx, "x -> write(channel=y) -> write(channel=u) -> u\n", false,
		)).To(Equal(text.StoredCalls{
			Raw: "x -> pass_f64() -> {value: y, " +
				"value: one_f64() -> write(channel=u) -> u}" + forwardF64 + oneF64,
			Counts:  []string{"y"},
			Unsplit: []string{"u"},
		}))
	})

	It("Should write a comparison before a channel that does not exist", func(
		ctx SpecContext,
	) {
		Expect(replace(ctx, "x -> gt(b=3.0) -> gone\n", false)).To(Equal(
			text.StoredCalls{Raw: "x -> gt_f64(b=3.0) -> gone" + gtF64, Compares: true},
		))
	})

	It("Should write the calls of a module", func(ctx SpecContext) {
		Expect(replace(ctx,
			"sequence run() {\n\tstage {\n\t\ton(channel=x) -> y\n\t}\n}\n", true,
		)).To(Equal(text.StoredCalls{
			Raw: "sequence run() {\n\tstage {\n\t\tx -> y\n\t}\n}\n",
		}))
	})

	DescribeTable("Should refuse a call in new text and say what to write",
		func(ctx SpecContext, raw, name, hint string) {
			_, diag := text.Analyze(
				ctx,
				MustSucceed(text.Parse(text.Text{Raw: raw})),
				NewRoot(callChannels),
			)
			Expect(diag.Errors()).To(ContainElement(SatisfyAll(
				HaveField("Message", ContainSubstring("undefined symbol: "+name)),
				HaveField("Notes", ContainElement(
					HaveField("Message", ContainSubstring(hint)),
				)),
			)))
		},
		Entry("on", "on(channel=x) -> y", "on",
			"write the name of the channel at the start of the flow"),
		Entry("write", "x -> write(channel=y)", "write",
			"write the name of the channel at the end of the flow"),
		Entry("gt", "x -> gt(b=3.0) -> k", "gt", ">"),
		Entry("ge", "x -> ge(b=3.0) -> k", "ge", ">="),
		Entry("lt", "x -> lt(b=3.0) -> k", "lt", "<"),
		Entry("le", "x -> le(b=3.0) -> k", "le", "<="),
		Entry("eq", "x -> eq(b=3.0) -> k", "eq", "=="),
		Entry("ne", "x -> ne(b=3.0) -> k", "ne", "!="),
	)
})
