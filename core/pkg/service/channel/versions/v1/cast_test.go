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
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Casts", func() {
	rewrite := func(ctx SpecContext, src v1.Source) v1.Result {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		renames := MustSucceed(v1.DashRename(db, map[v1.Key]v1.TextChannel{
			1: {Name: "temp", DataType: telem.Float64T},
		}))
		c := v1.Casts{Renames: renames, Ambient: stl.NewSymbols()}
		return MustSucceed(c.RewriteAll(ctx, []v1.Source{src}))[0]
	}
	// body returns a program whose function holds expr on its last line.
	body := func(expr string) string {
		return "func f() {\n    rate := 10hz\n    slow f64 hz := 2.7hz\n" +
			"    rates := [10hz, 20hz]\n    slows := [2.5hz, 4.7hz]\n" +
			"    raw series i64 := [3, 4]\n    delays := [1s, 2s]\n    y := " +
			expr + "\n}"
	}
	// units returns the units that each of casts dropped and gave.
	units := func(casts []v1.Cast) []string {
		found := make([]string, len(casts))
		for i, c := range casts {
			found[i] = c.From + ">" + c.To
		}
		return found
	}

	DescribeTable(
		"Should keep the value",
		func(ctx SpecContext, expr, expected string, dropped ...string) {
			res := rewrite(ctx, v1.Source{Text: body(expr), Form: v1.FormProgram})
			Expect(res.Parsed).To(BeTrue())
			Expect(res.Text).To(Equal(body(expected)))
			Expect(units(res.Casts)).To(Equal(append([]string{}, dropped...)))
			again := rewrite(ctx, v1.Source{Text: res.Text, Form: v1.FormProgram})
			Expect(again).To(Equal(v1.Result{Text: res.Text, Parsed: true}))
		},
		Entry("a rate", "i64 ms(10hz)", "i64 ms(i64(10hz))", "hz>ms"),
		Entry("a scaled rate", "i64 ns(5khz)", "i64 ns(i64(5khz))", "khz>ns"),
		Entry("a float rate", "f64 ms(2.5hz)", "f64 ms(f64(2.5hz))", "hz>ms"),
		Entry("a rate variable", "i64 ms(rate)", "i64 ms(i64(rate))", "hz>ms"),
		Entry("a float rate variable", "i64 ms(slow)", "i64 ms(i64(slow))", "hz>ms"),
		Entry("a narrow target", "u8 s(rate)", "u8 s(u8(rate))", "hz>s"),
		Entry(
			"an expression",
			"-i64 ms(rate * 2) + 5ms",
			"-i64 ms(i64(rate * 2)) + 5ms",
			"hz>ms",
		),
		Entry("an element", "i64 ms(rates[1])", "i64 ms(i64(rates[1]))", "hz>ms"),
		Entry("a cast in a cast", "i64 ms(i64 hz(i64 ms(rate)))",
			"i64 ms(i64(i64 hz(i64 ms(i64(rate)))))", "hz>ms", "hz>ms"),
		Entry("two in one line", "i64 ms(rate) + i64 ms(slow)",
			"i64 ms(i64(rate)) + i64 ms(i64(slow))", "hz>ms", "hz>ms"),
		Entry("a placeholder after a wide character",
			`f"é° {i64 ms(rate)} {i64 ms(rate)}"`,
			`f"é° {i64 ms(i64(rate))} {i64 ms(i64(rate))}"`, "hz>ms", "hz>ms"),
		Entry("a series cast at the start of the operand of another cast",
			"i64 ms(series i64 hz(raw)[1])", "i64 ms(i64((raw * 1hz)[1]))", "hz>ms"),
		Entry("a literal of rates", "series i64 ms([10hz, rate])",
			"[i64 ms(i64(10hz)), i64 ms(i64(rate))]", "hz>ms"),
		Entry("a literal of another dimension", "series i64 ms([5psi])",
			"[i64 ms(i64(5psi))]", "psi>ms"),
		Entry("a literal of the same dimension", "series i64 ms([1s, 2s])",
			"[i64 ms(1s), i64 ms(2s)]"),
		Entry("a literal that gets no unit", "series i64([5psi])", "[i64(5psi)]",
			"psi>"),
		Entry("a literal of plain numbers", "series f64([1, 2])", "[f64(1), f64(2)]"),
		Entry("a literal that gets a unit", "series i64 ms([1, 2])",
			"[i64 ms(1), i64 ms(2)]"),
		Entry("an empty literal", "series f64 ms([])", "[f64 ms(0)][0:0]"),
		Entry("a series of rates", "series i64 ms(rates)", "(rates / 1hz * 1ms)",
			"hz>ms"),
		Entry("a series of float rates", "series f64 s(slows)",
			"(slows / 1.0hz * 1.0s)", "hz>s"),
		Entry("a series with an operator", "series i64 ms(rates + 1hz)",
			"((rates + 1hz) / 1hz * 1ms)", "hz>ms"),
		Entry("a series in another unit of the same dimension",
			"series i64 ms(delays)", "(delays / 1s * 1ms)", "s>ms"),
		Entry("a series that gets no unit", "series i64(delays)", "(delays / 1s)",
			"s>"),
		Entry("a series that gets a unit", "series i64 ms(raw)", "(raw * 1ms)"),
		Entry("a series of the same type", "series i64(raw)", "raw"),
		Entry("an expression of the same type", "series i64(raw * 2)[1]",
			"(raw * 2)[1]"),
		Entry("an expression of literals", "series f64([1, 2] * 2)",
			"([f64(1), f64(2)] * 2)"),
		Entry("an expression of literals in the same dimension",
			"series f64 ms([1s, 2s] / 2)", "([f64 ms(1s), f64 ms(2s)] / 2)"),
		Entry("an expression of literals with a unit outside the series",
			"series i64 ms([1, 2] * 2s + 1s)",
			"([i64(1), i64(2)] * i64 ms(2s) + i64 ms(1s))"),
		Entry("an expression of literals in another dimension",
			"series f64 ms([1hz, 2hz] / 2)",
			"([f64 ms(f64(1hz)), f64 ms(f64(2hz))] / 2)", "hz>ms"),
		Entry("an expression of literals whose unit the cast drops",
			"series f64([1s, 2s] / 2)", "([f64(1s), f64(2s)] / 2)", "s>"),
		Entry("an expression of literals that gets a unit",
			"series f64 ms([1, 2] / 2)",
			"(([f64(1), f64(2)] / 2) * f64 ms(1))"),
		Entry("an expression of literals in the unit of the target",
			"series f64 ms([1ms, 2ms + 1ms] / 2)",
			"([f64 ms(1ms), f64 ms(2ms) + f64 ms(1ms)] / 2)"),
	)

	DescribeTable("Should write a loop for a cast to the other sign",
		func(ctx SpecContext, before, expr, loops, expected string, dropped ...string) {
			program := func(lines, last string) string {
				return "func total(s series u32) f64 { return f64(s[0]) }\n" +
					"func f() f64 {\n" + before + lines + "    " + last + "\n}"
			}
			res := rewrite(
				ctx, v1.Source{Text: program("", expr), Form: v1.FormProgram},
			)
			Expect(res.Text).To(Equal(program(loops, expected)))
			Expect(units(res.Casts)).To(Equal(append([]string{}, dropped...)))
			again := rewrite(ctx, v1.Source{Text: res.Text, Form: v1.FormProgram})
			Expect(again).To(Equal(v1.Result{Text: res.Text, Parsed: true}))
		},
		Entry("a series", "    a series i64 := [3, -4]\n", "t := series u64(a)",
			"    cast_in := a\n"+
				"    cast_out := [u64(0), 0][0:len(cast_in)]\n"+
				"    for cast_i, cast_v := cast_in {\n"+
				"        cast_out[cast_i] = u64(cast_v)\n"+
				"    }\n",
			"t := cast_out"),
		Entry(
			"a series with a unit that the cast drops",
			"    a series u8 s := [3s, 201s]\n",
			"return f64((series i8 ms(a * 1) * 1)[1])",
			"    cast_in := a * 1\n"+
				"    cast_out := [i8 ms(0), 0][0:len(cast_in)]\n"+
				"    for cast_i, cast_v := cast_in {\n"+
				"        cast_out[cast_i] = i8 ms(i8(cast_v))\n"+
				"    }\n",
			"return f64((cast_out * 1)[1])",
			"s>ms",
		),
		Entry("two casts beside names that the text has",
			"    cast_in series i16 := [3]\n",
			"return f64((series u16(cast_in) + series u16(cast_in))[0])",
			"    cast_in_2 := cast_in\n"+
				"    cast_out := [u16(0)][0:len(cast_in_2)]\n"+
				"    for cast_i, cast_v := cast_in_2 {\n"+
				"        cast_out[cast_i] = u16(cast_v)\n"+
				"    }\n"+
				"    cast_in_3 := cast_in\n"+
				"    cast_out_2 := [u16(0)][0:len(cast_in_3)]\n"+
				"    for cast_i_2, cast_v_2 := cast_in_3 {\n"+
				"        cast_out_2[cast_i_2] = u16(cast_v_2)\n"+
				"    }\n",
			"return f64((cast_out + cast_out_2)[0])"),
		Entry("a condition that can skip a name", "    a series i32 := [3]\n",
			"if len(a) > 0 and (series u32(a) * 2)[0] > 2 { return 1.0 }",
			"    cast_in := a\n"+
				"    cast_out := [u32(0)][0:len(cast_in)]\n"+
				"    for cast_i, cast_v := cast_in {\n"+
				"        cast_out[cast_i] = u32(cast_v)\n"+
				"    }\n",
			"if len(a) > 0 and (cast_out * 2)[0] > 2 { return 1.0 }"),
		Entry("the value of a stateful variable", "    a series i32 := [3]\n",
			"s $= series u32(a)",
			"    cast_in := a\n"+
				"    cast_out := [u32(0)][0:len(cast_in)]\n"+
				"    for cast_i, cast_v := cast_in {\n"+
				"        cast_out[cast_i] = u32(cast_v)\n"+
				"    }\n",
			"s $= cast_out"),
		Entry("an argument of a call", "    a series i32 := [3]\n",
			"return total(series u32(a))",
			"    cast_in := a\n"+
				"    cast_out := [u32(0)][0:len(cast_in)]\n"+
				"    for cast_i, cast_v := cast_in {\n"+
				"        cast_out[cast_i] = u32(cast_v)\n"+
				"    }\n",
			"return total(cast_out)"),
		Entry("the series of a loop", "    a series i32 := [3]\n    n := u32(0)\n",
			"for i, v := series u32(a) { n += v }",
			"    cast_in := a\n"+
				"    cast_out := [u32(0)][0:len(cast_in)]\n"+
				"    for cast_i, cast_v := cast_in {\n"+
				"        cast_out[cast_i] = u32(cast_v)\n"+
				"    }\n",
			"for i, v := cast_out { n += v }"),
	)

	It("Should write a loop in a calculation", func(ctx SpecContext) {
		res := rewrite(ctx, v1.Source{
			Text: "a series u8 := [201]\nreturn f64(series i8(a)[0:1][0])",
			Form: v1.FormCalculation,
		})
		Expect(res).To(Equal(v1.Result{
			Text: "a series u8 := [201]\ncast_in := a\n" +
				"cast_out := [i8(0)][0:len(cast_in)]\n" +
				"for cast_i, cast_v := cast_in {\n    cast_out[cast_i] = i8(cast_v)\n" +
				"}\nreturn f64(cast_out[0:1][0])",
			Parsed: true,
		}))
	})

	It("Should write a loop beside a function with a variable named len", func(
		ctx SpecContext,
	) {
		res := rewrite(ctx, v1.Source{
			Form: v1.FormProgram,
			Text: "func g() { len := 1 }\n" +
				"func f() {\n    a series i64 := [3]\n    b := series u64(a)\n}",
		})
		Expect(res.Text).To(ContainSubstring("[u64(0)][0:len(cast_in)]"))
		Expect(res.Casts).To(BeEmpty())
	})

	DescribeTable("Should cast only the element that the text reads",
		func(ctx SpecContext, before, expr, expected string, warnings ...v1.Cast) {
			program := func(last string) string {
				return "func f() {\n    n := 0\n" + before + "    " + last + "\n}"
			}
			res := rewrite(ctx, v1.Source{Text: program(expr), Form: v1.FormProgram})
			Expect(res.Text).To(Equal(program(expected)))
			Expect(res.Casts).To(Equal(append([]v1.Cast(nil), warnings...)))
			again := rewrite(ctx, v1.Source{Text: res.Text, Form: v1.FormProgram})
			Expect(again).To(Equal(v1.Result{Text: res.Text, Parsed: true}))
		},
		Entry("in the condition of a loop", "    a series i64 := [3]\n",
			"for series u64(a)[n] > 0 { a[0] = 0 }", "for u64(a[n]) > 0 { a[0] = 0 }"),
		Entry("of an operand with an operator", "    a series i64 := [3]\n",
			"if n > 0 and series u64(a / n)[0] > 0 { n = 1 }",
			"if n > 0 and u64((a / n)[0]) > 0 { n = 1 }"),
		Entry("with a unit that the cast drops", "    a series i64 s := [3s]\n",
			"b := series u64 ms(a)[0]", "b := u64 ms(u64(a[0]))",
			v1.Cast{
				Text: "series u64 ms(a)", NewText: "u64 ms(u64(a[0]))",
				From: "s", To: "ms", Line: 4, Column: 9,
			}),
	)

	DescribeTable("Should warn when the text writes a series that the cast shared",
		func(ctx SpecContext, lines string, shared bool) {
			res := rewrite(ctx, v1.Source{
				Text: "func f() {\n    n := 0\n    a series i64 := [3, 4]\n    " +
					strings.ReplaceAll(lines, "\n", "\n    ") + "\n}\n" +
					"func g() {\n    a series i64 := [3]\n    a[0] = 1\n}\n" +
					"func fill(s series i64) {\n    b := s\n    b[0] = 1\n}\n" +
					"func pass(n i64, s series i64) {\n    fill(s)\n}\n" +
					"func put(s series u64) i64 {\n    s[0] = 1\n    return 1\n}\n" +
					"func first(s series i64) i64 {\n    return s[0]\n}\n" +
					"func get(s series u64) i64 {\n    return i64(s[0])\n}",
				Form: v1.FormProgram,
			})
			texts := make([]string, 0, len(res.Casts))
			for _, c := range res.Casts {
				Expect(c.Shared).To(BeTrue())
				Expect(c.From).To(BeEmpty())
				texts = append(texts, c.NewText)
			}
			if shared {
				Expect(texts).To(HaveLen(1))
				Expect(texts[0]).To(BeElementOf(
					"u64(cast_v) for each element", "(a * 1ms)",
				))
			} else {
				Expect(texts).To(BeEmpty())
			}
		},
		Entry("an element of the result", "t := series u64(a)\nt[0] = 9", true),
		Entry("an element of the source", "t := series u64(a)\na[0] = 9", true),
		Entry("a compound write to the result", "t := series u64(a)\nt[0] += 9", true),
		Entry("a compound write to the source", "t := series u64(a)\na[0] += 9", true),
		Entry("a cast that gives a unit", "t := series i64 ms(a)\na[0] = 9", true),
		Entry("a second name of the source",
			"b := a\nt := series u64(a)\nb[0] = 9", true),
		Entry("a second name of the result",
			"t := series u64(a)\nb := t\nb[0] = 9", true),
		Entry("a result that a statement assigns",
			"t := [u64(1)]\nt = series u64(a)\nt[0] = 9", true),
		Entry("a write earlier in a loop",
			"t := [u64(1)]\nfor n < 2 {\n    a[0] = 9\n    t = series u64(a)\n"+
				"    n += 1\n}", true),
		Entry("a write in the loop over the result",
			"for i, v := series u64(a) { a[1] = 9 }", true),
		Entry("a write in the next run",
			"s $= a\ns[0] = n\nt $= series u64(s)", true),
		Entry("a function that writes the source",
			"t := series u64(a)\nfill(a)", true),
		Entry("a function that writes its input through another one",
			"t := series i64 ms(a)\npass(1, a)", true),
		Entry("a function that writes the cast itself",
			"n = put(series u64(a))", true),
		Entry("a function that only reads", "t := series u64(a)\nn = first(a)", false),
		Entry("a function that reads the cast itself", "n = get(series u64(a))", false),
		Entry("an Arc that only reads", "t := series u64(a)\nn = i64(t[0])", false),
		Entry("a write before the cast", "a[0] = 9\nt := series u64(a)", false),
		Entry("a write to another series",
			"b := [1]\nt := series u64(a)\nb[0] = 9", false),
		Entry("a new value for the source", "t := series u64(a)\na = [1]", false),
		Entry("an operand that was a new series",
			"t := series u64(a * 2)\na[0] = 9", false),
		Entry("a result that an operator reads",
			"t := series u64(a) * 2\na[0] = 9", false),
		Entry("a cast to the same type, which still shares",
			"t := series i64(a)\nt[0] = 9", false),
	)

	DescribeTable("Should keep a cast to the other sign that a loop could change",
		func(ctx SpecContext, src v1.Source, kept string) {
			res := rewrite(ctx, src)
			Expect(res.Text).To(Equal(src.Text))
			Expect(res.Casts).To(HaveLen(1))
			Expect(res.Casts[0].Text).To(Equal(kept))
			Expect(res.Casts[0].NewText).To(BeEmpty())
		},
		Entry("in the condition of a loop", v1.Source{
			Form: v1.FormProgram,
			Text: "func f() {\n    a series i64 := [3]\n" +
				"    for (series u64(a) * 2)[0] > 0 { a[0] = 0 }\n}",
		}, "series u64(a)"),
		Entry("an operand that a condition can skip", v1.Source{
			Form: v1.FormProgram,
			Text: "func f() {\n    a series i64 := [3]\n    n := 0\n" +
				"    if n > 0 or (series u64(a / n) * 2)[0] > 0 { n = 1 }\n}",
		}, "series u64(a / n)"),
		Entry("in an else if", v1.Source{
			Form: v1.FormProgram,
			Text: "func f() {\n    a series i64 := [3]\n    n := 0\n" +
				"    if n > 0 { n = 1 } else if (series u64(a / n) * 2)[0] > 0 { n = 2 }\n}",
		}, "series u64(a / n)"),
		Entry("after a call that can change the operand", v1.Source{
			Form: v1.FormProgram,
			Text: "func g(s series i64) u64 {\n    s[0] = 1\n    return 2\n}\n" +
				"func f() {\n    a series i64 := [3]\n" +
				"    n := g(a) + (series u64(a) * 2)[0]\n}",
		}, "series u64(a)"),
		Entry("a call that can change what stands before it", v1.Source{
			Form: v1.FormProgram,
			Text: "func g(s series i64) series i64 {\n    s[0] = 1\n    return s\n}\n" +
				"func f() {\n    a series i64 := [3]\n" +
				"    n := u64(a[0]) + (series u64(g(a)) * 2)[0]\n}",
		}, "series u64(g(a))"),
		Entry("in a calculation with a variable named len", v1.Source{
			Form: v1.FormCalculation,
			Text: "len := 1\na series i64 := [3]\nreturn (series u64(a) * 2)[len - 1]",
		}, "series u64(a)"),
		Entry("in a function with an input named len", v1.Source{
			Form: v1.FormProgram,
			Text: "func f(len i64) u64 {\n    a series i64 := [3]\n" +
				"    if len > 0 { return (series u64(a) * 2)[0] }\n    return 0\n}",
		}, "series u64(a)"),
		Entry("in a program with a function named len", v1.Source{
			Form: v1.FormProgram,
			Text: "func len(x i64) i64 { return x }\nfunc f() u64 {\n" +
				"    a series i64 := [3]\n    return (series u64(a) * 2)[0]\n}",
		}, "series u64(a)"),
		Entry("in a graph function beside one named len", v1.Source{
			Form:      v1.FormBody,
			Function:  "f",
			Functions: []v1.GraphFunction{{Key: "len"}, {Key: "f"}},
			Index:     1,
			Text:      "{\n    a series i64 := [3]\n    b := series u64(a)\n}",
		}, "series u64(a)"),
		Entry("in a module, whose functions can get a longer series", v1.Source{
			Form: v1.FormModule,
			Text: "func f(a series i64) u64 {\n    return (series u64(a) * 2)[0]\n}",
		}, "series u64(a)"),
		Entry("in a graph function with a series input", v1.Source{
			Form:     v1.FormBody,
			Function: "f",
			Text:     "{\n    return (series u64(a) * 2)[0]\n}",
			Inputs:   types.Params{{Name: "a", Type: types.Series(types.I64())}},
			Outputs:  types.Params{{Name: "output", Type: types.U64()}},
		}, "series u64(a)"),
		Entry("in a program with a module of another text", v1.Source{
			Form: v1.FormProgram,
			Text: "import other\nfunc f() u64 {\n    a series i64 := other.make()\n" +
				"    return (series u64(a) * 2)[0]\n}",
		}, "series u64(a)"),
	)

	It("Should warn about a loop that dropped a unit", func(ctx SpecContext) {
		res := rewrite(ctx, v1.Source{
			Form: v1.FormProgram,
			Text: "func f() {\n    a series i64 hz := [10hz]\n    b := series u64 ms(a)\n}",
		})
		Expect(res.Casts).To(Equal([]v1.Cast{{
			Text: "series u64 ms(a)", NewText: "u64 ms(u64(cast_v)) for each element",
			From: "hz", To: "ms", Rate: true, Line: 8, Column: 9,
		}}))
	})

	It("Should warn when a series goes to a module of another text", func(
		ctx SpecContext,
	) {
		res := rewrite(ctx, v1.Source{
			Form: v1.FormProgram,
			Text: "import other\nfunc f() {\n    a := [1]\n" +
				"    t := series i64 ms(a)\n    other.fill(a)\n}",
		})
		Expect(res.Casts).To(HaveLen(1))
		Expect(res.Casts[0].Shared).To(BeTrue())
	})

	It("Should warn about each cast that shares with a written series", func(
		ctx SpecContext,
	) {
		res := rewrite(ctx, v1.Source{
			Form: v1.FormProgram,
			Text: "func fill(s series i64, n i64) {\n    if n > 0 { fill(s, n - 1) }\n" +
				"    s[0] = n\n}\nfunc f() {\n    a := [1]\n    b := [1]\n" +
				"    t := series i64 ms(a)\n    u := series i64 s(a)\n" +
				"    v := series i64 s(b)\n    fill(a, 2)\n}",
		})
		texts := lo.Map(res.Casts, func(c v1.Cast, _ int) string { return c.Text })
		Expect(texts).To(Equal([]string{"series i64 ms(a)", "series i64 s(a)"}))
	})

	It("Should put the operand of a loop in parentheses when it has a line end", func(
		ctx SpecContext,
	) {
		res := rewrite(ctx, v1.Source{
			Form: v1.FormProgram,
			Text: "func f() {\n    a series i64 := [3]\n" +
				"    b := series u64(a +\n        1)\n}",
		})
		Expect(res.Text).To(ContainSubstring("cast_in := (a +\n        1)\n"))
		_, diag := parser.Parse(res.Text)
		Expect(diag).ToNot(HaveOccurred())
	})

	It("Should give one warning for a unit and a shared series", func(ctx SpecContext) {
		res := rewrite(ctx, v1.Source{
			Form: v1.FormProgram,
			Text: "func f() {\n    a := [1s]\n    b := series i64 ms(a)\n    b[0] = 2ms\n}",
		})
		Expect(res.Casts).To(Equal([]v1.Cast{{
			Text: "series i64 ms(a)", NewText: "(a / 1s * 1ms)",
			From: "s", To: "ms", Shared: true, Line: 3, Column: 9,
		}}))
	})

	It("Should give each warning the line that its cast has after the loops", func(
		ctx SpecContext,
	) {
		res := rewrite(ctx, v1.Source{
			Form: v1.FormProgram,
			Text: "func f() {\n    a series i64 := [1]\n    r := i64 ms(10hz)\n" +
				"    b := series u64(a)\n    c := i64 ms(20hz)\n" +
				"    if len(a) > 0 { d := (series u64(a) * 2)[0] + u64(u64 ms(30hz)) }\n}",
		})
		lines := strings.Split(res.Text, "\n")
		Expect(res.Casts).To(HaveLen(3))
		Expect(lines[res.Casts[0].Line-1]).To(Equal("    r := i64 ms(i64(10hz))"))
		Expect(lines[res.Casts[1].Line-1]).To(Equal("    c := i64 ms(i64(20hz))"))
		Expect(lines[res.Casts[2].Line-1]).
			To(Equal("d := (cast_out_2 * 2)[0] + u64(u64 ms(u64(30hz))) }"))
	})

	It("Should keep a cast of a cast that it must keep in its place", func(
		ctx SpecContext,
	) {
		res := rewrite(ctx, v1.Source{
			Form: v1.FormProgram,
			Text: "func f() {\n    a series i8 := [3]\n    b := series i8(series u8(a))\n}",
		})
		Expect(res.Casts).To(HaveLen(1))
		Expect(res.Casts[0].Text).To(Equal("series i8(series u8(a))"))
	})

	Describe("The member of a module", func() {
		modules := map[string]string{
			"lib":     "export RATE := 10hz\nexport func rate() i64 hz { return 10hz }",
			"rig.lib": "export func rate() f64 hz { return 2.5hz }",
			"kept": "export func rate() i64 hz { return 10hz }\n" +
				"export func spans(xs series i64 s) series i64 ms {\n" +
				"    return series i64 ms(xs)\n}",
			"importer": "import lib\nexport func rate() i64 hz { return lib.rate() }",
			"cycle":    "import cycle\nexport func rate() i64 hz { return 10hz }",
			"broken": "export func rate() i64 hz { return 10hz }\n" +
				"export func bits(xs series i64) series f64 { return series f64(xs) }",
			"numbers": "export func make() series i64 { return [1, 2, 3] }",
		}
		rewriteStored := func(ctx SpecContext, src string) v1.Result {
			GinkgoHelper()
			db := DeferClose(gorp.Wrap(memkv.New()))
			renames := MustSucceed(v1.DashRename(db, map[v1.Key]v1.TextChannel{}))
			c := v1.NewStoredCasts(
				renames,
				stl.NewSymbols(),
				func(_ context.Context, path string) (string, error) {
					raw, ok := modules[path]
					if !ok {
						return "", symbol.ErrModuleNotFound
					}
					return raw, nil
				},
			)
			return MustSucceed(
				c.RewriteAll(ctx, []v1.Source{{Text: src, Form: v1.FormProgram}}),
			)[0]
		}

		DescribeTable("Should keep the value of its cast and warn",
			func(ctx SpecContext, imports, operand string) {
				src := "import " + imports + "\nfunc f() i64 {\n    return i64(%s)\n}"
				old := "i64 ms(" + operand + ")"
				expected := "i64 ms(i64(" + operand + "))"
				res := rewriteStored(ctx, fmt.Sprintf(src, old))
				Expect(res.Text).To(Equal(fmt.Sprintf(src, expected)))
				Expect(res.Casts).To(Equal([]v1.Cast{{
					Text: old, NewText: expected, From: "hz", To: "ms", Rate: true,
					Line: 3, Column: 15,
				}}))
			},
			Entry("a function", "lib", "lib.rate()"),
			Entry("a constant", "lib", "lib.RATE"),
			Entry("a function of a module in a folder", "rig.lib", "lib.rate()"),
			Entry("a function of a module that the rewrite changes",
				"kept", "kept.rate()"),
			Entry("a function of a module that imports a module",
				"importer", "importer.rate()"),
		)

		DescribeTable("Should warn about a cast to a time span when an import fails",
			func(ctx SpecContext, module, operand string) {
				src := "import " + module + "\nfunc f() {\n    r := " + module +
					".rate()\n    x := i64 ms(" + operand + ")\n}"
				Expect(rewriteStored(ctx, src)).To(Equal(v1.Result{
					Text: src, Parsed: true,
					Casts: []v1.Cast{{
						Text: "i64 ms(" + operand + ")", To: "ms", Unread: true,
						Line: 4, Column: 9,
					}},
				}))
			},
			Entry("no module", "other", "other.rate()"),
			Entry("a cycle of imports", "cycle", "cycle.rate()"),
			Entry("a module with a cast that the rewrite keeps",
				"broken", "broken.rate()"),
			Entry("a variable that holds a member", "other", "r"),
			Entry("an operator on a member", "other", "other.rate() * 2"),
		)

		DescribeTable("Should keep another cast when an import fails",
			func(ctx SpecContext, cast string) {
				src := "import other\nfunc f() { x := " + cast + " }"
				Expect(rewriteStored(ctx, src)).
					To(Equal(v1.Result{Text: src, Parsed: true}))
			},
			Entry("to no unit", "i64(other.rate())"),
			Entry("to a rate", "i64 hz(other.rate())"),
			Entry("of a known type", "i64 ms(i64(other.rate()))"),
		)

		It("Should write no loop for a series, which can be longer than each literal",
			func(ctx SpecContext) {
				src := "import numbers\nfunc f() u64 {\n" +
					"    a series i64 := numbers.make()\n" +
					"    return (series u64(a) * 2)[0]\n}"
				Expect(rewriteStored(ctx, src)).To(Equal(v1.Result{
					Text: src, Parsed: true,
					Casts: []v1.Cast{{Text: "series u64(a)", Line: 4, Column: 12}},
				}))
			})
	})

	DescribeTable("Should keep and warn about a cast that no text replaces",
		func(ctx SpecContext, expr string, number bool) {
			src := body(expr)
			res := rewrite(ctx, v1.Source{Text: src, Form: v1.FormProgram})
			Expect(res).To(Equal(v1.Result{Text: src, Parsed: true, Casts: []v1.Cast{
				{Text: expr, Number: number, Line: 8, Column: 9},
			}}))
		},
		Entry("a series of integers to floats", "series f64(raw)", false),
		Entry("a series of floats to integers", "series i64 ms(slows)", false),
		Entry("a series to a wider type", "series i32(raw)", false),
		Entry("a series to a number", "f64(raw)", true),
		Entry("a number to a series", "series i64(rate)", true),
	)

	DescribeTable("Should keep another text",
		func(ctx SpecContext, expr string) {
			src := body(expr)
			res := rewrite(ctx, v1.Source{Text: src, Form: v1.FormProgram})
			Expect(res).To(Equal(v1.Result{Text: src, Parsed: true}))
		},
		Entry("a cast to another rate", "i64 khz(rate)"),
		Entry("a cast with no unit", "i64(rate)"),
		Entry("a cast between time spans", "i64 ms(5s)"),
		Entry("a cast between two other dimensions", "i64 ms(5psi)"),
		Entry("a cast from a time span", "i64 hz(100ms)"),
		Entry("a cast to a type with an unknown unit", "i64 blob(rate)"),
		Entry("a cast of an unknown name", "i64 ms(missing)"),
		Entry("a series cast of an unknown name", "series i64 ms(missing)"),
		Entry("a series of strings, which never compiled", `series str(["a"])`),
	)

	It("Should return each cast with its place and its new text", func(
		ctx SpecContext,
	) {
		res := rewrite(ctx, v1.Source{
			Text:     "{\n    d := i64 ns(x)\n    return f64(d)\n}",
			Form:     v1.FormBody,
			Function: "f",
			Inputs: types.Params{{Name: "x", Type: types.WithUnit(
				types.F64(),
				&types.Unit{Dimensions: types.DimFrequency, Scale: 1, Name: "hz"},
			)}},
			Outputs: types.Params{{Name: "output", Type: types.F64()}},
		})
		Expect(res.Text).
			To(Equal("{\n    d := i64 ns(i64(x))\n    return f64(d)\n}"))
		cast := v1.Cast{
			Text:    "i64 ns(x)",
			NewText: "i64 ns(i64(x))",
			From:    "hz",
			To:      "ns",
			Rate:    true,
			Line:    2,
			Column:  9,
		}
		Expect(res.Casts).To(Equal([]v1.Cast{cast}))
		id := resource.ID{Type: resource.TypeArc, Key: "a"}
		Expect(res.TextSites(id, "f")).To(Equal([]v1.TextSite{{
			Holder: id, Function: "f", Line: 2, Column: 9, Cast: &cast,
		}}))
	})

	DescribeTable("Should report a cast",
		func(cast v1.Cast, message, rest string) {
			got, description := v1.TextSite{
				Holder:   resource.ID{Type: resource.TypeArc, Key: "a"},
				Function: "f",
				Line:     2,
				Column:   9,
				Cast:     &cast,
			}.Report("fill")
			Expect(got).To(Equal(message))
			Expect(description).To(Equal(
				`The text of function "f" of Arc "fill" holds ` + cast.Text +
					" at line 2, column 10. The cast " + rest,
			))
		},
		Entry("from a rate",
			v1.Cast{
				Text: "i64 ns(x)", NewText: "i64 ns(i64(x))",
				From: "hz", To: "ns", Rate: true,
			},
			"Kept the number of a cast to another unit",
			"dropped the unit and kept the number, so 10hz became 10ns, not 100ms. "+
				"The update wrote i64 ns(i64(x)), which gives the same value. To "+
				"run a flow at a rate x, use time.interval(x)."),
		Entry("to another unit",
			v1.Cast{
				Text: "series i64 ms(xs)", NewText: "(xs / 1s * 1ms)",
				From: "s", To: "ms",
			},
			"Kept the number of a cast to another unit",
			"dropped the unit and kept the number, so 1s became 1ms. The update "+
				"wrote (xs / 1s * 1ms), which gives the same value."),
		Entry("to no unit",
			v1.Cast{Text: "series i64(xs)", NewText: "(xs / 1s)", From: "s"},
			"Kept the number of a cast to another unit",
			"dropped the unit and kept the number, so 1s became 1 with no unit. The "+
				"update wrote (xs / 1s), which gives the same value."),
		Entry("to another unit, of a series that the text writes",
			v1.Cast{
				Text: "series i64 ms(xs)", NewText: "(xs / 1s * 1ms)",
				From: "s", To: "ms", Shared: true,
			},
			"Kept the number of a cast to another unit",
			"dropped the unit and kept the number, so 1s became 1ms. The update "+
				"wrote (xs / 1s * 1ms), which gives the same value. The result of the "+
				"cast was the same series as its operand, so a write to an element of "+
				"one changed both. It is now a copy, so such a write changes only one."),
		Entry("that no text replaces",
			v1.Cast{Text: "series f64(xs)"},
			"Kept a cast that Arc no longer has",
			"did not convert the elements: it read their bytes as the other type. "+
				"Arc no longer does this, and the update has no text with the same "+
				"value. The Arc does not compile with the cast. Write the value that "+
				"you need there."),
		Entry("of a value of unknown type",
			v1.Cast{Text: "i64 s(m.x())", To: "s", Unread: true},
			"Could not check a cast to a time span",
			"reads a value of unknown type, since an import of the Arc failed. If the "+
				"value is a rate, the result changes: 10hz became 10s, and now becomes "+
				"100ms. To keep the number of a rate x, write a cast such as "+
				"i64 s(i64(x))."),
		Entry("between a series and a number",
			v1.Cast{Text: "f64(xs)", Number: true},
			"Kept a cast that Arc no longer has",
			"went between a series and a number, so it gave a wrong value. Arc no "+
				"longer does this, and the update has no text with the same value. "+
				"The Arc does not compile with the cast. Write the value that you "+
				"need there."),
	)

	It("Should report a series that the cast shared", func() {
		message, description := v1.TextSite{
			Holder: resource.ID{Type: resource.TypeArc, Key: "a"},
			Line:   2,
			Column: 9,
			Cast: &v1.Cast{
				Text: "series i64 ms(xs)", NewText: "(xs * 1ms)", Shared: true,
			},
		}.Report("fill")
		Expect(message).To(Equal("Replaced a cast with a copy of the series"))
		Expect(description).To(Equal(
			`The text of Arc "fill" holds series i64 ms(xs) at line 2, column 10. The ` +
				"result of the cast was the same series as its operand, so a write to " +
				"an element of one changed both. It is now a copy, so such a write " +
				"changes only one. The update wrote (xs * 1ms).",
		))
	})

	It("Should rewrite a calculation, whose first line moves", func(ctx SpecContext) {
		res := rewrite(ctx, v1.Source{
			Text: "return temp * f64(i64 ms(10hz)) +\n  f64(i64 ms(20hz))",
			Form: v1.FormCalculation,
		})
		Expect(res.Text).To(Equal(
			"return temp * f64(i64 ms(i64(10hz))) +\n  f64(i64 ms(i64(20hz)))",
		))
		Expect(res.Casts[0].Column).To(Equal(18))
	})

	It("Should keep a text that does not parse", func(ctx SpecContext) {
		res := rewrite(
			ctx,
			v1.Source{Text: "x := := i64 ms(10hz)", Form: v1.FormProgram},
		)
		Expect(res).To(Equal(v1.Result{Text: "x := := i64 ms(10hz)"}))
	})
})
