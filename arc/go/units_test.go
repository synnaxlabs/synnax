// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units of channels", func() {
	const (
		psiKey    uint32 = 100
		barKey    uint32 = 101
		outPSIKey uint32 = 102
		// bar is 50 psi in bar.
		bar = 3.4473786465841805
	)
	DescribeTable("Should convert a value on its way to a channel in another unit",
		func(ctx SpecContext, source string, expected float64) {
			h := newRuntimeHarness(
				ctx,
				source,
				channelSymbols(map[string]channelDef{
					"p_psi": {
						dt: units.In(types.F64(), "psi"),
						id: int(psiKey),
					},
					"out_bar": {
						dt: units.In(types.F64(), "bar"),
						id: int(barKey),
					},
					"out_psi": {
						dt: units.In(types.F64(), "psi"),
						id: int(outPSIKey),
					},
				}),
				channels.Digest{Key: psiKey, DataType: telem.Float64T},
				channels.Digest{Key: barKey, DataType: telem.Float64T},
				channels.Digest{Key: outPSIKey, DataType: telem.Float64T},
			)
			defer h.Close(ctx)
			h.Step(ctx, psiKey, telem.NewSeriesV(50.0))
			h.Flush()
			// A stage ignores the sample that starts it.
			h.Step(ctx, psiKey, telem.NewSeriesV(50.0))
			out, _ := h.Flush()
			written := out.Get(barKey)
			Expect(written.Series).To(HaveLen(1))
			Expect(written.Series[0].Unmarshal[float64]()).
				To(HaveExactElements(BeNumerically("~", expected, 1e-12)))
		},
		Entry("from a channel", "p_psi -> out_bar", bar),
		Entry("from a calculation", "p_psi * 2.0 -> out_bar", 2*bar),
		Entry("from a literal", "p_psi -> 50psi -> out_bar", bar),
		Entry("from a ratio of two literals, which has no unit",
			"p_psi -> 3.0psi / 2.0psi -> out_bar", 1.5),
		Entry("from a ratio of two literals through an average",
			"import math\np_psi -> 3.0psi / 2.0psi -> math.avg() -> out_bar", 1.5),
		Entry("from a ratio of two literals through a variable",
			"sequence main() {\nv := 1.0bar\nstage s {\n"+
				"p_psi -> 3.0psi / 2.0psi -> v\nv -> out_bar\n}\n}\np_psi => main()",
			1.5),
		Entry("from a ratio of two literals through a variable of a function body",
			"func f(v f64 psi) {\nr := 3.0psi / 2.0psi\nout_bar = r\n}\n"+
				"p_psi -> f(v=p_psi)", 1.5),
		Entry("from a ratio of two literals in a variable of whole minutes",
			"func f(v f64 psi) {\nr := 3h / 2h\nx i64 min := r\nout_bar = f64(x)\n}\n"+
				"p_psi -> f(v=p_psi)", 1.0),
		Entry("from a number with no unit that also goes to a channel in psi",
			"sequence main() {\nlimit := 0.0\nstage s {\nf64(p_psi) -> limit\n"+
				"limit -> out_psi\nlimit -> out_bar\n}\n}\np_psi => main()", 50.0),
		Entry("from a temperature in a variable to an input in °C",
			"func f(t f64 degC) f64 { return f64(t) }\n"+
				"sequence main() {\nheld f64 K := 300.0\nstage s {\n"+
				"p_psi -> f(t=held) -> out_bar\n}\n}\np_psi => main()", 26.85),
		Entry("from a temperature in a variable that a flow writes to an input in °C",
			"func f(t f64 degC) f64 { return f64(t) }\n"+
				"sequence main() {\nheld f64 K := 300.0\nstage s {\n"+
				"f64 K(f64(p_psi)) -> held\nheld -> f(t=held) -> out_bar\n"+
				"}\n}\np_psi => main()", 50-273.15),
		Entry("from a constant in °C to a sequence with an input in K",
			"start f64 degC := 50degC\nsequence report(t f64 K) {\nstage s {\n"+
				"f64(t) -> out_bar\n}\n}\nsequence main() {\nstage s {\n"+
				"p_psi > 10psi => report(t=start)\n}\n}\np_psi => main()", 50+273.15),
		Entry("from a variable in °C to a sequence with an input in K",
			"sequence report(t f64 K) {\nstage s {\nf64(t) -> out_bar\n}\n}\n"+
				"sequence main() {\nheld f64 degC := 0.0\nstage s {\n"+
				"f64 degC(f64(p_psi)) -> held\nheld > 10degC => report(t=held)\n"+
				"}\n}\np_psi => main()", 50+273.15),
		Entry("from a temperature in °C to a variable in K",
			"sequence main() {\nheld f64 K := 300.0\nstage s {\n"+
				"f64 degC(f64(p_psi)) -> held\nf64(held) -> out_bar\n"+
				"}\n}\np_psi => main()", 50+273.15),
		Entry("from a sum that starts with a literal in the other unit",
			"1bar + p_psi + p_psi -> out_bar", 1+2*bar),
		Entry("from an average", "import math\np_psi -> math.avg() -> out_bar", bar),
		Entry("from a function output",
			"func f(v f64 psi) f64 psi { return v }\np_psi -> f(v=p_psi) -> out_bar",
			bar),
		Entry("from an output of a function with several",
			"func f(v f64 psi) (hi f64 psi) { hi = v }\n"+
				"p_psi -> f(v=p_psi) -> { hi: out_bar }", bar),
		Entry("from a function body",
			"func f(v f64 psi) { out_bar = v }\np_psi -> f(v=p_psi)", bar),
		Entry("from a channel in a function body",
			"func f(v f64 psi) { out_bar = p_psi }\np_psi -> f(v=p_psi)", bar),
		Entry(
			"from a name for a channel in a function body",
			"func f(v f64 psi) {\nx := p_psi\nout_bar = x\n}\np_psi -> f(v=p_psi)",
			bar,
		),
		Entry("from a channel parameter",
			"func f(c chan f64 psi, v f64 psi) { out_bar = c }\n"+
				"p_psi -> f(c=p_psi, v=p_psi)", bar),
		Entry("from a channel in a calculation in a function body",
			"func f(v f64 psi) { out_bar = p_psi * 2.0 }\np_psi -> f(v=p_psi)", 2*bar),
		Entry("from a sequence",
			"sequence main() {\nstage s {\np_psi -> out_bar\n}\n}\np_psi => main()",
			bar),
	)
})

var _ = Describe("CompileModule", func() {
	// compile compiles source, a module that reads the channel p in unit.
	compile := func(ctx SpecContext, source, unit string) arc.Program {
		GinkgoHelper()
		return MustSucceed(arc.CompileModule(
			ctx,
			arc.Text{Raw: source},
			symbol.NewRoot(StaticResolver{{
				Name: "p",
				Kind: symbol.KindChannel,
				Type: types.Chan(units.In(types.F64(), unit)),
				ID:   100,
			}}, stl.NewSymbols()),
		))
	}

	DescribeTable("Should compile a body that nothing calls",
		func(ctx SpecContext, source string, same bool) {
			psi, bar := compile(ctx, source, "psi"), compile(ctx, source, "bar")
			Expect(slices.Equal(psi.WASM, bar.WASM)).To(Equal(same))
		},
		Entry("that converts no number",
			"export func f() bool { return p > 50 }", true),
		Entry("that converts a number",
			"export func f() bool { return p > 50psi }", false),
	)

	DescribeTable("Should give the exports that an importer reads",
		func(ctx SpecContext, source string, same bool) {
			psi, bar := compile(ctx, source, "psi"), compile(ctx, source, "bar")
			Expect(symbol.SameExports(psi.Symbols, bar.Symbols)).To(Equal(same))
		},
		Entry("a name for a channel", "export limit := p", true),
		Entry("a function", "export func f() f64 { return 1.0 }", true),
		Entry("a value in the unit", "export gain := p * 2.0", false),
		Entry("a value in the unit that stays in the module", "gain := p * 2.0", true),
		Entry("a struct with a channel",
			"export struct tank { pt chan f64, }\nexport ox := tank{pt = p}", false),
	)

	// compileImporter compiles source, a module that reads the channel p in unit and
	// imports from modules.
	compileImporter := func(
		ctx SpecContext, source string, modules map[string]string, unit string,
	) arc.Program {
		GinkgoHelper()
		return MustSucceed(arc.CompileModule(
			ctx,
			arc.Text{Raw: source},
			moduleRoot(modules, channelSymbols(map[string]channelDef{
				"p": {dt: units.In(types.F64(), unit), id: 100},
			})),
		))
	}

	DescribeTable("Should compile the code that it reads from a module",
		func(ctx SpecContext, source string, functions ...string) {
			program := compileImporter(ctx, source, map[string]string{
				"base":   "export func one() i64 { return 1 }",
				"middle": "import base\nexport func two() i64 { return base.one() * 2 }",
			}, "psi")
			for _, name := range functions {
				MustBeOK(program.Functions.Find(name))
			}
		},
		Entry("that it imports",
			"import base\nexport func f() i64 { return base.one() }", "base.one"),
		Entry("that an imported module imports",
			"import middle\nexport func f() i64 { return middle.two() }",
			"middle.two", "base.one"),
	)

	DescribeTable("Should compile to other code after a change of unit in a module",
		func(ctx SpecContext, imported string, same bool) {
			const source = "import gauge\nexport func f() bool { return gauge.high() }"
			modules := map[string]string{"gauge": imported}
			psi := compileImporter(ctx, source, modules, "psi")
			bar := compileImporter(ctx, source, modules, "bar")
			Expect(slices.Equal(psi.WASM, bar.WASM)).To(Equal(same))
		},
		Entry("that converts a number",
			"export func high() bool { return p > 50psi }", false),
		Entry("but not in one that converts none",
			"export func high() bool { return p > 50 }", true),
	)

	It("Should return the errors of a module", func(ctx SpecContext) {
		Expect(arc.CompileModule(
			ctx,
			arc.Text{Raw: "export func f() f64 { return missing }"},
			symbol.NewRoot(nil, stl.NewSymbols()),
		)).Error().To(MatchError(ContainSubstring("undefined symbol: missing")))
	})
})
