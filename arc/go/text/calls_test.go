// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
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
	const gtF64 = "\n\nfunc gt_f64(b f64) {a f64} bool {\n\treturn a > b\n}\n"

	replace := func(ctx SpecContext, raw string, module bool) text.StoredCalls {
		GinkgoHelper()
		parsed, _ := text.Parse(text.Text{Raw: raw})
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
		"Should keep",
		func(ctx SpecContext, stored string, kept ...string) {
			Expect(replace(ctx, stored, false)).
				To(Equal(text.StoredCalls{Raw: stored, Kept: kept}))
		},
		Entry("a function that the program declares",
			"func gt(b f64) {a f64} bool {\n\treturn a > b\n}\nx -> gt(b=3.0) -> k\n"),
		Entry("a channel name", "x -> y\n"),
		Entry("a comparison whose input has no type", "gone -> gt(b=3.0) -> k\n"),
		Entry("a read that another node feeds", "z -> on(channel=x) -> y\n", "on"),
		Entry(
			"a write that feeds another node",
			"x -> write(channel=y) -> u\n",
			"write",
		),
	)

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
