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
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// placed returns s with its clock set to clock and its first sample at sample.
func placed(s telem.Series, clock, sample uint32) telem.Series {
	s.Clock = clock
	s.Alignment = telem.NewAlignment(1, sample)
	return s
}

// stampsOf returns the times of the series at raw position i of fr.
func stampsOf(fr telem.Frame[uint32], i int) []telem.TimeStamp {
	GinkgoHelper()
	t := MustBeOk(fr.Time(i))
	stamps := make([]telem.TimeStamp, t.Len())
	for j := range stamps {
		stamps[j] = t.ValueAt[telem.TimeStamp](j)
	}
	return stamps
}

// expectNoTime asserts that the series at raw position i of fr has no times.
func expectNoTime(fr telem.Frame[uint32], i int) {
	GinkgoHelper()
	t, ok := fr.Time(i)
	Expect(ok).To(BeFalse())
	Expect(t).To(BeZero())
}

var _ = Describe("Time", func() {
	It("Should give the values of a series that is its own clock", func() {
		fr := telem.UnaryFrame[uint32](5, placed(telem.NewSeriesSecondsTSV(1, 2), 5, 0))
		Expect(
			stampsOf(fr, 0),
		).To(Equal([]telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}))
	})

	It("Should give the values of an int64 series that is its own clock", func() {
		fr := telem.UnaryFrame[uint32](5, placed(telem.NewSeriesV[int64](7, 9), 5, 0))
		Expect(stampsOf(fr, 0)).To(Equal([]telem.TimeStamp{7, 9}))
	})

	It("Should give no time for a timestamp series with no clock", func() {
		fr := telem.UnaryFrame[uint32](5, placed(telem.NewSeriesSecondsTSV(1, 2), 0, 0))
		expectNoTime(fr, 0)
	})

	It("Should take the times of the clock series with the same bounds", func() {
		fr := telem.MultiFrame(
			[]uint32{5, 6},
			[]telem.Series{
				placed(telem.NewSeriesSecondsTSV(1, 2), 5, 0),
				placed(telem.NewSeriesV[float32](10, 20), 5, 0),
			},
		)
		t := MustBeOk(fr.Time(1))
		Expect(t.DataType).To(Equal(telem.TimestampT))
		Expect(t.Alignment).To(Equal(telem.NewAlignment(1, 0)))
		Expect(t.TimeRange).To(Equal(telem.TimeRange{
			Start: telem.SecondTS,
			End:   2*telem.SecondTS + 1,
		}))
		Expect(
			stampsOf(fr, 1),
		).To(Equal([]telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}))
	})

	It("Should give each of two series with equal bounds its own clock series", func() {
		fr := telem.MultiFrame(
			[]uint32{5, 6, 5, 6},
			[]telem.Series{
				placed(telem.NewSeriesSecondsTSV(1, 2), 5, 0),
				placed(telem.NewSeriesV[float32](10, 20), 5, 0),
				placed(telem.NewSeriesSecondsTSV(3, 4), 5, 0),
				placed(telem.NewSeriesV[float32](30, 40), 5, 0),
			},
		)
		Expect(
			stampsOf(fr, 1),
		).To(Equal([]telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}))
		Expect(
			stampsOf(fr, 3),
		).To(Equal([]telem.TimeStamp{3 * telem.SecondTS, 4 * telem.SecondTS}))
	})

	It("Should match series of other lengths from one start by their bounds", func() {
		fr := telem.MultiFrame(
			[]uint32{6, 6, 5, 5},
			[]telem.Series{
				placed(telem.NewSeriesV[float32](10, 20, 30), 5, 0),
				placed(telem.NewSeriesV[float32](40, 50), 5, 0),
				placed(telem.NewSeriesSecondsTSV(1, 2), 5, 0),
				placed(telem.NewSeriesSecondsTSV(3, 4, 5), 5, 0),
			},
		)
		Expect(stampsOf(fr, 0)).To(Equal([]telem.TimeStamp{
			3 * telem.SecondTS, 4 * telem.SecondTS, 5 * telem.SecondTS,
		}))
		Expect(
			stampsOf(fr, 1),
		).To(Equal([]telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}))
	})

	It("Should give only the times that cover the first samples", func() {
		fr := telem.MultiFrame(
			[]uint32{5, 6},
			[]telem.Series{
				placed(telem.NewSeriesSecondsTSV(1, 2), 5, 0),
				placed(telem.NewSeriesV[float32](10, 20, 30), 5, 0),
			},
		)
		Expect(
			stampsOf(fr, 1),
		).To(Equal([]telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS}))
	})

	It("Should take the times from the offset of a clock that starts earlier", func() {
		fr := telem.MultiFrame(
			[]uint32{5, 6},
			[]telem.Series{
				placed(telem.NewSeriesSecondsTSV(1, 2, 3, 4), 5, 0),
				placed(telem.NewSeriesV[float32](30, 40), 5, 2),
			},
		)
		t := MustBeOk(fr.Time(1))
		Expect(t.Alignment).To(Equal(telem.NewAlignment(1, 2)))
		Expect(
			stampsOf(fr, 1),
		).To(Equal([]telem.TimeStamp{3 * telem.SecondTS, 4 * telem.SecondTS}))
	})

	DescribeTable("Should find no times",
		expectNoTime,
		Entry(
			"when the frame holds no series of the clock",
			telem.UnaryFrame[uint32](
				6,
				placed(telem.NewSeriesV[float32](10), 5, 0),
			),
			0,
		),
		Entry("when the clock series starts after the series",
			telem.MultiFrame(
				[]uint32{5, 6},
				[]telem.Series{
					placed(telem.NewSeriesSecondsTSV(2), 5, 1),
					placed(telem.NewSeriesV[float32](10, 20), 5, 0),
				},
			), 1),
		Entry("when the clock series is masked",
			telem.MultiFrame(
				[]uint32{5, 6},
				[]telem.Series{
					placed(telem.NewSeriesSecondsTSV(1), 5, 0),
					placed(telem.NewSeriesV[float32](10), 5, 0),
				},
			).KeepKeys(set.New[uint32](6)), 1),
		Entry("when the clock series does not hold 64-bit times",
			telem.MultiFrame(
				[]uint32{5, 6},
				[]telem.Series{
					placed(telem.NewSeriesV[float32](1), 5, 0),
					placed(telem.NewSeriesV[float32](10), 5, 0),
				},
			), 1),
		Entry("when a sample stands for a group of stored samples",
			telem.MultiFrame(
				[]uint32{5, 6},
				[]telem.Series{
					placed(telem.NewSeriesSecondsTSV(1, 2), 5, 0),
					func() telem.Series {
						s := placed(telem.NewSeriesV[float32](10), 5, 0)
						s.AlignmentMultiple = 2
						return s
					}(),
				},
			), 1),
	)
})

var _ = Describe("Times", func() {
	It("Should give what Time gives for each series of a frame of any shape", func() {
		r := rand.New(rand.NewPCG(1, 2))
		for range 500 {
			var (
				fr      telem.Frame[uint32]
				count   = r.IntN(60)
				exclude []uint32
			)
			for range count {
				var (
					key    = uint32(1 + r.IntN(6))
					clock  = uint32(r.IntN(4))
					number = uint32(r.IntN(12))
					length = r.IntN(4)
					s      telem.Series
				)
				if key <= 3 {
					stamps := make([]telem.TimeStamp, length)
					for i := range stamps {
						stamps[i] = telem.TimeStamp(r.IntN(100))
					}
					s, clock = telem.NewSeries(stamps), key
				} else {
					s = telem.NewSeries(make([]float32, length))
				}
				s = placed(s, clock, number)
				if key == 6 {
					s.AlignmentMultiple = 3
				}
				fr = fr.Append(key, s)
			}
			if r.IntN(4) == 0 {
				exclude = append(exclude, uint32(1+r.IntN(6)))
				fr = fr.ExcludeKeys(exclude)
			}
			times := fr.Times()
			Expect(times).To(HaveLen(len(fr.RawKeys())))
			for i := range times {
				if fr.ShouldExcludeRaw(i) {
					Expect(times[i]).To(BeZero())
					continue
				}
				want, _ := fr.Time(i)
				Expect(times[i]).To(Equal(want))
			}
		}
	})

	It("Should take the times of a clock with a series for each sample", func() {
		var fr telem.Frame[uint32]
		for i := range uint32(100) {
			number := 2 * i
			fr = fr.Append(7, placed(telem.NewSeriesV(float32(i)), 5, number)).
				Append(5, placed(telem.NewSeriesSecondsTSV(telem.TimeStamp(i)), 5, number))
		}
		for i, t := range fr.Times() {
			Expect(t.ValueAt[telem.TimeStamp](0)).
				To(Equal(telem.TimeStamp(i/2) * telem.SecondTS))
		}
	})
})
