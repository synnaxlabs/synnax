// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package structs_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/structs"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

const tank = `
struct tank {
    log   chan str
    pt    chan f32
    limit f32
}
`

var channels = []symbol.Symbol{
	{Kind: symbol.KindChannel, Name: "a_log", Type: types.Chan(types.String()), ID: 1},
	{Kind: symbol.KindChannel, Name: "a_pt", Type: types.Chan(types.F32()), ID: 2},
	{Kind: symbol.KindChannel, Name: "b_pt", Type: types.Chan(types.F32()), ID: 3},
}

func program(
	ctx SpecContext,
	source string,
) context.Context[parser.IProgramContext] {
	GinkgoHelper()
	return context.NewRoot(
		ctx, MustSucceed(parser.Parse(source)), NewRoot(nil, channels...),
	)
}

var _ = Describe("CollectDeclarations", func() {
	It("Should declare a struct with its fields in order", func(ctx SpecContext) {
		aCtx := program(ctx, tank)
		structs.CollectDeclarations(aCtx)
		Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
		decl := MustSucceed(aCtx.Scope.Resolve(ctx, "tank"))
		Expect(decl.Kind).To(Equal(symbol.KindStruct))
		Expect(decl.Type.Inputs).To(Equal(types.Params{
			{Name: "log", Type: types.Chan(types.String())},
			{Name: "pt", Type: types.Chan(types.F32())},
			{Name: "limit", Type: types.F32()},
		}))
	})

	DescribeTable(
		"Should reject",
		func(ctx SpecContext, source, want string) {
			aCtx := program(ctx, source)
			structs.CollectDeclarations(aCtx)
			Expect(aCtx.Diagnostics.String()).To(ContainSubstring(want))
		},
		Entry(
			"a struct with no fields",
			`struct tank {}`,
			"struct 'tank' has no fields",
		),
		Entry(
			"two fields with one name",
			`struct tank { pt chan f32, pt chan f64 }`,
			"struct 'tank' has two fields with the name 'pt'",
		),
		Entry(
			"two structs with one name",
			"struct tank { pt chan f32 }\nstruct tank { limit f32 }",
			"tank",
		),
	)
})

var _ = Describe("Bind", func() {
	bind := func(
		ctx SpecContext,
		source string,
	) (context.Context[parser.IProgramContext], *symbol.Symbol, []structs.Field) {
		GinkgoHelper()
		aCtx := program(ctx, tank+source)
		structs.CollectDeclarations(aCtx)
		local := aCtx.AST.TopLevelItem(1).VariableDeclaration().LocalVariable()
		value := parser.StructValueOf(local.Expression())
		Expect(value).ToNot(BeNil())
		decl, fields := structs.Bind(aCtx, value)
		return aCtx, decl, fields
	}

	It("Should give each field its value in the order of the struct", func(
		ctx SpecContext,
	) {
		aCtx, decl, fields := bind(
			ctx, `tank_a := tank{limit = 300, pt = a_pt, log = a_log}`,
		)
		Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
		Expect(decl.Name).To(Equal("tank"))
		Expect(fields).To(HaveLen(3))
		Expect(fields[0].Param.Name).To(Equal("log"))
		Expect(fields[0].Type.GetText()).To(Equal("chanstr"))
		Expect(fields[0].Value.Expression().GetText()).To(Equal("a_log"))
		Expect(fields[2].Param.Name).To(Equal("limit"))
		Expect(fields[2].Value.Expression().GetText()).To(Equal("300"))
	})

	It("Should give a field with no value a nil value", func(ctx SpecContext) {
		aCtx, _, fields := bind(ctx, `tank_a := tank{pt = a_pt}`)
		Expect(aCtx.Diagnostics.String()).To(ContainSubstring(
			"struct 'tank' needs a value for fields 'log', 'limit'",
		))
		Expect(fields).To(HaveLen(3))
		Expect(fields[0].Value).To(BeNil())
		Expect(fields[1].Value).ToNot(BeNil())
	})

	DescribeTable("Should reject",
		func(ctx SpecContext, source, want string) {
			aCtx, _, _ := bind(ctx, source)
			Expect(aCtx.Diagnostics.String()).To(ContainSubstring(want))
		},
		Entry(
			"one field with no value",
			`tank_a := tank{log = a_log, pt = a_pt}`,
			"struct 'tank' needs a value for field 'limit'",
		),
		Entry(
			"a field that the struct does not have",
			`tank_a := tank{log = a_log, pt = a_pt, limit = 300, size = 3}`,
			"struct 'tank' has no field 'size'",
		),
		Entry(
			"two values for one field",
			`tank_a := tank{log = a_log, pt = a_pt, pt = b_pt, limit = 300}`,
			"field 'pt' of struct 'tank' has two values",
		),
		Entry(
			"a name that is no struct",
			`tank_a := a_pt{limit = 300}`,
			"'a_pt' is not a struct",
		),
		Entry("a name that does not exist", `tank_a := pump{limit = 300}`, "pump"),
	)
})
