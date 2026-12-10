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
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/types"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Path rename", func() {
	pathRewriter := func(
		channels map[v1.Key]v1.TextChannel,
		paths map[v1.Key]string,
	) v1.Rewriter {
		return v1.Rewriter{
			Renames: v1.PathRename(channels, paths, parser.Config{}),
			Ambient: stl.NewSymbols(),
		}
	}
	f64 := func(name string) v1.TextChannel {
		return v1.TextChannel{Name: name, DataType: telem.Float64T}
	}
	calculation := func(text string) v1.Source {
		return v1.Source{Text: text, Form: v1.FormCalculation}
	}
	program := func(text string) v1.Source {
		return v1.Source{Text: text, Form: v1.FormProgram}
	}
	body := func(text string) v1.Source {
		return v1.Source{
			Text:     text,
			Form:     v1.FormBody,
			Function: "scale",
			Outputs:  types.Params{{Name: "output", Type: types.F64()}},
		}
	}

	Describe("Rewrite", func() {
		It("Should write the path of the channel in a folder that a name reads", func(
			ctx SpecContext,
		) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt")},
				map[v1.Key]string{1: "plant.pt"},
			)
			Expect(MustSucceed(w.Rewrite(ctx, calculation("return pt * 2"))).Text).
				To(Equal("return plant.pt * 2"))
		})

		It("Should bind a name to the channel with the highest key", func(
			ctx SpecContext,
		) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("pt")},
				map[v1.Key]string{1: "plant.pt", 2: "rig.pt"},
			)
			Expect(MustSucceed(w.Rewrite(ctx, calculation("return pt * 2"))).Text).
				To(Equal("return rig.pt * 2"))
		})

		It("Should leave a name that reads a channel that is not in a folder", func(
			ctx SpecContext,
		) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("pt")},
				map[v1.Key]string{1: "plant.pt"},
			)
			res := MustSucceed(w.Rewrite(ctx, calculation("return pt * 2")))
			Expect(res.Text).To(Equal("return pt * 2"))
			Expect(res.References).To(BeEmpty())
		})

		It("Should leave a name whose path has a segment that Arc cannot read", func(
			ctx SpecContext,
		) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt")},
				map[v1.Key]string{1: "Stand A.pt"},
			)
			res := MustSucceed(w.Rewrite(ctx, calculation("return pt * 2")))
			Expect(res.Text).To(Equal("return pt * 2"))
			Expect(res.References).To(BeEmpty())
		})

		DescribeTable(
			"Should keep a text whose path an imported module names as a member",
			func(ctx SpecContext, src v1.Source) {
				w := pathRewriter(
					map[v1.Key]v1.TextChannel{1: f64("inf")},
					map[v1.Key]string{1: "math.inf"},
				)
				res := MustSucceed(w.Rewrite(ctx, src))
				Expect(res.Text).To(Equal(src.Text))
				Expect(res.References).To(HaveLen(1))
				Expect(res.References[0].Kept).To(BeTrue())
				Expect(res.References[0].Captured).To(BeTrue())
				Expect(res.References[0].NewName).To(Equal("math.inf"))
			},
			Entry("a program", program("import math\nfunc f() f64 { return inf }")),
			Entry("a graph function body", body("{ return inf }")),
		)

		DescribeTable(
			"Should write a path whose first folder a symbol that the text declares "+
				"also names",
			func(ctx SpecContext, text, written string) {
				w := pathRewriter(
					map[v1.Key]v1.TextChannel{1: f64("pt")},
					map[v1.Key]string{1: "plant.pt"},
				)
				res := MustSucceed(w.Rewrite(ctx, program(text)))
				Expect(res.Text).To(Equal(written))
				Expect(res.References).To(ConsistOf(SatisfyAll(
					HaveField("Kept", false),
					HaveField("Captured", false),
				)))
			},
			Entry(
				"a variable",
				"func f() f64 {\n\tplant := 1.0\n\treturn pt + plant\n}",
				"func f() f64 {\n\tplant := 1.0\n\treturn plant.pt + plant\n}",
			),
			Entry(
				"a parameter",
				"func f(plant f64) f64 {\n\treturn pt + plant\n}",
				"func f(plant f64) f64 {\n\treturn plant.pt + plant\n}",
			),
			Entry(
				"a function",
				"func plant() f64 {\n\treturn 1.0\n}\nfunc f() f64 {\n\treturn pt\n}",
				"func plant() f64 {\n\treturn 1.0\n}\n"+
					"func f() f64 {\n\treturn plant.pt\n}",
			),
		)

		It("Should write each path that a text can take when it keeps another", func(
			ctx SpecContext,
		) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("inf"), 2: f64("pt")},
				map[v1.Key]string{1: "math.inf", 2: "plant.pt"},
			)
			res := MustSucceed(w.Rewrite(
				ctx,
				program("import math\nfunc f() f64 { return inf + pt }"),
			))
			Expect(
				res.Text,
			).To(Equal("import math\nfunc f() f64 { return inf + plant.pt }"))
			Expect(res.References).To(ConsistOf(
				SatisfyAll(HaveField("Name", "inf"), HaveField("Kept", true)),
				SatisfyAll(HaveField("Name", "pt"), HaveField("Kept", false)),
			))
		})

		It("Should keep a read that a later local of the name takes, and write each "+
			"other path", func(ctx SpecContext) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("ox")},
				map[v1.Key]string{1: "plant.pt", 2: "plant.ox"},
			)
			res := MustSucceed(w.Rewrite(
				ctx,
				calculation("y := pt * ox\npt := 2.0\nreturn y + pt"),
			))
			Expect(res.Text).To(Equal("y := pt * plant.ox\npt := 2.0\nreturn y + pt"))
			Expect(res.References).To(ContainElement(SatisfyAll(
				HaveField("Name", "pt"),
				HaveField("Line", 1),
				HaveField("Captured", true),
				HaveField("Kept", true),
			)))
		})
	})

	Describe("Bound and Path", func() {
		renames := v1.PathRename(
			map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("pt")},
			map[v1.Key]string{1: "plant.pt"},
			parser.Config{},
		)

		It("Should return the channel that a name reads", func() {
			Expect(MustBeOk(renames.Bound("pt"))).To(Equal(v1.Key(2)))
		})

		It("Should return false for a name that no channel holds", func() {
			_, ok := renames.Bound("ox")
			Expect(ok).To(BeFalse())
		})

		It("Should return the path of a channel in a folder", func() {
			Expect(MustBeOk(renames.Path(1))).To(Equal("plant.pt"))
		})

		It("Should return false for a channel that is not in a folder", func() {
			_, ok := renames.Path(2)
			Expect(ok).To(BeFalse())
		})
	})

	Describe("Held", func() {
		w := pathRewriter(
			map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("out")},
			map[v1.Key]string{1: "plant.pt", 2: "plant.out"},
		)
		held := func(ctx SpecContext, src v1.Source) ([]v1.Key, []v1.Key) {
			GinkgoHelper()
			return MustSucceed2(w.Held(ctx, src, MustSucceed(w.Rewrite(ctx, src))))
		}

		It("Should list no channel whose path the rewrite wrote", func(
			ctx SpecContext,
		) {
			reads, writes := held(ctx, program(
				"func pass() {v f64} f64 { return v }\n"+
					"func copy() { out = pt }\n"+
					"pt -> pass() -> out",
			))
			Expect(reads).To(BeEmpty())
			Expect(writes).To(BeEmpty())
		})

		DescribeTable(
			"Should list the channels that a text still reads and writes by a bare "+
				"name",
			func(ctx SpecContext, src v1.Source, reads, writes []v1.Key) {
				w := pathRewriter(
					map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("out")},
					map[v1.Key]string{1: "plant.pt", 2: "Stand A.out"},
				)
				r, wr := MustSucceed2(
					w.Held(ctx, src, MustSucceed(w.Rewrite(ctx, src))),
				)
				Expect(r).To(Equal(reads))
				Expect(wr).To(Equal(writes))
			},
			Entry(
				"of the nodes and functions of a program",
				program("func copy() { out = pt }\npt -> copy()"),
				nil,
				[]v1.Key{2},
			),
			Entry(
				"of the functions of a module",
				v1.Source{Text: "export func copy() { out = pt }", Form: v1.FormModule},
				nil,
				[]v1.Key{2},
			),
			Entry("of a graph function body", body("{ return out }"), []v1.Key{2}, nil),
			Entry(
				"of the expression of a calculation",
				calculation("return out"),
				[]v1.Key{2},
				nil,
			),
		)

		It("Should list as reads the channels in a folder whose path Arc cannot read, "+
			"of a text that does not analyze", func(ctx SpecContext) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("out")},
				map[v1.Key]string{1: "Stand A.pt", 2: "Stand A.out"},
			)
			src := program("func copy() { out = pt }\npt -> missing() -> out")
			reads, writes := MustSucceed2(
				w.Held(ctx, src, MustSucceed(w.Rewrite(ctx, src))),
			)
			Expect(reads).To(Equal([]v1.Key{1, 2}))
			Expect(writes).To(BeEmpty())
		})

		It("Should list no channel of a text that does not parse", func(
			ctx SpecContext,
		) {
			reads, writes := held(ctx, program("func {"))
			Expect(reads).To(BeEmpty())
			Expect(writes).To(BeEmpty())
		})

		It("Should list as reads the channels that the kept references of a text "+
			"that does not parse bind", func(ctx SpecContext) {
			reads, writes := held(ctx, program("func f() f64 { return pt"))
			Expect(reads).To(Equal([]v1.Key{1}))
			Expect(writes).To(BeEmpty())
		})

		It("Should list only the channels in folders that the text still reads by "+
			"a bare name", func(ctx SpecContext) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{
					1: f64("inf"),
					2: f64("pt"),
					3: f64("ox"),
					4: f64("top"),
				},
				map[v1.Key]string{1: "math.inf", 2: "plant.pt", 3: "Stand A.ox"},
			)
			src := program("import math\nfunc f() f64 { return inf + pt + ox + top }")
			reads, writes := MustSucceed2(
				w.Held(ctx, src, MustSucceed(w.Rewrite(ctx, src))),
			)
			Expect(reads).To(Equal([]v1.Key{1, 3}))
			Expect(writes).To(BeEmpty())
		})
	})

	Describe("Channels", func() {
		w := pathRewriter(
			map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("out"), 3: f64("top")},
			map[v1.Key]string{1: "plant.pt", 2: "Stand A.out"},
		)

		DescribeTable("Should return the channels that a text reads and writes",
			func(ctx SpecContext, src v1.Source, reads, writes []v1.Key) {
				r, wr, analyzed, err := w.Channels(ctx, src)
				Expect(err).ToNot(HaveOccurred())
				Expect(analyzed).To(BeTrue())
				Expect(r).To(Equal(reads))
				Expect(wr).To(Equal(writes))
			},
			Entry(
				"of the nodes and functions of a program",
				program("func copy() { out = pt + top }\npt -> copy()"),
				[]v1.Key{1, 3},
				[]v1.Key{2},
			),
			Entry(
				"of the expression of a calculation",
				calculation("return pt * top"),
				[]v1.Key{1, 3},
				[]v1.Key{},
			),
		)

		DescribeTable("Should report false for a text that does not analyze",
			func(ctx SpecContext, src v1.Source) {
				r, wr, analyzed, err := w.Channels(ctx, src)
				Expect(err).ToNot(HaveOccurred())
				Expect(analyzed).To(BeFalse())
				Expect(r).To(BeEmpty())
				Expect(wr).To(BeEmpty())
			},
			Entry("that does not parse", program("func {")),
			Entry(
				"that calls a function the text does not hold",
				program("pt -> missing() -> out"),
			),
		)
	})

	Describe("Named", func() {
		w := pathRewriter(
			map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("out"), 3: f64("top")},
			map[v1.Key]string{1: "plant.pt"},
		)

		DescribeTable("Should return each channel that a bare identifier names",
			func(src v1.Source, named []v1.Key) {
				Expect(w.Named(src)).To(Equal(named))
			},
			Entry(
				"of a program",
				program("func copy() { out = pt + top }"),
				[]v1.Key{1, 2, 3},
			),
			Entry(
				"of a text that does not parse",
				program("func { top + pt"),
				[]v1.Key{1, 3},
			),
			Entry(
				"but not the member of a qualified name",
				program("import m\nfunc f() f32 { return m.pt + top }"),
				[]v1.Key{3},
			),
			Entry(
				"and none of a text that names no channel",
				calculation("return 1"),
				[]v1.Key{},
			),
		)
	})

	Describe("Reads", func() {
		DescribeTable("Should return each channel that a calculation read, and each "+
			"channel in a folder that it names bare",
			func(ctx SpecContext, folder, text string, reads []v1.Key) {
				w := pathRewriter(
					map[v1.Key]v1.TextChannel{
						1: f64("pt"),
						2: f64("pt"),
						3: f64("flow"),
					},
					map[v1.Key]string{2: folder + ".pt"},
				)
				src := calculation(text)
				Expect(w.Reads(ctx, src, MustSucceed(w.Rewrite(ctx, src)))).
					To(Equal(reads))
			},
			Entry(
				"by the path that the rewrite wrote, and by an unchanged name",
				"plant",
				"return pt * flow",
				[]v1.Key{2, 3},
			),
			Entry(
				"by the name that the rewrite kept, and by an unchanged name",
				"Stand A",
				"return pt * flow",
				[]v1.Key{2, 3},
			),
			Entry(
				"by a name that a later local takes",
				"plant",
				"y := pt * 1\npt := y\nreturn y + pt",
				[]v1.Key{2},
			),
			Entry(
				"by no name that an earlier local takes",
				"plant",
				"pt := 2.0\nreturn pt * flow",
				[]v1.Key{3},
			),
			Entry(
				"by the name that the rewrite kept, which the text writes",
				"Stand A",
				"pt = flow\nreturn 1.0",
				[]v1.Key{2, 3},
			),
		)

		It("Should return the channels in a folder that the kept references of a "+
			"text that does not parse bind", func(ctx SpecContext) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("flow"), 3: f64("ox")},
				map[v1.Key]string{1: "plant.pt", 3: "Stand A.ox"},
			)
			src := calculation("return pt * flow + ox +")
			Expect(w.Reads(ctx, src, MustSucceed(w.Rewrite(ctx, src)))).
				To(Equal([]v1.Key{1, 3}))
		})
	})

	Describe("Kept", func() {
		w := pathRewriter(
			map[v1.Key]v1.TextChannel{1: f64("inf"), 2: f64("ox"), 3: f64("top")},
			map[v1.Key]string{1: "math.inf", 2: "Stand A.ox"},
		)

		It("Should return each channel in a folder that a kept reference binds, "+
			"sorted with no repeats", func() {
			Expect(w.Kept([]v1.Reference{
				{Name: "ox", Kept: true},
				{Name: "inf", Kept: true},
				{Name: "ox", Kept: true},
			})).To(Equal([]v1.Key{1, 2}))
		})

		DescribeTable(
			"Should leave out a reference",
			func(ref v1.Reference) {
				Expect(w.Kept([]v1.Reference{ref})).To(BeEmpty())
			},
			Entry("that the rewrite wrote", v1.Reference{Name: "ox"}),
			Entry(
				"of a channel that is not in a folder",
				v1.Reference{Name: "top", Kept: true},
			),
			Entry("of no channel", v1.Reference{Name: "missing", Kept: true}),
		)
	})

	Describe("Unreadable", func() {
		w := pathRewriter(
			map[v1.Key]v1.TextChannel{1: f64("ox"), 2: f64("pt"), 3: f64("top")},
			map[v1.Key]string{1: "Stand A.ox", 2: "plant.pt"},
		)

		It("Should keep a name whose path Arc cannot read, with the path as its new "+
			"name", func(ctx SpecContext) {
			Expect(MustSucceed(w.Unreadable(ctx, calculation(
				"return pt + top +\n  ox * 2",
			)))).To(ConsistOf(SatisfyAll(
				HaveField("Name", "ox"),
				HaveField("NewName", "Stand A.ox"),
				HaveField("Line", 2),
				HaveField("Column", 2),
				HaveField("Kept", true),
			)))
		})

		It("Should leave out a name that a local holds", func(ctx SpecContext) {
			Expect(MustSucceed(w.Unreadable(ctx, calculation(
				"ox := 2.0\nreturn ox * 2",
			)))).To(BeEmpty())
		})

		It("Should keep each such name of a text that does not parse", func(
			ctx SpecContext,
		) {
			Expect(MustSucceed(w.Unreadable(ctx, calculation("return ox +")))).
				To(ConsistOf(SatisfyAll(
					HaveField("Name", "ox"),
					HaveField("NewName", "Stand A.ox"),
					HaveField("Kept", true),
				)))
		})
	})
})
