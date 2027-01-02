// Copyright 2027 Synnax Labs, Inc.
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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.lsp.dev/protocol"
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
			Expect(res.Unused).To(BeEmpty())
		},
		Entry("in a program", v1.FormProgram,
			"func f(x f64) {\n    x * 2\n}", "func f(x f64) {\n    /* x * 2 */\n}"),
		Entry("that starts with a minus below a call", v1.FormProgram,
			"func f() {}\nstage a {\n    f()\n    -pt\n}",
			"func f() {}\nstage a {\n    f()\n    /* -pt */\n}"),
		Entry("above a series", v1.FormProgram,
			"stage a {\n    pt\n    [1.0] -> pt\n}",
			"stage a {\n    /* pt */\n    [1.0] -> pt\n}"),
		Entry("that is a number above a name", v1.FormProgram,
			"stage a {\n    1\n    pt -> pt\n}",
			"stage a {\n    /* 1 */\n    pt -> pt\n}"),
		Entry("above a value in parentheses", v1.FormProgram,
			"stage a {\n    pt\n    (pt) -> pt\n}",
			"stage a {\n    /* pt */\n    (pt) -> pt\n}"),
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
		Entry("that is a string", v1.FormProgram,
			"func f() {\n    \"on\"\n}", "func f() {\n    /* \"on\" */\n}"),
		Entry("with a float division", v1.FormProgram,
			"func f(x f64) {\n    1 / x\n}", "func f(x f64) {\n    /* 1 / x */\n}"),
		Entry("with a float remainder", v1.FormProgram,
			"func f(x f32) {\n    x % 2.0\n}",
			"func f(x f32) {\n    /* x % 2.0 */\n}"),
		Entry("with a float division in a calculation", v1.FormCalculation,
			"y := 2.0\ny / 3.0\nreturn pt", "y := 2.0\n/* y / 3.0 */\nreturn pt"),
		Entry("with a float division in a graph function", v1.FormBody,
			"{\n    x := 2.0\n    x / 3.0\n    return 3\n}",
			"{\n    x := 2.0\n    /* x / 3.0 */\n    return 3\n}"),
		Entry("that reads an input of a stage", v1.FormProgram,
			"stage a(c chan f32) {\n    c * 2\n}",
			"stage a(c chan f32) {\n    /* c * 2 */\n}"),
		Entry("in a calculation", v1.FormCalculation,
			"y := 2\ny + 1\nreturn pt * y", "y := 2\n/* y + 1 */\nreturn pt * y"),
		Entry("in the body of a graph function", v1.FormBody,
			"{\n    1 + 2\n    return 3\n}", "{\n    /* 1 + 2 */\n    return 3\n}"),
	)

	DescribeTable("Should put a value that can have an effect in a variable",
		func(
			ctx SpecContext, form v1.Form, text, want string, line, column int,
		) {
			res := rewrite(ctx, form, text)
			Expect(res.Text).To(Equal(want))
			Expect(res.Unused).To(Equal([]v1.UnusedLine{
				{Unused: v1.UnusedKept, Line: line, Column: column},
			}))
		},
		Entry("that reads a channel", v1.FormProgram,
			"func f() {\n    pt * 2\n}", "func f() {\n    unused := pt * 2\n}", 2, 4),
		Entry("that is a channel", v1.FormProgram,
			"func f() {\n    pt\n}", "func f() {\n    unused f32 := pt\n}", 2, 4),
		Entry("that is a channel in parentheses", v1.FormProgram,
			"func f() {\n    ((pt))\n}",
			"func f() {\n    unused f32 := ((pt))\n}", 2, 4),
		Entry("that reads a channel through a variable", v1.FormProgram,
			"func f(c chan f32) {\n    c\n}",
			"func f(c chan f32) {\n    unused f32 := c\n}", 2, 4),
		Entry("that reads a channel in a format string", v1.FormProgram,
			"func f() {\n    f\"{pt}\"\n}",
			"func f() {\n    unused := f\"{pt}\"\n}", 2, 4),
		Entry("with a call", v1.FormProgram,
			"import math\nfunc f(x f64) {\n    math.abs(x) + 1\n}",
			"import math\nfunc f(x f64) {\n    unused := math.abs(x) + 1\n}", 3, 4),
		Entry("with a division", v1.FormProgram,
			"func f(x i64) {\n    1 / x\n}",
			"func f(x i64) {\n    unused := 1 / x\n}", 2, 4),
		Entry("with a remainder", v1.FormProgram,
			"func f(x i64) {\n    7 % x\n}",
			"func f(x i64) {\n    unused := 7 % x\n}", 2, 4),
		Entry(
			"with an integer division beside a float one",
			v1.FormProgram,
			"func f(x f64, i i64) {\n    x / 2.0 > 1.0 and 1 / i > 0\n}",
			"func f(x f64, i i64) {\n    unused := x / 2.0 > 1.0 and 1 / i > 0\n}",
			2,
			4,
		),
		Entry("with an index", v1.FormProgram,
			"func f(x series i64) {\n    x[9]\n}",
			"func f(x series i64) {\n    unused := x[9]\n}", 2, 4),
		Entry("that is a series", v1.FormProgram,
			"func f() {\n    [1, 2]\n}", "func f() {\n    unused := [1, 2]\n}", 2, 4),
		Entry("with a name that nothing has", v1.FormProgram,
			"func f() {\n    gone * 2\n}",
			"func f() {\n    unused := gone * 2\n}", 2, 4),
		Entry("with two series, which can differ in length", v1.FormProgram,
			"func f(a series f64, b series f64) {\n    a + b\n}",
			"func f(a series f64, b series f64) {\n    unused := a + b\n}", 2, 4),
		Entry("with a comment in it", v1.FormProgram,
			"func f(x f64) {\n    x /* gain */ * 2\n}",
			"func f(x f64) {\n    unused := x /* gain */ * 2\n}", 2, 4),
		Entry("with the end of a comment in a string", v1.FormProgram,
			"func f() {\n    \"*/\"\n}", "func f() {\n    unused := \"*/\"\n}", 2, 4),
		Entry("in a text that has the new name", v1.FormProgram,
			"func f(unused f64) {\n    pt * unused\n}",
			"func f(unused f64) {\n    unused_2 := pt * unused\n}", 2, 4),
		Entry("in the first line of a calculation", v1.FormCalculation,
			"pt\nreturn pt", "unused f32 := pt\nreturn pt", 1, 0),
	)

	It("Should give each value of a text its own name", func(ctx SpecContext) {
		res := rewrite(ctx, v1.FormProgram, "func f() {\n    pt * 2\n    pt * 3\n}")
		Expect(res.Text).To(Equal(
			"func f() {\n    unused := pt * 2\n    unused_2 := pt * 3\n}",
		))
		Expect(res.Unused).To(HaveLen(2))
	})

	It("Should remove the parentheses around a lone call", func(ctx SpecContext) {
		res := rewrite(ctx, v1.FormProgram,
			"func g() {}\nfunc f() {\n    ((g()))\n}")
		Expect(res.Text).To(Equal("func g() {}\nfunc f() {\n    g()\n}"))
		Expect(res.Unused).To(BeEmpty())
	})

	It("Should report a line that Arc still rejects", func(ctx SpecContext) {
		const text = "stage s {\n    pt -> gone(), 1 -> gone()\n}"
		res := rewrite(ctx, v1.FormProgram, text)
		Expect(res.Text).To(Equal(text))
		Expect(res.Rejected).To(HaveValue(HaveField("Range.Start.Line", uint32(1))))
	})

	It("Should report a line of a calculation at its place in the expression", func(
		ctx SpecContext,
	) {
		const text = "y := 2 z := 3\nreturn pt * y * z"
		res := rewrite(ctx, v1.FormCalculation, text)
		Expect(res.Text).To(Equal(text))
		Expect(res.Rejected).To(HaveValue(
			HaveField("Range.Start", protocol.Position{Line: 0, Character: 7}),
		))
	})

	It("Should return an error for an unknown form", func(ctx SpecContext) {
		l := v1.LoneValues{Renames: v1.PathRename(nil, nil)}
		Expect(l.RewriteAll(ctx, []v1.Source{{Text: "x := 1"}})).Error().
			To(MatchError(ContainSubstring("unknown text form 0")))
	})

	Describe("The call of a module", func() {
		// modules holds the text of each module by its import path.
		rewriteWith := func(
			ctx SpecContext, modules map[string]string, text string,
		) v1.Result {
			GinkgoHelper()
			l := v1.NewStoredLoneValues(
				v1.PathRename(nil, nil),
				stl.NewSymbols(),
				func(_ context.Context, path string) (string, error) {
					if raw, ok := modules[path]; ok {
						return raw, nil
					}
					return "", errors.Newf("no module %s", path)
				},
			)
			return MustSucceed(l.RewriteAll(ctx, []v1.Source{{
				Text: text, Form: v1.FormProgram,
			}}))[0]
		}
		const (
			text = "import lib\nstage s {\n    lib.count() + 1.0\n}"
			want = "import lib\nstage s {\n    lib.count() + 1.0 -> unused_value()\n}\n" +
				"\nfunc unused_value() {v f64} {}\n"
		)

		DescribeTable("Should flow in a stage to a function that does nothing",
			func(ctx SpecContext, modules map[string]string) {
				res := rewriteWith(ctx, modules, text)
				Expect(res.Text).To(Equal(want))
				Expect(res.Rejected).To(BeNil())
				Expect(res.Unused).To(Equal([]v1.UnusedLine{
					{Unused: v1.UnusedKept, Line: 3, Column: 4},
				}))
			},
			Entry("of a module", map[string]string{
				"lib": "export func count() f64 {\n    return 1.0\n}",
			}),
			Entry("of a module with a lone value of its own", map[string]string{
				"lib": "export func count() f64 {\n    1 + 2\n    return 1.0\n}",
			}),
			Entry("of a module with a lone value and a cast that Arc now refuses",
				map[string]string{
					"lib": "export func count() f64 {\n    1 + 2\n" +
						"    return f64((series i64 ms([1s]))[0])\n}",
				}),
			Entry("of a module that imports another with a lone value",
				map[string]string{
					"lib": "import base\nexport func count() f64 {\n" +
						"    return base.one()\n}",
					"base": "export func one() f64 {\n    1 + 2\n    return 1.0\n}",
				}),
		)

		It("Should go to a variable in a function", func(ctx SpecContext) {
			res := rewriteWith(ctx, nil,
				"import lib\nfunc f() {\n    lib.count() + 1.0\n}")
			Expect(res.Text).To(Equal(
				"import lib\nfunc f() {\n    unused := lib.count() + 1.0\n}",
			))
		})

		DescribeTable("Should stay in a stage and be reported",
			func(ctx SpecContext, modules map[string]string) {
				res := rewriteWith(ctx, modules, text)
				Expect(res.Text).To(Equal(text))
				Expect(res.Rejected).To(HaveValue(
					HaveField("Range.Start.Line", uint32(2)),
				))
			},
			Entry("when no module has the path", nil),
			Entry("when the modules import each other", map[string]string{
				"lib": "import base\nexport func count() f64 {\n    return 1.0\n}",
				"base": "import lib\nexport func one() f64 {\n" +
					"    return lib.count()\n}",
			}),
		)
	})

	const bump = "func bump() f64 {\n    return 1.0\n}\n"

	DescribeTable("Should put a value of a stage with no effect in a comment",
		func(ctx SpecContext, value string) {
			res := rewrite(ctx, v1.FormProgram, "stage s {\n    "+value+"\n}")
			Expect(res.Text).To(Equal("stage s {\n    /* " + value + " */\n}"))
			Expect(res.Unused).To(BeEmpty())
		},
		Entry("a constant", "5ms"),
		Entry("a comparison of a channel", "pt > 1"),
		Entry("a value of a channel", "pt * 2"),
		Entry("a float division of a channel", "pt / 2.0"),
	)

	DescribeTable("Should let a value of a stage flow to a function that does nothing",
		func(ctx SpecContext, value, valueType string, unused v1.Unused) {
			res := rewrite(ctx, v1.FormProgram, bump+"stage s {\n    "+value+"\n}")
			Expect(res.Text).To(Equal(bump + "stage s {\n    " + value +
				" -> unused_value()\n}\n\n" +
				"func unused_value() {v " + valueType + "} {}\n"))
			Expect(res.Unused).To(Equal([]v1.UnusedLine{
				{Unused: unused, Line: 5, Column: 4},
			}))
		},
		Entry("with a call", "bump() + 1.0", "f64", v1.UnusedKept),
		Entry("with a call in parentheses", "(bump())", "f64", v1.UnusedKept),
		Entry("with a call and a channel", "bump() * f64(pt)", "f64", v1.UnusedSampled),
		Entry("with a division", "10 / i64(pt)", "i64", v1.UnusedSampled),
		Entry("with a division of numbers", "10 / 5", "i64", v1.UnusedKept),
		Entry("with a cast that Arc now refuses", "i64 ms(10hz)", "i64 ms",
			v1.UnusedKept),
	)

	It("Should report when a value that passes a channel to a function runs", func(
		ctx SpecContext,
	) {
		const level = "func level(c chan f32) f64 {\n    return f64(c)\n}\n"
		res := rewrite(ctx, v1.FormProgram, level+"stage s {\n    level(pt) + 1.0\n}")
		Expect(res.Text).To(Equal(level + "stage s {\n    level(pt) + 1.0" +
			" -> unused_value()\n}\n\nfunc unused_value() {v f64} {}\n"))
		Expect(res.Unused).To(Equal([]v1.UnusedLine{
			{Unused: v1.UnusedSampled, Line: 5, Column: 4},
		}))
	})

	It("Should report the same effect for a value that reads a channel only through "+
		"a variable of the stage", func(ctx SpecContext) {
		res := rewrite(ctx, v1.FormProgram, bump+
			"stage s {\n    r := pt * 2\n    bump() * f64(r)\n}")
		Expect(res.Unused).To(Equal([]v1.UnusedLine{
			{Unused: v1.UnusedKept, Line: 6, Column: 4},
		}))
	})

	It("Should use one function for each type of the values of a stage", func(
		ctx SpecContext,
	) {
		res := rewrite(ctx, v1.FormProgram, bump+
			"stage s {\n    bump() + 1.0\n    bump() + 2.0\n    bump() > 1.0\n}\n")
		Expect(res.Text).To(Equal(bump + "stage s {\n" +
			"    bump() + 1.0 -> unused_value()\n" +
			"    bump() + 2.0 -> unused_value()\n" +
			"    bump() > 1.0 -> unused_value_2()\n}\n" +
			"\nfunc unused_value() {v f64} {}\n" +
			"\nfunc unused_value_2() {v bool} {}\n"))
	})

	DescribeTable("Should leave",
		func(ctx SpecContext, text string, parsed bool) {
			res := rewrite(ctx, v1.FormProgram, text)
			Expect(res).To(Equal(v1.Result{Text: text, Parsed: parsed}))
		},
		Entry("a lone call", "func f() {\n    g()\n}", true),
		Entry("a gate of a sequence", "sequence s {\n    pt > 1\n}", true),
		Entry("a text that did not parse before", "func f( {", false),
	)

	It("Should rewrite each stored calculation, and stage a site for a variable", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		pt := v1.Channel{
			Name: "pt", Leaseholder: 1, LocalKey: 1, DataType: telem.Float32T,
		}
		unused := v1.Channel{
			Name:        "unused",
			Leaseholder: 1,
			LocalKey:    2,
			DataType:    telem.Float32T,
			Expression:  "y := 2\ny + 1\nreturn pt * y",
		}
		kept := v1.Channel{
			Name:        "kept",
			Leaseholder: 1,
			LocalKey:    3,
			DataType:    telem.Float32T,
			Expression:  "y := 2\npt * 2\nreturn pt * y",
		}
		Expect(gorp.WrapWriter[v1.Key, *v1.Channel](db).Set(ctx, &pt, &unused, &kept)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Channel",
			Migrations: []gorp.Migration{v1.CalculationTextMigration},
		})).To(Succeed())
		expression := func(key v1.Key) string {
			GinkgoHelper()
			var c v1.Channel
			Expect(gorp.BindValue(gorp.NewRetrieve[v1.Key, *v1.Channel]().
				Where(gorp.MatchKeys[v1.Key, *v1.Channel](key)), &c).
				Exec(ctx, db)).To(Succeed())
			return c.Expression
		}
		Expect(expression(unused.Key())).
			To(Equal("y := 2\n/* y + 1 */\nreturn pt * y"))
		Expect(expression(kept.Key())).
			To(Equal("y := 2\nunused := pt * 2\nreturn pt * y"))
		Expect(v1.StagedTextSites(db)).To(Equal([]v1.TextSite{{
			Holder: kept.ResourceID(),
			Line:   2,
			Column: 0,
			Unused: v1.UnusedKept,
		}}))
	})
})
