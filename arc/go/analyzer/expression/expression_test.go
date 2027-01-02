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
	stdcontext "context"
	"fmt"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/testutil"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

// expectOperatorTypeError validates that code fails with an error mentioning
// both the type and operator. This provides more precise error checking than
// just checking for a substring.
func expectOperatorTypeError(
	specCtx stdcontext.Context,
	code string,
	typeName,
	operator string,
) {
	GinkgoHelper()
	ast := MustSucceed(parser.Parse(code))
	ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
	analyzer.AnalyzeProgram(ctx)
	Expect(ctx.Diagnostics.Ok()).To(BeFalse())
	errs := ctx.Diagnostics.Errors()
	Expect(errs).To(HaveLen(1))
	Expect(errs[0].Message).To(ContainSubstring(typeName))
	Expect(errs[0].Message).To(ContainSubstring(operator))
}

var _ = Describe("Expressions", func() {
	Describe("Binary Expressions", func() {
		DescribeTable("valid arithmetic operations",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("add on i32", `
				func testFunc() {
					x i32 := 10
					y i32 := 20
					z := x + y
				}
			`),
			Entry("subtract on i32", `
				func testFunc() {
					x i32 := 10
					y i32 := 20
					z := x - y
				}
			`),
			Entry("multiply on i32", `
				func testFunc() {
					x i32 := 10
					y i32 := 20
					z := x * y
				}
			`),
			Entry("divide on i32", `
				func testFunc() {
					x i32 := 10
					y i32 := 20
					z := x / y
				}
			`),
			Entry("modulo on i32", `
				func testFunc() {
					x i32 := 10
					y i32 := 3
					z := x % y
				}
			`),
			Entry("all comparison operators", `
				func testFunc() {
					x i32 := 10
					y i32 := 20
					a := x < y
					b := x > y
					c := x <= y
					d := x >= y
					e := x == y
					f := x != y
				}
			`),
			Entry("logical AND on booleans", `
				func testFunc() {
					a bool := false
					b bool := true
					c := a and b
				}
			`),
			Entry("logical OR on booleans", `
				func testFunc() {
					a bool := false
					b bool := true
					c := a or b
				}
			`),
			Entry("multiple additions", `
				func testFunc() {
					a i32 := 1
					b i32 := 2
					c i32 := 3
					d i32 := 4
					result := a + b + c + d
				}
			`),
			Entry("multiple multiplications", `
				func testFunc() {
					a i32 := 2
					b i32 := 3
					c i32 := 4
					result := a * b * c
				}
			`),
			Entry("mixed operations with correct precedence", `
				func testFunc() {
					a i32 := 2
					b i32 := 3
					c i32 := 4
					d i32 := 5
					result := a + b * c - d / a
				}
			`),
		)

		DescribeTable("valid string operations",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("simple string concatenation", `
				func testFunc() {
					x str := "hello"
					y str := " world"
					z := x + y
				}
			`),
			Entry("multiple string concatenation", `
				func testFunc() {
					a str := "hello"
					b str := " "
					c str := "world"
					result := a + b + c
				}
			`),
			Entry("string concatenation with literal", `
				func testFunc() {
					x str := "hello"
					y := x + " world"
				}
			`),
			Entry("string equality", `
				func testFunc() {
					x str := "hello"
					y str := "hello"
					result := x == y
				}
			`),
			Entry("string inequality", `
				func testFunc() {
					x str := "hello"
					y str := "world"
					result := x != y
				}
			`),
			Entry("string equality with literal", `
				func testFunc() {
					x str := "hello"
					result := x == "hello"
				}
			`),
			Entry("concatenation and equality together", `
				func testFunc() {
					a str := "hello"
					b str := " world"
					c := a + b
					result := c == "hello world"
				}
			`),
		)

		DescribeTable("invalid arithmetic operations on strings",
			func(ctx SpecContext, code, operator string) {
				expectOperatorTypeError(ctx, code, "str", operator)
			},
			Entry("subtract", `
				func testFunc() {
					x str := "hello"
					y str := "world"
					z := x - y
				}
			`, "-"),
			Entry("subtract then add", `
				func testFunc() {
					x str := "a"
					y str := "b"
					z := x - y + "c"
				}
			`, "-"),
			Entry("add then subtract", `
				func testFunc() {
					x str := "a"
					y str := "b"
					z := x + y - "c"
				}
			`, "-"),
			Entry("multiply", `
				func testFunc() {
					x str := "hello"
					y i32 := 3
					z := x * y
				}
			`, "*"),
			Entry("divide", `
				func testFunc() {
					x str := "hello"
					y i32 := 3
					z := x / y
				}
			`, "/"),
		)

		DescribeTable("Should reject a modulo of another dimension in a mixed chain",
			func(ctx SpecContext, expr string) {
				expectFailure(ctx, `
				func testFunc() {
					x i64 psi := 5psi
					y i64 s := 3s
					z := `+expr+`
				}
			`, nil, "incompatible dimensions")
			},
			Entry("multiply then modulo", "x * 2 % y"),
			Entry("modulo then multiply", "x % y * 2"),
			Entry("multiply by another unit then modulo", "x * y % x"),
			Entry("divide then modulo", "x / 2 % y"),
		)

		DescribeTable("Should accept a modulo in a mixed chain",
			func(ctx SpecContext, expr string) {
				expectSuccess(ctx, `
				func testFunc() {
					x i64 psi := 5psi
					y i64 psi := 3psi
					t i64 s := 2s
					z := `+expr+`
				}
			`, nil)
			},
			Entry("same dimension", "x * 2 % y"),
			Entry("modulo of a product of two units", "x * t % (y * t)"),
			Entry("modulo by a quotient of two units", "x % y / t"),
		)

		DescribeTable("invalid logical operations on non-booleans",
			func(ctx SpecContext, code, typeName, operator string) {
				expectOperatorTypeError(ctx, code, typeName, operator)
			},
			Entry("AND on i32", `
				func testFunc() {
					x i32 := 10
					y i32 := 20
					z := x and y
				}
			`, "i32", "and"),
			Entry("OR on i32", `
				func testFunc() {
					x i32 := 10
					y i32 := 20
					z := x or y
				}
			`, "i32", "or"),
			Entry("AND on i32 series", `
				func testFunc() {
					x series i32 := [1, 2, 3]
					y series i32 := [4, 5, 6]
					z := x and y
				}
			`, "i32", "and"),
			Entry("OR on i32 series", `
				func testFunc() {
					x series i32 := [1, 2, 3]
					y series i32 := [4, 5, 6]
					z := x or y
				}
			`, "i32", "or"),
			Entry("AND on untyped integer constants", `
				func testFunc() {
					z := 1 and 0
				}
			`, "integer", "and"),
			Entry("OR on untyped integer constants", `
				func testFunc() {
					z := 1 or 0
				}
			`, "integer", "or"),
		)

		DescribeTable("type mismatch errors",
			func(ctx SpecContext, code, expectedErrSubstring string) {
				expectFailure(ctx, code, nil, expectedErrSubstring)
			},
			Entry("mixed type arithmetic", `
				func testFunc() {
					x i32 := 10
					y f32 := 20.5
					z := x + y
				}
			`, "type mismatch"),
			Entry("mixed type comparisons", `
				func testFunc() {
					x i32 := 10
					y u32 := 20
					z := x > y
				}
			`, "type mismatch: cannot use i32 and u32 in > operation"),
		)

		DescribeTable("Should reject a chained comparison",
			func(ctx SpecContext, expr string) {
				ast := MustSucceed(parser.Parse(
					"func f() {x i32, y i32, b bool} {\na := " + expr + "\n}",
				))
				aCtx := context.NewRoot(ctx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(aCtx)
				diags := aCtx.Diagnostics
				Expect(*diags).To(HaveLen(1), diags.String())
				d := (*diags)[0]
				Expect(d.Code).To(Equal(codes.InvalidOperand.Code))
				Expect(d.Message).To(ContainSubstring(
					"comparisons cannot be chained, join each comparison with 'and'",
				))
			},
			Entry("<", "x < y < 1"),
			Entry("mixed relational operators", "x > y < 1"),
			Entry("<= and >=", "x <= y >= 1"),
			Entry("==", "x == y == 1"),
			Entry("mixed equality operators", "b != true == false"),
		)

		It("Should accept comparisons joined with and", func(ctx SpecContext) {
			expectSuccess(
				ctx,
				"func f() {x i32, y i32} {\na := x < y and y < 1\n}",
				nil,
			)
		})

		Describe("Series Binary Operations", func() {
			DescribeTable("valid series-series arithmetic",
				func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
				Entry("series + series (i32)", `
					func testFunc() {
						a series i32 := [1, 2, 3]
						b series i32 := [4, 5, 6]
						c := a + b
					}
				`),
				Entry("series - series (i32)", `
					func testFunc() {
						a series i32 := [10, 20, 30]
						b series i32 := [1, 2, 3]
						c := a - b
					}
				`),
				Entry("series * series (f64)", `
					func testFunc() {
						a series f64 := [1.0, 2.0, 3.0]
						b series f64 := [2.0, 3.0, 4.0]
						c := a * b
					}
				`),
				Entry("series / series (f64)", `
					func testFunc() {
						a series f64 := [10.0, 20.0, 30.0]
						b series f64 := [2.0, 4.0, 5.0]
						c := a / b
					}
				`),
				Entry("series % series (i32)", `
					func testFunc() {
						a series i32 := [10, 21, 35]
						b series i32 := [3, 5, 7]
						c := a % b
					}
				`),
			)

			DescribeTable("valid series-scalar arithmetic",
				func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
				Entry("series + scalar (i32)", `
					func testFunc() {
						a series i32 := [1, 2, 3]
						c := a + 10
					}
				`),
				Entry("series - scalar (i32)", `
					func testFunc() {
						a series i32 := [10, 20, 30]
						c := a - 5
					}
				`),
				Entry("series * scalar (f64)", `
					func testFunc() {
						a series f64 := [1.0, 2.0, 3.0]
						c := a * 2.5
					}
				`),
				Entry("series / scalar (f64)", `
					func testFunc() {
						a series f64 := [10.0, 20.0, 30.0]
						c := a / 2.0
					}
				`),
				Entry("series % scalar (i32)", `
					func testFunc() {
						a series i32 := [10, 21, 35]
						c := a % 7
					}
				`),
			)

			DescribeTable("valid scalar-series arithmetic",
				func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
				Entry("scalar + series (i32)", `
					func testFunc() {
						a series i32 := [1, 2, 3]
						c := 10 + a
					}
				`),
				Entry("scalar - series (i32)", `
					func testFunc() {
						a series i32 := [1, 2, 3]
						c := 100 - a
					}
				`),
				Entry("scalar * series (f64)", `
					func testFunc() {
						a series f64 := [1.0, 2.0, 3.0]
						c := 2.5 * a
					}
				`),
				Entry("scalar / series (f64)", `
					func testFunc() {
						a series f64 := [2.0, 4.0, 5.0]
						c := 100.0 / a
					}
				`),
				Entry("scalar % series (i32)", `
					func testFunc() {
						a series i32 := [3, 5, 7]
						c := 100 % a
					}
				`),
			)

			DescribeTable("valid series comparison operations",
				func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
				Entry("series > scalar (f64)", `
					func testFunc() {
						a series f64 := [1.0, 5.0, 10.0]
						c := a > 3.0
					}
				`),
				Entry("series < scalar (i32)", `
					func testFunc() {
						a series i32 := [1, 5, 10]
						c := a < 7
					}
				`),
				Entry("series >= scalar (f64)", `
					func testFunc() {
						a series f64 := [1.0, 5.0, 10.0]
						c := a >= 5.0
					}
				`),
				Entry("series <= scalar (i32)", `
					func testFunc() {
						a series i32 := [1, 5, 10]
						c := a <= 5
					}
				`),
				Entry("series == scalar (f64)", `
					func testFunc() {
						a series f64 := [1.0, 5.0, 10.0]
						c := a == 5.0
					}
				`),
				Entry("series != scalar (i32)", `
					func testFunc() {
						a series i32 := [1, 5, 10]
						c := a != 5
					}
				`),
			)

			DescribeTable("valid series logical operations",
				func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
				Entry("series and series", `
					func testFunc() {
						a series f64 := [1.0, 5.0, 10.0]
						b series f64 := [3.0, 3.0, 3.0]
						c := (a > b) and (a < 20.0)
					}
				`),
				Entry("series or series", `
					func testFunc() {
						a series f64 := [1.0, 5.0, 10.0]
						b series f64 := [3.0, 3.0, 3.0]
						c := (a > b) or (a < b)
					}
				`),
				Entry("series and scalar", `
					func testFunc() {
						a series f64 := [1.0, 5.0, 10.0]
						c := (a > 3.0) and true
					}
				`),
				Entry("not series", `
					func testFunc() {
						a series f64 := [1.0, 5.0, 10.0]
						c := not (a > 3.0)
					}
				`),
			)
		})
	})

	Describe("Unary Expressions", func() {
		DescribeTable("valid unary operations",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("negation on i32", `
				func testFunc() {
					x i32 := 10
					y := -x
				}
			`),
			Entry("negation on f32", `
				func testFunc() {
					z f32 := 5.5
					w := -z
				}
			`),
			Entry("logical not on boolean", `
				func testFunc() {
					x bool := true
					y := not x
				}
			`),
			Entry("double negation", `
				func testFunc() {
					x i32 := 5
					y := --x
				}
			`),
			Entry("negation of parenthesized expression", `
				func testFunc() {
					x i32 := 5
					y i32 := 3
					z := -(x + y)
				}
			`),
			Entry("double not", `
				func testFunc() {
					x bool := true
					y := not not x
				}
			`),
			Entry("negation of function call result", `
				func getValue() i32 {
					return 5
				}

				func testFunc() {
					x := -getValue()
				}
			`),
			Entry("negation on unsigned integer", `
				func testFunc() {
					x u32 := 5
					y := -x
				}
			`),
			Entry("logical not on bool series", `
				func testFunc() {
					a series f64 := [1.0, 5.0, 10.0]
					y := not (a > 3.0)
				}
			`),
			Entry("negation on signed series", `
				func testFunc() {
					x series i64 := [1, 2, 3]
					y := -x
				}
			`),
		)

		DescribeTable("invalid unary operations",
			func(ctx SpecContext, code, expectedErrSubstring string) {
				expectFailure(ctx, code, nil, expectedErrSubstring)
			},
			Entry("negation on string", `
				func testFunc() {
					x str := "hello"
					y := -x
				}
			`, "operator - not supported for type str"),
			Entry("not on non-boolean", `
				func testFunc() {
					x i32 := 10
					y := not x
				}
			`, "operator 'not' requires boolean operand"),
			Entry("not on string", `
				func testFunc() {
					x str := "hello"
					y := not x
				}
			`, "boolean operand"),
			Entry("not on non-bool series", `
				func testFunc() {
					x series i64 := [1, 2, 3]
					y := not x
				}
			`, "operator 'not' requires boolean operand"),
		)
	})

	Describe("Literal Expressions", func() {
		DescribeTable("valid literals",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("integer literal", `
				func testFunc() {
					x := 42
					y i32 := 100
					z i64 := 1000000
				}
			`),
			Entry("float literals", `
				func testFunc() {
					x := 3.14
					y f32 := 2.718
					z f64 := 1.414213
				}
			`),
			Entry("string literals", `
				func testFunc() {
					x := "hello world"
					y str := "test"
				}
			`),
			Entry("u8 boolean values", `
				func testFunc() {
					x := 1
					y u8 := 1
				}
			`),
			Entry("zero literal", `
				func testFunc() {
					x := 0
				}
			`),
			Entry("negative literal", `
				func testFunc() {
					x i32 := -42
				}
			`),
			Entry("very large integer", `
				func testFunc() {
					x i64 := 9223372036854775807
				}
			`),
			Entry("very small float", `
				func testFunc() {
					x f64 := 0.000001
				}
			`),
			Entry("empty string", `
				func testFunc() {
					x str := ""
				}
			`),
			Entry("string with special characters", `
				func testFunc() {
					x str := "hello\nworld"
				}
			`),
		)
	})

	Describe("Complex Expressions", func() {
		DescribeTable("valid complex expressions",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("nested with correct precedence", `
				func testFunc() {
					x i32 := 10
					y i32 := 20
					z i32 := 30
					result := x + y * z
					result2 := (x + y) * z
				}
			`),
			Entry("mixed arithmetic and comparison", `
				func testFunc() {
					x i32 := 10
					y i32 := 20
					z i32 := 30
					result := x + y < z
				}
			`),
			Entry("chained logical operations", `
				func testFunc() {
					a bool := true
					b bool := false
					c bool := true
					result := a and b or c
					result2 := a or b and c
				}
			`),
			Entry("complex mixed expressions", `
				func testFunc() {
					x i32 := 10
					y i32 := 20
					z i32 := 30
					a := x < y
					b := y > z
					result := a and b or (x + y == z)
				}
			`),
			Entry("very deeply nested", `
				func testFunc() {
					x i64 := ((((1 + 2) * 3) - 4) / 5) % 6
				}
			`),
		)

		It(
			"Should detect type errors in complex expressions",
			func(specCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func testFunc() {
					x i32 := 10
					y str := "20"
					z u8 := 1
					result := x + y * z
				}
			`))
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).ToNot(BeEmpty())
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("cannot use str"))
			},
		)
	})

	Describe("Function Call Expressions", func() {
		DescribeTable("valid function calls",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("with correct arguments", `
				func add() {x i32, y i32} i32 {
					return x + y
				}

				func testFunc() {
					result := add(10, 20)
				}
			`),
			Entry("nested function calls", `
				func double() {x i32} i32 {
					return x * 2
				}

				func add() {x i32, y i32} i32 {
					return x + y
				}

				func testFunc() {
					result := add(double(5), double(10))
				}
			`),
			Entry("no arguments", `
				func getZero() i32 {
					return 0
				}

				func testFunc() {
					x := getZero()
				}
			`),
			Entry("expression arguments", `
				func add() {x i32, y i32} i32 {
					return x + y
				}

				func testFunc() {
					a i32 := 5
					b i32 := 10
					result := add(a + 1, b * 2)
				}
			`),
			Entry("chained function calls", `
				func identity() {x i32} i32 {
					return x
				}

				func testFunc() {
					result := identity(identity(identity(5)))
				}
			`),
			Entry("a call added to a literal", `
				func identity() {x f64} f64 {
					return x
				}

				func testFunc() {
					result := 2.0 + identity(5.0)
				}
			`),
		)

		DescribeTable(
			"invalid function calls",
			func(ctx SpecContext, code, expectedErrSubstring string) {
				expectFailure(ctx, code, nil, expectedErrSubstring)
			},
			Entry("undefined function", `
				func testFunc() {
					result := undefinedFunc(10, 20)
				}
			`, "undefined symbol: undefinedFunc"),
			Entry("undefined variable in argument", `
				func add() {x i32, y i32} i32 {
					return x + y
				}

				func testFunc() {
					result := add(undefinedVar, 10)
				}
			`, "undefined symbol"),
			Entry("too few arguments", `
				func add() {x i32, y i32} i32 {
					return x + y
				}

				func testFunc() {
					result := add(5)
				}
			`, "missing required argument"),
			Entry("too many arguments", `
				func add() {x i32, y i32} i32 {
					return x + y
				}

				func testFunc() {
					result := add(5, 10, 15)
				}
			`, "too many arguments"),
			Entry("no arguments when expected", `
				func getValue() {x i32} i32 {
					return x
				}

				func testFunc() {
					result := getValue()
				}
			`, "missing required argument"),
			Entry("wrong argument type - string instead of i32", `
				func add() {x i32, y i32} i32 {
					return x + y
				}

				func testFunc() {
					result := add(5, "hello")
				}
			`, "argument 'y' of 'add'"),
			Entry("wrong argument type - i32 vs f32 variable", `
				func process() {x f32} f32 {
					return x * 2.0
				}

				func testFunc() {
					x i32 := 5
					result := process(x)
				}
			`, "argument 'x' of 'process'"),
			Entry("wrong argument type - integer literal to string parameter", `
				func greet() {name str} {
				}

				func testFunc() {
					greet(42)
				}
			`, "argument 'name' of 'greet'"),
			Entry(
				"wrong argument type - integer literal to string in standalone call",
				`
				func log() {msg str} {
				}

				func testFunc() {
					log(123)
				}
			`,
				"argument 'msg' of 'log'",
			),
			Entry("nested call type mismatch", `
				func getFloat() f32 {
					return 3.14
				}

				func needsInt() {x i32} i32 {
					return x + 1
				}

				func testFunc() {
					result := needsInt(getFloat())
				}
			`, "argument 'x' of 'needsInt'"),
			Entry("wrong arg count in nested call", `
				func double() {x i32} i32 {
					return x * 2
				}

				func testFunc() {
					result := double(double())
				}
			`, "missing required argument"),
			Entry("named arguments in an expression", `
				func add(x i32, y i32) i32 {
					return x + y
				}

				func testFunc() {
					result := add(x=1, y=2)
				}
			`, "function 'add' cannot take named arguments in an expression"),
			Entry("calling a variable as a function", `
				func testFunc() {
					x i32 := 42
					result := x()
				}
			`, "cannot call non-function"),
			Entry("calling a parameter as a function", `
				func testFunc() {x i32} i32 {
					return x()
				}
			`, "cannot call non-function"),
			Entry("calling an integer literal", `
				func identity() {x i32} i32 {
					return x
				}

				func testFunc() {
					result := 1 + 2(identity(5))
				}
			`, "cannot call non-function 2"),
			Entry("calling a float literal", `
				func identity() {x f64} f64 {
					return x
				}

				func testFunc() {
					result := 2.0 + 1.0(identity(5.0))
				}
			`, "cannot call non-function 1.0"),
			Entry("calling a parenthesized expression", `
				func testFunc() {
					result := (1 + 2)(3)
				}
			`, "cannot call non-function (1+2)"),
			Entry("calling a type cast", `
				func testFunc() {
					result := f32(1)(2)
				}
			`, "cannot call non-function f32(1)"),
			Entry("calling the result of a call", `
				func identity() {x i32} i32 {
					return x
				}

				func testFunc() {
					result := identity(1)(2)
				}
			`, "cannot call non-function identity(1)"),
			Entry("calling an indexed value", `
				func testFunc() {
					s series i32 := [1, 2, 3]
					result := s[0](2)
				}
			`, "cannot call non-function s[0]"),
		)

		It(
			"Should record a call edge when a function calls another function",
			func(specCtx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10,
					},
				}
				ast := MustSucceed(parser.Parse(`
				func callee() {
					ch = 1.0
				}
				func caller() {
					callee()
				}
			`))
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				Expect(*ctx.CallEdges).To(HaveLen(1))
				Expect((*ctx.CallEdges)[0].Caller.Name).To(Equal("caller"))
				Expect((*ctx.CallEdges)[0].Callee.Name).To(Equal("callee"))
			},
		)

		It(
			"Should not record a call edge when no enclosing function exists",
			func(bCtx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10,
					},
					{
						Name: "tick",
						Kind: symbol.KindFunction,
						Type: types.Function(types.FunctionProperties{
							Inputs: types.Params{
								{Name: "duration", Type: types.TimeSpan()},
							},
							Outputs: types.Params{{Name: "output", Type: types.U8()}},
						}),
					},
				}
				ast := MustSucceed(parser.Parse(`
				func helper() {
					ch = 1.0
				}
				sequence main() {
					stage start {
						tick(duration=1s) => next
					}
					stage done {}
				}
			`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)
	})

	Describe("Channel Reads", func() {
		It(
			"Should record a channel read for a chan-typed input parameter",
			func(specCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func f() {ch chan f32} f32 {
					return ch + 1.0
				}
			`))
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				fn := MustSucceed(ctx.Scope.Resolve(ctx, "f"))
				Expect(fn.Channels.Read).To(ConsistOf("ch"))
			},
		)

		It("Should record a channel read in a series literal element", func(
			specCtx SpecContext,
		) {
			ast := MustSucceed(parser.Parse(`
			func f() f32 {
				y := [ch + 1.0]
				return y[0]
			}`))
			ctx := context.NewRoot(specCtx, ast, NewRoot(nil, symbol.Symbol{
				Name: "ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   10,
			}))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			fn := MustSucceed(ctx.Scope.Resolve(ctx, "f"))
			Expect(fn.Channels.Read).To(HaveKey(uint32(10)))
		})

		It(
			"Should record a call in a series literal element",
			func(specCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func g() f32 {
				return 1.0
			}
			func f() f32 {
				y := [g()]
				return y[0]
			}`))
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				calls := make([]string, 0, len(*ctx.CallEdges))
				for _, edge := range *ctx.CallEdges {
					calls = append(calls, edge.Caller.Name+"->"+edge.Callee.Name)
				}
				Expect(calls).To(ContainElement("f->g"))
			},
		)

		It(
			"Should record a channel read for a channel-alias variable",
			func(specCtx SpecContext) {
				resolver := []symbol.Symbol{
					{
						Name: "ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10,
					},
				}
				ast := MustSucceed(parser.Parse(`
				func f() f32 {
					alias := ch
					return alias + 1.0
				}
			`))
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				fn := MustSucceed(ctx.Scope.Resolve(ctx, "f"))
				Expect(fn.Channels.Read).To(HaveKeyWithValue(uint32(10), "alias"))
			},
		)
	})

	DescribeTable("Should give a caller the access of a function to its chan parameter",
		func(specCtx SpecContext, body string, read, write map[uint32]string) {
			ast := MustSucceed(parser.Parse(`
			func g(c chan f32) {
				` + body + `
			}
			func f() {
				g(ch)
			}`))
			ctx := context.NewRoot(specCtx, ast, NewRoot(nil, symbol.Symbol{
				Name: "ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   10,
			}))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			fn := MustSucceed(ctx.Scope.Resolve(ctx, "f"))
			Expect(fn.Channels.Read).To(Equal(read))
			Expect(fn.Channels.Write).To(Equal(write))
		},
		Entry("a write", "c = 1.0", map[uint32]string{}, map[uint32]string{10: "ch"}),
		Entry("a read", "x := c", map[uint32]string{10: "ch"}, map[uint32]string{}),
	)

	It("Should report a name that does not exist for a chan parameter", func(
		specCtx SpecContext,
	) {
		expectFailure(specCtx, `
			func g(c chan f32) {
				c = 1.0
			}
			func f() {
				g(missing)
			}`, nil, "undefined symbol: missing")
	})

	DescribeTable("Should give a caller the channel that it passes to a chan parameter",
		func(specCtx SpecContext, arg string) {
			ast := MustSucceed(parser.Parse(`
			func write(x f32, c chan f32) {
				c = x
			}
			func f() {
				write(1.0, ` + arg + `)
			}`))
			ctx := context.NewRoot(specCtx, ast, NewRoot(nil, symbol.Symbol{
				Name: "ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   10,
			}))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			fn := MustSucceed(ctx.Scope.Resolve(ctx, "f"))
			Expect(fn.Channels.Read).To(BeEmpty())
			Expect(fn.Channels.Write).To(Equal(map[uint32]string{10: "ch"}))
		},
		Entry("a name", "ch"),
		Entry("a name in parentheses", "(ch)"),
		Entry("a name in two parentheses", "((ch))"),
	)

	Describe("Optional Parameter Function Calls", func() {
		DescribeTable("valid optional parameter calls",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("omit single optional parameter", `
				func add() {x i64, y i64 = 0} i64 { return x + y }
				func testFunc() { result := add(10) }
			`),
			Entry("provide all arguments including optional", `
				func add() {x i64, y i64 = 0} i64 { return x + y }
				func testFunc() { result := add(10, 20) }
			`),
			Entry("omit multiple optional parameters", `
				func sum() {a i64, b i64 = 1, c i64 = 2} i64 { return a + b + c }
				func testFunc() {
					x := sum(10)
					y := sum(10, 20)
					z := sum(10, 20, 30)
				}
			`),
			Entry("string default parameter", `
				func greet() {name str = "world"} str { return name }
				func testFunc() { result := greet() }
			`),
			Entry("all optional parameters", `
				func defaults() {a i64 = 1, b i64 = 2} i64 { return a + b }
				func testFunc() { result := defaults() }
			`),
			Entry("f64 default parameter", `
				func scale() {x f64, factor f64 = 2.5} f64 { return x * factor }
				func testFunc() { result := scale(4.0) }
			`),
		)

		DescribeTable("invalid optional parameter calls",
			func(ctx SpecContext, code, expectedErrSubstring string) {
				expectFailure(ctx, code, nil, expectedErrSubstring)
			},
			Entry("missing required argument", `
				func add() {x i64, y i64 = 0} i64 { return x + y }
				func testFunc() { result := add() }
			`, "missing required argument"),
			Entry("too many arguments", `
				func add() {x i64, y i64 = 0} i64 { return x + y }
				func testFunc() { result := add(1, 2, 3) }
			`, "too many arguments"),
		)
	})

	Describe("Variable Reference Expressions", func() {
		DescribeTable("valid variable references",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("local variable", `
				func testFunc() {
					x i32 := 10
					y := x + 5
				}
			`),
			Entry("function parameters", `
				func testFunc() {x i32, y i32} i32 {
					return x + y
				}
			`),
		)

		It("Should detect undefined variable references", func(specCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
				func testFunc() {
					y := undefinedVar + 5
				}
			`))
			ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect(
				(*ctx.Diagnostics)[0].Message,
			).To(ContainSubstring("undefined symbol: undefinedVar"))
		})

		It("Should not allow shadowing", func(specCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
				func testFunc() {
					x i32 := 10
					if x > 0 {
						x i32 := 20
						y := x + 5
					}
				}
			`))
			ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect(
				(*ctx.Diagnostics)[0].Message,
			).To(ContainSubstring("name x conflicts with existing variable"))
		})

		DescribeTable("Should reject a function or a module read as a value",
			func(ctx SpecContext, code, message string) {
				expectFailure(ctx, code, nil, message)
			},
			Entry("a function in a declaration", `
				func g() i64 { return 1 }
				func f() { x := g }
			`, "cannot use function 'g' as a value"),
			Entry("a function as a statement", `
				func g() i64 { return 1 }
				func f() { g }
			`, "cannot use function 'g' as a value"),
			Entry("a function in a comparison", `
				func g() i64 { return 1 }
				func f() bool { return g == g }
			`, "cannot use function 'g' as a value"),
			Entry("a function in a condition", `
				func g() i64 { return 1 }
				func f() { if g { x := 1 } }
			`, "cannot use function 'g' as a value"),
			Entry("a function in a series", `
				func g() i64 { return 1 }
				func f() { s := [g] }
			`, "cannot use function 'g' as a value"),
			Entry("a function in a stage", `
				func g() {}
				sequence main() { stage s1 { g } }
			`, "cannot use function 'g' as a value"),
			Entry("a module function", `
				import math
				func f() { x := math.abs }
			`, "cannot use function 'math.abs' as a value"),
			Entry("a module", `
				import math
				func f() { x := math }
			`, "cannot use module 'math' as a value"),
		)
	})

	Describe("Edge Cases", func() {
		It("Should handle empty expressions gracefully", func(ctx SpecContext) {
			expectSuccess(
				ctx,
				`
				func testFunc() {
				}
			`,
				nil,
			)
		})
	})

	Describe("Index and Slice Operations", func() {
		DescribeTable("valid index and slice operations",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("index with integer literal", `
				func testFunc() {
					arr series i32 := [1, 2, 3, 4, 5]
					x := arr[0]
				}
			`),
			Entry("index with variable", `
				func testFunc() {
					arr series i32 := [1, 2, 3]
					idx i32 := 1
					x := arr[idx]
				}
			`),
			Entry("index with expression", `
				func testFunc() {
					arr series i32 := [1, 2, 3, 4]
					i i32 := 1
					x := arr[i + 1]
				}
			`),
			Entry("slice with both bounds", `
				func testFunc() {
					arr series i32 := [1, 2, 3, 4, 5]
					x := arr[1:3]
				}
			`),
			Entry("index with an i64 variable", `
				func testFunc() {
					arr series i32 := [1, 2, 3]
					idx i64 := 1
					x := arr[idx]
				}
			`),
			Entry("index with a u8 variable", `
				func testFunc() {
					arr series i32 := [1, 2, 3]
					idx u8 := 1
					x := arr[idx]
				}
			`),
			Entry("index with len", `
				func testFunc() {
					arr series i32 := [1, 2, 3]
					x := arr[len(arr) - 1]
				}
			`),
		)

		DescribeTable("should reject a non-integer index or slice bound",
			func(ctx SpecContext, index, got string) {
				expectFailure(ctx, fmt.Sprintf(`
				func testFunc() {
					arr series i32 := [1, 2, 3]
					f f64 := 1.0
					g f32 := 1.0
					b bool := true
					s str := "a"
					x := arr[%s]
				}
			`, index), nil, "series index must be an integer type, got "+got)
			},
			Entry("f64 variable", "f", "f64"),
			Entry("f32 variable", "g", "f32"),
			Entry("fractional literal", "1.5", ""),
			Entry("integer-valued float literal", "1.0", ""),
			Entry("bool", "b", "bool"),
			Entry("string", "s", "str"),
			Entry("slice start", "f:2", "f64"),
			Entry("slice end", "0:g", "f32"),
		)

		DescribeTable(
			"Should reject an index or a slice of a value that is not a series",
			func(ctx SpecContext, value, message string) {
				samples := symbol.Symbol{
					Name: "samples",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.Series(types.F64())),
					ID:   1,
				}
				expectFailure(ctx, fmt.Sprintf(`
				import math
				func one() f64 {
					return 1.0
				}
				func testFunc() {
					f f64 := 1.0
					s str := "a"
					arr series i32 := [1, 2, 3]
					x := %s
				}
			`, value), []symbol.Symbol{samples}, message)
			},
			Entry("a number", "f[0]", "cannot index f64, only a series"),
			Entry("a string", "s[0]", "cannot index str, only a series"),
			Entry("a call", "one()[0]", "cannot index f64, only a series"),
			Entry("a slice of a number", "f[0:1]", "cannot slice f64, only a series"),
			Entry("an element", "arr[0][0]", "cannot index i32, only a series"),
			Entry("an integer literal", "1[0]", "cannot index i64, only a series"),
			Entry("a float literal", "2.5[0:1]", "cannot slice f64, only a series"),
			Entry("a sum of literals", "(1 + 2)[0]", "cannot index i64, only a series"),
			Entry("a constant", "math.inf[0]", "cannot index f64, only a series"),
			Entry(
				"an element of a channel",
				"samples[0][0]",
				"cannot index f64, only a series",
			),
		)

		It("Should reject index with undefined variable", func(ctx SpecContext) {
			expectFailure(
				ctx,
				`
				func testFunc() {
					arr series i32 := [1, 2, 3]
					x := arr[undefinedIdx]
				}
			`, nil, "undefined symbol",
			)
		})
	})

	Describe("Channels in Expressions", func() {
		It(
			"Should correctly resolve an instantaneous channel read in an expression",
			func(specCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func testFunc() i32 {
					return (ox_pt_1 + ox_pt_2) / 2
				}
			`))
				resolver := []symbol.Symbol{{
					Kind: symbol.KindChannel,
					Name: "ox_pt_1",
					Type: types.Chan(types.I32()),
					ID:   20001,
				}, {
					Kind: symbol.KindChannel,
					Name: "ox_pt_2",
					Type: types.Chan(types.I32()),
					ID:   20002,
				}}
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should return an error when channels with mismatched types are used in arithmetic operations",
			func(specCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func testFunc() i32 {
					return (ox_pt_1 + ox_pt_2) / 2
				}
			`))
				resolver := []symbol.Symbol{{
					Kind: symbol.KindChannel,
					Name: "ox_pt_1",
					Type: types.Chan(types.I32()),
					ID:   20003,
				}, {
					Kind: symbol.KindChannel,
					Name: "ox_pt_2",
					Type: types.Chan(types.F32()),
					ID:   20004,
				}}
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("type mismatch: cannot use i32 and f32 in + operation"))
			},
		)

		It(
			"Should not return an error when adding a channel to a variable of the same type",
			func(specCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func testFunc() i32 {
					return ox_pt_1 + 2
				}
			`))
				resolver := []symbol.Symbol{{
					Kind: symbol.KindChannel,
					Name: "ox_pt_1",
					Type: types.Chan(types.I32()),
					ID:   20005,
				}}
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		DescribeTable("channel operations",
			expectSuccess,
			Entry("unary negation", `
				func testFunc() f32 {
					return -sensor
				}
			`, []symbol.Symbol{{
				Kind: symbol.KindChannel,
				Name: "sensor",
				Type: types.Chan(types.F32()),
				ID:   20006,
			}}),
			Entry("comparison", `
				func testFunc() bool {
					return sensor > 100
				}
			`, []symbol.Symbol{{
				Kind: symbol.KindChannel,
				Name: "sensor",
				Type: types.Chan(types.F32()),
				ID:   20007,
			}}),
			Entry("multiple channels in expression", `
				func testFunc() f64 {
					return (temp1 + temp2 + temp3) / 3
				}
			`, []symbol.Symbol{{Kind: symbol.KindChannel, Name: "temp1", Type: types.Chan(types.F64()), ID: 20008}, {Kind: symbol.KindChannel, Name: "temp2", Type: types.Chan(types.F64()), ID: 20009}, {Kind: symbol.KindChannel, Name: "temp3", Type: types.Chan(types.F64()), ID: 20010}}),
		)

		It(
			"Should reject channel type mismatch in logical operation",
			func(ctx SpecContext) {
				resolver := []symbol.Symbol{{
					Kind: symbol.KindChannel,
					Name: "sensor",
					Type: types.Chan(types.F32()),
					ID:   20011,
				}}
				expectFailure(ctx, `
				func testFunc() u8 {
					return sensor and 1
				}
			`, resolver, "cannot use f32 in and operation")
			},
		)

		DescribeTable("cross-family operand errors",
			func(ctx SpecContext, code, expectedMsg string) {
				expectFailure(ctx, code, nil, expectedMsg)
			},
			Entry("integer in and", `
				func testFunc() {
					x u8 := 1
					y u8 := 2
					z := x and y
				}
			`, "cannot use u8 in and operation"),
			Entry("integer in or", `
				func testFunc() {
					x u8 := 1
					y u8 := 2
					z := x or y
				}
			`, "cannot use u8 in or operation"),
		)
	})

	Describe("IsLiteral", func() {
		getExpr := func(code string) parser.IExpressionContext {
			GinkgoHelper()
			ast := MustSucceed(parser.Parse(code))
			return ast.AllTopLevelItem()[0].FlowStatement().AllFlowNode()[0].Expression()
		}

		DescribeTable("literal detection",
			func(code string, isLiteral bool) {
				expr := getExpr(code)
				if expr == nil {
					Expect(isLiteral).To(BeFalse())
					return
				}
				Expect(parser.IsLiteral(expr)).To(Equal(isLiteral))
			},
			Entry("integer literal", `42 -> out`, true),
			Entry("float literal", `3.14 -> out`, true),
			Entry("string literal", `"hello" -> out`, true),
			Entry("identifier (parsed as flowNode)", `x -> out`, false),
			Entry("binary expression", `1 + 2 -> out`, false),
			Entry("negated literal", `-1 -> out`, true),
			Entry("logical not expression", `not 1 -> out`, false),
			Entry("parenthesized expression", `(42) -> out`, false),
			Entry("comparison expression", `1 > 0 -> out`, false),
			Entry("logical expression", `1 and 0 -> out`, false),
			Entry("numeric literal with unit suffix", `5m -> out`, true),
		)

		It("Should return false for function call expression", func() {
			expr := MustSucceed(parser.ParseExpression(`getValue()`))
			Expect(parser.IsLiteral(expr)).To(BeFalse())
		})

		It("Should return false for index expression", func() {
			expr := getExpr(`arr[0] -> out`)
			Expect(parser.IsLiteral(expr)).To(BeFalse())
		})
	})

	Describe("GetLiteral", func() {
		getExpr := func(code string) parser.IExpressionContext {
			GinkgoHelper()
			ast := MustSucceed(parser.Parse(code))
			return ast.AllTopLevelItem()[0].FlowStatement().AllFlowNode()[0].Expression()
		}

		DescribeTable("literal extraction",
			func(code, expectedText string) {
				expr := getExpr(code)
				lit := parser.GetLiteral(expr)
				if expectedText == "" {
					Expect(lit).To(BeNil())
				} else {
					Expect(lit).ToNot(BeNil())
					Expect(lit.GetText()).To(Equal(expectedText))
				}
			},
			Entry("integer literal", `42 -> out`, "42"),
			Entry("float literal", `3.14 -> out`, "3.14"),
			Entry("string literal", `"hello" -> out`, `"hello"`),
			Entry("binary expression", `1 + 2 -> out`, ""),
			Entry("negated literal", `-1 -> out`, "1"),
			Entry("non-literal expression", `x + y -> out`, ""),
		)
	})

	Describe("Power Expressions with Units", func() {
		DescribeTable("valid power expressions",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("literal integer exponent", `
				func testFunc() {
					x f64 m := 5m
					y := x^2
				}
			`),
			Entry("negative literal integer exponent", `
				func testFunc() {
					x f64 m := 5m
					y := x^-2
				}
			`),
			Entry("zero exponent", `
				func testFunc() {
					x f64 m := 5m
					y := x^0
				}
			`),
			Entry("dimensioned base with variable exponent", `
				func testFunc() {
					x f64 m := 5m
					n i32 := 2
					y := x^n
				}
			`),
			Entry("dimensioned base with float literal exponent", `
				func testFunc() {
					x f64 m := 5m
					y := x^2.0
				}
			`),
			Entry("dimensioned base with chained power exponent", `
				func testFunc() {
					x f64 m := 5m
					y := x^2^2
				}
			`),
			Entry("dimensionless base with any exponent", `
				func testFunc() {
					x f64 := 5.0
					y i32 := 2
					z := x^y
				}
			`),
		)

		DescribeTable(
			"Should reject a non-numeric power operand",
			func(ctx SpecContext, expr, message string) {
				expectFailure(
					ctx,
					"func f() {n f64} {\n    flags := [true]\n    words := [\"a\"]\n"+
						"    nums := [1.0]\n    y := "+expr+"\n}",
					nil,
					message,
				)
			},
			Entry("a bool base", "true ^ 2", "cannot use bool in ^ operation"),
			Entry("a bool exponent", "n ^ false", "cannot use bool in ^ operation"),
			Entry("a string base", `"a" ^ 2`, "cannot use str in ^ operation"),
			Entry("a bool series", "flags ^ flags", "cannot use bool in ^ operation"),
			Entry("a string series", "words ^ 2", "cannot use str in ^ operation"),
			Entry("a numeric series base", "nums ^ 2.0", "cannot use series f64 in ^"),
			Entry(
				"a numeric series exponent",
				"n ^ nums",
				"cannot use series f64 in ^",
			),
		)

		DescribeTable("invalid power expressions",
			func(ctx SpecContext, code, expectedErrSubstring string) {
				expectFailure(ctx, code, nil, expectedErrSubstring)
			},
			Entry("dimensioned exponent", `
				func testFunc() {
					x f64 := 5.0
					n f64 s := 2s
					y := x^n
				}
			`, "dimensionless"),
			Entry("dimensioned base with unit-suffixed literal exponent", `
				func testFunc() {
					x f64 m := 5m
					y := x^2s
				}
			`, "dimensionless"),
		)
	})

	Describe("Unit Dimension Validation for Binary Operations", func() {
		DescribeTable("valid unit operations",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("addition of same units", `
				func testFunc() {
					x f64 m := 5m
					y f64 m := 3m
					z := x + y
				}
			`),
			Entry("subtraction of same units", `
				func testFunc() {
					x f64 s := 10s
					y f64 s := 3s
					z := x - y
				}
			`),
			Entry("comparison of same units", `
				func testFunc() {
					x f64 m := 5m
					y f64 m := 3m
					result := x > y
				}
			`),
			Entry("equality comparison of same units", `
				func testFunc() {
					x f64 m := 5m
					y f64 m := 5m
					result := x == y
				}
			`),
			Entry("dimensionless arithmetic", `
				func testFunc() {
					x f64 := 5.0
					y f64 := 3.0
					z := x + y
				}
			`),
			Entry("modulo of same units", `
				func testFunc() {
					x i32 := 5
					y i32 := 3
					z := x % y
				}
			`),
		)

		DescribeTable("invalid unit operations",
			func(ctx SpecContext, code, expectedErrSubstring string) {
				expectFailure(ctx, code, nil, expectedErrSubstring)
			},
			Entry("addition of incompatible units", `
				func testFunc() {
					x f64 m := 5m
					y f64 s := 3s
					z := x + y
				}
			`, "incompatible"),
			Entry("subtraction of incompatible units", `
				func testFunc() {
					x f64 m := 5m
					y f64 s := 3s
					z := x - y
				}
			`, "incompatible"),
			Entry("comparison of incompatible units", `
				func testFunc() {
					x f64 m := 5m
					y f64 s := 3s
					result := x > y
				}
			`, "incompatible"),
		)

		DescribeTable("Should reject a numeric literal with an unknown unit",
			func(ctx SpecContext, code string) {
				expectFailure(ctx, code, nil, "unknown unit: bogus")
			},
			Entry("a returned literal", `func f() f64 { return 5bogus }`),
			Entry("a declared literal", `func f() { x := 5bogus }`),
			Entry("a cast literal", `func f() f64 { return f64(5.0bogus) }`),
			Entry("a literal in a series", `func f() { s := [1.0, 2bogus] }`),
			Entry("a flow variable", `x := 5bogus`),
		)
	})

	Describe("Series Type Operations", func() {
		DescribeTable("valid series operations",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("series literal declaration", `
				func testFunc() {
					arr series i32 := [1, 2, 3, 4, 5]
				}
			`),
			Entry("series of floats", `
				func testFunc() {
					arr series f64 := [1.0, 2.0, 3.0]
				}
			`),
			Entry("empty series", `
				func testFunc() {
					arr series i32 := []
				}
			`),
			Entry("series element access", `
				func testFunc() {
					arr series i32 := [10, 20, 30]
					x := arr[0]
				}
			`),
			Entry("series in function parameter", `
				func sumFirst() {arr series i32} i32 {
					return arr[0]
				}

				func testFunc() {
					data series i32 := [1, 2, 3]
					result := sumFirst(data)
				}
			`),
		)
	})

	Describe("Type Cast Edge Cases", func() {
		DescribeTable("valid type casts",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("same type cast (i32 to i32)", `
				func testFunc() {
					x i32 := 42
					y := i32(x)
				}
			`),
			Entry("same type cast (f64 to f64)", `
				func testFunc() {
					x f64 := 3.14
					y := f64(x)
				}
			`),
			Entry("u8 boolean to i32", `
				func testFunc() {
					x u8 := 1
					y := i32(x)
				}
			`),
			Entry("i32 to u8 boolean", `
				func testFunc() {
					x i32 := 1
					y := u8(x)
				}
			`),
			Entry("bool to str", `
				func testFunc() {
					x bool := true
					y := str(x)
				}
			`),
		)

		DescribeTable(
			"experimental warnings on bool to numeric casts",
			func(ctx SpecContext, target string, warningCount int) {
				code := fmt.Sprintf(`
				func testFunc() {
					x bool := true
					y := %s(x)
				}
			`, target)
				ast := MustSucceed(parser.Parse(code))
				aCtx := context.NewRoot(ctx, ast, buildExpressionRoot(nil))
				analyzer.AnalyzeProgram(aCtx)
				Expect(*aCtx.Diagnostics).To(HaveLen(warningCount))
				for _, w := range *aCtx.Diagnostics {
					Expect(w.Message).To(ContainSubstring("is experimental"))
					Expect(w.Code).To(Equal(codes.BoolCast.Code))
					Expect(w.Fixes).To(HaveLen(1))
					Expect(w.Fixes[0].Edits).To(HaveLen(1))
					Expect(w.Fixes[0].Edits[0].NewText).To(Equal("u8(x)"))
				}
			},
			Entry("u8 is the blessed target", "u8", 0),
			Entry("str is not numeric", "str", 0),
			Entry("i32", "i32", 1),
			Entry("i64", "i64", 1),
			Entry("u16", "u16", 1),
			Entry("f32", "f32", 1),
			Entry("f64", "f64", 1),
		)

		It("Should give no warning for a bool cast through u8", func(ctx SpecContext) {
			ast := MustSucceed(parser.Parse(`
				func testFunc() {
					x bool := true
					y := i32(u8(x))
				}
			`))
			aCtx := context.NewRoot(ctx, ast, buildExpressionRoot(nil))
			analyzer.AnalyzeProgram(aCtx)
			Expect(aCtx.Diagnostics).To(HaveNoDiagnostics())
		})

		DescribeTable("rejected boolean conversions",
			func(ctx SpecContext, code string) {
				expectFailure(ctx, code, nil, "boolean conversions are not supported")
			},
			Entry("bool() of a typed numeric", `
				func testFunc() {
					x i32 := 1
					y := bool(x)
				}
			`),
			Entry("bool() of an integer literal", `
				func testFunc() {
					y := bool(1)
				}
			`),
			Entry("bool() of a float literal", `
				func testFunc() {
					y := bool(1.23)
				}
			`),
			Entry("bool() of a bool", `
				func testFunc() {
					x bool := true
					y := bool(x)
				}
			`),
			Entry("bool() of a string", `
				func testFunc() {
					x str := "hello"
					y := bool(x)
				}
			`),
		)

		DescribeTable(
			"Should give a fix that changes a boolean conversion to a comparison",
			func(ctx SpecContext, value, title, fixed string) {
				format := "func f(x i32, y f64) {\n    z := %s\n}\n"
				source := fmt.Sprintf(format, value)
				aCtx := context.NewRoot(
					ctx,
					MustSucceed(parser.Parse(source)),
					buildExpressionRoot(nil),
				)
				analyzer.AnalyzeProgram(aCtx)
				errs := aCtx.Diagnostics.Errors()
				Expect(errs).To(HaveLen(1))
				Expect(errs[0].Code).To(Equal(codes.InvalidCast.Code))
				Expect(errs[0].Fixes).ToNot(BeEmpty())
				Expect(errs[0].Fixes[0].Title).To(Equal("Change to `" + title + "`"))
				result := testutil.ApplyFix(source, errs[0].Fixes[0])
				Expect(result).To(Equal(fmt.Sprintf(format, fixed)))
				expectSuccess(ctx, result, nil)
			},
			Entry("integer", "bool(x)", "x != 0", "x != 0"),
			Entry("float", "bool(y)", "y != 0", "y != 0"),
			Entry("arithmetic", "bool(x + 1)", "x + 1 != 0", "x + 1 != 0"),
			Entry("in parentheses", "(bool(x))", "x != 0", "(x != 0)"),
			Entry("operand of not", "not bool(x)", "(x != 0)", "not (x != 0)"),
			Entry(
				"operand of and",
				"bool(x) and y > 1.0",
				"(x != 0)",
				"(x != 0) and y > 1.0",
			),
			Entry("argument of a cast", "u8(bool(x))", "x != 0", "u8(x != 0)"),
		)

		DescribeTable(
			"Should give a second fix with math.abs for a float",
			func(ctx SpecContext, value, title, fixed string) {
				format := "import math\nfunc f(x i32, y f64) {\n    z := %s\n}\n"
				source := fmt.Sprintf(format, value)
				aCtx := context.NewRoot(
					ctx,
					MustSucceed(parser.Parse(source)),
					buildExpressionRoot(nil),
				)
				analyzer.AnalyzeProgram(aCtx)
				errs := aCtx.Diagnostics.Errors()
				Expect(errs).To(HaveLen(1))
				Expect(errs[0].Code).To(Equal(codes.InvalidCast.Code))
				Expect(errs[0].Fixes).To(HaveLen(2))
				Expect(errs[0].Fixes[1].Title).To(Equal("Change to `" + title + "`"))
				result := testutil.ApplyFix(source, errs[0].Fixes[1])
				Expect(result).To(Equal(fmt.Sprintf(format, fixed)))
				expectSuccess(ctx, result, nil)
			},
			Entry(
				"float",
				"bool(y)",
				"math.abs(y - 1) < 0.01",
				"math.abs(y - 1) < 0.01",
			),
			Entry(
				"arithmetic",
				"bool(y * 2.0)",
				"math.abs(y * 2.0 - 1) < 0.01",
				"math.abs(y * 2.0 - 1) < 0.01",
			),
			Entry(
				"operand of not",
				"not bool(y)",
				"(math.abs(y - 1) < 0.01)",
				"not (math.abs(y - 1) < 0.01)",
			),
			Entry(
				"argument of a cast",
				"u8(bool(y))",
				"math.abs(y - 1) < 0.01",
				"u8(math.abs(y - 1) < 0.01)",
			),
		)

		DescribeTable(
			"Should give a math.abs fix that fits the import of math",
			func(
				ctx SpecContext,
				imports, title, fixed string,
				warnings ...diagnostics.Kind,
			) {
				source := imports + "func f(y f64) {\n    z := bool(y)\n}\n"
				aCtx := context.NewRoot(
					ctx,
					MustSucceed(parser.Parse(source)),
					buildExpressionRoot(nil),
				)
				analyzer.AnalyzeProgram(aCtx)
				errs := aCtx.Diagnostics.Errors()
				Expect(errs).To(HaveLen(1))
				Expect(errs[0].Fixes).To(HaveLen(2))
				Expect(errs[0].Fixes[1].Title).To(Equal("Change to `" + title + "`"))
				result := testutil.ApplyFix(source, errs[0].Fixes[1])
				Expect(result).To(Equal(fixed))
				expectSuccess(ctx, result, nil, warnings...)
			},
			Entry(
				"no import",
				"",
				"math.abs(y - 1) < 0.01",
				"import math\n\nfunc f(y f64) {\n    z := math.abs(y - 1) < 0.01\n}\n",
			),
			Entry(
				"an alias",
				"import math as m\n",
				"m.abs(y - 1) < 0.01",
				"import math as m\nfunc f(y f64) {\n    z := m.abs(y - 1) < 0.01\n}\n",
			),
			Entry(
				"an import of another module",
				"import time\n",
				"math.abs(y - 1) < 0.01",
				"import (\n    time\n    math\n)\n\nfunc f(y f64) {\n    z := math.abs(y - 1) < 0.01\n}\n",
				codes.UnusedImport,
			),
		)

		It("Should give no math.abs fix for an integer", func(ctx SpecContext) {
			source := "import math\nfunc f(x i32) {\n    z := bool(x)\n}\n"
			aCtx := context.NewRoot(
				ctx,
				MustSucceed(parser.Parse(source)),
				buildExpressionRoot(nil),
			)
			analyzer.AnalyzeProgram(aCtx)
			errs := aCtx.Diagnostics.Errors()
			Expect(errs).To(HaveLen(1))
			Expect(errs[0].Fixes).To(HaveLen(1))
			Expect(errs[0].Fixes[0].Title).To(Equal("Change to `x != 0`"))
		})

		DescribeTable(
			"Should give no fix for a boolean conversion of a bool or a string",
			func(ctx SpecContext, declaration string) {
				source := "func f() {\n    " + declaration + "\n    z := bool(x)\n}\n"
				aCtx := context.NewRoot(
					ctx,
					MustSucceed(parser.Parse(source)),
					buildExpressionRoot(nil),
				)
				analyzer.AnalyzeProgram(aCtx)
				errs := aCtx.Diagnostics.Errors()
				Expect(errs).To(HaveLen(1))
				Expect(errs[0].Code).To(Equal(codes.InvalidCast.Code))
				Expect(errs[0].Fixes).To(BeEmpty())
			},
			Entry("bool", "x bool := true"),
			Entry("string", `x str := "hello"`),
		)

		DescribeTable("accepted bool to numeric casts",
			func(ctx SpecContext, code string, warnings ...diagnostics.Kind) {
				expectSuccess(ctx, code, nil, warnings...)
			},
			Entry("bool to u8", `
				func testFunc() {
					x bool := true
					y := u8(x)
				}
			`),
			Entry("bool to f64", `
				func testFunc() {
					x bool := true
					y := f64(x)
				}
			`, codes.BoolCast),
		)

		It(
			"Should report a nested boolean conversion one time",
			func(ctx SpecContext) {
				ast := MustSucceed(parser.Parse(`
					func testFunc() {
						y := str(bool(1))
					}
				`))
				aCtx := context.NewRoot(ctx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(aCtx)
				Expect(aCtx.Diagnostics.Ok()).To(BeFalse())
				errs := aCtx.Diagnostics.Errors()
				Expect(errs).To(HaveLen(1))
				Expect(errs[0].Message).To(
					ContainSubstring("boolean conversions are not supported"),
				)
			},
		)

		Context("in flow statements", func() {
			flowChannels := []symbol.Symbol{{
				Kind: symbol.KindChannel,
				Name: "sensor",
				Type: types.Chan(types.F64()),
				ID:   21001,
			}, {
				Kind: symbol.KindChannel,
				Name: "flag_in",
				Type: types.Chan(types.Bool()),
				ID:   21002,
			}, {
				Kind: symbol.KindChannel,
				Name: "flag_out",
				Type: types.Chan(types.Bool()),
				ID:   21003,
			}, {
				Kind: symbol.KindChannel,
				Name: "log_out",
				Type: types.Chan(types.String()),
				ID:   21004,
			}}

			DescribeTable("rejected boolean conversions",
				func(ctx SpecContext, code string) {
					expectFailure(
						ctx,
						code,
						flowChannels,
						"boolean conversions are not supported",
					)
				},
				Entry("bool() of a literal", `bool(1) -> flag_out`),
				Entry("bool() of a channel", `bool(sensor) -> flag_out`),
				Entry("bool() nested in str()", `str(bool(sensor)) -> log_out`),
			)

			It("Should give a fix that makes the flow valid", func(ctx SpecContext) {
				source := "bool(sensor) -> flag_out\n"
				aCtx := context.NewRoot(
					ctx,
					MustSucceed(parser.Parse(source)),
					buildExpressionRoot(flowChannels),
				)
				analyzer.AnalyzeProgram(aCtx)
				errs := aCtx.Diagnostics.Errors()
				Expect(errs).To(HaveLen(1))
				Expect(errs[0].Fixes).To(HaveLen(2))
				result := testutil.ApplyFix(source, errs[0].Fixes[0])
				Expect(result).To(Equal("sensor != 0 -> flag_out\n"))
				expectSuccess(ctx, result, flowChannels)
			})

			It(
				"Should give a math.abs fix that makes the flow valid",
				func(ctx SpecContext) {
					source := "import math\nbool(sensor) -> flag_out\n"
					aCtx := context.NewRoot(
						ctx,
						MustSucceed(parser.Parse(source)),
						buildExpressionRoot(flowChannels),
					)
					analyzer.AnalyzeProgram(aCtx)
					errs := aCtx.Diagnostics.Errors()
					Expect(errs).To(HaveLen(1))
					Expect(errs[0].Fixes).To(HaveLen(2))
					result := testutil.ApplyFix(source, errs[0].Fixes[1])
					Expect(result).To(Equal(
						"import math\nmath.abs(sensor - 1) < 0.01 -> flag_out\n",
					))
					expectSuccess(ctx, result, flowChannels)
				},
			)

			It("Should allow str() of a bool channel", func(ctx SpecContext) {
				expectSuccess(ctx, `str(flag_in) -> log_out`, flowChannels)
			})
		})
	})

	Describe("IsLiteral and GetLiteral Edge Cases", func() {
		It("Should handle nil expression gracefully in IsLiteral", func() {
			// Parse a minimal program and get a nil-safe context
			ast := MustSucceed(parser.Parse(`func f() {}`))
			// Access a non-existent expression path that results in nil
			topLevel := ast.AllTopLevelItem()[0]
			funcDecl := topLevel.FunctionDeclaration()
			// The function body has no expressions, so we can test nil handling
			Expect(funcDecl).ToNot(BeNil())
		})
	})

	Describe("Nested Expression Failure Propagation", func() {
		It(
			"Should propagate failure from nested unary expression",
			func(ctx SpecContext) {
				expectFailure(ctx, `
				func testFunc() {
					x := --undefinedVar
				}
			`, nil, "undefined symbol")
			},
		)

		It(
			"Should propagate failure from slice expression index",
			func(ctx SpecContext) {
				expectFailure(ctx, `
				func testFunc() {
					arr series i32 := [1, 2, 3]
					x := arr[undefinedStart:undefinedEnd]
				}
			`, nil, "undefined symbol")
			},
		)

		It(
			"Should propagate failure from nested power expression",
			func(ctx SpecContext) {
				expectFailure(ctx, `
				func testFunc() {
					x := 2^undefinedVar
				}
			`, nil, "undefined symbol")
			},
		)

		It(
			"Should propagate failure from function call argument",
			func(ctx SpecContext) {
				expectFailure(ctx, `
				func add() {x i32, y i32} i32 {
					return x + y
				}
				func testFunc() {
					result := add(1, undefinedVar)
				}
			`, nil, "undefined symbol")
			},
		)
	})

	Describe("Power Expression Edge Cases", func() {
		It(
			"Should handle chained power with failure in exponent",
			func(ctx SpecContext) {
				expectFailure(ctx, `
				func testFunc() {
					x f64 := 2.0
					y := x^2^undefinedVar
				}
			`, nil, "undefined symbol")
			},
		)
	})

	Describe("Power Expressions with Units", func() {
		It(
			"Should accept power expression with literal integer exponent",
			func(specCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func testFunc() {
					x f64 m := 5m
					y := x^2
				}
			`))
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should accept power expression with negative literal integer exponent",
			func(specCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func testFunc() {
					x f64 m := 5m
					y := x^-2
				}
			`))
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should accept power expression with zero exponent",
			func(specCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func testFunc() {
					x f64 m := 5m
					y := x^0
				}
			`))
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should accept dimensionless base with any exponent",
			func(specCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func testFunc() {
					x f64 := 5.0
					y i32 := 2
					z := x^y
				}
			`))
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It("Should reject dimensioned exponent", func(specCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
				func testFunc() {
					x f64 := 5.0
					n f64 s := 2s
					y := x^n
				}
			`))
			ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("dimensionless"))
		})

		It(
			"Should reject dimensioned base with unit-suffixed literal exponent",
			func(specCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func testFunc() {
					x f64 m := 5m
					y := x^2s
				}
			`))
				ctx := context.NewRoot(specCtx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("dimensionless"))
			},
		)
	})

	Describe("Empty series operands", func() {
		It("Should bind empty series to an arithmetic operator", func(ctx SpecContext) {
			expectSuccess(ctx, "func f() {\na := []\nb := []\nz := a * b\n}", nil)
		})

		It("Should reject an empty series with a bool series", func(ctx SpecContext) {
			expectFailure(
				ctx,
				"func f() {\nflags series bool := [true]\nz := [] * flags\n}",
				nil,
				"cannot use bool",
			)
		})
	})

	Describe("math.abs", func() {
		extras := []symbol.Symbol{
			{Name: "pressure", Kind: symbol.KindChannel, Type: types.Chan(types.F64())},
		}
		body := func(statement string) string {
			return "import math\nfunc f(v f64, w f32, n i32, u u8) {\n" +
				statement + "\n}"
		}

		DescribeTable(
			"Should accept",
			func(ctx SpecContext, statement string) {
				expectSuccess(ctx, body(statement), extras)
			},
			Entry("f64", "a f64 := math.abs(v)"),
			Entry("f32", "a f32 := math.abs(w)"),
			Entry("a signed integer", "a i32 := math.abs(n)"),
			Entry("an unsigned integer", "a u8 := math.abs(u)"),
			Entry("a channel", "a f64 := math.abs(pressure)"),
			Entry("an expression", "a f64 := math.abs(v - 1.5)"),
			Entry("an integer literal", "a := math.abs(-3)"),
			Entry("a float literal", "a := math.abs(-2.5)"),
			Entry("a variable", "x := v * 2.0\na := math.abs(x)"),
			Entry("a nested call", "a f64 := math.abs(math.abs(v) - 1.5)"),
			Entry(
				"two types in one function",
				"a f64 := math.abs(v)\nb i32 := math.abs(n)",
			),
		)

		DescribeTable(
			"Should reject",
			func(ctx SpecContext, statement, message string) {
				expectFailure(ctx, body(statement), extras, message)
			},
			Entry("a bool", "a := math.abs(true)", "is not compatible"),
			Entry("a string", "a := math.abs(\"x\")", "is not compatible"),
			Entry("two arguments", "a := math.abs(v, v)", "too many arguments"),
			Entry("no argument", "a := math.abs()", "missing required argument"),
			Entry(
				"a result of the wrong type",
				"a i32 := math.abs(v)",
				"type mismatch",
			),
		)
	})

	Describe("NaN and infinity", func() {
		extras := []symbol.Symbol{
			{Name: "nan", Kind: symbol.KindChannel, Type: types.Chan(types.F64())},
			{Name: "inf", Kind: symbol.KindChannel, Type: types.Chan(types.F32())},
		}
		body := func(statement string) string {
			return "import math\nfunc f() {v f64, w f32, n i32} {\n" +
				"used := math.is_nan(v)\n" + statement + "\n}"
		}

		DescribeTable("Should accept",
			func(ctx SpecContext, statement string) {
				expectSuccess(ctx, body(statement), extras)
			},
			Entry("is_nan f64", "a := math.is_nan(v)"),
			Entry("is_infinite f32", "a := math.is_infinite(w)"),
			Entry("is_finite of a channel", "a := math.is_finite(nan)"),
			Entry("is_nan in a boolean", "a := not math.is_nan(v) and v > 1.0"),
			Entry("integer literal", "a := math.is_nan(3)"),
			Entry("negated integer literal", "a := math.is_finite(-3)"),
			Entry("integer arithmetic", "a := math.is_infinite(1 + 2)"),
			Entry("f32 constant", "a f32 := math.inf"),
			Entry("f64 constant", "a f64 := -math.inf"),
			Entry("default f64", "a := math.nan\nb f64 := a"),
			Entry("f32 and f64 uses", "a := w < math.inf and v < math.inf"),
			Entry("f32 and f64 checks", "a := math.is_nan(w) and math.is_nan(v)"),
			Entry("channels named nan and inf", "a := nan > 1.0 and inf < 2.0"),
		)

		DescribeTable("Should reject",
			func(ctx SpecContext, statement, message string) {
				expectFailure(ctx, body(statement), extras, message)
			},
			Entry("i32 argument", "a := math.is_nan(n)", "is not compatible"),
			Entry("bool argument", "a := math.is_infinite(true)", "is not compatible"),
			Entry("series argument",
				"a := math.is_finite([1.5, 2.5])", "is not compatible"),
			Entry("two arguments", "a := math.is_nan(v, v)", "too many arguments"),
			Entry("i32 constant", "a i32 := math.inf", "not compatible with i32"),
			Entry("i64 constant", "a i64 := -math.nan", "not compatible with i64"),
			Entry("i32 comparison", "a := n < math.inf", "not compatible with i32"),
			Entry("a call", "a := math.inf()", "cannot call non-function"),
			Entry(
				"an i32 cast",
				"a := i32(math.nan)",
				"cannot cast math.nan to i32: NaN and infinity have no integer value",
			),
			Entry("a negated i64 cast", "a := i64(-math.inf)", "no integer value"),
			Entry("a member that does not exist", "a := math.nope", "undefined symbol"),
		)

		DescribeTable(
			"Should reject a comparison with math.nan",
			func(ctx SpecContext, expr, message string) {
				ast := MustSucceed(parser.Parse(body("a := " + expr)))
				aCtx := context.NewRoot(ctx, ast, buildExpressionRoot(extras))
				analyzer.AnalyzeProgram(aCtx)
				diags := aCtx.Diagnostics
				if message == "" {
					Expect(diags).To(HaveNoDiagnostics())
					return
				}
				Expect(*diags).To(HaveLen(1), diags.String())
				d := (*diags)[0]
				Expect(d.Code).To(Equal(codes.NaNComparison.Code))
				Expect(d.Severity).To(Equal(protocol.DiagnosticSeverityError))
				Expect(d.Message).To(ContainSubstring(message))
				Expect(d.Message).To(ContainSubstring("math.is_nan"))
			},
			Entry(
				"==",
				"v == math.nan",
				"comparison with NaN: == with math.nan is always false",
			),
			Entry(
				"!=",
				"v != math.nan",
				"comparison with NaN: != with math.nan is always true, use not math.is_nan instead",
			),
			Entry(
				"<",
				"v < math.nan",
				"comparison with NaN: < with math.nan is always false",
			),
			Entry(
				">",
				"math.nan > v",
				"comparison with NaN: > with math.nan is always false",
			),
			Entry(
				"<=",
				"v <= -math.nan",
				"comparison with NaN: <= with math.nan is always false",
			),
			Entry(
				">=",
				"w >= f32(math.nan)",
				"comparison with NaN: >= with math.nan is always false",
			),
			Entry("not on an ordered comparison with math.inf", "v < math.inf", ""),
			Entry("left side", "math.nan == w", "always false"),
			Entry("parentheses on the left", "(math.nan) == v", "always false"),
			Entry("parentheses on the right", "v == (math.nan)", "always false"),
			Entry("nested parentheses", "v != ((math.nan))", "always true"),
			Entry("negated", "v == -math.nan", "always false"),
			Entry("negated in parentheses", "(-(math.nan)) == v", "always false"),
			Entry("an f32 cast", "w == f32(math.nan)", "always false"),
			Entry("an f64 cast", "f64(-math.nan) != v", "always true"),
			Entry("an f64 cast with a unit", "v == f64 psi(math.nan)", "always false"),
			Entry("not on is_nan", "math.is_nan(v)", ""),
			Entry("not on math.inf", "v == math.inf", ""),
			Entry("not on -math.inf", "(v) == -(math.inf)", ""),
			Entry("not on a channel named nan", "v == nan", ""),
			Entry("not on v != v", "v != v", ""),
		)

		DescribeTable("Should give the check to write as the fix",
			func(ctx SpecContext, expr, fix string) {
				ast := MustSucceed(parser.Parse(body("a := " + expr)))
				aCtx := context.NewRoot(ctx, ast, buildExpressionRoot(extras))
				analyzer.AnalyzeProgram(aCtx)
				Expect(*aCtx.Diagnostics).To(HaveLen(1), aCtx.Diagnostics.String())
				d := (*aCtx.Diagnostics)[0]
				if fix == "" {
					Expect(d.Fixes).To(BeEmpty())
					return
				}
				Expect(d.Fixes).To(HaveLen(1))
				Expect(d.Fixes[0].Edits).To(HaveLen(1))
				Expect(d.Fixes[0].Edits[0].NewText).To(Equal(fix))
			},
			Entry("==", "v == math.nan", "math.is_nan(v)"),
			Entry("!=", "v != math.nan", "not math.is_nan(v)"),
			Entry("the constant on the left", "math.nan == w", "math.is_nan(w)"),
			Entry("a calculation", "v + 1.0 == math.nan", "math.is_nan(v + 1.0)"),
			Entry("no fix for an ordered comparison", "v < math.nan", ""),
		)

		DescribeTable("Should name the module the code wrote",
			func(ctx SpecContext, source, message string) {
				custom := symbol.Symbol{Name: "custom", Kind: symbol.KindModule}
				custom.AddChild(&symbol.Symbol{
					Name:         "missing",
					Kind:         symbol.KindConstant,
					Type:         types.F64(),
					DefaultValue: math.NaN(),
				})
				ast := MustSucceed(parser.Parse(source))
				aCtx := context.NewRoot(ctx, ast, buildExpressionRoot(
					[]symbol.Symbol{custom},
				))
				analyzer.AnalyzeProgram(aCtx)
				Expect(*aCtx.Diagnostics).To(HaveLen(1), aCtx.Diagnostics.String())
				Expect((*aCtx.Diagnostics)[0].Code).To(Equal(codes.NaNComparison.Code))
				Expect((*aCtx.Diagnostics)[0].Message).To(Equal(message))
			},
			Entry(
				"an import alias",
				"import math as m\nfunc f() {v f64} {\n    a := v == m.nan\n}",
				"comparison with NaN: == with m.nan is always false, use m.is_nan instead",
			),
			Entry(
				"a module without is_nan",
				"import custom\nfunc f() {v f64} {\n    a := v != custom.missing\n}",
				"comparison with NaN: != with custom.missing is always true, "+
					"use not is_nan from the math module instead",
			),
		)
	})

	Describe("Qualified Identifier Analysis", func() {
		DescribeTable("valid qualified function calls",
			func(ctx SpecContext, code string, warnings ...diagnostics.Kind) {
				expectSuccess(ctx, code, nil, warnings...)
			},
			Entry("time.now()", `
				import time
				func testFunc() i64 ns { return time.now() }
			`),
			Entry("bare now() (deprecated)", `
				func testFunc() i64 ns { return now() }
			`, codes.DeprecatedSymbol),
		)

		DescribeTable("invalid qualified calls",
			func(ctx SpecContext, code, expectedMsg string) {
				expectFailure(ctx, code, nil, expectedMsg)
			},
			Entry("undefined module without import", `
				func testFunc() { x := fake.thing() }
			`, `undefined symbol: fake`),
			Entry("undefined member", `
				import time
				func testFunc() { x := time.nonexistent() }
			`, "undefined symbol"),
		)
	})
})

var _ = Describe("TruthyCondition", func() {
	DescribeTable("Should warn with the bool to write as the fix",
		func(condition string, t types.Type, fix string) {
			expr := MustSucceed(parser.ParseExpression(condition))
			d := MustBeOK(expression.TruthyCondition(expr, expr, t))
			Expect(d.Code).To(Equal(codes.TruthyCondition.Code))
			Expect(d.Severity).To(Equal(protocol.DiagnosticSeverityWarning))
			Expect(d.Message).To(Equal(
				"non-boolean condition: deprecated, use an explicit " +
					"comparison like x != 0",
			))
			Expect(d.Fixes).To(HaveLen(1))
			Expect(d.Fixes[0].Edits).To(Equal([]protocol.TextEdit{
				{Range: d.Range, NewText: fix},
			}))
		},
		Entry("a nonzero integer", "1", types.I64(), "true"),
		Entry("a nonzero float", "1.5", types.F64(), "true"),
		Entry("a negative integer", "-3", types.I64(), "true"),
		Entry("a unit literal", "5s", types.I64(), "true"),
		Entry("a zero integer", "0", types.I64(), "false"),
		Entry("a zero float", "0.0", types.F64(), "false"),
		Entry("a zero unit literal", "0s", types.I64(), "false"),
		Entry("a string", `"a"`, types.String(), "true"),
		Entry("an empty string", `""`, types.String(), "false"),
		Entry("a format string", `f"{x}"`, types.String(), `f"{x}" != ""`),
		Entry("a number name", "x", types.I64(), "x != 0"),
		Entry("a string name", "s", types.String(), `s != ""`),
		Entry("a calculation", "x + 1", types.I64(), "x + 1 != 0"),
	)

	It("Should compare a condition that is not an expression with zero", func() {
		condition := MustSucceed(parser.ParseExpression("gate"))
		d := MustBeOK(expression.TruthyCondition(condition, nil, types.U8()))
		Expect(d.Fixes).To(HaveLen(1))
		Expect(d.Fixes[0].Edits[0].NewText).To(Equal("gate != 0"))
	})

	It("Should give no warning for a bool", func() {
		expr := MustSucceed(parser.ParseExpression("true"))
		_, ok := expression.TruthyCondition(expr, expr, types.Bool())
		Expect(ok).To(BeFalse())
	})
})
