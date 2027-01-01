// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package literal_test

import (
	"math"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Helper to extract literal from expression text.
func getLiteral(text string) parser.ILiteralContext {
	GinkgoHelper()
	expr := MustSucceed(parser.ParseExpression(text))
	return parser.GetLiteral(expr)
}

// Helper to parse a numeric literal from text.
func parseNumeric(text string, targetType types.Type) (literal.ParsedValue, error) {
	GinkgoHelper()
	return literal.Parse(getLiteral(text), targetType)
}

var _ = Describe("Literal Parser", func() {
	// Note: Negative numbers like "-1" are unary expressions, not literals.
	// They should be tested through the full analyzer, not the literal parser.

	DescribeTable(
		"Numeric literal parsing",
		func(
			input string,
			targetType types.Type,
			shouldSucceed bool,
			expectedValue any,
			expectedType types.Type,
			errorSubstring string,
		) {
			parsed, err := parseNumeric(input, targetType)
			if shouldSucceed {
				Expect(err).ToNot(HaveOccurred())
				Expect(parsed.Value).To(Equal(expectedValue))
				Expect(parsed.Type).To(Equal(expectedType))
			} else {
				Expect(err).To(MatchError(ContainSubstring(errorSubstring)))
			}
		},
		// i8 tests
		Entry("i8 max value", "127", types.I8(), true, int8(127), types.I8(), ""),
		Entry(
			"i8 out of range",
			"128",
			types.I8(),
			false,
			nil,
			types.Type{},
			"out of range for i8",
		),
		Entry("i8 zero", "0", types.I8(), true, int8(0), types.I8(), ""),
		// i16 tests
		Entry(
			"i16 max value",
			"32767",
			types.I16(),
			true,
			int16(32767),
			types.I16(),
			"",
		),
		Entry(
			"i16 out of range",
			"32768",
			types.I16(),
			false,
			nil,
			types.Type{},
			"out of range for i16",
		),
		// i32 tests
		Entry(
			"i32 max value",
			"2147483647",
			types.I32(),
			true,
			int32(2147483647),
			types.I32(),
			"",
		),
		// i64 tests
		Entry("i64 typical value", "42", types.I64(), true, int64(42), types.I64(), ""),
		// u8 tests
		Entry("u8 max value", "255", types.U8(), true, uint8(255), types.U8(), ""),
		Entry("u8 zero", "0", types.U8(), true, uint8(0), types.U8(), ""),
		// u16 tests
		Entry(
			"u16 max value",
			"65535",
			types.U16(),
			true,
			uint16(65535),
			types.U16(),
			"",
		),
		// u32 tests
		Entry(
			"u32 typical value",
			"100",
			types.U32(),
			true,
			uint32(100),
			types.U32(),
			"",
		),
		// u64 tests
		Entry(
			"u64 typical value",
			"100",
			types.U64(),
			true,
			uint64(100),
			types.U64(),
			"",
		),
		// Float tests
		Entry("f32 literal", "3.14", types.F32(), true, float32(3.14), types.F32(), ""),
		Entry("f64 literal", "3.14159", types.F64(), true, 3.14159, types.F64(), ""),
		// Value type inference
		Entry(
			"integer defaults to i64",
			"42",
			types.Type{},
			true,
			int64(42),
			types.I64(),
			"",
		),
		Entry(
			"float defaults to f64",
			"3.14",
			types.Type{},
			true,
			3.14,
			types.F64(),
			"",
		),
		// Float to integer conversions (exact)
		Entry(
			"exact float to i32 (3.0)",
			"3.0",
			types.I32(),
			true,
			int32(3),
			types.I32(),
			"",
		),
		Entry(
			"exact float to i32 (0.0)",
			"0.0",
			types.I32(),
			true,
			int32(0),
			types.I32(),
			"",
		),
		// Float to integer conversions (non-exact - should fail)
		Entry(
			"non-exact float to i32 (3.14)",
			"3.14",
			types.I32(),
			false,
			nil,
			types.Type{},
			"cannot convert non-integer float",
		),
		Entry(
			"non-exact float to u8 (3.5)",
			"3.5",
			types.U8(),
			false,
			nil,
			types.Type{},
			"cannot convert non-integer float",
		),
		// Integer to float conversions
		Entry("int to f32", "42", types.F32(), true, float32(42), types.F32(), ""),
		Entry("int to f64", "42", types.F64(), true, float64(42), types.F64(), ""),
	)

	Describe("Unit literals", func() {
		Context("With no target type", func() {
			DescribeTable(
				"Should keep the number as written",
				func(text string, expected any, kind types.Kind, unit string) {
					parsed := MustSucceed(literal.Parse(getLiteral(text), types.Type{}))
					Expect(parsed.Value).To(Equal(expected))
					Expect(parsed.Type.Kind).To(Equal(kind))
					Expect(parsed.Type.Unit).To(HaveValue(HaveField("Name", unit)))
				},
				Entry(
					"an integer duration",
					"10s",
					telem.TimeSpan(10),
					types.KindI64,
					"s",
				),
				Entry("an integer mass", "100kg", int64(100), types.KindI64, "kg"),
				Entry(
					"an integer pressure",
					"100psi",
					int64(100),
					types.KindI64,
					"psi",
				),
				Entry("a float length", "5.0km", 5.0, types.KindF64, "km"),
				Entry("a float mass", "100.5kg", 100.5, types.KindF64, "kg"),
			)
		})

		Context("With target type having a unit (scale conversion)", func() {
			It("Should convert 300ms to TimeSpan (nanoseconds)", func() {
				lit := getLiteral("300ms")
				parsed := MustSucceed(literal.Parse(lit, types.TimeSpan()))
				// 300ms = 300 * (1e-3 / 1e-9) = 300,000,000 ns
				Expect(parsed.Value).To(Equal(telem.Millisecond * 300))
				Expect(parsed.Type.Kind).To(Equal(types.KindI64))
			})

			It("Should convert 5s to TimeSpan (nanoseconds)", func() {
				lit := getLiteral("5s")
				parsed := MustSucceed(literal.Parse(lit, types.TimeSpan()))
				// 5s = 5 * (1 / 1e-9) = 5,000,000,000 ns
				Expect(parsed.Value).To(Equal(telem.Second * 5))
				Expect(parsed.Type.Kind).To(Equal(types.KindI64))
			})

			It("Should convert 1us to TimeSpan (nanoseconds)", func() {
				lit := getLiteral("1us")
				parsed := MustSucceed(literal.Parse(lit, types.TimeSpan()))
				// 1us = 1 * (1e-6 / 1e-9) = 1000 ns
				Expect(parsed.Value).To(Equal(telem.Microsecond))
				Expect(parsed.Type.Kind).To(Equal(types.KindI64))
			})

			DescribeTable("Should keep each digit of an integer above 2^53",
				func(text string, target types.Type, expected any) {
					parsed := MustSucceed(literal.Parse(getLiteral(text), target))
					Expect(parsed.Value).To(Equal(expected))
				},
				Entry("a duration in the same unit",
					"1765432100123456789ns",
					types.TimeSpan(),
					telem.TimeSpan(1765432100123456789),
				),
				Entry("a duration that a whole factor scales",
					"9007199254740993us",
					types.TimeSpan(),
					telem.TimeSpan(9007199254740993000),
				),
				Entry("a duration with no target",
					"1765432100123456789ns",
					types.Type{},
					telem.TimeSpan(1765432100123456789),
				),
				Entry("an unsigned integer",
					"9007199254740993khz",
					types.U64(),
					uint64(9007199254740993),
				),
			)

			It("Should keep each digit of a negated integer above 2^53", func() {
				expr := MustSucceed(parser.ParseExpression("-1765432100123456789ns"))
				Expect(
					MustSucceed(literal.ParseConst(expr, types.TimeSpan())).Value,
				).To(Equal(telem.TimeSpan(-1765432100123456789)))
			})
		})

		Context("With a type variable target", func() {
			DescribeTable(
				"Should give the kind of the constraint",
				func(text string, constraint types.Type, expected any) {
					lit := getLiteral(text)
					name := lit.NumericLiteral().IDENTIFIER().GetText()
					target := types.Variable("lit", &constraint)
					target.Unit = MustBeOK(units.Resolve(name))
					Expect(
						MustSucceed(literal.Parse(lit, target)).Value,
					).To(Equal(expected))
				},
				Entry("integer", "10khz", types.IntegerConstraint(), int64(10)),
				Entry(
					"integer duration",
					"5s",
					types.IntegerConstraint(),
					telem.TimeSpan(5),
				),
				Entry(
					"exact integer float",
					"2.0khz",
					types.ExactIntegerFloatConstraint(),
					float64(2),
				),
				Entry("float", "14.7psi", types.FloatConstraint(), 14.7),
			)
		})

		Context("With a target with no unit", func() {
			DescribeTable("Should keep the number as written",
				func(text string, target types.Type, expected any) {
					expr := MustSucceed(parser.ParseExpression(text))
					Expect(MustSucceed(literal.ParseConst(expr, target)).Value).
						To(Equal(expected))
				},
				Entry("a float", "14.7psi", types.F64(), 14.7),
				Entry("a narrowed float", "14.7psi", types.F32(), float32(14.7)),
				Entry("an integer", "100psi", types.I32(), int32(100)),
				Entry("a duration", "5s", types.I64(), telem.TimeSpan(5)),
				Entry("a negated duration", "-5s", types.I64(), telem.TimeSpan(-5)),
				Entry("an unsigned integer", "5khz", types.U64(), uint64(5)),
			)

			It("Should return an error for a float into an integer", func() {
				expr := MustSucceed(parser.ParseExpression("14.7psi"))
				Expect(literal.ParseConst(expr, types.I64())).
					Error().To(MatchError(ContainSubstring("fractional part")))
			})
		})

		Context("With an integer target in another unit", func() {
			DescribeTable("Should drop the part of a unit that the target cannot hold",
				func(text, unit string, expected any, truncated bool) {
					target := types.I64()
					target.Unit = MustBeOK(units.Resolve(unit))
					parsed := MustSucceed(literal.Parse(getLiteral(text), target))
					Expect(parsed.Value).To(Equal(expected))
					Expect(parsed.Truncated).To(Equal(truncated))
				},
				Entry("a larger unit with a remainder",
					"90s", "min", telem.TimeSpan(1), true),
				Entry("a larger unit with no remainder",
					"120s", "min", telem.TimeSpan(2), false),
				Entry("a value far under one of a larger unit",
					"1ns", "min", telem.TimeSpan(0), true),
				Entry("a zero", "0ns", "min", telem.TimeSpan(0), false),
				Entry("a factor that is not whole", "5psi", "Pa", int64(34473), true),
				Entry("a whole factor", "5s", "ms", telem.TimeSpan(5000), false),
				Entry("a float that a whole factor makes whole",
					"1.5s", "ms", telem.TimeSpan(1500), false),
				Entry("a remainder far under the value",
					"10000000999ns", "us", telem.TimeSpan(10000000), true),
			)

			It(
				"Should drop the remainder of a large value in a 32-bit integer",
				func() {
					target := types.I32()
					target.Unit = MustBeOK(units.Resolve("s"))
					parsed := MustSucceed(
						literal.Parse(getLiteral("5999999999ns"), target),
					)
					Expect(parsed.Value).To(Equal(int32(5)))
					Expect(parsed.Truncated).To(BeTrue())
				},
			)

			It("Should return an error for a float that a whole factor leaves in parts",
				func() {
					target := types.I64()
					target.Unit = MustBeOK(units.Resolve("ms"))
					Expect(literal.Parse(getLiteral("1.0005s"), target)).
						Error().To(MatchError(ContainSubstring("fractional part")))
				})
		})

		Context(
			"Parse Go-like constant semantics (error on fractional)",
			func() {
				It("Should error when converting non-exact value to i64", func() {
					lit := getLiteral("100.5kg")
					Expect(literal.Parse(lit, types.I64())).
						Error().To(MatchError(ContainSubstring("fractional part")))
				})

				It("Should succeed when converting exact float literal to i32", func() {
					lit := getLiteral("1.0km")
					parsed := MustSucceed(
						literal.Parse(lit, types.I32()),
					)
					Expect(parsed.Value).To(Equal(int32(1)))
				})
			},
		)

		Context("Error cases", func() {
			It("Should return error for unknown units", func() {
				lit := getLiteral("5foobar")
				_, err := literal.Parse(lit, types.Type{})
				Expect(err).To(MatchError(ContainSubstring("unknown unit")))
				Expect(
					diagnostics.Error(err, nil).Code,
				).To(Equal(codes.UnknownUnit.Code))
			})

			It("Should return error for range overflow", func() {
				lit := getLiteral("300psi")
				Expect(literal.Parse(lit, types.I8())).
					Error().To(MatchError(ContainSubstring("out of range")))
			})
		})
	})

	Describe("String literals", func() {
		It("Should parse simple string", func() {
			lit := getLiteral(`"hello"`)
			parsed := MustSucceed(literal.Parse(lit, types.String()))
			Expect(parsed.Value).To(Equal("hello"))
			Expect(parsed.Type).To(Equal(types.String()))
		})

		It("Should parse empty string", func() {
			lit := getLiteral(`""`)
			parsed := MustSucceed(literal.Parse(lit, types.String()))
			Expect(parsed.Value).To(Equal(""))
			Expect(parsed.Type).To(Equal(types.String()))
		})

		It("Should parse string with spaces", func() {
			lit := getLiteral(`"hello world"`)
			parsed := MustSucceed(literal.Parse(lit, types.String()))
			Expect(parsed.Value).To(Equal("hello world"))
		})

		It("Should handle newline escape", func() {
			lit := getLiteral(`"line1\nline2"`)
			parsed := MustSucceed(literal.Parse(lit, types.String()))
			Expect(parsed.Value).To(Equal("line1\nline2"))
		})

		It("Should handle tab escape", func() {
			lit := getLiteral(`"col1\tcol2"`)
			parsed := MustSucceed(literal.Parse(lit, types.String()))
			Expect(parsed.Value).To(Equal("col1\tcol2"))
		})

		It("Should handle carriage return escape", func() {
			lit := getLiteral(`"line1\rline2"`)
			parsed := MustSucceed(literal.Parse(lit, types.String()))
			Expect(parsed.Value).To(Equal("line1\rline2"))
		})

		It("Should handle escaped quote", func() {
			lit := getLiteral(`"say \"hello\""`)
			parsed := MustSucceed(literal.Parse(lit, types.String()))
			Expect(parsed.Value).To(Equal(`say "hello"`))
		})

		It("Should handle escaped backslash", func() {
			lit := getLiteral(`"path\\to\\file"`)
			parsed := MustSucceed(literal.Parse(lit, types.String()))
			Expect(parsed.Value).To(Equal(`path\to\file`))
		})

		It("Should handle unicode escape", func() {
			lit := getLiteral(`"A\u0042C"`)
			parsed := MustSucceed(literal.Parse(lit, types.String()))
			Expect(parsed.Value).To(Equal("ABC"))
		})

		It("Should infer string type when no target type specified", func() {
			lit := getLiteral(`"hello"`)
			parsed := MustSucceed(literal.Parse(lit, types.Type{}))
			Expect(parsed.Value).To(Equal("hello"))
			Expect(parsed.Type).To(Equal(types.String()))
		})

		It("Should return error when assigning string to non-string type", func() {
			lit := getLiteral(`"hello"`)
			Expect(literal.Parse(lit, types.I32())).
				Error().To(MatchError(ContainSubstring("cannot assign string to")))
		})

		It(
			"Should return error for malformed string literal (missing closing quote)",
			func() {
				Expect(
					literal.ParseString(`"hello`, types.String()),
				).Error().To(MatchError(ContainSubstring("invalid string literal")))
			},
		)
	})

	Describe("Raw and multi-line string literals", func() {
		DescribeTable(
			"ParseString happy path",
			func(input string, target types.Type, expected string) {
				parsed := MustSucceed(literal.ParseString(input, target))
				Expect(parsed.Value).To(Equal(expected))
				Expect(parsed.Type).To(Equal(types.String()))
			},
			Entry("empty raw", `r""`, types.String(), ""),
			Entry("simple raw", `r"hello"`, types.String(), "hello"),
			Entry("raw with spaces", `r"hello world"`, types.String(), "hello world"),
			Entry("raw backslash-n verbatim", `r"a\nb"`, types.String(), `a\nb`),
			Entry(
				"raw backslash-t verbatim",
				`r"col1\tcol2"`,
				types.String(),
				`col1\tcol2`,
			),
			Entry(
				"raw escaped quote preserves backslash",
				`r"\""`,
				types.String(),
				`\"`,
			),
			Entry(
				"raw windows path",
				`r"C:\Users\path"`,
				types.String(),
				`C:\Users\path`,
			),
			Entry("empty multi", "``", types.String(), ""),
			Entry("simple multi", "`hello`", types.String(), "hello"),
			Entry(
				"multi with real newline",
				"`line1\nline2`",
				types.String(),
				"line1\nline2",
			),
			Entry("multi three-line literal", "`a\nb\nc`", types.String(), "a\nb\nc"),
			Entry(
				"multi indentation preserved",
				"`a\n    b`",
				types.String(),
				"a\n    b",
			),
			Entry("multi tab char preserved", "`a\tb`", types.String(), "a\tb"),
			Entry("multi unicode", "`°C`", types.String(), "°C"),
			Entry(
				"multi processes escape sequences",
				"`a\\nb`",
				types.String(),
				"a\nb",
			),
			Entry("raw multi verbatim escapes", "r`a\\nb`", types.String(), `a\nb`),
			Entry(
				"raw multi with real newline",
				"r`line1\nline2`",
				types.String(),
				"line1\nline2",
			),
			Entry("no target type infers string from raw", `r"hi"`, types.Type{}, "hi"),
			Entry(
				"format single collapses doubled braces",
				`f"hi {{x}}"`,
				types.String(),
				"hi {x}",
			),
			Entry(
				"format single processes standard escapes",
				`f"a\nb {{x}}"`,
				types.String(),
				"a\nb {x}",
			),
			Entry(
				"format multi collapses doubled braces",
				"f`v={{x}}\nt={{t}}`",
				types.String(),
				"v={x}\nt={t}",
			),
			Entry(
				"format multi processes escapes",
				"f`a\\tb {{x}}`",
				types.String(),
				"a\tb {x}",
			),
			Entry(
				"rf keeps a backslash verbatim",
				`rf"C:\path\{{x}}"`,
				types.String(),
				`C:\path\{x}`,
			),
			Entry(
				"fr (order-flipped) behaves identically to rf",
				`fr"hi {{x}}"`,
				types.String(),
				`hi {x}`,
			),
			Entry(
				"rf multi keeps a real newline and a backslash",
				"rf`v={{x}}\nraw=\\n`",
				types.String(),
				"v={x}\nraw=\\n",
			),
		)

		DescribeTable(
			"ParseString errors",
			func(input string, target types.Type, errSubstring string) {
				Expect(literal.ParseString(input, target)).
					Error().To(MatchError(ContainSubstring(errSubstring)))
			},
			Entry(
				"non-string target type",
				`r"hi"`,
				types.I32(),
				"cannot assign string to",
			),
			Entry(
				"missing leading quote",
				`hi"`,
				types.String(),
				"invalid string literal",
			),
			Entry(
				"missing trailing quote",
				`"hi`,
				types.String(),
				"invalid string literal",
			),
			Entry(
				"single quote too short",
				`"`,
				types.String(),
				"invalid string literal",
			),
			Entry("empty text too short", "", types.String(), "invalid string literal"),
			Entry(
				"format single with a placeholder",
				`f"hi {x}"`,
				types.String(),
				"is not a compile-time constant",
			),
			Entry(
				"format multi with a placeholder",
				"f`v={x}\nt={t}`",
				types.String(),
				"is not a compile-time constant",
			),
			Entry(
				"rf with a placeholder",
				`rf"C:\path\{x}"`,
				types.String(),
				"is not a compile-time constant",
			),
			Entry(
				"fr with a placeholder",
				`fr"hi {x}"`,
				types.String(),
				"is not a compile-time constant",
			),
		)

		It("Should give a format string with a placeholder its code", func() {
			_, err := literal.ParseString(`f"hi {x}"`, types.String())
			Expect(diagnostics.Error(err, nil).Code).To(Equal(codes.NotConstant.Code))
		})

		DescribeTable("IsConstant",
			func(text string, expected bool) {
				expr := MustSucceed(parser.ParseExpression(text))
				Expect(literal.IsConstant(expr)).To(Equal(expected))
			},
			Entry("integer", "42", true),
			Entry("negated integer", "-3", true),
			Entry("bool", "true", true),
			Entry("string", `"abc"`, true),
			Entry("string with braces", `"{x}"`, true),
			Entry("raw string with braces", `r"{x}"`, true),
			Entry("format string with no placeholder", `f"abc"`, true),
			Entry("format string with doubled braces", `f"{{x}}"`, true),
			Entry("format string with a placeholder", `f"{x}"`, false),
			Entry("format multi with a placeholder", "f`{x}`", false),
			Entry("raw format string with a placeholder", `rf"{x}"`, false),
			Entry("format string that does not split", `f"{x"`, false),
			Entry("name", "x", false),
			Entry("operator", "1 + 2", false),
			Entry("call", "foo()", false),
		)

		Describe("Parse AST routing", func() {
			It("Should route raw string literal through ParseString", func() {
				lit := getLiteral(`r"hello"`)
				parsed := MustSucceed(literal.Parse(lit, types.String()))
				Expect(parsed.Value).To(Equal("hello"))
				Expect(parsed.Type).To(Equal(types.String()))
			})

			It("Should preserve real newlines in multi-line literal", func() {
				lit := getLiteral("`a\nb`")
				parsed := MustSucceed(literal.Parse(lit, types.String()))
				Expect(parsed.Value).To(Equal("a\nb"))
			})

			It("Should infer string type when no target type specified", func() {
				lit := getLiteral(`r"hi"`)
				parsed := MustSucceed(literal.Parse(lit, types.Type{}))
				Expect(parsed.Value).To(Equal("hi"))
				Expect(parsed.Type).To(Equal(types.String()))
			})

			It("Should still route regular string literals to ParseString", func() {
				lit := getLiteral(`"hello\n"`)
				parsed := MustSucceed(literal.Parse(lit, types.String()))
				Expect(parsed.Value).To(Equal("hello\n"))
			})
		})
	})

	Describe("Series literals", func() {
		It(
			"Should return error for series literals (not supported for default values)",
			func() {
				lit := getLiteral("[1, 2, 3]")
				Expect(literal.Parse(lit, types.Series(types.I64()))).
					Error().
					To(MatchError(ContainSubstring("series literals not supported for default values")))
			},
		)
	})

	Describe("Negate", func() {
		DescribeTable("should negate numeric values",
			func(text string, target types.Type, expected any) {
				parsed := MustSucceed(
					literal.ParseConst(
						MustSucceed(parser.ParseExpression(text)),
						target,
					),
				)
				Expect(parsed.Value).To(Equal(expected))
			},
			Entry("int8", "-42", types.I8(), int8(-42)),
			Entry("int16", "-1000", types.I16(), int16(-1000)),
			Entry("int32", "-100000", types.I32(), int32(-100000)),
			Entry("int64", "-5000000000", types.I64(), int64(-5000000000)),
			Entry("float32", "-3.14", types.F32(), float32(-3.14)),
			Entry("float64", "-2.718", types.F64(), float64(-2.718)),
			Entry("TimeSpan", "-1s", types.I64(), telem.TimeSpan(-1)),
			Entry("zero int64", "-0", types.I64(), int64(0)),
			Entry("zero float64", "-0.0", types.F64(), float64(0)),
		)

		It("Should return non-numeric types unchanged", func() {
			parsed := MustSucceed(
				literal.ParseConst(
					MustSucceed(parser.ParseExpression(`"hello"`)),
					types.String(),
				),
			)
			Expect(parsed.Value).To(Equal("hello"))
		})
	})

	Describe("ParseNumericSigned", func() {
		parseSigned := func(
			text string,
			negate bool,
			target types.Type,
		) (literal.ParsedValue, error) {
			return literal.ParseNumericSigned(
				getLiteral(text).NumericLiteral(),
				negate,
				target,
			)
		}

		DescribeTable("should apply negate before the range check",
			func(text string, negate bool, target types.Type, expected any) {
				Expect(MustSucceed(parseSigned(text, negate, target)).Value).
					To(Equal(expected))
			},
			Entry("negated i8 minimum", "128", true, types.I8(), int8(math.MinInt8)),
			Entry(
				"negated i64 minimum",
				"9223372036854775808",
				true,
				types.I64(),
				int64(math.MinInt64),
			),
			Entry("unnegated magnitude", "128", false, types.I16(), int16(128)),
			Entry("negated unit literal", "5s", true, types.I64(), telem.TimeSpan(-5)),
			Entry("negated float", "2.5", true, types.F64(), float64(-2.5)),
		)

		It("Should reject a negated magnitude into an unsigned target", func() {
			Expect(parseSigned("1", true, types.U8())).
				Error().To(MatchError(ContainSubstring("out of range for u8")))
		})

		It("Should reject a negation out of the range of the target", func() {
			Expect(parseSigned("129", true, types.I8())).
				Error().To(MatchError(ContainSubstring("out of range for i8")))
		})

		DescribeTable("Should reject a series, channel, string, or bool target",
			func(text string, target types.Type, message string) {
				Expect(parseSigned(text, false, target)).
					Error().To(MatchError(ContainSubstring(message)))
			},
			Entry("integer into a series", "5", types.Series(types.I64()),
				"cannot assign integer to series i64"),
			Entry("float into a series", "1.5", types.Series(types.F64()),
				"cannot assign float to series f64"),
			Entry("integer with a unit into a series", "5ms", types.Series(types.I64()),
				"cannot assign integer to series i64"),
			Entry("integer into a channel", "5", types.Chan(types.I64()),
				"cannot assign integer to chan i64"),
			Entry("integer into a string", "5", types.String(),
				"cannot assign integer to str"),
			Entry("float into a string", "1.5", types.String(),
				"cannot assign float to str"),
			Entry("integer into a bool", "1", types.Bool(),
				"cannot assign integer to bool"),
			Entry("float into a bool", "0.5", types.Bool(),
				"cannot assign float to bool"),
			Entry("integer with a unit into a bool", "5ms", types.Bool(),
				"cannot assign integer to bool"),
		)

		DescribeTable("Should accept a target that can hold a number",
			func(target types.Type) {
				Expect(MustSucceed(parseSigned("5", false, target)).Value).
					To(Equal(int64(5)))
			},
			Entry("no target", types.Type{}),
			Entry("a type variable", types.Variable("T", nil)),
		)
	})

	Describe("IsExactInteger", func() {
		DescribeTable("should correctly identify exact integers",
			func(value float64, expected bool) {
				Expect(literal.IsExactInteger(value)).To(Equal(expected))
			},
			Entry("exact integer 5.0", 5.0, true),
			Entry("exact integer 0.0", 0.0, true),
			Entry("large exact integer", 1000000.0, true),
			Entry("non-integer 5.5", 5.5, false),
			Entry("non-integer 3.14", 3.14, false),
			Entry("near-integer within tolerance", 5.0+1e-12, true),
			Entry("near-zero within tolerance", 1e-12, true),
			Entry("near-zero outside tolerance", 1e-6, false),
		)
	})

	Describe("ParseConst", func() {
		parse := func(text string, target types.Type) (literal.ParsedValue, error) {
			GinkgoHelper()
			return literal.ParseConst(MustSucceed(parser.ParseExpression(text)), target)
		}

		DescribeTable(
			"parses a bare or negated literal to a range-checked value",
			func(text string, target types.Type, expected any) {
				parsed := MustSucceed(parse(text, target))
				Expect(parsed.Value).To(Equal(expected))
			},
			Entry("bare positive integer", "5", types.I64(), int64(5)),
			Entry("bare string", `"hi"`, types.String(), "hi"),
			Entry("negated integer", "-5", types.I64(), int64(-5)),
			Entry("doubly negated integer", "--5", types.I64(), int64(5)),
			Entry("triply negated integer", "---5", types.I64(), int64(-5)),
			Entry("i8 type minimum", "-128", types.I8(), int8(-128)),
			Entry("i16 type minimum", "-32768", types.I16(), int16(-32768)),
			Entry("i32 type minimum", "-2147483648", types.I32(), int32(-2147483648)),
			Entry(
				"i64 type minimum",
				"-9223372036854775808",
				types.I64(),
				int64(-9223372036854775808),
			),
			Entry(
				"i64 type minimum as a float",
				"-9223372036854775808.0",
				types.I64(),
				int64(-9223372036854775808),
			),
			Entry(
				"u64 type maximum",
				"18446744073709551615",
				types.U64(),
				uint64(18446744073709551615),
			),
			Entry(
				"magnitude above the i64 maximum into f64",
				"10000000000000000000",
				types.F64(),
				float64(1e19),
			),
			Entry(
				"negated magnitude above the i64 maximum into f32",
				"-10000000000000000000",
				types.F32(),
				float32(-1e19),
			),
			Entry("negated float", "-2.5", types.F64(), float64(-2.5)),
			Entry("negated float narrowed to f32", "-2.5", types.F32(), float32(-2.5)),
			Entry(
				"bare time unit boxes TimeSpan",
				"5s",
				types.I64(),
				telem.TimeSpan(5),
			),
			Entry(
				"negated time unit boxes TimeSpan",
				"-5s",
				types.I64(),
				telem.TimeSpan(-5),
			),
			Entry(
				"negated nanoseconds box TimeSpan",
				"-54ns",
				types.I64(),
				telem.Nanosecond*-54,
			),
		)

		It("Should give a value that is not a constant its code", func() {
			_, err := parse("x", types.I64())
			Expect(diagnostics.Error(err, nil).Code).To(Equal(codes.NotConstant.Code))
		})

		DescribeTable(
			"rejects a non-constant or out-of-range value",
			func(text string, target types.Type, errSubstring string) {
				Expect(
					parse(text, target),
				).Error().
					To(MatchError(ContainSubstring(errSubstring)))
			},
			Entry("identifier", "x", types.I64(), "not a compile-time constant"),
			Entry(
				"multi-term expression",
				"2 + 3",
				types.I64(),
				"not a compile-time constant",
			),
			Entry("function call", "foo()", types.I64(), "not a compile-time constant"),
			Entry(
				"power expression",
				"2 ^ 3",
				types.I64(),
				"not a compile-time constant",
			),
			Entry("negative into unsigned", "-5", types.U8(), "out of range for u8"),
			Entry(
				"negated magnitude overflow",
				"-200",
				types.I8(),
				"out of range for i8",
			),
			Entry(
				"i64 maximum plus one",
				"9223372036854775808",
				types.I64(),
				"out of range for i64",
			),
			Entry(
				"one below the i64 minimum",
				"-9223372036854775809",
				types.I64(),
				"integer literal -9223372036854775809 out of range for i64",
			),
			Entry(
				"magnitude above the i64 maximum with no target",
				"9223372036854775808",
				types.Type{},
				"out of range for i64",
			),
			Entry(
				"magnitude above the i64 maximum into u32",
				"10000000000000000000",
				types.U32(),
				"out of range for u32",
			),
			Entry(
				"negated magnitude above the i64 maximum into u64",
				"-9223372036854775809",
				types.U64(),
				"integer literal -9223372036854775809 out of range for u64",
			),
			Entry(
				"magnitude above the i64 maximum with a unit into u64",
				"9223372036854775808ns",
				types.U64(),
				"out of range for u64",
			),
			Entry(
				"float above i64 range",
				"10000000000000000000.0",
				types.I64(),
				"out of range for i64",
			),
			Entry(
				"time unit above i64 range",
				"10000000000.0s",
				types.TimeSpan(),
				"out of range for i64",
			),
			Entry(
				"float above u64 range",
				"100000000000000000000.0",
				types.U64(),
				"out of range for u64",
			),
		)
	})
})

var _ = Describe("Convert", func() {
	var (
		ns  = &types.Unit{Dimensions: types.DimTime, Scale: 1, Name: "ns"}
		us  = &types.Unit{Dimensions: types.DimTime, Scale: 1e3, Name: "us"}
		ms  = &types.Unit{Dimensions: types.DimTime, Scale: 1e6, Name: "ms"}
		s   = &types.Unit{Dimensions: types.DimTime, Scale: 1e9, Name: "s"}
		hz  = &types.Unit{Dimensions: types.DimFrequency, Scale: 1, Name: "hz"}
		khz = &types.Unit{Dimensions: types.DimFrequency, Scale: 1e3, Name: "khz"}
		pa  = &types.Unit{Dimensions: types.DimPressure, Scale: 1, Name: "Pa"}
		bar = &types.Unit{Dimensions: types.DimPressure, Scale: 1e5, Name: "bar"}
		pk  = &types.Unit{Dimensions: types.DimTemperature, Scale: 1e-12, Name: "pK"}
		k   = &types.Unit{Dimensions: types.DimTemperature, Scale: 1, Name: "K"}
		m   = &types.Unit{Dimensions: types.DimLength, Scale: 1, Name: "m"}
		inc = &types.Unit{Dimensions: types.DimLength, Scale: 0.0254, Name: "in"}
	)
	in := func(t types.Type, unit *types.Unit) types.Type {
		t.Unit = unit
		return t
	}

	DescribeTable("value in the unit of the target",
		func(
			value float64,
			from *types.Unit,
			target types.Type,
			want any,
			truncated bool,
		) {
			parsed := MustSucceed(literal.Convert(value, from, target))
			Expect(parsed.Value).To(Equal(want))
			Expect(parsed.Truncated).To(Equal(truncated))
		},
		Entry("an integer time to a smaller unit",
			2.0, s, in(types.I64(), ms), telem.TimeSpan(2000), false),
		Entry("an integer time with no remainder",
			2000.0, ms, in(types.I64(), s), telem.TimeSpan(2), false),
		Entry("an integer time with a remainder",
			1500.0, ms, in(types.I64(), s), telem.TimeSpan(1), true),
		Entry("an integer far under one of a larger unit",
			6.0, pk, in(types.I32(), k), int32(0), true),
		Entry("a negative integer far under one of a larger unit",
			-6.0, pk, in(types.I32(), k), int32(0), true),
		Entry("a zero", 0.0, pk, in(types.I32(), k), int32(0), false),
		Entry("an integer that is not a time",
			2.0, bar, in(types.I64(), pa), int64(200000), false),
		Entry("a float", 1500.0, ms, in(types.F64(), s), 1.5, false),
		Entry("a rate to its period",
			10.0, hz, in(types.I64(), ns), telem.TimeSpan(100000000), false),
		Entry("a rate in a larger unit",
			1.0, khz, in(types.I64(), ms), telem.TimeSpan(1), false),
		Entry("a rate with a period that rounds up",
			60.0, hz, in(types.I64(), ns), telem.TimeSpan(16666667), false),
		Entry("a rate with a period that rounds down",
			3.0, hz, in(types.I64(), ns), telem.TimeSpan(333333333), false),
		Entry("a rate under one",
			0.5, hz, in(types.I64(), s), telem.TimeSpan(2), false),
		Entry("a rate with a period under half of the unit",
			3e6, khz, in(types.I64(), ns), telem.TimeSpan(0), true),
		Entry("a rate with a period under half of a larger unit",
			10.0, hz, in(types.I64(), s), telem.TimeSpan(0), true),
		Entry("a rate with a period of half of the unit",
			2.0, hz, in(types.I64(), s), telem.TimeSpan(0), true),
		Entry("a rate with a period of one of the unit",
			1.0, hz, in(types.I64(), s), telem.TimeSpan(1), false),
		Entry("a rate of zero", 0.0, hz, in(types.I64(), ns), telem.TimeSpan(0), false),
		Entry("a negative rate",
			-5.0, hz, in(types.I64(), ms), telem.TimeSpan(-200), false),
		Entry("a rate to a float", 4.0, hz, in(types.F64(), s), 0.25, false),
	)

	DescribeTable("Should keep an integer at the bounds of its type",
		func(value float64, target types.Type, want any) {
			parsed := MustSucceed(literal.Convert(value, pa, in(target, pa)))
			Expect(parsed.Value).To(Equal(want))
		},
		Entry("i8 max", 127.0, types.I8(), int8(math.MaxInt8)),
		Entry("i8 min", -128.0, types.I8(), int8(math.MinInt8)),
		Entry("i16 max", 32767.0, types.I16(), int16(math.MaxInt16)),
		Entry("i16 min", -32768.0, types.I16(), int16(math.MinInt16)),
		Entry("i32 max", 2147483647.0, types.I32(), int32(math.MaxInt32)),
		Entry("i32 min", -2147483648.0, types.I32(), int32(math.MinInt32)),
		Entry("i64 max float", 0x1p63-1024, types.I64(), int64(0x1p63-1024)),
		Entry("i64 min", -0x1p63, types.I64(), int64(math.MinInt64)),
		Entry("u8 max", 255.0, types.U8(), uint8(math.MaxUint8)),
		Entry("u16 max", 65535.0, types.U16(), uint16(math.MaxUint16)),
		Entry("u32 max", 4294967295.0, types.U32(), uint32(math.MaxUint32)),
		Entry("u64 max float", 0x1p64-2048, types.U64(), uint64(0x1p64-2048)),
		Entry("u64 zero", 0.0, types.U64(), uint64(0)),
	)

	DescribeTable("Should reject an integer out of the range of its type",
		func(value float64, target types.Type, name string) {
			Expect(literal.Convert(value, pa, in(target, pa))).Error().To(MatchError(
				ContainSubstring("out of range for " + name),
			))
		},
		Entry("i8 above max", 128.0, types.I8(), "i8"),
		Entry("i8 below min", -129.0, types.I8(), "i8"),
		Entry("i16 above max", 32768.0, types.I16(), "i16"),
		Entry("i16 below min", -32769.0, types.I16(), "i16"),
		Entry("i32 above max", 2147483648.0, types.I32(), "i32"),
		Entry("i32 below min", -2147483649.0, types.I32(), "i32"),
		Entry("i64 at 2^63", 0x1p63, types.I64(), "i64"),
		Entry("i64 below min", -0x1p63-2048, types.I64(), "i64"),
		Entry("u8 above max", 256.0, types.U8(), "u8"),
		Entry("u8 below zero", -1.0, types.U8(), "u8"),
		Entry("u16 above max", 65536.0, types.U16(), "u16"),
		Entry("u32 above max", 4294967296.0, types.U32(), "u32"),
		Entry("u64 at 2^64", 0x1p64, types.U64(), "u64"),
		Entry("u64 below zero", -1.0, types.U64(), "u64"),
		Entry("i8 above i64", 1e19, types.I8(), "i8"),
		Entry("i8 below i64", -1e19, types.I8(), "i8"),
		Entry("i32 at u64 max", float64(math.MaxUint64), types.I32(), "i32"),
		Entry("u8 above i64", 1e19, types.U8(), "u8"),
		Entry("u16 above i64", 1e19, types.U16(), "u16"),
		Entry("u32 at u64 max", float64(math.MaxUint64), types.U32(), "u32"),
		Entry("i64 at u64 max", float64(math.MaxUint64), types.I64(), "i64"),
	)

	It("Should reject a time above i64 as an i64", func() {
		Expect(
			literal.Convert(float64(math.MaxUint64), ns, in(types.I64(), ns)),
		).Error().
			To(MatchError(ContainSubstring("out of range for i64")))
	})

	It("Should reject a unit of another dimension", func() {
		Expect(literal.Convert(1.0, s, in(types.I64(), pa))).Error().
			To(MatchError(units.ErrIncompatibleDimensions))
	})

	It("Should reject a time span that goes to a rate", func() {
		Expect(literal.Convert(1.0, s, in(types.I64(), hz))).Error().
			To(MatchError(units.ErrIncompatibleDimensions))
	})

	DescribeTable("Should keep each digit of an integer above 2^53",
		func(value any, from *types.Unit, target types.Type, want any) {
			parsed := MustSucceed(literal.Convert(value, from, target))
			Expect(parsed.Value).To(Equal(want))
		},
		Entry("a time span",
			telem.TimeSpan(9007199254740993), us, in(types.I64(), ns),
			telem.TimeSpan(9007199254740993000),
		),
		Entry("an int64",
			int64(-90071992547413), bar, in(types.I64(), pa),
			int64(-9007199254741300000),
		),
		Entry("a uint64",
			uint64(9007199254740993), khz, in(types.U64(), hz),
			uint64(9007199254740993000),
		),
	)

	DescribeTable("Should convert an integer as it converts a float",
		func(value any, from *types.Unit, target types.Type, want any, trunc bool) {
			parsed := MustSucceed(literal.Convert(value, from, target))
			Expect(parsed.Value).To(Equal(want))
			Expect(parsed.Truncated).To(Equal(trunc))
		},
		Entry("an integer with a remainder",
			int64(1500), ms, in(types.I64(), s), telem.TimeSpan(1), true),
		Entry("a rate to its period",
			int64(10), hz, in(types.I64(), ns), telem.TimeSpan(100000000), false),
		Entry("an integer to a float", int64(1500), ms, in(types.F64(), s), 1.5, false),
		Entry("a float", 2.5, s, in(types.I64(), ms), telem.TimeSpan(2500), false),
		Entry("a remainder far under the value", int64(10000000999), ns,
			in(types.I64(), us), telem.TimeSpan(10000000), true),
		Entry("a negative remainder far under the value", int64(-10000000999), ns,
			in(types.I64(), us), telem.TimeSpan(-10000000), true),
		Entry("a larger unit with no remainder", int64(10000000000), ns,
			in(types.I64(), us), telem.TimeSpan(10000000), false),
		Entry("a float with a remainder far under the value", 5999999999.0, ns,
			in(types.I32(), s), int32(5), true),
		Entry("a float that a factor leaves off a whole value", 15e9, ns,
			in(types.I64(), s), telem.TimeSpan(15), false),
		Entry("an integer through a factor with no whole inverse", int64(1000000001),
			inc, in(types.I64(), m), int64(25400000), true),
		Entry("a whole value through a factor with no whole inverse", int64(1000000000),
			inc, in(types.I64(), m), int64(25400000), false),
	)

	It("Should reject a product above i64", func() {
		Expect(
			literal.Convert(int64(math.MaxInt64/2), s, in(types.I64(), ns)),
		).Error().To(MatchError(ContainSubstring("out of range for i64")))
	})
})

type (
	namedUint  uint32
	namedFloat float64
)

var _ = Describe("Coerce", func() {
	seriesValue := []any{1.0, 2.0}

	DescribeTable("Should give a value the Go type of a literal of its type",
		func(value any, t types.Type, want any) {
			Expect(MustSucceed(literal.Coerce(value, t))).To(Equal(want))
		},
		Entry("a float as an i8", -128.0, types.I8(), int8(-128)),
		Entry("a float as an i16", -5.0, types.I16(), int16(-5)),
		Entry("a float as an i32", 5.0, types.I32(), int32(5)),
		Entry("a float as an i64", 5.0, types.I64(), int64(5)),
		Entry("a float as a u8", 255.0, types.U8(), uint8(255)),
		Entry("a float as a u16", 5.0, types.U16(), uint16(5)),
		Entry("a float as a u32", 5.0, types.U32(), uint32(5)),
		Entry("a float as a u64", 5.0, types.U64(), uint64(5)),
		Entry("a float above i64 as a u64", 0x1p63, types.U64(), uint64(1<<63)),
		Entry("an integer as an f32", 5, types.F32(), float32(5)),
		Entry("an unsigned integer as an f64", uint64(5), types.F64(), 5.0),
		Entry("a float as an f32", 0.1, types.F32(), float32(0.1)),
		Entry("an f32 as an f64", float32(0.5), types.F64(), 0.5),
		Entry("the largest u64", uint64(math.MaxUint64), types.U64(),
			uint64(math.MaxUint64)),
		Entry("an i64 above 2^53", int64(1<<53+1), types.I64(), int64(1<<53+1)),
		Entry("a float as a time span", 2.5e8, types.TimeSpan(),
			250*telem.Millisecond),
		Entry("an i64 as a time span", int64(250), types.TimeSpan(),
			telem.TimeSpan(250)),
		Entry("a time span", telem.Second, types.TimeSpan(), telem.Second),
		Entry("digits as an i64", "-9007199254740993", types.I64(),
			int64(-9007199254740993)),
		Entry("digits as a u64", "18446744073709551615", types.U64(),
			uint64(math.MaxUint64)),
		Entry("digits as a time span", "1000000000", types.TimeSpan(), telem.Second),
		Entry("a channel key", 1048577.0, types.Chan(types.F32()), uint32(1048577)),
		Entry("a named integer", namedUint(42), types.U32(), uint32(42)),
		Entry("a named float", namedFloat(42), types.U32(), uint32(42)),
		Entry("a pointer", new(42.0), types.U32(), uint32(42)),
		Entry("a bool", true, types.Bool(), true),
		Entry("zero as a bool", 0.0, types.Bool(), false),
		Entry("a number as a bool", 1, types.Bool(), true),
		Entry("text", "200", types.String(), "200"),
		Entry("the text of NaN", "NaN", types.F32(), "NaN"),
		Entry("NaN", math.NaN(), types.F64(), "NaN"),
		Entry("infinity", math.Inf(-1), types.F32(), "-Infinity"),
		Entry("a series", seriesValue, types.Series(types.F64()), seriesValue),
	)

	DescribeTable("Should refuse a value that the type cannot hold",
		func(value any, t types.Type, message string) {
			Expect(literal.Coerce(value, t)).Error().
				To(MatchError(ContainSubstring(message)))
		},
		Entry("an integer above the type", 300, types.U8(),
			"value 300 out of range for u8 (must be in [0, 255])"),
		Entry("a float above the type", 300.0, types.U8(),
			"value 300 out of range for u8 (must be in [0, 255])"),
		Entry("a negative number as unsigned", -1.0, types.U64(),
			"value -1 out of range for u64 (must be non-negative)"),
		Entry("a float above i64", 0x1p63, types.I64(), "out of range for i64"),
		Entry("a u64 above i64", uint64(1<<63), types.I64(),
			"value 9223372036854775808 out of range for i64"),
		Entry("a float above f32", 1e39, types.F32(), "out of range for f32"),
		Entry("a fraction", 200.5, types.U8(),
			"cannot convert non-integer float 200.500000 to u8"),
		Entry("a small fraction of a large number", 1234567890.5, types.I64(),
			"cannot convert non-integer float 1234567890.500000 to i64"),
		Entry("NaN as an integer", math.NaN(), types.I64(),
			"cannot convert non-integer float NaN to i64"),
		Entry("the text of NaN as an integer", "NaN", types.I64(),
			`cannot use "NaN" as i64`),
		Entry("digits above u64", "18446744073709551616", types.U64(),
			`cannot use "18446744073709551616" as u64`),
		Entry("digits as a small integer", "200", types.U8(), `cannot use "200" as u8`),
		Entry("digits as a float", "1.5", types.F64(), `cannot use "1.5" as f64`),
		Entry("a bool as a number", true, types.F64(), "cannot use true as f64"),
		Entry("a bool as an integer", true, types.U8(), "cannot use true as u8"),
		Entry("text as a bool", "true", types.Bool(), `cannot use "true" as bool`),
		Entry("a number as text", 5.0, types.String(), "cannot use 5 as str"),
		Entry("a digit string as a channel", "12", types.Chan(types.F32()),
			`cannot use "12" as u32`),
		Entry("no value", nil, types.U8(), "cannot use <nil> as u8"),
	)
})

var _ = Describe("Boolean literals", func() {
	It("Should parse true with no target type", func() {
		parsed := MustSucceed(literal.Parse(getLiteral("true"), types.Type{}))
		Expect(parsed.Value).To(BeTrue())
		Expect(parsed.Type).To(Equal(types.Bool()))
	})

	It("Should parse false with a bool target type", func() {
		parsed := MustSucceed(literal.Parse(getLiteral("false"), types.Bool()))
		Expect(parsed.Value).To(BeFalse())
		Expect(parsed.Type).To(Equal(types.Bool()))
	})

	It("Should reject a bool literal against a numeric target", func() {
		Expect(literal.Parse(getLiteral("true"), types.I32())).Error().
			To(MatchError(ContainSubstring("cannot assign bool to i32")))
	})
})

var _ = Describe("Diagnostic codes of literal errors", func() {
	codeOf := func(err error) diagnostics.ErrorCode {
		return diagnostics.Error(err, nil).Code
	}

	DescribeTable("Should mark a float that an integer type would truncate",
		func(target types.Type) {
			_, err := parseNumeric("1.5", target)
			Expect(errors.Is(err, literal.ErrTruncated)).To(BeTrue(), err)
			Expect(codeOf(err)).To(Equal(codes.InvalidLiteral.Code))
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

	DescribeTable("Should report a float that does not fit its type as an overflow",
		func(text string, target types.Type) {
			_, err := parseNumeric(text, target)
			Expect(err).To(MatchError(ContainSubstring("out of range")))
			Expect(codeOf(err)).To(Equal(codes.ConstantOverflow.Code))
		},
		Entry("i8", "300.0", types.I8()),
		Entry("i16", "40000.0", types.I16()),
		Entry("i32", "3000000000.0", types.I32()),
		Entry("u8", "300.0", types.U8()),
		Entry("u16", "70000.0", types.U16()),
		Entry("u32", "5000000000.0", types.U32()),
		Entry("i64 at 2^63", "9223372036854775808.0", types.I64()),
		Entry("u64 at 2^64", "18446744073709551616.0", types.U64()),
		Entry("f32", "1"+strings.Repeat("0", 40)+".0", types.F32()),
		Entry("i8 above i64", "10000000000000000000.0", types.I8()),
		Entry("i32 above i64", "10000000000000000000.0", types.I32()),
		Entry("u8 above i64", "10000000000000000000.0", types.U8()),
		Entry("u32 above i64", "10000000000000000000.0", types.U32()),
	)

	DescribeTable("Should keep a float at the bounds of an integer type",
		func(text string, target types.Type, want any) {
			Expect(MustSucceed(parseNumeric(text, target)).Value).To(Equal(want))
		},
		Entry("i8", "127.0", types.I8(), int8(math.MaxInt8)),
		Entry("i16", "32767.0", types.I16(), int16(math.MaxInt16)),
		Entry("i32", "2147483647.0", types.I32(), int32(math.MaxInt32)),
		Entry("i64", "9223372036854774784.0", types.I64(), int64(0x1p63-1024)),
		Entry("u8", "255.0", types.U8(), uint8(math.MaxUint8)),
		Entry("u16", "65535.0", types.U16(), uint16(math.MaxUint16)),
		Entry("u32", "4294967295.0", types.U32(), uint32(math.MaxUint32)),
		Entry("u64", "18446744073709549568.0", types.U64(), uint64(0x1p64-2048)),
	)

	DescribeTable(
		"Should report a unit literal that does not fit its type as an overflow",
		func(text string, target types.Type) {
			_, err := literal.Parse(getLiteral(text), target)
			Expect(err).To(MatchError(ContainSubstring("out of range")))
			Expect(codeOf(err)).To(Equal(codes.ConstantOverflow.Code))
		},
		Entry("i8", "300psi", types.I8()),
		Entry("i16", "40000psi", types.I16()),
		Entry("i32", "3000000000psi", types.I32()),
		Entry("u8", "300psi", types.U8()),
		Entry("u16", "70000psi", types.U16()),
		Entry("u32", "5000000000psi", types.U32()),
		Entry("f32", "1"+strings.Repeat("0", 40)+".0psi", types.F32()),
	)

	DescribeTable("Should report a negative constant below its type as an overflow",
		func(text string, target types.Type) {
			_, err := literal.ParseConst(
				MustSucceed(parser.ParseExpression(text)),
				target,
			)
			Expect(err).To(MatchError(ContainSubstring("out of range")))
			Expect(codeOf(err)).To(Equal(codes.ConstantOverflow.Code))
		},
		Entry("integer in i8", "-300", types.I8()),
		Entry("integer in i16", "-40000", types.I16()),
		Entry("integer in i32", "-3000000000", types.I32()),
		Entry("integer in u8", "-1", types.U8()),
		Entry("integer in u16", "-1", types.U16()),
		Entry("integer in u32", "-1", types.U32()),
		Entry("integer in u64", "-1", types.U64()),
		Entry("float in i8", "-300.0", types.I8()),
		Entry("float in i16", "-40000.0", types.I16()),
		Entry("float in i32", "-3000000000.0", types.I32()),
		Entry("float in u8", "-1.0", types.U8()),
		Entry("float in u16", "-1.0", types.U16()),
		Entry("float in u32", "-1.0", types.U32()),
		Entry("float in u64", "-1.0", types.U64()),
		Entry("unit literal in i8", "-300psi", types.I8()),
		Entry("unit literal in i16", "-40000psi", types.I16()),
		Entry("unit literal in i32", "-3000000000psi", types.I32()),
		Entry("unit literal in u8", "-1s", types.U8()),
		Entry("unit literal in u16", "-1s", types.U16()),
		Entry("unit literal in u32", "-1s", types.U32()),
		Entry("unit literal in u64", "-1s", types.U64()),
		Entry("float in i64", "-10000000000000000000.0", types.I64()),
		Entry("unit literal in i64", "-10000000000.0s", types.TimeSpan()),
	)

	It("Should report a missing expression as not a constant", func() {
		_, err := literal.ParseConst(nil, types.I64())
		Expect(err).To(MatchError(ContainSubstring("not a constant: expression")))
		Expect(codeOf(err)).To(Equal(codes.NotConstant.Code))
	})

	It("Should report a unit literal with a fraction in an integer type", func() {
		_, err := literal.Parse(getLiteral("1.5psi"), types.I32())
		Expect(err).To(MatchError(ContainSubstring("value has fractional part")))
		Expect(codeOf(err)).To(Equal(codes.InvalidLiteral.Code))
	})

	It("Should report a string with an invalid escape", func() {
		_, err := literal.ParseString(`"\u12"`, types.String())
		Expect(err).To(MatchError(ContainSubstring("invalid string literal")))
		Expect(codeOf(err)).To(Equal(codes.InvalidStringLiteral.Code))
	})
})
