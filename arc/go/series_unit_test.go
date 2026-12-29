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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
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
		Entry("a literal of rates",
			"s series i64 ms := [10hz, 20hz]\nreturn i64(s[1])", 50),
		Entry("an added literal of rates",
			"m += [10hz, 20hz]\nreturn i64(m[1])", 52),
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
		Entry("a literal of rates", "return [10hz, 20hz]", 50),
		Entry("a negated literal of rates", "return -[10hz, 20hz]", -50),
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
		Entry("i64 that wraps", "i64", "9223372036854775807", "s", "ms", -1000.0),
		Entry("i64 that saturates",
			"i64", "9223372036854775807", "psi", "Pa", 9223372036854775807.0),
		Entry("u64 by a factor that is not whole", "u64", "5", "psi", "Pa", 34473.0),
		Entry("u64 that saturates",
			"u64", "18446744073709551615", "psi", "Pa", 18446744073709551615.0),
		Entry("i32 by a whole factor", "i32", "3", "s", "ms", 3000.0),
		Entry("i32 that wraps", "i32", "3000000", "s", "ms", -1294967296.0),
		Entry("i32 by a factor past i32", "i32", "-1", "min", "ns", -2147483648.0),
		Entry("i32 by a divisor past i32", "i32", "2147483647", "ns", "min", 0.0),
		Entry("u32 by a factor past i32", "u32", "1", "min", "ns", 4294967295.0),
		Entry("i16 by a divisor past i16", "i16", "32767", "us", "s", 0.0),
		Entry("i16 by a factor that is not whole", "i16", "5", "psi", "Pa", 32767.0),
		Entry("i8 by a divisor past i8", "i8", "-128", "ms", "s", 0.0),
		Entry("u8 by a divisor of 256 or more", "u8", "255", "ms", "s", 0.0),
		Entry("u8 by a factor that is not whole", "u8", "5", "psi", "Pa", 255.0),
		Entry("u16 by a whole factor", "u16", "2", "s", "ms", 2000.0),
		Entry("f64 to a smaller unit", "f64", "1.5", "s", "ms", 1500.0),
		Entry("f64 to a larger unit", "f64", "1500.0", "ms", "s", 1.5),
		Entry("f32 to a smaller unit", "f32", "1.5", "s", "ms", 1500.0),
		Entry("f32 to a larger unit", "f32", "1500.0", "ms", "s", 1.5000001192092896),
		Entry("f64 psi", "f64", "1.0", "psi", "kPa", 6.894757293168362),
	)

	// A narrow series holds its elements in their own type, so a product wraps.
	It("Should wrap a narrow element that a whole factor overflows", func(
		ctx SpecContext,
	) {
		expectI64(ctx, "b series i8 min := [3min]\ns series i8 s := b\n"+
			"return i64(s[0])", 180-256)
	})

	// No runtime can run a flow node that outputs a series yet, so this checks the
	// program and not a value.
	It("Should give a series argument of a flow the unit of its input", func(
		ctx SpecContext,
	) {
		program := compileWithModules(ctx, `
		func second(a series i64 ms) {v i64} i64 {
			return i64(a[1])
		}
		x -> second(a=[1s, 2s] * 2) -> out`, nil, channelSymbols(map[string]channelDef{
			"x":   {types.I64(), 100},
			"out": {types.I64(), 200},
		}))
		argument := MustBeOK(lo.Find(program.Functions, func(f ir.Function) bool {
			return len(f.Outputs) == 1 && f.Outputs[0].Type.Kind == types.KindSeries
		}))
		Expect(argument.Outputs[0].Type.String()).To(Equal("series i64 ms"))
	})
})
