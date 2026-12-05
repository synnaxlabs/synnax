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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

// failingResolver fails every lookup with context.Canceled.
type failingResolver struct{}

func (failingResolver) Resolve(context.Context, string) (*symbol.Symbol, error) {
	return nil, context.Canceled
}

func (failingResolver) ResolveKey(context.Context, uint32) (*symbol.Symbol, error) {
	return nil, context.Canceled
}

func (failingResolver) Search(context.Context, string) ([]*symbol.Symbol, error) {
	return nil, context.Canceled
}

var _ = Describe("References", func() {
	// names returns the name of each reference of src.
	names := func(src string) []string {
		refs := text.References(src, parser.Config{})
		out := make([]string, 0, len(refs))
		for _, r := range refs {
			out = append(out, r.Name.String())
		}
		return out
	}

	DescribeTable("Should find the names that can name a channel",
		func(src string, want ...string) {
			Expect(names(src)).To(Equal(want))
		},
		Entry("bare and dotted names", "x := pt + stand.sensors.pt_01",
			"x", "pt", "stand.sensors.pt_01"),
		Entry("a name in a placeholder", "s := f\"{stand.pt} and {pt}\"",
			"s", "stand.pt", "pt"),
		Entry("no module name of an import", "import math\nx := math.inf",
			"x", "math.inf"),
		Entry("no callee", "y := math.avg(x) + f(pt)", "y", "x", "pt"),
		Entry("no unit after a number", "x := 5ms + 2.5s", "x"),
		Entry("no unit after a type", "func f(a f64 ms) {}", "a"),
		Entry("no name of a named input value", "pt -> wait(duration=2s, b=c)", "pt",
			"c"),
		Entry("no key of a routing table", "pt -> {high: a, low: b.c}", "pt", "a",
			"b.c"),
		Entry("no name in a comment", "// pt\nx := 1 /* stand.pt */", "x"),
		Entry("text that does not parse", "x := := stand.pt +", "x", "stand.pt"),
	)

	It("Should give each reference its span, line, and column in runes", func() {
		src := "s := \"é\"\ny := f\"é{stand.pt}\" + pt"
		refs := text.References(src, parser.Config{})
		Expect(refs).To(HaveLen(4))
		runes := []rune(src)
		for _, r := range refs {
			Expect(string(runes[r.Start:r.End])).To(Equal(r.Name.String()))
		}
		Expect(refs[2]).To(SatisfyAll(
			HaveField("Line", 2),
			HaveField("Column", 9),
		))
		Expect(refs[3]).To(SatisfyAll(
			HaveField("Line", 2),
			HaveField("Column", 22),
		))
	})

	It("Should keep the dashed names that the config lexes", func() {
		refs := text.References(
			"x := stand-b.pt",
			parser.Config{AllowDashedNames: true},
		)
		Expect(refs[1].Name.String()).To(Equal("stand-b.pt"))
	})
})

var _ = Describe("Bind", func() {
	const key = 7
	resolver := StaticResolver{{
		Name: "pt",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F64()),
		ID:   key,
	}, {
		Name: "math.inf",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F64()),
		ID:   key + 1,
	}}
	// scopeAt analyzes src and returns the scope at line, counted from 1, and column.
	scopeAt := func(ctx context.Context, src string, line, column int) *symbol.Symbol {
		GinkgoHelper()
		inter, diag := text.Analyze(
			ctx,
			MustSucceed(text.Parse(text.Text{Raw: src})),
			NewRoot(resolver),
		)
		Expect(inter.Symbols).ToNot(BeNil(), diag.String())
		return symbol.ScopeAt(inter.Symbols, line, column)
	}
	pt := parser.Name{Head: "pt"}

	It("Should bind a name to the channel that Arc reads it as", func(ctx SpecContext) {
		scope := scopeAt(ctx, "func a() f64 {\n    return pt\n}", 2, 11)
		ch, ok := MustSucceed2(text.Bind(ctx, scope, pt))
		Expect(ok).To(BeTrue())
		Expect(ch.ID).To(BeEquivalentTo(key))
	})

	It("Should bind nothing to a name that no symbol takes", func(ctx SpecContext) {
		scope := scopeAt(ctx, "func a() f64 {\n    return pt\n}", 2, 11)
		ch, ok := MustSucceed2(text.Bind(ctx, scope, parser.Name{Head: "other"}))
		Expect(ok).To(BeTrue())
		Expect(ch).To(BeNil())
	})

	DescribeTable(
		"Should not bind a name that a symbol other than a channel takes",
		func(ctx SpecContext, src string, line, column int) {
			ch, ok := MustSucceed2(text.Bind(ctx, scopeAt(ctx, src, line, column), pt))
			Expect(ok).To(BeFalse())
			Expect(ch).To(BeNil())
		},
		Entry(
			"a local variable",
			"func a() f64 {\n    pt := 1.0\n    return pt\n}",
			3,
			11,
		),
		Entry("a parameter", "func a(pt f64) f64 {\n    return pt\n}", 2, 11),
	)

	It("Should not bind a name at which Arc reports another error", func(
		ctx SpecContext,
	) {
		src := "import math\n\nfunc a() f64 {\n    return math.inf\n}"
		ch, ok := MustSucceed2(text.Bind(
			ctx,
			scopeAt(ctx, src, 4, 11),
			parser.Name{Head: "math", Tail: "inf"},
		))
		Expect(ok).To(BeFalse())
		Expect(ch).To(BeNil())
	})

	It("Should return the error of a lookup that fails", func(ctx SpecContext) {
		Expect(text.Bind(ctx, NewRoot(failingResolver{}), pt)).
			Error().To(MatchError(context.Canceled))
	})
})
