// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:ignore chanstr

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
    log   chan str,
    pt    chan f32,
    limit f32,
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
		Entry(
			"a field that is a struct",
			"struct tank { pt chan f32 }\nstruct site { main tank }",
			"field 'main' of struct 'site' cannot have the type 'tank'",
		),
		Entry(
			"a field that is a struct of a module",
			`struct site { main lib.tank }`,
			"field 'main' of struct 'site' cannot have the type 'lib.tank'",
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

var _ = Describe("Arguments", func() {
	// analyzed returns a context, the type of fill, and the arguments of its call.
	analyzed := func(
		ctx SpecContext,
		source string,
	) (context.Context[parser.IProgramContext], types.Type, []symbol.Argument) {
		GinkgoHelper()
		aCtx := program(ctx, tank+source)
		structs.CollectDeclarations(aCtx)
		decl := MustSucceed(aCtx.Scope.Resolve(ctx, "tank"))
		MustSucceed(aCtx.Scope.Add(ctx, symbol.Symbol{
			Name: "tank_a", Kind: symbol.KindVariable, Struct: decl,
		}))
		items := aCtx.AST.AllTopLevelItem()
		local := items[len(items)-1].VariableDeclaration().LocalVariable()
		_, call := parser.ExpressionCall(local.Expression())
		fnType := types.Function(types.FunctionProperties{Inputs: types.Params{
			{Name: "t", Type: types.Struct("tank", decl.Type.Inputs)},
			{Name: "gain", Type: types.F32()},
		}})
		return aCtx, fnType, symbol.CallArguments(call)
	}

	Describe("ParamType", func() {
		paramType := func(
			ctx SpecContext,
			typ string,
		) (context.Context[parser.IProgramContext], types.Type, *symbol.Symbol) {
			GinkgoHelper()
			aCtx := program(ctx, tank+"func f(t "+typ+") {\n}")
			structs.CollectDeclarations(aCtx)
			input := aCtx.AST.TopLevelItem(1).FunctionDeclaration().InputList().Input(0)
			t, decl := structs.ParamType(aCtx, input.StructType())
			return aCtx, t, decl
		}

		It("Should give the struct that the type names", func(ctx SpecContext) {
			aCtx, t, decl := paramType(ctx, "tank")
			Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
			Expect(t.Kind).To(Equal(types.KindStruct))
			Expect(t.Name).To(Equal("tank"))
			Expect(t.Inputs).To(Equal(decl.Type.Inputs))
			Expect(decl.Name).To(Equal("tank"))
		})

		DescribeTable("Should report a type that is no struct",
			func(ctx SpecContext, typ, want string) {
				aCtx, t, decl := paramType(ctx, typ)
				Expect(aCtx.Diagnostics.String()).To(ContainSubstring(want))
				Expect(t.IsValid()).To(BeFalse())
				Expect(decl).To(BeNil())
			},
			Entry("a channel", "a_pt", "'a_pt' is not a struct"),
			Entry("a name that does not exist", "nothing", "nothing"),
		)
	})

	Describe("Holder", func() {
		DescribeTable("Should give only a name that holds a struct",
			func(ctx SpecContext, arg string, holds bool) {
				aCtx, _, args := analyzed(ctx, "r := fill("+arg+")")
				holder := structs.Holder(aCtx, args[0].Expr)
				Expect(holder != nil).To(Equal(holds))
			},
			Entry("a struct variable", "tank_a", true),
			Entry("a channel", "a_pt", false),
			Entry("a struct value", "tank{pt = a_pt}", false),
			Entry("a literal", "5", false),
			Entry("a name that does not exist", "nothing", false),
		)
	})

	Describe("Expand", func() {
		It("Should replace a struct value with one argument for each field", func(
			ctx SpecContext,
		) {
			aCtx, fnType, args := analyzed(
				ctx, `r := fill(tank{limit = 300, pt = a_pt, log = a_log}, 2)`,
			)
			expanded, fields := structs.Expand(aCtx, "func", "fill", fnType, args, "")
			Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
			Expect(expanded.Inputs).To(Equal(types.Params{
				{Name: "t.log", Type: types.Chan(types.String())},
				{Name: "t.pt", Type: types.Chan(types.F32())},
				{Name: "t.limit", Type: types.F32()},
				{Name: "gain", Type: types.F32()},
			}))
			names := make([]string, len(fields))
			for i, arg := range fields {
				names[i] = arg.Name + "=" + arg.Expr.GetText()
			}
			Expect(names).To(Equal(
				[]string{"t.log=a_log", "t.pt=a_pt", "t.limit=300", "gain=2"},
			))
		})

		It("Should take a struct variable with no argument for a field", func(
			ctx SpecContext,
		) {
			aCtx, fnType, args := analyzed(ctx, `r := fill(tank_a, 2)`)
			expanded, fields := structs.Expand(aCtx, "func", "fill", fnType, args, "")
			Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
			Expect(expanded.Inputs).To(Equal(
				types.Params{{Name: "gain", Type: types.F32()}},
			))
			Expect(fields).To(HaveLen(1))
			Expect(fields[0].Name).To(Equal("gain"))
		})

		It("Should keep a struct parameter that has no argument", func(
			ctx SpecContext,
		) {
			aCtx, fnType, args := analyzed(ctx, `r := fill()`)
			expanded, fields := structs.Expand(aCtx, "func", "fill", fnType, args, "")
			Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
			Expect(expanded.Inputs).To(Equal(fnType.Inputs))
			Expect(fields).To(BeEmpty())
		})

		It("Should not change a call of a function with no struct parameter", func(
			ctx SpecContext,
		) {
			aCtx, _, args := analyzed(ctx, `r := fill(1, 2)`)
			fnType := types.Function(types.FunctionProperties{Inputs: types.Params{
				{Name: "a", Type: types.F32()},
			}})
			expanded, same := structs.Expand(aCtx, "func", "fill", fnType, args, "")
			Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
			Expect(expanded).To(Equal(fnType))
			Expect(same).To(Equal(args))
		})

		DescribeTable("Should report",
			func(ctx SpecContext, call, want string) {
				aCtx, fnType, args := analyzed(ctx, "r := "+call)
				structs.Expand(aCtx, "func", "fill", fnType, args, "")
				Expect(aCtx.Diagnostics.String()).To(ContainSubstring(want))
			},
			Entry(
				"an argument that is no struct",
				"fill(a_pt, 2)",
				"argument for parameter 't' of func 'fill' must be a 'tank' struct",
			),
			Entry(
				"two arguments for one struct parameter",
				"fill(t = tank_a, t = tank_a)",
				"duplicate argument: parameter 't' of func 'fill'",
			),
			Entry(
				"more arguments than parameters",
				"fill(tank_a, 2, 3)",
				"too many arguments: func 'fill' takes at most 2",
			),
			Entry(
				"a value for a chan field",
				"fill(tank{log = a_log, pt = 1, limit = 1}, 2)",
				"field 'pt' of struct 'tank' must be a channel",
			),
			Entry(
				"a channel for a value field",
				"fill(tank{log = a_log, pt = a_pt, limit = b_pt}, 2)",
				"field 'limit' of struct 'tank' has the type f32, which cannot follow a "+
					"channel",
			),
			Entry(
				"a value of a struct that does not exist",
				"fill(pump{pt = a_pt}, 2)",
				"pump",
			),
		)

		It("Should report a value of another struct", func(ctx SpecContext) {
			aCtx, fnType, args := analyzed(
				ctx,
				"struct pump {\n    pt chan f32,\n}\nr := fill(pump{pt = a_pt}, 2)",
			)
			structs.Expand(aCtx, "func", "fill", fnType, args, "")
			Expect(aCtx.Diagnostics.String()).To(ContainSubstring(
				"argument for parameter 't' of func 'fill' must be a 'tank' struct",
			))
		})

		It("Should keep an argument with a name that no parameter has", func(
			ctx SpecContext,
		) {
			aCtx, fnType, args := analyzed(ctx, `r := fill(size = 2)`)
			_, kept := structs.Expand(aCtx, "func", "fill", fnType, args, "")
			Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
			Expect(kept).To(HaveLen(1))
			Expect(kept[0].Name).To(Equal("size"))
		})

		It("Should take a calculation as the value of a value field", func(
			ctx SpecContext,
		) {
			aCtx, fnType, args := analyzed(
				ctx, `r := fill(tank{log = a_log, pt = a_pt, limit = 2 * 3}, 2)`,
			)
			_, fields := structs.Expand(aCtx, "func", "fill", fnType, args, "")
			Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
			Expect(fields[2].Name).To(Equal("t.limit"))
			Expect(fields[2].Expr.GetText()).To(Equal("2*3"))
		})
	})
})

var _ = Describe("CheckValue", func() {
	limit := types.Param{Name: "limit", Type: types.F32()}

	// check checks value for the field limit, at the top level or in a function.
	check := func(
		ctx SpecContext,
		value string,
		inFunction bool,
	) (context.Context[parser.IProgramContext], bool) {
		GinkgoHelper()
		aCtx := program(ctx, tank+"func f() {}")
		structs.CollectDeclarations(aCtx)
		decl := MustSucceed(aCtx.Scope.Resolve(ctx, "tank"))
		if inFunction {
			aCtx = aCtx.WithScope(MustSucceed(aCtx.Scope.Add(ctx, symbol.Symbol{
				Name: "f",
				Kind: symbol.KindFunction,
				AST:  aCtx.AST.TopLevelItem(1).FunctionDeclaration(),
			})))
		}
		expr, diag := parser.ParseExpression(value)
		Expect(diag).To(BeNil())
		return aCtx, structs.CheckValue(aCtx, decl, limit, expr)
	}

	DescribeTable("Should accept in a function",
		func(ctx SpecContext, value string) {
			aCtx, ok := check(ctx, value, true)
			Expect(ok).To(BeTrue())
			Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
			Expect(*aCtx.FieldValues).To(BeEmpty())
		},
		Entry("a channel", "a_pt"),
		Entry("a calculation with a channel", "a_pt * 2"),
	)

	DescribeTable("Should reject outside a function",
		func(ctx SpecContext, value string) {
			aCtx, ok := check(ctx, value, false)
			Expect(ok).To(BeFalse())
			Expect(aCtx.Diagnostics.String()).To(ContainSubstring(
				"field 'limit' of struct 'tank' has the type f32, which cannot follow a " +
					"channel",
			))
			Expect(*aCtx.FieldValues).To(BeEmpty())
		},
		Entry("a channel", "a_pt"),
		Entry("a channel in parentheses", "(a_pt)"),
	)

	It("Should leave another value outside a function to the check of the reads", func(
		ctx SpecContext,
	) {
		aCtx, ok := check(ctx, "a_pt * 2", false)
		Expect(ok).To(BeTrue())
		Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
		Expect(*aCtx.FieldValues).To(HaveLen(1))
		Expect((*aCtx.FieldValues)[0].Expr.GetText()).To(Equal("a_pt*2"))
		Expect((*aCtx.FieldValues)[0].Struct).To(Equal("tank"))
		Expect((*aCtx.FieldValues)[0].Field).To(Equal(limit))
	})
})
