// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package constraints_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/constraints"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Constraint System", func() {
	var system *constraints.System
	BeforeEach(func() { system = constraints.New() })

	Describe("Basic Constraint Collection", func() {
		It("should track type variables", func() {
			var (
				tv1        = types.Variable("T", nil)
				constraint = types.NumericConstraint()
				tv2        = types.Variable("U", &constraint)
			)
			Expect(system.AddEquality(tv1, types.F32(), nil, "test")).To(Succeed())
			Expect(system.AddEquality(tv2, types.I32(), nil, "test")).To(Succeed())
			Expect(system.TypeVars).To(HaveLen(2))
			Expect(system.Constraints).To(HaveLen(2))
		})

		It("should track constraints between type variables", func() {
			var (
				tv1 = types.Variable("T", nil)
				tv2 = types.Variable("U", nil)
			)
			Expect(system.AddEquality(tv1, tv2, nil, "T = U")).To(Succeed())
			Expect(system.TypeVars).To(HaveLen(2))
			Expect(system.Constraints).To(HaveLen(1))
		})

		It("should handle nested type variables in channels", func() {
			var (
				constraint = types.NumericConstraint()
				tv         = types.Variable("T", &constraint)
				chanType   = types.Chan(tv)
			)
			Expect(system.AddEquality(
				chanType,
				types.Chan(types.F32()),
				nil,
				"channel types",
			)).To(Succeed())
			Expect(system.TypeVars).To(HaveLen(1))
			Expect(system.TypeVars["T"]).NotTo(BeNil())
		})
	})

	Describe("AddVariable", func() {
		It("Should resolve a variable that nothing else constrains", func() {
			c := types.FloatConstraint()
			tv := types.Variable("F", &c)
			system.AddVariable(tv)
			Expect(system.HasTypeVariables()).To(BeTrue())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(tv)).To(Equal(types.F64()))
		})

		It("Should record the element variable of a series", func() {
			system.AddVariable(types.Series(types.Variable("E", nil)))
			Expect(system.TypeVars).To(HaveKey("E"))
		})

		It("Should ignore a concrete type", func() {
			system.AddVariable(types.F32())
			Expect(system.HasTypeVariables()).To(BeFalse())
		})
	})

	Describe("HasTypeVariables", func() {
		It("should return false when no type variables exist", func() {
			Expect(system.HasTypeVariables()).To(BeFalse())
		})

		It("should return true when type variables exist", func() {
			tv := types.Variable("T", nil)
			Expect(system.AddEquality(tv, types.F32(), nil, "test")).To(Succeed())
			Expect(system.HasTypeVariables()).To(BeTrue())
		})
	})

	Describe("ApplySubstitutions", func() {
		It("should apply simple substitutions", func() {
			system.Substitutions["T"] = types.F32()
			var (
				tv     = types.Variable("T", nil)
				result = system.ApplySubstitutions(tv)
			)
			Expect(result).To(Equal(types.F32()))
		})

		It("should apply substitutions recursively", func() {
			var (
				tv1 = types.Variable("T", nil)
				tv2 = types.Variable("U", nil)
			)
			system.Substitutions["T"] = tv2
			system.Substitutions["U"] = types.I64()
			Expect(system.ApplySubstitutions(tv1)).To(Equal(types.I64()))
		})

		It("should apply substitutions in compound types", func() {
			var (
				tv       = types.Variable("T", nil)
				chanType = types.Chan(tv)
			)
			system.Substitutions["T"] = types.F64()
			Expect(
				system.ApplySubstitutions(chanType),
			).To(Equal(types.Chan(types.F64())))
		})

		It("should apply substitutions in series types", func() {
			var (
				constraint = types.NumericConstraint()
				tv         = types.Variable("T", &constraint)
				seriesType = types.Series(tv)
			)
			system.Substitutions["T"] = types.I32()
			Expect(system.ApplySubstitutions(seriesType)).
				To(Equal(types.Series(types.I32())))
		})

		It("should apply substitutions to function input types", func() {
			system.Substitutions["T"] = types.F32()
			var (
				tv    = types.Variable("T", nil)
				props = types.FunctionProperties{
					Inputs: types.Params{{Name: "x", Type: tv}},
				}
				fnType     = types.Function(props)
				result     = system.ApplySubstitutions(fnType)
				inputParam = MustBeOK(result.Inputs.Get("x"))
			)
			Expect(inputParam.Type).To(Equal(types.F32()))
		})

		It("should apply substitutions to function output types", func() {
			var (
				tv    = types.Variable("T", nil)
				props = types.FunctionProperties{
					Outputs: types.Params{{Name: "result", Type: tv}},
				}
				fnType = types.Function(props)
			)
			system.Substitutions["T"] = types.I64()
			var (
				result      = system.ApplySubstitutions(fnType)
				outputParam = MustBeOK(result.Outputs.Get("result"))
			)
			Expect(outputParam.Type).To(Equal(types.I64()))
		})

		It("should apply substitutions to function input types", func() {
			var (
				tv    = types.Variable("T", nil)
				props = types.FunctionProperties{
					Inputs: types.Params{{Name: "threshold", Type: tv}},
				}
				fnType = types.Function(props)
			)
			system.Substitutions["T"] = types.F64()
			var (
				result     = system.ApplySubstitutions(fnType)
				inputParam = MustBeOK(result.Inputs.Get("threshold"))
			)
			Expect(inputParam.Type).To(Equal(types.F64()))
		})

		It("should apply substitutions to multiple function parameters", func() {
			var (
				tv1   = types.Variable("T1", nil)
				tv2   = types.Variable("T2", nil)
				tv3   = types.Variable("T3", nil)
				props = types.FunctionProperties{
					Inputs: types.Params{
						{Name: "x", Type: tv1},
						{Name: "z", Type: tv3},
					},
					Outputs: types.Params{{Name: "y", Type: tv2}},
				}
				fnType = types.Function(props)
			)
			system.Substitutions["T1"] = types.F32()
			system.Substitutions["T2"] = types.I32()
			system.Substitutions["T3"] = types.String()
			var (
				result      = system.ApplySubstitutions(fnType)
				inputParamX = MustBeOK(result.Inputs.Get("x"))
				outputParam = MustBeOK(result.Outputs.Get("y"))
				inputParamZ = MustBeOK(result.Inputs.Get("z"))
			)
			Expect(inputParamX.Type).To(Equal(types.F32()))
			Expect(outputParam.Type).To(Equal(types.I32()))
			Expect(inputParamZ.Type).To(Equal(types.String()))
		})

		It("should handle circular substitution chains correctly", func() {
			var (
				tv1 = types.Variable("A", nil)
				tv2 = types.Variable("B", nil)
			)
			system.Substitutions["A"] = tv2
			system.Substitutions["B"] = tv1
			result := system.ApplySubstitutions(tv1)
			Expect(result.Kind).To(Equal(types.KindVariable))
		})

		It("should preserve unit from type variable when result has no unit", func() {
			var (
				unit = &types.Unit{Name: "psi", Scale: 1.0}
				tv   = types.Variable("T", nil)
			)
			tv.Unit = unit
			system.Substitutions["T"] = types.F32()
			result := system.ApplySubstitutions(tv)
			Expect(result.Kind).To(Equal(types.KindF32))
			Expect(result.Unit).To(Equal(unit))
		})

		It(
			"should keep the unit of the type variable over the unit of the result",
			func() {
				var (
					unit1      = &types.Unit{Name: "psi", Scale: 1.0}
					unit2      = &types.Unit{Name: "bar", Scale: 100000.0}
					tv         = types.Variable("T", nil)
					resultType = types.F32()
				)
				tv.Unit = unit1
				resultType.Unit = unit2
				system.Substitutions["T"] = resultType
				result := system.ApplySubstitutions(tv)
				Expect(result.Kind).To(Equal(types.KindF32))
				Expect(result.Unit).To(Equal(unit1))
			},
		)
	})

	Describe("FixUnitOf", func() {
		var (
			constraint = types.NumericConstraint()
			tv         = types.Variable("T", &constraint)
			output     = types.WithUnitOf(types.F64(), tv)
			psi        = types.ReadUnit("psi")
		)

		It("Should take the unit of the variable, not its number type", func() {
			system.Substitutions["T"] = types.WithUnit(types.I32(), psi)
			expected := types.WithUnit(types.F64(), psi)
			Expect(system.ApplySubstitutions(output)).To(Equal(expected))
			Expect(system.FixUnitOf(output)).To(Equal(expected))
		})

		It("Should have no unit when the variable has none", func() {
			system.Substitutions["T"] = types.I32()
			Expect(system.ApplySubstitutions(output)).To(Equal(types.F64()))
		})

		It("Should be per the unit of the number type", func() {
			rate := types.WithUnitOf(
				types.WithUnit(types.F64(), types.ReadUnit("s")), tv,
			)
			Expect(system.FixUnitOf(rate)).To(Equal(types.F64()))
			system.Substitutions["T"] = types.I32()
			Expect(system.FixUnitOf(rate)).To(Equal(types.F64()))
			system.Substitutions["T"] = types.WithUnit(types.I32(), psi)
			Expect(system.FixUnitOf(rate)).
				To(Equal(types.WithUnit(types.F64(), types.ReadUnit("psi/s"))))
		})

		It("Should give no unit per another in the text of a v0.62 Core", func() {
			system.LateUnits = true
			system.Substitutions["T"] = types.WithUnit(types.I32(), psi)
			Expect(system.FixUnitOf(types.WithUnitOf(
				types.WithUnit(types.F64(), types.ReadUnit("s")), tv,
			))).To(Equal(types.F64()))
			Expect(system.FixUnitOf(output)).
				To(Equal(types.WithUnit(types.F64(), psi)))
		})

		It("Should stay open until the variable has a type", func() {
			Expect(system.ApplySubstitutions(output)).To(Equal(output))
			Expect(system.FixUnitOf(output)).To(Equal(types.F64()))
		})

		It("Should not change another type", func() {
			Expect(system.FixUnitOf(tv)).To(Equal(tv))
			Expect(system.FixUnitOf(types.I32())).To(Equal(types.I32()))
		})

		It("Should not bind the variable when the output is used", func() {
			Expect(system.AddEquality(output, types.F64(), nil, "sink")).To(Succeed())
			Expect(system.AddEquality(tv, types.I32(), nil, "input")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(tv)).To(Equal(types.I32()))
			Expect(system.ApplySubstitutions(output)).To(Equal(types.F64()))
		})

		It("Should refuse a use as another number type", func() {
			Expect(system.AddEquality(output, types.I32(), nil, "sink")).
				To(MatchError(ContainSubstring("type mismatch")))
		})
	})

	Describe("ApplySubstitutions of a literal", func() {
		var (
			constraint = types.IntegerConstraint()
			bound      = types.I64()
		)
		bound.Unit = &types.Unit{Name: "ms", Scale: 1e6}

		It("Should give a literal the kind of its bound type and not the unit", func() {
			tv := types.Variable("T", &constraint)
			system.AddLiteral(tv)
			system.Substitutions["T"] = bound
			Expect(system.ApplySubstitutions(tv)).To(Equal(types.I64()))
			Expect(system.ApplySubstitutions(types.Series(tv))).
				To(Equal(types.Series(types.I64())))
		})

		It("Should keep the unit of a literal", func() {
			tv := types.Variable("T", &constraint)
			tv.Unit = &types.Unit{Name: "s", Scale: 1e9}
			system.AddLiteral(tv)
			system.Substitutions["T"] = bound
			Expect(system.ApplySubstitutions(tv).Unit).To(Equal(tv.Unit))
		})

		It("Should give any other variable the unit of its bound type", func() {
			tv := types.Variable("T", &constraint)
			system.AddVariable(tv)
			system.Substitutions["T"] = bound
			Expect(system.ApplySubstitutions(tv)).To(Equal(bound))
		})
	})

	Describe("String", func() {
		It("should format constraint system as string", func() {
			var (
				constraint = types.NumericConstraint()
				tv1        = types.Variable("T1", &constraint)
				tv2        = types.Variable("T2", nil)
			)
			Expect(system.AddEquality(tv1, types.F32(), nil, "T1 = f32")).To(Succeed())
			Expect(
				system.AddCompatible(tv2, types.I32(), nil, "T2 ~ i32"),
			).To(Succeed())
			system.Substitutions["T1"] = types.F32()
			str := system.String()
			Expect(str).To(ContainSubstring("Type Variables"))
			Expect(str).To(ContainSubstring("Constraints"))
			Expect(str).To(ContainSubstring("Substitutions"))
			Expect(str).To(ContainSubstring("T1"))
			Expect(str).To(ContainSubstring("T2"))
		})

		It("should show resolved and unresolved type: type variables", func() {
			var (
				constraint = types.NumericConstraint()
				tv1        = types.Variable("Resolved", &constraint)
				tv2        = types.Variable("Unresolved", nil)
			)
			Expect(system.AddEquality(tv1, types.F32(), nil, "test")).To(Succeed())
			Expect(system.AddEquality(tv2, tv2, nil, "test")).To(Succeed())
			system.Substitutions["Resolved"] = types.F32()
			str := system.String()
			Expect(str).To(ContainSubstring("Resolved"))
			Expect(str).To(ContainSubstring("=>"))
			Expect(str).To(ContainSubstring("Unresolved"))
			Expect(str).To(ContainSubstring("(unresolved)"))
		})

		It(
			"should distinguish equality vs compatible constraints in string output",
			func() {
				var (
					tv1 = types.Variable("T1", nil)
					tv2 = types.Variable("T2", nil)
				)
				Expect(system.AddEquality(
					tv1,
					types.F32(),
					nil,
					"equality constraint",
				)).To(Succeed())
				Expect(system.AddCompatible(
					tv2,
					types.I32(),
					nil,
					"compatible constraint",
				)).To(Succeed())
				Expect(system.String()).To(SatisfyAll(
					ContainSubstring("≡"),
					ContainSubstring("~"),
					ContainSubstring("equality constraint"),
					ContainSubstring("compatible constraint"),
				))
			},
		)

		It("should show constraint reasons", func() {
			tv := types.Variable("T", nil)
			Expect(system.AddEquality(
				tv,
				types.F32(),
				nil,
				"because we need float precision",
			)).To(Succeed())
			Expect(
				system.String(),
			).To(ContainSubstring("because we need float precision"))
		})
	})
})
