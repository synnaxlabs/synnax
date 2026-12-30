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
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("RateCasts", func() {
	rewrite := func(ctx SpecContext, src v1.Source) v1.Result {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		renames := MustSucceed(v1.DashRename(db, map[v1.Key]v1.TextChannel{
			1: {Name: "temp", DataType: telem.Float64T},
		}))
		c := v1.RateCasts{Renames: renames, Ambient: stl.NewSymbols()}
		return MustSucceed(c.RewriteAll(ctx, []v1.Source{src}))[0]
	}
	// body returns a program whose function holds expr on its last line.
	body := func(expr string) string {
		return "func f() {\n    rate := 10hz\n    slow f64 hz := 2.7hz\n" +
			"    rates := [10hz, 20hz]\n    slows := [2.5hz, 4.7hz]\n    y := " +
			expr + "\n}"
	}

	DescribeTable(
		"Should keep the number of the rate",
		func(ctx SpecContext, expr, expected string) {
			res := rewrite(ctx, v1.Source{Text: body(expr), Form: v1.FormProgram})
			Expect(res.Parsed).To(BeTrue())
			Expect(res.Text).To(Equal(body(expected)))
			again := rewrite(ctx, v1.Source{Text: res.Text, Form: v1.FormProgram})
			Expect(again).To(Equal(v1.Result{Text: res.Text, Parsed: true}))
		},
		Entry("a literal", "i64 ms(10hz)", "i64 ms(i64(10hz))"),
		Entry("a scaled literal", "i64 ns(5khz)", "i64 ns(i64(5khz))"),
		Entry("a float literal", "f64 ms(2.5hz)", "f64 ms(f64(2.5hz))"),
		Entry("a variable", "i64 ms(rate)", "i64 ms(i64(rate))"),
		Entry("a float variable", "i64 ms(slow)", "i64 ms(i64(slow))"),
		Entry("a narrow target", "u8 s(rate)", "u8 s(u8(rate))"),
		Entry(
			"an expression",
			"-i64 ms(rate * 2) + 5ms",
			"-i64 ms(i64(rate * 2)) + 5ms",
		),
		Entry("an element", "i64 ms(rates[1])", "i64 ms(i64(rates[1]))"),
		Entry("a cast in a cast", "i64 ms(i64 hz(i64 ms(rate)))",
			"i64 ms(i64(i64 hz(i64 ms(i64(rate)))))"),
		Entry("two in one line", "i64 ms(rate) + i64 ms(slow)",
			"i64 ms(i64(rate)) + i64 ms(i64(slow))"),
		Entry("a placeholder after a wide character",
			`f"é° {i64 ms(rate)} {i64 ms(rate)}"`,
			`f"é° {i64 ms(i64(rate))} {i64 ms(i64(rate))}"`),
		Entry("a series literal", "series i64 ms([10hz, rate])",
			"[i64 ms(i64(10hz)), i64 ms(i64(rate))]"),
		Entry("a float series literal", "series f64 s([2.5hz])",
			"[f64 s(f64(2.5hz))]"),
		Entry("a series variable", "(series i64 ms(rates))[1]",
			"((rates / 1hz * 1ms))[1]"),
		Entry("a series of floats", "series f64 s(slows)",
			"(slows / 1.0hz * 1.0s)"),
		Entry("a series with an operator", "series i64 ms(rates + 1hz)",
			"((rates + 1hz) / 1hz * 1ms)"),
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
		cast := v1.RateCast{
			Text:    "i64 ns(x)",
			NewText: "i64 ns(i64(x))",
			Unit:    "ns",
			Line:    2,
			Column:  9,
		}
		Expect(res.RateCasts).To(Equal([]v1.RateCast{cast}))
		id := resource.ID{Type: resource.TypeArc, Key: "a"}
		sites := res.TextSites(id, "f")
		Expect(sites).To(Equal([]v1.TextSite{{
			Holder: id, Function: "f", Line: 2, Column: 9, RateCast: &cast,
		}}))
		message, description := sites[0].Report("fill")
		Expect(message).To(Equal("Kept the number of a rate in a cast to a time span"))
		Expect(description).To(Equal(
			`The text of function "f" of Arc "fill" holds i64 ns(x) at line 2, ` +
				`column 10. The cast kept the number of the rate, so 10hz became ` +
				`10 ns, not 100 ms. The upgrade wrote i64 ns(i64(x)), which gives ` +
				`the same value. For the period of a rate x, use time.interval(x).`,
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
		Expect(res.RateCasts[0].Column).To(Equal(18))
	})

	It("Should warn about a series cast to another number type and keep it", func(
		ctx SpecContext,
	) {
		src := body("series f64 ms(rates)")
		res := rewrite(ctx, v1.Source{Text: src, Form: v1.FormProgram})
		Expect(res.Text).To(Equal(src))
		cast := v1.RateCast{
			Text: "series f64 ms(rates)", Unit: "ms", Line: 6, Column: 9,
		}
		Expect(res.RateCasts).To(Equal([]v1.RateCast{cast}))
		message, description := v1.TextSite{
			Holder:   resource.ID{Type: resource.TypeArc, Key: "a"},
			Line:     6,
			Column:   9,
			RateCast: &cast,
		}.Report("fill")
		Expect(message).To(Equal("Kept a cast from rates to time spans"))
		Expect(description).To(ContainSubstring("did not change the text"))
	})

	It("Should keep a text that does not parse", func(ctx SpecContext) {
		res := rewrite(
			ctx,
			v1.Source{Text: "x := := i64 ms(10hz)", Form: v1.FormProgram},
		)
		Expect(res).To(Equal(v1.Result{Text: "x := := i64 ms(10hz)"}))
	})
})
