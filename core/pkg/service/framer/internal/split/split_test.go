// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package split_test

import (
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/split"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

const (
	clock channel.Key = iota + 1
	value
	other
	otherClock
)

// at places s at the given sample number of clock key.
func at(s telem.Series, key channel.Key, number uint32) telem.Series {
	s.Clock, s.Alignment = uint32(key), telem.NewAlignment(1, number)
	if s.DataType == telem.TimestampT && s.Len() > 0 {
		s.TimeRange = telem.TimeRange{
			Start: s.ValueAt[telem.TimeStamp](0),
			End:   s.ValueAt[telem.TimeStamp](-1) + 1,
		}
	}
	return s
}

// timed appends to fr a series of key on its clock with a value for each of seconds,
// from the sample number on, and the time of the series.
func timed(
	fr framer.Frame,
	key, clock channel.Key,
	number uint32,
	seconds ...telem.TimeStamp,
) framer.Frame {
	values := make([]int64, len(seconds))
	for i, s := range seconds {
		values[i] = int64(s)
	}
	times := at(telem.NewSeriesSecondsTSV(seconds...), clock, number)
	data := at(telem.NewSeriesV(values...), clock, number)
	data.TimeRange = times.TimeRange
	return fr.Append(key, data).Append(clock, times)
}

// values returns the values of each int64 series of key in fr.
func values(fr framer.Frame, key channel.Key) [][]int64 {
	series := fr.Get(key).Series
	if len(series) == 0 {
		return nil
	}
	out := make([][]int64, len(series))
	for i, s := range series {
		out[i] = s.Unmarshal[int64]()
	}
	return out
}

// cycle is a layer: the values of value and other, and the end that Next gives.
type cycle struct {
	value, other [][]int64
	next         telem.TimeStamp
}

func cycles(l *split.Layers) []cycle {
	var out []cycle
	for fr, next, ok := l.Next(); ok; fr, next, ok = l.Next() {
		out = append(out, cycle{
			value: values(fr, value),
			other: values(fr, other),
			next:  next,
		})
	}
	return out
}

var _ = Describe("At", func() {
	It("Should cut each series at the stamp", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2, 3)
		before, after := split.At(fr, 2*telem.SecondTS)
		Expect(values(before, value)).To(Equal([][]int64{{1}}))
		Expect(values(after, value)).To(Equal([][]int64{{2, 3}}))
		rest := after.Get(value).Series[0]
		Expect(rest.Alignment).To(Equal(telem.NewAlignment(1, 1)))
		Expect(rest.TimeRange.Start).To(Equal(2 * telem.SecondTS))
		Expect(before.Get(value).Series[0].TimeRange.End).To(Equal(2 * telem.SecondTS))
	})

	It("Should keep a series whole on one side of the stamp", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2)
		fr = timed(fr, value, clock, 2, 3, 4)
		before, after := split.At(fr, 3*telem.SecondTS)
		Expect(values(before, value)).To(Equal([][]int64{{1, 2}}))
		Expect(values(after, value)).To(Equal([][]int64{{3, 4}}))
	})

	It("Should cut a text series at a sample", func() {
		fr := framer.Frame{}.
			Append(value, at(telem.NewSeriesV("a", "bcd", "e"), clock, 0)).
			Append(clock, at(telem.NewSeriesSecondsTSV(1, 2, 3), clock, 0))
		before, after := split.At(fr, 3*telem.SecondTS)
		Expect(before.Get(value).Series[0].Unmarshal[string]()).
			To(Equal([]string{"a", "bcd"}))
		Expect(after.Get(value).Series[0].Unmarshal[string]()).To(Equal([]string{"e"}))
	})

	It("Should put a series with no stamps before the cut", func() {
		fr := framer.Frame{}.Append(value, telem.NewSeriesV[int64](1, 2))
		before, after := split.At(fr, 0)
		Expect(values(before, value)).To(Equal([][]int64{{1, 2}}))
		Expect(after.Count()).To(BeZero())
	})
})

var _ = Describe("Cut", func() {
	It("Should keep the time and the sample numbers of both parts", func() {
		s := at(telem.NewSeriesV[int64](1, 2, 3), clock, 4)
		s.TimeRange = telem.TimeRange{Start: 10, End: 31}
		head, tail := split.Cut(s, 2, 30)
		Expect(head.Unmarshal[int64]()).To(Equal([]int64{1, 2}))
		Expect(head.Alignment).To(Equal(telem.NewAlignment(1, 4)))
		Expect(head.TimeRange).To(Equal(telem.TimeRange{Start: 10, End: 30}))
		Expect(tail.Unmarshal[int64]()).To(Equal([]int64{3}))
		Expect(tail.Alignment).To(Equal(telem.NewAlignment(1, 6)))
		Expect(tail.TimeRange).To(Equal(telem.TimeRange{Start: 30, End: 31}))
	})
})

var _ = Describe("Layers", func() {
	const most = 8
	keys := set.New(value, other)

	It("Should give a frame with one series of each channel whole", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2)
		fr = timed(fr, other, otherClock, 0, 1, 5)
		l := split.NewLayers(fr, keys, most)
		layer, next, ok := l.Next()
		Expect(ok).To(BeTrue())
		Expect(next).To(Equal(telem.TimeStampMax))
		Expect(layer).To(Equal(fr))
		_, _, ok = l.Next()
		Expect(ok).To(BeFalse())
	})

	It("Should give a frame with no series once", func() {
		Expect(cycles(split.NewLayers(framer.Frame{}, keys, most))).To(Equal([]cycle{
			{next: telem.TimeStampMax},
		}))
	})

	It("Should cut a long series where a second one of another channel starts", func() {
		fr := timed(framer.Frame{}, other, otherClock, 0, 1, 2, 3, 4, 5, 6)
		fr = timed(fr, value, clock, 0, 1)
		fr = timed(fr, value, clock, 2, 3)
		fr = timed(fr, value, clock, 4, 5)
		Expect(cycles(split.NewLayers(fr, keys, most))).To(Equal([]cycle{
			{
				value: [][]int64{{1}},
				other: [][]int64{{1, 2}},
				next:  3 * telem.SecondTS,
			},
			{
				value: [][]int64{{3}},
				other: [][]int64{{3, 4}},
				next:  5 * telem.SecondTS,
			},
			{value: [][]int64{{5}}, other: [][]int64{{5, 6}}, next: telem.TimeStampMax},
		}))
	})

	It("Should leave a series that starts later for a later layer", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1)
		fr = timed(fr, value, clock, 2, 3)
		fr = timed(fr, other, otherClock, 0, 4)
		Expect(cycles(split.NewLayers(fr, keys, most))).To(Equal([]cycle{
			{value: [][]int64{{1}}, next: 3 * telem.SecondTS},
			{value: [][]int64{{3}}, other: [][]int64{{4}}, next: telem.TimeStampMax},
		}))
	})

	It("Should give all of a frame whose second series starts with the first", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2)
		fr = timed(fr, value, clock, 5, 1, 2)
		Expect(cycles(split.NewLayers(fr, keys, most))).To(Equal([]cycle{
			{value: [][]int64{{1, 2}, {1, 2}}, next: telem.TimeStampMax},
		}))
	})

	It("Should give the series with no stamps in the first layer", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1)
		fr = timed(fr, value, clock, 2, 3)
		fr = fr.Append(other, telem.NewSeriesV[int64](7))
		fr = fr.Append(other, at(telem.NewSeriesV[int64](8), 0, 1))
		l := split.NewLayers(fr, keys, most)
		// The series of other have no time range, so their start is 0.
		Expect(cycles(l)).To(Equal([]cycle{
			{other: [][]int64{{7}, {8}}, next: 0},
			{value: [][]int64{{1}}, next: 3 * telem.SecondTS},
			{value: [][]int64{{3}}, next: telem.TimeStampMax},
		}))
	})

	It("Should give the equal stamps of two clocks in one layer", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1)
		fr = timed(fr, value, clock, 2, 2)
		fr = timed(fr, other, otherClock, 0, 1)
		fr = timed(fr, other, otherClock, 2, 2)
		Expect(cycles(split.NewLayers(fr, keys, most))).To(Equal([]cycle{
			{value: [][]int64{{1}}, other: [][]int64{{1}}, next: 2 * telem.SecondTS},
			{value: [][]int64{{2}}, other: [][]int64{{2}}, next: telem.TimeStampMax},
		}))
	})

	It("Should cut a text series more than once", func() {
		fr := framer.Frame{}.
			Append(other, at(telem.NewSeriesV("a", "bcd", "", "e"), otherClock, 0)).
			Append(
				otherClock,
				at(telem.NewSeriesSecondsTSV(1, 2, 3, 4), otherClock, 0),
			)
		fr = timed(fr, value, clock, 0, 1)
		fr = timed(fr, value, clock, 2, 2)
		fr = timed(fr, value, clock, 4, 4)
		var got [][]string
		l := split.NewLayers(fr, keys, most)
		for layer, _, ok := l.Next(); ok; layer, _, ok = l.Next() {
			got = append(got, layer.Get(other).Series[0].Unmarshal[string]())
		}
		Expect(got).To(Equal([][]string{{"a"}, {"bcd", ""}, {"e"}}))
	})

	It("Should not count the series of a channel that is not read", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2, 3)
		fr = timed(fr, other, otherClock, 0, 1)
		fr = timed(fr, other, otherClock, 2, 2)
		l := split.NewLayers(fr, set.New(value), most)
		layer, next, ok := l.Next()
		Expect(ok).To(BeTrue())
		Expect(next).To(Equal(telem.TimeStampMax))
		Expect(values(layer, value)).To(Equal([][]int64{{1, 2, 3}}))
		_, _, ok = l.Next()
		Expect(ok).To(BeFalse())
	})

	It("Should end a layer after the most samples of a series", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2, 3, 4, 5)
		fr = timed(fr, other, otherClock, 0, 2, 4)
		Expect(cycles(split.NewLayers(fr, keys, 2))).To(Equal([]cycle{
			{
				value: [][]int64{{1, 2}},
				other: [][]int64{{2}},
				next:  3 * telem.SecondTS,
			},
			{
				value: [][]int64{{3, 4}},
				other: [][]int64{{4}},
				next:  5 * telem.SecondTS,
			},
			{value: [][]int64{{5}}, next: telem.TimeStampMax},
		}))
	})

	It(
		"Should keep more than the most samples together when they have one stamp",
		func() {
			fr := timed(framer.Frame{}, value, clock, 0, 1, 2, 2, 2, 3)
			Expect(cycles(split.NewLayers(fr, keys, 2))).To(Equal([]cycle{
				{value: [][]int64{{1}}, next: 2 * telem.SecondTS},
				{value: [][]int64{{2, 2, 2, 3}}, next: telem.TimeStampMax},
			}))
		},
	)

	It("Should allocate in proportion to the series", func() {
		allocated := func(n int) uint64 {
			fr := framer.Frame{}
			for i := range n {
				// The numbers have gaps, so each sample is a series.
				stamp := telem.TimeStamp(i + 1)
				fr = timed(fr, value, clock, uint32(2*i), stamp)
			}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			count := 0
			l := split.NewLayers(fr, keys, most)
			for _, _, ok := l.Next(); ok; _, _, ok = l.Next() {
				count++
			}
			runtime.ReadMemStats(&after)
			Expect(count).To(Equal(n))
			return after.TotalAlloc - before.TotalAlloc
		}
		Expect(allocated(4096)).To(BeNumerically("<", 5*allocated(1024)))
	})
})
