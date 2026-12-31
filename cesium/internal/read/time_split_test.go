// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("TimeSplit", func() {
	// Two pointers of 10 samples of 8 bytes each, a sample at each stamp from 10 to 19
	// and from 30 to 39.
	pointers := state.NewPointers(
		state.Pointer{First: 10, Last: 19, Length: 80, Samples: 10},
		state.Pointer{First: 30, Last: 39, Offset: 80, Length: 80, Samples: 10},
	)
	DescribeTable("LeftEnd should return the offset after the last sample not counted",
		func(want int64, counted ...telem.TimeRange) {
			Expect(read.NewTimeSplit(counted, nil).LeftEnd(pointers)).To(Equal(want))
		},
		Entry("with none counted", int64(160)),
		Entry("with the end counted", int64(120), telem.TimeRange{Start: 35, End: 40}),
		Entry("with the last pointer counted", int64(80),
			telem.TimeRange{Start: 25, End: 50}),
		Entry("with only the middle counted", int64(160),
			telem.TimeRange{Start: 15, End: 35}),
		Entry("with several ranges counted", int64(40),
			telem.TimeRange{Start: 30, End: 40}, telem.TimeRange{Start: 15, End: 20}),
		Entry("with all counted", int64(0), telem.TimeRange{Start: 0, End: 50}),
	)

	It("LeftEnd should return zero when no sample lies between the counted time ranges",
		func() {
			s := read.NewTimeSplit(
				[]telem.TimeRange{{Start: 0, End: 55}, {Start: 58, End: 200}}, nil,
			)
			// A sample at each tenth stamp from 10 to 100.
			Expect(s.LeftEnd(state.NewPointers(
				state.Pointer{First: 10, Last: 100, Length: 80, Samples: 10},
			))).To(BeZero())
		})

	// ranges cut the first pointer four times and the second one twice.
	ranges := []telem.TimeRange{
		{Start: 5, End: 11}, {Start: 12, End: 15}, {Start: 18, End: 33},
	}
	in := func(s *read.TimeSplit) []telem.Size {
		return lo.Map(ranges, func(tr telem.TimeRange, _ int) telem.Size {
			return s.In(tr)
		})
	}

	It("Should count the samples of each time range", func() {
		s := read.NewTimeSplit(ranges, nil)
		Expect(s.Add(pointers, 160)).To(Equal(telem.Size(72)))
		Expect(in(s)).To(Equal([]telem.Size{8, 24, 40}))
	})

	It("Should give the counted size in a range that is not counted", func() {
		s := read.NewTimeSplit(ranges[:2], []telem.TimeRange{{Start: 14, End: 40}})
		Expect(s.Add(pointers, 160)).To(Equal(telem.Size(32)))
		Expect(s.In(telem.TimeRange{Start: 14, End: 40})).To(Equal(telem.Size(8)))
	})

	It("Should split the stretch of many channels as one TimeSplit for each does",
		func() {
			shared := read.NewTimeSplit(ranges, nil)
			sum := make([]telem.Size, len(ranges))
			for _, size := range []telem.Size{160, 320, 640, 1280} {
				alone := read.NewTimeSplit(ranges, nil)
				Expect(shared.Add(pointers, size)).To(Equal(alone.Add(pointers, size)))
				for i, part := range in(alone) {
					sum[i] += part
				}
				Expect(in(shared)).To(Equal(sum))
			}
		})

	It("Should give parts that add up to what Add returns, to the byte", func() {
		var (
			s = read.NewTimeSplit(ranges, nil)
			// The ranges of touching hold each sample.
			touching = []telem.TimeRange{
				{Start: 0, End: 13},
				{Start: 13, End: 17},
				{Start: 17, End: 32},
				{Start: 32, End: 50},
			}
			all            = read.NewTimeSplit(touching, nil)
			counted, total telem.Size
		)
		for size := telem.Size(1); size < 500; size += 7 {
			counted += s.Add(pointers, size)
			Expect(all.Add(pointers, size)).To(Equal(size))
			total += size
		}
		Expect(lo.Sum(in(s))).To(Equal(counted))
		Expect(lo.SumBy(touching, all.In)).To(Equal(total))
	})

	It("Should count each of more stretches than it holds at once", func() {
		const count = 1<<18 + 10
		var (
			s       = read.NewTimeSplit(ranges, nil)
			counted telem.Size
		)
		for i := range telem.TimeStamp(count) {
			counted += s.Add(state.NewPointers(
				state.Pointer{First: 10, Last: 40 + i, Length: 80, Samples: 10},
			), 80)
		}
		Expect(counted).To(BeNumerically(">=", 8*count))
		Expect(lo.Sum(in(s))).To(Equal(counted))
	})

	It("LeftEnd should return zero for no pointers", func() {
		Expect(read.NewTimeSplit(nil, nil).LeftEnd(state.Pointers{})).To(BeZero())
	})
})
