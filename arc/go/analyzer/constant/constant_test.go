// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package constant_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/constant"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/testutil"
)

var channels = []symbol.Symbol{
	{Name: "ch", Kind: symbol.KindChannel, Type: types.Chan(types.F32()), ID: 10},
	{Name: "ich", Kind: symbol.KindChannel, Type: types.Chan(types.I32()), ID: 11},
	{Name: "sch", Kind: symbol.KindChannel, Type: chanIn("s"), ID: 12},
	{Name: "cold", Kind: symbol.KindChannel, Type: chanIn("pK"), ID: 13},
}

// chanIn returns an i8 channel in the unit name.
func chanIn(name string) types.Type {
	return types.Chan(types.WithUnit(types.I8(), lo.Must(units.Resolve(name))))
}

func analyze(bCtx SpecContext, source string) diagnostics.Diagnostics {
	GinkgoHelper()
	prog := MustSucceed(parser.Parse(source))
	ctx := context.NewRoot(bCtx, prog, NewRoot(nil, channels...))
	analyzer.AnalyzeProgram(ctx)
	return *ctx.Diagnostics
}

func inFunc(body string) string { return "func f() {\n" + body + "\n}" }

func expectDiagnostic(
	diags diagnostics.Diagnostics,
	code diagnostics.ErrorCode,
	message string,
) {
	GinkgoHelper()
	Expect(diags).To(HaveLen(1), diags.String())
	Expect(diags[0].Code).To(Equal(code))
	Expect(diags[0].Message).To(Equal(message))
}

// bounds holds the decimal edges of an integer type.
type bounds struct {
	typ                      string
	belowMin, min, minPlus1  string
	maxMinus1, max, aboveMax string
}

var integerBounds = []bounds{
	{"i8", "-129", "-128", "-127", "126", "127", "128"},
	{"i16", "-32769", "-32768", "-32767", "32766", "32767", "32768"},
	{
		"i32",
		"-2147483649", "-2147483648", "-2147483647",
		"2147483646", "2147483647", "2147483648",
	},
	{
		"i64",
		"-9223372036854775809", "-9223372036854775808", "-9223372036854775807",
		"9223372036854775806", "9223372036854775807", "9223372036854775808",
	},
	{"u8", "-1", "0", "1", "254", "255", "256"},
	{"u16", "-1", "0", "1", "65534", "65535", "65536"},
	{"u32", "-1", "0", "1", "4294967294", "4294967295", "4294967296"},
	{
		"u64",
		"-1", "0", "1",
		"18446744073709551614", "18446744073709551615", "18446744073709551616",
	},
}

func boundEntries(build func(b bounds) TableEntry) []TableEntry {
	entries := make([]TableEntry, len(integerBounds))
	for i, b := range integerBounds {
		entries[i] = build(b)
	}
	return entries
}

var _ = Describe("Check", func() {
	DescribeTable(
		"operators",
		func(bCtx SpecContext, body string, code diagnostics.ErrorCode, msg string) {
			expectDiagnostic(analyze(bCtx, inFunc(body)), code, msg)
		},
		Entry("+", "x i8 := 100 + 28", codes.ConstantOverflow.Code,
			"constant overflow: 128 overflows i8"),
		Entry("-", "x i8 := -100 - 29", codes.ConstantOverflow.Code,
			"constant overflow: -129 overflows i8"),
		Entry("*", "x i8 := 16 * 8", codes.ConstantOverflow.Code,
			"constant overflow: 128 overflows i8"),
		Entry(
			"/ of the minimum by -1",
			"x i8 := -128 / -1",
			codes.ConstantOverflow.Code,
			"constant overflow: 128 overflows i8",
		),
		Entry("/ by zero", "x := 5 / 0", codes.DivisionByZero.Code,
			"integer division by zero"),
		Entry("% by zero", "x := 5 % 0", codes.DivisionByZero.Code,
			"division by zero: integer modulo by zero"),
		Entry("unary - of the signed minimum", "x := -i8(-128)",
			codes.ConstantOverflow.Code, "constant overflow: 128 overflows i8"),
		Entry("unary - of an unsigned value", "x := -u8(1)",
			codes.ConstantOverflow.Code, "constant overflow: -1 overflows u8"),
		Entry("unary - of an unsigned literal", "x u8 := -1",
			codes.ConstantOverflow.Code, "constant overflow: -1 overflows u8"),
		Entry("^", "x i8 := 2 ^ 7", codes.ConstantOverflow.Code,
			"constant overflow: 128 overflows i8"),
		Entry("^ with a large exponent", "x := 2 ^ 100", codes.ConstantOverflow.Code,
			"constant overflow: 2^100 overflows i64"),
		Entry("a double-negated literal in a cast", "x := i8(--100) + i8(100)",
			codes.ConstantOverflow.Code, "constant overflow: 200 overflows i8"),
		Entry("an intermediate result", "x i8 := 100 + 100 - 100",
			codes.ConstantOverflow.Code, "constant overflow: 200 overflows i8"),
		Entry(
			"i64 minimum divided by -1",
			"x := (-9223372036854775807 - 1) / -1",
			codes.ConstantOverflow.Code,
			"constant overflow: 9223372036854775808 overflows i64",
		),
	)

	DescribeTable("upper bound",
		func(bCtx SpecContext, b bounds) {
			Expect(analyze(bCtx, inFunc(fmt.Sprintf(
				"x %s := %s + 1", b.typ, b.maxMinus1,
			)))).To(BeEmpty())
			expectDiagnostic(
				analyze(bCtx, inFunc(fmt.Sprintf("x %s := %s + 1", b.typ, b.max))),
				codes.ConstantOverflow.Code,
				fmt.Sprintf("constant overflow: %s overflows %s", b.aboveMax, b.typ),
			)
		},
		boundEntries(func(b bounds) TableEntry { return Entry(b.typ, b) }),
	)

	DescribeTable("lower bound",
		func(bCtx SpecContext, b bounds) {
			Expect(analyze(bCtx, inFunc(fmt.Sprintf(
				"x %s := %s - 1", b.typ, b.minPlus1,
			)))).To(BeEmpty())
			expectDiagnostic(
				analyze(bCtx, inFunc(fmt.Sprintf("x %s := %s - 2", b.typ, b.minPlus1))),
				codes.ConstantOverflow.Code,
				fmt.Sprintf("constant overflow: %s overflows %s", b.belowMin, b.typ),
			)
		},
		boundEntries(func(b bounds) TableEntry { return Entry(b.typ, b) }),
	)

	DescribeTable("literal bounds",
		func(bCtx SpecContext, b bounds) {
			Expect(analyze(bCtx, inFunc(fmt.Sprintf(
				"x %s := %s\ny %s := %s", b.typ, b.min, b.typ, b.max,
			)))).To(BeEmpty())
			expectDiagnostic(
				analyze(bCtx, inFunc(fmt.Sprintf("x %s := %s", b.typ, b.aboveMax))),
				codes.ConstantOverflow.Code,
				fmt.Sprintf("constant overflow: %s overflows %s", b.aboveMax, b.typ),
			)
		},
		boundEntries(func(b bounds) TableEntry { return Entry(b.typ, b) }),
	)

	DescribeTable("positions",
		func(bCtx SpecContext, template string) {
			expectDiagnostic(
				analyze(bCtx, fmt.Sprintf(template, "100 + 100")),
				codes.ConstantOverflow.Code,
				"constant overflow: 200 overflows i8",
			)
			expectDiagnostic(
				analyze(bCtx, fmt.Sprintf(template, "1 / 0")),
				codes.DivisionByZero.Code,
				"integer division by zero",
			)
		},
		Entry("flow variable", "x i8 := %s"),
		Entry("function variable", inFunc("x i8 := %s")),
		Entry("stateful variable", inFunc("x i8 $= %s")),
		Entry("stage variable", `sequence main() {
    stage a {
        x i8 := %s
        true => next
    }
}
true => main()`),
		Entry("call input", `func g(a i8) {v f32} i8 {
    return a
}
ch -> g(a=%s)`),
		Entry("return value", "func f() i8 {\n    return %s\n}"),
	)

	It("Should check format string placeholders", func(bCtx SpecContext) {
		expectDiagnostic(
			analyze(bCtx, inFunc(`s := f"{i8(100) + i8(100)}"`)),
			codes.ConstantOverflow.Code,
			"constant overflow: 200 overflows i8",
		)
		expectDiagnostic(
			analyze(bCtx, inFunc(`s := f"{1 / 0}"`)),
			codes.DivisionByZero.Code,
			"integer division by zero",
		)
	})

	It("Should report each failed operation in one expression", func(bCtx SpecContext) {
		diags := analyze(bCtx, "func g(a i64) i64 {\n    return a\n}\n"+
			inFunc("x := (1 / 0) + g(2 % 0) + -(100 * 100000000000000000)"))
		Expect(diags).To(HaveLen(3), diags.String())
		Expect(diags[0].Message).To(Equal("integer division by zero"))
		Expect(
			diags[1].Message,
		).To(Equal("division by zero: integer modulo by zero"))
		Expect(diags[2].Message).To(Equal(
			"constant overflow: 10000000000000000000 overflows i64",
		))
	})

	DescribeTable("nested parentheses",
		func(bCtx SpecContext, body string, code diagnostics.ErrorCode, msg string) {
			expectDiagnostic(analyze(bCtx, inFunc(body)), code, msg)
		},
		Entry("division by zero", "x := (1 + (2 * (3 / (0))))",
			codes.DivisionByZero.Code, "integer division by zero"),
		Entry("overflow", "x i8 := ((64) + ((32 + (32))))",
			codes.ConstantOverflow.Code, "constant overflow: 128 overflows i8"),
		Entry("constant part of a non-constant expression", "x i32 := ich + (1 / 0)",
			codes.DivisionByZero.Code, "integer division by zero"),
	)

	DescribeTable("a known value with a unit that does not fit",
		func(bCtx SpecContext, body, msg string) {
			diags := analyze(bCtx, inFunc(body))
			expectDiagnostic(diags, codes.UnitPrecisionLoss.Code,
				"unit precision loss: "+msg)
			Expect(diags.Ok()).To(BeTrue())
		},
		Entry("a sum of two units", "x i8 s := 1min + 100s", "160 s overflows i8"),
		Entry("a sum of one unit", "x i8 s := 100s + 100s", "200 s overflows i8"),
		Entry("a sum below the minimum", "x i8 s := 1s - 3min", "-179 s overflows i8"),
		Entry("a negated value", "x i8 s := -(100s + 100s)", "200 s overflows i8"),
		Entry("a product with a number", "x i8 s := 2 * 100s", "200 s overflows i8"),
		Entry("a quotient of two units", "x i8 := 3min / 1s", "180 overflows i8"),
		Entry("a dividend that does not convert", "x i64 := 200000d / 1000000ns",
			"17280000000000000000 ns overflows i64"),
		Entry("a write of a sum", "x i8 s := 1min + 2min",
			"3 min is 180 s, which overflows i8"),
		Entry("an assignment", "x i8 s := 0s\nx = 1min + 2min",
			"3 min is 180 s, which overflows i8"),
		Entry("a variable", "y i8 min := 3\nx i8 s := y",
			"3 min is 180 s, which overflows i8"),
		Entry("a variable of a variable", "z i8 min := 3\ny := z\nx i8 s := y",
			"3 min is 180 s, which overflows i8"),
		Entry("a variable that takes the unit of its type",
			"y i8 min := 2 + 1\nx i8 s := y", "3 min is 180 s, which overflows i8"),
		Entry("a cast in another unit", "y := i8 s(2min) + 8s", "128 s overflows i8"),
		Entry("an element of a series", "x series i8 s := [1min + 100s]",
			"160 s overflows i8"),
		Entry("a value that is not known, by a factor above the maximum",
			"y i8 K := 1\ny = 2\nx i8 pK := y",
			"each value in K except 0 overflows i8 in pK"),
		Entry("a series that is not known, by a factor above the maximum",
			"y series i8 K := [1]\ny = [2]\nx series i8 pK := y",
			"each value in K except 0 overflows i8 in pK"),
		Entry("an assignment of a series that is not known",
			"y series i8 K := [1]\nx series i8 pK := [1]\nx = y",
			"each value in K except 0 overflows i8 in pK"),
		Entry("a variable whose own value does not fit",
			"y i8 s := 1min + 2min\nx i8 s := y + 1s",
			"3 min is 180 s, which overflows i8"),
		Entry("a write to a channel", "y i8 min := 3\nsch = y",
			"3 min is 180 s, which overflows i8"),
		Entry("a write to a channel of a value that is not known",
			"y i8 K := 1\ny = 2\ncold = y",
			"each value in K except 0 overflows i8 in pK"),
	)

	It("Should warn for a sum that meets in the smaller unit", func(bCtx SpecContext) {
		// The write to the larger unit also truncates.
		Expect(analyze(bCtx, inFunc("x i64 d := 200000d + 1ns"))).To(
			ContainElement(HaveField("Message",
				"unit precision loss: 17280000000000000001 ns overflows i64",
			)),
		)
	})

	It("Should warn for a value in a larger unit", func(bCtx SpecContext) {
		// The write to the larger unit also truncates.
		Expect(analyze(bCtx, inFunc("y i32 s := 60000\nx i8 min := y"))).To(
			ContainElement(HaveField("Message",
				"unit precision loss: 60000 s is 1000 min, which overflows i8",
			)),
		)
	})

	DescribeTable("only the error of a value with the wrong type",
		func(bCtx SpecContext, body string) {
			diags := analyze(bCtx, inFunc(body))
			Expect(diags).To(HaveLen(1), diags.String())
			Expect(diags[0].Code).To(Equal(codes.TypeMismatch.Code))
		},
		Entry("a variable", "z i64 := 200\ny i8 := z\nx i8 := y + 1"),
		Entry("a number with a fraction", "x i64 ms := 1.5s"),
	)

	Describe("Check", func() {
		var ctx context.Context[parser.IProgramContext]
		BeforeEach(func(bCtx SpecContext) {
			prog := MustSucceed(parser.Parse(inFunc("x := 1")))
			ctx = context.NewRoot(bCtx, prog, NewRoot(nil))
		})
		write := func(expr parser.IExpressionContext) context.UnitWrite {
			return context.UnitWrite{
				AST:    ctx.AST,
				Expr:   expr,
				Source: types.WithUnit(types.I8(), lo.Must(units.Resolve("K"))),
				Target: types.WithUnit(types.I8(), lo.Must(units.Resolve("pK"))),
			}
		}

		It("Should warn once for a write that analysis records two times", func() {
			ctx.Values.Writes = []context.UnitWrite{write(nil), write(nil)}
			constant.Check(ctx, ctx.AST)
			expectDiagnostic(*ctx.Diagnostics, codes.UnitPrecisionLoss.Code,
				"unit precision loss: each value in K except 0 overflows i8 in pK")
		})

		It("Should leave a literal to analysis", func() {
			literal := MustSucceed(parser.ParseExpression("3K"))
			ctx.Values.Writes = []context.UnitWrite{write(literal)}
			constant.Check(ctx, ctx.AST)
			Expect(*ctx.Diagnostics).To(BeEmpty())
		})
	})

	It("Should leave a negated literal to the compiler", func(bCtx SpecContext) {
		diags := analyze(bCtx, inFunc("x i8 s := -3min"))
		Expect(diags).To(BeEmpty(), diags.String())
	})

	DescribeTable("each element of a series that fails",
		func(bCtx SpecContext, body string, messages ...string) {
			diags := analyze(bCtx, inFunc(body))
			Expect(lo.Map(diags, func(d diagnostics.Diagnostic, _ int) string {
				return d.Message
			})).To(ConsistOf(messages), diags.String())
		},
		Entry("two conversions", "x series i8 s := [1min + 2min, 2min + 1min]",
			"unit precision loss: 3 min is 180 s, which overflows i8",
			"unit precision loss: 3 min is 180 s, which overflows i8"),
		Entry("a conversion and a division by zero",
			"x series i8 s := [1min + 2min, 1 / 0]",
			"unit precision loss: 3 min is 180 s, which overflows i8",
			"integer division by zero"),
		Entry("a conversion before a value that is not known",
			"y i8 s := 1s\ny = 2s\nx series i8 s := [1min + 2min, y]",
			"unit precision loss: 3 min is 180 s, which overflows i8"),
		Entry("two sums", "x series i8 := [100 + 28, 100 + 29]",
			"constant overflow: 128 overflows i8",
			"constant overflow: 129 overflows i8"),
	)

	It("Should warn for an argument", func(bCtx SpecContext) {
		expectDiagnostic(
			analyze(bCtx, "func g(a i8 s) {\n}\nfunc f() {\ng(1min + 2min)\n}"),
			codes.UnitPrecisionLoss.Code,
			"unit precision loss: 3 min is 180 s, which overflows i8",
		)
	})

	It("Should warn for a returned value", func(bCtx SpecContext) {
		expectDiagnostic(
			analyze(bCtx, "func f() i8 s {\nreturn 1min + 2min\n}"),
			codes.UnitPrecisionLoss.Code,
			"unit precision loss: 3 min is 180 s, which overflows i8",
		)
	})

	DescribeTable("no warning for a value with a unit",
		func(bCtx SpecContext, body string) {
			Expect(analyze(bCtx, inFunc(body))).To(BeEmpty())
		},
		Entry("a sum that fits", "x i8 s := 1min + 60s"),
		Entry("a write that fits", "x i8 s := 1min + 1min"),
		Entry("the minimum", "x i8 s := -1min - 68s"),
		Entry("a variable that fits", "y i8 min := 2\nx i8 s := y"),
		Entry("a variable that an assignment writes",
			"y i8 min := 3\ny = 1\nx i8 s := y"),
		Entry("a variable that a compound assignment writes",
			"y i8 min := 3\ny += 1min\nx i8 s := y"),
		Entry("a remainder by a larger unit",
			"a i8 min := 3\nb i8 s := 100\nb %= a"),
		Entry("a remainder of an element by a larger unit",
			"a i8 min := 3\nb series i8 s := [100]\nb[0] %= a"),
		Entry("a stateful variable", "y i8 min $= 3\nx i8 s := y"),
		Entry("a factor above the maximum on zero", "y i8 K := 0\nx i8 pK := y"),
		Entry("a variable with no unit", "y i8 := 100\nx := y + 100"),
		Entry("a zero divisor in a variable", "y := 0\nx := 1 / y"),
		Entry("a zero divisor of a value with a unit", "x := 1min / 0"),
		Entry("a product of two units", "x := 100m * 100s"),
		Entry("a power", "x := (2m) ^ 2"),
		Entry("a float", "x f32 s := 1min + 100s"),
		Entry("a float that converts", "y f32 min := 3\nx f32 s := y"),
	)

	DescribeTable("elements of a series",
		func(bCtx SpecContext, body string, code diagnostics.ErrorCode, msg string) {
			expectDiagnostic(analyze(bCtx, inFunc(body)), code, msg)
		},
		Entry("a series and a scalar", "s series i8 := [1, 100] + 100",
			codes.ConstantOverflow.Code, "constant overflow: 200 overflows i8"),
		Entry("a scalar and a series", "s series u8 := 1 - [1, 2]",
			codes.ConstantOverflow.Code, "constant overflow: -1 overflows u8"),
		Entry("two series", "s series i8 := [1, 16] * [1, 8]",
			codes.ConstantOverflow.Code, "constant overflow: 128 overflows i8"),
		Entry("a negated series", "s series i8 := -([-128] + 0)",
			codes.ConstantOverflow.Code, "constant overflow: 128 overflows i8"),
		Entry("a negated unsigned series", "s series u8 := -[0, 1]",
			codes.InvalidOperand.Code,
			"invalid operand: operator - not supported for type series u8"),
		Entry("parentheses", "s series i8 := ([100] + 27) + 1",
			codes.ConstantOverflow.Code, "constant overflow: 128 overflows i8"),
		Entry("an assignment", "s series i8 := [1]\ns = [100] + 100",
			codes.ConstantOverflow.Code, "constant overflow: 200 overflows i8"),
		Entry("an element that overflows", "s series i8 := [1, 100 + 28] + 1",
			codes.ConstantOverflow.Code, "constant overflow: 128 overflows i8"),
		Entry("division by zero", "s series i64 := [1] / 0",
			codes.DivisionByZero.Code, "integer division by zero"),
		Entry("modulo by a zero element", "s series i64 := [1, 2] % [1, 0]",
			codes.DivisionByZero.Code, "division by zero: integer modulo by zero"),
	)

	DescribeTable("accepted expressions",
		func(bCtx SpecContext, body string) {
			Expect(analyze(bCtx, inFunc(body))).To(BeEmpty())
		},
		Entry("a power in range", "x i8 := 2 ^ 6"),
		Entry("a negative remainder", "x := 7 % -3"),
		Entry("nested parentheses in range", "x i8 := ((64) + ((31 + (32))))"),
		Entry("float division by zero", "x := 1.0 / 0.0"),
		Entry("integer literals with a float type", "x f32 := 1 / 0"),
		Entry("a large float power", "x := 2.0 ^ 2000.0"),
		Entry("a narrowing cast", "x := u8(300)"),
		Entry("a literal above i64 in a u64 cast", "x := u64(18446744073709551615)"),
		Entry("a negated literal in a cast", "x := i8(-128)"),
		Entry("a double-negated literal in a cast", "x := i8(--100) - i8(100)"),
		Entry("a channel read divided by zero", "x := ich / 0"),
		Entry("a channel read that can overflow", "x i32 := ich + 2147483647"),
		Entry("a variable divisor of zero", "y := 0\nx := 1 / y"),
		Entry("a series in range", "s series i8 := [100, -100] + 27"),
		Entry("a negated series in range", "s series i8 := -[127, 0]"),
		Entry("a series with an element that is not constant",
			"x i8 := 100\ns series i8 := [x] + 100"),
		Entry("a series with an element that an assignment writes",
			"x i8 := 100\nx = 1\ns series i8 := [x] + 100"),
		Entry("a variable that holds a channel read", "y := ich\nx := y + 1"),
		Entry("an empty series", "y := []\nz := y + 1"),
		Entry("a float series divided by zero", "s series f32 := [1] / 0"),
		Entry("a series of a cast", "s series i8 := [i8(100)] + 1"),
	)
})
