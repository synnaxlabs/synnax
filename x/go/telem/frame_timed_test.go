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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// onClock returns s with its clock set to clock.
func onClock(s telem.Series, clock uint32) telem.Series {
	s.Clock = clock
	return s
}

var _ = Describe("KeepTimed", func() {
	var stamps, data telem.Series
	BeforeEach(func() {
		stamps = onClock(telem.NewSeriesSecondsTSV(1, 2), 5)
		data = onClock(telem.NewSeriesV[float32](1, 2), 5)
	})

	It("Should keep the time series that a kept series names as its clock", func() {
		fr := telem.MultiFrame([]uint32{5, 6}, []telem.Series{stamps, data})
		filtered := fr.KeepTimed(set.New[uint32](6), nil, nil)
		Expect(filtered.KeysSlice()).To(Equal([]uint32{5, 6}))
		Expect(filtered.SeriesSlice()).To(Equal([]telem.Series{stamps, data}))
	})

	It("Should keep a time series that comes after the series that names it", func() {
		fr := telem.MultiFrame([]uint32{6, 5}, []telem.Series{data, stamps})
		Expect(fr.KeepTimed(set.New[uint32](6), nil, nil).KeysSlice()).
			To(Equal([]uint32{6, 5}))
	})

	It("Should drop a time series that only an untimed series names", func() {
		fr := telem.MultiFrame([]uint32{5, 6}, []telem.Series{stamps, data})
		filtered := fr.KeepTimed(set.New[uint32](6), set.New[uint32](6), nil)
		Expect(filtered.KeysSlice()).To(Equal([]uint32{6}))
	})

	It(
		"Should keep a time series that a timed series names beside an untimed one",
		func() {
			other := onClock(telem.NewSeriesV[int8](3, 4), 5)
			fr := telem.MultiFrame(
				[]uint32{5, 6, 7},
				[]telem.Series{stamps, data, other},
			)
			filtered := fr.KeepTimed(set.New[uint32](6, 7), set.New[uint32](6), nil)
			Expect(filtered.KeysSlice()).To(Equal([]uint32{5, 6, 7}))
		},
	)

	It("Should drop a time series that no kept series names", func() {
		otherStamps := onClock(telem.NewSeriesSecondsTSV(3), 9)
		otherData := onClock(telem.NewSeriesV[float32](3), 9)
		fr := telem.MultiFrame(
			[]uint32{5, 6, 9, 10},
			[]telem.Series{stamps, data, otherStamps, otherData},
		)
		Expect(fr.KeepTimed(set.New[uint32](6), nil, nil).KeysSlice()).
			To(Equal([]uint32{5, 6}))
	})

	It("Should keep a requested time series once", func() {
		fr := telem.MultiFrame([]uint32{5, 6}, []telem.Series{stamps, data})
		Expect(fr.KeepTimed(set.New[uint32](5, 6), nil, nil).Count()).To(Equal(2))
	})

	It("Should keep no time series for a kept series with no clock", func() {
		untimed := telem.NewSeriesV[float32](1, 2)
		fr := telem.MultiFrame([]uint32{5, 6}, []telem.Series{stamps, untimed})
		Expect(fr.KeepTimed(set.New[uint32](6), nil, nil).KeysSlice()).
			To(Equal([]uint32{6}))
	})

	Describe("Owed clocks", func() {
		It("Should keep the time series of an owed clock that no series names", func() {
			fr := telem.MultiFrame([]uint32{5, 9}, []telem.Series{
				stamps,
				onClock(telem.NewSeriesSecondsTSV(3), 9),
			})
			filtered := fr.KeepTimed(set.New[uint32](6), nil, []uint32{5})
			Expect(filtered.KeysSlice()).To(Equal([]uint32{5}))
			Expect(filtered.SeriesSlice()).To(Equal([]telem.Series{stamps}))
		})

		It("Should keep an owed clock that a kept series also names once", func() {
			fr := telem.MultiFrame([]uint32{5, 6}, []telem.Series{stamps, data})
			Expect(fr.KeepTimed(set.New[uint32](6), nil, []uint32{5, 5}).KeysSlice()).
				To(Equal([]uint32{5, 6}))
		})

		It("Should keep an owed clock beside an untimed series", func() {
			fr := telem.MultiFrame([]uint32{5, 6}, []telem.Series{stamps, data})
			filtered := fr.KeepTimed(
				set.New[uint32](6),
				set.New[uint32](6),
				[]uint32{5},
			)
			Expect(filtered.KeysSlice()).To(Equal([]uint32{5, 6}))
		})

		It("Should keep the time series of many owed clocks", func() {
			var (
				keys   = make([]uint32, 0, 12)
				series = make([]telem.Series, 0, 12)
				owed   []uint32
			)
			for i := range uint32(12) {
				keys = append(keys, 1000+i)
				series = append(series, onClock(telem.NewSeriesSecondsTSV(1), 1000+i))
				if i%2 == 0 {
					owed = append(owed, 1000+i)
				}
			}
			owed = append(owed, 2000, 2001, 2002)
			filtered := telem.MultiFrame(keys, series).
				KeepTimed(set.New[uint32](), nil, owed)
			Expect(filtered.KeysSlice()).To(Equal(owed[:6]))
		})
	})

	It("Should filter a frame with more than 128 entries", func() {
		keys := make([]uint32, 0, 260)
		series := make([]telem.Series, 0, 260)
		for i := range uint32(130) {
			clock := 1000 + i
			keys = append(keys, i, clock)
			series = append(
				series,
				onClock(telem.NewSeriesV(float32(i)), clock),
				onClock(telem.NewSeriesSecondsTSV(telem.TimeStamp(i)), clock),
			)
		}
		filtered := telem.MultiFrame(keys, series).
			KeepTimed(set.New[uint32](3), nil, nil)
		Expect(filtered.KeysSlice()).To(Equal([]uint32{3, 1003}))
	})

	Describe("Many clocks", func() {
		// clocked returns a frame of n data series, each on its own clock, and their
		// time series, with a second data series on each of the first two clocks.
		clocked := func(n uint32) telem.Frame[uint32] {
			var (
				keys   = make([]uint32, 0, 2*n+2)
				series = make([]telem.Series, 0, 2*n+2)
			)
			for i := range n {
				clock := 1000 + i
				keys = append(keys, i, clock)
				series = append(
					series,
					onClock(telem.NewSeriesV(float32(i)), clock),
					onClock(telem.NewSeriesSecondsTSV(telem.TimeStamp(i)), clock),
				)
			}
			for i := range uint32(2) {
				keys = append(keys, 500+i)
				series = append(series, onClock(telem.NewSeriesV(float32(i)), 1000+i))
			}
			return telem.MultiFrame(keys, series)
		}

		// timed returns the keys of a frame from clocked that KeepTimed keeps for
		// the data keys up to n.
		timed := func(n uint32, kept ...uint32) []uint32 {
			out := make([]uint32, 0, 2*n+uint32(len(kept)))
			for i := range n {
				out = append(out, i, 1000+i)
			}
			return append(out, kept...)
		}

		It("Should keep the time series of many kept series", func() {
			keys := set.New[uint32](500, 501)
			for i := range uint32(12) {
				keys.Add(i)
			}
			filtered := clocked(20).KeepTimed(keys, nil, nil)
			Expect(filtered.KeysSlice()).To(Equal(timed(12, 500, 501)))
		})

		It("Should keep the time series of many kept series in a large frame", func() {
			keys := set.New[uint32](500, 501)
			for i := range uint32(100) {
				keys.Add(i)
			}
			filtered := clocked(130).KeepTimed(keys, nil, nil)
			Expect(filtered.KeysSlice()).To(Equal(timed(100, 500, 501)))
		})

		It("Should keep no time series that only untimed series name", func() {
			keys := set.New[uint32]()
			for i := range uint32(12) {
				keys.Add(i)
			}
			filtered := clocked(20).KeepTimed(keys, set.New[uint32](0, 1), nil)
			Expect(filtered.KeysSlice()).To(Equal(append(
				[]uint32{0, 1},
				timed(12)[4:]...,
			)))
		})
	})
})
