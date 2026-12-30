// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package expression_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Struct arguments", func() {
	const (
		aPt  uint32 = 1048578
		aOut uint32 = 1048579
	)
	const declarations = `
struct tank {
    pt    chan f32,
    out   chan i64,
    limit f32,
}

tank_a := tank{pt = a_pt, out = a_out, limit = 300}

func report(t tank) {
    t.out = i64(t.pt + t.limit)
}
`
	analyze := func(
		ctx SpecContext,
		source string,
	) context.Context[parser.IProgramContext] {
		GinkgoHelper()
		aCtx := context.NewRoot(
			ctx,
			MustSucceed(parser.Parse(declarations+source)),
			NewRoot(
				nil,
				symbol.Symbol{
					Name: "a_pt",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   int(aPt),
				},
				symbol.Symbol{
					Name: "a_out",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I64()),
					ID:   int(aOut),
				},
			),
		)
		analyzer.AnalyzeProgram(aCtx)
		return aCtx
	}

	DescribeTable("Should give a function the channels of the struct that it passes",
		func(ctx SpecContext, call string) {
			aCtx := analyze(ctx, "func main() {\n    "+call+"\n}")
			Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
			main := MustSucceed(aCtx.Scope.Resolve(ctx, "main"))
			Expect(main.Channels.Read).To(HaveKey(aPt))
			Expect(main.Channels.Write).To(HaveKey(aOut))
		},
		Entry("a struct variable", "report(tank_a)"),
		Entry("a struct variable in parentheses", "report((tank_a))"),
		Entry("a struct value", "report(tank{pt = a_pt, out = a_out, limit = 300})"),
		Entry(
			"a struct value with a calculation",
			"report(tank{pt = a_pt, out = a_out, limit = 2 * 150})",
		),
		Entry(
			"a struct value with the fields of a struct variable",
			"report(tank{pt = tank_a.pt, out = tank_a.out, limit = tank_a.limit})",
		),
	)

	DescribeTable("Should reject a computed field of a top-level struct in a function",
		func(ctx SpecContext, body string) {
			aCtx := analyze(
				ctx,
				"tank_b := tank{pt = a_pt, out = a_out, limit = 2 * 3}\n"+
					"func main() {\n    "+body+"\n}",
			)
			Expect(aCtx.Diagnostics.Errors()).To(HaveLen(1), aCtx.Diagnostics.String())
			Expect(aCtx.Diagnostics.Errors()[0].Message).To(ContainSubstring(
				"cannot read 'tank_b.limit': " +
					"its initializer is not a compile-time constant",
			))
		},
		Entry("a read of the field", "x := tank_b.limit"),
		Entry("a call that takes the struct", "report(tank_b)"),
	)

	DescribeTable("Should report",
		func(ctx SpecContext, body, want string) {
			Expect(analyze(ctx, "func main() {\n    "+body+"\n}").Diagnostics.String()).
				To(ContainSubstring(want))
		},
		Entry(
			"a name that does not exist for a chan field",
			"report(tank{pt = b_pt, out = a_out, limit = 300})",
			"undefined symbol: b_pt",
		),
		Entry(
			"a name that does not exist for a value field",
			"report(tank{pt = a_pt, out = a_out, limit = peak})",
			"undefined symbol: peak",
		),
		Entry(
			"a struct variable as a value",
			"x := tank_a + 1",
			"'tank_a' holds a struct, use one of its fields",
		),
		Entry(
			"a struct value with an operator",
			"x := tank{pt = a_pt, out = a_out, limit = 300} + 1",
			"a struct value is valid only as the whole value of a ':=' variable",
		),
	)
})
