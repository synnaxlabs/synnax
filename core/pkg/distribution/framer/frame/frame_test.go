// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package frame_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
)

var _ = Describe("Frame", func() {
	Describe("ToStorage", func() {
		It("Should convert to storage frame", func() {
			f := frame.NewMulti(
				[]channel.Key{1, 2},
				[]telem.Series{
					telem.NewSeriesV[int64](1, 2, 3),
					telem.NewSeriesV[int64](4, 5, 6),
				},
			)
			sf := f.ToStorage()
			Expect(sf.KeysSlice()).To(Equal([]cesium.ChannelKey{1, 2}))
			Expect(sf.SeriesSlice()).To(Equal(f.SeriesSlice()))
		})
	})

	Describe("TimeOf", func() {
		// on returns s on clock, with its first sample at alignment a.
		on := func(s telem.Series, clock uint32, a telem.Alignment) telem.Series {
			s.Clock, s.Alignment = clock, a
			return s
		}
		It("Should return the stamps under the clock of each series, in order", func() {
			first := on(telem.NewSeriesSecondsTSV(1, 2), 10, telem.NewAlignment(1, 0))
			second := on(telem.NewSeriesSecondsTSV(3), 11, telem.NewAlignment(2, 0))
			f := frame.NewMulti([]channel.Key{5, 10, 5, 11}, []telem.Series{
				on(telem.NewSeriesV(1.0, 2.0), 10, telem.NewAlignment(1, 0)),
				first,
				on(telem.NewSeriesV(3.0), 11, telem.NewAlignment(2, 0)),
				second,
			})
			Expect(f.TimeOf(5).Series).To(Equal([]telem.Series{first, second}))
		})

		It("Should return a series of stamps that holds two series once", func() {
			stamps := on(
				telem.NewSeriesSecondsTSV(1, 2, 3),
				10,
				telem.NewAlignment(1, 0),
			)
			f := frame.NewMulti([]channel.Key{5, 5, 10}, []telem.Series{
				on(telem.NewSeriesV(1.0), 10, telem.NewAlignment(1, 0)),
				on(telem.NewSeriesV(2.0, 3.0), 10, telem.NewAlignment(1, 1)),
				stamps,
			})
			Expect(f.TimeOf(5).Series).To(Equal([]telem.Series{stamps}))
		})

		It("Should name the clock in each series that it returns", func() {
			f := frame.NewMulti([]channel.Key{5, 10}, []telem.Series{
				on(telem.NewSeriesV(1.0), 10, telem.NewAlignment(1, 0)),
				on(telem.NewSeriesSecondsTSV(1), 0, telem.NewAlignment(1, 0)),
			})
			Expect(f.TimeOf(5).Series).To(HaveExactElements(
				HaveField("Clock", uint32(10)),
			))
		})

		DescribeTable("Should add no stamps for a series", func(f frame.Frame) {
			Expect(f.TimeOf(5).Series).To(BeEmpty())
		},
			Entry("with no clock", frame.NewMulti(
				[]channel.Key{5, 10},
				[]telem.Series{
					telem.NewSeriesV(1.0),
					on(telem.NewSeriesSecondsTSV(1), 10, 0),
				},
			)),
			Entry("whose clock the frame does not hold", frame.NewUnary(
				5,
				on(telem.NewSeriesV(1.0), 10, telem.NewAlignment(1, 0)),
			)),
			Entry("whose alignments no series of its clock holds", frame.NewMulti(
				[]channel.Key{5, 10},
				[]telem.Series{
					on(telem.NewSeriesV(1.0, 2.0), 10, telem.NewAlignment(1, 1)),
					on(telem.NewSeriesSecondsTSV(1, 2), 10, telem.NewAlignment(1, 0)),
				},
			)),
		)
	})

	Describe("KeepKeys", func() {
		It("Should filter frame to only include specified keys", func() {
			f := frame.NewMulti([]channel.Key{1, 2, 3}, []telem.Series{
				telem.NewSeriesV[int64](1, 2, 3),
				telem.NewSeriesV[int64](4, 5, 6),
				telem.NewSeriesV[int64](7, 8, 9),
			})
			filtered := f.KeepKeys(set.New[channel.Key](1, 3))
			Expect(filtered.KeysSlice()).To(Equal([]channel.Key{1, 3}))
			Expect(filtered.Count()).To(Equal(2))
			Expect(SeriesAt(filtered, 0)).To(Equal(telem.NewSeriesV[int64](1, 2, 3)))
			Expect(SeriesAt(filtered, 1)).To(Equal(telem.NewSeriesV[int64](7, 8, 9)))
		})

		It("Should return an empty frame when the set is empty", func() {
			f := frame.NewMulti([]channel.Key{1, 2}, []telem.Series{
				telem.NewSeriesV[int64](1, 2, 3),
				telem.NewSeriesV[int64](4, 5, 6),
			})
			Expect(f.KeepKeys(set.New[channel.Key]()).Count()).To(Equal(0))
		})
	})

	Describe("KeepTimed", func() {
		It("Should keep each key and the time series that a timed key names", func() {
			stamps := telem.NewSeriesSecondsTSV(1, 2)
			timed := telem.NewSeriesV[int64](1, 2)
			timed.Clock = 9
			untimed := telem.NewSeriesV[int64](3, 4)
			untimed.Clock = 8
			f := frame.NewMulti([]channel.Key{9, 1, 8, 2}, []telem.Series{
				stamps,
				timed,
				telem.NewSeriesSecondsTSV(3, 4),
				untimed,
			})
			kept := f.KeepTimed(
				set.New[channel.Key](1, 2),
				set.New[channel.Key](2),
				nil,
			)
			Expect(kept.KeysSlice()).To(Equal([]channel.Key{9, 1, 2}))
			Expect(SeriesAt(kept, 0)).To(Equal(stamps))
		})
	})

	Describe("Extend", func() {
		It("Should extend a frame with another frame", func() {
			f1 := frame.NewMulti(
				[]channel.Key{1, 2},
				[]telem.Series{
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesV[int64](3, 4),
				},
			)
			f2 := frame.NewMulti(
				[]channel.Key{3, 4},
				[]telem.Series{
					telem.NewSeriesV[int64](5, 6),
					telem.NewSeriesV[int64](7, 8),
				},
			)
			extended := f1.Extend(f2)
			Expect(extended.Count()).To(Equal(4))
			Expect(extended.KeysSlice()).To(Equal([]channel.Key{1, 2, 3, 4}))
		})
		It("Should extend an empty frame", func() {
			empty := frame.Frame{}
			f := frame.NewMulti(
				[]channel.Key{1, 2},
				[]telem.Series{
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesV[int64](3, 4),
				},
			)
			extended := empty.Extend(f)
			Expect(extended.Count()).To(Equal(2))
			Expect(extended.KeysSlice()).To(Equal([]channel.Key{1, 2}))
		})
		It("Should extend with an empty frame", func() {
			f := frame.NewMulti(
				[]channel.Key{1, 2},
				[]telem.Series{
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesV[int64](3, 4),
				},
			)
			extended := f.Extend(frame.Frame{})
			Expect(extended.Count()).To(Equal(2))
			Expect(extended.KeysSlice()).To(Equal([]channel.Key{1, 2}))
		})
		It("Should extend with a masked frame", func() {
			f1 := frame.NewMulti(
				[]channel.Key{1},
				[]telem.Series{telem.NewSeriesV[int64](1)},
			)
			f2 := frame.NewMulti(
				[]channel.Key{2, 3, 4},
				[]telem.Series{
					telem.NewSeriesV[int64](2),
					telem.NewSeriesV[int64](3),
					telem.NewSeriesV[int64](4),
				},
			).KeepKeys(set.New[channel.Key](2, 4))
			extended := f1.Extend(f2)
			Expect(extended.Count()).To(Equal(3))
			Expect(extended.KeysSlice()).To(Equal([]channel.Key{1, 2, 4}))
		})
	})
	Describe("Merge", func() {
		It("Should merge multiple frames into one", func() {
			f1 := frame.NewMulti(
				[]channel.Key{1, 2},
				[]telem.Series{
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesV[int64](3, 4),
				},
			)
			f2 := frame.NewMulti(
				[]channel.Key{3, 4},
				[]telem.Series{
					telem.NewSeriesV[int64](5, 6),
					telem.NewSeriesV[int64](7, 8),
				},
			)
			merged := frame.Merge([]frame.Frame{f1, f2})
			Expect(merged.Count()).To(Equal(4))
			Expect(merged.KeysSlice()).To(Equal([]channel.Key{1, 2, 3, 4}))
		})
		It("Should return empty frame for empty input", func() {
			merged := frame.Merge([]frame.Frame{})
			Expect(merged.Count()).To(Equal(0))
			Expect(merged.KeysSlice()).To(BeEmpty())
		})
		It("Should return same frame for single input", func() {
			f := frame.NewMulti(
				[]channel.Key{1, 2},
				[]telem.Series{
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesV[int64](3, 4),
				},
			)
			merged := frame.Merge([]frame.Frame{f})
			Expect(merged).To(Equal(f))
		})
		It("Should merge many frames", func() {
			frames := make([]frame.Frame, 5)
			for i := range frames {
				frames[i] = frame.NewUnary(
					channel.Key(i+1),
					telem.NewSeriesV[int64](int64(i+1)),
				)
			}
			merged := frame.Merge(frames)
			Expect(merged.Count()).To(Equal(5))
			Expect(merged.KeysSlice()).To(Equal([]channel.Key{1, 2, 3, 4, 5}))
		})
		It("Should not write into the spare capacity of the first frame", func() {
			first := frame.Alloc(4).Append(1, telem.NewSeriesV[int64](1))
			merged := frame.Merge([]frame.Frame{
				first,
				frame.NewUnary(2, telem.NewSeriesV[int64](2)),
			})
			_ = first.Append(3, telem.NewSeriesV[int64](3))
			Expect(merged.KeysSlice()).To(Equal([]channel.Key{1, 2}))
		})
		It("Should drop masked entries", func() {
			masked := frame.NewMulti(
				[]channel.Key{1, 2, 3},
				[]telem.Series{
					telem.NewSeriesV[int64](1),
					telem.NewSeriesV[int64](2),
					telem.NewSeriesV[int64](3),
				},
			).KeepKeys(set.New[channel.Key](1, 3))
			merged := frame.Merge([]frame.Frame{
				masked,
				frame.NewUnary(4, telem.NewSeriesV[int64](4)),
			})
			Expect(merged.KeysSlice()).To(Equal([]channel.Key{1, 3, 4}))
			Expect(merged.SeriesSlice()).To(Equal([]telem.Series{
				telem.NewSeriesV[int64](1),
				telem.NewSeriesV[int64](3),
				telem.NewSeriesV[int64](4),
			}))
		})
	})

	Describe("ShallowCopy", func() {
		It("Should create a shallow copy of the frame", func() {
			original := frame.NewMulti(
				[]channel.Key{1, 2, 3},
				[]telem.Series{
					telem.NewSeriesV[int32](1, 2, 3),
					telem.NewSeriesV[int32](4, 5, 6),
					telem.NewSeriesV[int32](7, 8, 9),
				},
			)

			copied := original.ShallowCopy()

			Expect(copied.KeysSlice()).To(Equal(original.KeysSlice()))
			Expect(copied.SeriesSlice()).To(Equal(original.SeriesSlice()))

			copied = copied.Append(4, telem.NewSeriesV[int32](10, 11, 12))
			Expect(copied.KeysSlice()).To(HaveLen(4))
			Expect(original.KeysSlice()).To(HaveLen(3))

			newSeries := telem.NewSeriesV[int32](13, 14, 15)
			copied.SetRawSeriesAt(0, newSeries)
			Expect(SeriesAt(copied, 0)).To(Equal(newSeries))

			Expect(SeriesAt(original, 0)).NotTo(Equal(newSeries))
		})
	})

	Describe("NewFromStorage", func() {
		It("Should create a new frame from its storage later representation", func() {
			storageFrame := telem.UnaryFrame[cesium.ChannelKey](
				1,
				telem.NewSeriesV[float32](1, 2, 3, 4),
			)
			distFrame := frame.NewFromStorage(storageFrame)
			Expect(distFrame.SeriesSlice()).To(HaveLen(1))
			Expect(distFrame.KeysSlice()).To(HaveLen(1))
			Expect(distFrame.KeysSlice()[0]).To(Equal(channel.Key(1)))
			Expect(
				SeriesAt(distFrame, 0),
			).To(MatchSeries(telem.NewSeriesV[float32](1, 2, 3, 4)))
		})
	})

	Describe("Alloc", func() {
		It("Should allocate a frame with the specified capacity", func() {
			fr := frame.Alloc(12)
			Expect(fr.RawKeys()).To(HaveCap(12))
			Expect(fr.RawSeries()).To(HaveCap(12))
		})
	})
})
