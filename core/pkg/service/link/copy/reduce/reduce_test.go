// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package reduce_test

import (
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/reduce"
	"github.com/synnaxlabs/x/telem"
)

const (
	clock  channel.Key = 1
	first  channel.Key = 2
	second channel.Key = 3
)

// epoch is the time of sample 0 of each domain.
const epoch = 1000 * telem.SecondTS

// stamps returns the times of samples from up to to of a domain, one second apart.
func stamps(domain, from, to uint32) telem.Series {
	times := make([]telem.TimeStamp, 0, to-from)
	for i := from; i < to; i++ {
		times = append(times, epoch+telem.TimeStamp(i)*telem.SecondTS)
	}
	return place(telem.NewSeries(times), domain, from)
}

// place gives s the clock of the specs and the alignment of sample from of a domain.
func place(s telem.Series, domain, from uint32) telem.Series {
	s.Clock, s.Alignment = uint32(clock), telem.NewAlignment(domain, from)
	return s
}

// values returns the samples of key in fr, and their alignments.
func values[T telem.FixedSample](
	fr framer.Frame, key channel.Key,
) (all []T, at []telem.Alignment) {
	for _, s := range fr.Get(key).Series {
		for i := range int(s.Len()) {
			all = append(all, s.ValueAt[T](i))
			at = append(at, s.Alignment.AddSamples(uint32(i)))
		}
	}
	return all, at
}

// expectTimed asserts that one series of the clock in fr holds the time of each sample
// of every other series, as writer.Writer needs.
func expectTimed(fr framer.Frame) {
	GinkgoHelper()
	for key, s := range fr.Entries() {
		at := s.AlignmentBounds()
		Expect(lo.SomeBy(fr.Get(clock).Series, func(c telem.Series) bool {
			held := c.AlignmentBounds()
			return held.Lower <= at.Lower && held.Upper >= at.Upper
		})).To(BeTrue(), "channel %v has points with no times", key)
	}
}

// reduced returns what r makes of frames, with its open groups at the end.
func reduced(r *reduce.Reducer, frames ...framer.Frame) framer.Frame {
	GinkgoHelper()
	var out framer.Frame
	for _, fr := range frames {
		points, apart := r.Add(fr)
		Expect(apart).To(BeEmpty())
		expectTimed(points)
		out = out.Extend(points)
	}
	open, apart := r.End()
	Expect(apart).To(BeEmpty())
	expectTimed(open)
	return out.Extend(open)
}

// timed returns a frame with the times of samples from up to to of domain 1, and
// series.
func timed(from, to uint32, series map[channel.Key]telem.Series) framer.Frame {
	fr := frame.NewUnary(clock, stamps(1, from, to))
	for key, s := range series {
		fr = fr.Append(key, s)
	}
	return fr
}

// at returns the time of sample i of a domain.
func at(i int) telem.TimeStamp { return epoch + telem.TimeStamp(i)*telem.SecondTS }

// points returns the alignments of n points of domain 1 that follow each other, the
// first of which is point from.
func points(from, n uint32) []telem.Alignment {
	return lo.Times(int(n), func(i int) telem.Alignment {
		return telem.NewAlignment(1, from+uint32(i))
	})
}

var _ = Describe("Reducer", func() {
	DescribeTable("Should give what one reduction of all samples gives",
		func(aggregation telem.Aggregation, dataType telem.DataType) {
			const count, size = 1003, 10
			var (
				random  = rand.New(rand.NewPCG(uint64(GinkgoRandomSeed()), 0))
				samples telem.Series
			)
			if dataType == telem.Float64T {
				samples = telem.NewSeries(lo.Times(count, func(int) float64 {
					return random.NormFloat64()
				}))
			} else {
				samples = telem.NewSeries(lo.Times(count, func(int) int32 {
					return random.Int32()
				}))
			}
			var frames []framer.Frame
			for from := uint32(0); from < count; {
				to := min(from+1+random.Uint32N(25), count)
				_, rest := samples.SplitAt(int64(from))
				part, _ := rest.SplitAt(int64(to - from))
				frames = append(frames, timed(from, to, map[channel.Key]telem.Series{
					first: place(part, 1, from),
				}))
				from = to
			}
			fr := reduced(reduce.New(aggregation, size, 1), frames...)

			whole, _, _ := place(samples, 1, 0).ReduceCut(aggregation, size)
			timeOf := aggregation
			if aggregation == telem.AggregationAverage {
				timeOf = telem.AggregationDecimate
			}
			times, _, _ := stamps(1, 0, count).ReduceCut(timeOf, size)
			gotTimes, gotAt := values[telem.TimeStamp](fr, clock)
			Expect(
				gotTimes,
			).To(Equal(lo.Times(int(times.Len()), func(i int) telem.TimeStamp {
				return times.ValueAt[telem.TimeStamp](i)
			})))
			Expect(gotAt).To(Equal(points(0, uint32(times.Len()))))
			if dataType == telem.Float64T {
				got, at := values[float64](fr, first)
				Expect(at).To(Equal(gotAt))
				for i, v := range got {
					Expect(v).To(BeNumerically("~", whole.ValueAt[float64](i), 1e-9))
				}
				return
			}
			got, at := values[int32](fr, first)
			Expect(at).To(Equal(gotAt))
			Expect(got).To(Equal(lo.Times(int(whole.Len()), func(i int) int32 {
				return whole.ValueAt[int32](i)
			})))
		},
		Entry("averages of decimals", telem.AggregationAverage, telem.Float64T),
		Entry("averages of whole numbers", telem.AggregationAverage, telem.Int32T),
		Entry("extremes of decimals", telem.AggregationMinMax, telem.Float64T),
		Entry("extremes of whole numbers", telem.AggregationMinMax, telem.Int32T),
	)

	DescribeTable(
		"Should leave out a group that a channel holds less of than its clock",
		func(aggregation telem.Aggregation, times []telem.TimeStamp, one, two []int32) {
			r := reduce.New(aggregation, 4, 2)
			fr, apart := r.Add(timed(0, 6, map[channel.Key]telem.Series{
				first:  place(telem.NewSeriesV[int32](0, 1, 2, 3, 4), 1, 0),
				second: place(telem.NewSeriesV[int32](30, 40, 50), 1, 3),
			}))
			expectTimed(fr)
			Expect(apart).To(ConsistOf(
				late.Fill{Channel: second, TimeRange: at(3).Range(at(3) + 1)},
			))
			next, apart := r.Add(timed(6, 11, map[channel.Key]telem.Series{
				second: place(telem.NewSeriesV[int32](60, 70, 80, 90), 1, 6),
			}))
			expectTimed(next)
			Expect(apart).To(ConsistOf(
				late.Fill{Channel: first, TimeRange: at(4).Range(at(4) + 1)},
			))
			open, apart := r.End()
			expectTimed(open)
			Expect(apart).To(ConsistOf(
				late.Fill{Channel: second, TimeRange: at(8).Range(at(9) + 1)},
			))
			fr = fr.Extend(next).Extend(open)
			gotTimes, _ := values[telem.TimeStamp](fr, clock)
			Expect(gotTimes).To(Equal(times))
			got, _ := values[int32](fr, first)
			Expect(got).To(Equal(one))
			got, _ = values[int32](fr, second)
			Expect(got).To(Equal(two))
		},
		Entry("averages", telem.AggregationAverage,
			[]telem.TimeStamp{at(0), at(4), at(8)}, []int32{1}, []int32{55}),
		Entry("extremes", telem.AggregationMinMax,
			[]telem.TimeStamp{at(0), at(3), at(4), at(7), at(8), at(10)},
			[]int32{0, 3}, []int32{40, 70}),
	)

	It("Should give each group of a channel that is alone", func() {
		// The first of the two types reduces to no point, and the clock has samples of
		// both.
		fr := reduced(reduce.New(telem.AggregationAverage, 4, 1),
			timed(0, 2, map[channel.Key]telem.Series{
				first: place(telem.NewSeriesV[int32](1000, 1000), 1, 0),
			}),
			timed(2, 4, map[channel.Key]telem.Series{
				first: place(telem.NewSeriesV(2.5, 3.5), 1, 2),
			}),
		)
		got, places := values[float64](fr, first)
		Expect(got).To(Equal([]float64{3}))
		Expect(places).To(Equal(points(0, 1)))
		times, _ := values[telem.TimeStamp](fr, clock)
		Expect(times).To(Equal([]telem.TimeStamp{at(0)}))
	})

	It("Should give one point for extremes of one sample", func() {
		r := reduce.New(telem.AggregationMinMax, 4, 1)
		fr := reduced(r,
			timed(3, 9, map[channel.Key]telem.Series{
				first: place(telem.NewSeriesV[int32](7, 1, 5, 4, 2, 9), 1, 3),
			}),
		)
		times, _ := values[telem.TimeStamp](fr, clock)
		Expect(times).To(Equal([]telem.TimeStamp{at(3), at(4), at(7), at(8)}))
		got, places := values[int32](fr, first)
		Expect(got).To(Equal([]int32{7, 1, 5, 9}))
		Expect(places).To(Equal(append(points(0, 1), points(2, 3)...)))
	})

	It("Should end a group where its stretch of the clock ends", func() {
		r := reduce.New(telem.AggregationAverage, 4, 1)
		fr := frame.NewUnary(clock, stamps(1, 0, 6)).
			Append(first, place(telem.NewSeriesV[int32](0, 1, 2, 3, 10, 20), 1, 0))
		ended, _ := r.Add(fr)
		got, places := values[int32](ended, first)
		Expect(got).To(Equal([]int32{1}))
		Expect(places).To(Equal(points(0, 1)))
		fr = frame.NewUnary(clock, stamps(2, 6, 8)).
			Append(first, place(telem.NewSeriesV[int32](100, 200), 2, 6))
		ended, _ = r.Add(fr)
		expectTimed(ended)
		got, places = values[int32](ended, first)
		Expect(got).To(Equal([]int32{15, 150}))
		Expect(places).To(Equal([]telem.Alignment{
			telem.NewAlignment(1, 1), telem.NewAlignment(2, 1),
		}))
		open, _ := r.End()
		Expect(open.Empty()).To(BeTrue())
	})

	It("Should say whether a group waits for more samples", func() {
		r := reduce.New(telem.AggregationAverage, 4, 1)
		add := func(from, to uint32, samples ...int32) {
			r.Add(timed(from, to, map[channel.Key]telem.Series{
				first: place(telem.NewSeries(samples), 1, from),
			}))
		}
		Expect(r.IsOpen()).To(BeFalse())
		add(0, 2, 10, 20)
		Expect(r.IsOpen()).To(BeTrue())
		add(2, 4, 30, 40)
		Expect(r.IsOpen()).To(BeFalse())
		add(4, 5, 50)
		Expect(r.IsOpen()).To(BeTrue())
		r.End()
		Expect(r.IsOpen()).To(BeFalse())
	})

	It("Should forget the open groups once it ended them", func() {
		r := reduce.New(telem.AggregationAverage, 4, 1)
		add := func(from, to uint32, samples ...int32) framer.Frame {
			fr, _ := r.Add(timed(from, to, map[channel.Key]telem.Series{
				first: place(telem.NewSeries(samples), 1, from),
			}))
			return fr
		}
		end := func() framer.Frame {
			fr, _ := r.End()
			return fr
		}
		Expect(add(0, 2, 10, 20).Empty()).To(BeTrue())
		got, _ := values[int32](end(), first)
		Expect(got).To(Equal([]int32{15}))
		Expect(end().Empty()).To(BeTrue())
		got, _ = values[int32](add(2, 4, 30, 40), first)
		Expect(got).To(Equal([]int32{35}))
	})
})
