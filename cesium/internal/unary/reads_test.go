// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// movedSeries is a series that the nth move of an iterator read.
type movedSeries struct {
	n         int
	data      []byte
	clock     uint32
	alignment telem.Alignment
	multiple  uint32
}

// averageOf returns the data of a float64 series that holds avg.
func averageOf(avg float64) []byte { return telem.NewSeriesV(avg).Data }

// clockIndexes gives the index of each clock of a read.
type clockIndexes map[uint32]*index.Domain

var _ unary.Indexes = clockIndexes{}

func (c clockIndexes) Of(clock uint32) *index.Domain { return c[clock] }

var _ = Describe("Reads", func() {
	var (
		clock, data *store
		stamps      = seconds(10*telem.SecondTS, 3)
	)
	BeforeEach(func() {
		clock = newClock(1)
		clock.write(stamps, telem.NewSeries(stamps))
		data = newData(2, telem.Int64T, clock)
		data.write(stamps, counted(1, 3))
	})

	Describe("OpenIterator", func() {
		It("Should read the samples of a source with the stamps of an index", func(
			ctx SpecContext,
		) {
			i := MustOpen(data.OpenIterator(unary.IteratorConfig{
				Bounds: telem.TimeRangeMax,
			}))
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.Next(ctx, 2*telem.Second)).To(BeTrue())
			Expect(i.Value().Count()).To(Equal(1))
			Expect(SeriesAt(i.Value(), 0)).To(MatchSeriesDataV[int64](1, 2))
			Expect(i.Next(ctx, 2*telem.Second)).To(BeTrue())
			Expect(SeriesAt(i.Value(), 0)).To(MatchSeriesDataV[int64](3))
			Expect(i.Next(ctx, 2*telem.Second)).To(BeFalse())
		})

		It("Should give each iterator the Reads that opened it", func() {
			i := MustOpen(data.OpenIterator(unary.IteratorConfig{}))
			Expect(i.Reads()).To(BeIdenticalTo(data.reads))
			Expect(i.Reads()).
				ToNot(BeIdenticalTo(unary.NewReads(PanicLogger(), data.ch)))
		})

		DescribeTable("Should refuse a config that is not valid",
			func(cfg unary.IteratorConfig, message string) {
				refusal := SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				)
				Expect(unary.CheckIteratorConfig(cfg)).To(refusal)
				Expect(data.OpenIterator(cfg)).Error().To(refusal)
			},
			Entry(
				"with a negative chunk size",
				unary.IteratorConfig{AutoChunkSize: -1},
				"auto_chunk_size",
			),
			Entry(
				"with a limit without a point limit",
				unary.IteratorConfig{Reduction: telem.Reduction{
					Variant: telem.LimitReduction{
						Aggregation: telem.AggregationMinMax,
					},
				}},
				"point_limit: must be greater than or equal to 1",
			),
			Entry(
				"with an unknown aggregation",
				unary.IteratorConfig{Reduction: telem.Reduction{
					Variant: telem.LimitReduction{
						Aggregation: "median",
						PointLimit:  10,
					},
				}},
				"aggregation: invalid aggregation: median",
			),
		)

		It("Should take a config with the default chunk size", func() {
			Expect(unary.CheckIteratorConfig(unary.IteratorConfig{})).To(Succeed())
		})
	})

	It("Should read a range whose samples two ranges of its clock hold", func(
		ctx SpecContext,
	) {
		late := seconds(13*telem.SecondTS, 3)
		// A range that continues another starts at its end.
		clock.writeFrom(stamps[2]+1, late, telem.NewSeries(late))
		clock.src.Ranges[1].Alignment = clock.src.Ranges[0].Alignment.AddSamples(3)
		both := newData(4, telem.Int64T, clock)
		both.write(slices.Concat(stamps, late), counted(1, 6))
		i := MustOpen(both.OpenIterator(unary.IteratorConfig{
			Bounds:        telem.TimeRangeMax,
			AutoChunkSize: 2,
		}))
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		var values []int64
		for i.Next(ctx, unary.AutoSpan) {
			for series := range i.Value().Series() {
				values = append(values, series.Unmarshal[int64]()...)
			}
		}
		Expect(i.Error()).To(Succeed())
		Expect(values).To(Equal([]int64{1, 2, 3, 4, 5, 6}))
	})

	Describe("Ranges that name two clocks", func() {
		// start is the alignment of the first range of each clock.
		start := telem.NewAlignment(1, 0)
		var (
			indexes clockIndexes
			open    func(reduction telem.Reduction) *unary.Iterator
		)
		BeforeEach(func() {
			first, second := newClock(1), newClock(3)
			early := seconds(10*telem.SecondTS, 8)
			late := seconds(20*telem.SecondTS, 10)
			first.write(early, telem.NewSeries(early))
			second.write(late, telem.NewSeries(late))
			// The alignment of clock 3 is that of clock 1, so only the clock of a range
			// tells their groups apart.
			onFirst := newData(2, telem.Float64T, first)
			onFirst.write(early[:3], telem.NewSeriesV[float64](1, 2, 3))
			onSecond := newData(2, telem.Float64T, second)
			onSecond.write(late[1:4], telem.NewSeriesV[float64](4, 5, 6))
			onSecond.src.Ranges[0].Location.Segment = 2
			onFirst.src.Ranges = append(onFirst.src.Ranges, onSecond.src.Ranges...)
			indexes = clockIndexes{1: first.index(), 3: second.index()}
			open = func(reduction telem.Reduction) *unary.Iterator {
				GinkgoHelper()
				return MustSucceed(onFirst.OpenIterator(unary.IteratorConfig{
					Bounds:        (10 * telem.SecondTS).Range(30 * telem.SecondTS),
					AutoChunkSize: 1,
					Reduction:     reduction,
					Index:         indexes,
				}))
			}
		})

		It("Should take the stamps of each range from the index of its clock", func(
			ctx SpecContext,
		) {
			i := open(telem.Reduction{})
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.Next(ctx, 20*telem.Second)).To(BeTrue())
			series := slices.Collect(i.Value().Series())
			Expect(i.Close()).To(Succeed())
			Expect(series).To(HaveLen(2))
			Expect(series[0]).To(MatchSeriesDataV[float64](1, 2, 3))
			Expect(series[0].Clock).To(Equal(uint32(1)))
			Expect(series[0].TimeRange).
				To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
			Expect(series[1]).To(MatchSeriesDataV[float64](4, 5, 6))
			Expect(series[1].Clock).To(Equal(uint32(3)))
			Expect(series[1].TimeRange).
				To(Equal((21 * telem.SecondTS).Range(23*telem.SecondTS + 1)))
		})

		DescribeTable(
			"Should not merge a cut group of one clock with a cut group of "+
				"another that starts at the same alignment",
			func(ctx SpecContext, prev bool, span telem.TimeSpan, want []movedSeries) {
				i := open(telem.Reduction{Variant: telem.LimitReduction{
					PointLimit:  2,
					Aggregation: telem.AggregationAverage,
				}})
				seek, move := i.SeekFirst, i.Next
				if prev {
					seek, move = i.SeekLast, i.Prev
				}
				Expect(seek(ctx)).To(BeTrue())
				var got []movedSeries
				for n := 0; move(ctx, span); n++ {
					for s := range i.Value().Series() {
						got = append(got, movedSeries{
							n, s.Data, s.Clock, s.Alignment, s.AlignmentMultiple,
						})
					}
				}
				Expect(i.Close()).To(Succeed())
				Expect(got).To(Equal(want))
			},
			Entry("forward, in one span", false, 20*telem.Second, []movedSeries{
				{0, averageOf(2), 1, start, 4}, {0, averageOf(5), 3, start, 5},
			}),
			Entry("backward, in one span", true, 20*telem.Second, []movedSeries{
				{0, averageOf(2), 1, start, 4}, {0, averageOf(5), 3, start, 5},
			}),
			Entry(
				"forward, in chunks of one point",
				false,
				unary.AutoSpan,
				[]movedSeries{
					{0, averageOf(2), 1, start, 4}, {1, averageOf(5), 3, start, 5},
				},
			),
			Entry(
				"backward, in chunks of one point",
				true,
				unary.AutoSpan,
				[]movedSeries{
					{0, averageOf(5), 3, start, 5}, {1, averageOf(2), 1, start, 4},
				},
			),
		)
	})

	Describe("Offset tables", func() {
		var (
			str         *store
			short, long []byte
			readFrom    func(ctx SpecContext, start telem.TimeStamp) telem.Series
			show        func(data []byte, samples int64)
		)
		BeforeEach(func() {
			short = telem.NewSeriesV("alpha", "be").Data
			long = telem.NewSeriesV("alpha", "be", "gamma").Data
			str = newData(3, telem.StringT, clock)
			str.write(stamps[:2], telem.Series{Data: short})
			show = func(data []byte, samples int64) {
				r := &str.src.Ranges[0]
				r.Data, r.Samples = data, samples
				r.TimeRange.End = stamps[samples-1] + 1
			}
			readFrom = func(ctx SpecContext, start telem.TimeStamp) telem.Series {
				GinkgoHelper()
				str.src.Reset()
				i := MustSucceed(str.OpenIterator(unary.IteratorConfig{
					Bounds: start.Range(telem.TimeStampMax),
				}))
				Expect(i.SeekFirst(ctx)).To(BeTrue())
				Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
				Expect(i.Value().Count()).To(Equal(1))
				series := SeriesAt(i.Value(), 0)
				Expect(i.Close()).To(Succeed())
				return series
			}
		})

		It("Should scan the offsets of a range once for every iterator", func(
			ctx SpecContext,
		) {
			Expect(readFrom(ctx, 11*telem.SecondTS)).To(MatchSeriesDataV("be"))
			Expect(str.src.Readers).To(Equal(2))
			Expect(readFrom(ctx, 11*telem.SecondTS)).To(MatchSeriesDataV("be"))
			Expect(str.src.Readers).To(Equal(1))
		})

		It("Should scan only the new bytes of a range that grew, and read a shorter "+
			"view of the range from the grown table", func(ctx SpecContext) {
			Expect(readFrom(ctx, 11*telem.SecondTS)).To(MatchSeriesDataV("be"))
			show(long, 3)
			Expect(readFrom(ctx, 11*telem.SecondTS)).To(MatchSeriesDataV("be", "gamma"))
			Expect(str.src.Readers).To(Equal(2))
			Expect(str.src.Lowest).To(Equal(int64(4 + len("alpha"))))
			show(short, 2)
			Expect(readFrom(ctx, 11*telem.SecondTS)).To(MatchSeriesDataV("be"))
			Expect(str.src.Readers).To(Equal(1))
		})

		It("Should scan the ranges at two locations apart", func(ctx SpecContext) {
			Expect(readFrom(ctx, 11*telem.SecondTS)).To(MatchSeriesDataV("be"))
			str.src.Ranges[0].Location = domain.Location{Segment: 1, Offset: 64}
			str.src.Ranges[0].Data = telem.NewSeriesV("a", "delta").Data
			Expect(readFrom(ctx, 11*telem.SecondTS)).To(MatchSeriesDataV("delta"))
			Expect(str.src.Readers).To(Equal(2))
		})

		It("Should give no sample past the count of the range", func(ctx SpecContext) {
			show(long, 3)
			str.src.Ranges[0].Samples = 2
			Expect(readFrom(ctx, 10*telem.SecondTS)).
				To(MatchSeriesDataV("alpha", "be"))
		})
	})
})
