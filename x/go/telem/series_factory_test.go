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
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func newFixedSeriesRoundtripTest[T telem.FixedSample](
	data []T,
	dt telem.DataType,
) func() {
	return func() {
		s := telem.NewSeries(data)
		ExpectWithOffset(1, s.DataType).To(Equal(dt))
		ExpectWithOffset(1, s.Len()).To(BeEquivalentTo(len(data)))
		for i, v := range data {
			ExpectWithOffset(1, s.ValueAt[T](i)).To(Equal(v))
		}
		if len(data) > 0 {
			ExpectWithOffset(1, s.Unmarshal[T]()).To(Equal(data))
		} else {
			ExpectWithOffset(1, s.Unmarshal[T]()).To(BeNil())
		}
		ExpectWithOffset(1, telem.NewSeriesV(data...)).To(Equal(s))
	}
}

func newVariableSeriesRoundtripTest[T telem.VariableSample](
	data []T,
	dt telem.DataType,
) func() {
	return func() {
		s := telem.NewSeries(data)
		ExpectWithOffset(1, s.DataType).To(Equal(dt))
		ExpectWithOffset(1, s.Len()).To(BeEquivalentTo(len(data)))
		if len(data) > 0 {
			ExpectWithOffset(1, s.Unmarshal[T]()).To(Equal(data))
		} else {
			ExpectWithOffset(1, s.Unmarshal[T]()).To(BeEmpty())
		}
		ExpectWithOffset(1, telem.NewSeriesV(data...)).To(Equal(s))
	}
}

var anyUUID = uuid.New()

var _ = Describe("SeriesFactory", func() {
	Describe("NewSeries,NewSeriesV,UnmarshalSeries", func() {
		Describe("Fixed Types", func() {
			Specify(
				"uint8",
				newFixedSeriesRoundtripTest([]uint8{1, 2, 3}, telem.Uint8T),
			)
			Specify(
				"uint16",
				newFixedSeriesRoundtripTest([]uint16{1, 2, 3}, telem.Uint16T),
			)
			Specify(
				"uint32",
				newFixedSeriesRoundtripTest([]uint32{1, 2, 3}, telem.Uint32T),
			)
			Specify(
				"uint64",
				newFixedSeriesRoundtripTest([]uint64{1, 2, 3}, telem.Uint64T),
			)
			Specify("int8", newFixedSeriesRoundtripTest([]int8{1, 2, 3}, telem.Int8T))
			Specify(
				"int16",
				newFixedSeriesRoundtripTest([]int16{1, 2, 3}, telem.Int16T),
			)
			Specify(
				"int32",
				newFixedSeriesRoundtripTest([]int32{1, 2, 3}, telem.Int32T),
			)
			Specify(
				"int64",
				newFixedSeriesRoundtripTest([]int64{1, 2, 3}, telem.Int64T),
			)
			Specify(
				"float32",
				newFixedSeriesRoundtripTest([]float32{1.0, 2.0, 3.0}, telem.Float32T),
			)
			Specify(
				"float64",
				newFixedSeriesRoundtripTest([]float64{1.0, 2.0, 3.0}, telem.Float64T),
			)
			Specify(
				"timestamp",
				newFixedSeriesRoundtripTest(
					[]telem.TimeStamp{1, 2, 3},
					telem.TimestampT,
				),
			)
			Specify(
				"uuid",
				newFixedSeriesRoundtripTest(
					[]uuid.UUID{uuid.New(), uuid.New(), uuid.New()},
					telem.UUIDT,
				),
			)
			Specify("uuid as its 16 bytes in order", func() {
				id := uuid.MustParse("01020304-0506-0708-090a-0b0c0d0e0f10")
				Expect(telem.NewSeriesV(id).Data).To(Equal([]byte{
					0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b,
					0x0c, 0x0d, 0x0e, 0x0f, 0x10,
				}))
			})
			Specify(
				"bool",
				newFixedSeriesRoundtripTest([]bool{true, false, true}, telem.BooleanT),
			)
			Specify("empty", newFixedSeriesRoundtripTest([]int64{}, telem.Int64T))
			Specify("nil", func() {
				s := telem.NewSeries[int64](nil)
				Expect(s.DataType).To(Equal(telem.Int64T))
				Expect(s.Len()).To(BeZero())
				Expect(s.Unmarshal[int64]()).To(BeNil())
			})
			Specify(
				"single value",
				newFixedSeriesRoundtripTest([]int64{1}, telem.Int64T),
			)
		})
		Describe("Variable Types", func() {
			Specify(
				"string",
				newVariableSeriesRoundtripTest(
					[]string{"hello", "world"},
					telem.StringT,
				),
			)
			Specify(
				"single string",
				newVariableSeriesRoundtripTest([]string{"hello"}, telem.StringT),
			)
			Specify(
				"empty strings",
				newVariableSeriesRoundtripTest([]string{"", "", ""}, telem.StringT),
			)
			Specify(
				"different length strings",
				newVariableSeriesRoundtripTest(
					[]string{"hello", "", "foo"},
					telem.StringT,
				),
			)
			Specify("empty", newVariableSeriesRoundtripTest([]string{}, telem.StringT))
			Specify(
				"[]byte",
				newVariableSeriesRoundtripTest(
					[][]byte{{1, 2, 3}, {4, 5, 6}},
					telem.BytesT,
				),
			)
			Specify(
				"single []byte",
				newVariableSeriesRoundtripTest([][]byte{{1}}, telem.BytesT),
			)
			Specify(
				"empty []byte values",
				newVariableSeriesRoundtripTest([][]byte{{}, {}, {}}, telem.BytesT),
			)
			Specify(
				"empty []byte",
				newVariableSeriesRoundtripTest([][]byte{}, telem.BytesT),
			)
			Specify(
				"different length []byte",
				newVariableSeriesRoundtripTest(
					[][]byte{{1, 2, 3}, {}, {4}},
					telem.BytesT,
				),
			)
			Specify("single JSON", func() {
				s := MustSucceed(telem.NewJSONSeriesV(map[string]any{"a": 1.0}))
				Expect(s.DataType).To(Equal(telem.JSONT))
				Expect(s.Len()).To(BeEquivalentTo(1))
				Expect(string(s.At(0))).To(Equal(`{"a":1}`))
			})
			Specify("empty JSON", func() {
				s := MustSucceed(telem.NewJSONSeries([]map[string]any{}))
				Expect(s.DataType).To(Equal(telem.JSONT))
				Expect(s.Len()).To(BeEquivalentTo(0))
			})
		})
	})

	Describe("MakeSeries", func() {
		It("Should allocate a series with the specified length", func() {
			s := telem.MakeSeries(telem.Int64T, 20)
			Expect(s.Len()).To(BeEquivalentTo(20))
			Expect(s.Size()).To(Equal(telem.Byte * 20 * 8))
		})

		It("Should allocate with zero length", func() {
			s := telem.MakeSeries(telem.Float32T, 0)
			Expect(s.Len()).To(BeZero())
			Expect(s.Size()).To(BeZero())
		})

		It("Should work with different data types", func() {
			s := telem.MakeSeries(telem.Uint16T, 10)
			Expect(s.Len()).To(BeEquivalentTo(10))
			Expect(s.Size()).To(Equal(telem.Byte * 10 * 2))
		})
	})

	Describe("NewSeriesSecondsTSV", func() {
		It("Should multiply timestamps by SecondTS", func() {
			s := telem.NewSeriesSecondsTSV(1, 2, 3)
			Expect(s.DataType).To(Equal(telem.TimestampT))
			Expect(s.Len()).To(BeEquivalentTo(3))
			data := s.Unmarshal[telem.TimeStamp]()
			Expect(data[0]).To(Equal(telem.SecondTS))
			Expect(data[1]).To(Equal(2 * telem.SecondTS))
			Expect(data[2]).To(Equal(3 * telem.SecondTS))
		})

		It("Should leave the slice of the caller as it is", func() {
			seconds := []telem.TimeStamp{1, 2}
			for range 2 {
				Expect(
					telem.NewSeriesSecondsTSV(seconds...).Unmarshal[telem.TimeStamp](),
				).To(Equal([]telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}))
			}
			Expect(seconds).To(Equal([]telem.TimeStamp{1, 2}))
		})

		It("Should handle a single timestamp", func() {
			s := telem.NewSeriesSecondsTSV(5)
			Expect(s.Len()).To(BeEquivalentTo(1))
			data := s.Unmarshal[telem.TimeStamp]()
			Expect(data).To(Equal([]telem.TimeStamp{5 * telem.SecondTS}))
		})

		It("Should handle zero", func() {
			s := telem.NewSeriesSecondsTSV(0)
			data := s.Unmarshal[telem.TimeStamp]()
			Expect(data).To(Equal([]telem.TimeStamp{0}))
		})
	})

	Describe("NewJSONSeries / UnmarshalJSONSeries", func() {
		It("Should marshal a map", func() {
			data := []map[string]any{{"cat": map[string]any{"one": "two"}}}
			s := MustSucceed(telem.NewJSONSeries(data))
			Expect(s.DataType).To(Equal(telem.JSONT))
			Expect(s.Len()).To(BeEquivalentTo(1))
			Expect(string(s.At(0))).To(Equal(`{"cat":{"one":"two"}}`))
			Expect(s.DecodeJSON[map[string]any]()).To(Equal(data))
		})

		It("Should marshal multiple values", func() {
			data := []map[string]any{{"a": 1}, {"b": 2}}
			s := MustSucceed(telem.NewJSONSeries(data))
			Expect(s.DataType).To(Equal(telem.JSONT))
			Expect(string(s.At(0))).To(Equal(`{"a":1}`))
			Expect(string(s.At(1))).To(Equal(`{"b":2}`))
			Expect(s.Len()).To(BeEquivalentTo(2))
		})

		It("Should return an error for invalid JSON", func() {
			data := []chan int{make(chan int)}
			Expect(telem.NewJSONSeries(data)).Error().
				To(MatchError(ContainSubstring("marshal from Go chan int")))
		})
	})

	Describe("NewJSONSeriesV", func() {
		It("Should marshal variadic JSON values", func() {
			s := MustSucceed(telem.NewJSONSeriesV(
				map[string]any{"a": 1},
				map[string]any{"b": 2},
			))
			Expect(s.Len()).To(Equal(int64(2)))
			Expect(string(s.At(0))).To(Equal(`{"a":1}`))
			Expect(string(s.At(1))).To(Equal(`{"b":2}`))
		})

		It("Should marshal a slice value", func() {
			s := MustSucceed(telem.NewJSONSeriesV([]int{1, 2, 3}))
			Expect(string(s.At(0))).To(Equal(`[1,2,3]`))
		})

		It("Should roundtrip through UnmarshalJSONSeries", func() {
			s := MustSucceed(telem.NewJSONSeriesV([]int{1, 2, 3}))
			unmarshalled := MustSucceed(s.DecodeJSON[[]int]())
			Expect(unmarshalled).To(Equal([][]int{{1, 2, 3}}))
		})

		It("Should return an error for invalid JSON", func() {
			Expect(telem.NewJSONSeriesV(make(chan int))).Error().
				To(MatchError(ContainSubstring("marshal from Go chan int")))
		})
	})

	Describe("UnmarshalJSONSeries", func() {
		It("Should unmarshal JSON into typed values", func() {
			s := MustSucceed(telem.NewJSONSeriesV([]int{1, 2, 3}))
			data := MustSucceed(s.DecodeJSON[[]int]())
			Expect(data).To(Equal([][]int{{1, 2, 3}}))
		})

		It("Should unmarshal multiple JSON values", func() {
			s := MustSucceed(telem.NewJSONSeriesV(
				map[string]any{"a": 1.0},
				map[string]any{"b": 2.0},
			))
			data := MustSucceed(s.DecodeJSON[map[string]any]())
			Expect(data).To(HaveLen(2))
			Expect(data[0]).To(HaveKeyWithValue("a", 1.0))
			Expect(data[1]).To(HaveKeyWithValue("b", 2.0))
		})

		It("Should return an error when unmarshalling into wrong type", func() {
			s := MustSucceed(telem.NewJSONSeriesV([]int{1, 2, 3}))
			Expect(s.DecodeJSON[string]()).Error().
				To(MatchError(ContainSubstring(
					"unmarshal JSON array into Go string",
				)))
		})
	})

	Describe("MarshalVariableSample", func() {
		It("Should marshal a typical sample with a length prefix", func() {
			sample := []byte("hello")
			result := telem.MarshalVariableSample(sample)
			Expect(result).To(HaveLen(9))
			Expect(binary.LittleEndian.Uint32(result[:4])).To(Equal(uint32(5)))
			Expect(result[4:]).To(Equal(sample))
		})

		It("Should marshal an empty sample", func() {
			result := telem.MarshalVariableSample([]byte{})
			Expect(result).To(HaveLen(4))
			Expect(binary.LittleEndian.Uint32(result[:4])).To(Equal(uint32(0)))
		})

		It("Should marshal a nil sample", func() {
			result := telem.MarshalVariableSample(nil)
			Expect(result).To(HaveLen(4))
			Expect(binary.LittleEndian.Uint32(result[:4])).To(Equal(uint32(0)))
		})

		It("Should marshal a single byte sample", func() {
			result := telem.MarshalVariableSample([]byte{0xFF})
			Expect(result).To(HaveLen(5))
			Expect(binary.LittleEndian.Uint32(result[:4])).To(Equal(uint32(1)))
			Expect(result[4]).To(Equal(byte(0xFF)))
		})

		It("Should produce output readable by Series.At", func() {
			data := slices.Concat(
				telem.MarshalVariableSample([]byte("foo")),
				telem.MarshalVariableSample([]byte("barbaz")),
				telem.MarshalVariableSample([]byte("")),
			)
			series := telem.Series{DataType: telem.StringT, Data: data}
			Expect(series.Len()).To(Equal(int64(3)))
			Expect(series.At(0)).To(Equal([]byte("foo")))
			Expect(series.At(1)).To(Equal([]byte("barbaz")))
			Expect(series.At(2)).To(BeEmpty())
		})

		It("Should produce the same encoding as NewSeriesV", func() {
			fromFactory := telem.NewSeriesV([]byte{1, 2}, []byte{3, 4, 5})
			manual := slices.Concat(
				telem.MarshalVariableSample([]byte{1, 2}),
				telem.MarshalVariableSample([]byte{3, 4, 5}),
			)
			Expect(manual).To(Equal(fromFactory.Data))
		})
	})

	Describe("UnmarshalVariableSample", func() {
		It("Should walk every sample in a buffer", func() {
			data := telem.NewSeriesV("foo", "", "barbaz").Data
			var samples []string
			for {
				sample, n := telem.UnmarshalVariableSample(data)
				if n == 0 {
					break
				}
				samples = append(samples, string(sample))
				data = data[n:]
			}
			Expect(samples).To(Equal([]string{"foo", "", "barbaz"}))
			Expect(data).To(BeEmpty())
		})

		It("Should return a sample that aliases the buffer", func() {
			data := telem.MarshalVariableSample([]byte("cat"))
			sample, n := telem.UnmarshalVariableSample(data)
			Expect(n).To(Equal(7))
			sample[0] = 'b'
			Expect(data[4:]).To(Equal([]byte("bat")))
		})

		DescribeTable("Should consume nothing from an incomplete buffer",
			func(data []byte) {
				sample, n := telem.UnmarshalVariableSample(data)
				Expect(n).To(BeZero())
				Expect(sample).To(BeNil())
			},
			Entry("empty", []byte{}),
			Entry("a partial prefix", []byte{3, 0, 0}),
			Entry("a payload shorter than its prefix", []byte{3, 0, 0, 0, 'a', 'b'}),
		)
	})

	Describe("Arrange", func() {
		It("Should create a series with the correct values for int64", func() {
			s := telem.Arrange[int64](0, 5, 2)
			Expect(s.Len()).To(BeEquivalentTo(5))
			Expect(s.DataType).To(Equal(telem.Int64T))
			Expect(s.Unmarshal[int64]()).To(Equal([]int64{0, 2, 4, 6, 8}))
		})

		It("Should create a series with the correct values for float64", func() {
			s := telem.Arrange(0.0, 5, 0.5)
			Expect(s.Len()).To(BeEquivalentTo(5))
			Expect(s.DataType).To(Equal(telem.Float64T))
			Expect(
				s.Unmarshal[float64](),
			).To(Equal([]float64{0.0, 0.5, 1.0, 1.5, 2.0}))
		})

		It("Should create a series with a single value when count is 1", func() {
			s := telem.Arrange[int32](10, 1, 5)
			Expect(s.Len()).To(BeEquivalentTo(1))
			Expect(s.DataType).To(Equal(telem.Int32T))
			Expect(s.Unmarshal[int32]()).To(Equal([]int32{10}))
		})

		It("Should create a series with negative spacing", func() {
			s := telem.Arrange[int64](10, 5, -2)
			Expect(s.Len()).To(BeEquivalentTo(5))
			Expect(s.Unmarshal[int64]()).To(Equal([]int64{10, 8, 6, 4, 2}))
		})

		It("Should create a series with timestamps", func() {
			s := telem.Arrange[telem.TimeStamp](0, 3, 100)
			Expect(s.DataType).To(Equal(telem.TimestampT))
			Expect(s.Unmarshal[telem.TimeStamp]()).
				To(Equal([]telem.TimeStamp{0, 100, 200}))
		})

		It("Should panic when count is less than 0", func() {
			Expect(func() {
				telem.Arrange[int64](0, -1, 1)
			}).To(Panic())
		})
	})

	Describe("NewSeriesFromAny", func() {
		DescribeTable(
			"happy path",
			func(input any, dt telem.DataType, expected telem.Series) {
				s := telem.NewSeriesFromAny(input, dt)
				Expect(s).To(Equal(expected))
			},
			// same-type numeric
			Entry("int → Int64T", 42, telem.Int64T, telem.NewSeriesV(int64(42))),
			Entry(
				"int64 → Int64T",
				int64(100),
				telem.Int64T,
				telem.NewSeriesV(int64(100)),
			),
			Entry(
				"int32 → Int32T",
				int32(50),
				telem.Int32T,
				telem.NewSeriesV(int32(50)),
			),
			Entry(
				"int16 → Int16T",
				int16(25),
				telem.Int16T,
				telem.NewSeriesV(int16(25)),
			),
			Entry("int8 → Int8T", int8(12), telem.Int8T, telem.NewSeriesV(int8(12))),
			Entry(
				"uint64 → Uint64T",
				uint64(200),
				telem.Uint64T,
				telem.NewSeriesV(uint64(200)),
			),
			Entry(
				"uint32 → Uint32T",
				uint32(150),
				telem.Uint32T,
				telem.NewSeriesV(uint32(150)),
			),
			Entry(
				"uint16 → Uint16T",
				uint16(75),
				telem.Uint16T,
				telem.NewSeriesV(uint16(75)),
			),
			Entry(
				"uint8 → Uint8T",
				uint8(37),
				telem.Uint8T,
				telem.NewSeriesV(uint8(37)),
			),
			Entry(
				"float64 → Float64T",
				3.14,
				telem.Float64T,
				telem.NewSeriesV(float64(3.14)),
			),
			Entry(
				"float32 → Float32T",
				float32(2.5),
				telem.Float32T,
				telem.NewSeriesV(float32(2.5)),
			),
			// cross-type numeric conversions
			Entry("int → Float64T", 42, telem.Float64T, telem.NewSeriesV(float64(42))),
			Entry(
				"float64 → Int64T (truncates)",
				42.7,
				telem.Int64T,
				telem.NewSeriesV(int64(42)),
			),
			Entry(
				"uint32 → Int32T",
				uint32(100),
				telem.Int32T,
				telem.NewSeriesV(int32(100)),
			),
			Entry(
				"int32 → Uint32T",
				int32(50),
				telem.Uint32T,
				telem.NewSeriesV(uint32(50)),
			),
			Entry(
				"float32 → Float64T",
				float32(1.5),
				telem.Float64T,
				telem.NewSeriesV(float64(float32(1.5))),
			),
			Entry(
				"float64 → Float32T",
				2.5,
				telem.Float32T,
				telem.NewSeriesV(float32(2.5)),
			),
			Entry(
				"int64 → Int32T",
				int64(100),
				telem.Int32T,
				telem.NewSeriesV(int32(100)),
			),
			Entry("int16 → Int8T", int16(25), telem.Int8T, telem.NewSeriesV(int8(25))),
			Entry("int8 → Int64T", int8(12), telem.Int64T, telem.NewSeriesV(int64(12))),
			Entry(
				"uint8 → Uint64T",
				uint8(37),
				telem.Uint64T,
				telem.NewSeriesV(uint64(37)),
			),
			Entry("uint → Int64T", uint(42), telem.Int64T, telem.NewSeriesV(int64(42))),
			// edge values
			Entry("zero → Int64T", 0, telem.Int64T, telem.NewSeriesV(int64(0))),
			Entry("negative → Int32T", -42, telem.Int32T, telem.NewSeriesV(int32(-42))),
			Entry(
				"max uint64",
				uint64(18446744073709551615),
				telem.Uint64T,
				telem.NewSeriesV(uint64(18446744073709551615)),
			),
			// timestamp
			Entry(
				"TimeStamp → TimestampT",
				telem.TimeStamp(1000),
				telem.TimestampT,
				telem.NewSeriesV(telem.TimeStamp(1000)),
			),
			Entry(
				"int64 → TimestampT",
				int64(5000),
				telem.TimestampT,
				telem.NewSeriesV(telem.TimeStamp(5000)),
			),
			Entry(
				"TimeSpan → TimestampT",
				telem.TimeSpan(1000),
				telem.TimestampT,
				telem.NewSeriesV(telem.TimeStamp(1000)),
			),
			Entry(
				"TimeSpan → Int64T",
				telem.TimeSpan(2000),
				telem.Int64T,
				telem.NewSeriesV(int64(2000)),
			),
			// string
			Entry(
				"string → StringT",
				"hello",
				telem.StringT,
				telem.NewSeriesV("hello"),
			),
			Entry("int → StringT", 42, telem.StringT, telem.NewSeriesV("42")),
			Entry("float → StringT", 3.14, telem.StringT, telem.NewSeriesV("3.14")),
			Entry(
				"float32 → StringT",
				float32(0.1),
				telem.StringT,
				telem.NewSeriesV("0.1"),
			),
			Entry(
				"small float → StringT",
				1e-7,
				telem.StringT,
				telem.NewSeriesV("1e-7"),
			),
			Entry(
				"infinite float → StringT",
				math.Inf(1),
				telem.StringT,
				telem.NewSeriesV("Infinity"),
			),
			Entry(
				"uuid → StringT",
				anyUUID,
				telem.StringT,
				telem.NewSeriesV(anyUUID.String()),
			),
			// uuid
			Entry("uuid → UUIDT", anyUUID, telem.UUIDT, telem.NewSeriesV(anyUUID)),
			Entry(
				"string → UUIDT",
				anyUUID.String(),
				telem.UUIDT,
				telem.NewSeriesV(anyUUID),
			),
			Entry("[]byte → UUIDT", anyUUID[:], telem.UUIDT, telem.NewSeriesV(anyUUID)),
			// bytes
			Entry(
				"[]byte → BytesT",
				[]byte{1, 2, 3},
				telem.BytesT,
				telem.NewSeriesV([]byte{1, 2, 3}),
			),
			Entry(
				"string → BytesT",
				"hello",
				telem.BytesT,
				telem.NewSeriesV([]byte("hello")),
			),
			Entry("byte -> BytesT", byte(1), telem.BytesT, telem.NewSeriesV([]byte{1})),
			Entry(
				"uint8 -> BytesT",
				uint8(2),
				telem.BytesT,
				telem.NewSeriesV([]byte{2}),
			),
			Entry(
				"uint16 -> BytesT",
				uint16(3),
				telem.BytesT,
				telem.NewSeriesV([]byte{3, 0}),
			),
			Entry(
				"uint32 -> BytesT",
				uint32(4),
				telem.BytesT,
				telem.NewSeriesV([]byte{4, 0, 0, 0}),
			),
			Entry(
				"uint64 -> BytesT",
				uint64(5),
				telem.BytesT,
				telem.NewSeriesV([]byte{5, 0, 0, 0, 0, 0, 0, 0}),
			),
			Entry("int8 -> BytesT", int8(6), telem.BytesT, telem.NewSeriesV([]byte{6})),
			Entry(
				"int16 -> BytesT",
				int16(7),
				telem.BytesT,
				telem.NewSeriesV([]byte{7, 0}),
			),
			Entry(
				"int32 -> BytesT",
				int32(8),
				telem.BytesT,
				telem.NewSeriesV([]byte{8, 0, 0, 0}),
			),
			Entry(
				"int64 -> BytesT",
				int64(9),
				telem.BytesT,
				telem.NewSeriesV([]byte{9, 0, 0, 0, 0, 0, 0, 0}),
			),
			Entry(
				"timestamp -> BytesT",
				telem.TimeStamp(1),
				telem.BytesT,
				telem.NewSeriesV([]byte{1, 0, 0, 0, 0, 0, 0, 0}),
			),
			Entry(
				"timespan -> BytesT",
				telem.TimeSpan(10),
				telem.BytesT,
				telem.NewSeriesV([]byte{10, 0, 0, 0, 0, 0, 0, 0}),
			),
			Entry(
				"float32 -> BytesT",
				float32(1.5),
				telem.BytesT,
				telem.NewSeriesV(
					telem.ByteOrder.AppendUint32(nil, math.Float32bits(1.5)),
				),
			),
			Entry(
				"float64 -> BytesT",
				2.5,
				telem.BytesT,
				telem.NewSeriesV(
					telem.ByteOrder.AppendUint64(nil, math.Float64bits(2.5)),
				),
			),
			Entry(
				"uuid -> BytesT",
				anyUUID,
				telem.BytesT,
				telem.NewSeriesV(anyUUID[:]),
			),
			// json
			Entry(
				"int → JSONT",
				42,
				telem.JSONT,
				MustSucceed(telem.NewJSONSeriesV(42)),
			),
			// bool
			Entry("bool true → BooleanT", true, telem.BooleanT, telem.NewSeriesV(true)),
			Entry(
				"bool false → BooleanT",
				false,
				telem.BooleanT,
				telem.NewSeriesV(false),
			),
			Entry("int 1 → BooleanT", 1, telem.BooleanT, telem.NewSeriesV(true)),
			Entry("int 0 → BooleanT", 0, telem.BooleanT, telem.NewSeriesV(false)),
			Entry(
				"int 42 → BooleanT (normalizes nonzero)",
				42,
				telem.BooleanT,
				telem.NewSeriesV(true),
			),
			Entry(
				"int -3 → BooleanT (normalizes nonzero)",
				-3,
				telem.BooleanT,
				telem.NewSeriesV(true),
			),
			Entry(
				"float 1.5 → BooleanT (normalizes nonzero)",
				1.5,
				telem.BooleanT,
				telem.NewSeriesV(true),
			),
			Entry("float 0.0 → BooleanT", 0.0, telem.BooleanT, telem.NewSeriesV(false)),
			Entry("bool true → Uint8T", true, telem.Uint8T, telem.NewSeriesV(uint8(1))),
			Entry(
				"bool false → Uint8T",
				false,
				telem.Uint8T,
				telem.NewSeriesV(uint8(0)),
			),
			Entry("bool true → Int32T", true, telem.Int32T, telem.NewSeriesV(int32(1))),
			Entry(
				"bool true → Float64T",
				true,
				telem.Float64T,
				telem.NewSeriesV(float64(1)),
			),
		)

		DescribeTable(
			"should panic",
			func(input any, dt telem.DataType, msg string) {
				Expect(func() {
					telem.NewSeriesFromAny(input, dt)
				}).To(PanicWith(WithTransform(
					func(v any) string { return fmt.Sprint(v) },
					ContainSubstring(msg),
				)))
			},
			Entry(
				"string → Int64T",
				"not a number",
				telem.Int64T,
				"cannot cast string to int64",
			),
			Entry(
				"string → TimestampT",
				"2024-01-01",
				telem.TimestampT,
				"cannot cast string to v0.TimeStamp",
			),
			Entry("int → UUIDT", 42, telem.UUIDT, "cannot cast int to uuid.UUID"),
			Entry("invalid string → UUIDT", "not-a-uuid", telem.UUIDT, "invalid uuid"),
			Entry(
				"short []byte → UUIDT",
				[]byte{1, 2, 3},
				telem.UUIDT,
				"cannot cast 3 bytes to uuid.UUID",
			),
			Entry("nil → Int64T", nil, telem.Int64T, "cannot cast <nil> to int64"),
			Entry(
				"int → unsupported",
				42,
				telem.DataType("custom"),
				"unsupported data type",
			),
			Entry(
				"chan int → BytesT",
				make(chan int),
				telem.BytesT,
				"cannot cast chan int to []byte",
			),
		)
	})
})
