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
	"github.com/synnaxlabs/arc/symbol"
	symtestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("UntypeChannelReads", func() {
	names := symtestutil.StaticResolver{
		{Name: "raw", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 1},
		{Name: "out", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 2},
	}
	analyze := func(ctx SpecContext, src v1.Source) v1.Analysis {
		GinkgoHelper()
		w := v1.Rewriter{Ambient: stl.NewSymbols()}
		return MustBeOK(MustSucceed2(w.Analyze(ctx, src, names)))
	}

	DescribeTable("Should remove the type",
		func(ctx SpecContext, old, want string) {
			src := v1.Source{Text: old, Form: v1.FormProgram}
			got := text.Rewrite(old, v1.UntypeChannelReads(src, analyze(ctx, src)))
			Expect(got).To(Equal(want))
			src.Text = got
			a := analyze(ctx, src)
			Expect(a.Diagnostics.Errors()).To(BeEmpty())
			Expect(v1.UntypeChannelReads(src, a)).To(BeEmpty())
		},
		Entry("at the top level", "x f64 := raw * 2\n", "x := raw * 2\n"),
		Entry(
			"in a stage",
			"stage hold() {\n    x f64 kPa := raw * 1psi\n    x -> out\n}\nraw > 1 => hold()\n",
			"stage hold() {\n    x := f64 kPa(raw * 1psi)\n    x -> out\n}\nraw > 1 => hold()\n",
		),
		Entry("of each variable of a chain",
			"x f64 := raw * 2\ny f64 := x + 1\n", "x := raw * 2\ny := x + 1\n",
		),
		Entry("of a variable that calls a function below it",
			"x f64 := twice()\nfunc twice() f64 {\n    return raw * 2\n}\n",
			"x := twice()\nfunc twice() f64 {\n    return raw * 2\n}\n",
		),
		Entry("of a value that goes over two lines in parentheses",
			"x f64 := (raw *\n    2)\n", "x := (raw *\n    2)\n",
		),
		Entry("of such a value that gets a different unit",
			"x f64 kPa := (raw *\n    1psi)\ny := x\n",
			"x := f64 kPa((raw *\n    1psi))\ny := x\n",
		),
		Entry("after a comment with characters outside the first plane",
			"/* 😀😀 é */ x f64 := raw * 2\n", "/* 😀😀 é */ x := raw * 2\n",
		),
		Entry("with a cast after such a comment",
			"y := 1 // 😀\n/* 😀😀 */ x f64 kPa := raw * 1psi\n",
			"y := 1 // 😀\n/* 😀😀 */ x := f64 kPa(raw * 1psi)\n",
		),
	)

	DescribeTable(
		"Should keep",
		func(ctx SpecContext, form v1.Form, old string) {
			src := v1.Source{Text: old, Form: form}
			Expect(v1.UntypeChannelReads(src, analyze(ctx, src))).To(BeEmpty())
		},
		Entry(
			"a type in a function",
			v1.FormProgram,
			"func f() {\n    x f64 := raw * 2\n}\n",
		),
		Entry(
			"a type in a calculation",
			v1.FormCalculation,
			"x f64 := raw * 2\nreturn x",
		),
		Entry(
			"a type of a value that reads no channel",
			v1.FormProgram,
			"x f64 := 2 * 3\n",
		),
	)
})
