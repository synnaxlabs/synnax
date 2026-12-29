// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"fmt"
	"math"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Convert", func() {
	It("Should fail a series of a data type that it does not know", func() {
		s := telem.Series{DataType: telem.DataType("float16"), Data: []byte{1, 2, 3, 4}}
		Expect(telem.Convert(s, telem.Float64T)).Error().
			To(MatchError("cannot convert a float16 series to float64"))
	})

	DescribeTable("Should convert the samples of a series to a data type",
		func(s telem.Series, dt telem.DataType, expected telem.Series) {
			Expect(MustSucceed(telem.Convert(s, dt))).To(MatchSeries(expected))
		},
		Entry("int16 to float64",
			telem.NewSeriesV[int16](-1, 300),
			telem.Float64T,
			telem.NewSeriesV[float64](-1, 300),
		),
		Entry("float64 to int32, truncating",
			telem.NewSeriesV(1.9, -1.9),
			telem.Int32T,
			telem.NewSeriesV[int32](1, -1),
		),
		Entry("int64 to float64, losing integers above 2^53",
			telem.NewSeriesV[int64](1<<53+1),
			telem.Float64T,
			telem.NewSeriesV[float64](1<<53),
		),
		Entry("uint8 to boolean",
			telem.NewSeriesV[uint8](0, 2),
			telem.BooleanT,
			telem.NewSeriesV(false, true),
		),
		Entry("boolean to float32",
			telem.NewSeriesV(true, false),
			telem.Float32T,
			telem.NewSeriesV[float32](1, 0),
		),
		Entry("timestamp to int64",
			telem.NewSeriesV[telem.TimeStamp](-1, telem.SecondTS),
			telem.Int64T,
			telem.NewSeriesV[int64](-1, int64(telem.SecondTS)),
		),
		Entry("float32 to timestamp",
			telem.NewSeriesV[float32](2),
			telem.TimestampT,
			telem.NewSeriesV[telem.TimeStamp](2),
		),
	)

	It("Should convert a uuid series to the canonical text of each value", func() {
		a, b := uuid.New(), uuid.New()
		s := telem.NewSeriesV(a, b)
		s.Alignment, s.Clock = 10, 7
		expected := telem.NewSeriesV(a.String(), b.String())
		expected.Alignment, expected.Clock = 10, 7
		Expect(MustSucceed(telem.Convert(s, telem.StringT))).To(MatchSeries(expected))
	})

	It("Should parse the canonical text of each uuid of a string series", func() {
		a, b := uuid.New(), uuid.New()
		s := telem.NewSeriesV(a.String(), b.String())
		s.Alignment, s.Clock = 10, 7
		expected := telem.NewSeriesV(a, b)
		expected.Alignment, expected.Clock = 10, 7
		Expect(MustSucceed(telem.Convert(s, telem.UUIDT))).To(MatchSeries(expected))
	})

	DescribeTable("Should fail on a string that is not the canonical text of a uuid",
		func(text string) {
			s := telem.NewSeriesV(uuid.New().String(), text)
			Expect(telem.Convert(s, telem.UUIDT)).Error().To(MatchError(
				fmt.Sprintf("value %q of a string series is not a uuid", text),
			))
		},
		Entry("text", "not-a-uuid"),
		Entry("braces", "{f81d4fae-7dec-11d0-a765-00a0c91e6bf6}"),
		Entry("a URN", "urn:uuid:f81d4fae-7dec-11d0-a765-00a0c91e6bf6"),
		Entry("no hyphens", "f81d4fae7dec11d0a76500a0c91e6bf6"),
		Entry("an empty string", ""),
	)

	DescribeTable("Should convert between string and JSON as they are",
		func(from, to telem.DataType) {
			s := telem.Series{
				DataType:  from,
				Data:      telem.NewSeriesV(`{"a":1}`).Data,
				Alignment: 10,
			}
			converted := MustSucceed(telem.Convert(s, to))
			Expect(converted.DataType).To(Equal(to))
			Expect(converted.Alignment).To(Equal(telem.Alignment(10)))
			Expect(&converted.Data[0]).To(BeIdenticalTo(&s.Data[0]))
		},
		Entry("string to JSON", telem.StringT, telem.JSONT),
		Entry("JSON to string", telem.JSONT, telem.StringT),
	)

	It("Should keep every other field of the series", func() {
		s := telem.NewSeriesV[int16](1, 2)
		s.Alignment, s.AlignmentMultiple, s.Clock = 10, 2, 7
		s.TimeRange = telem.TimeRange{Start: 1, End: 3}
		expected := telem.NewSeriesV[float32](1, 2)
		expected.Alignment, expected.AlignmentMultiple, expected.Clock = 10, 2, 7
		expected.TimeRange = s.TimeRange
		Expect(MustSucceed(telem.Convert(s, telem.Float32T))).
			To(MatchSeries(expected))
	})

	It("Should return a series of the data type unchanged", func() {
		s := telem.NewSeriesV[int16](1, 2)
		converted := MustSucceed(telem.Convert(s, telem.Int16T))
		Expect(&converted.Data[0]).To(BeIdenticalTo(&s.Data[0]))
	})

	DescribeTable("Should fail between text and numbers",
		func(s telem.Series, dt telem.DataType, msg string) {
			Expect(telem.Convert(s, dt)).Error().To(MatchError(msg))
		},
		Entry("string to float32",
			telem.NewSeriesV("a"),
			telem.Float32T,
			"cannot convert a string series to float32",
		),
		Entry("float32 to string",
			telem.NewSeriesV[float32](1),
			telem.StringT,
			"cannot convert a float32 series to string",
		),
		Entry("uuid to int64",
			telem.Series{DataType: telem.UUIDT, Data: make([]byte, 16)},
			telem.Int64T,
			"cannot convert a uuid series to int64",
		),
		Entry("JSON to uuid",
			telem.Series{DataType: telem.JSONT, Data: telem.NewSeriesV("a").Data},
			telem.UUIDT,
			"cannot convert a json series to uuid",
		),
	)

	DescribeTable("Should hold both ends of each integer range",
		func(s telem.Series, dt telem.DataType, expected telem.Series) {
			Expect(MustSucceed(telem.Convert(s, dt))).To(MatchSeries(expected))
		},
		Entry("uint8", telem.NewSeriesV[int16](0, 255), telem.Uint8T,
			telem.NewSeriesV[uint8](0, 255)),
		Entry("uint16", telem.NewSeriesV[int32](0, 65535), telem.Uint16T,
			telem.NewSeriesV[uint16](0, 65535)),
		Entry("uint32", telem.NewSeriesV[int64](0, 4294967295), telem.Uint32T,
			telem.NewSeriesV[uint32](0, 4294967295)),
		Entry("uint64", telem.NewSeriesV[int64](0, math.MaxInt64), telem.Uint64T,
			telem.NewSeriesV[uint64](0, math.MaxInt64)),
		Entry("int8", telem.NewSeriesV[int16](-128, 127), telem.Int8T,
			telem.NewSeriesV[int8](-128, 127)),
		Entry("int16", telem.NewSeriesV[int32](-32768, 32767), telem.Int16T,
			telem.NewSeriesV[int16](-32768, 32767)),
		Entry("int32", telem.NewSeriesV[int64](math.MinInt32, math.MaxInt32),
			telem.Int32T, telem.NewSeriesV[int32](math.MinInt32, math.MaxInt32)),
		Entry("int64", telem.NewSeriesV[uint64](0, math.MaxInt64), telem.Int64T,
			telem.NewSeriesV[int64](0, math.MaxInt64)),
		Entry("int64 from a float", telem.NewSeriesV(-0x1p63), telem.Int64T,
			telem.NewSeriesV[int64](math.MinInt64)),
	)

	DescribeTable("Should fail on a sample out of the range of the data type",
		func(s telem.Series, dt telem.DataType, msg string) {
			Expect(telem.Convert(s, dt)).Error().To(SatisfyAll(
				MatchError(ContainSubstring(msg)),
				BeAssignableToTypeOf(telem.OutOfRangeError{}),
			))
		},
		Entry("above uint8", telem.NewSeriesV[int16](256), telem.Uint8T,
			"value 256 of an int16 series is out of range of uint8"),
		Entry("below uint8", telem.NewSeriesV[int16](-1), telem.Uint8T,
			"value -1 of an int16 series is out of range of uint8"),
		Entry("above uint16", telem.NewSeriesV[int32](65536), telem.Uint16T,
			"value 65536 of an int32 series is out of range of uint16"),
		Entry("above uint32", telem.NewSeriesV[int64](4294967296), telem.Uint32T,
			"value 4294967296 of an int64 series is out of range of uint32"),
		Entry("below uint64", telem.NewSeriesV[int64](-1), telem.Uint64T,
			"value -1 of an int64 series is out of range of uint64"),
		Entry("above uint64", telem.NewSeriesV(0x1p64), telem.Uint64T,
			"of a float64 series is out of range of uint64"),
		Entry("above int8", telem.NewSeriesV[int16](128), telem.Int8T,
			"value 128 of an int16 series is out of range of int8"),
		Entry("below int8", telem.NewSeriesV[int16](-129), telem.Int8T,
			"value -129 of an int16 series is out of range of int8"),
		Entry("above int16", telem.NewSeriesV[int32](32768), telem.Int16T,
			"value 32768 of an int32 series is out of range of int16"),
		Entry("below int16", telem.NewSeriesV[int32](-32769), telem.Int16T,
			"value -32769 of an int32 series is out of range of int16"),
		Entry("above int32", telem.NewSeriesV[int64](math.MaxInt32+1), telem.Int32T,
			"value 2147483648 of an int64 series is out of range of int32"),
		Entry("below int32", telem.NewSeriesV[int64](math.MinInt32-1), telem.Int32T,
			"value -2147483649 of an int64 series is out of range of int32"),
		Entry("above int64", telem.NewSeriesV[uint64](math.MaxInt64+1), telem.Int64T,
			"value 9223372036854775808 of a uint64 series is out of range of int64"),
		Entry("below int64", telem.NewSeriesV(-0x1p64), telem.Int64T,
			"of a float64 series is out of range of int64"),
		Entry("NaN to an integer", telem.NewSeriesV(math.NaN()), telem.Int32T,
			"value NaN of a float64 series is out of range of int32"),
		Entry("above float32", telem.NewSeriesV(1e39), telem.Float32T,
			"of a float64 series is out of range of float32"),
		Entry("halfway past float32", telem.NewSeriesV(0x1.ffffffp127), telem.Float32T,
			"of a float64 series is out of range of float32"),
	)

	It("Should round a float64 past the largest float32 to it", func() {
		converted := MustSucceed(telem.Convert(
			telem.NewSeriesV(3.4028235e38, -3.4028235e38),
			telem.Float32T,
		))
		Expect(converted.Unmarshal[float32]()).
			To(Equal([]float32{math.MaxFloat32, -math.MaxFloat32}))
	})

	It("Should keep a NaN and an infinity from float64 to float32", func() {
		converted := MustSucceed(telem.Convert(
			telem.NewSeriesV(math.NaN(), math.Inf(1)),
			telem.Float32T,
		))
		values := converted.Unmarshal[float32]()
		Expect(math.IsNaN(float64(values[0]))).To(BeTrue())
		Expect(math.IsInf(float64(values[1]), 1)).To(BeTrue())
	})

	DescribeTable("Should report the pairs of types that drop the fraction of a sample",
		func(from, to telem.DataType, truncates bool) {
			Expect(telem.Truncates(from, to)).To(Equal(truncates))
		},
		Entry("float32 to int64", telem.Float32T, telem.Int64T, true),
		Entry("float64 to uint8", telem.Float64T, telem.Uint8T, true),
		Entry("float64 to timestamp", telem.Float64T, telem.TimestampT, true),
		Entry("float64 to float32", telem.Float64T, telem.Float32T, false),
		Entry("float64 to boolean", telem.Float64T, telem.BooleanT, false),
		Entry("float64 to string", telem.Float64T, telem.StringT, false),
		Entry("int64 to uint8", telem.Int64T, telem.Uint8T, false),
		Entry("string to int64", telem.StringT, telem.Int64T, false),
		Entry("float64 to no type", telem.Float64T, telem.DataType(""), false),
	)

	Describe("ValueAs", func() {
		It("Should return a sample converted to the type", func() {
			Expect(
				MustSucceed(
					telem.ValueAs[float64](telem.NewSeriesV[int32](1, 300), -1),
				),
			).
				To(Equal(300.0))
			Expect(MustSucceed(telem.ValueAs[int32](telem.NewSeriesV(2.9, -2.9), 1))).
				To(Equal(int32(-2)))
		})

		It("Should return a sample of the same type as it is", func() {
			Expect(MustSucceed(telem.ValueAs[int16](telem.NewSeriesV[int16](-7), 0))).
				To(Equal(int16(-7)))
		})

		It("Should fail on a sample out of range", func() {
			Expect(telem.ValueAs[uint8](telem.NewSeriesV[int16](300), 0)).Error().
				To(SatisfyAll(
					MatchError(ContainSubstring(
						"value 300 of an int16 series is out of range of uint8",
					)),
				))
		})

		It("Should fail on text", func() {
			Expect(telem.ValueAs[float32](telem.NewSeriesV("a"), 0)).Error().
				To(MatchError("cannot convert a string series to float32"))
		})

		It("Should convert a sample with no allocation", func() {
			s := telem.NewSeriesV[int16](1, 300)
			var err error
			Expect(testing.AllocsPerRun(100, func() {
				_, err = telem.ValueAs[float64](s, -1)
			})).To(BeZero())
			Expect(err).ToNot(HaveOccurred())
		})
	})

	Describe("AppendSaturated", func() {
		DescribeTable(
			"Should append the closest value that the type holds",
			func(v float64, want telem.Series, wantFits bool) {
				data, fits := telem.AppendSaturated([]byte{9}, want.DataType, v)
				Expect(data).To(Equal(append([]byte{9}, want.Data...)))
				Expect(fits).To(Equal(wantFits))
			},
			Entry("fraction", 2.5, telem.NewSeriesV[int16](2), true),
			Entry("negative fraction", -2.5, telem.NewSeriesV[int16](-2), true),
			Entry("negative part of zero", -0.5, telem.NewSeriesV[uint8](0), true),
			Entry("below unsigned", -1.0, telem.NewSeriesV[uint8](0), false),
			Entry("above uint8", 300.0, telem.NewSeriesV[uint8](255), false),
			Entry("above uint16", 1e9, telem.NewSeriesV[uint16](65535), false),
			Entry(
				"above uint32",
				1e12,
				telem.NewSeriesV[uint32](math.MaxUint32),
				false,
			),
			Entry(
				"above uint64", 0x1p64, telem.NewSeriesV[uint64](math.MaxUint64), false,
			),
			Entry("below int8", -129.0, telem.NewSeriesV[int8](-128), false),
			Entry("above int8", 128.0, telem.NewSeriesV[int8](127), false),
			Entry("above int64", 0x1p63, telem.NewSeriesV[int64](math.MaxInt64), false),
			Entry(
				"negative infinity",
				math.Inf(-1),
				telem.NewSeriesV[int64](math.MinInt64),
				false,
			),
			Entry("NaN integer", math.NaN(), telem.NewSeriesV[int32](0), false),
			Entry("NaN unsigned", math.NaN(), telem.NewSeriesV[uint32](0), false),
			Entry(
				"above float32",
				1e300,
				telem.NewSeriesV[float32](math.MaxFloat32),
				false,
			),
			Entry(
				"below float32",
				-1e300,
				telem.NewSeriesV[float32](-math.MaxFloat32),
				false,
			),
			Entry(
				"infinity float32",
				math.Inf(1),
				telem.NewSeriesV(float32(math.Inf(1))),
				true,
			),
			Entry("float64", 1e300, telem.NewSeriesV(1e300), true),
		)

		It("Should keep a NaN in a float type", func() {
			data, fits := telem.AppendSaturated(nil, telem.Float32T, math.NaN())
			Expect(fits).To(BeTrue())
			s := telem.Series{DataType: telem.Float32T, Data: data}
			Expect(math.IsNaN(float64(s.ValueAt[float32](0)))).To(BeTrue())
		})

		It("Should append a sample with no allocation", func() {
			buf := make([]byte, 0, 8)
			Expect(testing.AllocsPerRun(100, func() {
				buf, _ = telem.AppendSaturated(buf[:0], telem.Int16T, 1e9)
			})).To(BeZero())
		})

		DescribeTable("Should panic for a type that is not a number",
			func(dt telem.DataType) {
				Expect(func() { telem.AppendSaturated(nil, dt, 1) }).To(PanicWith(
					"telem: " + string(dt) + " is not a number type",
				))
			},
			Entry("string", telem.StringT),
			Entry("boolean", telem.BooleanT),
		)
	})

	Describe("ValueAsBool", func() {
		It("Should return true for a number that is not zero", func() {
			s := telem.NewSeriesV(0.0, -0.5)
			Expect(MustSucceed(telem.ValueAsBool(s, 0))).To(BeFalse())
			Expect(MustSucceed(telem.ValueAsBool(s, -1))).To(BeTrue())
			Expect(MustSucceed(telem.ValueAsBool(telem.NewSeriesV[int64](7), 0))).
				To(BeTrue())
		})

		It("Should return a boolean sample as it is", func() {
			s := telem.NewSeriesV(true, false)
			Expect(MustSucceed(telem.ValueAsBool(s, 0))).To(BeTrue())
			Expect(MustSucceed(telem.ValueAsBool(s, 1))).To(BeFalse())
		})

		It("Should fail on text", func() {
			Expect(telem.ValueAsBool(telem.NewSeriesV("a"), 0)).Error().
				To(MatchError("cannot convert a string series to boolean"))
		})

		It("Should read a sample with no allocation", func() {
			s := telem.NewSeriesV[int16](0, 3)
			var err error
			Expect(testing.AllocsPerRun(100, func() {
				_, err = telem.ValueAsBool(s, -1)
			})).To(BeZero())
			Expect(err).ToNot(HaveOccurred())
		})
	})
})
