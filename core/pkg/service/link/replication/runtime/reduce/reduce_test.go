// Copyright 2027 Synnax Labs, Inc.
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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/reduce"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/slot"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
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

// reduced returns what r makes of frames, with its open slots at the end.
func reduced(r *reduce.Reducer, frames ...framer.Frame) framer.Frame {
	GinkgoHelper()
	var out framer.Frame
	for _, fr := range frames {
		points := MustSucceed(r.Add(fr))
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

// points returns the first n alignments that a Reducer gives to points that follow each
// other.
func points(n int) []telem.Alignment {
	return lo.Times(n, func(i int) telem.Alignment {
		return telem.NewAlignment(1, uint32(i)+1)
	})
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
	const seconds = slot.Slot(telem.SecondTS)

	DescribeTable("Should give the value of all samples of each slot",
		func(aggregation telem.Aggregation) {
			const count = 1003
			var (
				random  = rand.New(rand.NewPCG(uint64(GinkgoRandomSeed()), 0))
				samples = lo.Times(count, func(int) int32 { return random.Int32() })
				frames  []framer.Frame
			)
			for from := uint32(0); from < count; {
				to := min(from+1+random.Uint32N(25), count)
				frames = append(frames, timed(from, to, map[channel.Key]telem.Series{
					first: place(telem.NewSeries(samples[from:to]), 1, from),
				}))
				from = to
			}
			fr := reduced(reduce.New(aggregation, 10*seconds), frames...)
			var (
				expected []int32
				times    []telem.TimeStamp
			)
			for i, in := range lo.Chunk(samples, 10) {
				from := i * 10
				low, high := slices.Index(
					in,
					slices.Min(in),
				), slices.Index(
					in,
					slices.Max(in),
				)
				switch aggregation {
				case telem.AggregationDecimate:
					expected, times = append(expected, in[0]), append(times, at(from))
				case telem.AggregationAverage:
					sum := lo.SumBy(in, func(v int32) int64 { return int64(v) })
					expected = append(expected, int32(sum/int64(len(in))))
					times = append(times, at(from))
				case telem.AggregationMinMax:
					expected = append(expected, in[min(low, high)], in[max(low, high)])
					times = append(times, at(from), at(from+len(in)-1))
				default:
					Fail("no such aggregation")
				}
			}
			got, places := values[int32](fr, first)
			Expect(got).To(Equal(expected))
			Expect(places).To(Equal(points(len(places))))
			gotTimes, places := values[telem.TimeStamp](fr, clock)
			Expect(gotTimes).To(Equal(times))
			Expect(places).To(Equal(points(len(places))))
		},
		Entry("first samples", telem.AggregationDecimate),
		Entry("averages", telem.AggregationAverage),
		Entry("extremes", telem.AggregationMinMax),
	)

	DescribeTable("Should give a long slot the same of its samples as of shorter slots",
		func(aggregation telem.Aggregation) {
			samples := timed(1, 28, map[channel.Key]telem.Series{
				first: place(telem.NewSeries(lo.Times(27, func(i int) int32 {
					return int32(i * 7 % 27)
				})), 1, 1),
			})
			short := reduced(reduce.New(aggregation, 3*seconds), samples)
			again, _ := values[int32](
				reduced(reduce.New(aggregation, 9*seconds), short), first,
			)
			once, _ := values[int32](
				reduced(reduce.New(aggregation, 9*seconds), samples), first,
			)
			Expect(again).To(Equal(once))
		},
		Entry("first samples", telem.AggregationDecimate),
		Entry("extremes", telem.AggregationMinMax),
	)

	It("Should give the slots of one frame as one series", func() {
		r := reduce.New(telem.AggregationAverage, 2*seconds)
		fr := MustSucceed(r.Add(timed(0, 9, map[channel.Key]telem.Series{
			first: place(telem.NewSeriesV[int32](0, 2, 4, 6, 8, 10, 12, 14, 16), 1, 0),
		})))
		Expect(fr.Get(first).Series).To(HaveLen(1))
		got, _ := values[int32](fr, first)
		Expect(got).To(Equal([]int32{1, 5, 9, 13}))
	})

	It("Should give the same slots wherever the samples begin", func() {
		fr := reduced(reduce.New(telem.AggregationAverage, 4*seconds),
			timed(3, 9, map[channel.Key]telem.Series{
				first: place(telem.NewSeriesV[int32](7, 1, 5, 4, 2, 9), 1, 3),
			}),
		)
		times, _ := values[telem.TimeStamp](fr, clock)
		Expect(times).To(Equal([]telem.TimeStamp{at(3), at(4), at(8)}))
		got, _ := values[int32](fr, first)
		Expect(got).To(Equal([]int32{7, 3, 9}))
	})

	It("Should give one point for extremes of one sample", func() {
		fr := reduced(reduce.New(telem.AggregationMinMax, 4*seconds),
			timed(3, 9, map[channel.Key]telem.Series{
				first: place(telem.NewSeriesV[int32](7, 1, 5, 4, 2, 9), 1, 3),
			}),
		)
		times, _ := values[telem.TimeStamp](fr, clock)
		Expect(times).To(Equal([]telem.TimeStamp{at(3), at(4), at(7), at(8)}))
		got, _ := values[int32](fr, first)
		Expect(got).To(Equal([]int32{7, 1, 5, 9}))
	})

	DescribeTable("Should let samples stand for a slot that has no such value",
		func(aggregation telem.Aggregation, expected ...string) {
			fr := reduced(reduce.New(aggregation, 4*seconds),
				timed(1, 3, map[channel.Key]telem.Series{
					first: place(telem.NewSeriesV("b", "cc"), 1, 1),
				}),
				timed(3, 7, map[channel.Key]telem.Series{
					first: place(telem.NewSeriesV("d", "", "ff", "g"), 1, 3),
				}),
			)
			got := lo.FlatMap(fr.Get(first).Series, func(
				s telem.Series, _ int,
			) []string {
				return s.Unmarshal[string]()
			})
			Expect(got).To(Equal(expected))
		},
		Entry("as the first sample", telem.AggregationDecimate, "b", ""),
		Entry("in place of an average", telem.AggregationAverage, "b", ""),
		Entry("in place of extremes", telem.AggregationMinMax,
			"b", "d", "", "g"),
	)

	It("Should leave out the old type when the type changes inside a slot", func() {
		fr := reduced(reduce.New(telem.AggregationAverage, 4*seconds),
			timed(0, 2, map[channel.Key]telem.Series{
				first: place(telem.NewSeriesV[int32](1000, 1000), 1, 0),
			}),
			timed(2, 4, map[channel.Key]telem.Series{
				first: place(telem.NewSeriesV(2.5, 3.5), 1, 2),
			}),
		)
		got, _ := values[float64](fr, first)
		Expect(got).To(Equal([]float64{3}))
		times, _ := values[telem.TimeStamp](fr, clock)
		Expect(times).To(Equal([]telem.TimeStamp{at(0)}))
	})

	It("Should leave out the old unit when the unit changes inside a slot", func() {
		psi := place(telem.NewSeriesV[int64](2, 4), 1, 2)
		psi.Unit = 1
		fr := reduced(reduce.New(telem.AggregationAverage, 4*seconds),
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

	It("Should leave room where samples can still come between two points", func() {
		fr := reduced(reduce.New(telem.AggregationMinMax, 4*seconds),
			frame.NewUnary(clock, stamps(1, 0, 3)).
				Append(clock, stamps(2, 3, 6)).
				Append(clock, stamps(3, 8, 10)).
				Append(first, place(telem.NewSeriesV[int32](0, 1, 2), 1, 0)).
				Append(first, place(telem.NewSeriesV[int32](3, 4, 5), 2, 3)).
				Append(first, place(telem.NewSeriesV[int32](8, 9), 3, 8)),
		)
		got, places := values[int32](fr, first)
		Expect(got).To(Equal([]int32{0, 3, 4, 5, 8, 9}))
		follows := lo.Times(len(places)-1, func(i int) bool {
			return places[i]+1 == places[i+1]
		})
		Expect(follows).To(Equal([]bool{false, true, true, false, true}))
	})

	It("Should go on with the places after the end of the open slots", func() {
		r := reduce.New(telem.AggregationAverage, 2*seconds)
		one := reduced(r, timed(0, 4, map[channel.Key]telem.Series{
			first: place(telem.NewSeriesV[int32](0, 2, 4, 6), 1, 0),
		}))
		two := reduced(r, timed(4, 6, map[channel.Key]telem.Series{
			first: place(telem.NewSeriesV[int32](8, 10), 1, 4),
		}))
		_, before := values[int32](one, first)
		got, after := values[int32](two, first)
		Expect(got).To(Equal([]int32{9}))
		Expect(after).To(Equal([]telem.Alignment{before[1] + 1}))
		By("Leaving room when the samples begin again earlier")
		again := reduced(r, timed(4, 7, map[channel.Key]telem.Series{
			first: place(telem.NewSeriesV[int32](8, 10, 12), 1, 4),
		}))
		_, last := values[int32](again, first)
		Expect(last[0]).To(BeNumerically(">", after[0]+1))
	})

	It("Should give the value of each clock when a channel moves in a slot", func() {
		fr := reduced(reduce.New(telem.AggregationAverage, 4*seconds),
			frame.NewUnary(first, onOther(place(telem.NewSeriesV[int32](1, 3), 1, 0))).
				Append(first, place(telem.NewSeriesV[int32](4, 6), 2, 2)).
				Append(other, onOther(stamps(1, 0, 2))).
				Append(clock, stamps(2, 2, 4)),
		)
		got, _ := values[int32](fr, first)
		Expect(got).To(Equal([]int32{2, 5}))
		times, _ := values[telem.TimeStamp](fr, other)
		Expect(times).To(Equal([]telem.TimeStamp{at(0)}))
		times, _ = values[telem.TimeStamp](fr, clock)
		Expect(times).To(Equal([]telem.TimeStamp{at(2)}))
	})

	It("Should give channels with the same samples the same places", func() {
		fr := reduced(reduce.New(telem.AggregationAverage, 2*seconds),
			frame.NewUnary(clock, stamps(1, 0, 5)).
				Append(first, place(telem.NewSeriesV[int32](0, 2, 4, 6, 8), 1, 0)).
				Append(second, place(telem.NewSeriesV("a", "b", "c", "d", "e"), 1, 0)),
		)
		_, a := values[int32](fr, first)
		Expect(a).To(Equal(points(3)))
		Expect(fr.Get(second).Series).To(HaveLen(2))
		Expect(fr.Get(clock).Len()).To(BeEquivalentTo(3))
	})

	It("Should give each channel the times of its own samples", func() {
		fr := reduced(reduce.New(telem.AggregationAverage, 4*seconds),
			frame.NewUnary(clock, stamps(1, 0, 4)).
				Append(clock, stamps(2, 1, 4)).
				Append(first, place(telem.NewSeriesV[int32](0, 1, 2, 5), 1, 0)).
				Append(second, place(telem.NewSeriesV[int32](1, 2, 3), 2, 1)),
		)
		got, _ := values[int32](fr, second)
		Expect(got).To(Equal([]int32{2}))
		times, _ := values[telem.TimeStamp](fr, clock)
		Expect(times).To(Equal([]telem.TimeStamp{at(0), at(1)}))
	})

	It("Should return an error for samples without their times", func() {
		r := reduce.New(telem.AggregationAverage, 4*seconds)
		Expect(r.Add(frame.NewUnary(
			first, place(telem.NewSeriesV[int32](1, 2), 1, 0),
		))).Error().To(MatchError(reduce.ErrNoTimes))
	})

	It("Should give nothing more once it ended the open slots", func() {
		r := reduce.New(telem.AggregationAverage, 4*seconds)
		fr := reduced(r, timed(0, 2, map[channel.Key]telem.Series{
			first: place(telem.NewSeriesV[int32](10, 20), 1, 0),
		}))
		got, _ := values[int32](fr, first)
		Expect(got).To(Equal([]int32{15}))
		Expect(r.End().Empty()).To(BeTrue())
	})
})
