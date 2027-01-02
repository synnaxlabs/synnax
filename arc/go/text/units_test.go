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
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"go.lsp.dev/protocol"
)

var _ = Describe("Units of channels", func() {
	valueIn := func(name string, value types.Type, unit string, id int) symbol.Symbol {
		return symbol.Symbol{
			Name: name,
			Kind: symbol.KindChannel,
			Type: types.Chan(units.In(value, unit)),
			ID:   id,
		}
	}
	channelIn := func(name, unit string, id int) symbol.Symbol {
		return valueIn(name, types.F64(), unit, id)
	}
	// flowFn returns a flow function from a number of any type to output.
	flowFn := func(
		name string,
		output func(input types.Type) types.Type,
	) *symbol.Symbol {
		constraint := types.NumericConstraint()
		input := types.Variable("T", &constraint)
		return &symbol.Symbol{
			Name: name,
			Kind: symbol.KindFunction,
			Exec: symbol.ExecFlow,
			Type: types.Function(types.FunctionProperties{
				Inputs: types.Params{{Name: ir.DefaultInputParam, Type: input}},
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: output(input)},
				},
			}),
			Trigger: symbol.TriggerInput(ir.DefaultInputParam),
		}
	}
	diagnose := func(
		ctx SpecContext,
		raw string,
		opts ...symbol.RootOption,
	) *diagnostics.Diagnostics {
		GinkgoHelper()
		t, diag := text.Parse(text.Text{Raw: raw})
		if diag != nil {
			Expect(diag).To(HaveNoDiagnostics())
		}
		_, diag = text.Analyze(ctx, t, symbol.NewRoot(StaticResolver{
			channelIn("p_psi", "psi", 1),
			channelIn("p_bar", "bar", 2),
			channelIn("temp", "°C", 3),
			channelIn("temp_k", "K", 4),
			channelIn("plain", "", 5),
			channelIn("out", "", 6),
			channelIn("out_psi", "psi", 7),
			channelIn("out_bar", "bar", 8),
			{
				Name: "out_bool",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.Bool()),
				ID:   9,
			},
			valueIn("whole_psi", types.I32(), "psi", 10),
			valueIn("whole_bar", types.I32(), "bar", 11),
			channelIn("width", "µm", 12),
			channelIn("speed", "m/s", 13),
			channelIn("torque", "N·m", 14),
			channelIn("energy", "J", 15),
			channelIn("force", "N", 16),
			channelIn("arm", "m", 17),
			channelIn("count", "widgets", 18),
			channelIn("temp_f", "°F", 19),
			channelIn("out_temp", "°C", 20),
			channelIn("volt", "V", 24),
			channelIn("amp", "A", 25),
			channelIn("out_torque", "ft·lb", 21),
			channelIn("out_energy", "Wh", 22),
			channelIn("out_count", "widgets", 23),
			channelIn("p_hg", "inHg", 26),
			channelIn("out_rate", "psi/s", 27),
		}, append(
			stl.NewSymbols(),
			flowFn("smooth", func(input types.Type) types.Type {
				return types.WithUnitOf(types.F64(), input)
			}),
			flowFn("strip", func(types.Type) types.Type { return types.F64() }),
		), opts...))
		return diag
	}
	analyze := func(ctx SpecContext, raw string) error {
		GinkgoHelper()
		diag := diagnose(ctx, raw)
		if diag == nil || diag.Ok() {
			return nil
		}
		return diag
	}

	DescribeTable(
		"Should accept",
		func(ctx SpecContext, raw string) { Expect(analyze(ctx, raw)).To(Succeed()) },
		Entry("a write to a channel with no unit", "p_psi -> out"),
		Entry("a write from a channel with no unit", "plain -> out_psi"),
		Entry("a write to a channel in the same unit", "p_psi -> out_psi"),
		Entry("a literal in a unit that converts", "5psi -> out_bar"),
		Entry("the result of a generic function in a unit that converts",
			"import math\nfunc f(v f64 psi) { out_bar = math.abs(v) }\n"+
				"p_psi -> f(v=p_psi)"),
		Entry("a copy of a channel in a function to a channel with no unit",
			"func f() { out = p_psi }\nplain -> f()"),
		Entry("a copy of a channel with no unit in a function",
			"func f() { out_psi = plain }\nplain -> f()"),
		Entry("an average into no unit", "import math\np_psi -> math.avg() -> out"),
		Entry(
			"an average into the same unit",
			"import math\np_psi -> math.avg() -> out_psi",
		),
		Entry("a rate into no unit", "import math\np_psi -> math.derivative() -> out"),
		Entry("a rate into its unit",
			"import math\np_psi -> math.derivative() -> out_rate"),
		Entry("a rate into a unit that converts",
			"import math\np_bar -> math.derivative() -> out_rate"),
		Entry("a rate of no unit into a unit",
			"import math\nplain -> math.derivative() -> out_psi"),
		Entry("a rate into the parameter of a function in its unit",
			"import math\nfunc f() {v f64 psi/s} f64 { return f64(v) }\n"+
				"p_psi -> math.derivative() -> f() -> out"),
		Entry("an output in the unit of its input into no unit",
			"p_psi -> smooth() -> out"),
		Entry("an output in the unit of its input into the same unit",
			"p_psi -> smooth() -> out_psi"),
		Entry("a whole number with a unit through an output in its unit",
			"whole_psi -> smooth() -> out_psi"),
		Entry("two units that convert", "p_psi > p_bar -> out_bool"),
		Entry("a root of a value with a unit", "p_psi ^ 0.5 -> out"),
		Entry("a number beside a unit that Arc cannot convert", "temp * 2.0 -> out"),
		Entry("a channel with a unit for a channel parameter with none",
			"func f(c chan f64) { out = c * 2.0 }\nplain -> f(c=p_psi)"),
		Entry("a channel with a unit in a field with none",
			"struct tank {\n    pt chan f64,\n}\n"+
				"ox := tank{pt = p_psi}\nox.pt * 2.0 -> out"),
		Entry("a series in the unit of the channel",
			"func pair() {v f64 psi} series f64 psi { return [v, v] }\n"+
				"p_psi -> pair() -> out_psi"),
		Entry("a series with a unit into a channel with none",
			"func pair() {v f64 psi} series f64 psi { return [v, v] }\n"+
				"p_psi -> pair() -> out"),
		Entry(
			"a channel with a unit for a sequence parameter with none",
			"sequence fill(pt chan f64) {\n    pt -> out\n}\nplain > 1.0 => fill(p_psi)",
		),
		Entry("a name for a channel in its unit",
			"p chan f64 psi := p_psi\np -> out_bar"),
		Entry("a name in a unit for a channel with none",
			"p chan f64 psi := plain\np -> out_bar"),
	)

	DescribeTable("Should refuse",
		func(ctx SpecContext, raw, message string) {
			Expect(analyze(ctx, raw)).To(MatchError(ContainSubstring(message)))
		},
		Entry("a write to a channel in a unit that does not convert",
			"p_psi -> temp_k", "cannot write psi to 'temp_k' (K)"),
		Entry("a series into another unit",
			"func pair() {v f64 psi} series f64 psi { return [v, v] }\n"+
				"p_psi -> pair() -> out_bar",
			"cannot write series f64 psi to 'out_bar' (f64 bar)"),
		Entry("a series into another unit in a routing table",
			"func pair() {v f64 psi} (o series f64 psi) { o = [v] }\n"+
				"p_psi -> pair() -> {o: out_bar}",
			"cannot write series f64 psi to 'out_bar' (f64 bar)"),
		Entry("a series into a variable in another unit",
			"func pair() {v f64 psi} series f64 psi { return [v, v] }\n"+
				"sequence main() {\n    last series f64 bar := [1bar]\n"+
				"    p_psi -> pair() -> last\n}\nplain > 1.0 => main()",
			"cannot write series f64 psi to 'last' (series f64 bar)"),
		Entry("an average into a unit that does not convert",
			"import math\np_psi -> math.avg() -> temp_k",
			"cannot write psi to 'temp_k' (K)"),
		Entry("a rate into the unit of its input",
			"import math\np_psi -> math.derivative() -> out_psi",
			"cannot write psi/s to 'out_psi' (psi)"),
		Entry("the rate of an average of a rate",
			"import math\np_psi -> math.derivative() -> math.avg() -> "+
				"math.derivative() -> out_rate",
			"cannot write psi/s² to 'out_rate' (psi/s)"),
		Entry("the result of a generic function in a unit that does not convert",
			"import math\nfunc f(v f64 psi) f64 K { return math.abs(v) }",
			"cannot write psi to the result of 'f' (K)"),
		Entry("an output in the unit of its input into a unit that does not convert",
			"p_psi -> smooth() -> temp_k", "cannot write psi to 'temp_k' (K)"),
		Entry("a plain write in a function that does not convert",
			"func f(v f64 psi) { temp_k = v }\np_psi -> f(v=p_psi)",
			"cannot write psi to 'temp_k' (K)"),
		Entry("a copy of a channel in a function that does not convert",
			"func f() { temp_k = p_psi }\nplain -> f()",
			"cannot write psi to 'temp_k' (K)"),
		Entry("a channel in another unit than its channel parameter",
			"func f(c chan f64 bar) { out = c * 2.0 }\nplain -> f(c=p_psi)",
			"expected f64 bar, got f64 psi in argument 'c' of 'f'"),
		Entry("a name in another unit than its channel",
			"p chan f64 bar := p_psi\np -> out",
			"cannot assign chan f64 psi to 'p' (type chan f64 bar)"),
		Entry("a field in another unit than its channel",
			"struct tank {\n    pt chan f64 bar,\n}\n"+
				"ox := tank{pt = p_psi}\nox.pt -> out",
			"cannot assign chan f64 psi to 'ox.pt' (type chan f64 bar)"),
		Entry("a unit that does not convert", "temp > p_psi -> out_bool",
			"incompatible dimensions: °C vs psi"),
		Entry("a named output that can be a difference of two temperatures",
			"func rise(t f64 degC) (r f64 degC) { r = t - 20degC }\n"+
				"temp -> rise(t=temp) -> temp_k",
			"expected f64 K, got f64 °C in edge from 'rise' output 'r'"),
	)

	DescribeTable("Should refuse an unknown unit of a literal in",
		func(ctx SpecContext, raw string) {
			diag := diagnose(ctx, raw)
			Expect(diag.Errors()).To(HaveLen(1), diag.String())
			Expect(diag.Errors()[0].Code).To(Equal(codes.UnknownUnit.Code))
			Expect(diag.Errors()[0].Message).To(Equal("unknown unit: bogus"))
		},
		Entry("a flow", "5bogus -> out"),
		Entry("an argument",
			"func f(v f64) f64 { return v }\nfunc g() { x := f(5bogus) }"),
		Entry("a config value",
			"func f(v f64) {x f64} f64 { return x + v }\nplain -> f(v=5bogus) -> out"),
	)

	DescribeTable("Should warn when a temperature in a whole number converts",
		func(ctx SpecContext, from, to string, warns bool) {
			diag := diagnose(ctx, fmt.Sprintf(
				"func f(t i32 %s) i32 %s { return t }", from, to,
			))
			Expect(diag.Ok()).To(BeTrue(), diag.String())
			loss := ContainElement(HaveField("Code", codes.UnitPrecisionLoss.Code))
			if !warns {
				loss = Not(loss)
			}
			Expect(*diag).To(loss)
		},
		Entry("by a zero with a fraction", "degC", "K", true),
		Entry("by a factor with a fraction", "degC", "degF", true),
		Entry("but not when each number stays whole", "degC", "mK", false),
	)

	It("Should warn when a write converts a whole number", func(ctx SpecContext) {
		diag := diagnose(ctx, "whole_psi -> whole_bar")
		Expect(diag.Ok()).To(BeTrue())
		Expect(*diag).To(HaveExactElements(SatisfyAll(
			HaveField("Code", codes.UnitPrecisionLoss.Code),
			HaveField("Message", ContainSubstring(
				"unit conversion from psi to bar truncates an integer toward zero",
			)),
		)))
	})

	// fixed returns raw after each fix of d.
	fixed := func(raw string, d diagnostics.Diagnostic) []string {
		GinkgoHelper()
		out := make([]string, len(d.Fixes))
		for i, fix := range d.Fixes {
			Expect(fix.Edits).To(HaveLen(1))
			edit, lines := fix.Edits[0], strings.Split(raw, "\n")
			Expect(edit.Range.Start.Line).To(Equal(edit.Range.End.Line))
			line := lines[edit.Range.Start.Line]
			out[i] = line[:edit.Range.Start.Character] + edit.NewText +
				line[edit.Range.End.Character:]
		}
		return out
	}

	DescribeTable(
		"Should accept the unit of a result",
		func(ctx SpecContext, raw string) {
			Expect(analyze(ctx, raw)).To(Succeed())
		},
		Entry("a quotient", "arm / 2s -> speed"),
		Entry("a product as a torque", "force * arm -> torque"),
		Entry("a product as an energy", "force * arm -> energy"),
		Entry(
			"a torque times a product over it",
			"torque * energy / torque -> out_energy",
		),
		Entry("a product and a torque", "force * arm + torque -> out_torque"),
		Entry("a torque and a product", "torque + force * arm -> out_torque"),
		Entry("a ratio of two readings in °C", "temp / out_temp -> out"),
		Entry("a reading in °C times a number", "temp * 2 -> out_temp"),
		Entry("a reading in °C after units that cancel",
			"2hz * 500ms * temp -> out_temp"),
		Entry("a reading in °C before units that cancel",
			"temp * 2hz * 500ms -> out_temp"),
		Entry("a difference in °C over an absolute temperature",
			"(temp - 0degC) / temp_k -> out"),
		Entry("a power of a difference in °C", "(temp - 0degC) ^ 2 -> out"),
		Entry("the text of a person", "count * 2s / 1s -> out_count"),
		Entry("a cast with no unit", "f64(force * arm) -> out"),
		Entry(
			"a ratio in a variable that starts as a plain number",
			"func f() {\n    peak := 0.0\n    peak = p_psi / p_bar\n    out = peak\n}\n"+
				"plain -> f()",
		),
	)

	DescribeTable(
		"Should refuse a unit, with the code that drops it",
		func(ctx SpecContext, raw, message, note, fix string) {
			diag := diagnose(ctx, raw)
			Expect(diag.Errors()).To(HaveLen(1), diag.String())
			d := diag.Errors()[0]
			Expect(d.Message).To(Equal(message))
			notes := lo.Map(d.Notes, func(
				n protocol.DiagnosticRelatedInformation, _ int,
			) string {
				return n.Message
			})
			if note != "" {
				Expect(notes).To(ContainElement(note))
			}
			if fix == "" {
				Expect(d.Fixes).To(BeEmpty())
				return
			}
			out := fixed(raw, d)
			Expect(out).To(ContainElement(fix))
			for i, line := range strings.Split(raw, "\n") {
				if int(d.Range.Start.Line) == i {
					raw = strings.Replace(raw, line, fix, 1)
				}
			}
			Expect(analyze(ctx, raw)).To(Succeed())
		},
		Entry("a write in another unit", "arm / 2s -> out_psi",
			"incompatible dimensions: cannot write m/s to 'out_psi' (psi)",
			"", "f64(arm / 2s) -> out_psi"),
		Entry(
			"a result with no unit",
			"func f(d f64 m, t f64 s) f64 {\n    return d / t\n}",
			"missing unit: the result of 'f' has no unit and cannot take a value in m/s",
			"",
			"    return f64(d / t)",
		),
		Entry("a product in a variable that starts as a plain number",
			"func f() {\n    peak := 0.0\n    peak = volt * amp\n    out = peak\n}\n"+
				"plain -> f()",
			"missing unit: 'peak' has no unit and cannot take a value in W",
			"", "    peak = f64(volt * amp)"),
		Entry("a product of a series in another unit",
			"func f() {\n    s := [volt]\n    s *= amp\n}\nplain -> f()",
			"incompatible dimensions: cannot write W to 's' (V)", "", ""),
		Entry("a torque written to an energy", "torque -> energy",
			"incompatible dimensions: cannot write N·m to 'energy' (J)",
			"a torque and an energy do not convert", "f64(torque) -> energy"),
		Entry("an energy written to a torque", "energy * 2 -> torque",
			"incompatible dimensions: cannot write J to 'torque' (N·m)",
			"a torque and an energy do not convert", "f64(energy * 2) -> torque"),
		Entry("a sum of a torque and an energy", "torque + energy -> torque",
			"incompatible dimensions: N·m vs J",
			"a torque and an energy do not convert", ""),
		Entry("a product in a sum with a torque and an energy",
			"force * arm + torque + energy -> torque",
			"incompatible dimensions: N·m vs J",
			"a torque and an energy do not convert", ""),
		Entry("a generic result of a literal in a product",
			"import math\nmath.abs(-2V) * amp -> out_psi",
			"incompatible dimensions: cannot write W to 'out_psi' (psi)",
			"", "f64(math.abs(-2V) * amp) -> out_psi"),
		Entry("a generic result of a literal in a sum",
			"import math\nf64(amp + math.abs(-2mV)) -> out",
			"incompatible dimensions: A vs mV", "", ""),
		Entry("a unit under a number", "arm / 2s > 50m/s -> out_bool",
			"undefined symbol: s", "", "arm / 2s > 50m/1s -> out_bool"),
		Entry(
			"a unit under a number, with a power",
			"arm / 2s / 1s > 50m/s^2 -> out_bool",
			"undefined symbol: s",
			"",
			"arm / 2s / 1s > 50m/1s^2 -> out_bool",
		),
		Entry(
			"a unit as the first operand",
			"s * 2 -> out",
			"undefined symbol: s",
			"",
			"",
		),
		Entry("a function with the name of a unit", "arm * s(arm) -> out",
			"undefined symbol: s", "", ""),
		Entry("a sum that starts with a number with no unit",
			"plain + force + arm -> out",
			"incompatible dimensions: N vs m", "", ""),
		Entry("a comparison", "arm / 2s > 3m -> out_bool",
			"incompatible dimensions: m/s vs m", "", ""),
		Entry("the text of a person", "count + 2s -> count",
			"incompatible dimensions: widgets vs s", "", ""),
		Entry("a reading in °C over a time", "temp / 2s -> out",
			"incompatible dimensions: temp is a reading in °C, and a product or a "+
				"power needs a difference, such as (temp - 0degC), or an absolute "+
				"temperature", "", ""),
		Entry("a power of a reading in °C", "temp ^ 4 -> out",
			"incompatible dimensions: temp is a reading in °C, and a product or a "+
				"power needs a difference, such as (temp - 0degC), or an absolute "+
				"temperature", "", ""),
		Entry("a number over a reading in °C", "1 / temp -> out",
			"incompatible dimensions: temp is a reading in °C, and a product or a "+
				"power needs a difference, such as (temp - 0degC), or an absolute "+
				"temperature", "", ""),
		Entry(
			"a reading in °F in a product",
			"2psi * temp_f -> out",
			"incompatible dimensions: temp_f is a reading in °F, and a product or a "+
				"power needs a difference, such as (temp_f - 0degF), or an absolute "+
				"temperature",
			"",
			"",
		),
		Entry("a remainder of a reading in °C by an absolute temperature",
			"temp % temp_k -> out", "incompatible dimensions: °C vs K", "", ""),
		Entry("a remainder of a product by an absolute temperature",
			"2 * temp % temp_k -> out", "incompatible dimensions: °C vs K", "", ""),
		Entry("a reading in °C beside a difference and an absolute temperature",
			"temp / (out_temp - 0degC) * 1K / temp_k -> out",
			"incompatible dimensions: temp is a reading in °C, and a product or a "+
				"power needs a difference, such as (temp - 0degC), or an absolute "+
				"temperature", "", ""),
		Entry("a reading in °C over an absolute temperature",
			"temp / temp_k -> out",
			"incompatible dimensions: temp is a reading in °C, and a product or a "+
				"power needs a difference, such as (temp - 0degC), or an absolute "+
				"temperature", "", ""),
		Entry("a reading in °F times one over an absolute temperature",
			"temp_f * (1 / temp_k) -> out",
			"incompatible dimensions: temp_f is a reading in °F, and a product or a "+
				"power needs a difference, such as (temp_f - 0degF), or an absolute "+
				"temperature", "", ""),
		Entry("a reading in °F over an absolute temperature, times a °F",
			"temp_f / temp_k * 1degF -> out",
			"incompatible dimensions: temp_f is a reading in °F, and a product or a "+
				"power needs a difference, such as (temp_f - 0degF), or an absolute "+
				"temperature", "", ""),
	)

	DescribeTable("Should refuse a compound calculation of a reading and a K",
		func(ctx SpecContext, body, message string) {
			diag := diagnose(ctx,
				"func f(c f64 degC, d f64 degF, k f64 K) f64 {\n"+body+"\n}")
			Expect(diag.Errors()).To(HaveLen(1), diag.String())
			Expect(diag.Errors()[0].Message).
				To(Equal("incompatible dimensions: " + message))
		},
		Entry("a reading in °C as the target", "x := c\nx /= k\nreturn f64(x)",
			"cannot write °C/K to 'x' (°C)"),
		Entry("a reading in °F as the target", "x := d\nx /= k\nreturn f64(x)",
			"cannot write °F/K to 'x' (°F)"),
		Entry("a reading in °C as the value", "x := k\nx /= c\nreturn f64(x)",
			"cannot write K/°C to 'x' (K)"),
		Entry("a product", "x := c\ny := 1 / k\nx *= y\nreturn f64(x)",
			"cannot write °C*1/K to 'x' (°C)"),
		Entry("a sum", "x := k\nx += c\nreturn f64(x)", "K vs °C"),
		Entry("a difference", "x := c\nx -= k\nreturn f64(x)", "°C vs K"),
		Entry("a remainder", "x := c\nx %= k\nreturn f64(x)", "°C vs K"),
	)

	// inFunc returns a program with body in a function that has a parameter t in °C.
	inFunc := func(body string) string {
		return "import math\nfunc g(v f64 degC) f64 degC { return v }\n" +
			"func f(t f64 degC) f64 {\n" + body + "\n}"
	}

	DescribeTable("Should refuse a product or a power of a value from a reading in °C",
		func(ctx SpecContext, body, operand string) {
			diag := diagnose(ctx, inFunc(body))
			Expect(diag.Errors()).To(HaveLen(1), diag.String())
			Expect(diag.Errors()[0].Message).To(Equal(fmt.Sprintf(
				"incompatible dimensions: %s is a reading in °C, and a product or a "+
					"power needs a difference, such as (%s - 0degC), or an absolute "+
					"temperature", operand, operand,
			)))
		},
		Entry("a parameter", "return f64(t ^ 4)", "t"),
		Entry("a variable", "x := t\nreturn f64(x * 2s)", "x"),
		Entry("a variable of a variable", "x := t\ny := x\nreturn f64(y * 2s)", "y"),
		Entry("a stateful variable", "peak $= temp\nreturn f64(peak ^ 4)", "peak"),
		Entry("a variable with the name of its channel",
			"temp f64 degC := temp\nreturn f64(temp ^ 4)", "temp"),
		Entry("a loop variable",
			"sum := 0.0\nfor v := [t] {\nsum = f64(v * 2s)\n}\nreturn sum", "v"),
		Entry("the second variable of a loop",
			"sum := 0.0\nfor i, v := [t] {\nsum = f64(v * 2s)\n}\nreturn sum", "v"),
		Entry("an element", "return f64([5degC, t][1] * 2s)", "[5degC, t][1]"),
		Entry("a call of a module", "return f64(math.abs(temp) ^ 4)", "math.abs(temp)"),
		Entry("a call of a function", "return f64(g(t) * 2s)", "g(t)"),
		Entry("a sum", "return f64((temp + 5degC) * 2s)", "(temp + 5degC)"),
		Entry("an average", "return f64((t + temp) / 2 * 2s)", "(t + temp)"),
		Entry("a product by a number", "return f64((2 * t) / 2s)", "(2 * t)"),
		Entry("the opposite", "return f64(-t * 2s)", "-t"),
		Entry("a cast", "return f64(f64 degC(t) * 2s)", "f64 degC(t)"),
	)

	It("Should judge each variable once in a long chain of sums", func(
		ctx SpecContext,
	) {
		var body strings.Builder
		body.WriteString("x0 := 1degC\n")
		for i := range 64 {
			fmt.Fprintf(&body, "x%d := x%d + x%d\n", i+1, i, i)
		}
		Expect(analyze(ctx, inFunc(body.String()+"return f64(x64 * 2s)"))).To(Succeed())
	})

	DescribeTable("Should accept a product or a power of a difference in °C",
		func(ctx SpecContext, raw string) {
			Expect(analyze(ctx, raw)).To(Succeed())
		},
		Entry("a reading less a number", inFunc("return f64((temp - 20degC) * 2s)")),
		Entry("a number less a reading", inFunc("return f64((20degC - t) ^ 4)")),
		Entry("a variable", inFunc("dt := t - 20degC\nreturn f64(dt / 1s)")),
		Entry("the rate of change of a reading",
			inFunc("prev $= temp\nreturn f64(math.abs(temp - prev) / 1s)")),
		Entry("a ramp rate", inFunc("return f64(10degC / 1min)")),
		Entry("a cast of a number", inFunc("return f64(f64 degC(plain) * 2s)")),
		Entry("a variable of a flow", "dt := temp - 20degC\nf64(dt / 1s) -> out"),
	)

	DescribeTable("Should refuse math in the unit of another temperature",
		func(ctx SpecContext, raw, from, to, name string) {
			diag := diagnose(ctx, raw)
			Expect(diag.Errors()).To(HaveLen(1), diag.String())
			d := diag.Errors()[0]
			Expect(d.Message).To(Equal(fmt.Sprintf(
				"incompatible dimensions: only one reading converts from %s to %s, "+
					"because math can give a difference", from, to,
			)))
			Expect(d.Notes).To(ConsistOf(HaveField("Message", fmt.Sprintf(
				"hint: convert each reading first, such as f64 %s(reading)", name,
			))))
			Expect(d.Fixes).To(BeEmpty())
		},
		Entry("a difference", "temp - out_temp -> temp_k", "°C", "K", "K"),
		Entry("a difference in K", "temp_k - 280K -> out_temp", "K", "°C", "degC"),
		Entry("a cast of a difference",
			"f64 K(temp - out_temp) -> temp_k", "°C", "K", "K"),
		Entry("a comparison of a difference",
			"temp - out_temp > 5K -> out_bool", "°C", "K", "K"),
		Entry("a comparison with a difference",
			"temp_k > temp - out_temp -> out_bool", "°C", "K", "K"),
		Entry("a conversion by hand", "temp * 1.8 + 32 -> temp_f", "°C", "°F", "degF"),
		Entry("an average", "(temp + out_temp) / 2 -> temp_f", "°C", "°F", "degF"),
		Entry("the opposite", "-temp -> temp_k", "°C", "K", "K"),
		Entry("the average of a flow",
			"import math\ntemp -> math.avg() -> temp_k", "°C", "K", "K"),
		Entry("the result of a function",
			"func rise(t f64 degC) f64 degC { return t - 20degC }\n"+
				"f64 K(rise(temp)) -> temp_k", "°C", "K", "K"),
		Entry("the result of a function in a flow",
			"func rise(t f64 degC) f64 degC { return t - 20degC }\n"+
				"temp -> rise(t=temp) -> temp_k", "°C", "K", "K"),
		Entry("a variable that starts as math",
			"func f(t f64 degC) f64 K {\nd := t - 20degC\nreturn d\n}",
			"°C", "K", "K"),
		Entry("a variable of a variable, which can hold a difference later",
			"func f(t f64 degC) f64 K {\nd := t\nd = t - 20degC\nreturn d\n}",
			"°C", "K", "K"),
		Entry("an element", "func f(t f64 degC) f64 K { return [t, 5degC][0] }",
			"°C", "K", "K"),
		Entry("a series",
			"func f(t f64 degC) f64 K {\nx series f64 K := [t]\nreturn x[0]\n}",
			"°C", "K", "K"),
	)

	DescribeTable("Should not convert a value with no unit",
		func(ctx SpecContext, raw string) {
			diag := diagnose(ctx, raw, symbol.WithConversionsReported())
			Expect(diag).To(HaveNoDiagnostics())
		},
		Entry("an output in the unit of an input with none",
			"plain -> smooth() -> out_bar"),
		Entry("an output that does not take the unit of its input",
			"p_psi -> strip() -> out_bar"),
	)

	DescribeTable("Should report a value that converts when asked",
		func(ctx SpecContext, raw, message string, fixes ...string) {
			diag := diagnose(ctx, raw, symbol.WithConversionsReported())
			Expect(*diag).To(ContainElement(SatisfyAll(
				HaveField("Code", codes.UnitConverted.Code),
				HaveField("Message", "unit converted: "+message),
				WithTransform(func(d diagnostics.Diagnostic) []string {
					return fixed(raw, d)
				}, HaveExactElements(lo.ToAnySlice(fixes)...)),
			)))
			if plain := diagnose(ctx, raw); plain != nil {
				Expect(*plain).ToNot(ContainElement(
					HaveField("Code", codes.UnitConverted.Code),
				))
			}
		},
		Entry("a literal that a channel compares with",
			"p_bar > 50psi -> out_bool", "50psi is 3.44738 bar",
			"p_bar > 50bar -> out_bool", "p_bar > 3.44738bar -> out_bool"),
		Entry("a literal that a temperature compares with",
			"temp > 300K -> out_bool", "300K is 26.85 °C",
			"temp > 300degC -> out_bool", "temp > 26.85degC -> out_bool"),
		Entry("a negative literal that a temperature compares with",
			"temp_f > -10degC -> out_bool", "-10degC is 14 °F",
			"temp_f > -10degF -> out_bool", "temp_f > 14degF -> out_bool"),
		Entry("a reading that a temperature compares with",
			"temp > temp_k -> out_bool", "temp_k converts from K to °C"),
		Entry("a literal before the channel",
			"50psi < p_bar -> out_bool", "50psi is 3.44738 bar",
			"50bar < p_bar -> out_bool", "3.44738bar < p_bar -> out_bool"),
		Entry("a negative literal",
			"p_bar > -50psi -> out_bool", "-50psi is -3.44738 bar",
			"p_bar > -50bar -> out_bool", "p_bar > -3.44738bar -> out_bool"),
		Entry("a doubly negated literal",
			"p_bar > --50psi -> out_bool", "--50psi is 3.44738 bar",
			"p_bar > --50bar -> out_bool", "p_bar > 3.44738bar -> out_bool"),
		Entry("a literal that a whole number cannot hold in the new unit",
			"whole_bar > 50psi -> out_bool", "50psi is 3.44738 bar",
			"whole_bar > 50bar -> out_bool"),
		Entry("a literal in a unit that source has another name for",
			"width > 2mm -> out_bool", "2mm is 2000 µm",
			"width > 2um -> out_bool", "width > 2000um -> out_bool"),
		Entry("a literal in a unit that is no one name",
			"speed > 36kph -> out_bool", "36kph is 10 m/s"),
		Entry("a literal that a channel adds",
			"p_bar + 50psi -> out_bar", "50psi is 3.44738 bar",
			"p_bar + 50bar -> out_bar", "p_bar + 3.44738bar -> out_bar"),
		Entry("the remainder of a channel",
			"p_bar % 50psi -> out_bar", "50psi is 3.44738 bar",
			"p_bar % 50bar -> out_bar", "p_bar % 3.44738bar -> out_bar"),
		Entry("two channels that compare",
			"p_bar > p_psi -> out_bool", "p_psi converts from psi to bar"),
		Entry("a product with units that cancel", "plain * 2hz * 5ms -> out",
			"plain * 2hz * 5ms converts from Hz·ms to a plain number"),
		Entry("a quotient with units of one kind that cancel",
			"f64(amp / (16mA / 100pct)) -> out",
			"amp / (16mA / 100pct) converts from A·%/mA to %"),
		Entry("a write of a channel",
			"p_psi -> p_bar", "p_psi converts from psi to bar"),
		Entry("a write of an expression",
			"p_psi * 2.0 -> p_bar", "p_psi * 2.0 converts from psi to bar"),
		Entry("a write of a block",
			"import math\np_psi -> math.avg() -> p_bar",
			"the value for 'p_bar' converts from psi to bar"),
		Entry("a write of an output in the unit of its input",
			"p_psi -> smooth() -> p_bar",
			"the value for 'p_bar' converts from psi to bar"),
		Entry("a write of an output in the unit of a whole number",
			"whole_psi -> smooth() -> p_bar",
			"the value for 'p_bar' converts from psi to bar"),
		Entry("a write after two outputs in the unit of their input",
			"p_psi -> smooth() -> smooth() -> p_bar",
			"the value for 'p_bar' converts from psi to bar"),
		Entry("a write in a function",
			"func f() { out_bar = p_psi }\nplain -> f()",
			"p_psi converts from psi to bar"),
		Entry("a write of a literal in a function",
			"func f() { out_bar = 50psi }\nplain -> f()", "50psi is 3.44738 bar",
			"func f() { out_bar = 50bar }",
			"func f() { out_bar = 3.44738bar }"),
		Entry("an argument",
			"func f(v f64 bar) { out_bar = v }\nplain -> f(v=p_psi)",
			"p_psi converts from psi to bar"),
		Entry("a cast",
			"f64 bar(p_psi) -> out_bar", "p_psi converts from psi to bar"),
		Entry("a number in a series",
			"func f() {\n    s := [p_psi, 5bar]\n    out_psi = s[1]\n}\nplain -> f()",
			"5bar is 72.5189 psi",
			"    s := [p_psi, 5psi]", "    s := [p_psi, 72.5189psi]"),
		Entry("a factor that a variable takes",
			"func f() {\n    v f64 psi $= 1psi\n    v *= p_bar\n}\nplain -> f()",
			"p_bar converts from bar to psi"),
		Entry("the result of a compound product",
			"func f() {\n    v f64 psi $= 1psi\n    v *= 50pct\n}\nplain -> f()",
			"the value for 'v' converts from psi·% to psi"),
	)

	DescribeTable(
		"Should warn when a write to a channel removes a unit that converts",
		func(ctx SpecContext, raw, message string, fixes ...string) {
			diag := diagnose(ctx, raw)
			Expect(*diag).To(HaveExactElements(SatisfyAll(
				HaveField("Code", codes.UnitDropped.Code),
				HaveField("Message", ContainSubstring(message)),
				WithTransform(func(d diagnostics.Diagnostic) []string {
					return fixed(raw, d)
				}, HaveExactElements(lo.ToAnySlice(fixes)...)),
			)))
		},
		Entry("in a function", "func f() { out_psi = f64(p_bar) }\nplain -> f()",
			"removes the unit bar, so 'out_psi' takes the number in psi",
			"func f() { out_psi = f64 psi(p_bar) }"),
		Entry("in a flow", "f64(p_bar) -> out_psi",
			"removes the unit bar, so 'out_psi' takes the number in psi",
			"f64 psi(p_bar) -> out_psi"),
		Entry("in a flow of a literal", "f64(5bar) -> out_psi",
			"removes the unit bar, so 'out_psi' takes the number in psi",
			"5bar -> out_psi", "5psi -> out_psi"),
		Entry("in a flow of a temperature", "f64(temp) -> temp_f",
			"removes the unit °C, so 'temp_f' takes the number in °F",
			"f64 degF(temp) -> temp_f"),
		Entry("in a flow of a difference, with no code that converts it",
			"f64(temp - out_temp) -> temp_f",
			"removes the unit °C, so 'temp_f' takes the number in °F"),
	)

	DescribeTable("Should not warn about a write to a channel of",
		func(ctx SpecContext, raw string) {
			Expect(diagnose(ctx, raw)).To(HaveNoDiagnostics())
		},
		Entry("a cast that removes a unit that does not convert",
			"f64(temp) -> out_psi"),
		Entry("a cast that removes a unit that does not convert, in a function",
			"func f() { out_psi = f64(temp) }\nplain -> f()"),
		Entry("a cast that removes the unit of the channel", "f64(p_psi) -> out_psi"),
		Entry("a cast that removes a unit to no unit", "f64(p_bar) -> out"),
		Entry("a cast of a number with no unit", "f64(plain) -> out_psi"),
		Entry("a plain number", "5.0 -> out_psi"),
		Entry("a plain number in a function",
			"func f() { out_psi = 5.0 }\nplain -> f()"),
	)

	DescribeTable("Should report no conversion of",
		func(ctx SpecContext, raw string) {
			diag := diagnose(ctx, raw, symbol.WithConversionsReported())
			if diag != nil {
				Expect(diag).To(HaveNoDiagnostics())
			}
		},
		Entry("a literal in the unit of the channel", "p_psi > 50psi -> out_bool"),
		Entry("a plain literal", "p_psi > 50 -> out_bool"),
		Entry("a cast to a unit that does not convert",
			"f64 psi(temp_k) -> out_psi"),
		Entry("a channel with no unit", "p_psi > plain -> out_bool"),
		Entry("a write in the same unit", "p_psi -> out_psi"),
		Entry("a write to a channel with no unit", "p_psi -> out"),
	)

	DescribeTable("Should warn about a value that the code already converts",
		func(ctx SpecContext, raw, message, expected string) {
			diag := diagnose(ctx, raw)
			Expect(diag.Ok()).To(BeTrue())
			Expect(*diag).To(HaveExactElements(SatisfyAll(
				HaveField("Code", codes.UnitConvertedTwice.Code),
				HaveField("Message", "unit converted twice: "+message),
				WithTransform(func(d diagnostics.Diagnostic) []string {
					return fixed(raw, d)
				}, HaveExactElements(expected)),
			)))
		},
		Entry("before a write", "p_psi * 0.0689 -> p_bar",
			"p_psi converts from psi to bar on its own", "p_psi -> p_bar"),
		Entry("with the factor first", "14.5 * p_bar -> p_psi",
			"p_bar converts from bar to psi on its own", "p_bar -> p_psi"),
		Entry("with a division", "p_psi / 14.5 -> p_bar",
			"p_psi converts from psi to bar on its own", "p_psi -> p_bar"),
		Entry("in parentheses", "(p_psi * 0.0689) -> p_bar",
			"p_psi converts from psi to bar on its own", "(p_psi) -> p_bar"),
		Entry("before a comparison", "p_psi * 0.0689 > 3bar -> out_bool",
			"p_psi converts from psi to bar on its own", "p_psi > 3bar -> out_bool"),
		Entry("after a comparison", "3bar < p_psi * 0.0689 -> out_bool",
			"p_psi converts from psi to bar on its own", "3bar < p_psi -> out_bool"),
		Entry("in a function",
			"func f() { out_bar = p_psi * 0.0689 }\nplain -> f()",
			"p_psi converts from psi to bar on its own",
			"func f() { out_bar = p_psi }"),
	)

	DescribeTable("Should not warn about a factor that",
		func(ctx SpecContext, raw string) {
			if diag := diagnose(ctx, raw); diag != nil {
				Expect(diag).To(HaveNoDiagnostics())
			}
		},
		Entry("is not the one between the units", "p_psi * 2.0 -> p_bar"),
		Entry("converts the other way", "p_psi * 14.5 -> p_bar"),
		Entry("also turns the sign", "p_psi * -0.0689 -> p_bar"),
		Entry("also turns the sign and comes first", "-14.5 * p_bar -> p_psi"),
		Entry("divides and also turns the sign", "p_psi / -14.5 -> p_bar"),
		Entry("goes to a channel with no unit", "p_psi * 0.0689 -> out"),
		Entry("goes to the same unit", "p_psi * 0.0689 -> out_psi"),
		Entry("multiplies with a second one", "p_psi * 0.0689 * 2.0 -> p_bar"),
	)
})
