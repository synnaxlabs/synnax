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
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	xdiagnostics "github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Use before declaration", func() {
	channel := func(name string, t types.Type, id int) symbol.Symbol {
		return symbol.Symbol{Name: name, Kind: symbol.KindChannel, Type: t, ID: id}
	}
	others := []symbol.Symbol{
		channel("out", types.Chan(types.F64()), 20),
		channel("trig", types.Chan(types.U8()), 30),
	}
	pt := channel("pt", types.Chan(types.F64()), 10)
	analyze := func(
		ctx SpecContext,
		source string,
		channels ...symbol.Symbol,
	) xdiagnostics.Diagnostics {
		GinkgoHelper()
		_, diagnostics := text.Analyze(
			ctx,
			MustSucceed(text.Parse(text.Text{Raw: source})),
			NewRoot(StaticResolver(append(channels, others...))),
		)
		return *diagnostics
	}

	DescribeTable("Should refuse a declaration of a name that the code above uses, "+
		"with and without a channel of the name",
		func(ctx SpecContext, source string) {
			Expect(analyze(ctx, source)).
				To(ContainElement(HaveField("Code", codes.SymbolUndefined.Code)))
			Expect(analyze(ctx, source, pt)).To(ContainElement(SatisfyAll(
				HaveField("Code", codes.UseBeforeDeclaration.Code),
				HaveField("Message", ContainSubstring(
					"rename the variable, or write the channel as 'pt'",
				)),
			)))
		},
		Entry("a read in an expression",
			"func f() f64 {\n\ty := pt * 2.0\n\tpt := 2.0\n\treturn y\n}"),
		Entry("a read into a typed variable",
			"func f() f64 {\n\ty f64 := pt\n\tpt := 2.0\n\treturn y\n}"),
		Entry("a read in the declaration itself",
			"func f() f64 {\n\tpt := pt * 2.0\n\treturn pt\n}"),
		Entry("an alias in a function",
			"func f() f64 {\n\ty := pt\n\tpt := 2.0\n\treturn y\n}"),
		Entry("a write in a function",
			"func f() {\n\tpt = 5.0\n\tpt := 2.0\n}"),
		Entry("a compound write in a function",
			"func f() {\n\tpt += 5.0\n\tpt := 2.0\n}"),
		Entry("a stateful variable",
			"func f() f64 {\n\ty := pt * 2.0\n\tpt $= 2.0\n\treturn y + pt\n}"),
		Entry("a read in a nested block", "func f() f64 {\n\ty := 0.0\n"+
			"\tif y < 1.0 {\n\t\ty = pt * 2.0\n\t}\n\tpt := 2.0\n\treturn y + pt\n}"),
		Entry("a read in a format string",
			"func f() str {\n\ty := f\"{pt}\"\n\tpt := 2.0\n\treturn y\n}"),
		Entry("a flow that starts with an expression",
			"pt * 2.0 -> out\npt := 2.0"),
		Entry("a flow that starts with the name", "pt -> out\npt := 2.0"),
		Entry("a flow that ends with the name", "1.0 -> pt\npt := 2.0"),
		Entry("an alias at the top level", "y := pt\npt := 2.0\ny -> out"),
		Entry("a typed variable at the top level",
			"y f64 := pt\npt := 2.0\ny -> out"),
		Entry("an expression at the top level",
			"y := pt * 2.0\npt := 2.0\ny -> out"),
		Entry("a read in the declaration itself at the top level",
			"pt := pt * 2.0\npt -> out"),
		Entry("an alias of the name itself at the top level", "pt := pt\npt -> out"),
		Entry("a function above a top-level variable",
			"func f() f64 {\n\treturn pt * 2.0\n}\npt := 2.0\ntrig -> f() -> out"),
		Entry(
			"an argument of a node above a top-level variable",
			"func f(a f64) f64 {\n\treturn a\n}\ntrig -> f(pt * 1.0) -> out\npt := 2.0",
		),
		Entry("an alias in a stage", "sequence main() {\n\tstage a {\n"+
			"\t\ty := pt\n\t\tpt := 2.0\n\t\ty -> out\n\t}\n}"),
		Entry("an alias in a stage of a variable that declares its sequence",
			"main := sequence {\n\tstage a {\n"+
				"\t\ty := pt\n\t\tpt := 2.0\n\t\ty -> out\n\t}\n}"),
		Entry("a flow in a stage", "sequence main() {\n\tstage a {\n"+
			"\t\tpt -> out\n\t\tpt := 2.0\n\t}\n}"),
		Entry("a transition condition in a stage", "sequence main() {\n"+
			"\tstage a {\n\t\tpt > 1.0 => b\n\t\tpt := 2.0\n\t}\n"+
			"\tstage b {\n\t}\n}"),
	)

	DescribeTable("Should accept", func(ctx SpecContext, source string) {
		Expect(analyze(ctx, source, pt)).To(BeEmpty())
	},
		Entry("a quoted channel above a variable of its name",
			"func f() f64 {\n\ty := 'pt' * 2.0\n\tpt := 2.0\n\treturn y + pt\n}"),
		Entry("a quoted alias at the top level", "y := 'pt'\npt := 2.0\ny -> out"),
		Entry("a use after the declaration",
			"func f() f64 {\n\tpt := 2.0\n\treturn pt\n}"),
		Entry("a use in one function and a variable in another",
			"func f() f64 {\n\treturn pt * 2.0\n}\n"+
				"func g() f64 {\n\tpt := 2.0\n\treturn pt\n}"),
		Entry("a use above a nested block that declares the name",
			"func f() f64 {\n\ty := pt * 2.0\n\tif y < 1.0 {\n"+
				"\t\tpt := 2.0\n\t\ty = pt\n\t}\n\treturn y\n}"),
		Entry("a use at the top level and a variable in a function",
			"pt -> out\nfunc f() f64 {\n\tpt := 2.0\n\treturn pt\n}"),
		Entry("a use above a parameter of the name",
			"pt -> out\nfunc f(pt f64) f64 {\n\treturn pt\n}"),
	)
})
