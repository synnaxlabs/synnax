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
	stdstrings "strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	stlerrors "github.com/synnaxlabs/arc/stl/errors"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/stateful"
	"github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/symbol"
	symboltest "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/tetratelabs/wazero"
)

var _ = Describe("Units in Casts", func() {
	const module = "export limit := 3.0psi\n" +
		"export func gap(v f64 V, i f64 A) f64 m { return f64 m(v * i) }"
	sensor := symboltest.StaticResolver{{
		Name: "sensor", Kind: symbol.KindChannel, ID: 1, Type: types.Chan(types.F32()),
	}}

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
	// execute compiles raw and returns what its exported function name gives for args.
	// The channel sensor holds 7.
	execute := func(ctx SpecContext, raw, name string, args ...uint64) float64 {
		GinkgoHelper()
		upgraded := rewriteAs(ctx, v1.Source{Text: module, Form: v1.FormModule})
		loader := text.NewLoader(text.LoaderConfig{
			Source: func(context.Context, string) (text.Module, error) {
				return text.Module{Text: text.Text{Raw: upgraded}}, nil
			},
			Ambient: stl.NewSymbols,
		})
		root := symbol.NewRoot(sensor, stl.NewSymbols(), symbol.WithModules(loader))
		program := MustSucceed(arc.CompileText(ctx, arc.Text{Raw: raw}, root))
		r := wazero.NewRuntime(ctx)
		defer func() { Expect(r.Close(ctx)).To(Succeed()) }()
		stringsState, seriesState := strings.NewProgramState(), series.NewProgramState()
		stringsHost := MustSucceed(strings.NewHost(ctx, r, stringsState, nil))
		MustSucceed(stateful.NewHost(ctx, r, seriesState, stringsState))
		MustSucceed(series.NewHost(ctx, r, seriesState, stringsState))
		MustSucceed(stlmath.NewHost(ctx, r))
		MustSucceed(stlerrors.NewHost(ctx, r, nil))
		channelState := channels.NewProgramState(nil, nil)
		channelState.Ingest(
			telem.Frame[uint32]{}.Append(1, telem.NewSeriesV[float32](7)),
		)
		MustSucceed(channels.NewHost(ctx, r, channelState, stringsState))
		guest := MustSucceed(r.Instantiate(ctx, program.WASM))
		stringsHost.SetMemory(guest.Memory())
		results := MustSucceed(guest.ExportedFunction(name).Call(ctx, args...))
		return math.Float64frombits(results[0])
	}
	// call compiles raw and returns what its function f gives for 7.
	call := func(ctx SpecContext, raw string) float64 {
		GinkgoHelper()
		return execute(ctx, raw, "f", math.Float64bits(7))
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
	// by 4 parts in 10 million.
	DescribeTable("Should keep the number that a v0.62 Core gave",
		func(ctx SpecContext, lines, expected string, number float64) {
			res := rewrite(ctx, body(lines))
			Expect(res).To(Equal(body(expected)))
			Expect(call(ctx, res)).
				To(BeNumerically("~", number, math.Abs(number)*1e-6))
			Expect(rewrite(ctx, res)).To(Equal(res))
		},
		Entry("a product", "return v * i", "return f64(v * i)", 14.0),
		Entry("a quotient", "return 3 / 2s", "return f64(3 / 2s)", 1.5),
		Entry("a product that a plain variable takes later",
			"total := 0.0\n    total = v * i\n    return total",
			"total := 0.0\n    total = f64(v * i)\n    return total", 14.0),
		Entry("a quotient that a plain variable takes later",
			"total $= 0\n    total = 10 / 2s\n    return f64(total)",
			"total $= 0\n    total = i64(10 / 2s)\n    return f64(total)", 5.0),
		Entry("a power", "return d ^ 2", "return f64(d ^ 2)", 49.0),
		Entry("a power by a quotient",
			"q := f64 pct(x)\n    return q ^ (1/2)",
			"q := f64 pct(x)\n    return f64(q ^ (1/2))", 2.6457513),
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
		Entry("a constant of a module",
			"return m.limit * 2s", "return f64(m.limit * 2s)", 6.0),
		Entry("the number type of the whole chain",
			"return 10 / 4s * 3.0", "return f64(10 / 4s) * 3.0", 7.5),
		Entry("a second operator with a unit",
			"return p * 2s / 1s", "return f64(f64(p * 2s) / 1s)", 14.0),
		Entry("a later unit that converts",
			"return d * 2s / 3s / 1km", "return f64(f64(f64(d * 2s) / 3s) / 1km)",
			14.0/3),
		Entry("units that cancel to another size",
			"return r * 2ms", "return f64(r) * f64(2ms)", 14.0),
		Entry("units that cancel in a cast",
			"return f64(r * 2ms)", "return f64(f64(r) * f64(2ms))", 14.0),
		Entry("units that cancel in a chain",
			"return 3 * r * 2ms / 1s", "return f64(f64(3 * r) * f64(2ms) / 1s)", 42.0),
		Entry("units of whole numbers that cancel",
			"return f64(3hz * 500ms)", "return f64(f64(3hz) * f64(500ms))", 1500.0),
		Entry("units that cancel in a compound product",
			"r *= 2ms\n    return f64(r)", "r = f64(r) * f64(2ms)\n    return f64(r)",
			14.0),
		Entry("a literal in another unit that a later unit cancels",
			"return f64(2.0khz * 3ms * r)",
			"return f64(f64(f64 hz(2.0khz)) * f64(3ms) * r)", 42000.0),
		Entry("units that only a part that does not fit would cancel",
			"return f64((7 + 2.0min - 4.0hz) * 6ms)",
			"return f64((7 + 2.0min - f64(4.0hz)) * 6ms)", 1.8e6),
		Entry("units that a sum with a part that does not fit cancels",
			"return f64(6hz * (7 + 2.0min - 4.0hz))",
			"return f64(f64(6hz) * f64((7 + 2.0min - f64(4.0hz))))", 30.0),
		Entry("units that cancel to 1", "return r * 2s", "return f64(r * 2s)", 14.0),
		Entry("a product of a percent",
			"return p * 50pct", "return f64(p * 50pct)", 350.0),
		Entry("a quotient by a percent after a rate times a time span",
			"return r * 2s / 3pct", "return f64(f64(r * 2s) / 3pct)", 14.0/3),
		Entry("a sum of a percent and a rate times a time span",
			"return f64(r * 2s + 5pct)", "return f64(f64(r * 2s) + 5pct)", 19.0),
		Entry("a power of a literal in a sum with a later unit",
			"return f64(i64 m(2ft ^ 2 * -4 + 10m / -4))",
			"return f64(i64 m(i64(2ft ^ 2) * -4 + 10m / -4))", -18.0),
		Entry("a product of literals in an empty series",
			"ys := []\n    ys = [10mV * 4.0]\n    return f64(ys[0] * 4.0V)",
			"ys := []\n    ys = [10mV * 4.0]\n    return f64(ys[0] * 4.0V)", 160.0),
		Entry("a chain of literals in a cast",
			"return f64(2ft * 3m / 1s)",
			"return f64(f64(f64 m(2ft) * 3m) / 1s)", 1.8288),
		Entry("a product in a cast to another unit",
			"return f64(f64 m(v * i))", "return f64(f64 m(f64(v * i)))", 14.0),
		Entry("a quotient of literals in a cast to a unit",
			"return f64(f64 bar(4V / 3A))", "return f64(f64 bar(f64(4V / 3A)))", 4.0/3),
		Entry("a quotient of literals beside another one in a cast",
			"return f64(10kPa / 7min ^ 2)", "return f64(10kPa / f64(7min ^ 2))",
			10.0/49),
		Entry("a quotient of integers in a comparison in a cast",
			"return f64(3s / 2m > 1)", "return f64(i64(3s / 2m) > 1)", 0.0),
		Entry("a ratio of whole numbers before a larger unit",
			"y := 90s / 2s * 6min\n    return f64(y)",
			"y := i64 min(90s) / 2s * 6min\n    return f64(y)", 180.0),
		Entry("a ratio of whole numbers in a remainder",
			"y := 90s / 2s % 4min\n    return f64(y)",
			"y := i64 min(90s) / 2s % 4min\n    return f64(y)", 2.0),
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
		Entry(
			"a literal that starts a chain in another unit",
			"a := 2ft * d * d\n    return f64(a)",
			"a := f64(f64 m(2ft) * d) * d\n    return f64(a)",
			29.8704,
		),
		Entry(
			"a negative literal in parentheses that starts a chain",
			"a := -(-2ft) * d * d\n    return f64(a)",
			"a := f64(-(-f64 m(2ft)) * d) * d\n    return f64(a)",
			29.8704,
		),
		Entry(
			"the base of a power in another unit",
			"a := 3.14159 * 1ft ^ 2 * d\n    return f64(a)",
			"a := 3.14159 * f64(f64 m(1ft) ^ 2) * d\n    return f64(a)",
			2.04304283,
		),
		Entry(
			"the base of a power that starts a chain",
			"a := 1ft ^ 2 * d\n    return f64(a)",
			"a := f64(f64 m(1ft) ^ 2) * d\n    return f64(a)",
			0.65032128,
		),
		Entry(
			"the base of a power in parentheses",
			"a := d * (1ft) ^ 2\n    return f64(a)",
			"a := d * f64((f64 m(1ft)) ^ 2)\n    return f64(a)",
			0.65032128,
		),
		Entry(
			"the base of a power in a sum",
			"a := d + 1ft ^ 2\n    return f64(a)",
			"a := d + f64(f64 m(1ft) ^ 2)\n    return f64(a)",
			7.09290304,
		),
		Entry(
			"the base of a power in a product of literals",
			"a := d * (3.14159 * 1ft ^ 2 / 4)\n    return f64(a)",
			"a := d * (3.14159 * f64(f64 m(1ft) ^ 2) / 4)\n    return f64(a)",
			0.5107607075,
		),
		Entry(
			"the bases of two powers in a difference of literals",
			"a := d * (1ft ^ 2 - 1in ^ 2)\n    return f64(a)",
			"a := d * (f64(f64 m(1ft) ^ 2) - f64(f64 m(1in) ^ 2))\n    return f64(a)",
			0.64580516,
		),
		Entry(
			"the base of a power beside a unit that it does not convert to",
			"a := r * (2.0 * 1ft ^ 2)\n    return f64(a)",
			"a := r * (2.0 * f64(1ft ^ 2))\n    return f64(a)",
			14.0,
		),
		Entry(
			"the base of a power in a cast",
			"a := d * f64(2.0 * 1ft ^ 2)\n    return f64(a)",
			"a := d * f64(2.0 * f64(1ft ^ 2))\n    return f64(a)",
			14.0,
		),
		Entry("the base of a power in an argument beside another one",
			"return power(v, 2.0 * 1mV ^ 2)",
			"return power(v, 2.0 * f64(1mV ^ 2))", 14.0),
		Entry("the base of a power in a comparison",
			"if d > 3ft ^ 2 { return 1 }\n    return 2",
			"if d > f64(f64 m(3ft) ^ 2) { return 1 }\n    return 2", 1.0),
		Entry("the base of a power in a product of literals in a comparison",
			"if d > 9.0 * 1ft ^ 2 { return 1 }\n    return 2",
			"if d > 9.0 * f64(f64 m(1ft) ^ 2) { return 1 }\n    return 2", 1.0),
		Entry("the base of a power that a variable takes",
			"q f64 m := 2.0 * 1ft ^ 2\n    return f64(q)",
			"q f64 m := 2.0 * f64(f64 m(1ft) ^ 2)\n    return f64(q)", 0.18580608),
		Entry("the base of a power that a cast with a unit takes",
			"return f64(f64 m(1ft ^ 2))",
			"return f64(f64 m(f64(f64 m(1ft) ^ 2)))", 0.09290304),
		Entry("the base of a power beside an integer in a cast",
			"return f64(f64 m(1ft ^ 2 * 1m))",
			"return f64(f64 m(f64(f64 m(1ft) ^ 2) * 1m))", 0.09290304),
		Entry("the base of a power that a compound sum takes",
			"p += 1bar ^ 2\n    return f64(p)",
			"p += f64(f64 psi(1bar) ^ 2)\n    return f64(p)", 217.3594537),
		Entry("the base of a power after a product that has no unit",
			"return d * 2ft * 1in ^ 2",
			"return f64(d * 2ft) * f64(f64 m(1in) ^ 2)", 7/0.3048*2*0.00064516),
		Entry("the base of a power after a unit that it does not convert to",
			"a := 10h * 1bar ^ 2 * p\n    return f64(a)",
			"a := f64(10h * f64(1bar ^ 2) * p)\n    return f64(a)", 70.0),
		Entry("the base of a power after a quotient with a unit of its own",
			"q f64 m := 2ft / 0.5 + 4m ^ 2 - 4mm * 10\n    return f64(q)",
			"q f64 m := 2ft / 0.5 + f64(f64 ft(4m) ^ 2) - 4mm * 10\n    return f64(q)",
			53.67263832),
		Entry("the base of a power after a literal in a larger unit",
			"q f64 mm := 4ft + 2ft ^ 2\n    return f64(q)",
			"q f64 mm := f64 mm(4ft) + f64(f64 mm(2ft) ^ 2)\n    return f64(q)",
			372831.36),
		Entry("a quotient in a sum that no declared unit takes",
			"n i64 := 5\n    a := n * 2bar + 2 / 3kPa\n    return f64(a)",
			"n i64 := 5\n    a := n * 2bar + i64(2 / 3kPa)\n    return f64(a)", 10.0),
		Entry("a product of literals beside a number",
			"q f64 m := x - 2in * 1.5ft\n    return f64(q)",
			"q f64 m := x - f64(2in * 1.5ft)\n    return f64(q)", -29.0),
		Entry("a product of literals in a returned sum",
			"return 2ft * 3m + x", "return f64(f64 m(2ft) * 3m) + x", 8.8288),
		Entry("a returned product of literals",
			"return 2ft * 3m", "return f64(2ft * 3m)", 19.68503937),
		Entry("a product of literals in a comparison",
			"if 2m * 10km > x {\n        return 1.0\n    }\n    return 2.0",
			"if f64(2m * 10km) > x {\n        return 1.0\n    }\n    return 2.0", 1.0),
		Entry("numbers beside a literal in a larger unit",
			"q f64 s := 5min + 30 - 10\n    return f64(q)",
			"q f64 s := f64 s(5min) + 30 - 10\n    return f64(q)", 320.0),
		Entry("a remainder of a product",
			"n i32 psi := 900\n    k i32 bar := 4\n    y := n * n * k % 4 - n\n"+
				"    return f64(y)",
			"n i32 psi := 900\n    k i32 bar := 4\n    y := i32(n * n) * k % 4 - n\n"+
				"    return f64(y)", -900.0),
		Entry("a product of literals in the base of a power in a cast",
			"return f64((2ft * 3m) ^ 2)",
			"return f64((f64(f64 m(2ft) * 3m)) ^ 2)", 3.34450944),
		Entry("the base of a power in a series with a declared unit",
			"t series f64 mm := [d, 4ft ^ 2]\n    return f64(t[1])",
			"t series f64 mm := [d, f64(f64 mm(4ft) ^ 2)]\n    return f64(t[1])",
			1486448.64),
		Entry("the base of a power in a series with no declared unit",
			"t := [d, 4ft ^ 2]\n    return f64(t[1])",
			"t := [d, f64(f64 m(4ft) ^ 2)]\n    return f64(t[1])", 1.48644864),
		Entry("a compound product",
			"p *= 2s\n    return f64(p)", "p = f64(p * 2s)\n    return f64(p)", 14.0),
		Entry("a compound quotient",
			"p /= 2s\n    return f64(p)", "p = f64(p / 2s)\n    return f64(p)", 3.5),
		Entry("a compound product that converts",
			"p_bar *= p\n    return f64(p_bar)",
			"p_bar = f64(p_bar * p)\n    return f64(p_bar)", 304.5791296578851),
		Entry("a compound quotient of a plain variable",
			"y := x\n    y /= 2s\n    return y",
			"y := x\n    y = f64(y / 2s)\n    return y", 3.5),
		Entry("a number beside a larger unit in a compound sum",
			"p += 2bar + 3\n    return f64(p)",
			"p += f64 psi(2bar) + 3\n    return f64(p)", 39.00755),
		Entry("a number beside a larger unit in a compound ratio",
			"p /= 2bar + 3\n    return f64(p)",
			"p /= f64 psi(2bar) + 3\n    return f64(p)", 0.2186984),
		Entry("a compound product with a sum",
			"p *= 2s + 1s\n    return f64(p)",
			"p = f64(p * (2s + 1s))\n    return f64(p)", 21.0),
		Entry(
			"a compound product after a comment",
			"p // a\n        *= 2s + // b\n        1s\n    return f64(p)",
			"p // a\n        = f64(p * (2s + // b\n        1s))\n    return f64(p)",
			21.0,
		),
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
		Entry("a cast of a product of a series",
			"t := series f64(s * 2s)\n    return f64(t[0])",
			"t := (s / 1psi * (2s / 1s))\n    return f64(t[0])", 14.0),
		Entry("a product of a series that converts",
			"t series f64 := s * 2bar\n    return t[0]",
			"t series f64 := s / 1psi * (2bar / 1psi)\n    return t[0]",
			203.05275310525676),
		Entry("a product of a series with units that cancel",
			"t series f64 := [r] * 2ms\n    return t[0]",
			"t series f64 := [r] / 1hz * (2ms / 1ms)\n    return t[0]", 14.0),
		Entry("a power in a sum with a series",
			"t := s + 2kPa * 1.5s ^ 2\n    return f64(t[0])",
			"t := s + 2kPa * f64(1.5s ^ 2)\n    return f64(t[0])", 52.76330105),
		Entry("a quotient by a series",
			"t series f64 := 21 / s\n    return t[0]",
			"t series f64 := 21 / (s / 1psi)\n    return t[0]", 3.0),
		Entry("a literal that starts a product of a series",
			"t := 3.0ft * s * 1m\n    return f64(t[0])",
			"t := f64 m(3.0ft) / 1m * (s / 1psi) * 1m\n    return f64(t[0])", 6.4008),
		Entry("a unit that a sum of a plain variable does not fit",
			"return f64(x - 5mA - 0.5mV)", "return f64(x - 5mA - f64(0.5mV))", 1.5),
		Entry("a later unit that converts to the unit of the sum",
			"return f64(x + 5mA + 0.5V + 2A)",
			"return f64(x + 5mA + f64(0.5V) + 2A)", 2012.5),
		Entry("a product that a sum does not fit",
			"return f64(x + p - 3V * 2)", "return f64(x + p - f64(3V * 2))", 8.0),
		Entry("a whole number that a sum of literals does not fit",
			"return f64(7 - 3.5hz + 5ms + 2.5bar)",
			"return f64(7 - 3.5hz + f64(5ms) + f64(2.5bar))", 11.0),
		Entry("a literal with a fraction that a sum of whole numbers does not fit",
			"y := 7 - 3hz + 2.5bar\n    return f64(y)",
			"y := 7 - 3hz + f64(2.5bar)\n    return f64(y)", 6.5),
		Entry("a whole number that a sum with a plain variable does not fit",
			"y := x - 5mA - 11ft\n    return f64(y)",
			"y := x - 5mA - f64(11ft)\n    return f64(y)", -9.0),
		Entry("a unit that a literal before a plain variable does not fit",
			"y := 8s - x - 2ft\n    return f64(y)",
			"y := 8s - x - f64(2ft)\n    return f64(y)", -1.0),
		Entry("a remainder that a product does not fit",
			"n i32 psi := 7\n    return f64(n * 3 % 4s)",
			"n i32 psi := 7\n    return f64(n * 3 % i32(4s))", 1.0),
		Entry("a remainder of literals that do not fit",
			"y := 100 % 7s % 4bar\n    return f64(y)",
			"y := 100 % 7s % i64(4bar)\n    return f64(y)", 2.0),
		Entry("a unit that a compared sum does not fit",
			"if x + 5A + 3V > 14A {\n        return 1.0\n    }\n    return 2.0",
			"if x + 5A + f64(3V) > 14A {\n        return 1.0\n    }\n    return 2.0",
			1.0),
		Entry("a series that a sum does not fit",
			"t := x + 5A + s\n    return f64(t[1])",
			"t := x + 5A + (s / 1psi)\n    return f64(t[1])", 14.0),
		Entry("a literal that starts a compound product of a series",
			"s *= 3.0ft / s * d\n    return f64(s[0])",
			"s = s / 1psi * ((f64 m(3.0ft) / 1m / (s / 1psi) * d) / 1m)\n"+
				"    return f64(s[0])", 6.4008),
	)

	DescribeTable("Should keep a text that loses no unit",
		func(ctx SpecContext, lines string) {
			raw := body(lines)
			Expect(rewrite(ctx, raw)).To(Equal(raw))
		},
		Entry("no unit", "y := x * 2 / 3 ^ 2 // a * b\n    y *= 2\n    return y"),
		Entry("a ratio", "return 3h / 2h"),
		Entry("a ratio that converts", "return p / 2bar * 100"),
		Entry("a compound factor", "p *= 2\n    p /= 4\n    return f64(p)"),
		Entry("a compound ratio", "p /= 1psi\n    p /= 1bar\n    return f64(p)"),
		// A v0.62 Core refused each of the next three, and could still store it.
		Entry("a compound product of a plain variable",
			"y := x\n    y *= 2s\n    return y"),
		Entry("a compound product and quotient of a module member",
			"m.limit *= 2s\n    m.limit /= 2s\n    return x"),
		Entry("a compound product and quotient of a channel path",
			"'sensor' *= 2s\n    'sensor' /= 2s\n    return x"),
		// A v0.62 Core refused the next two also.
		Entry("a unit that does not fit the first operand of a sum",
			"return f64(p + 5V)"),
		Entry("a remainder of two units that do not fit",
			"n i32 psi := 7\n    return f64(n % 4s)"),
		// A v0.62 Core gave 60, a wrong number that the upgrade does not keep.
		Entry("a ratio of literals that a variable with a unit takes",
			"ratio := 3h / 2h\n    late i64 min := ratio\n    return f64(late)"),
		Entry("a ratio of fractions before a larger unit",
			"y := 1.5s / 2s * 6min\n    return f64(y)"),
		Entry("a ratio of whole numbers before a number",
			"y := 5min / 2s * 3\n    return f64(y)"),
		Entry("a sum that converts", "q f64 psi := p_bar + p\n    return f64(q)"),
		// A v0.62 Core read the ratio in kPa. A series has no cast that gives it back.
		Entry("a sum of a series and a ratio",
			"t := s + 2kPa / 1kPa - 2.0kPa\n    return f64(t[0])"),
		Entry("a factor", "q f64 psi := p * 2 / 3\n    return f64(q)"),
		Entry("a cast with no unit", "return f64((p * 2s))"),
		Entry("a series ratio", "t series f64 := s / 1psi * 2\n    return t[0]"),
	)

	It(
		"Should keep the unit of a returned power",
		func(ctx SpecContext) {
			program := body("return f64(g())") + "\nfunc g() f64 m { return "
			res := rewrite(ctx, program+"2ft ^ 2 }")
			Expect(res).To(Equal(program + "f64(2ft ^ 2) }"))
			Expect(call(ctx, res)).To(Equal(4.0))
		},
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

	DescribeTable("Should keep the type of a calculation with more than one return",
		func(ctx SpecContext, raw, expected, t string, number float64) {
			res := rewriteAs(ctx, v1.Source{Text: raw, Form: v1.FormCalculation})
			Expect(res).To(Equal(expected))
			Expect(rewriteAs(ctx, v1.Source{Text: res, Form: v1.FormCalculation})).
				To(Equal(res))
			block := MustSucceed(parser.ParseBlock("{" + res + "}"))
			aCtx := acontext.NewRoot(ctx, block, symbol.NewRoot(sensor, nil))
			Expect(statement.AnalyzeFunctionBody(aCtx).String()).To(Equal(t))
			Expect(call(
				ctx,
				"func f(x f64) f64 { return f64(calc(f32(x))) }\n"+
					"func calc(sensor f32) "+t+" { "+res+" }",
			)).To(BeNumerically("~", number, 1e-6))
		},
		Entry("the type of a channel",
			"if sensor > 9 { return sensor }\nreturn 10 / 4s",
			"if sensor > 9 { return sensor }\nreturn f32(10 / 4s)", "f32", 2.5),
		Entry(
			"the type of a cast",
			"if sensor > 9 { return i32(sensor) }\nreturn 1 - 10 / 4s",
			"if sensor > 9 { return i32(sensor) }\nreturn 1 - i32(10 / 4s)",
			"i32",
			-1.0,
		),
		Entry("the type of a literal",
			"if sensor > 9 { return 2.5 } else { return (3 / 2s) }",
			"if sensor > 9 { return 2.5 } else { return (f64(3 / 2s)) }", "f64", 1.5),
		Entry("a literal that loses no unit",
			"if sensor > 9 { return f64 psi(sensor) }\nreturn 2.5",
			"if sensor > 9 { return f64 psi(sensor) }\nreturn 2.5", "f64 psi", 2.5),
		Entry("the unit of a return after the literal",
			"if sensor > 1 { return 2.5 / 2s }\nreturn 10 * f64 psi(sensor)",
			"if sensor > 1 { return f64 psi(f64(2.5 / 2s)) }\n"+
				"return 10 * f64 psi(sensor)", "f64 psi", 1.25),
		Entry("the unit of a return after many literals",
			stdstrings.Repeat("if sensor > 1 { return 2.5 / 2s }\n", 20)+
				"return f64 psi(sensor)",
			stdstrings.Repeat("if sensor > 1 { return f64 psi(f64(2.5 / 2s)) }\n", 20)+
				"return f64 psi(sensor)", "f64 psi", 1.25),
		Entry("the unit of a return before a whole number",
			"if sensor > 9 { return f64 psi(sensor) }\nreturn 7 / 2s",
			"if sensor > 9 { return f64 psi(sensor) }\nreturn f64 psi(f64(7 / 2s))",
			"f64 psi", 3.5),
		Entry("the unit of a return of a whole number",
			"if sensor > 9 { return i32 psi(sensor) }\nreturn 5.0 / 2s",
			"if sensor > 9 { return i32 psi(sensor) }\nreturn i32 psi(i32(5.0 / 2s))",
			"i32 psi", 2.0),
		Entry("the unit of a return in the other branch",
			"if sensor > 9 { return f64 V(sensor) } else { return 1 - 5 / 2s }",
			"if sensor > 9 { return f64 V(sensor) } else { "+
				"return f64 V(1 - f64(5 / 2s)) }", "f64 V", -1.5),
		Entry("the unit of a return in another unit than the literal",
			"if sensor > 9 { return f64 m(sensor) }\nreturn 2km * (3 / 2s)",
			"if sensor > 9 { return f64 m(sensor) }\nreturn f64 m(2km * (f64(3 / 2s)))",
			"f64 m", 3000.0),
	)

	It("Should cast a literal that a graph function returns", func(ctx SpecContext) {
		res := rewriteAs(ctx, v1.Source{
			Text: "{ return 10 / 4s }", Form: v1.FormBody, Function: "f",
			Inputs:  types.Params{{Name: "x", Type: types.F64()}},
			Outputs: types.Params{{Name: "output", Type: types.F64()}},
		})
		Expect(res).To(Equal("{ return f64(10 / 4s) }"))
		Expect(call(ctx, "func f(x f64) f64 "+res)).To(Equal(2.5))
	})

	DescribeTable("Should cast in a flow",
		func(ctx SpecContext, source, expected string) {
			const functions = "import math\n" +
				"func scale() {v f64 mV} f64 { return f64(v) * 2 }\n" +
				"func number() {b bool} f64 { if b { return 1 } return 0 }\n"
			Expect(rewrite(ctx, functions+source+" -> sensor")).
				To(Equal(functions + expected + " -> sensor"))
		},
		Entry("a product", "f64 m(sensor) * 2s", "f64(f64 m(sensor) * 2s)"),
		Entry("a literal that took its unit after a generic function",
			"10 * 7V ^ 2 -> math.max() -> scale()",
			"10 * f64(f64 mV(7V) ^ 2) -> math.max() -> scale()"),
		Entry("a literal that took no unit from the other input of a function",
			"2 * 4V ^ 1 -> ge(b=4kV) -> number()",
			"2 * i64(4V ^ 1) -> ge(b=4kV) -> number()"),
		Entry("a literal in the unit of the other literal of an input",
			"5V * 2.0 -> ge(b=3kV * 7mV ^ 1) -> number()",
			"5V * 2.0 -> ge(b=3kV * f64(f64 kV(7mV) ^ 1)) -> number()"),
		Entry("a quotient of a sum with a part that does not fit",
			"10ft * ((3s - sensor + 2m) / 8ft) -> lt(b=9s) -> number()",
			"10ft * ((3s - sensor + f32(2m)) / 8ft) -> lt(b=9s) -> number()"),
	)

	It("Should cast a flow into a plain variable", func(ctx SpecContext) {
		src := func(value string) string {
			return "sequence main() {\n    total $= 0.0\n    stage first {\n        " +
				value + " -> total\n    }\n}"
		}
		res := rewrite(ctx, src("f64 V(sensor) * 2A"))
		Expect(res).To(Equal(src("f64(f64 V(sensor) * 2A)")))
		Expect(execute(ctx, res, "expression_1")).To(Equal(14.0))
	})

	// A v0.62 Core gave a derivative no unit, so each program took its number. Each of
	// these executes in 0.62.2, and stops now when the unit stays.
	DescribeTable("Should take the unit off a value that flows into a derivative",
		func(ctx SpecContext, source, expected, helpers string) {
			src := func(flow string) string {
				return "import math\n" +
					"func speed() {v f32} f64 m { return f64 m(v) }\n" +
					"func clock() {v f32} i64 ms { return i64 ms(v) }\n" +
					"func twice() {v f64} f64 { return v * 2 }\n" +
					"func volts() {v f64 V} f64 { return f64(v) * 2 }\n" +
					"sequence main() {\n    total $= 0.0\n    stage first {\n" +
					"        " + flow + "\n    }\n}\nsensor => main()"
			}
			res := rewrite(ctx, src(source))
			Expect(res).To(Equal(src(expected) + helpers))
			Expect(rewrite(ctx, res)).To(Equal(res))
			program := symbol.NewRoot(sensor, stl.NewSymbols())
			MustSucceed(arc.CompileText(ctx, arc.Text{Raw: res}, program))
		},
		Entry("of a function into a parameter with no unit",
			"sensor -> speed() -> math.derivative() -> twice() -> total",
			"sensor -> speed() -> no_unit() -> math.derivative() -> twice() -> total",
			"\nfunc no_unit() {v f64 m} f64 { return f64(v) }\n"),
		Entry("of an expression into a parameter in another unit",
			"f64 A(sensor) -> math.derivative() -> volts() -> total",
			"f64 A(sensor) -> no_unit() -> math.derivative() -> volts() -> total",
			"\nfunc no_unit() {v f64 A} f64 { return f64(v) }\n"),
		Entry(
			"of whole numbers into a variable with no unit",
			"sensor -> clock() -> math.derivative() -> math.avg() -> total",
			"sensor -> clock() -> no_unit() -> math.derivative() -> math.avg() -> total",
			"\nfunc no_unit() {v i64 ms} i64 { return i64(v) }\n",
		),
		Entry("with a name that is taken, in two units",
			"no_unit := 1.0\n        f64 pct(sensor) -> math.derivative() -> total\n"+
				"        f64 hz(sensor) -> math.derivative() -> total\n"+
				"        f64 pct(sensor) -> math.derivative() -> total",
			"no_unit := 1.0\n        f64 pct(sensor) -> no_unit_2() -> "+
				"math.derivative() -> total\n"+
				"        f64 hz(sensor) -> no_unit_3() -> math.derivative() -> total\n"+
				"        f64 pct(sensor) -> no_unit_2() -> math.derivative() -> total",
			"\nfunc no_unit_2() {v f64 pct} f64 { return f64(v) }\n"+
				"\nfunc no_unit_3() {v f64 hz} f64 { return f64(v) }\n"),
		Entry("in an entry of a routing table",
			"sensor > 1 -> select() -> {\n            "+
				"true: f64 V(sensor) -> math.derivative() -> twice() -> total\n        }",
			"sensor > 1 -> select() -> {\n            "+
				"true: f64 V(sensor) -> no_unit() -> math.derivative() -> twice() -> "+
				"total\n        }",
			"\nfunc no_unit() {v f64 V} f64 { return f64(v) }\n"),
		Entry("of a literal through a generic function",
			"2um -> math.max() -> math.derivative() -> twice() -> total",
			"2um -> math.max() -> no_unit() -> math.derivative() -> twice() -> total",
			"\nfunc no_unit() {v f64 um} f64 { return f64(v) }\n"),
		Entry("but not before a derivative of a derivative",
			"2um -> math.max() -> math.derivative() -> math.max() -> "+
				"math.derivative() -> total",
			"2um -> math.max() -> no_unit() -> math.derivative() -> math.max() -> "+
				"math.derivative() -> total",
			"\nfunc no_unit() {v f64 um} f64 { return f64(v) }\n"),
		Entry("only when it has one",
			"sensor -> math.derivative() -> math.avg() -> twice() -> total",
			"sensor -> math.derivative() -> math.avg() -> twice() -> total", ""),
	)

	It("Should cast in a module", func(ctx SpecContext) {
		Expect(rewriteAs(ctx, v1.Source{Text: module, Form: v1.FormModule})).To(Equal(
			"export limit := 3.0psi\n" +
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
