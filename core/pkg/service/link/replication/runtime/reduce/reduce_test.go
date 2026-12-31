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
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/reduce"
	"github.com/synnaxlabs/x/telem"
)

const (
	clock  channel.Key = 1
	first  channel.Key = 2
	second channel.Key = 3
	// other is a second clock.
	other channel.Key = 4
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

// onOther gives s the clock other.
func onOther(s telem.Series) telem.Series {
	s.Clock = uint32(other)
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

// expectTimed asserts that fr holds the times of each series in one series of its
// clock, as writer.Writer needs.
func expectTimed(fr framer.Frame) {
	GinkgoHelper()
	for key, s := range fr.Entries() {
		at := s.AlignmentBounds()
		times := fr.Get(channel.Key(s.Clock)).Series
		Expect(lo.SomeBy(times, func(c telem.Series) bool {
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
		points := r.Add(fr)
		expectTimed(points)
		out = out.Extend(points)
	}
	open := r.End()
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

// apart returns the alignment of the first point of a part that begins with sample
// first of domain and not with its group. No other point follows on to it.
func apart(domain, first uint32) telem.Alignment {
	return telem.NewAlignment(domain, 1<<31|first)
}

var _ = DescribeTable("Supports",
	func(aggregation telem.Aggregation, dataType telem.DataType, expected bool) {
		Expect(reduce.Supports(aggregation, dataType)).To(Equal(expected))
	},
	Entry("averages of decimals", telem.AggregationAverage, telem.Float32T, true),
	Entry("averages of times", telem.AggregationAverage, telem.TimestampT, true),
	Entry("averages of booleans", telem.AggregationAverage, telem.BooleanT, false),
	Entry("averages of text", telem.AggregationAverage, telem.StringT, false),
	Entry("extremes of whole numbers", telem.AggregationMinMax, telem.Uint8T, true),
	Entry("extremes of booleans", telem.AggregationMinMax, telem.BooleanT, true),
	Entry("extremes of keys", telem.AggregationMinMax, telem.UUIDT, false),
)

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
			fr := reduced(reduce.New(aggregation, size), frames...)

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

	It("Should leave out samples with no such values", func() {
		fr := reduced(reduce.New(telem.AggregationAverage, 2),
			timed(0, 5, map[channel.Key]telem.Series{
				first:  place(telem.NewSeriesV("a", "b", "c", "d", "e"), 1, 0),
				second: place(telem.NewSeriesV[int32](0, 2, 4, 6, 8), 1, 0),
			}),
		)
		Expect(fr.Get(first).Series).To(BeEmpty())
		got, places := values[int32](fr, second)
		Expect(got).To(Equal([]int32{1, 5, 8}))
		Expect(places).To(Equal(points(0, 3)))
	})

	It("Should leave out the old type when the type changes inside a group", func() {
		fr := reduced(reduce.New(telem.AggregationAverage, 4),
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

	It("Should leave out the old unit when the unit changes inside a group", func() {
		r := reduce.New(telem.AggregationAverage, 4)
		psi := place(telem.NewSeriesV[int64](2, 4), 1, 2)
		psi.Unit = 1
		fr := reduced(r,
			timed(0, 2, map[channel.Key]telem.Series{
				first: place(telem.NewSeriesV[int64](100, 100), 1, 0),
			}),
			timed(2, 4, map[channel.Key]telem.Series{first: psi}),
		)
		averages := fr.Get(first).Series
		Expect(averages).To(HaveLen(1))
		Expect(averages[0].Unit).To(Equal(uint16(1)))
		all, _ := values[int64](fr, first)
		Expect(all).To(Equal([]int64{3}))
	})

	It("Should give one point for extremes of one sample", func() {
		r := reduce.New(telem.AggregationMinMax, 4)
		fr := reduced(r,
			timed(3, 9, map[channel.Key]telem.Series{
				first: place(telem.NewSeriesV[int32](7, 1, 5, 4, 2, 9), 1, 3),
			}),
		)
		times, _ := values[telem.TimeStamp](fr, clock)
		Expect(times).To(Equal([]telem.TimeStamp{at(3), at(4), at(7), at(8)}))
		got, places := values[int32](fr, first)
		Expect(got).To(Equal([]int32{7, 1, 5, 9}))
		Expect(
			places,
		).To(Equal(append([]telem.Alignment{apart(1, 3)}, points(2, 3)...)))
	})

	It("Should end a group where its stretch of the clock ends", func() {
		r := reduce.New(telem.AggregationAverage, 4)
		fr := frame.NewUnary(clock, stamps(1, 0, 6)).
			Append(first, place(telem.NewSeriesV[int32](0, 1, 2, 3, 10, 20), 1, 0))
		ended := r.Add(fr)
		got, places := values[int32](ended, first)
		Expect(got).To(Equal([]int32{1}))
		Expect(places).To(Equal(points(0, 1)))
		fr = frame.NewUnary(clock, stamps(2, 6, 8)).
			Append(first, place(telem.NewSeriesV[int32](100, 200), 2, 6))
		ended = r.Add(fr)
		expectTimed(ended)
		got, places = values[int32](ended, first)
		Expect(got).To(Equal([]int32{15, 150}))
		Expect(places).To(Equal([]telem.Alignment{
			telem.NewAlignment(1, 1), apart(2, 6),
		}))
		Expect(r.End().Empty()).To(BeTrue())
	})

	It("Should give the times of a group whose channel moves to another clock", func() {
		r := reduce.New(telem.AggregationAverage, 4)
		ended := r.Add(frame.NewUnary(first,
			onOther(place(telem.NewSeriesV[int32](1, 3), 1, 0))).
			Append(first, place(telem.NewSeriesV[int32](4, 6), 2, 0)).
			Append(first, onOther(place(telem.NewSeriesV[int32](7, 9), 3, 0))).
			Append(other, onOther(stamps(1, 0, 2))).
			Append(clock, stamps(2, 0, 2)).
			Append(other, onOther(stamps(3, 0, 2))),
		)
		expectTimed(ended)
		got, _ := values[int32](ended, first)
		Expect(got).To(Equal([]int32{2, 5}))
		Expect(ended.Get(clock).Len()).To(BeEquivalentTo(1))
		By("Going on with the group on the clock that came back")
		ended = r.End()
		expectTimed(ended)
		got, _ = values[int32](ended, first)
		Expect(got).To(Equal([]int32{8}))
	})

	It("Should go on with a group that one of its channels left", func() {
		fr := reduced(reduce.New(telem.AggregationAverage, 4),
			frame.NewUnary(first, place(telem.NewSeriesV[int32](4, 6), 2, 0)).
				Append(first, onOther(place(telem.NewSeriesV[int32](7), 3, 0))).
				Append(second, place(telem.NewSeriesV[int32](1, 2, 3), 2, 0)).
				Append(clock, stamps(2, 0, 3)).
				Append(other, onOther(stamps(3, 0, 1))),
			frame.NewUnary(second, place(telem.NewSeriesV[int32](6), 2, 3)).
				Append(clock, stamps(2, 3, 4)),
		)
		got, _ := values[int32](fr, first)
		Expect(got).To(Equal([]int32{5, 7}))
		got, _ = values[int32](fr, second)
		Expect(got).To(Equal([]int32{3}))
		times, _ := values[telem.TimeStamp](fr, clock)
		Expect(times).To(HaveEach(at(0)))
	})

	It("Should end a group where the samples of a channel become text", func() {
		text := func(domain, from uint32) telem.Series {
			return place(telem.NewSeriesV("open", "closed"), domain, from)
		}
		By("Giving the values and their times in one frame")
		r := reduce.New(telem.AggregationAverage, 4)
		ended := r.Add(frame.NewUnary(first,
			onOther(place(telem.NewSeriesV[int32](1, 3), 1, 0))).
			Append(other, onOther(stamps(1, 0, 2))).
			Append(first, text(2, 0)).
			Append(clock, stamps(2, 0, 2)))
		expectTimed(ended)
		ended = ended.Extend(r.End())
		expectTimed(ended)
		got, _ := values[int32](ended, first)
		Expect(got).To(Equal([]int32{2}))
		By("Leaving out the numbers of a group that goes on as text")
		r = reduce.New(telem.AggregationAverage, 4)
		Expect(reduced(r,
			timed(0, 2, map[channel.Key]telem.Series{
				first: place(telem.NewSeriesV[int32](1, 3), 1, 0),
			}),
			timed(2, 4, map[channel.Key]telem.Series{first: text(1, 2)}),
		).Get(first).Series).To(BeEmpty())
	})

	It("Should give each part of a group that late samples divide", func() {
		r := reduce.New(telem.AggregationAverage, 4)
		// The type of the second channel changes in the group, so it begins later.
		fr := frame.NewUnary(clock, stamps(1, 0, 2)).
			Append(clock, stamps(2, 0, 1)).
			Append(clock, stamps(1, 3, 5)).
			Append(clock, stamps(2, 1, 2)).
			Append(clock, stamps(1, 5, 7)).
			Append(first, place(telem.NewSeriesV[int32](1, 3), 1, 0)).
			Append(first, place(telem.NewSeriesV[int32](10), 2, 0)).
			Append(first, place(telem.NewSeriesV[int32](4, 6), 1, 3)).
			Append(first, place(telem.NewSeriesV[int32](11), 2, 1)).
			Append(first, place(telem.NewSeriesV[int32](7, 9), 1, 5)).
			Append(second, place(telem.NewSeriesV("open", "closed"), 1, 0)).
			Append(second, place(telem.NewSeriesV("open"), 2, 0)).
			Append(second, place(telem.NewSeriesV("open"), 1, 3)).
			Append(second, place(telem.NewSeriesV[int32](6), 1, 4)).
			Append(second, place(telem.NewSeriesV[int32](11), 2, 1)).
			Append(second, place(telem.NewSeriesV[int32](8, 10), 1, 5))
		ended := r.Add(fr)
		expectTimed(ended)
		got, places := values[int32](ended, first)
		Expect(got).To(Equal([]int32{2, 10, 4, 6, 11}))
		Expect(lo.Uniq(places)).To(HaveLen(len(places)))
		_, others := values[int32](ended, second)
		Expect(others).To(Equal(places[3:]))
		times, at2 := values[telem.TimeStamp](ended, clock)
		Expect(at2).To(Equal(places))
		Expect(times[2:4]).To(Equal([]telem.TimeStamp{at(3), at(4)}))
		open := r.End()
		expectTimed(open)
		got, places = values[int32](open, first)
		Expect(got).To(Equal([]int32{8}))
		_, others = values[int32](open, second)
		Expect(others).To(Equal(places))
	})

	DescribeTable("Should leave room around a group without its first samples",
		func(a telem.Aggregation, expected ...telem.Alignment) {
			// Sample 4 begins the second group, and sample 5 is the first one left.
			fr := frame.NewUnary(clock, stamps(1, 0, 4)).
				Append(clock, stamps(1, 5, 12)).
				Append(first, place(telem.NewSeriesV[int32](0, 1, 2, 3), 1, 0)).
				Append(first, place(telem.NewSeriesV[int32](5, 6, 7, 8, 9, 10, 11), 1, 5))
			out := reduced(reduce.New(a, 4), fr)
			_, places := values[int32](out, first)
			Expect(places).To(Equal(expected))
			times, places := values[telem.TimeStamp](out, clock)
			Expect(places).To(Equal(expected))
			Expect(times).To(ContainElement(at(5)))
		},
		Entry("with averages", telem.AggregationAverage,
			telem.NewAlignment(1, 0), apart(1, 5), telem.NewAlignment(1, 2)),
		Entry(
			"with extremes",
			telem.AggregationMinMax,
			telem.NewAlignment(
				1,
				0,
			),
			telem.NewAlignment(1, 1),
			apart(1, 5),
			apart(1, 6),
			telem.NewAlignment(1, 4),
			telem.NewAlignment(1, 5),
		),
	)

	It("Should forget the open groups once it ended them", func() {
		r := reduce.New(telem.AggregationAverage, 4)
		add := func(from, to uint32, samples ...int32) framer.Frame {
			return r.Add(timed(from, to, map[channel.Key]telem.Series{
				first: place(telem.NewSeries(samples), 1, from),
			}))
		}
		Expect(add(0, 2, 10, 20).Empty()).To(BeTrue())
		got, _ := values[int32](r.End(), first)
		Expect(got).To(Equal([]int32{15}))
		Expect(r.End().Empty()).To(BeTrue())
		got, _ = values[int32](add(2, 4, 30, 40), first)
		Expect(got).To(Equal([]int32{35}))
	})
})
