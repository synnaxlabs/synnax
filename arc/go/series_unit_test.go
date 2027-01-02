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
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Units of a series", func() {
	// run runs source on one sample of x and returns the sample that it wrote to out.
	run := func(ctx SpecContext, source string, dt telem.DataType) telem.Series {
		GinkgoHelper()
		h := newFlowHarness(ctx, source, dt, dt)
		defer h.Close(ctx)
		h.Ingest(100, telem.NewSeriesFromAny(2, dt))
		h.Tick(ctx, telem.Millisecond)
		out, _ := h.Flush()
		written := out.Get(200).Series
		Expect(written).ToNot(BeEmpty())
		return written[0]
	}

	expectI64 := func(ctx SpecContext, body string, expected int) {
		GinkgoHelper()
		got := run(ctx, `
		func second(a series i64 ms) i64 {
			return i64(a[1])
		}
		func check() {v i64} i64 {
			a := [1s, 2s]
			m := [1ms, 2ms]
			`+body+`
		}
		x -> check() -> out`, telem.Int64T)
		Expect(got.Unmarshal[int64]()).To(Equal([]int64{int64(expected)}))
	}

	DescribeTable(
		"Should convert a series that is written",
		expectI64,
		Entry("a literal", "s series i64 ms := [1s, 2s]\nreturn i64(s[1])", 2000),
		Entry("a literal times a number",
			"s series i64 ms := [1s, 2s] * 2\nreturn i64(s[1])", 4000),
		Entry("a number times a literal",
			"s series i64 ms := 2 * [1s, 2s]\nreturn i64(s[1])", 4000),
		Entry(
			"a negated literal",
			"s series i64 ms := -[1s, 2s]\nreturn i64(s[1])",
			-2000,
		),
		Entry("a literal in parentheses",
			"s series i64 ms := ([1s, 2s])\nreturn i64(s[1])", 2000),
		Entry("a number that a literal adds",
			"s series i64 ms := [1s, 2s] + 500\nreturn i64(s[1])", 502000),
		Entry("a literal divided in its own unit",
			"s series i64 ms := [1s, 3s] / 2\nreturn i64(s[1])", 1000),
		Entry("a literal plus a literal",
			"s series i64 ms := [1s, 2s] + [1s, 1s]\nreturn i64(s[1])", 3000),
		Entry("a literal in the unit of the target plus a number",
			"s series i64 ms := [1ms, 2ms] + 500\nreturn i64(s[1])", 502),
		Entry("a number series times a literal",
			"s series i64 ms := [1, 2] * 1s\nreturn i64(s[1])", 2000),
		Entry("a variable", "s series i64 ms := a\nreturn i64(s[1])", 2000),
		Entry("a variable times a number",
			"s series i64 ms := a * 2\nreturn i64(s[1])", 4000),
		Entry("a number times a variable",
			"s series i64 ms := 2 * a\nreturn i64(s[1])", 4000),
		Entry("a slice", "s series i64 ms := a[1:]\nreturn i64(s[0])", 2000),
		Entry("a stateful literal product",
			"s series i64 ms $= [1s, 2s] * 2\nreturn i64(s[1])", 4000),
		Entry("a stateful variable", "s series i64 ms $= a\nreturn i64(s[1])", 2000),
		Entry("an assigned literal", "m = [1s, 2s]\nreturn i64(m[1])", 2000),
		Entry("an assigned product", "m = [1s, 2s] * 2\nreturn i64(m[1])", 4000),
		Entry("an assigned variable", "m = a\nreturn i64(m[1])", 2000),
		Entry("a stateful variable that is assigned",
			"s series i64 ms $= [1ms, 2ms]\ns = a\nreturn i64(s[1])", 2000),
		Entry("a literal argument", "return second([1s, 2s])", 2000),
		Entry("a product argument", "return second([1s, 2s] * 2)", 4000),
		Entry("a variable argument", "return second(a)", 2000),
		Entry("a larger unit, which truncates",
			"b := [1500ms, 2999ms]\ns series i64 s := b\nreturn i64(s[1])", 2),
		Entry("a larger unit, which truncates toward zero",
			"b := [1500ms, -2999ms]\ns series i64 s := b\nreturn i64(s[1])", -2),
		Entry("a factor that is not whole",
			"b := [1psi, 5psi]\ns series i64 Pa := b\nreturn i64(s[1])", 34473),
		Entry("the empty series",
			"b := a[2:]\ns series i64 ms := b\nreturn len(s)", 0),
		Entry("without a change to the source",
			"s series i64 ms := a\ns[1] = 7ms\nreturn i64(a[1])", 2),
		Entry("the same unit", "s series i64 s := a\nreturn i64(s[1])", 2),
	)

	DescribeTable("Should convert a series that a func returns",
		func(ctx SpecContext, body string, expected int) {
			got := run(ctx, `
			func made() series i64 ms {
				`+body+`
			}
			func check() {v i64} i64 {
				s := made()
				return i64(s[1])
			}
			x -> check() -> out`, telem.Int64T)
			Expect(got.Unmarshal[int64]()).To(Equal([]int64{int64(expected)}))
		},
		Entry("a literal", "return [1s, 2s]", 2000),
		Entry("a product", "return [1s, 2s] * 2", 4000),
		Entry("a number that a literal adds", "return [1s, 2s] + 500", 502000),
		Entry("a variable", "a := [1s, 2s]\nreturn a", 2000),
	)

	DescribeTable("Should convert a series in a calculation",
		expectI64,
		Entry("two series", "s := a + m\nreturn i64(s[1])", 2002),
		Entry("two series, the smaller unit first",
			"s := m + a\nreturn i64(s[1])", 2002),
		Entry("two literals", "s := [1s, 2s] + [1ms, 2ms]\nreturn i64(s[1])", 2002),
		Entry("a difference", "s := a - m\nreturn i64(s[1])", 1998),
		Entry("a remainder", "s := a % [300ms, 300ms]\nreturn i64(s[1])", 200),
		Entry("a quotient", "s := a / [500ms, 500ms]\nreturn i64(s[1])", 4),
		Entry("a quotient of literals with no unit in the target",
			"s series i64 := [1s, 2s] / [500ms, 500ms]\nreturn s[1]", 4),
		Entry("an assigned quotient of literals",
			"s series i64 := [1, 1]\ns = [1s, 2s] / [500ms, 500ms]\nreturn s[1]", 4),
		Entry("a quotient of literals",
			"s := [1s, 2s] / [500ms, 500ms]\nreturn i64(s[1])", 4),
		Entry("a quotient of literals by a scalar",
			"s series i64 := [1s, 2s] / 500ms\nreturn s[1]", 4),
		Entry("a series and a scalar", "s := a + 5ms\nreturn i64(s[1])", 2005),
		Entry("a scalar and a series", "s := 5ms + a\nreturn i64(s[1])", 2005),
		Entry("a sum of two units into a third",
			"s series i64 us := a + m\nreturn i64(s[1])", 2002000),
		Entry("a factor that is not whole",
			"s := [1psi, 5psi] + 1Pa\nreturn i64(s[1])", 34474),
		Entry("a factor that is not whole in the second series",
			"s := [1Pa, 1Pa] + [1psi, 5psi]\nreturn i64(s[1])", 34474),
		Entry(
			"a comparison of two series",
			"s := a > [2500ms, 1500ms]\nif s[1] and not s[0] { return 1 }\nreturn 0",
			1,
		),
		Entry("a comparison with a scalar",
			"s := a > 1500ms\nif s[1] and not s[0] { return 1 }\nreturn 0", 1),
		Entry("a scalar compared with a series",
			"s := 1500ms < a\nif s[1] and not s[0] { return 1 }\nreturn 0", 1),
		Entry("equal series",
			"s := a == [1000ms, 2000ms]\nif s[0] and s[1] { return 1 }\nreturn 0", 1),
		Entry(
			"a comparison by a factor that is not whole",
			"s := [1psi, 5psi] > 7000Pa\nif s[1] and not s[0] { return 1 }\nreturn 0",
			1,
		),
		Entry("a compound sum with a series", "m += a\nreturn i64(m[1])", 2002),
		Entry("a compound sum with a literal", "m += [1s, 2s]\nreturn i64(m[1])", 2002),
		Entry("a compound sum with a product",
			"m += [1s, 2s] * 2\nreturn i64(m[1])", 4002),
		Entry("a compound difference", "m -= a\nreturn i64(m[1])", -1998),
		Entry("a compound remainder",
			"s series i64 ms := [2500ms, 2500ms]\ns %= a\nreturn i64(s[1])", 500),
		Entry("a compound sum into a larger unit",
			"a += [1500ms, 1500ms]\nreturn i64(a[1])", 3),
		Entry("a compound sum with a scalar", "m += 1s\nreturn i64(m[1])", 1002),
		Entry("a compound sum of a stateful series",
			"s series i64 ms $= [1ms, 2ms]\ns += a\nreturn i64(s[1])", 2002),
	)

	// Each conversion gives the same value for a series as for a scalar.
	DescribeTable("Should convert an element as it converts a scalar",
		func(ctx SpecContext, kind, value, from, to string, expected float64) {
			for _, body := range []string{
				"a " + kind + " " + from + " := " + value + "\n" +
					"s " + kind + " " + to + " := a\nreturn f64(s)",
				"a series " + kind + " " + from + " := [" + value + "]\n" +
					"s series " + kind + " " + to + " := a\nreturn f64(s[0])",
				"a series " + kind + " " + from + " := [" + value + "]\n" +
					"b := a * 1\ns series " + kind + " " + to + " := b\nreturn f64(s[0])",
			} {
				got := run(ctx, `
				func check() {v f64} f64 {
					`+body+`
				}
				x -> check() -> out`, telem.Float64T)
				Expect(got.Unmarshal[float64]()).To(Equal([]float64{expected}), body)
			}
		},
		Entry("i64 by a whole factor", "i64", "3", "s", "ms", 3000.0),
		Entry("i64 by a whole divisor", "i64", "-2999", "ms", "s", -2.0),
		Entry("i64 by a factor that is not whole", "i64", "-5", "psi", "Pa", -34473.0),
		Entry("i64 past its bound",
			"i64", "9223372036854775807", "s", "ms", 9223372036854775807.0),
		Entry("i64 past its bound by a factor that is not whole",
			"i64", "9223372036854775807", "psi", "Pa", 9223372036854775807.0),
		Entry("u64 by a factor that is not whole", "u64", "5", "psi", "Pa", 34473.0),
		Entry("u64 past its bound",
			"u64", "18446744073709551615", "psi", "Pa", 18446744073709551615.0),
		Entry("i32 by a whole factor", "i32", "3", "s", "ms", 3000.0),
		Entry("i32 past its bound", "i32", "3000000", "s", "ms", 2147483647.0),
		Entry("i8 past its lower bound", "i8", "-3", "min", "s", -128.0),
		Entry("i32 by a divisor past i32", "i32", "2147483647", "ns", "min", 0.0),
		Entry("i16 by a divisor past i16", "i16", "32767", "us", "s", 0.0),
		Entry("i8 by a divisor past i8", "i8", "-128", "ms", "s", 0.0),
		Entry("u8 by a divisor of 256 or more", "u8", "255", "ms", "s", 0.0),
		Entry("u16 by a whole factor", "u16", "2", "s", "ms", 2000.0),
		Entry("f64 to a smaller unit", "f64", "1.5", "s", "ms", 1500.0),
		Entry("f64 to a larger unit", "f64", "1500.0", "ms", "s", 1.5),
		Entry("f32 to a smaller unit", "f32", "1.5", "s", "ms", 1500.0),
		Entry("f32 to a larger unit", "f32", "1500.0", "ms", "s", 1.5000001192092896),
		Entry("f64 psi", "f64", "1.0", "psi", "kPa", 6.894757293168362),
	)

	comparisons := []string{">", "<", ">=", "<=", "==", "!="}

	// An operator on two units gives the same result for two numbers, for two series,
	// and for a series and a number.
	forms := [][2]string{{"a", "b"}, {"xs", "ys"}, {"xs", "b"}, {"a", "ys"}}

	operands := func(kind, left, right string) string {
		var declarations strings.Builder
		for _, operand := range [][3]string{{"a", "xs", left}, {"b", "ys", right}} {
			value, unit, _ := strings.Cut(operand[2], " ")
			fmt.Fprintf(
				&declarations,
				"%[1]s %[3]s %[4]s := %[5]s\n%[2]s series %[3]s %[4]s := [%[5]s]\n",
				operand[0], operand[1], kind, unit, value,
			)
		}
		return declarations.String()
	}

	DescribeTable("Should compare the values of two units before they wrap",
		func(ctx SpecContext, kind, left, right string, order int) {
			var (
				body     strings.Builder
				expected []string
			)
			body.WriteString(operands(kind, left, right) + "r := 0\n")
			for i, op := range comparisons {
				holds := []bool{
					order > 0, order < 0, order >= 0, order <= 0, order == 0, order != 0,
				}[i]
				for j, form := range forms {
					bit := i*len(forms) + j
					value := form[0] + " " + op + " " + form[1]
					if j == 0 {
						fmt.Fprintf(&body, "if %s { r = r + %d }\n", value, 1<<bit)
					} else {
						fmt.Fprintf(
							&body,
							"s%d := %s\nif s%d[0] { r = r + %d }\n",
							bit, value, bit, 1<<bit,
						)
					}
					if holds {
						expected = append(expected, value)
					}
				}
			}
			got := run(ctx, `
			func check() {v i64} i64 {
				`+body.String()+`
				return r
			}
			x -> check() -> out`, telem.Int64T).Unmarshal[int64]()
			Expect(got).To(HaveLen(1))
			var actual []string
			for i, op := range comparisons {
				for j, form := range forms {
					if got[0]&(1<<(i*len(forms)+j)) != 0 {
						actual = append(actual, form[0]+" "+op+" "+form[1])
					}
				}
			}
			Expect(actual).To(Equal(expected))
		},
		Entry(nil, "i8", "3 min", "100 s", 1),
		Entry(nil, "i8", "100 s", "3 min", -1),
		Entry(nil, "i8", "-3 min", "-100 s", -1),
		Entry(nil, "i8", "1 min", "60 s", 0),
		Entry(nil, "i8", "3 min", "0 ns", 1),
		Entry(nil, "i8", "0 min", "-1 ns", 1),
		Entry(nil, "i8", "100 psi", "100 kPa", 1),
		Entry(nil, "i8", "-100 psi", "100 kPa", -1),
		Entry(nil, "u8", "5 min", "44 s", 1),
		Entry(nil, "u8", "0 min", "0 s", 0),
		Entry(nil, "i16", "10 min", "1000 ms", 1),
		Entry(nil, "i16", "-32768 min", "32767 ms", -1),
		Entry(nil, "u16", "3 min", "50000 ms", 1),
		Entry(nil, "u16", "10 psi", "3411 Pa", 1),
		Entry(nil, "i32", "100000 min", "1705032704 ms", 1),
		Entry(nil, "i32", "2000000000 GPa", "1 pPa", 1),
		Entry(nil, "i32", "-2147483648 h", "2147483647 ns", -1),
		Entry(nil, "u32", "4000000000 d", "1 ns", 1),
		Entry(nil, "u32", "3 min", "3906340864 ns", 1),
		Entry(nil, "i64", "9223372036854775807 s", "-1000 ms", 1),
		Entry(nil, "i64", "-1000 ms", "9223372036854775807 s", -1),
		Entry(nil, "i64", "-9223372036854775808 s", "0 ms", -1),
		Entry(nil, "i64", "10000000000 s", "9223372036854775807 ns", 1),
		Entry(nil, "i64", "-10000000000 s", "-9223372036854775808 ns", -1),
		Entry(nil, "i64", "9223372036854775 s", "9223372036854775001 ms", -1),
		Entry(nil, "i64", "9223372036854775 s", "9223372036854775000 ms", 0),
		Entry(nil, "i64", "-3 min", "-180 s", 0),
		Entry(nil, "i64", "1 GPa", "9223372036854775807 pPa", 1),
		Entry(nil, "i64", "-1 GPa", "-9223372036854775808 pPa", -1),
		Entry(nil, "i64", "0 GPa", "0 pPa", 0),
		Entry(nil, "i64", "9223372036854775807 psi", "9223372036854775807 Pa", 1),
		Entry(nil, "i64", "-9223372036854775808 psi", "-9223372036854775808 Pa", -1),
		Entry(nil, "i64", "5 psi", "34473 Pa", 0),
		Entry(nil, "i64", "34474 Pa", "5 psi", 1),
		Entry(nil, "u64", "18446744073709551615 s", "18446744073709551615 ms", 1),
		Entry(nil, "u64", "18446744073709552 s", "384 ms", 1),
		Entry(nil, "u64", "18446744073709551 s", "18446744073709551615 ms", -1),
		Entry(nil, "u64", "1 GPa", "18446744073709551615 pPa", 1),
		Entry(nil, "u64", "18446744073709551615 psi", "18446744073709551615 Pa", 1),
	)

	DescribeTable("Should calculate with the exact values of two units",
		func(ctx SpecContext, kind, left, op, right string, expected int) {
			for _, form := range forms {
				value := form[0] + " " + op + " " + form[1]
				if form != forms[0] {
					value = "(" + value + ")[0]"
				}
				got := run(ctx, `
				func check() {v i64} i64 {
					`+operands(kind, left, right)+`
					return i64(`+value+`)
				}
				x -> check() -> out`, telem.Int64T).Unmarshal[int64]()
				Expect(got).To(Equal([]int64{int64(expected)}), "%s", value)
			}
		},
		Entry(nil, "i8", "3 min", "+", "1 s", 127),
		Entry(nil, "i8", "3 min", "-", "1 s", 127),
		Entry(nil, "i8", "3 min", "*", "1 s", 127),
		Entry(nil, "i8", "1 s", "-", "3 min", -128),
		Entry(nil, "i8", "-100 s", "+", "3 min", 80),
		Entry(nil, "i8", "3 min", "*", "0 s", 0),
		Entry(nil, "i8", "3 min", "/", "2 s", 90),
		Entry(nil, "i8", "-3 min", "/", "2 s", -90),
		Entry(nil, "i8", "100 s", "/", "3 min", 0),
		Entry(nil, "i8", "3 min", "/", "1 s", -76),
		Entry(nil, "i8", "3 min", "%", "100 s", 80),
		Entry(nil, "i8", "-3 min", "%", "100 s", -80),
		Entry(nil, "i8", "100 s", "%", "3 min", 100),
		Entry(nil, "i8", "100 psi", "+", "1 kPa", 127),
		Entry(nil, "i8", "100 psi", "/", "100 kPa", 6),
		Entry(nil, "i8", "100 psi", "%", "100 kPa", 89),
		Entry(nil, "u8", "5 min", "/", "100 s", 3),
		Entry(nil, "u8", "5 min", "%", "200 s", 100),
		Entry(nil, "u8", "5 min", "-", "1 s", 255),
		Entry(nil, "u8", "1 s", "-", "1 min", 0),
		Entry(nil, "u8", "5 min", "-", "200 s", 100),
		Entry(nil, "i16", "10 min", "/", "10000 ms", 60),
		Entry(nil, "i16", "10 min", "%", "7000 ms", 5000),
		Entry(nil, "u16", "3 min", "/", "50000 ms", 3),
		Entry(nil, "u16", "3 min", "%", "50000 ms", 30000),
		Entry(nil, "i32", "100000 min", "/", "6000 ms", 1000000),
		Entry(nil, "i32", "100001 min", "%", "7000 ms", 3000),
		Entry(nil, "i32", "7 ns", "%", "2000000000 d", 7),
		Entry(nil, "i32", "-2147483648 h", "+", "1 ns", -2147483648),
		Entry(nil, "u32", "3 min", "/", "4000000000 ns", 45),
		Entry(nil, "u32", "3 min", "%", "3906340864 ns", 308320256),
		Entry(nil, "i64", "-1000 ms", "+", "9223372036854776 s", 9223372036854775000),
		Entry(nil, "i64", "0 ms", "+", "9223372036854776 s", 9223372036854775807),
		Entry(nil, "i64", "0 ms", "-", "9223372036854776 s", -9223372036854775808),
		Entry(nil, "i64", "9223372036854775807 psi", "+", "1 Pa", 9223372036854775807),
		Entry(nil, "i64", "5 s", "/", "300 ms", 16),
		Entry(nil, "i64", "5 s", "%", "300 ms", 200),
	)

	DescribeTable("Should calculate a compound operator with the exact values",
		func(ctx SpecContext, kind, op string, expected int) {
			for _, form := range forms {
				target := form[0]
				result := target
				if target == "xs" {
					result = "xs[0]"
				}
				if target == "a" && form[1] == "ys" {
					continue
				}
				got := run(ctx, `
				func check() {v i64} i64 {
					`+operands(kind, "100 s", "3 min")+
					target+" "+op+" "+form[1]+`
					return i64(`+result+`)
				}
				x -> check() -> out`, telem.Int64T).Unmarshal[int64]()
				Expect(got).To(Equal([]int64{int64(expected)}), "%s", target+op+form[1])
			}
		},
		Entry(nil, "i8", "+=", 127),
		Entry(nil, "i8", "-=", -80),
		Entry(nil, "i8", "%=", 100),
		Entry(nil, "i8", "/=", 0),
		Entry(nil, "i32", "%=", 100),
		Entry(nil, "i64", "%=", 100),
	)

	DescribeTable("Should stop an element of 32 bits or less at its bounds",
		func(ctx SpecContext, elem string, value int, from, to string, expected int) {
			expectI64(ctx, fmt.Sprintf(
				"b series %s %s := [%d]\ns series %s %s := b\nreturn i64(s[0])",
				elem, from, value, elem, to,
			), expected)
		},
		Entry(nil, "i8", 3, "min", "s", 127),
		Entry(nil, "i8", -3, "min", "s", -128),
		Entry(nil, "i8", 3, "min", "ns", 127),
		Entry(nil, "i16", 3, "min", "ns", 32767),
		Entry(nil, "i16", -3, "min", "ns", -32768),
		Entry(nil, "i32", 3, "min", "ns", 2147483647),
		Entry(nil, "i32", -3, "min", "ns", -2147483648),
		Entry(nil, "i32", 2147483647, "h", "ns", 2147483647),
		Entry(nil, "i32", 2000000, "h", "ns", 2147483647),
		Entry(nil, "i32", 100000, "min", "ms", 2147483647),
		Entry(nil, "i32", 1, "GPa", "pPa", 2147483647),
		Entry(nil, "i32", 2147483647, "ns", "s", 2),
		Entry(nil, "u32", 4000000000, "um", "km", 4),
		Entry(nil, "u32", 3600000000, "us", "h", 1),
		Entry(nil, "u8", 3, "min", "ns", 255),
		Entry(nil, "u16", 3, "min", "ns", 65535),
		Entry(nil, "u32", 3, "min", "ns", 4294967295),
		Entry(nil, "i8", 100, "psi", "kPa", 127),
		Entry(nil, "i8", -100, "psi", "kPa", -128),
		Entry(nil, "u8", 100, "psi", "kPa", 255),
		Entry(nil, "i16", 5, "psi", "Pa", 32767),
		Entry(nil, "u16", 10, "psi", "Pa", 65535),
	)
})
