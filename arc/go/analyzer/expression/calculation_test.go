// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/testutil"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	unitMS  = &types.Unit{Dimensions: types.DimTime, Scale: 1e6, Name: "ms"}
	unitS   = &types.Unit{Dimensions: types.DimTime, Scale: 1e9, Name: "s"}
	unitMin = &types.Unit{Dimensions: types.DimTime, Scale: 60e9, Name: "min"}
	unitPa  = types.ReadUnit("Pa")
	unitPsi = types.ReadUnit("psi")
	unitNS  = &types.Unit{Dimensions: types.DimTime, Scale: 1, Name: "ns"}
	unitHz  = types.ReadUnit("Hz")
)

var _ = Describe("CheckUnits", func() {
	i64 := func(unit *types.Unit) types.Type {
		return types.WithUnit(types.I64(), unit)
	}
	check := func(
		bCtx SpecContext,
		source string,
		w expression.Write,
	) (*diagnostics.Diagnostics, bool, bool) {
		GinkgoHelper()
		expr := MustSucceed(parser.ParseExpression(source))
		ctx := acontext.NewRoot(bCtx, expr, nil)
		w.AST, w.Expr, w.Subject = expr, expr, "'d'"
		converts, ok := expression.CheckUnits(ctx, w)
		return ctx.Diagnostics, converts, ok
	}

	DescribeTable(
		"values that the target takes",
		func(bCtx SpecContext, source string, to types.Type, converts bool, warnings int) {
			diag, got, ok := check(bCtx, source, expression.Write{
				Source: i64(unitS),
				Target: to,
			})
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(converts))
			Expect(diag.Errors()).To(BeEmpty())
			found := testutil.Warnings(diag)
			Expect(found).To(HaveLen(warnings), diag.String())
			for _, w := range found {
				Expect(w.Code).To(Equal(codes.UnitPrecisionLoss.Code))
			}
		},
		Entry("the same unit", "x", i64(unitS), false, 0),
		Entry("a smaller unit", "x", i64(unitMS), true, 0),
		Entry("a larger unit", "x", i64(unitMin), true, 1),
		Entry("a float in a larger unit",
			"x", types.WithUnit(types.F64(), unitMin), true, 0),
		Entry("a literal with no remainder", "120s", i64(unitMin), false, 0),
		Entry("a literal with a remainder", "90s", i64(unitMin), false, 1),
		Entry("a target that is not a number", "x", types.String(), false, 0),
	)

	DescribeTable("rates that a time span takes",
		func(bCtx SpecContext, source string, to types.Type, converts bool) {
			diag, got, ok := check(bCtx, source, expression.Write{
				Source: i64(unitHz),
				Target: to,
			})
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(converts))
			Expect(diag).To(HaveNoDiagnostics())
		},
		Entry("a variable", "x", i64(unitNS), true),
		Entry("a variable with a period that is not whole", "x", i64(unitMin), true),
		Entry("a float", "x", types.WithUnit(types.F64(), unitS), true),
		Entry("a literal", "10Hz", i64(unitNS), false),
		Entry("a literal with a period that rounds", "60Hz", i64(unitMS), false),
		Entry("a literal of zero", "0Hz", i64(unitS), false),
		Entry("a literal for a float",
			"10Hz", types.WithUnit(types.F64(), unitS), false),
	)

	DescribeTable("rates with a period that rounds to 0",
		func(bCtx SpecContext, source string, to types.Type, message string) {
			diag, converts, ok := check(bCtx, source, expression.Write{
				Source: i64(unitHz),
				Target: to,
			})
			Expect(ok).To(BeTrue())
			Expect(converts).To(BeFalse())
			Expect(diag.Errors()).To(BeEmpty())
			found := testutil.Warnings(diag)
			Expect(found).To(HaveLen(1), diag.String())
			Expect(found[0].Code).To(Equal(codes.UnitPrecisionLoss.Code))
			Expect(found[0].Message).To(Equal(message))
		},
		Entry("a literal for a larger time span", "10Hz", i64(unitS),
			"unit precision loss: the period of a rate in Hz rounds to 0 s"),
		Entry("a literal with a period of half of the unit", "2Hz", i64(unitS),
			"unit precision loss: the period of a rate in Hz rounds to 0 s"),
		Entry("a negative literal", "-10Hz", i64(unitS),
			"unit precision loss: the period of a rate in Hz rounds to 0 s"),
	)

	DescribeTable("values that the target rejects",
		func(bCtx SpecContext, from, to types.Type, message string) {
			diag, converts, ok := check(bCtx, "x", expression.Write{
				Source: from,
				Target: to,
			})
			Expect(ok).To(BeFalse())
			Expect(converts).To(BeFalse())
			Expect(diag.Errors()).To(HaveLen(1), diag.String())
			Expect(diag.Errors()[0].Message).To(Equal(message))
		},
		Entry("a target with no unit", i64(unitS), types.I64(),
			"missing unit: 'd' has no unit and cannot take a value in s"),
		Entry("another dimension", i64(unitS), i64(unitPa),
			"incompatible dimensions: cannot write s to 'd' (Pa)"),
		Entry("a series in another dimension",
			types.Series(i64(unitS)), types.Series(i64(unitPa)),
			"incompatible dimensions: cannot write s to 'd' (Pa)"),
		Entry("a time span for a rate", i64(unitS), i64(unitHz),
			"incompatible dimensions: cannot write s to 'd' (Hz)"),
		Entry("a rate for a pressure", i64(unitHz), i64(unitPa),
			"incompatible dimensions: cannot write Hz to 'd' (Pa)"),
		Entry("a series of rates for a series of time spans",
			types.Series(i64(unitHz)), types.Series(i64(unitNS)),
			"incompatible dimensions: cannot write Hz to 'd' (ns)"),
		Entry("a rate for each element of a series of time spans",
			i64(unitHz), types.Series(i64(unitNS)),
			"incompatible dimensions: cannot write Hz to 'd' (ns)"),
	)

	DescribeTable(
		"series in another unit of one dimension",
		func(bCtx SpecContext, source string, to *types.Unit, converts bool, warnings int) {
			diag, got, ok := check(bCtx, source, expression.Write{
				Source: types.Series(i64(unitS)),
				Target: types.Series(i64(to)),
			})
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(converts))
			Expect(diag.Errors()).To(BeEmpty())
			Expect(testutil.Warnings(diag)).To(HaveLen(warnings), diag.String())
		},
		Entry("a smaller unit", "x", unitMS, true, 0),
		Entry("a larger unit, which truncates", "x", unitMin, true, 1),
		Entry(
			"a literal, which the compiler writes in the unit",
			"[1s]",
			unitMS,
			false,
			0,
		),
	)

	It("Should reject a rate for a target of its own dimension only", func(
		bCtx SpecContext,
	) {
		diag, converts, ok := check(bCtx, "x", expression.Write{
			Source:        i64(unitHz),
			Target:        i64(unitNS),
			SameDimension: true,
		})
		Expect(ok).To(BeFalse())
		Expect(converts).To(BeFalse())
		Expect(diag.Errors()).To(HaveLen(1), diag.String())
		Expect(diag.Errors()[0].Message).To(Equal(
			"incompatible dimensions: cannot write Hz to 'd' (ns)",
		))
	})

	It("Should convert a time span for a target of its own dimension only", func(
		bCtx SpecContext,
	) {
		diag, converts, ok := check(bCtx, "x", expression.Write{
			Source:        i64(unitS),
			Target:        i64(unitMS),
			SameDimension: true,
		})
		Expect(ok).To(BeTrue())
		Expect(converts).To(BeTrue())
		Expect(diag).To(HaveNoDiagnostics())
	})

	It("Should leave the truncation warning to the lowering", func(bCtx SpecContext) {
		diag, converts, ok := check(bCtx, "x", expression.Write{
			Source:  i64(unitS),
			Target:  i64(unitMin),
			Lowered: true,
		})
		Expect(ok).To(BeTrue())
		Expect(converts).To(BeTrue())
		Expect(diag).To(HaveNoDiagnostics())
	})
})

var _ = Describe("CheckOperandUnits", func() {
	in := func(t types.Type, unit *types.Unit) types.Type {
		return types.WithUnit(t, unit)
	}
	check := func(
		bCtx SpecContext,
		left, right types.Type,
	) *diagnostics.Diagnostics {
		GinkgoHelper()
		expr := MustSucceed(parser.ParseExpression("x"))
		ctx := acontext.NewRoot(bCtx, expr, nil)
		expression.CheckOperandUnits(ctx, left, right)
		return ctx.Diagnostics
	}

	DescribeTable("operands that convert",
		func(bCtx SpecContext, left, right types.Type, warnings ...string) {
			diag := check(bCtx, left, right)
			Expect(diag.Errors()).To(BeEmpty())
			found := testutil.Warnings(diag)
			Expect(found).To(HaveLen(len(warnings)), diag.String())
			for i, w := range found {
				Expect(w.Code).To(Equal(codes.UnitPrecisionLoss.Code))
				Expect(w.Message).To(ContainSubstring(warnings[i]))
			}
		},
		Entry("the same unit", in(types.I64(), unitS), in(types.I64(), unitS)),
		Entry("a whole factor", in(types.I64(), unitS), in(types.I64(), unitMS)),
		Entry("a factor that is not whole",
			in(types.I64(), unitPsi), in(types.I64(), unitPa), "from psi to Pa"),
		Entry("the larger unit on the right",
			in(types.I64(), unitPa), in(types.I64(), unitPsi), "from psi to Pa"),
		Entry("a float by a factor that is not whole",
			in(types.F64(), unitPsi), in(types.F64(), unitPa)),
		Entry("another dimension", in(types.I64(), unitS), in(types.I64(), unitPa)),
		Entry("no unit on one side", in(types.I64(), unitS), types.I64()),
		Entry("an integer series by a whole factor",
			types.Series(in(types.I64(), unitS)), in(types.I64(), unitMS)),
		Entry("an integer series in the smaller unit",
			types.Series(in(types.I64(), unitPa)), in(types.I64(), unitPsi),
			"from psi to Pa"),
		Entry("a float series by a factor that is not whole",
			types.Series(in(types.F64(), unitPsi)), in(types.F64(), unitPa)),
		Entry("an integer series by a factor that is not whole",
			types.Series(in(types.I64(), unitPsi)), in(types.I64(), unitPa),
			"from psi to Pa"),
		Entry("a 32-bit series by a whole factor that does not fit",
			types.Series(in(types.I32(), unitMin)), in(types.I32(), unitNS)),
	)
})

var _ = Describe("CheckCancelledUnits", func() {
	DescribeTable("a product in a and b",
		func(
			bCtx SpecContext,
			t types.Type,
			a, b string,
			expected ...diagnostics.ErrorCode,
		) {
			expr := MustSucceed(parser.ParseExpression("x * y"))
			root := symbol.NewRoot(nil, nil, symbol.WithConversionsReported())
			ctx := acontext.NewRoot(bCtx, expr, root)
			unit, from := types.OperatorUnit("*", types.ReadUnit(a), types.ReadUnit(b))
			expression.CheckCancelledUnits(ctx, t, unit, from)
			found := lo.Map(
				*ctx.Diagnostics,
				func(d diagnostics.Diagnostic, _ int) diagnostics.ErrorCode {
					return d.Code
				},
			)
			Expect(found).To(ConsistOf(expected))
		},
		Entry("a decimal", types.F64(), "Hz", "ms", codes.UnitConverted.Code),
		Entry("an integer by a whole factor",
			types.I64(), "kHz", "s", codes.UnitConverted.Code),
		Entry("an integer by a factor that is not whole", types.I64(), "Hz", "ms",
			codes.UnitConverted.Code, codes.UnitPrecisionLoss.Code),
		Entry("an integer by a whole factor to a unit",
			types.I64(), "psi·s", "1/ms", codes.UnitConverted.Code),
		Entry("an integer by a factor that is not whole to a unit",
			types.I64(), "L/min", "s",
			codes.UnitConverted.Code, codes.UnitPrecisionLoss.Code),
		Entry("no unit", types.I64(), "", ""),
	)
})

var _ = DescribeTable("CountsFromOffset",
	func(unit string, want bool) {
		Expect(expression.CountsFromOffset(types.ReadUnit(unit))).To(Equal(want))
	},
	Entry("°C", "°C", true),
	Entry("°F", "°F", true),
	Entry("K, which counts from absolute zero", "K", false),
	Entry("a difference in °C", "Δ°C", false),
	Entry("a rate in °C", "°C/s", false),
	Entry("another unit", "psi", false),
	Entry("no unit", "", false),
)

var _ = Describe("IsReading", func() {
	degC, psi := types.ReadUnit("degC"), types.ReadUnit("psi")
	root := func() *symbol.Symbol {
		in := func(unit *types.Unit) types.Type { return types.WithUnit(types.F64(), unit) }
		return NewRoot(
			nil,
			symbol.Symbol{
				Name: "temp", Kind: symbol.KindChannel, Type: types.Chan(in(degC)),
			},
			symbol.Symbol{
				Name: "pressure", Kind: symbol.KindChannel, Type: types.Chan(in(psi)),
			},
			symbol.Symbol{Name: "param", Kind: symbol.KindInput, Type: in(degC)},
			symbol.Symbol{
				Name:    "copied",
				Kind:    symbol.KindVariable,
				Type:    in(degC),
				Reading: true,
			},
			symbol.Symbol{Name: "typed", Kind: symbol.KindVariable, Type: in(degC)},
		)
	}

	DescribeTable("the value of an expression",
		func(bCtx SpecContext, source string, reading bool) {
			expr := MustSucceed(parser.ParseExpression(source))
			ctx := acontext.NewRoot(bCtx, expr, root())
			expression.Analyze(ctx)
			Expect(ctx.Diagnostics.Errors()).To(BeEmpty())
			Expect(expression.IsReading(ctx, expr)).To(Equal(reading))
		},
		Entry("a channel", "temp", true),
		Entry("a parameter", "param", true),
		Entry("a variable that starts as a reading", "copied", true),
		Entry("a variable that starts as a number", "typed", false),
		Entry("a literal", "20degC", false),
		Entry("a sum with a reading", "20degC + temp", true),
		Entry("a difference", "temp - 20degC", false),
		Entry("the opposite of a reading", "-param", true),
		Entry("a reading in parentheses", "(temp)", true),
		Entry("a channel in another unit", "pressure", false),
	)

	It("Should report nothing for no node", func(bCtx SpecContext) {
		expr := MustSucceed(parser.ParseExpression("temp"))
		Expect(expression.IsReading(acontext.NewRoot(bCtx, expr, root()), nil)).
			To(BeFalse())
	})
})

var _ = Describe("TakeUnit", func() {
	seconds := types.WithUnit(types.I64(), unitS)

	DescribeTable("the node of an expression",
		func(
			bCtx SpecContext,
			kind symbol.Kind,
			t types.Type,
			unit, input, output *types.Unit,
		) {
			expr := MustSucceed(parser.ParseExpression("x * 2"))
			root := NewRoot(nil)
			node := MustSucceed(root.Add(bCtx, symbol.Symbol{
				Kind: kind,
				AST:  expr,
				Type: types.Function(types.FunctionProperties{
					Inputs:  types.Params{{Name: ir.DefaultInputParam, Type: t}},
					Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: t}},
				}),
			}))
			expression.TakeUnit(acontext.NewRoot(bCtx, expr, root), expr, unit)
			Expect(node.Type.Inputs[0].Type.Unwrap().Unit).To(BeIdenticalTo(input))
			Expect(node.Type.Outputs[0].Type.Unwrap().Unit).To(BeIdenticalTo(output))
		},
		Entry("an output takes the unit",
			symbol.KindFunction, seconds, unitMS, unitS, unitMS),
		Entry("a series takes the unit on its element",
			symbol.KindFunction, types.Series(seconds), unitMS, unitS, unitMS),
		Entry("a constant takes the unit on its input",
			symbol.KindConstant, seconds, unitMS, unitMS, unitMS),
		Entry(
			"a node with no unit keeps none",
			symbol.KindFunction,
			types.I64(),
			unitMS,
			(*types.Unit)(nil),
			(*types.Unit)(nil),
		),
		Entry("a node in another dimension keeps its unit",
			symbol.KindFunction, seconds, unitPa, unitS, unitS),
		Entry("a rate takes the unit of a time span",
			symbol.KindFunction, types.WithUnit(types.I64(), unitHz),
			unitNS, unitHz, unitNS),
		Entry("a time span keeps its unit for a rate",
			symbol.KindFunction, seconds, unitHz, unitS, unitS),
	)

	It("Should do nothing for an expression with no node", func(bCtx SpecContext) {
		expr := MustSucceed(parser.ParseExpression("x * 2"))
		ctx := acontext.NewRoot(bCtx, expr, nil)
		Expect(func() { expression.TakeUnit(ctx, expr, unitMS) }).ToNot(Panic())
	})
})
