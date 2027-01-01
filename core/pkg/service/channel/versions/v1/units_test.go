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
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/stl"
	stlerrors "github.com/synnaxlabs/arc/stl/errors"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/stateful"
	"github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/tetratelabs/wazero"
)

var _ = Describe("Units in Casts", func() {
	const module = "export func gap(v f64 V, i f64 A) f64 m { return f64 m(v * i) }"

	rewriteAs := func(ctx SpecContext, src v1.Source) string {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		renames := MustSucceed(v1.DashRename(db, map[v1.Key]v1.TextChannel{
			1: {Name: "sensor", DataType: telem.Float32T},
		}))
		c := v1.NewStoredCasts(renames, stl.NewSymbols(), func(
			_ context.Context, path string,
		) (string, error) {
			if path != "m" {
				return "", symbol.ErrModuleNotFound
			}
			return module, nil
		})
		res := MustSucceed(c.RewriteAll(ctx, []v1.Source{src}))[0]
		Expect(res.Parsed).To(BeTrue())
		Expect(res.Casts).To(BeEmpty())
		return res.Text
	}
	rewrite := func(ctx SpecContext, raw string) string {
		GinkgoHelper()
		return rewriteAs(ctx, v1.Source{Text: raw, Form: v1.FormProgram})
	}
	// call compiles raw and returns what its function f gives for 7.
	call := func(ctx SpecContext, raw string) float64 {
		GinkgoHelper()
		upgraded := rewriteAs(ctx, v1.Source{Text: module, Form: v1.FormModule})
		loader := text.NewLoader(text.LoaderConfig{
			Source: func(context.Context, string) (text.Module, error) {
				return text.Module{Text: text.Text{Raw: upgraded}}, nil
			},
			Ambient: stl.NewSymbols,
		})
		root := symbol.NewRoot(nil, stl.NewSymbols(), symbol.WithModules(loader))
		program := MustSucceed(arc.CompileText(ctx, arc.Text{Raw: raw}, root))
		r := wazero.NewRuntime(ctx)
		defer func() { Expect(r.Close(ctx)).To(Succeed()) }()
		stringsState, seriesState := strings.NewProgramState(), series.NewProgramState()
		stringsHost := MustSucceed(strings.NewHost(ctx, r, stringsState, nil))
		MustSucceed(stateful.NewHost(ctx, r, seriesState, stringsState))
		MustSucceed(series.NewHost(ctx, r, seriesState, stringsState))
		MustSucceed(stlmath.NewHost(ctx, r))
		MustSucceed(stlerrors.NewHost(ctx, r, nil))
		guest := MustSucceed(r.Instantiate(ctx, program.WASM))
		stringsHost.SetMemory(guest.Memory())
		results := MustSucceed(
			guest.ExportedFunction("f").Call(ctx, math.Float64bits(7)),
		)
		return math.Float64frombits(results[0])
	}
	// body returns a program whose function f holds lines, with a value of each unit
	// that they read. f gets 7.
	body := func(lines string) string {
		return "import m\nfunc power(v f64 V, i f64 A) f64 { return f64(v * i) }\n" +
			"func f(x f64) f64 {\n    p f64 psi := f64 psi(x)\n" +
			"    p_bar f64 bar := 3.0bar\n    v f64 V := f64 V(x)\n    i := 2.0A\n" +
			"    d f64 m := f64 m(x)\n    r f64 hz := f64 hz(x)\n" +
			"    dt i64 ns := 5000000ns\n" +
			"    s series f64 psi := [f64 psi(x), 2psi]\n    " + lines + "\n}"
	}

	// Each number is the one that Core 0.62.2 gives for the first text. Its psi was off
	// by
	// 4 parts in 10 million.
	DescribeTable("Should keep the number of each operator that gave no unit",
		func(ctx SpecContext, lines, expected string, number float64) {
			res := rewrite(ctx, body(lines))
			Expect(res).To(Equal(body(expected)))
			Expect(call(ctx, res)).To(BeNumerically("~", number, number*1e-6))
			Expect(rewrite(ctx, res)).To(Equal(res))
		},
		Entry("a product", "return v * i", "return f64(v * i)", 14.0),
		Entry("a quotient", "return 3 / 2s", "return f64(3 / 2s)", 1.5),
		Entry("a power", "return d ^ 2", "return f64(d ^ 2)", 49.0),
		Entry("a sum with a product",
			"t := p + p * 2s\n    return f64(t)",
			"t := p + f64(p * 2s)\n    return f64(t)", 21.0),
		Entry("a comparison with a rate",
			"if 1000000000 / dt > 300hz { return 1 }\n    return 2",
			"if i64(1000000000 / dt) > 300hz { return 1 }\n    return 2", 2.0),
		Entry("a variable in another unit",
			"late i64 ms := 10 / 2s\n    return f64(late)",
			"late i64 ms := i64(10 / 2s)\n    return f64(late)", 5.0),
		Entry("a placeholder",
			"if f\"{p * 2s}\" == \"14\" { return 1 }\n    return 0",
			"if f\"{f64(p * 2s)}\" == \"14\" { return 1 }\n    return 0", 1.0),
		Entry("the result of a module",
			"return m.gap(v, i) * 2s",
			"return f64(m.gap(v, i) * 2s)", 28.0),
		Entry("the number type of the whole chain",
			"return 10 / 4s * 3.0", "return f64(10 / 4s) * 3.0", 7.5),
		Entry("a second operator with a unit",
			"return p * 2s / 1s", "return f64(f64(p * 2s) / 1s)", 14.0),
		Entry("a later unit that converts",
			"return d * 2s / 3s / 1km", "return f64(f64(f64(d * 2s) / 3s) / 1km)",
			14.0/3),
		Entry("a product of a percent",
			"return p * 50pct", "return f64(p * 50pct)", 350.0),
		Entry("a quotient by a percent after a rate times a time span",
			"return r * 2s / 3pct", "return f64(f64(r * 2s) / 3pct)", 14.0/3),
		Entry("a sum of a percent and a rate times a time span",
			"return f64(r * 2s + 5pct)", "return f64(f64(r * 2s) + 5pct)", 19.0),
		Entry("a product in a cast to another unit",
			"return f64(f64 m(v * i))", "return f64(f64 m(f64(v * i)))", 14.0),
		Entry("a product after a remainder",
			"n := 7psi % 4psi * 2s\n    return f64(n)",
			"n := i64(7psi % 4psi * 2s)\n    return f64(n)", 6.0),
		Entry("a product in parentheses",
			"return p * (2 * 3s)", "return f64(p * (2 * 3s))", 42.0),
		Entry("an operator inside another one",
			"return p * (v * i) * 2s", "return f64(p * (f64(v * i)) * 2s)", 196.0),
		Entry("a product that a later product converts",
			"a := v * i\n    q f64 kPa := a * p_bar\n    return f64(q)",
			"a := f64(v * i)\n    q f64 kPa := a * p_bar\n    return f64(q)", 4200.0),
		Entry("a compound product, which takes two changes",
			"p *= 2s\n    return f64(p)", "p = f64(p * 2s)\n    return f64(p)", 14.0),
		Entry("a compound quotient",
			"p /= 2s\n    return f64(p)", "p = f64(p / 2s)\n    return f64(p)", 3.5),
		Entry("a compound product that converts",
			"p_bar *= p\n    return f64(p_bar)",
			"p_bar = f64(p_bar * p)\n    return f64(p_bar)", 304.5791296578851),
		Entry("a compound ratio",
			"p /= 1bar\n    return f64(p)", "p = p / 1bar\n    return f64(p)",
			0.4826332),
		Entry("a compound product with a sum",
			"p *= 2s + 1s\n    return f64(p)",
			"p = f64(p * (2s + 1s))\n    return f64(p)", 21.0),
		Entry("a compound quotient of an integer",
			"n i32 m := 7\n    n /= 2s\n    return f64(n)",
			"n i32 m := 7\n    n = i32(n / 2s)\n    return f64(n)", 3.0),
		Entry("a compound product of an element",
			"s[0] *= 2s\n    return f64(s[0])",
			"s[0] = f64(s[0] * 2s)\n    return f64(s[0])", 14.0),
		Entry("a compound product of a series",
			"s *= 2s\n    return f64(s[0])",
			"s = s / 1psi * (2s / 1s)\n    return f64(s[0])", 14.0),
		Entry("a product of a series",
			"t series f64 := s * 2s\n    return t[0]",
			"t series f64 := s / 1psi * (2s / 1s)\n    return t[0]", 14.0),
		Entry("a product of a series that converts",
			"t series f64 := s * 2bar\n    return t[0]",
			"t series f64 := s / 1psi * (2bar / 1psi)\n    return t[0]",
			203.05275310525676),
		Entry("a quotient by a series",
			"t series f64 := 21 / s\n    return t[0]",
			"t series f64 := 21 / (s / 1psi)\n    return t[0]", 3.0),
	)

	DescribeTable("Should keep a text that loses no unit",
		func(ctx SpecContext, lines string) {
			raw := body(lines)
			Expect(rewrite(ctx, raw)).To(Equal(raw))
		},
		Entry("no unit", "y := x * 2 / 3 ^ 2 // a * b\n    y *= 2\n    return y"),
		Entry("a ratio", "return 3h / 2h"),
		Entry("a ratio that converts", "return p / 2bar * 100"),
		// A v0.62 Core gave 60, a wrong number that the upgrade does not keep.
		Entry("a ratio of literals that a variable with a unit takes",
			"ratio := 3h / 2h\n    late i64 min := ratio\n    return f64(late)"),
		Entry("a factor", "q f64 psi := p * 2 / 3\n    return f64(q)"),
		Entry("a cast with no unit", "return f64((p * 2s))"),
		Entry("a series ratio", "t series f64 := s / 1psi * 2\n    return t[0]"),
	)

	It("Should cast to the number type of a calculation", func(ctx SpecContext) {
		res := rewriteAs(ctx, v1.Source{
			Text: "return sensor * (10 / 4s)", Form: v1.FormCalculation,
		})
		Expect(res).To(Equal("return sensor * (f32(10 / 4s))"))
		Expect(call(
			ctx,
			"func f(x f64) f64 {\n    sensor := f32(x)\n    return f64(calc(sensor))\n}\n"+
				"func calc(sensor f32) f32 { "+res+" }",
		)).To(Equal(17.5))
	})

	It("Should change each operator at most twice", func(ctx SpecContext) {
		raw := "func f() {\n    a := 2V\n    a *= 3A\n    a *= 4A\n}"
		Expect(rewrite(ctx, raw)).To(Equal(
			"func f() {\n    a := 2V\n    a = i64(a * 3A)\n    a = i64(a * 4A)\n}",
		))
	})

	It("Should cast in a flow", func(ctx SpecContext) {
		Expect(rewrite(ctx, "f64 m(sensor) * 2s -> sensor")).
			To(Equal("f64(f64 m(sensor) * 2s) -> sensor"))
	})

	It("Should cast in a module", func(ctx SpecContext) {
		Expect(rewriteAs(ctx, v1.Source{Text: module, Form: v1.FormModule})).To(Equal(
			"export func gap(v f64 V, i f64 A) f64 m { return f64 m(f64(v * i)) }",
		))
	})

	It("Should keep a text that does not parse", func(ctx SpecContext) {
		c := v1.Casts{Ambient: stl.NewSymbols()}
		raw := "func f() { x := 2V * 3A * }"
		Expect(c.RewriteAll(ctx, []v1.Source{{Text: raw, Form: v1.FormProgram}})).
			To(Equal([]v1.Result{{Text: raw}}))
	})
})
