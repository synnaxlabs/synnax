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
	"context"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("StoredConfig", func() {
	DescribeTable("Should join dashes only when a declaration holds a dashed name",
		func(src string, dashed bool) {
			Expect(v1.StoredConfig(src)).
				To(Equal(parser.Config{AllowDashedNames: dashed, FreeLines: true}))
		},
		Entry("no dash", "x := a + b", false),
		Entry("a subtraction", "x := a-b", false),
		Entry("a function", "func my-fn() {}", true),
		Entry("a sequence", "sequence pre-press {}", true),
		Entry("a stage", "sequence s {\n    stage pre-press {}\n}", true),
		Entry("a variable", "my-x := 1", true),
		Entry("a stateful variable", "func f() {\n    my-x $= 1\n}", true),
		Entry("a dashed name in a comment", "// func my-fn() {}\nx := a-b", false),
	)
})

var _ = Describe("Dashes", func() {
	program := func(text string) v1.Source {
		return v1.Source{Text: text, Form: v1.FormProgram}
	}
	// rewriteAll rewrites srcs, all the texts of a Core that holds channels, keyed from
	// 1 in order.
	rewriteAll := func(
		ctx context.Context,
		channels []string,
		srcs ...v1.Source,
	) []v1.Result {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		byKey := make(map[v1.Key]v1.TextChannel, len(channels))
		for i, name := range channels {
			byKey[v1.Key(i+1)] = v1.TextChannel{Name: name, DataType: telem.Float64T}
		}
		renames := MustSucceed(v1.DashRename(db, byKey))
		d := MustSucceed(v1.NewDashes(ctx, renames, stl.NewSymbols(), srcs))
		return MustSucceed(d.RewriteAll(ctx, srcs))
	}
	dashesOf := func(res v1.Result) map[string]v1.Dash {
		dashes := make(map[string]v1.Dash)
		for _, r := range res.References {
			if r.Dash != "" {
				dashes[r.Name] = r.Dash
			}
		}
		return dashes
	}

	DescribeTable("Should write each text in the reading that could compile",
		func(
			ctx SpecContext,
			channels []string,
			src, expected string,
			dashes map[string]v1.Dash,
		) {
			res := rewriteAll(ctx, channels, program(src))[0]
			Expect(res.Text).To(Equal(expected))
			Expect(dashesOf(res)).To(Equal(dashes))
		},
		Entry("a declaration proves dashes",
			[]string{"pt-01", "pt"},
			"my-x := pt-01 * 2", "my_x := 'pt-01' * 2",
			map[string]v1.Dash{}),
		Entry("every dashed name is a channel",
			[]string{"tank-pt"},
			"x := tank-pt * 2", "x := 'tank-pt' * 2",
			map[string]v1.Dash{}),
		Entry("a channel whose parts also name something",
			[]string{"pt-01", "pt"},
			"x := pt-01 * 2", "x := 'pt-01' * 2",
			map[string]v1.Dash{"pt-01": v1.DashName}),
		Entry("a subtraction that no channel holds",
			[]string{"a", "b"},
			"x := a-b", "x := a-b",
			map[string]v1.Dash{}),
		Entry("a subtraction beside a name that a channel holds",
			[]string{"a", "b", "c", "a-b"},
			"x := a-b + a-c", "x := a-b + a-c",
			map[string]v1.Dash{"a-b": v1.DashMinus}),
		Entry("a name that is neither beside a channel",
			[]string{"tank-pt"},
			"x := tank-pt + no-one", "x := 'tank-pt' + no-one",
			map[string]v1.Dash{}),
	)

	It("Should write the new name of a local at each of its uses", func(
		ctx SpecContext,
	) {
		res := rewriteAll(ctx, nil, program(
			"func my-fn(win-size i64) i64 {\n"+
				"    last-v := win-size\n"+
				"    for i-1 := range(win-size) {\n        last-v = i-1\n    }\n"+
				"    return last-v\n}\n"+
				"x := my-fn(win-size=1)",
		))[0]
		Expect(res.Text).To(Equal(
			"func my_fn(win_size i64) i64 {\n" +
				"    last_v := win_size\n" +
				"    for i_1 := range(win_size) {\n        last_v = i_1\n    }\n" +
				"    return last_v\n}\n" +
				"x := my_fn(win_size=1)",
		))
	})

	DescribeTable("Should write the new name of a local at its declaration",
		func(ctx SpecContext, src, expected string) {
			Expect(rewriteAll(ctx, nil, program(src))[0].Text).To(Equal(expected))
		},
		Entry("both variables of a loop",
			"func f(s series f64) {\n    for i-1, v-1 := s {}\n}",
			"func f(s series f64) {\n    for i_1, v_1 := s {}\n}"),
		Entry("the alias of an import",
			"import lib as my-lib\nx := my-lib.f()",
			"import lib as my_lib\nx := my_lib.f()"),
	)

	It("Should write a name that no other name holds", func(ctx SpecContext) {
		res := rewriteAll(
			ctx, []string{"my_x_2"}, program("my_x := 1\nmy-x := 2\ny := my-x"),
		)[0]
		Expect(res.Text).To(HavePrefix("my_x := 1\n"))
		Expect(res.Text).ToNot(ContainSubstring("-"))
		Expect(res.Text).ToNot(ContainSubstring("my_x_2 :="))
	})

	It("Should tell a local from the channel of its name by scope", func(
		ctx SpecContext,
	) {
		res := rewriteAll(ctx, []string{"tank-pt"}, program(
			"func f() f64 {\n    tank-pt := 1.0\n    return tank-pt\n}\n"+
				"func g() f64 {\n    return tank-pt\n}",
		))[0]
		Expect(res.Text).To(Equal(
			"func f() f64 {\n    tank_pt := 1.0\n    return tank_pt\n}\n" +
				"func g() f64 {\n    return 'tank-pt'\n}",
		))
	})

	It("Should give an export and its importer one new name", func(ctx SpecContext) {
		res := rewriteAll(
			ctx,
			nil,
			v1.Source{
				Text: "export func my-fn() f64 {\n    return 1.0\n}",
				Form: v1.FormModule,
			},
			program("import lib\nx := lib.my-fn()"),
		)
		Expect(res[0].Text).
			To(Equal("export func my_fn() f64 {\n    return 1.0\n}"))
		Expect(res[1].Text).To(Equal("import lib\nx := lib.my_fn()"))
	})

	DescribeTable("Should write '_' in a member of a module that no text holds",
		func(ctx SpecContext, src, expected string) {
			Expect(rewriteAll(ctx, nil, program(src))[0].Text).To(Equal(expected))
		},
		Entry("whose parts name nothing",
			"import lib\nx := lib.my-fn()", "import lib\nx := lib.my_fn()"),
		Entry("that ends in a word of the language",
			"import lib\nx := lib.my-func()", "import lib\nx := lib.my_func()"),
		Entry("that ends in a constant",
			"import lib\nx := lib.is-true(2)", "import lib\nx := lib.is_true(2)"),
		Entry("that ends in a type that no minus takes",
			"import lib\nx := lib.to-str(2)", "import lib\nx := lib.to_str(2)"),
		Entry("that ends in a type, in a text that declares a dashed name",
			"import lib\nmy-x := 1\nx := lib.read-i64(my-x)",
			"import lib\nmy_x := 1\nx := lib.read_i64(my_x)"),
	)

	// A Core that does not join dashes reads each of these as a subtraction.
	for _, left := range []string{"lib.limit", "lib.f(n)", "math.PI", "n", "v", "a"} {
		for _, right := range []string{
			"1", "1.5", "1e3", "5s", "n", "v", "a", "len(s)", "now()", "i64(n)",
			"u8(f32(n))", "s[0]", "(n)", "lib.step", "lib.f(n)", "math.PI",
			"n-i64(v)", "later",
		} {
			expr := left + "-" + right
			It("Should keep each byte of the subtraction "+expr, func(ctx SpecContext) {
				function := "import (\n    lib\n    math\n)\n" +
					"func f(n i64, s series i64) i64 {\n    for v in s {\n" +
					"        x := " + expr + "\n        later := n\n" +
					"        y := f\"{" + expr + "}\"\n    }\n    return n\n}\n"
				srcs := []v1.Source{
					program(function),
					{
						Text: strings.Replace(function, "func", "export func", 1),
						Form: v1.FormModule,
					},
				}
				if !strings.Contains(expr, "lib.") {
					// A graph function and a calculation import no module.
					params := lo.Map([]string{"n", "s", "v", "later"},
						func(name string, _ int) types.Param {
							return types.Param{Name: name, Type: types.F64()}
						})
					srcs = append(srcs, v1.Source{
						Text: "{ return " + expr + " }", Form: v1.FormBody,
						Function: "g", Inputs: params,
						Outputs: types.Params{{Name: "output", Type: types.F64()}},
					})
				}
				for i, res := range rewriteAll(ctx, []string{"a"}, srcs...) {
					Expect(res.Text).To(Equal(srcs[i].Text))
					Expect(res.References).To(BeEmpty())
				}
			})
		}
	}

	It("Should keep a cast beside a name that a channel holds", func(
		ctx SpecContext,
	) {
		const src = "x := a-b + a-f64(b)"
		res := rewriteAll(ctx, []string{"a", "b", "a-b"}, program(src))[0]
		Expect(res.Text).To(Equal(src))
		Expect(dashesOf(res)).To(Equal(map[string]v1.Dash{"a-b": v1.DashMinus}))
	})

	It("Should write the new name of a member that ends in a type", func(
		ctx SpecContext,
	) {
		res := rewriteAll(
			ctx,
			nil,
			v1.Source{
				Text: "export func read-i64(n i64) i64 {\n    return n\n}",
				Form: v1.FormModule,
			},
			program("import lib\nx := lib.read-i64(1)"),
		)
		Expect(res[1].Text).To(Equal("import lib\nx := lib.read_i64(1)"))
	})

	It("Should write names in the placeholders of a format string", func(
		ctx SpecContext,
	) {
		res := rewriteAll(
			ctx, []string{"tank-pt"}, program("my-x := 1\ns := f\"{my-x} {tank-pt}\""),
		)[0]
		Expect(res.Text).To(Equal("my_x := 1\ns := f\"{my_x} {'tank-pt'}\""))
	})

	It("Should keep the body of a graph function that uses a dashed input", func(
		ctx SpecContext,
	) {
		const body = "{ return win-size * tank-pt }"
		res := rewriteAll(ctx, []string{"tank-pt"}, v1.Source{
			Text:     body,
			Form:     v1.FormBody,
			Function: "scale",
			Inputs:   types.Params{{Name: "win-size", Type: types.F64()}},
			Outputs:  types.Params{{Name: "output", Type: types.F64()}},
		})[0]
		Expect(res.Text).To(Equal(body))
		Expect(dashesOf(res)).To(Equal(map[string]v1.Dash{"win-size": v1.DashGraph}))
	})

	It("Should keep the body of a graph function that calls a dashed function", func(
		ctx SpecContext,
	) {
		const body = "{ return my-fn(1.0) * tank-pt }"
		res := rewriteAll(ctx, []string{"tank-pt"}, v1.Source{
			Text:      body,
			Form:      v1.FormBody,
			Function:  "scale",
			Outputs:   types.Params{{Name: "output", Type: types.F64()}},
			Functions: []v1.GraphFunction{{Key: "my-fn"}, {Key: "scale"}},
			Index:     1,
		})[0]
		Expect(res.Text).To(Equal(body))
		Expect(dashesOf(res)).To(Equal(map[string]v1.Dash{"my-fn": v1.DashGraph}))
	})

	It("Should give a local a name that no function of its graph holds", func(
		ctx SpecContext,
	) {
		res := rewriteAll(ctx, nil, v1.Source{
			Text:      "{\n    my-x := 1.0\n    return my-x\n}",
			Form:      v1.FormBody,
			Function:  "scale",
			Outputs:   types.Params{{Name: "output", Type: types.F64()}},
			Functions: []v1.GraphFunction{{Key: "my_x"}, {Key: "scale"}},
			Index:     1,
		})[0]
		Expect(res.Text).To(Equal("{\n    my_x_2 := 1.0\n    return my_x_2\n}"))
	})

	It("Should keep a channel name in text that does not parse", func(ctx SpecContext) {
		res := rewriteAll(ctx, []string{"pt-01"}, program("x := := pt-01"))[0]
		Expect(res.Text).To(Equal("x := := pt-01"))
		Expect(res.References).To(ConsistOf(HaveField("Kept", true)))
	})

	It("Should read a renamed channel by the name that the text holds", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		Expect(v1.StageRename(
			ctx,
			db,
			resource.ID{Type: resource.TypeChannel, Key: "1"},
			"tank-pt",
			v1.ReasonRepeat,
		)).To(Succeed())
		renames := MustSucceed(v1.DashRename(db, map[v1.Key]v1.TextChannel{
			1: {Name: "tank-pt_2", DataType: telem.Float64T},
		}))
		srcs := []v1.Source{program("x := tank-pt")}
		d := MustSucceed(v1.NewDashes(ctx, renames, stl.NewSymbols(), srcs))
		Expect(MustSucceed(d.RewriteAll(ctx, srcs))[0].Text).To(Equal("x := 'tank-pt'"))
	})

	Describe("A channel with an old name", func() {
		rewriteOld := func(ctx context.Context, text string) v1.Result {
			GinkgoHelper()
			db := DeferClose(gorp.Wrap(memkv.New()))
			renames := MustSucceed(v1.DashRename(db, map[v1.Key]v1.TextChannel{
				1: {Name: "tank_pt", OldName: "tank-pt", DataType: telem.Float64T},
				2: {Name: "pt", DataType: telem.Float64T},
				3: {Name: "tank", DataType: telem.Float64T},
			}))
			srcs := []v1.Source{program(text)}
			d := MustSucceed(v1.NewDashes(ctx, renames, stl.NewSymbols(), srcs))
			return MustSucceed(d.RewriteAll(ctx, srcs))[0]
		}

		It("Should read the old name, and report the new one", func(ctx SpecContext) {
			res := rewriteOld(ctx, "x := tank-pt")
			Expect(res.Text).To(Equal("x := 'tank-pt'"))
			Expect(res.References).To(ConsistOf(SatisfyAll(
				HaveField("Name", "tank-pt"),
				HaveField("NewName", "tank_pt"),
				HaveField("Dash", v1.DashName),
			)))
		})

		It("Should also read the new name", func(ctx SpecContext) {
			Expect(rewriteOld(ctx, "my-x := tank_pt * tank-pt").Text).
				To(Equal("my_x := tank_pt * 'tank-pt'"))
		})
	})

	It("Should give a local no name that the upgrade gave a channel", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		Expect(v1.StageRename(
			ctx,
			db,
			resource.ID{Type: resource.TypeChannel, Key: "2"},
			"my_x",
			v1.ReasonRepeat,
		)).To(Succeed())
		channels := map[v1.Key]v1.TextChannel{
			1: {Name: "my_x", DataType: telem.Float64T},
			2: {Name: "my_x_2", DataType: telem.Float64T},
		}
		renames := MustSucceed(v1.DashRename(db, channels))
		srcs := []v1.Source{program("my-x := 1.0\ny := my-x * my_x")}
		d := MustSucceed(v1.NewDashes(ctx, renames, stl.NewSymbols(), srcs))
		text := MustSucceed(d.RewriteAll(ctx, srcs))[0].Text
		Expect(text).To(Equal("my_x_3 := 1.0\ny := my_x_3 * my_x"))
		w := v1.Rewriter{
			Renames: MustSucceed(v1.TextRename(db, channels)),
			Ambient: stl.NewSymbols(),
		}
		Expect(MustSucceed(w.Rewrite(ctx, program(text))).Text).
			To(Equal("my_x_3 := 1.0\ny := my_x_3 * my_x_2"))
	})
})
