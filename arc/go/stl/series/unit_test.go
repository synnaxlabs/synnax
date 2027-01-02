// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package series_test

import (
	"context"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units", func() {
	var (
		rt *testutil.Runtime
		ss *series.ProgramState
	)

	BeforeEach(func(ctx SpecContext) {
		rt = testutil.NewRuntime(ctx)
		DeferCleanup(func(ctx SpecContext) error { return rt.Close(ctx) })
		ss = series.NewProgramState()
		MustSucceed(series.NewHost(
			ctx, rt.Underlying(), ss, strings.NewProgramState(),
		))
		rt.Passthrough(ctx, "series")
	})

	callU32 := func(ctx context.Context, fn string, args ...uint64) uint32 {
		return testutil.AsU32(rt.Call(ctx, "series", fn, args...)[0])
	}

	order := func(
		ctx context.Context,
		suffix string,
		left, right telem.Series,
		leftFactor, rightFactor float64,
	) telem.Series {
		GinkgoHelper()
		got := MustBeOK(ss.Get(callU32(
			ctx, "order_"+suffix,
			testutil.U32(ss.Store(left)), testutil.U32(ss.Store(right)),
			testutil.F64(leftFactor), testutil.F64(rightFactor),
		)))
		Expect(got.DataType).To(Equal(telem.Int8T))
		return got
	}

	orderScalar := func(
		ctx context.Context,
		suffix string,
		left telem.Series,
		right uint64,
		leftFactor, rightFactor float64,
	) telem.Series {
		GinkgoHelper()
		return MustBeOK(ss.Get(callU32(
			ctx, "order_scalar_"+suffix,
			testutil.U32(ss.Store(left)), right,
			testutil.F64(leftFactor), testutil.F64(rightFactor),
		)))
	}

	Describe("order", func() {
		DescribeTable("Should order two values before one wraps",
			func(
				ctx SpecContext,
				suffix string,
				larger telem.Series,
				factor float64,
				smaller telem.Series,
				expected int,
			) {
				// A scalar crosses to the host as the low bits of an i32 or an i64.
				scalar := func(s telem.Series) uint64 {
					wide := make([]byte, 8)
					copy(wide, s.Data)
					return telem.ByteOrder.Uint64(wide)
				}
				forward := telem.NewSeriesV(int8(expected))
				mirrored := telem.NewSeriesV(int8(-expected))
				Expect(
					order(ctx, suffix, larger, smaller, factor, 1),
				).To(Equal(forward))
				Expect(
					order(ctx, suffix, smaller, larger, 1, factor),
				).To(Equal(mirrored))
				Expect(orderScalar(ctx, suffix, larger, scalar(smaller), factor, 1)).
					To(Equal(forward))
				Expect(orderScalar(ctx, suffix, smaller, scalar(larger), 1, factor)).
					To(Equal(mirrored))
			},
			Entry("i8", "i8",
				telem.NewSeriesV[int8](3), 60.0, telem.NewSeriesV[int8](100), 1),
			Entry("a negative i8", "i8",
				telem.NewSeriesV[int8](-3), 60.0, telem.NewSeriesV[int8](-100), -1),
			Entry("equal i8", "i8",
				telem.NewSeriesV[int8](2), 60.0, telem.NewSeriesV[int8](120), 0),
			Entry("the minimum of i8", "i8",
				telem.NewSeriesV[int8](-1), 128.0, telem.NewSeriesV[int8](-128), 0),
			Entry("zero by a factor above i8", "i8",
				telem.NewSeriesV[int8](0), 1e9, telem.NewSeriesV[int8](-1), 1),
			Entry("i8 by a factor that is not whole", "i8",
				telem.NewSeriesV[int8](100), 6.9, telem.NewSeriesV[int8](100), 1),
			Entry("a negative i8 by a factor that is not whole", "i8",
				telem.NewSeriesV[int8](-100), 6.9, telem.NewSeriesV[int8](-100), -1),
			Entry("i8 that truncates toward zero", "i8",
				telem.NewSeriesV[int8](-3), 1.5, telem.NewSeriesV[int8](-4), 0),
			Entry("u8", "u8",
				telem.NewSeriesV[uint8](5), 60.0, telem.NewSeriesV[uint8](44), 1),
			Entry("zero by a factor above u64", "u8",
				telem.NewSeriesV[uint8](0), 1e21, telem.NewSeriesV[uint8](0), 0),
			Entry("u8 by a factor that is not whole", "u8",
				telem.NewSeriesV[uint8](100), 6.9, telem.NewSeriesV[uint8](178), 1),
			Entry("i16", "i16",
				telem.NewSeriesV[int16](10), 60000.0, telem.NewSeriesV[int16](1000), 1),
			Entry(
				"u16",
				"u16",
				telem.NewSeriesV[uint16](
					3,
				),
				60000.0,
				telem.NewSeriesV[uint16](50000),
				1,
			),
			Entry(
				"i32",
				"i32",
				telem.NewSeriesV[int32](
					2000000000,
				),
				1e21,
				telem.NewSeriesV[int32](1),
				1,
			),
			Entry(
				"u32",
				"u32",
				telem.NewSeriesV[uint32](
					3,
				),
				6e10,
				telem.NewSeriesV[uint32](3906340864),
				1,
			),
			Entry("i64", "i64", telem.NewSeriesV[int64](math.MaxInt64), 1000.0,
				telem.NewSeriesV[int64](-1000), 1),
			Entry("a negative i64", "i64", telem.NewSeriesV[int64](math.MinInt64),
				1000.0, telem.NewSeriesV[int64](0), -1),
			Entry("the last bit of an i64", "i64",
				telem.NewSeriesV[int64](9223372036854775), 1000.0,
				telem.NewSeriesV[int64](9223372036854775001), -1),
			Entry("i64 by a factor above i64", "i64", telem.NewSeriesV[int64](1), 1e21,
				telem.NewSeriesV[int64](math.MaxInt64), 1),
			Entry("i64 by a factor that is not whole", "i64",
				telem.NewSeriesV[int64](math.MinInt64), 6894.8,
				telem.NewSeriesV[int64](math.MinInt64), -1),
			Entry("u64", "u64", telem.NewSeriesV[uint64](18446744073709552), 1000.0,
				telem.NewSeriesV[uint64](384), 1),
			Entry("u64 by a factor above i64", "u64", telem.NewSeriesV[uint64](1), 1e19,
				telem.NewSeriesV[uint64](10000000000000000000), 0),
			Entry("u64 by a factor that is not whole", "u64",
				telem.NewSeriesV[uint64](math.MaxUint64), 6894.8,
				telem.NewSeriesV[uint64](math.MaxUint64), 1),
		)

		It("Should order each sample", func(ctx SpecContext) {
			samples := telem.NewSeriesV[int8](1, 2, 3)
			expected := telem.NewSeriesV[int8](-1, 0, 1)
			Expect(order(
				ctx, "i8", samples, telem.NewSeriesV[int8](61, 120, 127), 60, 1,
			)).To(Equal(expected))
			Expect(orderScalar(ctx, "i8", samples, testutil.U32(120), 60, 1)).
				To(Equal(expected))
		})

		It("Should give an empty series for an empty series", func(ctx SpecContext) {
			empty := telem.NewSeriesV[int8]()
			Expect(order(ctx, "i8", empty, empty, 60, 1).Len()).To(BeZero())
			Expect(orderScalar(ctx, "i8", empty, 1, 1, 60).Len()).To(BeZero())
		})

		It("Should trap for two series of different lengths", func(ctx SpecContext) {
			Expect(func() {
				callU32(
					ctx, "order_i8",
					testutil.U32(ss.Store(telem.NewSeriesV[int8](1, 2))),
					testutil.U32(ss.Store(telem.NewSeriesV[int8](1))),
					testutil.F64(60), testutil.F64(1),
				)
			}).To(PanicWith(ContainSubstring("length mismatch in comparison")))
		})

		DescribeTable("Should return handle 0 for a missing series",
			func(ctx SpecContext, name string) {
				Expect(callU32(
					ctx, name, testutil.U32(999), testutil.U32(999),
					testutil.F64(60), testutil.F64(1),
				)).To(BeZero())
			},
			Entry("order", "order_i8"),
			Entry("order_scalar", "order_scalar_i8"),
		)
	})

	Describe("calculations", func() {
		// calculate returns the result of left op right, where a series of one sample
		// can also be a scalar.
		calculate := func(
			ctx context.Context,
			fn string,
			left, right uint64,
			leftFactor, rightFactor float64,
		) (result telem.Series, overflows bool) {
			GinkgoHelper()
			result = MustBeOK(ss.Get(callU32(
				ctx, fn, left, right,
				testutil.F64(leftFactor), testutil.F64(rightFactor),
			)))
			return result, ss.TakeUnitOverflow()
		}
		stored := func(s telem.Series) uint64 { return testutil.U32(ss.Store(s)) }

		DescribeTable("Should stop only a result that does not fit",
			func(
				ctx SpecContext,
				fn string,
				left, right telem.Series,
				leftFactor, rightFactor float64,
				expected telem.Series,
				expectOverflow bool,
			) {
				got, overflows := calculate(
					ctx, "unit_series_"+fn, stored(left), stored(right),
					leftFactor, rightFactor,
				)
				Expect(got.DataType).To(Equal(expected.DataType))
				Expect(got.Data).To(Equal(expected.Data))
				Expect(overflows).To(Equal(expectOverflow))
			},
			Entry("i8 sum", "add_i8",
				telem.NewSeriesV[int8](3, -3, 1), telem.NewSeriesV[int8](1, 1, 1),
				60.0, 1.0, telem.NewSeriesV[int8](127, -128, 61), true),
			Entry("an i8 operand that does not fit in a sum that does", "add_i8",
				telem.NewSeriesV[int8](-100), telem.NewSeriesV[int8](3), 1.0, 60.0,
				telem.NewSeriesV[int8](80), false),
			Entry("i16 difference", "sub_i16",
				telem.NewSeriesV[int16](1), telem.NewSeriesV[int16](10), 1.0, 6000.0,
				telem.NewSeriesV[int16](math.MinInt16), true),
			Entry("i32 product", "mul_i32",
				telem.NewSeriesV[int32](math.MaxInt32, 2),
				telem.NewSeriesV[int32](math.MaxInt32, -3), 1e9, 1.0,
				telem.NewSeriesV[int32](math.MaxInt32, math.MinInt32), true),
			Entry("i64 sum", "add_i64",
				telem.NewSeriesV[int64](0), telem.NewSeriesV[int64](9223372036854776),
				1.0, 1000.0, telem.NewSeriesV[int64](math.MaxInt64), true),
			Entry("an i64 operand that does not fit in a sum that does", "add_i64",
				telem.NewSeriesV[int64](-1000),
				telem.NewSeriesV[int64](9223372036854776), 1.0, 1000.0,
				telem.NewSeriesV[int64](9223372036854775000), false),
			Entry("i64 by a factor past its range", "sub_i64",
				telem.NewSeriesV[int64](0, 0), telem.NewSeriesV[int64](1, 0),
				1.0, 1e21, telem.NewSeriesV[int64](math.MinInt64, 0), true),
			Entry("i64 by a factor that is not whole", "add_i64",
				telem.NewSeriesV[int64](5, -5, math.MaxInt64),
				telem.NewSeriesV[int64](1, 1, 1), 6894.757293168, 1.0,
				telem.NewSeriesV[int64](34474, -34472, math.MaxInt64), true),
			Entry("u8 difference below 0", "sub_u8",
				telem.NewSeriesV[uint8](1, 100), telem.NewSeriesV[uint8](1, 1),
				1.0, 60.0, telem.NewSeriesV[uint8](0, 40), true),
			Entry("u16 sum", "add_u16",
				telem.NewSeriesV[uint16](100), telem.NewSeriesV[uint16](0),
				1000.0, 1.0, telem.NewSeriesV[uint16](math.MaxUint16), true),
			Entry("u32 sum", "add_u32",
				telem.NewSeriesV[uint32](5), telem.NewSeriesV[uint32](0),
				1e9, 1.0, telem.NewSeriesV[uint32](math.MaxUint32), true),
			Entry("u64 difference just below 0", "sub_u64",
				telem.NewSeriesV[uint64](18446744073709551000),
				telem.NewSeriesV[uint64](18446744073709552), 1.0, 1000.0,
				telem.NewSeriesV[uint64](0), true),
			Entry("u64 sum", "add_u64",
				telem.NewSeriesV[uint64](math.MaxUint64),
				telem.NewSeriesV[uint64](1), 1.0, 1000.0,
				telem.NewSeriesV[uint64](math.MaxUint64), true),
			Entry("an empty series", "add_i64",
				telem.NewSeriesV[int64](), telem.NewSeriesV[int64](), 60.0, 1.0,
				telem.NewSeriesV[int64](), false),
		)

		It("Should calculate with a scalar on the right", func(ctx SpecContext) {
			got, overflows := calculate(
				ctx, "unit_element_sub_i8",
				stored(telem.NewSeriesV[int8](1, 3)), testutil.I64(-10), 60, 1,
			)
			Expect(got.Unmarshal[int8]()).To(Equal([]int8{70, 127}))
			Expect(overflows).To(BeTrue())
		})

		It("Should calculate with a scalar on the left", func(ctx SpecContext) {
			got, overflows := calculate(
				ctx, "unit_element_rsub_i8",
				testutil.I64(-10), stored(telem.NewSeriesV[int8](1, 3)), 1, 60,
			)
			Expect(got.Unmarshal[int8]()).To(Equal([]int8{-70, -128}))
			Expect(overflows).To(BeTrue())
		})

		It("Should trap for two series of different lengths", func(ctx SpecContext) {
			Expect(func() {
				calculate(
					ctx, "unit_series_add_i8",
					stored(telem.NewSeriesV[int8](1, 2)),
					stored(telem.NewSeriesV[int8](1)), 60, 1,
				)
			}).To(PanicWith(ContainSubstring("length mismatch in addition")))
		})

		DescribeTable("Should return handle 0 for a missing series",
			func(ctx SpecContext, fn string, left, right uint64) {
				Expect(callU32(
					ctx, fn, left, right, testutil.F64(60), testutil.F64(1),
				)).To(BeZero())
			},
			Entry(nil, "unit_series_add_i8", uint64(999), uint64(999)),
			Entry(nil, "unit_element_add_i8", uint64(999), uint64(1)),
			Entry(nil, "unit_element_radd_i8", uint64(1), uint64(999)),
		)
	})

	Describe("widen and narrow", func() {
		DescribeTable("Should convert to i64 and back, and wrap on the way back",
			func(
				ctx SpecContext,
				suffix string,
				samples, widened, wide, narrowed telem.Series,
			) {
				convert := func(name string, s telem.Series) telem.Series {
					GinkgoHelper()
					return MustBeOK(ss.Get(
						callU32(ctx, name+suffix, testutil.U32(ss.Store(s))),
					))
				}
				Expect(convert("widen_", samples)).To(Equal(widened))
				Expect(convert("narrow_", wide)).To(Equal(narrowed))
			},
			Entry("i8", "i8",
				telem.NewSeriesV[int8](-128, 127), telem.NewSeriesV[int64](-128, 127),
				telem.NewSeriesV[int64](180, -180), telem.NewSeriesV[int8](-76, 76)),
			Entry("i16", "i16",
				telem.NewSeriesV[int16](-32768), telem.NewSeriesV[int64](-32768),
				telem.NewSeriesV[int64](40000), telem.NewSeriesV[int16](-25536)),
			Entry("i32", "i32",
				telem.NewSeriesV[int32](math.MinInt32),
				telem.NewSeriesV[int64](math.MinInt32),
				telem.NewSeriesV[int64](6000000000),
				telem.NewSeriesV[int32](1705032704)),
			Entry("u8", "u8",
				telem.NewSeriesV[uint8](255), telem.NewSeriesV[int64](255),
				telem.NewSeriesV[int64](300, -1), telem.NewSeriesV[uint8](44, 255)),
			Entry("u16", "u16",
				telem.NewSeriesV[uint16](65535), telem.NewSeriesV[int64](65535),
				telem.NewSeriesV[int64](70000), telem.NewSeriesV[uint16](4464)),
			Entry("u32", "u32",
				telem.NewSeriesV[uint32](math.MaxUint32),
				telem.NewSeriesV[int64](math.MaxUint32),
				telem.NewSeriesV[int64](-1),
				telem.NewSeriesV[uint32](math.MaxUint32)),
		)

		It("Should return handle 0 for a missing series", func(ctx SpecContext) {
			Expect(callU32(ctx, "widen_i8", testutil.U32(999))).To(BeZero())
		})
	})
})
