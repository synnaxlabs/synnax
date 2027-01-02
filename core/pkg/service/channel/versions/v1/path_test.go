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
	gomegaTypes "github.com/onsi/gomega/types"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Path rename", func() {
	pathRewriter := func(
		channels map[v1.Key]v1.TextChannel,
		paths map[v1.Key]string,
	) v1.Rewriter {
		return v1.Rewriter{
			Renames: v1.PathRename(channels, paths),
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

		DescribeTable("Should write the new name of a channel with an old name",
			func(ctx SpecContext, text, path, expected string) {
				c := f64("pt_01")
				c.OldName = "pt-01"
				paths := map[v1.Key]string{}
				if path != "" {
					paths[1] = path
				}
				w := pathRewriter(map[v1.Key]v1.TextChannel{1: c}, paths)
				Expect(MustSucceed(w.Rewrite(ctx, calculation(text))).Text).
					To(Equal(expected))
			},
			Entry("at the top level", "return 'pt-01' * 2", "", "return 'pt_01' * 2"),
			Entry("in a folder",
				"return 'pt-01' * 2", "plant.pt_01", "return 'plant.pt_01' * 2"),
			Entry("for its new name at the top level",
				"return pt_01 * 2", "", "return pt_01 * 2"),
			Entry("for its new name in a folder",
				"return pt_01 * 2", "plant.pt_01", "return plant.pt_01 * 2"),
		)

		It("Should bind a name to the channel that holds it, and not to one that had "+
			"another name", func(ctx SpecContext) {
			old := f64("pt_01")
			old.OldName = "pt-01"
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt_01"), 2: old},
				map[v1.Key]string{1: "plant.pt_01", 2: "rig.pt_01"},
			)
			Expect(MustSucceed(
				w.Rewrite(ctx, calculation("return pt_01 * 'pt-01'")),
			).Text).To(Equal("return plant.pt_01 * 'rig.pt_01'"))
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

		DescribeTable("Should write in quotes a path that Arc reads only in quotes",
			func(ctx SpecContext, path, written string) {
				w := pathRewriter(
					map[v1.Key]v1.TextChannel{1: f64("pt")},
					map[v1.Key]string{1: path},
				)
				res := MustSucceed(w.Rewrite(ctx, calculation("return pt * 2")))
				Expect(res.Text).To(Equal("return " + written + " * 2"))
				Expect(res.References).To(ConsistOf(SatisfyAll(
					HaveField("NewName", path),
					HaveField("Kept", false),
				)))
			},
			Entry("with a space", "Stand A.pt", "'Stand A.pt'"),
			Entry("with a dash", "rig-1.pt", "'rig-1.pt'"),
			Entry("with a quote", "Al's rig.pt", `'Al\'s rig.pt'`),
			Entry("with a line break", "rig\nA.pt", `'rig\nA.pt'`),
		)

		DescribeTable(
			"Should write in quotes a path that an imported module names as a member",
			func(ctx SpecContext, src v1.Source, written string) {
				w := pathRewriter(
					map[v1.Key]v1.TextChannel{1: f64("inf")},
					map[v1.Key]string{1: "math.inf"},
				)
				res := MustSucceed(w.Rewrite(ctx, src))
				Expect(res.Text).To(Equal(written))
				Expect(res.References).To(ConsistOf(SatisfyAll(
					HaveField("NewName", "math.inf"),
					HaveField("Quoted", true),
					HaveField("Captured", false),
					HaveField("Kept", false),
				)))
			},
			Entry(
				"in a program",
				program("import math\nfunc f() f64 { return inf }"),
				"import math\nfunc f() f64 { return 'math.inf' }",
			),
			Entry(
				"in a graph function body",
				body("{ return inf }"),
				"{ return 'math.inf' }",
			),
		)

		It("Should keep a name in a raw format string that cannot hold its path, and "+
			"write each other path", func(ctx SpecContext) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("ox")},
				map[v1.Key]string{1: `rig "A".pt`, 2: "Stand A.ox"},
			)
			res := MustSucceed(w.Rewrite(
				ctx,
				program(`func f() str { return rf"{pt} {ox}" }`),
			))
			Expect(res.Text).
				To(Equal(`func f() str { return rf"{pt} {'Stand A.ox'}" }`))
			Expect(res.References).To(ConsistOf(
				SatisfyAll(HaveField("Name", "pt"), HaveField("Kept", true)),
				SatisfyAll(HaveField("Name", "ox"), HaveField("Kept", false)),
			))
		})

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

		DescribeTable(
			"Should keep each read of a name when it cannot write one of them",
			func(ctx SpecContext, path, text string, kept gomegaTypes.GomegaMatcher) {
				w := pathRewriter(
					map[v1.Key]v1.TextChannel{1: f64("pt")},
					map[v1.Key]string{1: path},
				)
				res := MustSucceed(w.Rewrite(ctx, program(text)))
				Expect(res.Text).To(Equal(text))
				Expect(res.References).To(kept)
			},
			Entry(
				"in a raw format string that cannot hold the path",
				`rig "A".pt`,
				"func f() str { return rf\"{pt}\" }\nfunc g() f64 { return pt }",
				ConsistOf(
					SatisfyAll(HaveField("Kept", true), HaveField("Beside", false)),
					SatisfyAll(HaveField("Kept", true), HaveField("Beside", true)),
				),
			),
			Entry(
				"where a later local takes the name",
				"plant.pt",
				"func f() f64 {\n\ty := pt\n\tpt := 2.0\n\treturn y + pt\n}\n"+
					"func g() f64 { return pt }",
				ConsistOf(
					SatisfyAll(HaveField("Captured", true), HaveField("Beside", false)),
					SatisfyAll(
						HaveField("Binding", symbol.KindVariable),
						HaveField("Kept", false),
					),
					SatisfyAll(HaveField("Kept", true), HaveField("Beside", true)),
				),
			),
		)

		It("Should keep each name of OldNames and write the others", func(
			ctx SpecContext,
		) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("flow")},
				map[v1.Key]string{1: "plant.pt", 2: "plant.flow"},
			)
			w.OldNames = set.New("pt")
			res := MustSucceed(w.RewriteAll(ctx, []v1.Source{
				program("func f() f64 { return pt + flow }"),
				program("func g() f64 { return pt }"),
			}))
			Expect(res[0].Text).To(Equal("func f() f64 { return pt + plant.flow }"))
			Expect(res[0].References).To(ConsistOf(
				SatisfyAll(HaveField("Name", "pt"), HaveField("Kept", true)),
				SatisfyAll(HaveField("Name", "flow"), HaveField("Kept", false)),
			))
			Expect(res[1].Text).To(Equal("func g() f64 { return pt }"))
		})

		DescribeTable(
			"Should write the path of an alias whose channel name a later variable takes",
			func(ctx SpecContext, text, written string) {
				w := pathRewriter(
					map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("out")},
					map[v1.Key]string{1: "Stand A.pt"},
				)
				res := MustSucceed(w.Rewrite(ctx, program(text)))
				Expect(res.Text).To(Equal(written))
				Expect(res.References).To(ConsistOf(SatisfyAll(
					HaveField("Captured", false),
					HaveField("Kept", false),
				)))
			},
			Entry(
				"at the top level",
				"y := pt\npt := 2.0\ny -> out",
				"y := 'Stand A.pt'\npt := 2.0\ny -> out",
			),
			Entry(
				"in a stage",
				"main := sequence {\n\tstage a {\n\t\ty := pt\n\t\tpt := 2.0\n"+
					"\t\ty -> out\n\t}\n}",
				"main := sequence {\n\tstage a {\n\t\ty := 'Stand A.pt'\n"+
					"\t\tpt := 2.0\n\t\ty -> out\n\t}\n}",
			),
		)

		DescribeTable(
			"Should keep a name outside a function that a later variable takes and that "+
				"is not the channel of an alias",
			func(ctx SpecContext, text string) {
				w := pathRewriter(
					map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("out")},
					map[v1.Key]string{1: "plant.pt"},
				)
				res := MustSucceed(w.Rewrite(ctx, program(text)))
				Expect(res.Text).To(Equal(text))
				Expect(res.References).To(ConsistOf(SatisfyAll(
					HaveField("Captured", true),
					HaveField("Kept", true),
				)))
			},
			Entry("a typed variable", "y f64 := pt\npt := 2.0\ny -> out"),
			Entry("an expression", "y := pt * 2.0\npt := 2.0\ny -> out"),
			Entry("a flow", "pt * 2.0 -> out\npt := 2.0"),
			Entry(
				"a flow in a stage of a sequence that a variable declares",
				"main := sequence {\n\tstage a {\n\t\tpt -> out\n"+
					"\t\tpt := 2.0\n\t}\n}",
			),
		)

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

	Describe("RewriteAll", func() {
		bodies := []v1.Source{
			body("{\n\ty := pt\n\tpt := 2.0\n\treturn y\n}"),
			body("{ return pt + ox }"),
		}

		It("Should keep in every text a name that one text keeps", func(
			ctx SpecContext,
		) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("ox")},
				map[v1.Key]string{1: "plant.pt", 2: "plant.ox"},
			)
			results := MustSucceed(w.RewriteAll(ctx, bodies))
			Expect(results).To(HaveLen(2))
			Expect(results[0].Text).To(Equal(bodies[0].Text))
			Expect(results[1].Text).To(Equal("{ return pt + plant.ox }"))
			Expect(results[1].References).To(ConsistOf(
				SatisfyAll(
					HaveField("Name", "pt"),
					HaveField("Kept", true),
					HaveField("Beside", true),
				),
				SatisfyAll(HaveField("Name", "ox"), HaveField("Kept", false)),
			))
		})

		It("Should write each text when none keeps a name", func(ctx SpecContext) {
			w := pathRewriter(
				map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("ox")},
				map[v1.Key]string{1: "plant.pt", 2: "plant.ox"},
			)
			results := MustSucceed(w.RewriteAll(
				ctx,
				[]v1.Source{body("{ return pt }"), body("{ return ox }")},
			))
			Expect(results).To(HaveExactElements(
				HaveField("Text", "{ return plant.pt }"),
				HaveField("Text", "{ return plant.ox }"),
			))
		})
	})

	Describe("Bound and Path", func() {
		renames := v1.PathRename(
			map[v1.Key]v1.TextChannel{1: f64("pt"), 2: f64("pt")},
			map[v1.Key]string{1: "plant.pt"},
		)

		It("Should return the channel that a name reads", func() {
			Expect(MustBeOK(renames.Bound("pt"))).To(Equal(v1.Key(2)))
		})

		It("Should return false for a name that no channel holds", func() {
			_, ok := renames.Bound("ox")
			Expect(ok).To(BeFalse())
		})

		It("Should return the path of a channel in a folder", func() {
			Expect(MustBeOK(renames.Path(1))).To(Equal("plant.pt"))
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
			"Should list the channels that a text still reads and writes by a name "+
				"that a later local takes",
			func(ctx SpecContext, src v1.Source, reads, writes []v1.Key) {
				r, wr := held(ctx, src)
				Expect(r).To(Equal(reads))
				Expect(wr).To(Equal(writes))
			},
			Entry(
				"of the nodes and functions of a program",
				program("func copy() {\n\tout = pt\n\tout := 1.0\n}\npt -> copy()"),
				[]v1.Key{},
				[]v1.Key{2},
			),
			Entry(
				"of the functions of a module",
				v1.Source{
					Text: "export func copy() {\n\tout = pt\n\tout := 1.0\n}",
					Form: v1.FormModule,
				},
				[]v1.Key{},
				[]v1.Key{2},
			),
			Entry(
				"of a graph function body",
				body("{\n\ty := out\n\tout := 1.0\n\treturn y + out\n}"),
				[]v1.Key{2},
				[]v1.Key{},
			),
			Entry(
				"of the expression of a calculation",
				calculation("y := out * 1\nout := 2.0\nreturn y + out"),
				[]v1.Key{2},
				[]v1.Key{},
			),
		)

		It("Should list as reads the channels that the kept references of a text that "+
			"does not analyze bind", func(ctx SpecContext) {
			reads, writes := held(ctx, program(
				"func copy() {\n\tout = 1.0\n\tout := 2.0\n}\npt -> missing()",
			))
			Expect(reads).To(Equal([]v1.Key{2}))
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
			src := program(
				"import math\nfunc f() f64 {\n\ty := inf + pt + ox + top\n" +
					"\tox := 1.0\n\treturn y + ox\n}",
			)
			reads, writes := MustSucceed2(
				w.Held(ctx, src, MustSucceed(w.Rewrite(ctx, src))),
			)
			Expect(reads).To(Equal([]v1.Key{3}))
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
				"of a program that sets the authority of an alias",
				program("authority (o 200)\no := out\npt -> o"),
				[]v1.Key{1},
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
				"by the path that the rewrite wrote in quotes, and by an unchanged name",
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
				"plant",
				"pt = flow\npt := 1.0\nreturn pt",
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
})
