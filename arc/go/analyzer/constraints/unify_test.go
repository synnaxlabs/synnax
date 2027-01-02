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
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/constraints"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Type Unification", func() {
	Describe("Simple Unification", func() {
		It("should unify type variable with concrete type", func() {
			var (
				system = constraints.New()
				tv     = types.Variable("T", nil)
			)
			Expect(system.AddEquality(tv, types.F32(), nil, "T = f32")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.Substitutions["T"]).To(Equal(types.F32()))
		})

		It("should unify constrained type variable with valid type", func() {
			var (
				system = constraints.New()
				tv     = types.Variable("T", new(types.NumericConstraint()))
			)
			Expect(system.AddEquality(tv, types.I64(), nil, "T = i64")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.Substitutions["T"]).To(Equal(types.I64()))
		})

		It("should fail to unify constrained type variable with invalid type", func() {
			var (
				system = constraints.New()
				tv     = types.Variable("T", new(types.NumericConstraint()))
			)
			Expect(
				system.AddEquality(tv, types.String(), nil, "T = string"),
			).To(MatchError(ContainSubstring("is not compatible with")))
		})
	})

	Describe("Units", func() {
		tv := types.Variable("T", nil)
		psi := types.WithUnit(types.F64(), types.ReadUnit("psi"))
		bar := types.WithUnit(types.F64(), types.ReadUnit("bar"))

		DescribeTable("Should give a variable the unit of one of its types",
			func(first, second types.Type) {
				system := constraints.New()
				Expect(system.AddEquality(tv, first, nil, "test")).To(Succeed())
				Expect(system.AddEquality(tv, second, nil, "test")).To(Succeed())
				Expect(system.Unify()).To(Succeed())
				Expect(system.ApplySubstitutions(tv)).To(Equal(psi))
			},
			Entry("the last one", types.F64(), psi),
			Entry("the first one", psi, types.F64()),
		)

		It("Should refuse a second unit after a type with none", func() {
			system := constraints.New()
			Expect(system.AddEquality(tv, types.F64(), nil, "test")).To(Succeed())
			Expect(system.AddEquality(tv, psi, nil, "test")).To(Succeed())
			Expect(system.AddEquality(tv, bar, nil, "test")).
				To(MatchError(ContainSubstring("bar")))
		})

		It("Should let a literal with no unit go to types in different units", func() {
			system := constraints.New()
			system.AddLiteral(tv)
			Expect(system.AddEquality(tv, psi, nil, "test")).To(Succeed())
			Expect(system.AddEquality(tv, bar, nil, "test")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(tv)).To(Equal(types.F64()))
		})

		Context("Literals in generic variables", func() {
			var (
				numeric = types.NumericConstraint()
				generic = types.Variable("generic", &numeric)
				outer   = types.Variable("outer", &numeric)
				integer = types.IntegerConstraint()
				float   = types.FloatConstraint()
				literal = func(name string, c *types.Type, u *types.Unit) types.Type {
					return types.WithUnit(types.Variable(name, c), u)
				}
			)

			DescribeTable("Should keep the unit of the literal",
				func(constraint *types.Type, unit *types.Unit, literalFirst bool) {
					system := constraints.New()
					lit := literal("lit", constraint, unit)
					system.AddLiteral(lit)
					left, right := generic, lit
					if literalFirst {
						left, right = lit, generic
					}
					Expect(system.AddEquality(left, right, nil, "test")).To(Succeed())
					Expect(system.AddEquality(generic, outer, nil, "test")).
						To(Succeed())
					Expect(system.AddCompatible(outer, bar, nil, "test")).To(Succeed())
					Expect(system.Unify()).To(Succeed())
					Expect(system.ApplySubstitutions(generic)).
						To(Equal(types.WithUnit(types.F64(), unit)))
					Expect(system.ApplySubstitutions(outer)).
						To(Equal(types.WithUnit(types.F64(), unit)))
				},
				Entry("for an integer", &integer, psi.Unit, false),
				Entry("for an integer before the variable", &integer, psi.Unit, true),
				Entry("for an integer with no unit", &integer, nil, false),
				Entry("for a float", &float, psi.Unit, false),
				Entry("for a float with no unit", &float, nil, false),
			)

			It("Should take the unit of a later use with LateUnits", func() {
				system := constraints.New()
				system.LateUnits = true
				lit := literal("lit", &integer, nil)
				system.AddLiteral(lit)
				Expect(system.AddEquality(generic, lit, nil, "test")).To(Succeed())
				Expect(system.AddCompatible(generic, bar, nil, "test")).To(Succeed())
				Expect(system.Unify()).To(Succeed())
				Expect(system.ApplySubstitutions(generic)).To(Equal(bar))
			})

			DescribeTable("Should keep the unit of a calculation with the literal",
				func(constraint *types.Type, literalFirst bool) {
					system := constraints.New()
					a := literal("a", constraint, psi.Unit)
					b := literal("b", constraint, bar.Unit)
					system.AddLiteral(a)
					system.AddLiteral(b)
					Expect(system.AddCompatible(a, b, nil, "test")).To(Succeed())
					product, _ := types.OperatorUnit("*", psi.Unit, bar.Unit)
					left, right := generic, types.WithUnit(a, product)
					if literalFirst {
						left, right = right, left
					}
					Expect(system.AddEquality(left, right, nil, "test")).To(Succeed())
					Expect(system.Unify()).To(Succeed())
					Expect(system.ApplySubstitutions(generic).Unit).To(Equal(product))
				},
				Entry("for integers", &integer, true),
				Entry("for integers after the variable", &integer, false),
				Entry("for floats", &float, true),
				Entry("for floats after the variable", &float, false),
			)
		})
	})

	Describe("Defaults", func() {
		It("Should give an unbound variable its default", func() {
			system := constraints.New()
			tv := types.Variable("elem", nil)
			system.AddDefault(tv, types.F64())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(tv)).To(Equal(types.F64()))
		})

		It("Should let a constraint override the default", func() {
			system := constraints.New()
			tv := types.Variable("elem", nil)
			system.AddDefault(tv, types.F64())
			Expect(system.AddEquality(tv, types.Bool(), nil, "test")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(tv)).To(Equal(types.Bool()))
		})

		It("Should fail on an unbound variable without a default", func() {
			system := constraints.New()
			Expect(system.AddEquality(
				types.Variable("a", nil), types.Variable("b", nil), nil, "test",
			)).To(Succeed())
			err := system.Unify()
			Expect(err).To(MatchError(constraints.ErrUnresolvedVariable))
			Expect(diagnostics.Error(err, nil).Code).
				To(Equal(codes.UnresolvedType.Code))
		})
	})

	Describe("Untyped float and integer literals", func() {
		var (
			floatConstraint = types.FloatConstraint()
			intConstraint   = types.IntegerConstraint()
			float           = types.Variable("float", &floatConstraint)
			integer         = types.Variable("integer", &intConstraint)
		)

		DescribeTable("Should take the float's type in either order",
			func(left, right types.Type) {
				system := constraints.New()
				Expect(system.AddCompatible(left, right, nil, "test")).To(Succeed())
				Expect(system.Unify()).To(Succeed())
				Expect(system.ApplySubstitutions(float)).To(Equal(types.F64()))
				Expect(system.ApplySubstitutions(integer)).To(Equal(types.F64()))
			},
			Entry("float first", float, integer),
			Entry("integer first", integer, float),
		)

		DescribeTable(
			"Should keep the float's constraint with an exact float in either order",
			func(firstIsFloat bool) {
				exactConstraint := types.ExactIntegerFloatConstraint()
				exact := types.Variable("exact", &exactConstraint)
				left, right := float, exact
				if !firstIsFloat {
					left, right = exact, float
				}
				system := constraints.New()
				Expect(system.AddCompatible(left, right, nil, "test")).To(Succeed())
				Expect(system.AddEquality(exact, types.I32(), nil, "test")).
					To(MatchError(ContainSubstring("i32")))
			},
			Entry("float first", true),
			Entry("exact float first", false),
		)

		DescribeTable(
			"Should keep the float's constraint with a numeric variable in either order",
			func(firstIsFloat bool) {
				numericConstraint := types.NumericConstraint()
				numeric := types.Variable("numeric", &numericConstraint)
				left, right := float, numeric
				if !firstIsFloat {
					left, right = numeric, float
				}
				system := constraints.New()
				Expect(system.AddEquality(left, right, nil, "test")).To(Succeed())
				Expect(system.AddEquality(numeric, types.I32(), nil, "test")).
					To(MatchError(ContainSubstring("i32")))
			},
			Entry("float first", true),
			Entry("numeric first", false),
		)

		DescribeTable(
			"Should keep an open series element open for an integer in either order",
			func(firstIsInteger bool) {
				system := constraints.New()
				numeric := system.OpenNumeric(types.Variable("elem", nil))
				left, right := integer, numeric
				if !firstIsInteger {
					left, right = numeric, integer
				}
				Expect(system.AddEquality(left, right, nil, "test")).To(Succeed())
				Expect(system.ApplySubstitutions(integer)).To(Equal(numeric))
			},
			Entry("integer first", true),
			Entry("numeric first", false),
		)

		It("Should let an integer fix a generic numeric variable", func() {
			numericConstraint := types.NumericConstraint()
			numeric := types.Variable("T", &numericConstraint)
			system := constraints.New()
			Expect(system.AddEquality(numeric, integer, nil, "test")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(numeric)).To(Equal(types.I64()))
		})

		DescribeTable(
			"Should make an empty series element numeric for an integer in either order",
			func(firstIsInteger bool) {
				open := types.Variable("open", nil)
				left, right := integer, open
				if !firstIsInteger {
					left, right = open, integer
				}
				system := constraints.New()
				system.AddDefault(open, types.F64())
				Expect(system.AddEquality(left, right, nil, "test")).To(Succeed())
				Expect(system.AddCompatible(open, float, nil, "test")).To(Succeed())
				Expect(system.Unify()).To(Succeed())
				Expect(system.ApplySubstitutions(integer)).To(Equal(types.F64()))
			},
			Entry("integer first", true),
			Entry("open element first", false),
		)

		It("Should take a concrete f32 through the float", func() {
			system := constraints.New()
			Expect(system.AddCompatible(float, integer, nil, "test")).To(Succeed())
			Expect(system.AddEquality(float, types.F32(), nil, "test")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(integer)).To(Equal(types.F32()))
		})
	})

	Describe("Transitive Unification", func() {
		It("should unify through chains of type variables", func() {
			var (
				system = constraints.New()
				tv1    = types.Variable("T1", nil)
				tv2    = types.Variable("T2", nil)
				tv3    = types.Variable("T3", nil)
			)
			Expect(system.AddEquality(tv1, tv2, nil, "T1 = T2")).To(Succeed())
			Expect(system.AddEquality(tv2, tv3, nil, "T2 = T3")).To(Succeed())
			Expect(system.AddEquality(tv3, types.F64(), nil, "T3 = f64")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(tv1)).To(Equal(types.F64()))
			Expect(system.ApplySubstitutions(tv2)).To(Equal(types.F64()))
			Expect(system.ApplySubstitutions(tv3)).To(Equal(types.F64()))
		})
	})

	Describe("Numeric Promotion", func() {
		testPromotion := func(constraint, value, expected types.Type) {
			GinkgoHelper()
			system := constraints.New()
			tv := types.Variable("T", &constraint)
			Expect(system.AddCompatible(tv, value, nil, "promotion test")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.Substitutions["T"]).To(Equal(expected))
		}

		DescribeTable("Rule 1: Float Promotion - when either type is float",
			testPromotion,
			Entry("f32 ~ i32 → f32", types.F32(), types.I32(), types.F32()),
			Entry("i32 ~ f32 → f32", types.I32(), types.F32(), types.F32()),
			Entry("f32 ~ i64 → f64", types.F32(), types.I64(), types.F64()),
			Entry("f64 ~ i32 → f64", types.F64(), types.I32(), types.F64()),
			Entry("f64 ~ i64 → f64", types.F64(), types.I64(), types.F64()),
			Entry("f32 ~ u32 → f32", types.F32(), types.U32(), types.F32()),
		)

		DescribeTable(
			"Rule 2: 64-bit Integer Promotion - when both are integers and either is 64-bit",
			testPromotion,
			Entry("u64 ~ u32 → u64", types.U64(), types.U32(), types.U64()),
			Entry("u64 ~ u64 → u64", types.U64(), types.U64(), types.U64()),
			Entry("i64 ~ u64 → f64", types.I64(), types.U64(), types.F64()),
			Entry("u64 ~ i64 → f64", types.U64(), types.I64(), types.F64()),
			Entry("i64 ~ u32 → f64", types.I64(), types.U32(), types.F64()),
			Entry("u64 ~ i32 → f64", types.U64(), types.I32(), types.F64()),
			Entry("i64 ~ i32 → f64", types.I64(), types.I32(), types.F64()),
			Entry("i32 ~ i64 → f64", types.I32(), types.I64(), types.F64()),
		)

		DescribeTable(
			"Rule 3: 32-bit and Smaller Integer Promotion - when both are integers ≤32-bit",
			testPromotion,
			Entry("i32 ~ u32 → i32", types.I32(), types.U32(), types.I32()),
			Entry("u32 ~ i32 → i32", types.U32(), types.I32(), types.I32()),
			Entry("i32 ~ i16 → i32", types.I32(), types.I16(), types.I32()),
			Entry("u32 ~ u16 → u32", types.U32(), types.U16(), types.U32()),
			Entry("i16 ~ u16 → i32", types.I16(), types.U16(), types.I32()),
			Entry("i16 ~ i8 → i32", types.I16(), types.I8(), types.I32()),
			Entry("u16 ~ u8 → u32", types.U16(), types.U8(), types.U32()),
			Entry("i8 ~ u8 → i32", types.I8(), types.U8(), types.I32()),
			Entry("u32 ~ u32 → u32", types.U32(), types.U32(), types.U32()),
			Entry("i32 ~ i32 → i32", types.I32(), types.I32(), types.I32()),
		)

		It("should handle bidirectional type flow", func() {
			var (
				system         = constraints.New()
				constraint     = types.NumericConstraint()
				constantOutput = types.Variable("T1", &constraint)
				addParamA      = types.Variable("T", &constraint)
				addParamB      = types.Variable("T", &constraint)
			)
			Expect(
				system.AddEquality(constantOutput, addParamA, nil, "constant -> add.a"),
			).To(Succeed())
			Expect(
				system.AddEquality(types.F32(), addParamB, nil, "channel -> add.b"),
			).To(Succeed())
			Expect(
				system.AddEquality(addParamA, addParamB, nil, "add.a = add.b"),
			).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(constantOutput)).To(Equal(types.F32()))
			Expect(system.ApplySubstitutions(addParamA)).To(Equal(types.F32()))
			Expect(system.ApplySubstitutions(addParamB)).To(Equal(types.F32()))
		})

		It("should propagate type from channel through binary operator", func() {
			var (
				system         = constraints.New()
				constraint     = types.NumericConstraint()
				onOutput       = types.Chan(types.F32())
				geLeft         = types.Variable("ge_T", &constraint)
				geRight        = types.Variable("ge_T", &constraint)
				constantOutput = types.Variable("constant_T", &constraint)
			)
			Expect(
				system.AddEquality(onOutput, types.Chan(geLeft), nil, "on -> ge.left"),
			).To(Succeed())
			Expect(
				system.AddEquality(
					constantOutput,
					geRight,
					nil,
					"constant -> ge.right",
				),
			).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(constantOutput)).To(Equal(types.F32()))
		})

		It("should link type variables with same name", func() {
			var (
				system     = constraints.New()
				constraint = types.NumericConstraint()
				tv1        = types.Variable("T", &constraint)
				tv2        = types.Variable("T", &constraint)
			)
			Expect(system.AddEquality(tv1, types.F32(), nil, "tv1 = f32")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(tv2)).To(Equal(types.F32()))
		})

		It("should allow compatible numeric types without type variables", func() {
			system := constraints.New()
			Expect(
				system.AddCompatible(types.I32(), types.F32(), nil, "i32 ~ f32"),
			).To(Succeed())
			Expect(system.Unify()).To(Succeed())
		})
	})

	Describe("Channel Type Unification", func() {
		It("should unify channel types", func() {
			var (
				system  = constraints.New()
				tv      = types.Variable("T", nil)
				chanTV  = types.Chan(tv)
				chanF32 = types.Chan(types.F32())
			)
			Expect(
				system.AddEquality(chanTV, chanF32, nil, "chan T = chan f32"),
			).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.Substitutions["T"]).To(Equal(types.F32()))
		})

		It("should fail on incompatible channel types", func() {
			var (
				system     = constraints.New()
				chanI32    = types.Chan(types.I32())
				chanString = types.Chan(types.String())
			)
			Expect(
				system.AddEquality(chanI32, chanString, nil, "chan i32 = chan string"),
			).To(MatchError(ContainSubstring("is not compatible with")))
		})
	})

	Describe("Error Cases", func() {
		DescribeTable(
			"should detect cyclic type dependencies",
			func(makeCyclic func(types.Type) types.Type) {
				var (
					system     = constraints.New()
					tv         = types.Variable("T", nil)
					cyclicType = makeCyclic(tv)
				)
				Expect(
					system.AddEquality(tv, cyclicType, nil, "T = cyclic T"),
				).To(MatchError(ContainSubstring("is not compatible with")))
			},
			Entry("chan T", types.Chan),
			Entry("series T", types.Series),
		)

		It("should report unresolved type: type variables with no constraints", func() {
			var (
				system = constraints.New()
				tv     = types.Variable("T", nil)
			)
			Expect(system.AddEquality(tv, tv, nil, "T = T")).To(Succeed())
			Expect(
				system.Unify(),
			).To(MatchError(ContainSubstring("unresolved type: type variable")))
		})

		It("should use default for constrained but unresolved variables", func() {
			var (
				system     = constraints.New()
				constraint = types.NumericConstraint()
				tv         = types.Variable("T", &constraint)
			)
			Expect(system.AddCompatible(tv, tv, nil, "T ~ T")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.Substitutions["T"]).To(Equal(types.F64()))
		})

		DescribeTable(
			"should fail when unifying incompatible compound types",
			func(compoundType, otherType types.Type) {
				system := constraints.New()
				Expect(
					system.AddEquality(compoundType, otherType, nil, "incompatible"),
				).To(MatchError(ContainSubstring("is not compatible with")))
			},
			Entry("chan f32 = i32", types.Chan(types.F32()), types.I32()),
			Entry("series f32 = string", types.Series(types.F32()), types.String()),
			Entry(
				"chan f32 = series f32",
				types.Chan(types.F32()),
				types.Series(types.F32()),
			),
		)

		It("should fail when constraint doesn't match and not compatible", func() {
			var (
				system        = constraints.New()
				f32Constraint = types.F32()
				tv            = types.Variable("T", &f32Constraint)
			)
			Expect(
				system.AddEquality(tv, types.I32(), nil, "T = i32"),
			).To(MatchError(ContainSubstring("is not compatible with")))
		})
	})

	Describe("Type Variable Constraint Preferences", func() {
		It("should prefer constrained type variable over unconstrained", func() {
			var (
				system     = constraints.New()
				constraint = types.NumericConstraint()
				tv1        = types.Variable("T1", &constraint)
				tv2        = types.Variable("T2", nil)
			)
			Expect(system.AddEquality(tv1, tv2, nil, "T1 = T2")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			sub2 := system.Substitutions["T2"]
			Expect(sub2.Kind).To(Equal(types.KindVariable))
			Expect(sub2.Name).To(Equal("T1"))
		})

		It("should prefer constrained over unconstrained in reverse order", func() {
			var (
				system     = constraints.New()
				constraint = types.NumericConstraint()
				tv1        = types.Variable("T1", nil)
				tv2        = types.Variable("T2", &constraint)
			)
			Expect(system.AddEquality(tv1, tv2, nil, "T1 = T2")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			sub1 := system.Substitutions["T1"]
			Expect(sub1.Kind).To(Equal(types.KindVariable))
			Expect(sub1.Name).To(Equal("T2"))
		})

		It("should handle two unconstrained variables with different names", func() {
			var (
				system = constraints.New()
				tv1    = types.Variable("A", nil)
				tv2    = types.Variable("B", nil)
			)
			Expect(system.AddEquality(tv1, tv2, nil, "A = B")).To(Succeed())
			Expect(system.AddEquality(tv1, types.F32(), nil, "A = f32")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(tv1)).To(Equal(types.F32()))
			Expect(system.ApplySubstitutions(tv2)).To(Equal(types.F32()))
		})
	})

	Describe("Default Type Selection", func() {
		testDefault := func(constraint, expected types.Type) {
			GinkgoHelper()
			var (
				system = constraints.New()
				tv     = types.Variable("T", &constraint)
			)
			Expect(system.AddEquality(tv, tv, nil, "T = T")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.Substitutions["T"]).To(Equal(expected))
		}

		DescribeTable("should default constraint to expected type",
			testDefault,
			Entry("numeric → f64", types.NumericConstraint(), types.F64()),
			Entry("integer → i64", types.IntegerConstraint(), types.I64()),
			Entry("float → f64", types.FloatConstraint(), types.F64()),
			Entry("f32 → f32", types.F32(), types.F32()),
		)
	})

	Describe("Order Independence (Fixpoint Iteration)", func() {
		It("should produce same result regardless of constraint order", func() {
			addConstraints := func(s *constraints.System, order int) types.Type {
				GinkgoHelper()
				var (
					a = types.Variable("A", nil)
					b = types.Variable("B", nil)
					c = types.Variable("C", nil)
				)
				switch order {
				case 1: // forward
					Expect(s.AddEquality(a, b, nil, "A = B")).To(Succeed())
					Expect(s.AddEquality(b, c, nil, "B = C")).To(Succeed())
					Expect(s.AddEquality(c, types.F32(), nil, "C = f32")).To(Succeed())
				case 2: // reverse
					Expect(s.AddEquality(c, types.F32(), nil, "C = f32")).To(Succeed())
					Expect(s.AddEquality(b, c, nil, "B = C")).To(Succeed())
					Expect(s.AddEquality(a, b, nil, "A = B")).To(Succeed())
				case 3: // middle-out
					Expect(s.AddEquality(b, c, nil, "B = C")).To(Succeed())
					Expect(s.AddEquality(c, types.F32(), nil, "C = f32")).To(Succeed())
					Expect(s.AddEquality(a, b, nil, "A = B")).To(Succeed())
				}
				return a
			}

			for _, order := range []int{1, 2, 3} {
				system := constraints.New()
				a := addConstraints(system, order)
				Expect(system.Unify()).To(Succeed())
				Expect(system.ApplySubstitutions(a)).To(Equal(types.F32()))
			}
		})

		It("should handle circular constraints without concrete type", func() {
			var (
				system     = constraints.New()
				constraint = types.NumericConstraint()
				tv1        = types.Variable("A", &constraint)
				tv2        = types.Variable("B", &constraint)
				tv3        = types.Variable("C", &constraint)
			)
			Expect(system.AddEquality(tv1, tv2, nil, "A = B")).To(Succeed())
			Expect(system.AddEquality(tv2, tv3, nil, "B = C")).To(Succeed())
			Expect(system.AddEquality(tv3, tv1, nil, "C = A")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(tv1)).To(Equal(types.F64()))
		})

		It("should handle complex graph with multiple constraint paths", func() {
			var (
				system = constraints.New()
				tv1    = types.Variable("T1", nil)
				tv2    = types.Variable("T2", nil)
				tv3    = types.Variable("T3", nil)
				tv4    = types.Variable("T4", nil)
			)
			Expect(system.AddEquality(tv1, tv2, nil, "T1 = T2")).To(Succeed())
			Expect(system.AddEquality(tv2, tv3, nil, "T2 = T3")).To(Succeed())
			Expect(system.AddEquality(tv1, types.F32(), nil, "T1 = f32")).To(Succeed())
			Expect(system.AddEquality(tv3, tv4, nil, "T3 = T4")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(tv4)).To(Equal(types.F32()))
		})

		It(
			"should detect constraint ordering bugs with compatible constraints",
			func() {
				constraint := types.NumericConstraint()
				for _, firstType := range []types.Type{types.I32(), types.F32()} {
					var (
						system     = constraints.New()
						tv         = types.Variable("T", &constraint)
						secondType = types.F32()
					)
					if firstType.Kind == types.KindF32 {
						secondType = types.I32()
					}
					Expect(
						system.AddCompatible(tv, firstType, nil, "T ~ first"),
					).To(Succeed())
					Expect(
						system.AddCompatible(tv, secondType, nil, "T ~ second"),
					).To(Succeed())
					Expect(system.Unify()).To(Succeed())
					Expect(system.Substitutions["T"]).To(Equal(types.F32()))
				}
			},
		)
	})

	Describe("Float Literal Constraints", func() {
		DescribeTable("should allow float literal to be assigned to float type",
			func(targetType types.Type) {
				var (
					system          = constraints.New()
					floatConstraint = types.FloatConstraint()
					lit             = types.Variable("lit", &floatConstraint)
				)
				Expect(
					system.AddEquality(targetType, lit, nil, "assignment"),
				).To(Succeed())
				Expect(system.Unify()).To(Succeed())
				Expect(system.ApplySubstitutions(lit)).To(Equal(targetType))
			},
			Entry("f32", types.F32()),
			Entry("f64", types.F64()),
		)

		DescribeTable("should reject float literal assigned to incompatible type",
			func(targetType types.Type) {
				var (
					system          = constraints.New()
					floatConstraint = types.FloatConstraint()
					tv              = types.Variable("T", &floatConstraint)
				)
				Expect(
					system.AddEquality(tv, targetType, nil, "T = target"),
				).To(MatchError(ContainSubstring("is not compatible with")))
			},
			Entry("i32", types.I32()),
			Entry("string", types.String()),
		)

		It(
			"should reject float literal in compatible context with integer type",
			func() {
				var (
					system          = constraints.New()
					floatConstraint = types.FloatConstraint()
					tv              = types.Variable("T", &floatConstraint)
				)
				Expect(
					system.AddCompatible(tv, types.I32(), nil, "T ~ i32"),
				).To(MatchError(ContainSubstring("is not compatible with")))
			},
		)

		It(
			"should reject float literal in compatible context with non-numeric",
			func() {
				var (
					system          = constraints.New()
					floatConstraint = types.FloatConstraint()
					tv              = types.Variable("T", &floatConstraint)
				)
				Expect(
					system.AddCompatible(tv, types.String(), nil, "T ~ string"),
				).To(MatchError(ContainSubstring("is not compatible with")))
			},
		)
	})

	Describe("Integer Literal Constraints", func() {
		It("should reject integer literal assigned to non-numeric type", func() {
			var (
				system        = constraints.New()
				intConstraint = types.IntegerConstraint()
				tv            = types.Variable("T", &intConstraint)
			)
			Expect(
				system.AddEquality(tv, types.String(), nil, "T = string"),
			).To(MatchError(ContainSubstring("is not compatible with")))
		})

		DescribeTable("should allow integer literal to be assigned to integer type",
			func(targetType types.Type) {
				var (
					system        = constraints.New()
					intConstraint = types.IntegerConstraint()
					lit           = types.Variable("lit", &intConstraint)
				)
				Expect(
					system.AddEquality(targetType, lit, nil, "assignment"),
				).To(Succeed())
				Expect(system.Unify()).To(Succeed())
				Expect(system.ApplySubstitutions(lit)).To(Equal(targetType))
			},
			Entry("i8", types.I8()),
			Entry("i16", types.I16()),
			Entry("i32", types.I32()),
			Entry("i64", types.I64()),
			Entry("u8", types.U8()),
			Entry("u16", types.U16()),
			Entry("u32", types.U32()),
			Entry("u64", types.U64()),
		)

		DescribeTable("should allow integer literal to be coerced to float type",
			func(targetType types.Type) {
				var (
					system        = constraints.New()
					intConstraint = types.IntegerConstraint()
					lit           = types.Variable("lit", &intConstraint)
				)
				Expect(
					system.AddEquality(targetType, lit, nil, "assignment"),
				).To(Succeed())
				Expect(system.Unify()).To(Succeed())
				Expect(system.ApplySubstitutions(lit)).To(Equal(targetType))
			},
			Entry("f32", types.F32()),
			Entry("f64", types.F64()),
		)

		It(
			"should not prematurely resolve integer literals in compatible context",
			func() {
				var (
					system        = constraints.New()
					intConstraint = types.IntegerConstraint()
					lit1          = types.Variable("lit_1", &intConstraint)
					lit2          = types.Variable("lit_2", &intConstraint)
				)
				Expect(
					system.AddCompatible(lit1, lit2, nil, "lit1 ~ lit2"),
				).To(Succeed())
				Expect(
					system.AddEquality(types.I64(), lit1, nil, "assignment to i64"),
				).To(Succeed())
				Expect(system.Unify()).To(Succeed())
				Expect(system.ApplySubstitutions(lit1)).To(Equal(types.I64()))
				Expect(system.ApplySubstitutions(lit2)).To(Equal(types.I64()))
			},
		)

		It(
			"should unify integer literal with i64 in nested expression (regression)",
			func() {
				var (
					system        = constraints.New()
					intConstraint = types.IntegerConstraint()
					lit1          = types.Variable("lit_1", &intConstraint)
					lit2          = types.Variable("lit_2", &intConstraint)
					lit3          = types.Variable("lit_3", &intConstraint)
					lit4          = types.Variable("lit_4", &intConstraint)
					lit5          = types.Variable("lit_5", &intConstraint)
					lit6          = types.Variable("lit_6", &intConstraint)
					add           = types.Variable("add_result", &intConstraint)
					mul           = types.Variable("mul_result", &intConstraint)
					sub           = types.Variable("sub_result", &intConstraint)
					div           = types.Variable("div_result", &intConstraint)
					mod           = types.Variable("mod_result", &intConstraint)
				)
				// Binary operations: ((((1 + 2) * 3) - 4) / 5) % 6
				Expect(system.AddCompatible(lit1, lit2, nil, "1 + 2")).To(Succeed())
				Expect(
					system.AddCompatible(lit1, add, nil, "result of 1 + 2"),
				).To(Succeed())
				Expect(system.AddCompatible(add, lit3, nil, "add * 3")).To(Succeed())
				Expect(
					system.AddCompatible(add, mul, nil, "result of add * 3"),
				).To(Succeed())
				Expect(system.AddCompatible(mul, lit4, nil, "mul - 4")).To(Succeed())
				Expect(
					system.AddCompatible(mul, sub, nil, "result of mul - 4"),
				).To(Succeed())
				Expect(system.AddCompatible(sub, lit5, nil, "sub / 5")).To(Succeed())
				Expect(
					system.AddCompatible(sub, div, nil, "result of sub / 5"),
				).To(Succeed())
				Expect(system.AddCompatible(div, lit6, nil, "div % 6")).To(Succeed())
				Expect(
					system.AddCompatible(div, mod, nil, "result of div % 6"),
				).To(Succeed())
				Expect(
					system.AddEquality(types.I64(), mod, nil, "x i64 := expression"),
				).To(Succeed())

				Expect(system.Unify()).To(Succeed())
				for _, lit := range []types.Type{lit1, lit2, lit3, lit4, lit5, lit6, mod} {
					Expect(system.ApplySubstitutions(lit)).To(Equal(types.I64()))
				}
			},
		)
	})

	Describe("UnificationError", func() {
		It("Should return correct error message", func() {
			err := &constraints.UnificationError{
				Message: "type mismatch: i32 is not compatible with f64",
			}
			Expect(
				err,
			).To(MatchError(Equal("type mismatch: i32 is not compatible with f64")))
		})

		It("Should preserve constraint context", func() {
			constraint := constraints.Constraint{
				Left:   types.I32(),
				Right:  types.F64(),
				Reason: "assignment",
			}
			err := &constraints.UnificationError{
				Constraint: &constraint,
				Left:       types.I32(),
				Right:      types.F64(),
				Message:    "type mismatch: i32 is not compatible with f64 in assignment",
			}
			Expect(err.Constraint).ToNot(BeNil())
			Expect(err.Constraint.Reason).To(Equal("assignment"))
			Expect(err.Left).To(Equal(types.I32()))
			Expect(err.Right).To(Equal(types.F64()))
			Expect(err).To(MatchError(Equal(
				"type mismatch: i32 is not compatible with f64 in assignment",
			)))
		})

		It("Should be returned by UnifyConstraint on type mismatch", func() {
			system := constraints.New()
			constraint := constraints.Constraint{
				Left:   types.I32(),
				Right:  types.String(),
				Reason: "test",
			}
			err := system.UnifyConstraint(constraint)
			Expect(
				err,
			).To(MatchError(ContainSubstring("str is not compatible with i32")))

			ue := MustBeOK(errors.AsType[*constraints.UnificationError](err))
			Expect(ue.Message).To(ContainSubstring("is not compatible with"))
		})

		It("Should include conversion hint for numeric type mismatches", func() {
			system := constraints.New()
			constraint := constraints.Constraint{
				Left:   types.I64(),
				Right:  types.F64(),
				Reason: "test",
			}
			err := system.UnifyConstraint(constraint)
			Expect(
				err,
			).To(MatchError(ContainSubstring("f64 is not compatible with i64")))

			ue := MustBeOK(errors.AsType[*constraints.UnificationError](err))
			Expect(ue.Hint).To(ContainSubstring("use"))
			Expect(ue.Hint).To(ContainSubstring("to convert"))
		})

		It("Should hint a comparison for a numeric value into a bool", func() {
			err := constraints.New().UnifyConstraint(constraints.Constraint{
				Left:   types.Bool(),
				Right:  types.U8(),
				Reason: "edge",
			})
			Expect(err).To(
				MatchError(ContainSubstring("u8 is not compatible with bool")),
			)
			ue := MustBeOK(errors.AsType[*constraints.UnificationError](err))
			Expect(ue.Hint).To(Equal(constraints.BoolHint))
		})

		It("Should not hint a comparison for comparison operands", func() {
			err := constraints.New().AddCompatible(
				types.Bool(),
				types.U8(),
				nil,
				"== operands must be compatible",
			)
			Expect(err).To(
				MatchError(ContainSubstring("u8 is not compatible with bool")),
			)
			ue := MustBeOK(errors.AsType[*constraints.UnificationError](err))
			Expect(ue.Hint).To(BeEmpty())
		})
	})

	Describe("Complex Scenarios", func() {
		It("should handle multiple interconnected type variables", func() {
			var (
				system         = constraints.New()
				constraint     = types.NumericConstraint()
				multiplyInput  = types.Variable("T1", &constraint)
				multiplyOutput = types.Variable("T1", &constraint)
				addParamA      = types.Variable("T2", &constraint)
				addParamB      = types.Variable("T2", &constraint)
				addOutput      = types.Variable("T2", &constraint)
				constantOutput = types.Variable("T3", &constraint)
			)
			Expect(
				system.AddEquality(
					types.F32(),
					multiplyInput,
					nil,
					"sensor(f32) -> multiply",
				),
			).To(Succeed())
			Expect(
				system.AddEquality(multiplyOutput, addParamA, nil, "multiply -> add.a"),
			).To(Succeed())
			Expect(
				system.AddEquality(constantOutput, addParamB, nil, "constant -> add.b"),
			).To(Succeed())
			Expect(
				system.AddEquality(
					multiplyInput,
					multiplyOutput,
					nil,
					"multiply preserves type",
				),
			).To(Succeed())
			Expect(
				system.AddEquality(addParamA, addParamB, nil, "add params must match"),
			).To(Succeed())
			Expect(
				system.AddEquality(
					addParamA,
					addOutput,
					nil,
					"add output matches params",
				),
			).To(Succeed())

			Expect(system.Unify()).To(Succeed())
			for _, tv := range []types.Type{multiplyInput, multiplyOutput, addParamA, addParamB, addOutput, constantOutput} {
				Expect(system.ApplySubstitutions(tv)).To(Equal(types.F32()))
			}
		})

		It("should handle series types with type variables", func() {
			var (
				system     = constraints.New()
				constraint = types.NumericConstraint()
				tv         = types.Variable("T", &constraint)
				seriesTV   = types.Series(tv)
				seriesI32  = types.Series(types.I32())
			)
			Expect(
				system.AddEquality(seriesTV, seriesI32, nil, "series T = series i32"),
			).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.Substitutions["T"]).To(Equal(types.I32()))
			Expect(system.ApplySubstitutions(seriesTV)).To(Equal(seriesI32))
		})

		It("should handle type variable unification with self through chain", func() {
			var (
				system = constraints.New()
				tv1    = types.Variable("T1", nil)
				tv2    = types.Variable("T2", nil)
			)
			Expect(system.AddEquality(tv1, tv2, nil, "T1 = T2")).To(Succeed())
			Expect(system.AddEquality(tv2, tv1, nil, "T2 = T1")).To(Succeed())
			Expect(system.AddEquality(tv1, types.F32(), nil, "T1 = f32")).To(Succeed())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(tv1)).To(Equal(types.F32()))
			Expect(system.ApplySubstitutions(tv2)).To(Equal(types.F32()))
		})

		It("should handle complex promotion chain requiring iteration", func() {
			var (
				system     = constraints.New()
				constraint = types.NumericConstraint()
				t1         = types.Variable("T1", &constraint)
				t2         = types.Variable("T2", &constraint)
				t3         = types.Variable("T3", &constraint)
			)
			Expect(system.AddCompatible(t1, types.I32(), nil, "T1 ~ i32")).To(Succeed())
			Expect(system.AddCompatible(t2, types.I64(), nil, "T2 ~ i64")).To(Succeed())
			Expect(system.AddCompatible(t3, types.F32(), nil, "T3 ~ f32")).To(Succeed())
			Expect(system.AddCompatible(t1, t2, nil, "T1 ~ T2")).To(Succeed())
			Expect(system.AddCompatible(t2, t3, nil, "T2 ~ T3")).To(Succeed())
			Expect(system.AddCompatible(t3, t1, nil, "T3 ~ T1")).To(Succeed())

			Expect(system.Unify()).To(Succeed())
			for _, tv := range []types.Type{t1, t2, t3} {
				Expect(system.ApplySubstitutions(tv).IsNumeric()).To(BeTrue())
			}
		})

		It("should iterate when constraint order causes cascading updates", func() {
			var (
				system     = constraints.New()
				constraint = types.NumericConstraint()
				a          = types.Variable("A", &constraint)
				b          = types.Variable("B", &constraint)
				c          = types.Variable("C", &constraint)
				d          = types.Variable("D", &constraint)
			)
			Expect(system.AddCompatible(a, types.I32(), nil, "A ~ i32")).To(Succeed())
			Expect(system.AddCompatible(b, types.I64(), nil, "B ~ i64")).To(Succeed())
			Expect(system.AddCompatible(c, a, nil, "C ~ A")).To(Succeed())
			Expect(system.AddCompatible(d, b, nil, "D ~ B")).To(Succeed())
			Expect(system.AddCompatible(c, d, nil, "C ~ D")).To(Succeed())
			Expect(system.AddCompatible(a, b, nil, "A ~ B")).To(Succeed())

			Expect(system.Unify()).To(Succeed())
			for _, tv := range []types.Type{a, b, c, d} {
				Expect(system.ApplySubstitutions(tv).IsNumeric()).To(BeTrue())
			}
		})
	})

	DescribeTable(
		"ConcreteTypeForHint",
		func(t types.Type, expected string) {
			Expect(constraints.ConcreteTypeForHint(t)).To(Equal(expected))
		},
		Entry("integer constant variable",
			types.Variable("T", new(types.IntegerConstraint())), "i64"),
		Entry("float constant variable",
			types.Variable("T", new(types.FloatConstraint())), "f64"),
		Entry("numeric constant variable",
			types.Variable("T", new(types.NumericConstraint())), "f64"),
		Entry("exact integer float constant variable",
			types.Variable("T", new(types.ExactIntegerFloatConstraint())), "f64"),
		Entry("integer constant", types.IntegerConstraint(), "i64"),
		Entry("float constant", types.FloatConstraint(), "f64"),
		Entry(
			"exact integer float constant",
			types.ExactIntegerFloatConstraint(),
			"f64",
		),
		Entry("concrete type", types.F32(), "f32"),
	)
})
