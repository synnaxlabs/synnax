// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	"context"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/constraints"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

// floatLiteral returns the type of an untyped float literal or constant.
func floatLiteral() types.Type {
	c := types.FloatConstraint()
	return types.Variable("float", &c)
}

// integerLiteral returns the type of an untyped integer literal.
func integerLiteral() types.Type {
	c := types.IntegerConstraint()
	return types.Variable("integer", &c)
}

// inferExprType is a helper that parses an expression and infers its type.
func inferExprType(
	bCtx context.Context,
	resolver []symbol.Symbol,
	expr string,
) types.Type {
	GinkgoHelper()
	parsed := MustSucceed(parser.ParseExpression(expr))
	ctx := acontext.NewRoot(bCtx, parsed, NewRoot(nil, resolver...))
	return atypes.InferFromExpression(ctx)
}

// parseTypeFromDecl is a helper that parses a type from a variable declaration.
func parseTypeFromDecl(decl string) parser.ITypeContext {
	GinkgoHelper()
	stmt := MustSucceed(parser.ParseStatement(decl))
	return stmt.VariableDeclaration().LocalVariable().Type_()
}

var _ = Describe("Module constants", func() {
	infer := func(bCtx context.Context, expr string) acontext.Context[parser.IExpressionContext] {
		GinkgoHelper()
		root := symbol.NewRoot(nil, stl.NewSymbols())
		symbol.AutoImportModules(root)
		ctx := acontext.NewRoot(bCtx, MustSucceed(parser.ParseExpression(expr)), root)
		atypes.InferFromExpression(ctx)
		return ctx
	}

	DescribeTable("Should give a read of an untyped variable one type",
		func(bCtx SpecContext, constraint *types.Type, expected types.Kind) {
			parsed := MustSucceed(parser.ParseExpression("x + x"))
			ctx := acontext.NewRoot(bCtx, parsed, NewRoot(nil, symbol.Symbol{
				Name: "x",
				Kind: symbol.KindVariable,
				Type: types.Variable("x", constraint),
			}))
			Expect(atypes.InferFromExpression(ctx).Kind).To(Equal(expected))
		},
		Entry("an integer", new(types.IntegerConstraint()), types.KindI64),
		Entry("a float", new(types.FloatConstraint()), types.KindF64),
		Entry("a numeric value", new(types.NumericConstraint()), types.KindVariable),
		Entry("an unconstrained value", nil, types.KindVariable),
	)

	DescribeTable("Should reject a series element of another type",
		func(bCtx SpecContext, expr, message string) {
			parsed := MustSucceed(parser.ParseExpression(expr))
			ctx := acontext.NewRoot(bCtx, parsed, NewRoot(nil, symbol.Symbol{
				Name: "n", Kind: symbol.KindVariable, Type: types.I32(),
			}, symbol.Symbol{
				Name: "e",
				Kind: symbol.KindVariable,
				Type: types.Series(types.Variable("e", nil)),
			}))
			atypes.InferFromExpression(ctx)
			Expect(ctx.Diagnostics.String()).To(ContainSubstring(message))
		},
		Entry("after a float", "[1.5, n]", "has incompatible type i32"),
		Entry(
			"after a float bound an open element",
			"[e[0], 1.5, n]",
			"float is not compatible with i32",
		),
	)

	It(
		"Should add no constraint for a read of a typed variable",
		func(bCtx SpecContext) {
			parsed := MustSucceed(parser.ParseExpression("x + x"))
			ctx := acontext.NewRoot(bCtx, parsed, NewRoot(nil, symbol.Symbol{
				Name: "x", Kind: symbol.KindVariable, Type: types.F32(),
			}))
			Expect(atypes.InferFromExpression(ctx)).To(Equal(types.F32()))
			Expect(ctx.Constraints.Constraints).To(BeEmpty())
		},
	)

	It("Should infer a float type variable", func(bCtx SpecContext) {
		ctx := infer(bCtx, "math.inf")
		t := atypes.InferFromExpression(ctx)
		Expect(t.Kind).To(Equal(types.KindVariable))
		Expect(t.Constraint.Kind).To(Equal(types.KindFloatConstant))
	})

	It("Should give each reference its own type variable", func(bCtx SpecContext) {
		ctx := infer(bCtx, "math.inf + math.nan")
		names := make(set.Set[string])
		for _, t := range ctx.TypeMap {
			if strings.HasPrefix(t.Name, "const_") {
				names.Add(t.Name)
			}
		}
		Expect(names).To(HaveLen(2))
	})

	It("Should default to f64", func(bCtx SpecContext) {
		ctx := infer(bCtx, "math.nan")
		t := atypes.InferFromExpression(ctx)
		Expect(ctx.Constraints.Unify()).To(Succeed())
		Expect(ctx.Constraints.ApplySubstitutions(t)).To(Equal(types.F64()))
	})
})

var _ = Describe("Type Inference", func() {
	var testResolver []symbol.Symbol

	BeforeEach(func() {
		testResolver = []symbol.Symbol{
			{
				Name: "temp_sensor",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   1,
			},
			{
				Name: "pressure",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   2,
			},
			{
				Name: "i32_ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I32()),
				ID:   3,
			},
			{
				Name: "i64_ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
				ID:   4,
			},
			{
				Name: "float_var",
				Kind: symbol.KindVariable,
				Type: types.F32(),
			},
			{
				Name: "data_series",
				Kind: symbol.KindVariable,
				Type: types.Series(types.I64()),
			},
			{
				Name: "my_func",
				Kind: symbol.KindVariable,
				Type: types.Function(types.FunctionProperties{
					Inputs:  types.Params{{Name: "x", Type: types.F32()}},
					Outputs: types.Params{{Name: "", Type: types.F64()}},
				}),
			},
		}
	})

	Describe("InferFromExpression", func() {
		DescribeTable("channel unwrapping",
			func(bCtx SpecContext, expr string, expectedKind types.Kind) {
				t := inferExprType(bCtx, testResolver, expr)
				Expect(t.Kind).To(Equal(expectedKind))
			},
			Entry("additive with literal", "temp_sensor + 10", types.KindF32),
			Entry("multiplicative with literal", "temp_sensor * 2", types.KindF32),
			Entry("channel with channel", "temp_sensor + temp_sensor", types.KindF32),
			Entry("f64 channel division", "pressure / 2", types.KindF64),
		)

		DescribeTable(
			"literal type inference",
			func(bCtx SpecContext, expr string, expectedKind, constraintKind types.Kind) {
				t := inferExprType(bCtx, testResolver, expr)
				Expect(t.Kind).To(Equal(expectedKind))
				if constraintKind != types.KindInvalid {
					Expect(t.Constraint).ToNot(BeNil())
					Expect(t.Constraint.Kind).To(Equal(constraintKind))
				}
			},
			Entry(
				"integer literal",
				"42",
				types.KindVariable,
				types.KindIntegerConstant,
			),
			Entry("float literal", "3.14", types.KindVariable, types.KindFloatConstant),
			Entry("string literal", `"hello"`, types.KindString, types.KindInvalid),
			Entry(
				"raw string literal",
				`f"hello"`,
				types.KindString,
				types.KindInvalid,
			),
			Entry(
				"empty raw string literal",
				`f""`,
				types.KindString,
				types.KindInvalid,
			),
			Entry(
				"multi-line raw string literal",
				`f"a\nb"`,
				types.KindString,
				types.KindInvalid,
			),
			Entry(
				"raw string literal",
				`r"say \"hi\""`,
				types.KindString,
				types.KindInvalid,
			),
			Entry("boolean true", "true", types.KindBool, types.KindInvalid),
			Entry("boolean false", "false", types.KindBool, types.KindInvalid),
		)

		DescribeTable(
			"literal inference from context",
			func(bCtx SpecContext, expr string, expectedKind types.Kind) {
				t := inferExprType(bCtx, testResolver, expr)
				Expect(t.Kind).To(Equal(expectedKind))
			},
			Entry("float literal with f32 channel", "temp_sensor * 1.8", types.KindF32),
			Entry("integer literal with f64 channel", "pressure / 2", types.KindF64),
			Entry(
				"integer literal with f32 channel",
				"temp_sensor + 32",
				types.KindF32,
			),
		)

		DescribeTable("comparison and logical expressions",
			func(bCtx SpecContext, expr string, expectedKind types.Kind) {
				t := inferExprType(bCtx, testResolver, expr)
				Expect(t.Kind).To(Equal(expectedKind))
			},
			Entry("greater than", "temp_sensor > 100", types.KindBool),
			Entry("less than", "pressure < 50", types.KindBool),
			Entry("equality", "temp_sensor == 0", types.KindBool),
			Entry("inequality", "pressure != 0", types.KindBool),
			Entry("logical and", "temp_sensor > 100 and pressure < 50", types.KindBool),
			Entry("logical or", "temp_sensor > 100 or pressure < 50", types.KindBool),
			Entry("logical not", "not (temp_sensor > 100)", types.KindBool),
		)

		DescribeTable("series-producing logical and unary expressions",
			func(bCtx SpecContext, expr string, expectedElem types.Kind) {
				t := inferExprType(bCtx, testResolver, expr)
				Expect(t.Kind).To(Equal(types.KindSeries))
				Expect(t.Elem).ToNot(BeNil())
				Expect(t.Elem.Kind).To(Equal(expectedElem))
			},
			Entry("series and series",
				"data_series > 100 and data_series < 200", types.KindBool),
			Entry("series or series",
				"data_series > 100 or data_series < 200", types.KindBool),
			Entry("series and scalar", "(data_series > 100) and true", types.KindBool),
			Entry("not series", "not (data_series > 100)", types.KindBool),
			Entry("negate series", "-data_series", types.KindI64),
		)

		DescribeTable(
			"complex expressions",
			func(bCtx SpecContext, expr string, expectedKind types.Kind) {
				t := inferExprType(bCtx, testResolver, expr)
				Expect(t.Kind).To(Equal(expectedKind))
			},
			Entry("parenthesized", "(temp_sensor * 2) + 1", types.KindF32),
			Entry("temperature conversion", "temp_sensor * 1.8 + 32", types.KindF32),
			Entry(
				"temperature conversion with parens",
				"(temp_sensor * 1.8) + 32",
				types.KindF32,
			),
			Entry("power with channel", "temp_sensor ^ 2", types.KindF32),
			Entry("chained power operations", "2 ^ 3 ^ 2", types.KindVariable),
			Entry("unary negation with channel", "-temp_sensor", types.KindF32),
			Entry("double unary negation", "--temp_sensor", types.KindF32),
			Entry("type cast", "f32(42)", types.KindF32),
		)

		Context("postfix expressions", func() {
			It("should handle function call return type", func(bCtx SpecContext) {
				t := inferExprType(bCtx, testResolver, "my_func(1.0)")
				Expect(t.Kind).To(Equal(types.KindF64))
			})

			DescribeTable(
				"should apply each operation after the primary in order",
				func(bCtx SpecContext, expr string, expected types.Type) {
					testResolver = append(testResolver, symbol.Symbol{
						Name: "series_func",
						Kind: symbol.KindVariable,
						Type: types.Function(types.FunctionProperties{
							Outputs: types.Params{{Type: types.Series(types.I32())}},
						}),
					})
					Expect(inferExprType(bCtx, testResolver, expr)).To(Equal(expected))
				},
				Entry("an index", "data_series[0]", types.I64()),
				Entry("a slice", "data_series[1:]", types.Series(types.I64())),
				Entry("an index after a call", "series_func()[0]", types.I32()),
				Entry(
					"a slice after a call",
					"series_func()[1:]",
					types.Series(types.I32()),
				),
				Entry("an index after a slice", "series_func()[1:][0]", types.I32()),
			)

			DescribeTable("should give a slice the series type",
				func(bCtx SpecContext, expr string) {
					Expect(inferExprType(bCtx, testResolver, expr)).
						To(Equal(types.Series(types.I64())))
				},
				Entry("both bounds", "data_series[1:3]"),
				Entry("an open start", "data_series[:2]"),
				Entry("an open end", "data_series[1:]"),
				Entry("a slice of a slice", "data_series[1:3][0:1]"),
			)

			It(
				"should give an index of a slice the element type",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "data_series[1:3][0]")
					Expect(t).To(Equal(types.I64()))
				},
			)

			It("should handle function with no return type", func(bCtx SpecContext) {
				testResolver = append(testResolver, symbol.Symbol{
					Name: "void_func",
					Kind: symbol.KindVariable,
					Type: types.Function(types.FunctionProperties{
						Inputs: types.Params{{Name: "x", Type: types.I32()}},
					}),
				})
				t := inferExprType(bCtx, testResolver, "void_func(5)")
				Expect(t.Kind).To(Equal(types.KindInvalid))
			})
		})

		Context("literal-left type adoption in additive expressions", func() {
			DescribeTable(
				"should adopt concrete channel type over literal type variable",
				func(bCtx SpecContext, expr string, expectedKind types.Kind) {
					t := inferExprType(bCtx, testResolver, expr)
					Expect(t.Kind).To(Equal(expectedKind))
				},
				Entry("int literal + f32 channel", "10 + temp_sensor", types.KindF32),
				Entry("int literal - f32 channel", "1000 - temp_sensor", types.KindF32),
				Entry(
					"float literal + f32 channel",
					"1.5 + temp_sensor",
					types.KindF32,
				),
				Entry(
					"float literal - f32 channel",
					"99.9 - temp_sensor",
					types.KindF32,
				),
				Entry("int literal + f64 channel", "10 + pressure", types.KindF64),
				Entry("int literal - f64 channel", "1000 - pressure", types.KindF64),
				Entry("float literal + f64 channel", "2.5 + pressure", types.KindF64),
				Entry("int literal + i32 channel", "10 + i32_ch", types.KindI32),
				Entry("int literal - i32 channel", "50 - i32_ch", types.KindI32),
				Entry("int literal + i64 channel", "10 + i64_ch", types.KindI64),
			)

			It(
				"should reject mixed f32 and f64 when literal is first operand",
				func(bCtx SpecContext) {
					t := inferExprType(
						bCtx,
						testResolver,
						"1000 - temp_sensor + pressure",
					)
					// After adopting f32 from temp_sensor, pressure (f64) is
					// incompatible, so inference returns early with f32
					Expect(t.Kind).To(Equal(types.KindF32))
				},
			)

			It(
				"should adopt concrete type from second operand and use it for third",
				func(bCtx SpecContext) {
					t := inferExprType(
						bCtx,
						testResolver,
						"5 + temp_sensor + temp_sensor",
					)
					Expect(t.Kind).To(Equal(types.KindF32))
				},
			)

			It(
				"should infer correctly with literal between two same-type channels",
				func(bCtx SpecContext) {
					t := inferExprType(
						bCtx,
						testResolver,
						"temp_sensor + 10 + temp_sensor",
					)
					Expect(t.Kind).To(Equal(types.KindF32))
				},
			)
		})

		Context("literal-left type adoption in multiplicative expressions", func() {
			DescribeTable(
				"should adopt concrete channel type over literal type variable",
				func(bCtx SpecContext, expr string, expectedKind types.Kind) {
					t := inferExprType(bCtx, testResolver, expr)
					Expect(t.Kind).To(Equal(expectedKind))
				},
				Entry("int literal * f32 channel", "3 * temp_sensor", types.KindF32),
				Entry(
					"float literal * f32 channel",
					"2.5 * temp_sensor",
					types.KindF32,
				),
				Entry("int literal / f32 channel", "1000 / temp_sensor", types.KindF32),
				Entry(
					"float literal / f32 channel",
					"1000.0 / temp_sensor",
					types.KindF32,
				),
				Entry("int literal * f64 channel", "3 * pressure", types.KindF64),
				Entry("float literal / f64 channel", "1.0 / pressure", types.KindF64),
				Entry("int literal * i32 channel", "3 * i32_ch", types.KindI32),
				Entry("int literal * i64 channel", "3 * i64_ch", types.KindI64),
			)

			It(
				"should reject mixed f32 and f64 when literal is first operand",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "2 * temp_sensor * pressure")
					// After adopting f32 from temp_sensor, pressure (f64) is
					// incompatible, so inference returns early with f32
					Expect(t.Kind).To(Equal(types.KindF32))
				},
			)

			It(
				"should adopt concrete type from second operand and use it for third",
				func(bCtx SpecContext) {
					t := inferExprType(
						bCtx,
						testResolver,
						"5 * temp_sensor * temp_sensor",
					)
					Expect(t.Kind).To(Equal(types.KindF32))
				},
			)
		})

		Context("literals between concrete channel types", func() {
			It(
				"should infer f64 when concrete f64 channel follows two literals",
				func(bCtx SpecContext) {
					// 2 * 3.14159 * pressure where pressure is f64
					// InferMultiplicative should NOT early-return on the two literals
					// and should discover the f64 from pressure
					t := inferExprType(bCtx, testResolver, "2*(3.14159)*(pressure)")
					Expect(t.Kind).To(Equal(types.KindF64))
				},
			)

			It(
				"should infer f32 when concrete f32 channel follows two literals",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "2*(3.14159)*(temp_sensor)")
					Expect(t.Kind).To(Equal(types.KindF32))
				},
			)

			It(
				"should infer i64 when concrete i64 channel follows two literals",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "2*3*(i64_ch)")
					Expect(t.Kind).To(Equal(types.KindI64))
				},
			)
		})

		Context("literal-left across mixed additive and multiplicative", func() {
			It(
				"should infer f32 for literal / f32 channel (multiplicative within additive)",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "1000.0 / temp_sensor + 1")
					Expect(t.Kind).To(Equal(types.KindF32))
				},
			)

			It(
				"should infer f32 for literal * f32 channel - literal",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "2.5 * temp_sensor - 100")
					Expect(t.Kind).To(Equal(types.KindF32))
				},
			)

			It(
				"should infer f64 for literal / (f64 channel + literal)",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "1000 / (pressure + 1)")
					Expect(t.Kind).To(Equal(types.KindF64))
				},
			)
		})

		Context("series in additive expressions", func() {
			It("should infer series type for series + scalar", func(bCtx SpecContext) {
				t := inferExprType(bCtx, testResolver, "data_series + 10")
				Expect(t.Kind).To(Equal(types.KindSeries))
				Expect(t.Unwrap().Kind).To(Equal(types.KindI64))
			})

			It("should infer series type for scalar + series", func(bCtx SpecContext) {
				t := inferExprType(bCtx, testResolver, "10 + data_series")
				Expect(t.Kind).To(Equal(types.KindSeries))
				Expect(t.Unwrap().Kind).To(Equal(types.KindI64))
			})

			It("should infer series type for series - scalar", func(bCtx SpecContext) {
				t := inferExprType(bCtx, testResolver, "data_series - 5")
				Expect(t.Kind).To(Equal(types.KindSeries))
				Expect(t.Unwrap().Kind).To(Equal(types.KindI64))
			})

			It(
				"should handle incompatible series element types",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "data_series + float_var")
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Unwrap().Kind).To(Equal(types.KindI64))
				},
			)

			It(
				"should stop at a series operand with an invalid element type",
				func(bCtx SpecContext) {
					t := inferExprType(
						bCtx,
						testResolver,
						"data_series + [undefined_var]",
					)
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Unwrap().Kind).To(Equal(types.KindInvalid))
				},
			)
		})

		Context("series in multiplicative expressions", func() {
			It("should infer series type for series * scalar", func(bCtx SpecContext) {
				t := inferExprType(bCtx, testResolver, "data_series * 2")
				Expect(t.Kind).To(Equal(types.KindSeries))
				Expect(t.Unwrap().Kind).To(Equal(types.KindI64))
			})

			It(
				"should handle incompatible series element types",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "data_series * float_var")
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Unwrap().Kind).To(Equal(types.KindI64))
				},
			)

			It("should handle incompatible scalar types", func(bCtx SpecContext) {
				testResolver = append(testResolver, symbol.Symbol{
					Name: "int_var",
					Kind: symbol.KindVariable,
					Type: types.I32(),
				})
				t := inferExprType(bCtx, testResolver, "float_var * int_var")
				Expect(t.Kind).To(Equal(types.KindF32))
			})
		})

		Context("numeric literals with units", func() {
			It(
				"should infer type variable with unit for integer literal",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "5psi")
					Expect(t.Kind).To(Equal(types.KindVariable))
					Expect(t.Unit.Name).To(Equal("psi"))
				},
			)

			It(
				"should infer type variable with unit for float literal",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "3.5s")
					Expect(t.Kind).To(Equal(types.KindVariable))
					Expect(t.Unit.Name).To(Equal("s"))
				},
			)
		})

		Context("edge cases", func() {
			It("should handle division of incompatible types", func(bCtx SpecContext) {
				testResolver = append(testResolver, symbol.Symbol{
					Name: "f32_series",
					Kind: symbol.KindVariable,
					Type: types.Series(types.F32()),
				})
				t := inferExprType(bCtx, testResolver, "f32_series / data_series")
				Expect(t.Kind).To(Equal(types.KindSeries))
			})

			It("should handle modulo with incompatible series", func(bCtx SpecContext) {
				testResolver = append(testResolver, symbol.Symbol{
					Name: "f64_series",
					Kind: symbol.KindVariable,
					Type: types.Series(types.F64()),
				})
				t := inferExprType(bCtx, testResolver, "data_series % f64_series")
				Expect(t.Kind).To(Equal(types.KindSeries))
			})

			It(
				"should return invalid type for unresolved identifier",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "undefined_var")
					Expect(t.Kind).To(Equal(types.KindInvalid))
				},
			)

			It(
				"should return invalid type for identifier with invalid type",
				func(bCtx SpecContext) {
					testResolver = append(testResolver, symbol.Symbol{
						Name: "invalid_var",
						Kind: symbol.KindVariable,
						Type: types.Type{},
					})
					t := inferExprType(bCtx, testResolver, "invalid_var")
					Expect(t.Kind).To(Equal(types.KindInvalid))
				},
			)
		})

		Context("series literal type inference", func() {
			It(
				"should infer empty series as series with type variable element",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "[]")
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Elem).ToNot(BeNil())
					Expect(t.Elem.Kind).To(Equal(types.KindVariable))
				},
			)

			It(
				"should infer single integer literal as series with integer constraint",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "[42]")
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Elem).ToNot(BeNil())
					Expect(t.Elem.Kind).To(Equal(types.KindVariable))
					Expect(t.Elem.Constraint).ToNot(BeNil())
					Expect(t.Elem.Constraint.Kind).To(Equal(types.KindIntegerConstant))
				},
			)

			It(
				"should infer single float literal as series with float constraint",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "[3.14]")
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Elem).ToNot(BeNil())
					Expect(t.Elem.Kind).To(Equal(types.KindVariable))
					Expect(t.Elem.Constraint).ToNot(BeNil())
					Expect(t.Elem.Constraint.Kind).To(Equal(types.KindFloatConstant))
				},
			)

			It(
				"should infer multiple integer literals as series with integer constraint",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "[1, 2, 3]")
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Elem).ToNot(BeNil())
					Expect(t.Elem.Kind).To(Equal(types.KindVariable))
					Expect(t.Elem.Constraint).ToNot(BeNil())
					Expect(t.Elem.Constraint.Kind).To(Equal(types.KindIntegerConstant))
				},
			)

			It(
				"should infer series with typed variable as series of that type",
				func(bCtx SpecContext) {
					testResolver = append(testResolver, symbol.Symbol{
						Name: "int_var",
						Kind: symbol.KindVariable,
						Type: types.I32(),
					})
					t := inferExprType(bCtx, testResolver, "[int_var, 1, 2]")
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Elem).ToNot(BeNil())
					Expect(t.Elem.Kind).To(Equal(types.KindI32))
				},
			)

			It(
				"should prefer concrete type over type variable in series",
				func(bCtx SpecContext) {
					testResolver = append(testResolver, symbol.Symbol{
						Name: "i64_var",
						Kind: symbol.KindVariable,
						Type: types.I64(),
					})
					t := inferExprType(bCtx, testResolver, "[1, i64_var]")
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Elem).ToNot(BeNil())
					Expect(t.Elem.Kind).To(Equal(types.KindI64))
				},
			)

			It("should infer series with expression as series", func(bCtx SpecContext) {
				t := inferExprType(bCtx, testResolver, "[1 + 2, 3 * 4]")
				Expect(t.Kind).To(Equal(types.KindSeries))
				Expect(t.Elem.Kind).To(Equal(types.KindVariable))
			})

			It("should infer series with variable expression", func(bCtx SpecContext) {
				testResolver = append(testResolver, symbol.Symbol{
					Name: "i32_var",
					Kind: symbol.KindVariable,
					Type: types.I32(),
				})
				t := inferExprType(bCtx, testResolver, "[i32_var + 1, i32_var * 2]")
				Expect(t.Kind).To(Equal(types.KindSeries))
				Expect(t.Elem).ToNot(BeNil())
				Expect(t.Elem.Kind).To(Equal(types.KindI32))
			})

			It(
				"should infer series with channel references as series of unwrapped value type",
				func(bCtx SpecContext) {
					t := inferExprType(bCtx, testResolver, "[temp_sensor, temp_sensor]")
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Elem).ToNot(BeNil())
					Expect(t.Elem.Kind).To(Equal(types.KindF32))
				},
			)

			It(
				"should infer series with channel expression as series of unwrapped type",
				func(bCtx SpecContext) {
					t := inferExprType(
						bCtx,
						testResolver,
						"[temp_sensor + 0, temp_sensor * 1]",
					)
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Elem).ToNot(BeNil())
					Expect(t.Elem.Kind).To(Equal(types.KindF32))
				},
			)

			It("should infer series with function call", func(bCtx SpecContext) {
				testResolver = append(testResolver, symbol.Symbol{
					Name: "get_value",
					Kind: symbol.KindVariable,
					Type: types.Function(types.FunctionProperties{
						Outputs: types.Params{{Type: types.I64()}},
					}),
				})
				t := inferExprType(bCtx, testResolver, "[get_value(), 42]")
				Expect(t.Kind).To(Equal(types.KindSeries))
				Expect(t.Elem).ToNot(BeNil())
				Expect(t.Elem.Kind).To(Equal(types.KindI64))
			})

			It(
				"should infer series with multiple typed variables",
				func(bCtx SpecContext) {
					testResolver = append(testResolver, symbol.Symbol{
						Name: "a",
						Kind: symbol.KindVariable,
						Type: types.F64(),
					})
					testResolver = append(testResolver, symbol.Symbol{
						Name: "b",
						Kind: symbol.KindVariable,
						Type: types.F64(),
					})
					t := inferExprType(bCtx, testResolver, "[a, b, a + b]")
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Elem).ToNot(BeNil())
					Expect(t.Elem.Kind).To(Equal(types.KindF64))
				},
			)

			It("should infer series with negated literals", func(bCtx SpecContext) {
				t := inferExprType(bCtx, testResolver, "[-1, -2, -3]")
				Expect(t.Kind).To(Equal(types.KindSeries))
				Expect(t.Elem.Kind).To(Equal(types.KindVariable))
			})

			It(
				"should infer nested series expression correctly",
				func(bCtx SpecContext) {
					t := inferExprType(
						bCtx,
						testResolver,
						"[data_series[0], data_series[1]]",
					)
					Expect(t.Kind).To(Equal(types.KindSeries))
					Expect(t.Elem).ToNot(BeNil())
					Expect(t.Elem.Kind).To(Equal(types.KindI64))
				},
			)
		})
	})

	Describe("Compatible", func() {
		DescribeTable(
			"type compatibility",
			func(t1, t2 types.Type, expected bool) {
				Expect(atypes.Compatible(t1, t2)).To(Equal(expected))
			},
			// Same types
			Entry("f32 with f32", types.F32(), types.F32(), true),
			Entry("i64 with i64", types.I64(), types.I64(), true),
			// Channel unwrapping
			Entry("chan f32 with f32", types.Chan(types.F32()), types.F32(), true),
			Entry("f32 with chan f32", types.F32(), types.Chan(types.F32()), true),
			Entry(
				"chan f32 with chan f32",
				types.Chan(types.F32()),
				types.Chan(types.F32()),
				true,
			),
			// Series handling
			Entry(
				"series f32 with series f32",
				types.Series(types.F32()),
				types.Series(types.F32()),
				true,
			),
			Entry("series i64 with i64", types.Series(types.I64()), types.I64(), true),
			Entry("i64 with series i64", types.I64(), types.Series(types.I64()), true),
			// Incompatible types
			Entry("f32 with f64", types.F32(), types.F64(), false),
			Entry("i32 with f32", types.I32(), types.F32(), false),
			// Channel vs series mismatch
			Entry(
				"chan f32 with series f32",
				types.Chan(types.F32()),
				types.Series(types.F32()),
				false,
			),
			Entry(
				"series i32 with chan i32",
				types.Series(types.I32()),
				types.Chan(types.I32()),
				false,
			),
			// Nested channels
			Entry(
				"nested chan same depth",
				types.Chan(types.Chan(types.I32())),
				types.Chan(types.Chan(types.I32())),
				true,
			),
			Entry(
				"nested chan different depth 1",
				types.Chan(types.Chan(types.I32())),
				types.Chan(types.I32()),
				false,
			),
			Entry(
				"nested chan different depth 2",
				types.Chan(types.I32()),
				types.Chan(types.Chan(types.I32())),
				false,
			),
			// Nested series
			Entry(
				"nested series vs base",
				types.Series(types.Series(types.F32())),
				types.F32(),
				false,
			),
			// Type variables (should use constraint system)
			Entry("type var with f32", types.Variable("T", nil), types.F32(), false),
			Entry("f32 with type var", types.F32(), types.Variable("T", nil), false),
			Entry(
				"type var with type var",
				types.Variable("T", nil),
				types.Variable("T", nil),
				false,
			),
			// Invalid types
			Entry("invalid with f32", types.Type{}, types.F32(), false),
			Entry("f32 with invalid", types.F32(), types.Type{}, false),
			Entry("invalid with invalid", types.Type{}, types.Type{}, false),
		)
	})

	Describe("AssignmentCompatible", func() {
		DescribeTable(
			"assignment compatibility",
			func(varType, exprType types.Type, expected bool) {
				Expect(
					atypes.AssignmentCompatible(varType, exprType),
				).To(Equal(expected))
			},
			Entry("f32 with f32", types.F32(), types.F32(), true),
			Entry("i64 with i64", types.I64(), types.I64(), true),
			Entry(
				"series f32 with series f32",
				types.Series(types.F32()),
				types.Series(types.F32()),
				true,
			),
			Entry(
				"chan f32 with chan f32",
				types.Chan(types.F32()),
				types.Chan(types.F32()),
				true,
			),
			Entry("type var to concrete", types.Variable("T", nil), types.I32(), true),
			Entry("concrete to type var", types.F32(), types.Variable("T", nil), true),
			Entry("series to scalar", types.I32(), types.Series(types.I32()), false),
			Entry("scalar to series", types.Series(types.I32()), types.I32(), false),
			Entry("channel to scalar", types.I32(), types.Chan(types.I32()), false),
			Entry("scalar to channel", types.Chan(types.I32()), types.I32(), false),
			Entry("float constant to integer", types.I32(), floatLiteral(), false),
			Entry("integer constant to integer", types.I32(), integerLiteral(), true),
			Entry("float constant to float", types.F32(), floatLiteral(), true),
			Entry("float constant into an integer series",
				types.Series(types.I64()), types.Series(floatLiteral()), false),
			Entry("float constant into an untyped integer series",
				types.Series(integerLiteral()), types.Series(floatLiteral()), false),
			Entry("integer constant into an untyped integer series",
				types.Series(integerLiteral()), types.Series(integerLiteral()), true),
			Entry(
				"series to channel",
				types.Chan(types.I32()),
				types.Series(types.I32()),
				false,
			),
			Entry(
				"channel to series",
				types.Series(types.I32()),
				types.Chan(types.I32()),
				false,
			),
			Entry("invalid with concrete", types.Type{}, types.I32(), false),
			Entry("concrete with invalid", types.F32(), types.Type{}, false),
		)
	})

	Describe("Bool", func() {
		DescribeTable(
			"Should report whether a type is bool",
			func(t types.Type, expected bool) {
				Expect(atypes.Bool(constraints.New(), t, nil)).To(Equal(expected))
			},
			Entry("a bool", types.Bool(), true),
			Entry("a bool series", types.Series(types.Bool()), true),
			Entry("a number", types.F32(), false),
			Entry("an unconstrained variable", types.Variable("A", nil), true),
			Entry(
				"an untyped empty series",
				types.Series(types.Variable("A", nil)),
				true,
			),
		)

		It("Should bind an unconstrained variable to bool", func() {
			system := constraints.New()
			elem := types.Variable("A", nil)
			Expect(atypes.Bool(system, types.Series(elem), nil)).To(BeTrue())
			Expect(system.Unify()).To(Succeed())
			Expect(system.ApplySubstitutions(elem)).To(Equal(types.Bool()))
		})
	})

	Describe("Numeric", func() {
		DescribeTable(
			"Should report whether a type is numeric",
			func(t types.Type, expected bool) {
				Expect(atypes.Numeric(constraints.New(), t, nil)).To(Equal(expected))
			},
			Entry("a number", types.F32(), true),
			Entry("a numeric series", types.Series(types.I64()), true),
			Entry("a bool", types.Bool(), false),
			Entry("a string series", types.Series(types.String()), false),
			Entry("an unconstrained variable", types.Variable("A", nil), true),
			Entry(
				"an untyped empty series",
				types.Series(types.Variable("A", nil)),
				true,
			),
		)

		It("Should bind an unconstrained variable to a number", func() {
			system := constraints.New()
			elem := types.Variable("A", nil)
			Expect(atypes.Numeric(system, types.Series(elem), nil)).To(BeTrue())
			Expect(
				system.AddCompatible(elem, types.Bool(), nil, "test"),
			).To(MatchError(ContainSubstring("bool")))
		})
	})

	Describe("LiteralAssignmentCompatible", func() {
		DescribeTable("literal assignment",
			func(varType, litType types.Type, expected bool) {
				Expect(
					atypes.LiteralAssignmentCompatible(
						constraints.New(), varType, litType, nil,
					),
				).To(Equal(expected))
			},
			Entry("same type f32", types.F32(), types.F32(), true),
			Entry("same type i32", types.I32(), types.I32(), true),
			Entry("float constant to integer", types.I32(), floatLiteral(), false),
			Entry("integer constant to integer", types.I32(), integerLiteral(), true),
			Entry("float constant to float", types.F32(), floatLiteral(), true),
			Entry("float constant into an integer series",
				types.Series(types.I64()), types.Series(floatLiteral()), false),
			Entry("signed int to unsigned", types.U32(), types.I64(), true),
			Entry("int to float", types.F64(), types.I64(), true),
			Entry("float to wider float", types.F32(), types.F64(), true),
			Entry("invalid var type", types.Type{}, types.I32(), false),
			Entry("invalid lit type", types.F32(), types.Type{}, false),
			Entry("series to scalar", types.I32(), types.Series(types.I32()), false),
			Entry("scalar to series", types.Series(types.I32()), types.I32(), false),
			Entry("channel to scalar", types.I32(), types.Chan(types.I32()), false),
			Entry("scalar to channel", types.Chan(types.I32()), types.I32(), false),
		)

		It("Should store a typed series element at its kind, units aside", func() {
			psi := MustSucceed(atypes.InferFromTypeContext(
				parseTypeFromDecl("p f32 psi := 0"),
			))
			system := constraints.New()
			Expect(atypes.LiteralAssignmentCompatible(
				system, types.Series(psi), types.Series(types.F32()), nil,
			)).To(BeTrue())
			Expect(atypes.LiteralAssignmentCompatible(
				system, types.Series(types.F32()), types.Series(types.F64()), nil,
			)).To(BeFalse())
		})

		DescribeTable("Should bind a series element variable",
			func(elem, constraint types.Type) {
				system := constraints.New()
				literal := types.Variable("lit", &constraint)
				Expect(atypes.LiteralAssignmentCompatible(
					system, types.Series(elem), types.Series(literal), nil,
				)).To(BeTrue())
				Expect(system.Unify()).To(Succeed())
				Expect(system.ApplySubstitutions(literal)).To(Equal(elem))
			},
			Entry("float to f32", types.F32(), types.FloatConstraint()),
			Entry("integer to f32", types.F32(), types.IntegerConstraint()),
			Entry("integer to i32", types.I32(), types.IntegerConstraint()),
			Entry("integer to u8", types.U8(), types.IntegerConstraint()),
		)
	})

	Describe("InferFromTypeContext", func() {
		It("should return zero type for nil context", func() {
			t := MustSucceed(atypes.InferFromTypeContext(nil))
			Expect(t).To(Equal(types.Type{}))
		})

		DescribeTable("primitive types",
			func(decl string, expectedKind types.Kind) {
				typeCtx := parseTypeFromDecl(decl)
				t := MustSucceed(atypes.InferFromTypeContext(typeCtx))
				Expect(t.Kind).To(Equal(expectedKind))
			},
			// Integer types
			Entry("i8", "x i8 := 0", types.KindI8),
			Entry("i16", "x i16 := 0", types.KindI16),
			Entry("i32", "x i32 := 0", types.KindI32),
			Entry("i64", "x i64 := 0", types.KindI64),
			Entry("u8", "x u8 := 0", types.KindU8),
			Entry("u16", "x u16 := 0", types.KindU16),
			Entry("u32", "x u32 := 0", types.KindU32),
			Entry("u64", "x u64 := 0", types.KindU64),

			// Float types
			Entry("f32", "x f32 := 0", types.KindF32),
			Entry("f64", "x f64 := 0", types.KindF64),

			// String type
			Entry("str", "x str := \"\"", types.KindString),

			// Bool type
			Entry("bool", "x bool := true", types.KindBool),
		)

		DescribeTable("composite types",
			func(decl string, expectedKind, expectedElemKind types.Kind) {
				typeCtx := parseTypeFromDecl(decl)
				t := MustSucceed(atypes.InferFromTypeContext(typeCtx))
				Expect(t.Kind).To(Equal(expectedKind))
				Expect(t.Unwrap().Kind).To(Equal(expectedElemKind))
			},
			Entry("chan f32", "x chan f32 := c", types.KindChan, types.KindF32),
			Entry("chan i64", "x chan i64 := c", types.KindChan, types.KindI64),
			Entry("series f32", "x series f32 := s", types.KindSeries, types.KindF32),
			Entry("series i64", "x series i64 := s", types.KindSeries, types.KindI64),
		)

		It("should parse channel with series element type", func() {
			typeCtx := parseTypeFromDecl("x chan series f32 := c")
			t := MustSucceed(atypes.InferFromTypeContext(typeCtx))
			Expect(t.Kind).To(Equal(types.KindChan))
			Expect(t.Elem.Kind).To(Equal(types.KindSeries))
			Expect(t.Elem.Unwrap().Kind).To(Equal(types.KindF32))
		})

		Context("types with units", func() {
			It("should parse type with unit suffix", func() {
				typeCtx := parseTypeFromDecl("p f32 psi := 0")
				t := MustSucceed(atypes.InferFromTypeContext(typeCtx))
				Expect(t.Kind).To(Equal(types.KindF32))
				Expect(t.Unit.Name).To(Equal("psi"))
			})

			It("should parse channel type with unit suffix", func() {
				typeCtx := parseTypeFromDecl("p chan f32 psi := c")
				t := MustSucceed(atypes.InferFromTypeContext(typeCtx))
				Expect(t.Kind).To(Equal(types.KindChan))
				Expect(t.Unwrap().Unit.Name).To(Equal("psi"))
			})

			It("should parse series type with unit suffix", func() {
				typeCtx := parseTypeFromDecl("t series f64 s := s")
				t := MustSucceed(atypes.InferFromTypeContext(typeCtx))
				Expect(t.Kind).To(Equal(types.KindSeries))
				Expect(t.Unwrap().Unit.Name).To(Equal("s"))
			})

			It("Should parse types with a composed unit", func() {
				typeCtx := parseTypeFromDecl("v chan f32 kg / m^3 := c")
				t := MustSucceed(atypes.InferFromTypeContext(typeCtx))
				Expect(t.Unwrap().Unit.Name).To(Equal("kg/m³"))
			})

			DescribeTable("Should refuse a composed unit",
				func(unit, message string) {
					typeCtx := parseTypeFromDecl("x f64 " + unit + " := 0")
					Expect(atypes.InferFromTypeContext(typeCtx)).Error().
						To(MatchError(message))
				},
				Entry("with an unknown name", "m/zzz^2", "unknown unit: zzz"),
				Entry("with two meanings", "W/m*K",
					"unknown unit: W/m*K, write each * before the first /"),
				Entry("that cancels", "m/m", "unknown unit: m/m"),
			)

			It("should error on unknown unit", func() {
				typeCtx := parseTypeFromDecl("x f32 unknownunit := 0")
				Expect(atypes.InferFromTypeContext(typeCtx)).Error().To(
					MatchError(ContainSubstring("unknown unit")),
				)
			})

			It("should error on unknown unit in channel type", func() {
				typeCtx := parseTypeFromDecl("x chan f32 unknownunit := c")
				Expect(atypes.InferFromTypeContext(typeCtx)).Error().To(
					MatchError(ContainSubstring("unknown unit")),
				)
			})

			It("should error on unknown unit in series type", func() {
				typeCtx := parseTypeFromDecl("x series f32 unknownunit := s")
				Expect(atypes.InferFromTypeContext(typeCtx)).Error().To(
					MatchError(ContainSubstring("unknown unit")),
				)
			})
		})
	})

	Describe("Qualified Identifier Type Inference", func() {
		It("should infer the return type of time.now()", func(ctx SpecContext) {
			parsed := MustSucceed(parser.ParseExpression("time.now()"))
			aCtx := acontext.NewRoot(ctx, parsed, NewRoot(nil))
			timeMod := aCtx.Scope.Parent.FindChild("time")
			MustSucceed(aCtx.Scope.Add(ctx, symbol.Symbol{
				Name: "time", Kind: symbol.KindModuleAlias, Target: timeMod,
			}))
			t := atypes.InferFromExpression(aCtx)
			Expect(t).To(Equal(types.TimeStamp()))
		})

		It(
			"should infer the return type of bare now() (deprecated)",
			func(ctx SpecContext) {
				parsed := MustSucceed(parser.ParseExpression("now()"))
				aCtx := acontext.NewRoot(ctx, parsed, NewRoot(nil))
				t := atypes.InferFromExpression(aCtx)
				Expect(t).To(Equal(types.TimeStamp()))
			},
		)

		It(
			"should return invalid type for undefined qualified identifier",
			func(ctx SpecContext) {
				parsed := MustSucceed(parser.ParseExpression("fake.thing"))
				aCtx := acontext.NewRoot(ctx, parsed, NewRoot(nil))
				t := atypes.InferFromExpression(aCtx)
				Expect(t.IsValid()).To(BeFalse())
			},
		)
	})
})

var _ = Describe("Type variable names", func() {
	DescribeTable("should name the enclosing function",
		func(bCtx SpecContext, expr, expected string) {
			parsed := MustSucceed(parser.ParseExpression(expr))
			ctx := acontext.NewRoot(bCtx, parsed, NewRoot(nil))
			fn := MustSucceed(ctx.Scope.Add(ctx, symbol.Symbol{
				Name: "f",
				Kind: symbol.KindFunction,
			}))
			t := atypes.InferFromExpression(ctx.WithScope(fn))
			Expect(t.Unwrap().Name).To(Equal(expected))
		},
		Entry("numeric literal", "1.5", "lit_f_1_0"),
		Entry("empty series literal", "[]", "series_elem_f_1_0"),
	)
})

var _ = Describe("Series operand inference", func() {
	seriesResolver := []symbol.Symbol{
		{Name: "s", Kind: symbol.KindVariable, Type: types.Series(types.I64())},
		{Name: "x", Kind: symbol.KindVariable, Type: types.String()},
	}

	DescribeTable("should propagate series operands through operator inference",
		func(bCtx SpecContext, expr string, expected types.Type) {
			Expect(inferExprType(bCtx, seriesResolver, expr)).To(Equal(expected))
		},
		Entry(
			"series equality yields a bool series",
			"s == 1",
			types.Series(types.Bool()),
		),
		Entry(
			"series inequality yields a bool series",
			"s != 1",
			types.Series(types.Bool()),
		),
	)
})

var _ = Describe("OperatorUnit", func() {
	s := types.TimeSpan().Unit
	DescribeTable("Should give no unit to a v0.62 product or quotient of a unit",
		func(op string, a, b, unit, v062 *types.Unit) {
			Expect(atypes.OperatorUnit(parser.Config{}, op, a, b)).To(Equal(unit))
			cfg := parser.Config{UnitlessProducts: true}
			Expect(atypes.OperatorUnit(cfg, op, a, b)).To(Equal(v062))
		},
		Entry("a unit times a unit", "*", s, s, types.PowerUnit(s, 2), nil),
		Entry("a unit times a number", "*", s, nil, s, s),
		Entry("a number times a unit", "*", nil, s, s, s),
		Entry("a unit over a number", "/", s, nil, s, s),
		Entry("a number over a unit", "/", nil, s, types.PowerUnit(s, -1), nil),
		Entry("a remainder", "%", s, s, s, s),
	)

	It("Should convert no v0.62 product with units that cancel", func() {
		rate, time := types.ReadUnit("Hz"), types.ReadUnit("ms")
		unit, from := atypes.OperatorUnit(parser.Config{}, "*", rate, time)
		Expect(unit).To(BeNil())
		Expect(from).To(HaveField("Name", "Hz·ms"))
		cfg := parser.Config{UnitlessProducts: true}
		Expect(atypes.OperatorUnit(cfg, "*", rate, time)).To(BeNil())
	})
})

var _ = Describe("MultiplicativeOperators", func() {
	It("Should return each operator in order", func() {
		var node antlr.Tree = MustSucceed(parser.ParseExpression("a * b % c / d"))
		for {
			if chain, ok := node.(parser.IMultiplicativeExpressionContext); ok {
				Expect(atypes.MultiplicativeOperators(chain)).
					To(Equal([]string{"*", "%", "/"}))
				return
			}
			node = node.GetChild(0)
		}
	})
})

var _ = Describe("InferPower", func() {
	in := func(t types.Type, unit string) types.Type {
		return types.WithUnit(t, types.ReadUnit(unit))
	}
	resolver := []symbol.Symbol{
		{
			Name: "area",
			Kind: symbol.KindChannel,
			Type: types.Chan(in(types.F64(), "m²")),
		},
		{Name: "whole", Kind: symbol.KindVariable, Type: in(types.I64(), "m²")},
		{Name: "n", Kind: symbol.KindVariable, Type: types.F64()},
	}
	infer := func(bCtx SpecContext, cfg parser.Config, source string) types.Type {
		GinkgoHelper()
		var node antlr.Tree = MustSucceed(parser.ParseExpression(source))
		for {
			if power, ok := node.(parser.IPowerExpressionContext); ok {
				ctx := acontext.NewRoot(bCtx, power, NewRoot(nil, resolver...))
				return atypes.InferPower(ctx.WithConfig(cfg))
			}
			node = node.GetChild(0)
		}
	}

	DescribeTable("Should raise the unit of the base to a constant exponent",
		func(bCtx SpecContext, source string, want types.Type) {
			Expect(infer(bCtx, parser.Config{}, source)).To(Equal(want))
			unitless := infer(bCtx, parser.Config{UnitlessProducts: true}, source)
			Expect(unitless).To(Equal(types.WithUnit(want, nil)))
		},
		Entry("a whole number", "area ^ 2", in(types.F64(), "m^4")),
		Entry("a fraction", "area ^ 0.5", in(types.F64(), "m")),
		Entry("a quotient", "area ^ (1/2)", in(types.F64(), "m")),
		Entry("a quotient of floats", "area ^ (1.0/2.0)", in(types.F64(), "m")),
		Entry("a quotient above one", "area ^ (3/2)", in(types.F64(), "m³")),
		Entry("a sign", "area ^ -1", in(types.F64(), "1/m²")),
		Entry("a sign in parentheses", "area ^ (-1)", in(types.F64(), "1/m²")),
		Entry("a sign before parentheses", "area ^ -(1)", in(types.F64(), "1/m²")),
		Entry("a whole number for a whole base", "whole ^ 2", in(types.I64(), "m^4")),
		Entry("a quotient that is 0 in whole numbers", "whole ^ (1/2)", types.I64()),
		Entry("a quotient that is 1 in whole numbers",
			"whole ^ (3/2)", in(types.I64(), "m²")),
		Entry("a quotient that is -1 in whole numbers",
			"whole ^ (-3/2)", in(types.I64(), "1/m²")),
		Entry("a variable", "area ^ n", types.F64()),
		Entry("a quotient with a variable", "area ^ (n/2)", types.F64()),
		Entry("a product", "area ^ (1*2)", types.F64()),
		Entry("a chain of quotients", "area ^ (4/2/2)", types.F64()),
		Entry("a sum", "area ^ (1+1)", types.F64()),
		Entry("a cast", "area ^ f64(2)", types.F64()),
		Entry("infinity", "area ^ (1/0)", types.F64()),
		Entry("no number", "area ^ (0/0)", types.F64()),
		Entry("a base with no unit", "n ^ 2", types.F64()),
	)

	It("Should give the type of the base with no exponent", func(bCtx SpecContext) {
		Expect(infer(bCtx, parser.Config{}, "area")).
			To(Equal(types.Chan(in(types.F64(), "m²"))))
	})
})

// firstPostfix returns the first postfix expression in a depth-first walk of tree.
func firstPostfix(tree antlr.Tree) parser.IPostfixExpressionContext {
	if postfix, ok := tree.(parser.IPostfixExpressionContext); ok {
		return postfix
	}
	for _, child := range tree.GetChildren() {
		if postfix := firstPostfix(child); postfix != nil {
			return postfix
		}
	}
	return nil
}

var _ = Describe("InferIndexed", func() {
	resolver := []symbol.Symbol{
		{Name: "s", Kind: symbol.KindVariable, Type: types.Series(types.I32())},
		{Name: "f", Kind: symbol.KindVariable, Type: types.F64()},
		{
			Name: "c",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.Series(types.F32())),
			ID:   1,
		},
	}

	DescribeTable("Should visit each index or slice with the type it indexes",
		func(bCtx SpecContext, expr string, expected []types.Type) {
			parsed := MustSucceed(parser.ParseExpression(expr))
			ctx := acontext.NewRoot(bCtx, parsed, NewRoot(nil, resolver...))
			var operands []types.Type
			atypes.InferIndexed(
				ctx.Child(firstPostfix(parsed)),
				func(_ parser.IIndexOrSliceContext, operand types.Type) {
					operands = append(operands, operand)
				},
			)
			Expect(operands).To(Equal(expected))
		},
		Entry("an index of a series", "s[0]", []types.Type{types.Series(types.I32())}),
		Entry(
			"an index of an element",
			"s[0][1]",
			[]types.Type{types.Series(types.I32()), types.I32()},
		),
		Entry(
			"an index of a slice",
			"s[0:2][1]",
			[]types.Type{types.Series(types.I32()), types.Series(types.I32())},
		),
		Entry("an index of a number", "f[0]", []types.Type{types.F64()}),
		Entry(
			"an index of a channel of series",
			"c[0][1]",
			[]types.Type{types.Series(types.F32()), types.F32()},
		),
		Entry("an index of an integer literal", "1[0]", []types.Type{types.I64()}),
		Entry("a slice of a float literal", "2.5[0:1]", []types.Type{types.F64()}),
	)

	DescribeTable("Should infer the type of an index or slice of a channel",
		func(bCtx SpecContext, expr string, expected types.Type) {
			Expect(inferExprType(bCtx, resolver, expr)).To(Equal(expected))
		},
		Entry("an index", "c[0]", types.F32()),
		Entry("a slice", "c[0:2]", types.Series(types.F32())),
		Entry("an index of a slice", "c[0:2][1]", types.F32()),
	)
})
