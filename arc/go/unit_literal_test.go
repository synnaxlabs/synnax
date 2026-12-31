// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Unit literals in arithmetic", func() {
	// run runs source on one sample of x and returns the sample that it wrote to out.
	run := func(ctx SpecContext, source string, dt telem.DataType) telem.Series {
		GinkgoHelper()
		h := newFlowHarness(ctx, source, dt, dt)
		defer h.Close(ctx)
		h.Ingest(100, telem.NewSeriesFromAny(2, dt))
		h.Tick(ctx, telem.Millisecond)
		h.Tick(ctx, 2*telem.Millisecond)
		out, _ := h.Flush()
		written := out.Get(200).Series
		Expect(written).ToNot(BeEmpty())
		return written[0]
	}

	expectI64 := func(ctx SpecContext, body string, expected int) {
		GinkgoHelper()
		got := run(ctx, `
		func hold(a i64 ms) i64 {
			return i64(a)
		}
		func twice() i64 ms {
			return 1s * 2
		}
		func check() {v i64} i64 {
			`+body+`
		}
		x -> check() -> out`, telem.Int64T)
		Expect(got.Unmarshal[int64]()).To(Equal([]int64{int64(expected)}))
	}

	DescribeTable(
		"Should stop a conversion at the bounds of its type",
		expectI64,
		Entry("i8 declaration", "a i8 min := 3\ns i8 s := a\nreturn i64(s)", 127),
		Entry("negative i8", "a i8 min := -3\ns i8 s := a\nreturn i64(s)", -128),
		Entry("u8", "a u8 min := 5\ns u8 s := a\nreturn i64(s)", 255),
		Entry("i16", "a i16 min := 3\ns i16 ms := a\nreturn i64(s)", 32767),
		Entry("u16", "a u16 min := 3\ns u16 ms := a\nreturn i64(s)", 65535),
		Entry("u8 to i8", "a u8 min := 3\ns := i8 s(a)\nreturn i64(s)", 127),
		Entry("i16 to i8", "a i16 min := 3\ns := i8 s(a)\nreturn i64(s)", 127),
		Entry(
			"a reassignment",
			"a i8 min := 3\ns i8 s := 0s\ns = a\nreturn i64(s)",
			127,
		),
		Entry("not for math", "a i8 := 3\ns := a * 60\nreturn i64(s)", -76),
		Entry("a value in range", "a i8 min := 2\ns i8 s := a\nreturn i64(s)", 120),
		Entry("a wider type", "a i8 min := 3\ns := i64 s(a)\nreturn i64(s)", 180),
		Entry("a factor above the i32 range",
			"a i8 min := 3\ns i8 ns := a\nreturn i64(s)", 127),
		Entry("i16 to ns", "a i16 min := 3\ns i16 ns := a\nreturn i64(s)", 32767),
		Entry("u16 to ns", "a u16 min := 3\ns u16 ns := a\nreturn i64(s)", 65535),
		Entry("i32 to ns", "a i32 min := 3\ns i32 ns := a\nreturn i64(s)", 2147483647),
		Entry("u32 to ns", "a u32 min := 3\ns u32 ns := a\nreturn i64(s)", 4294967295),
		Entry("i32 to ms",
			"a i32 min := 100000\ns i32 ms := a\nreturn i64(s)", 2147483647),
		Entry("a factor above the i64 range",
			"a i8 GPa := 1\nb i32 pPa := i32 pPa(a)\nreturn i64(b)", 2147483647),
		Entry("a factor that is not whole",
			"a i8 psi := 100\nb i8 kPa := a\nreturn i64(b)", 127),
		Entry("a negative value and a factor that is not whole",
			"a i8 psi := -100\nb i8 kPa := a\nreturn i64(b)", -128),
		Entry("a large i32 to a larger unit",
			"a i32 ns := 2147483647\ns i32 s := a\nreturn i64(s)", 2),
		Entry("an i64 with a factor above the i64 range",
			"a i64 GPa := 1\nb i64 pPa := a\nreturn i64(b)", 9223372036854775807),
		Entry("an i64 with a divisor above the i64 range",
			"a i64 pPa := 9000000000000000000\nb i64 GPa := a\nreturn i64(b)", 0),
		Entry("a u32 time to a larger unit",
			"a u32 us := 3600000000\nb u32 h := a\nreturn i64(b)", 1),
		Entry("u16 psi to Pa", "a u16 psi := 10\nb u16 Pa := a\nreturn i64(b)", 65535),
		Entry("not for a 64-bit integer in a float type",
			"a i64 min := 200000000000000000\nb := f64 s(a)\n"+
				"if b > 11000000000000000000.0 { return 1 }\nreturn 0", 1),
		Entry("a sum of two units",
			"a i64 s := 9223372036854776\nb i64 ms := 0\nreturn i64(b + a)",
			9223372036854775807),
		Entry("not for an operand of a sum that fits",
			"a i64 s := 9223372036854776\nb i64 ms := -1000\nreturn i64(b + a)",
			9223372036854775000),
		Entry("a compound sum of two units",
			"a i64 s := 9223372036854776\nb i64 ms := 0\nb += a\nreturn i64(b)",
			9223372036854775807),
		Entry("not for an operand of a compound sum that fits",
			"a i64 s := 9223372036854776\nb i64 ms := -1000\nb += a\nreturn i64(b)",
			9223372036854775000),
		Entry("a compound sum with a smaller unit",
			"a i8 s := 120\nb i8 min := 127\nb += a\nreturn i64(b)", 127),
		Entry("not for a sum in one unit",
			"a i8 s := 127\nb i8 s := 1\nreturn i64(a + b)", -128),
		Entry("not for a literal, which has the unit of the variable",
			"a i8 s := 100\nreturn i64(a + 1min)", -96),
		Entry("a float in an integer type",
			"a f64 min := 3.5\nb := i8 s(a)\nreturn i64(b)", 127),
		Entry("a negative value in an unsigned type",
			"a i32 s := -3\nb := u64 ms(a)\nreturn i64(b)", 0),
		Entry(
			"a u64 in a signed type",
			"a u64 s := 9223372036854776\nb := i64 ms(a)\nreturn i64(b)",
			9223372036854775807,
		),
		Entry("a 64-bit operand of a quotient",
			"a i64 s := 9223372036854775807\nb i64 ms := 9223372036854775807\n"+
				"return i64(a / b)", 1),
		Entry("a u32 to a larger unit",
			"a u32 um := 4000000000\nb u32 km := a\nreturn i64(b)", 4),
		Entry(
			"not for an operand of a quotient",
			"a i8 min := 3\ns i8 s := 2\nreturn i64(a / s)",
			90,
		),
		Entry(
			"not in a comparison",
			"a i8 min := 3\ns i8 s := 100\nif a > s {\nreturn 1\n}\nreturn 0",
			1,
		),
	)

	DescribeTable(
		"Should use the values of two units before they wrap",
		func(ctx SpecContext, declarations, expression string, expected int) {
			body := declarations + "\nreturn i64(" + expression + ")"
			if strings.ContainsAny(expression, "<>=!") {
				body = declarations + "\nif " + expression + " {\nreturn 1\n}\nreturn 0"
			}
			expectI64(ctx, body, expected)
		},
		Entry("i8 with ns", "a i8 min := 3\nb i8 ns := 100", "a > b", 1),
		Entry("i8 with ns on the left", "a i8 min := 3\nb i8 ns := 100", "b < a", 1),
		Entry("a negative i8", "a i8 min := -3\nb i8 ns := 100", "a < b", 1),
		Entry("i8 equality", "a i8 min := 3\nb i8 ns := 0", "a == b", 0),
		Entry("i8 inequality", "a i8 min := 3\nb i8 ns := 0", "a != b", 1),
		Entry("u16 with ms", "a u16 min := 3\nb u16 ms := 50000", "a > b", 1),
		Entry("i32 with ms", "a i32 min := 100000\nb i32 ms := 1", "a > b", 1),
		Entry("u32 with ns", "a u32 d := 4000000000\nb u32 ns := 1", "a >= b", 1),
		Entry("i32 with a factor above the i64 range",
			"a i32 GPa := 2000000000\nb i32 pPa := 1", "a > b", 1),
		Entry("a factor that is not whole",
			"a i8 psi := 100\nb i8 kPa := 100", "a > b", 1),
		Entry("a quotient that fits", "a i32 min := 100000\nb i32 ms := 6000",
			"a / b", 1000000),
		Entry("a small divisor of a large unit", "a i8 min := 3\nb i8 ns := 100",
			"b / a", 0),
		Entry("a remainder of a large unit", "a i32 min := 100001\nb i32 ms := 7000",
			"a % b", 3000),
		Entry("a remainder by a large unit", "a i32 d := 2000000000\nb i32 ns := 7",
			"b % a", 7),
		Entry("a compound quotient", "a i8 min := 3\nb i8 s := 100\nb /= a", "b", 0),
		Entry("a compound remainder", "a i8 min := 3\nb i8 s := 100\nb %= a",
			"b", 100),
		Entry("a compound quotient of an element",
			"a i8 min := 3\nb series i8 s := [100]\nb[0] /= a", "b[0]", 0),
		Entry("a compound remainder of an element",
			"a i8 min := 3\nb series i8 s := [100]\nb[0] %= a", "b[0]", 100),
		Entry("a difference that fits", "a i8 min := 3\nb i8 s := 100", "a - b", 80),
	)

	DescribeTable(
		"Should convert a scalar in a larger unit to the unit of a series",
		func(ctx SpecContext, elem, expression string, expected int) {
			expectI64(ctx, "xs series "+elem+" ms := [500, 3000]\na "+elem+
				" s := 2\nn "+elem+" s := -2\nr := "+expression+
				"\nif r[1] {\nreturn 1\n}\nreturn 0", expected)
		},
		Entry("i64 series on the left", "i64", "xs > a", 1),
		Entry("i64 scalar on the left", "i64", "a > xs", 0),
		Entry("f64 series on the left", "f64", "xs > a", 1),
		Entry("f64 scalar on the left", "f64", "a > xs", 0),
		Entry("i32 series and a negative scalar", "i32", "xs < n", 0),
		Entry("a sum in i64", "i64", "(xs + a) > 4000", 1),
		Entry("a sum in f64", "f64", "(xs + a) > 4000", 1),
		Entry("a sum in i32 and a negative scalar", "i32", "(xs + n) == 1000", 1),
	)

	DescribeTable(
		"Should scale an integer expression one time",
		expectI64,
		Entry("a literal times a number", "s i64 ms := 1s * 2\nreturn i64(s)", 2000),
		Entry("two factors", "s i64 ms := 1s * 2 * 3\nreturn i64(s)", 6000),
		Entry("a factor on each side", "s i64 ms := 2 * 1s * 3\nreturn i64(s)", 6000),
		Entry("a quotient", "s i64 ms := 4s / 2\nreturn i64(s)", 2000),
		Entry("a negated literal", "s i64 ms := -1s * 2\nreturn i64(s)", -2000),
		Entry(
			"a factor in parentheses",
			"s i64 ms := 1s * (2 * 3)\nreturn i64(s)",
			6000,
		),
		Entry("a power as the factor", "s i64 ms := 1s * 2 ^ 2\nreturn i64(s)", 4000),
		Entry(
			"a product as the second term",
			"s i64 ms := 1s + 1s * 2\nreturn i64(s)",
			3000,
		),
		Entry("a number added to a literal", "s i64 ms := 1s + 5\nreturn i64(s)", 6000),
		Entry("microseconds", "s i64 us := 1ms * 2\nreturn i64(s)", 2000),
		Entry("minutes", "s i64 ms := 1min * 2\nreturn i64(s)", 120000),
		Entry("an i32 target", "s i32 ms := 1s * 2\nreturn i64(s)", 2000),
		Entry("a stateful variable", "s i64 ms $= 1s * 2\nreturn i64(s)", 2000),
		Entry(
			"a compound assignment",
			"s i64 ms := 1ms\ns += 1s * 2\nreturn i64(s)",
			2001,
		),
		Entry(
			"a sum with a variable",
			"s i64 ms := 500ms\nt := s + 1s * 2\nreturn i64(t)",
			2500,
		),
		Entry(
			"a comparison",
			"s i64 ms := 2500ms\nif s > 1s * 2 { return 1 }\nreturn 0",
			1,
		),
		Entry(
			"a series element",
			"s series i64 ms := [1s * 2]\nreturn i64(s[0])",
			2000,
		),
		Entry(
			"a write to a series element",
			"s series i64 ms := [1ms]\ns[0] = 1s * 2\nreturn i64(s[0])",
			2000,
		),
		Entry(
			"a product added to a series",
			"s series i64 ms := [1ms]\nt := s + 1s * 2\nreturn i64(t[0])",
			2001,
		),
		Entry("a return value", "return i64(twice())", 2000),
	)

	DescribeTable(
		"Should give a number the unit of a direct target",
		expectI64,
		Entry("a number times a literal", "s i64 ms := 2 * 1s\nreturn i64(s)", 2000),
		Entry("the unit of the target", "s i64 ms := 1ms * 2\nreturn i64(s)", 2),
		Entry("a reassignment", "s i64 ms := 1ms\ns = 1s * 2\nreturn i64(s)", 2000),
		Entry("an argument", "return hold(1s * 2)", 2000),
		Entry("a number with no unit", "s i64 ms := 5\nreturn i64(s)", 5),
		Entry(
			"a number added to a variable",
			"s i64 ms := 1ms\ns = s + 5\nreturn i64(s)",
			6,
		),
	)

	DescribeTable(
		"Should scale a float expression one time",
		func(ctx SpecContext, body string, expected float64) {
			got := run(ctx, `
			func check() {v f64} f64 {
				`+body+`
			}
			x -> check() -> out`, telem.Float64T)
			Expect(
				got.Unmarshal[float64](),
			).To(HaveExactElements(BeNumerically("~", expected, 1e-3)))
		},
		Entry("a time", "s f64 ms := 1s * 2\nreturn f64(s)", 2000.0),
		Entry("a quotient of a time", "s f64 ms := 1s / 2\nreturn f64(s)", 500.0),
		Entry("a pressure", "s f64 kPa := 1MPa * 2\nreturn f64(s)", 2000.0),
		Entry("psi", "s f64 Pa := 1psi * 2\nreturn f64(s)", 13789.514586),
		Entry("a length", "s f64 m := 1km * 2\nreturn f64(s)", 2000.0),
		Entry("a voltage", "s f64 mV := 1V * 2\nreturn f64(s)", 2000.0),
		Entry("a frequency", "s f64 Hz := 1kHz * 2\nreturn f64(s)", 2000.0),
		Entry(
			"a series product",
			"s series f64 ms := [1ms]\ns = s + [2] * 1s\nreturn f64(s[0])",
			2001.0,
		),
	)

	It("Should scale a top-level variable one time", func(ctx SpecContext) {
		got := run(ctx, `
		t i64 ms := 1s * 2
		func hold(a i64 ms) {v i64} i64 {
			return i64(a)
		}
		x -> hold(a=t) -> out`, telem.Int64T)
		Expect(got.Unmarshal[int64]()).To(Equal([]int64{2000}))
	})
})
