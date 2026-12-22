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
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("EarlyUses", func() {
	f64 := func(name string) v1.TextChannel {
		return v1.TextChannel{Name: name, DataType: telem.Float64T}
	}
	uses := v1.EarlyUses{
		Names: v1.PathNames(
			map[v1.Key]v1.TextChannel{
				1: f64("pt"), 2: f64("out"), 3: f64("flow"), 4: f64("pt"),
			},
			map[v1.Key]string{3: "plant.flow", 4: "plant.pt"},
		),
		Ambient: stl.NewSymbols(),
	}
	program := func(text string) v1.Source {
		return v1.Source{Text: text, Form: v1.FormProgram}
	}

	DescribeTable("Should quote the channel of an alias",
		func(ctx SpecContext, src, expected string) {
			res := MustSucceed(uses.Rewrite(ctx, program(src)))
			Expect(res.Text).To(Equal(expected))
			Expect(res.References).To(ConsistOf(SatisfyAll(
				HaveField("Name", "pt"),
				HaveField("Kept", false),
			)))
		},
		Entry("at the top level",
			"y := pt\npt := 2.0\ny -> out", "y := 'pt'\npt := 2.0\ny -> out"),
		Entry("in the declaration of a variable of its name",
			"pt := pt\npt -> out", "pt := 'pt'\npt -> out"),
		Entry("in a stage of a variable that declares its sequence",
			"main := sequence {\n\tstage a {\n\t\ty := pt\n\t\tpt := 2.0\n"+
				"\t\ty -> out\n\t}\n}",
			"main := sequence {\n\tstage a {\n\t\ty := 'pt'\n\t\tpt := 2.0\n"+
				"\t\ty -> out\n\t}\n}"),
		Entry("in a stage",
			"sequence main() {\n\tstage a {\n\t\ty := pt\n\t\tpt := 2.0\n"+
				"\t\ty -> out\n\t}\n}",
			"sequence main() {\n\tstage a {\n\t\ty := 'pt'\n\t\tpt := 2.0\n"+
				"\t\ty -> out\n\t}\n}"),
	)

	DescribeTable("Should keep the text of any other early use, and return the use",
		func(ctx SpecContext, src v1.Source, line, column int) {
			res := MustSucceed(uses.Rewrite(ctx, src))
			Expect(res.Text).To(Equal(src.Text))
			Expect(res.References).To(ConsistOf(v1.Reference{
				Name:     "pt",
				NewName:  "pt",
				Line:     line,
				Column:   column,
				Binding:  symbol.KindChannel,
				Bound:    true,
				Captured: true,
				Kept:     true,
			}))
		},
		Entry("a flow that starts with the name",
			program("pt -> out\npt := 2.0"), 1, 0),
		Entry("a flow that ends with the name",
			program("1.0 -> pt\npt := 2.0"), 1, 7),
		Entry("an expression at the top level",
			program("y := pt * 2.0\npt := 2.0\ny -> out"), 1, 5),
		Entry("the declaration itself at the top level",
			program("pt := pt * 2.0\npt -> out"), 1, 6),
		Entry("an argument of a node",
			program("func f(a f64) f64 {\n\treturn a\n}\n"+
				"out -> f(pt * 1.0) -> out\npt := 2.0"), 4, 9),
		Entry("a flow in a stage", program("sequence main() {\n\tstage a {\n"+
			"\t\tpt -> out\n\t\tpt := 2.0\n\t}\n}"), 3, 2),
		Entry("an expression in a stage", program("sequence main() {\n\tstage a {\n"+
			"\t\tpt * 2.0 -> out\n\t\tpt := 2.0\n\t}\n}"), 3, 2),
		Entry("an expression in a stage of a variable that declares its sequence",
			program("main := sequence {\n\tstage a {\n"+
				"\t\tpt * 2.0 -> out\n\t\tpt := 2.0\n\t}\n}"), 3, 2),
		Entry("a variable in a stage that reads its own name",
			program("sequence main() {\n\tstage a {\n"+
				"\t\tpt := pt * 2.0\n\t\tpt -> out\n\t}\n}"), 3, 8),
		Entry("a transition condition in a stage",
			program("sequence main() {\n\tstage a {\n\t\tpt > 1.0 => b\n"+
				"\t\tpt := 2.0\n\t}\n\tstage b {\n\t}\n}"), 3, 2),
		Entry("an alias in a function",
			program("func f() f64 {\n\ty := pt\n\tpt := 2.0\n\treturn y\n}"), 2, 6),
		Entry("a write in a function",
			program("func f() {\n\tpt = 5.0\n\tpt := 2.0\n}"), 2, 1),
		Entry("the declaration itself",
			program("func f() f64 {\n\tpt := pt * 2.0\n\treturn pt\n}"), 2, 7),
		Entry("a placeholder",
			program("func f() str {\n\ty := f\"{pt}\"\n\tpt := 2.0\n\treturn y\n}"),
			2, 9),
		Entry("a function above a top-level variable",
			program("func f() f64 {\n\treturn pt * 2.0\n}\npt := 2.0"), 2, 8),
		Entry("a calculation", v1.Source{
			Text: "y := pt * 1\npt := y\nreturn y + pt",
			Form: v1.FormCalculation,
		}, 1, 5),
		Entry("the function of a graph", v1.Source{
			Text:     "{\n\ty := pt * 2.0\n\tpt := 2.0\n\treturn y\n}",
			Form:     v1.FormBody,
			Function: "scale",
			Outputs:  types.Params{{Name: "output", Type: types.F64()}},
		}, 2, 6),
	)

	DescribeTable("Should leave", func(ctx SpecContext, src string, parsed bool) {
		Expect(uses.Rewrite(ctx, program(src))).
			To(Equal(v1.Result{Text: src, Parsed: parsed}))
	},
		Entry("a quoted name", "y := 'pt'\npt := 2.0\ny -> out", true),
		Entry("the path of a channel in a folder",
			"y := plant.pt\npt := 2.0\ny -> out", true),
		Entry("a use below the declaration", "pt := 2.0\npt -> out", true),
		Entry("a name that only a channel in a folder holds",
			"y := flow * 2.0\nflow := 2.0", true),
		Entry("a use above a nested block that declares the name",
			"func f() f64 {\n\ty := pt * 2.0\n\tif y < 1.0 {\n\t\tpt := 2.0\n"+
				"\t\ty = pt\n\t}\n\treturn y\n}", true),
		Entry("a text that does not parse", "y := := pt\npt := 2.0", false),
	)

	It("Should leave each use of the name of a kept channel in a folder", func(
		ctx SpecContext,
	) {
		kept := uses
		kept.Kept = []v1.Key{4}
		src := "y := pt\npt -> out\npt := 2.0\ny -> out"
		Expect(kept.Rewrite(ctx, program(src))).
			To(Equal(v1.Result{Text: src, Parsed: true}))
	})

	DescribeTable("Should quote an alias of a channel that Kept also holds",
		func(ctx SpecContext, keys ...v1.Key) {
			kept := uses
			kept.Kept = keys
			res := MustSucceed(kept.Rewrite(ctx, program("y := pt\npt := 2.0")))
			Expect(res.Text).To(Equal("y := 'pt'\npt := 2.0"))
		},
		Entry("alone", v1.Key(1)),
		Entry("beside a channel of the name in a folder", v1.Key(4), v1.Key(1)),
		Entry("beside a channel of another name in a folder", v1.Key(1), v1.Key(3)),
	)

	It("Should return each use in order, and quote only the alias", func(
		ctx SpecContext,
	) {
		res := MustSucceed(uses.Rewrite(
			ctx,
			program("y := pt\npt -> out\npt := 2.0\ny -> out"),
		))
		Expect(res.Text).To(Equal("y := 'pt'\npt -> out\npt := 2.0\ny -> out"))
		Expect(res.References).To(HaveExactElements(
			SatisfyAll(HaveField("Line", 1), HaveField("Kept", false)),
			SatisfyAll(HaveField("Line", 2), HaveField("Kept", true)),
		))
	})

	It("Should rewrite each text of a holder", func(ctx SpecContext) {
		results := MustSucceed(uses.RewriteAll(ctx, []v1.Source{
			program("y := pt\npt := 2.0"), program("pt -> out"),
		}))
		Expect(results).To(HaveExactElements(
			HaveField("Text", "y := 'pt'\npt := 2.0"),
			HaveField("Text", "pt -> out"),
		))
	})
})
