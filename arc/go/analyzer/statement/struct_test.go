// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package statement_test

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

const tankDecl = `
struct tank {
    log   chan str,
    pt    chan f32,
    limit f32,
}
`

func structProgram(
	ctx SpecContext,
	source string,
) context.Context[parser.IProgramContext] {
	GinkgoHelper()
	return context.NewRoot(ctx, MustSucceed(parser.Parse(source)), NewRoot(
		nil,
		symbol.Symbol{
			Kind: symbol.KindChannel,
			Name: "a_log",
			Type: types.Chan(types.String()),
			ID:   1,
		},
		symbol.Symbol{
			Kind: symbol.KindChannel,
			Name: "a_pt",
			Type: types.Chan(types.F32()),
			ID:   2,
		},
		symbol.Symbol{
			Kind: symbol.KindChannel,
			Name: "b_pt",
			Type: types.Chan(types.F32()),
			ID:   3,
		},
	))
}

var _ = Describe("Struct variables", func() {
	analyze := func(
		ctx SpecContext,
		source string,
	) context.Context[parser.IProgramContext] {
		GinkgoHelper()
		aCtx := structProgram(ctx, tankDecl+source)
		analyzer.AnalyzeProgram(aCtx)
		return aCtx
	}

	It("Should let a field read a channel that has the name of the variable", func(
		ctx SpecContext,
	) {
		aCtx := analyze(ctx, `a_pt := tank{log = a_log, pt = a_pt, limit = 300}`)
		Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
		field := MustSucceed(aCtx.Scope.Resolve(ctx, "a_pt.pt"))
		Expect(field.Type.Kind).To(Equal(types.KindChan))
	})

	It("Should declare one top-level variable for each field", func(ctx SpecContext) {
		aCtx := analyze(ctx, `tank_a := tank{log = a_log, pt = a_pt, limit = 300}`)
		Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
		variable := MustSucceed(aCtx.Scope.Resolve(ctx, "tank_a"))
		Expect(variable.HoldsStruct()).To(BeTrue())
		Expect(variable.Struct.Name).To(Equal("tank"))
		pt := variable.Field("pt")
		Expect(pt.Name).To(Equal("tank_a.pt"))
		Expect(pt.Parent).To(BeIdenticalTo(aCtx.Scope.Root()))
		Expect(pt.IsChannelReadWrite()).To(BeTrue())
		Expect(*pt.SourceID).To(Equal(2))
		limit := variable.Field("limit")
		Expect(limit.Type).To(Equal(types.F32()))
		Expect(limit.DefaultValue).To(Equal(float32(300)))
	})

	It("Should resolve a field by its dotted name", func(ctx SpecContext) {
		aCtx := analyze(ctx, `
tank_a := tank{log = a_log, pt = a_pt, limit = 300}
tank_a.pt > tank_a.limit -> out`)
		Expect(aCtx.Diagnostics.String()).To(ContainSubstring("out"))
		Expect(aCtx.Diagnostics.String()).ToNot(ContainSubstring("tank_a"))
	})

	DescribeTable("Should accept the value of a value field",
		func(ctx SpecContext, value string) {
			aCtx := analyze(
				ctx,
				"base f32 := 300\ntank_a := tank{log = a_log, pt = a_pt, "+
					"limit = "+value+"}",
			)
			Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
		},
		Entry("a literal", "300"),
		Entry("a literal with a minus sign", "-300"),
		Entry("a cast of a literal", "f32(300)"),
	)

	DescribeTable("Should reject a value of a value field that is no constant",
		func(ctx SpecContext, value string) {
			Expect(analyze(
				ctx,
				"base f32 := 300\ntank_a := tank{log = a_log, pt = a_pt, "+
					"limit = "+value+"}",
			).Diagnostics.String()).To(ContainSubstring(
				"the value of field 'limit' of struct 'tank' must be a constant",
			))
		},
		Entry("a calculation", "2 * 150"),
		Entry("a top-level variable", "base"),
		Entry("a calculation that reads a channel", "b_pt * 2"),
		Entry("a call of a function", "f32(len(\"abc\"))"),
	)

	DescribeTable("Should give one error for a value that does not fit its field",
		func(ctx SpecContext, fieldType, value, want string) {
			aCtx := structProgram(
				ctx,
				"struct pump {\n    n "+fieldType+",\n}\npump_a := pump{n = "+value+"}",
			)
			analyzer.AnalyzeProgram(aCtx)
			Expect(aCtx.Diagnostics.Errors()).
				To(HaveLen(1), aCtx.Diagnostics.String())
			Expect(aCtx.Diagnostics.String()).To(ContainSubstring(want))
		},
		Entry("above the largest value", "i8", "300", "300 overflows i8"),
		Entry("below the smallest value", "i8", "-300", "-300 overflows i8"),
		Entry("a negative number for an unsigned field", "u8", "-1", "-1 overflows u8"),
		Entry("a cast of a literal", "i8", "i8(300)", "out of range for i8"),
		Entry("a cast to another unit", "i8 ms", "i8 s(1)", "out of range for i8"),
		Entry("a cast of a calculation", "i8", "i8(2 * 3)", "must be a constant"),
		Entry("a series", "series f64", "[1.0, 2.0]", "must be a constant"),
		Entry("a literal with a unit", "i8", "300s", "out of range for i8"),
		Entry("a literal with an unknown unit", "i8", "3zz", "unknown unit: zz"),
		Entry(
			"a calculation that overflows", "i8", "2 * 300", "300 overflows i8",
		),
		Entry("a fraction for an integer field", "i8", "1.5", "type mismatch"),
	)

	DescribeTable("Should give one error for a name that is taken",
		func(ctx SpecContext, source string) {
			diags := analyze(ctx, source).Diagnostics
			Expect(diags.Errors()).To(HaveLen(1), diags.String())
			Expect(diags.String()).To(ContainSubstring("name tank_a conflicts"))
		},
		Entry(
			"a second struct variable",
			"tank_a := tank{log = a_log, pt = a_pt, limit = 300}\n"+
				"tank_a := tank{log = a_log, pt = a_pt, limit = 300}",
		),
		Entry(
			"a struct variable after a plain variable",
			"tank_a f32 := 1\ntank_a := tank{log = a_log, pt = a_pt, limit = 300}",
		),
	)

	It("Should give a return in a function with a struct return type no error", func(
		ctx SpecContext,
	) {
		diags := analyze(ctx, "func f() tank {\n    return 1\n}").Diagnostics
		Expect(diags.Errors()).To(HaveLen(1), diags.String())
		Expect(diags.String()).To(ContainSubstring(
			"a function cannot return the struct 'tank'",
		))
	})

	DescribeTable("Should give one error for a struct variable below the top level",
		func(ctx SpecContext, use string) {
			diags := analyze(
				ctx,
				"func f() {\n    x := tank{log = a_log, pt = a_pt, limit = 300}\n    "+
					use+"\n}",
			).Diagnostics
			Expect(diags.Errors()).To(HaveLen(1), diags.String())
			Expect(diags.String()).To(ContainSubstring("valid only at the top level"))
		},
		Entry("a write to a value field", "x.limit = 500"),
		Entry("a read of a value field", "y := x.limit"),
		Entry("a read of a chan field", "y := x.pt"),
	)

	DescribeTable("Should reject",
		func(ctx SpecContext, source, want string) {
			Expect(analyze(ctx, source).Diagnostics.String()).
				To(ContainSubstring(want))
		},
		Entry(
			"a literal for a chan field",
			`tank_a := tank{log = a_log, pt = 5, limit = 300}`,
			"field 'pt' of struct 'tank' must be a channel",
		),
		Entry(
			"an expression for a chan field",
			`tank_a := tank{log = a_log, pt = a_pt * 2, limit = 300}`,
			"field 'pt' of struct 'tank' must be a channel",
		),
		Entry(
			"a channel for a value field",
			`tank_a := tank{log = a_log, pt = a_pt, limit = b_pt}`,
			"field 'limit' of struct 'tank' cannot be a channel",
		),
		Entry(
			"a channel of another type for a chan field",
			`tank_a := tank{log = a_pt, pt = a_pt, limit = 300}`,
			"type mismatch",
		),
		Entry(
			"a struct variable in a function",
			`func f() { x := tank{log = a_log, pt = a_pt, limit = 300} }`,
			"struct variable 'x' is valid only at the top level",
		),
		Entry(
			"a struct variable in a stage",
			`stage s { x := tank{log = a_log, pt = a_pt, limit = 300} }`,
			"struct variable 'x' is valid only at the top level",
		),
		Entry(
			"a type on a struct variable",
			`tank_a f32 := tank{log = a_log, pt = a_pt, limit = 300}`,
			"struct variable 'tank_a' cannot have a type",
		),
		Entry(
			"a struct value in a stateful variable",
			`func f() { x $= tank{log = a_log, pt = a_pt, limit = 300} }`,
			"a struct value is valid only as the whole value of a top-level variable",
		),
		Entry(
			"a struct value as a return value",
			`func f() f32 { return tank{log = a_log, pt = a_pt, limit = 300} }`,
			"a struct value is valid only as the whole value of a top-level variable",
		),
		Entry(
			"a struct value with an operator",
			`x := tank{log = a_log, pt = a_pt, limit = 300} + 1`,
			"a struct value is valid only as the whole value of a top-level variable "+
				"or as an argument for a struct parameter",
		),
		Entry(
			"a struct variable as a value",
			"tank_a := tank{log = a_log, pt = a_pt, limit = 300}\nx := tank_a",
			"'tank_a' holds a struct, use one of its fields",
		),
		Entry(
			"a struct variable in a flow",
			"tank_a := tank{log = a_log, pt = a_pt, limit = 300}\na_pt -> tank_a",
			"'tank_a' holds a struct, use one of its fields",
		),
		Entry(
			"the name of a struct as a value",
			`x := tank`,
			"'tank' is a struct, and a struct is not a value",
		),
		Entry(
			"a new value for a field",
			"tank_a := tank{log = a_log, pt = a_pt, limit = 300}\ntank_a.limit = 500",
			"cannot reassign top-level variable 'tank_a.limit'",
		),
		Entry(
			"a new value for a field in a function",
			"tank_a := tank{log = a_log, pt = a_pt, limit = 300}\n"+
				"func f() { tank_a.limit = 500 }",
			"cannot reassign top-level variable 'tank_a.limit'",
		),
		Entry(
			"a new value for a field in a stage",
			"tank_a := tank{log = a_log, pt = a_pt, limit = 300}\n"+
				"stage s { tank_a.limit = 500 }",
			"cannot reassign top-level variable 'tank_a.limit'",
		),
		Entry(
			"a new value for a value field of a struct parameter",
			`func f(t tank) { t.limit = 500 }`,
			"cannot assign to 't.limit': a value field can only be read",
		),
		Entry(
			"a name that is no field",
			"tank_a := tank{log = a_log, pt = a_pt, limit = 300}\ntank_a.size -> a_log",
			"struct 'tank' has no field 'size'",
		),
		Entry(
			"an export outside a module",
			`export struct pump { pt chan f32 }`,
			"export is only valid in a module",
		),
	)
})
