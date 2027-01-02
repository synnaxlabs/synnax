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

var _ = Describe("Reference", func() {
	// edited returns src with its last reference changed by edit.
	edited := func(
		src string,
		edit func(text.Reference) (text.Edit, bool),
	) string {
		GinkgoHelper()
		refs := text.References(src, parser.Config{})
		return text.Rewrite(src, []text.Edit{MustBeOK(edit(refs[len(refs)-1]))})
	}

	DescribeTable("Edit",
		func(src, path, want string) {
			Expect(edited(src, func(r text.Reference) (text.Edit, bool) {
				return r.Edit(path, func(s string) bool { return s == "local" })
			})).To(Equal(want))
		},
		Entry("a bare name", "x := pt", "rig.pt", "x := rig.pt"),
		Entry("a path that needs quotes", "x := pt", "rig.pt 1", "x := 'rig.pt 1'"),
		Entry("a path that another symbol takes", "x := pt", "local", "x := 'local'"),
		Entry("a quoted name", "x := 'pt 1'", "pt", "x := 'pt'"),
	)

	DescribeTable("Replace",
		func(src, want string) {
			Expect(edited(src, func(r text.Reference) (text.Edit, bool) {
				return r.Replace("time.of(pt)")
			})).To(Equal(want))
		},
		Entry("a name", "x := clock", "x := time.of(pt)"),
		Entry("a quoted path", "x := 'rig.clock 1'", "x := time.of(pt)"),
		Entry("a name in a placeholder", `x := f"{clock}"`, `x := f"{time.of(pt)}"`),
	)

	It("Should refuse text that a raw format string cannot hold", func() {
		refs := text.References("x := fr\"{clock}\"", parser.Config{})
		_, ok := refs[len(refs)-1].Replace(`f("a")`)
		Expect(ok).To(BeFalse())
	})
})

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
		Entry("no part of a composed unit", "func f(a f64 kg*m^2/s) {}", "a"),
		Entry("names after a composed unit", "x := f64 m/s(pt) * s / m", "x", "pt", "s",
			"m"),
		Entry("names in a product of numbers", "x := a * 2 * s", "x", "a", "s"),
		Entry("no name of a named input value", "pt -> wait(duration=2s, b=c)", "pt",
			"c"),
		Entry("no key of a routing table", "pt -> {high: a, low: b.c}", "pt", "a",
			"b.c"),
		Entry("a channel that a stage assigns after a comma",
			"sequence s { stage a { x = 1, pt = 0 } }", "s", "a", "x", "pt"),
		Entry("no name of a named input value in a stage",
			"sequence s { stage a { x = 1, pt -> wait(d=1s, b=c), y = 2 } }",
			"s", "a", "x", "pt", "c", "y"),
		Entry("no name in a comment", "// pt\nx := 1 /* stand.pt */", "x"),
		Entry("text that does not parse", "x := := stand.pt +", "x", "stand.pt"),
		Entry("quoted paths", "'pt-01' -> 'Stand A.pt'", "pt-01", "Stand A.pt"),
		Entry("a quoted path in a placeholder", `s := f"{'a}b:c'} {pt}"`,
			"s", "a}b:c", "pt"),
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

var _ = Describe("EditPaths", func() {
	const key = 7
	var resolver StaticResolver
	BeforeEach(func() {
		channel := func(name string) symbol.Symbol {
			return symbol.Symbol{
				Name: name,
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   key,
			}
		}
		resolver = StaticResolver{channel("pt"), channel("stand.pt")}
	})
	// scopes analyzes src and returns the scope at each line and column.
	scopes := func(
		ctx context.Context,
		src string,
	) func(line, column int) *symbol.Symbol {
		GinkgoHelper()
		inter, diag := text.Analyze(
			ctx,
			MustSucceed(text.Parse(text.Text{Raw: src})),
			NewRoot(resolver),
		)
		Expect(inter.Symbols).ToNot(BeNil(), diag.String())
		return func(line, column int) *symbol.Symbol {
			return symbol.ScopeAt(inter.Symbols, line, column)
		}
	}
	// rename gives the channel the bare name bare in the folder folder, and moves the
	// dead path stand.old to stand.new.
	rename := func(
		folder, bare string,
	) func(text.Reference, *symbol.Symbol) (string, bool) {
		return func(r text.Reference, ch *symbol.Symbol) (string, bool) {
			switch {
			case ch == nil:
				return "stand.new", r.Name.String() == "stand.old"
			case ch.ID != key:
				return "", false
			case r.Name.Tail == "":
				return bare, true
			}
			return folder + "." + bare, true
		}
	}
	edit := func(
		ctx context.Context,
		src string,
		to func(text.Reference, *symbol.Symbol) (string, bool),
	) (string, []string) {
		GinkgoHelper()
		edits, refused := MustSucceed2(text.EditPaths(
			ctx,
			src,
			parser.Config{},
			scopes(ctx, src),
			true,
			to,
		))
		if len(refused) == 0 {
			return text.Rewrite(src, edits), nil
		}
		names := make([]string, 0, len(refused))
		for _, r := range refused {
			names = append(names, r.Name.String())
		}
		return text.Rewrite(src, edits), names
	}

	It("Should give a bare and a dotted reference that bind the channel new text", func(
		ctx SpecContext,
	) {
		Expect(edit(
			ctx,
			"func f() f64 {\n    return pt + stand.pt\n}",
			rename("rig", "tc"),
		)).To(Equal("func f() f64 {\n    return tc + rig.tc\n}"))
	})

	It("Should give a reference that binds no symbol the new text that to gives", func(
		ctx SpecContext,
	) {
		Expect(edit(
			ctx,
			"func f() f64 {\n    return stand.old + stand.gone\n}",
			rename("rig", "tc"),
		)).To(Equal("func f() f64 {\n    return stand.new + stand.gone\n}"))
	})

	It("Should edit a channel that a stage assigns after a comma", func(
		ctx SpecContext,
	) {
		Expect(edit(
			ctx,
			"sequence s {\n    stage a {\n        stand.pt = 1, pt = 0\n    }\n}",
			rename("rig", "tc"),
		)).To(Equal(
			"sequence s {\n    stage a {\n        rig.tc = 1, tc = 0\n    }\n}",
		))
	})

	It("Should not edit a local variable named like the channel", func(
		ctx SpecContext,
	) {
		src := "func f() f64 {\n    pt := 1.0\n    return pt\n}"
		Expect(edit(ctx, src, rename("rig", "tc"))).To(Equal(src))
	})

	It("Should edit a name in a placeholder", func(ctx SpecContext) {
		Expect(edit(
			ctx,
			"func f() str {\n    return f\"{stand.pt:.2f} {pt}\"\n}",
			rename("rig", "tc"),
		)).To(Equal("func f() str {\n    return f\"{rig.tc:.2f} {tc}\"\n}"))
	})

	It(
		"Should quote a new path whose head an import alias holds with the member",
		func(
			ctx SpecContext,
		) {
			src := "import math\n\nfunc f() f64 {\n    return stand.pt + pt\n}"
			Expect(edit(ctx, src, rename("math", "inf"))).To(Equal(
				"import math\n\nfunc f() f64 {\n    return 'math.inf' + inf\n}",
			))
		},
	)

	It("Should quote a new bare name only where a variable takes it",
		func(ctx SpecContext) {
			src := "func f() f64 {\n    x := 1.0\n    return pt + x\n}\n" +
				"func g() f64 {\n    return pt\n}"
			Expect(edit(ctx, src, rename("stand", "x"))).To(Equal(
				"func f() f64 {\n    x := 1.0\n    return 'x' + x\n}\n" +
					"func g() f64 {\n    return x\n}",
			))
		},
	)

	It("Should quote a new path with a segment that is not one identifier", func(
		ctx SpecContext,
	) {
		Expect(edit(
			ctx,
			"func f() f64 {\n    return stand.pt\n}",
			rename("Stand A", "pt"),
		)).To(Equal("func f() f64 {\n    return 'Stand A.pt'\n}"))
	})

	It("Should keep the quotes of a quoted reference", func(ctx SpecContext) {
		Expect(edit(
			ctx,
			"func f() f64 {\n    pt := 1.0\n    return pt + 'pt' + 'stand.pt'\n}",
			func(r text.Reference, _ *symbol.Symbol) (string, bool) {
				return "rig." + r.Name.String(), true
			},
		)).To(Equal(
			"func f() f64 {\n    pt := 1.0\n    return pt + 'rig.pt' + 'rig.stand.pt'\n}",
		))
	})

	DescribeTable("Should escape a path for the format string around it",
		func(ctx SpecContext, literal, want string) {
			const before, after = "func f() str {\n    return ", "\n}"
			path := "a\"b`c\\d's"
			to := func(text.Reference, *symbol.Symbol) (string, bool) {
				return path, true
			}
			out, _ := edit(ctx, before+literal+after, to)
			Expect(out).To(Equal(before + want + after))
			refs := text.References(out, parser.Config{})
			Expect(refs[len(refs)-1].Name.String()).To(Equal(path))
		},
		Entry("one line", `f"{pt:.2f}"`, "f\"{'a\\\"b`c\\\\\\\\d\\\\'s':.2f}\""),
		Entry("several lines", "f`{pt}`", "f`{'a\"b\\`c\\\\\\\\d\\\\'s'}`"),
	)

	It("Should refuse a path with the quote of the raw string around it", func(
		ctx SpecContext,
	) {
		src := "func f() str {\n    return rf\"{pt}\" + rf`{pt}`\n}"
		out, refused := edit(
			ctx,
			src,
			func(text.Reference, *symbol.Symbol) (string, bool) { return `6" valve`, true },
		)
		Expect(refused).To(Equal([]string{"pt"}))
		Expect(out).To(Equal(
			"func f() str {\n    return rf\"{pt}\" + rf`{'6\" valve'}`\n}",
		))
	})

	It("Should edit text that does not parse by its tokens against the root alone",
		func(ctx SpecContext) {
			src := "func f() f64 {\n    len := 1.0\n    return pt + stand.pt +\n}"
			root := NewRoot(resolver)
			edits, refused := MustSucceed2(text.EditPaths(
				ctx,
				src,
				parser.Config{},
				func(int, int) *symbol.Symbol { return root },
				false,
				rename("rig", "len"),
			))
			Expect(refused).To(BeEmpty())
			Expect(text.Rewrite(src, edits)).To(Equal(
				"func f() f64 {\n    len := 1.0\n    return len + rig.len +\n}",
			))
		},
	)

	It("Should return the error of a lookup that fails", func(ctx SpecContext) {
		root := symbol.NewRoot(failingResolver{}, nil)
		Expect(text.EditPaths(
			ctx,
			"x := pt",
			parser.Config{},
			func(int, int) *symbol.Symbol { return root },
			false,
			rename("rig", "tc"),
		)).Error().To(MatchError(context.Canceled))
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
		Entry(
			"a variable in a stage of a sequence that a variable declares",
			"main := sequence {\n    stage a {\n        pt := 1.0\n"+
				"        x := pt\n    }\n}",
			4,
			13,
		),
		Entry(
			"a variable in a stage that a variable declares",
			"hold := stage {\n    pt := 1.0\n    x := pt\n}",
			3,
			9,
		),
		Entry(
			"a variable in a stage of a sequence in a sequence",
			"main := sequence {\n    inner := sequence {\n        stage a {\n"+
				"            pt := 1.0\n            x := pt\n        }\n    }\n}",
			5,
			17,
		),
		Entry(
			"a variable in a stage of a declared sequence",
			"sequence main() {\n    stage a {\n        pt := 1.0\n"+
				"        x := pt\n    }\n}",
			4,
			13,
		),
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
