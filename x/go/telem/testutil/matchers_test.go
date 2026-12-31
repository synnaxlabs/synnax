// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Matchers", func() {
	Describe("MatchSeries", func() {
		It("Should return true if two series match", func() {
			matched := MustSucceed(MatchSeries(telem.NewSeriesV[uint8](1, 2, 3)).
				Match(telem.NewSeriesV[uint8](1, 2, 3)))
			Expect(matched).To(BeTrue())
		})
		DescribeTable("Series that do not match", func(
			expected telem.Series,
			actual telem.Series,
			message string,
		) {
			matcher := MatchSeries(expected)
			matched := MustSucceed(matcher.Match(actual))
			Expect(matched).To(BeFalse())
			diff := matcher.FailureMessage(actual)
			Expect(diff).To(Equal(message))
		},
			Entry(
				"Mismatched Data",
				telem.NewSeriesV[uint8](1, 2, 3),
				telem.NewSeriesV[uint8](1, 2, 4),
				`Series did not match:
Data:
	Expected: [1 2 3]
	Actual: [1 2 4]`,
			),
			Entry("Mismatched Data Types",
				telem.NewSeriesV[uint8](1, 2, 3),
				telem.NewSeriesV[uint64](1, 2, 4),
				`Series did not match:
DataType:
	Expected: uint8
	Actual: uint64`,
			),
			Entry("Mismatched Alignments",
				telem.Series{
					DataType:  telem.Float64T,
					Data:      telem.NewSeries([]float64{1, 2, 3}).Data,
					Alignment: telem.NewAlignment(1, 2),
				},
				telem.Series{
					DataType:  telem.Float64T,
					Data:      telem.NewSeries([]float64{1, 2, 3}).Data,
					Alignment: telem.NewAlignment(1, 3),
				},
				`Series did not match:
Alignment:
	Expected: 1-2
	Actual: 1-3`,
			),
			Entry("Mismatched Alignment Multiples",
				telem.Series{
					DataType:          telem.Float64T,
					Data:              telem.NewSeries([]float64{1, 2, 3}).Data,
					Alignment:         telem.NewAlignment(1, 2),
					AlignmentMultiple: 2,
				},
				telem.Series{
					DataType:  telem.Float64T,
					Data:      telem.NewSeries([]float64{1, 2, 3}).Data,
					Alignment: telem.NewAlignment(1, 2),
				},
				`Series did not match:
AlignmentMultiple:
	Expected: 2
	Actual: 1`,
			),
			Entry("Mismatched Time Ranges",
				telem.Series{
					DataType:  telem.Float64T,
					Data:      telem.NewSeries([]float64{1, 2, 3}).Data,
					Alignment: telem.NewAlignment(1, 2),
					TimeRange: telem.NewRangeSeconds(1, 2),
				},
				telem.Series{
					DataType:  telem.Float64T,
					Data:      telem.NewSeries([]float64{1, 2, 3}).Data,
					Alignment: telem.NewAlignment(1, 2),
					TimeRange: telem.NewRangeSeconds(1, 3),
				},
				`Series did not match:
TimeRange:
	Expected: 1970-01-01T00:00:01Z - :02 (1s)
	Actual: 1970-01-01T00:00:01Z - :03 (2s)`,
			),
			Entry("Mismatched Clocks",
				telem.Series{
					DataType: telem.Float64T,
					Data:     telem.NewSeries([]float64{1, 2, 3}).Data,
					Clock:    5,
				},
				telem.Series{
					DataType: telem.Float64T,
					Data:     telem.NewSeries([]float64{1, 2, 3}).Data,
					Clock:    7,
				},
				`Series did not match:
Clock:
	Expected: 5
	Actual: 7`,
			),
			Entry("Mismatched Units",
				telem.Series{
					DataType: telem.Float64T,
					Data:     telem.NewSeries([]float64{1, 2, 3}).Data,
					Unit:     5,
				},
				telem.Series{
					DataType: telem.Float64T,
					Data:     telem.NewSeries([]float64{1, 2, 3}).Data,
					Unit:     7,
				},
				`Series did not match:
Unit:
	Expected: 5
	Actual: 7`,
			),
		)
		It("Should ignore the clock and the unit of a written series", func() {
			expected := telem.NewSeriesV[uint8](1, 2, 3)
			actual := expected
			actual.Clock, actual.Unit = 7, 8
			Expect(actual).To(MatchWrittenSeries(expected))
		})
	})
	Describe("MatchSeriesData", func() {
		It("Should only match against the series data", func() {
			s1 := telem.NewSeriesSecondsTSV(1, 2, 3)
			s2 := telem.NewSeriesSecondsTSV(1, 2, 3)
			s1.Alignment = 55
			s2.Alignment = 56
			Expect(s1).To(MatchSeriesData(s2))
		})
		It("Should return false when the series data does not match", func() {
			s1 := telem.NewSeriesSecondsTSV(1, 2, 3)
			s2 := telem.NewSeriesSecondsTSV(1, 2, 4)
			matcher := MatchSeriesData(s1)
			matched := MustSucceed(matcher.Match(s2))
			Expect(matched).To(BeFalse())
			diff := matcher.FailureMessage(s2)
			Expect(diff).To(ContainSubstring("Data:"))
		})
		It("Should return false when the data types do not match", func() {
			s1 := telem.NewSeriesSecondsTSV(1, 2, 3)
			s2 := telem.NewSeriesV[uint8](1, 2, 4)
			matcher := MatchSeriesData(s1)
			matched := MustSucceed(matcher.Match(s2))
			Expect(matched).To(BeFalse())
			diff := matcher.FailureMessage(s2)
			Expect(diff).To(ContainSubstring("DataType:"))
			Expect(diff).ToNot(ContainSubstring("Data:"))
		})
	})
	Describe("MatchWrittenFrame", func() {
		written := func(dt telem.DataType, data ...int64) telem.Frame[int64] {
			s := telem.NewSeriesV(data...)
			s.DataType = dt
			return telem.UnaryFrame[int64](1, s)
		}
		It("Should match frames that differ only in TimeRange and Alignment", func() {
			s := telem.NewSeriesV[int64](1, 2, 3)
			s.TimeRange = telem.TimeRange{Start: 10, End: 20}
			s.Alignment = telem.NewAlignment(2, 5)
			Expect(telem.UnaryFrame[int64](1, s)).
				To(MatchWrittenFrame(written(telem.Int64T, 1, 2, 3)))
		})
		It("Should not match frames whose data types differ", func() {
			Expect(written(telem.Uint64T, 1, 2, 3)).
				NotTo(MatchWrittenFrame(written(telem.Int64T, 1, 2, 3)))
		})
		It("Should not match frames whose data differs", func() {
			Expect(written(telem.Int64T, 1, 2, 4)).
				NotTo(MatchWrittenFrame(written(telem.Int64T, 1, 2, 3)))
		})
	})
	Describe("MatchFrame", func() {
		It("Should return true if two frames match", func() {
			f1 := telem.UnaryFrame[int64](1, telem.NewSeriesV[int64](1, 2, 3))
			f2 := telem.UnaryFrame[int64](1, telem.NewSeriesV[int64](1, 2, 3))
			matched := MustSucceed(MatchFrame(f1).Match(f2))
			Expect(matched).To(BeTrue())
		})
		It("Should return true for two empty frames", func() {
			f1 := telem.Frame[int64]{}
			f2 := telem.Frame[int64]{}
			matched := MustSucceed(MatchFrame(f1).Match(f2))
			Expect(matched).To(BeTrue())
		})
		It("Should return false if frame counts do not match", func() {
			f1 := telem.UnaryFrame[int64](1, telem.NewSeriesV[int64](1, 2, 3))
			f2 := telem.MultiFrame(
				[]int64{1, 2},
				[]telem.Series{
					telem.NewSeriesV[int64](1, 2, 3),
					telem.NewSeriesV[int64](4, 5, 6),
				},
			)
			matcher := MatchFrame(f1)
			matched := MustSucceed(matcher.Match(f2))
			Expect(matched).To(BeFalse())
			Expect(matcher.FailureMessage(f2)).
				To(ContainSubstring("Frames have different counts"))
		})
		It("Should return false if series data for a key does not match", func() {
			f1 := telem.UnaryFrame[int64](1, telem.NewSeriesV[int64](1, 2, 3))
			f2 := telem.UnaryFrame[int64](1, telem.NewSeriesV[int64](1, 2, 4))
			matcher := MatchFrame(f1)
			matched := MustSucceed(matcher.Match(f2))
			Expect(matched).To(BeFalse())
			Expect(matcher.FailureMessage(f2)).To(ContainSubstring("Data:"))
		})
		It("Should return false if keys do not match", func() {
			f1 := telem.UnaryFrame[int64](1, telem.NewSeriesV[int64](1, 2, 3))
			f2 := telem.UnaryFrame[int64](2, telem.NewSeriesV[int64](1, 2, 3))
			matcher := MatchFrame(f1)
			matched := MustSucceed(matcher.Match(f2))
			Expect(matched).To(BeFalse())
			// The exact failure message will depend on the implementation
		})
		It("Should provide a negated failure message", func() {
			f1 := telem.UnaryFrame[int64](1, telem.NewSeriesV[int64](1, 2, 3))
			f2 := telem.UnaryFrame[int64](1, telem.NewSeriesV[int64](1, 2, 3))
			matcher := MatchFrame(f1)
			msg := matcher.NegatedFailureMessage(f2)
			Expect(msg).To(ContainSubstring("Frame"))
		})
	})
	Describe("MatchWrittenSeries", func() {
		It("Should ignore TimeRange and Alignment by default", func() {
			s1 := telem.NewSeriesV[int64](1, 2, 3)
			s2 := telem.NewSeriesV[int64](1, 2, 3)
			s1.TimeRange = telem.NewRangeSeconds(1, 3)
			s2.TimeRange = telem.NewRangeSeconds(5, 8)
			s1.Alignment = telem.NewAlignment(10, 2)
			s2.Alignment = telem.NewAlignment(20, 5)
			Expect(s2).To(MatchWrittenSeries(s1))
		})
		It("Should ignore the clock by default", func() {
			s1 := telem.NewSeriesV[int64](1, 2, 3)
			s2 := telem.NewSeriesV[int64](1, 2, 3)
			s2.Clock = 9
			Expect(s2).To(MatchWrittenSeries(s1))
			Expect(s2).To(MatchSeriesData(s1))
		})
		It("Should still check DataType and Data", func() {
			s1 := telem.NewSeriesV[int64](1, 2, 3)
			s2 := telem.NewSeriesV[uint64](1, 2, 3)
			s3 := telem.NewSeriesV[int64](1, 2, 4)
			Expect(s2).NotTo(MatchWrittenSeries(s1))
			Expect(s3).NotTo(MatchWrittenSeries(s1))
		})
	})
	Describe("MatchWrittenFrame", func() {
		It("Should ignore the clock of each series", func() {
			s := telem.NewSeriesV[int64](1, 2, 3)
			written := s
			written.Clock = 9
			Expect(telem.UnaryFrame[uint32](1, written)).To(
				MatchWrittenFrame(telem.UnaryFrame[uint32](1, s)),
			)
		})
	})
	Describe("MatchSeriesDataV", func() {
		It("Should create matcher from sample values", func() {
			s := telem.NewSeriesV[int64](1, 2, 3)
			Expect(s).To(MatchSeriesDataV[int64](1, 2, 3))
			Expect(s).NotTo(MatchSeriesDataV[int64](1, 2, 4))
		})
		It("Should ignore TimeRange and Alignment", func() {
			s := telem.NewSeriesV[int64](1, 2, 3)
			s.TimeRange = telem.NewRangeSeconds(1, 10)
			s.Alignment = telem.NewAlignment(5, 2)
			Expect(s).To(MatchSeriesDataV[int64](1, 2, 3))
		})
		It("Should still check DataType", func() {
			s1 := telem.NewSeriesV[int64](1, 2, 3)
			s2 := telem.NewSeriesV[uint64](1, 2, 3)
			Expect(s1).NotTo(MatchSeriesDataV[uint64](1, 2, 3))
			Expect(s2).NotTo(MatchSeriesDataV[int64](1, 2, 3))
		})
	})
})
