// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/units"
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
	diagnose := func(ctx SpecContext, raw string) *diagnostics.Diagnostics {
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
		}, stl.NewSymbols()))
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
})
