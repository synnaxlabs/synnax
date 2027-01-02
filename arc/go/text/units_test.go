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
			channelIn("p_hg", "inHg", 12),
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
		Entry("a computed write to a unit that converts", "p_psi * 2.0 -> out_bar"),
		Entry("a write to a channel in a unit that converts", "p_psi -> out_bar"),
		Entry("a literal in a unit that converts", "5psi -> out_bar"),
		Entry("an average into a unit that converts",
			"import math\np_psi -> math.avg() -> out_bar"),
		Entry("the result of a generic function in a unit that converts",
			"import math\nfunc f(v f64 psi) { out_bar = math.abs(v) }\n"+
				"p_psi -> f(v=p_psi)"),
		Entry("a plain write in a function that converts",
			"func f(v f64 psi) { out_bar = v }\np_psi -> f(v=p_psi)"),
		Entry("a copy of a channel in a function that converts",
			"func f() { out_bar = p_psi }\nplain -> f()"),
		Entry("a copy of a channel in a function to a channel with no unit",
			"func f() { out = p_psi }\nplain -> f()"),
		Entry("a copy of a channel with no unit in a function",
			"func f() { out_psi = plain }\nplain -> f()"),
		Entry("an average into no unit", "import math\np_psi -> math.avg() -> out"),
		Entry(
			"an average into the same unit",
			"import math\np_psi -> math.avg() -> out_psi",
		),
		Entry(
			"a rate into another unit",
			"import math\np_psi -> math.derivative() -> out_bar",
		),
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
		Entry("a channel in the unit of a channel parameter",
			"func f(c chan f64 psi) { out_bar = c }\nplain -> f(c=p_psi)"),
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
		Entry("a unit that does not convert", "temp > temp_k -> out_bool",
			"incompatible units: °C vs K"),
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
		Entry("a literal before the channel",
			"50psi < p_bar -> out_bool", "50psi is 3.44738 bar",
			"50bar < p_bar -> out_bool", "3.44738bar < p_bar -> out_bool"),
		Entry("a negative literal",
			"p_bar > -50psi -> out_bool", "-50psi is -3.44738 bar",
			"p_bar > -50bar -> out_bool", "p_bar > -3.44738bar -> out_bool"),
		Entry("a literal that a whole number cannot hold in the new unit",
			"whole_bar > 50psi -> out_bool", "50psi is 3.44738 bar",
			"whole_bar > 50bar -> out_bool"),
		Entry("a literal in a unit that Arc has no name for",
			"p_hg > 50psi -> out_bool", "50psi is 101.801 inHg"),
		Entry("a literal that a channel adds",
			"p_bar + 50psi -> out_bar", "50psi is 3.44738 bar",
			"p_bar + 50bar -> out_bar", "p_bar + 3.44738bar -> out_bar"),
		Entry("the remainder of a channel",
			"p_bar % 50psi -> out_bar", "50psi is 3.44738 bar",
			"p_bar % 50bar -> out_bar", "p_bar % 3.44738bar -> out_bar"),
		Entry("two channels that compare",
			"p_bar > p_psi -> out_bool", "p_psi converts from psi to bar"),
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
