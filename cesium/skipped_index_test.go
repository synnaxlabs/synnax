// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Data channel whose index Open skipped on the pointer log", func() {
	const (
		idx      cesium.ChannelKey = 1
		data     cesium.ChannelKey = 2
		otherIdx cesium.ChannelKey = 3
		other    cesium.ChannelKey = 4
	)
	var (
		s    fs.FS
		db   *cesium.DB
		stop func() error
	)
	shut := func() {
		GinkgoHelper()
		Expect(stop()).To(Succeed())
		Expect(db.Close()).To(Succeed())
	}
	// reopen opens the DB on s and expects it to skip and report idx only.
	reopen := func(ctx SpecContext) {
		GinkgoHelper()
		var errs <-chan error
		db, errs = openReporting(ctx, s, cesium.WithPointerLog())
		stop = GoRun(GinkgoT().Context(), db.Run)
		Expect(errs).To(Receive(SatisfyAll(
			beMarked(cesium.ErrMetaInvalid),
			MatchError(ContainSubstring("<1>")),
		)))
		Expect(errs).ToNot(Receive())
	}
	BeforeEach(func(ctx SpecContext) {
		s = fs.NewMem()
		db = openDBOnFS(ctx, s, cesium.WithPointerLog())
		// The context of a setup node ends with the node, so Run takes the spec's.
		stop = GoRun(GinkgoT().Context(), db.Run)
		for index, key := range map[cesium.ChannelKey]cesium.ChannelKey{
			idx:      data,
			otherIdx: other,
		} {
			createWithIndex(ctx, db, index, key, telem.Int64T)
			first := int64(key) * 10
			Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{index, key},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV(first, first+1, first+2),
				},
			))).To(Succeed())
		}
		shut()
		failCheck(s, idx)
		reopen(ctx)
		DeferCleanup(shut)
	})
	// values reads keys in tr and returns the samples of key.
	values := func(
		ctx SpecContext,
		tr telem.TimeRange,
		key cesium.ChannelKey,
		keys ...cesium.ChannelKey,
	) []int64 {
		GinkgoHelper()
		var v []int64
		read := MustSucceed(db.Read(ctx, tr, append(keys, key)...))
		for _, series := range read.Get(key).Series {
			v = append(v, series.Unmarshal[int64]()...)
		}
		return v
	}

	It("Should read the samples of the channel", func(ctx SpecContext) {
		Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{20, 21, 22}))
		Expect(values(ctx, telem.NewRangeSeconds(11, 12), data)).To(Equal([]int64{21}))
	})

	It("Should read the channel beside a channel on another index",
		func(ctx SpecContext) {
			Expect(values(ctx, telem.TimeRangeMax, data, other)).
				To(Equal([]int64{20, 21, 22}))
			Expect(values(ctx, telem.TimeRangeMax, other, data)).
				To(Equal([]int64{40, 41, 42}))
		})

	DescribeTable("Should give the stamps of a timed read under the key of the index",
		func(backward bool, keys ...cesium.ChannelKey) {
			fr := readSpan(
				db,
				cesium.IteratorConfig{Channels: keys, Timed: keys},
				backward,
			)
			for i := range keys {
				index := []cesium.ChannelKey{idx, otherIdx}[i]
				Expect(fr.Get(index).Series).To(HaveLen(1))
				stamps := fr.Get(index).Series[0]
				Expect(stamps.Unmarshal[telem.TimeStamp]()).To(Equal([]telem.TimeStamp{
					10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
				}))
				Expect(fr.Get(keys[i]).Series).To(HaveLen(1))
				Expect(fr.Get(keys[i]).Series[0].AlignmentBounds()).
					To(Equal(stamps.AlignmentBounds()))
			}
			Expect(fr.KeysSlice()).To(HaveLen(2 * len(keys)))
		},
		Entry("of the channel, forward", false, data),
		Entry("of the channel, backward", true, data),
		Entry("of the channel and one on another index, forward", false, data, other),
		Entry("of the channel and one on another index, backward", true, data, other),
	)

	It("Should refuse a call that names the index", func(ctx SpecContext) {
		expectSkipped(ctx, db, idx, otherIdx)
		keys := []cesium.ChannelKey{idx, data, other}
		Expect(db.Read(ctx, telem.TimeRangeMax, keys...)).Error().To(beSkipped())
		Expect(db.OpenIterator(cesium.IteratorConfig{
			Channels: keys,
			Bounds:   telem.TimeRangeMax,
		})).Error().To(beSkipped())
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Start:    20 * telem.SecondTS,
			Clock:    idx,
			Channels: []cesium.ChannelKey{data},
		})).Error().To(beSkipped())
		Expect(db.DeleteTimeRange(ctx, keys, telem.TimeRangeMax)).To(beSkipped())
		Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{20, 21, 22}))
		Expect(values(ctx, telem.TimeRangeMax, other)).To(Equal([]int64{40, 41, 42}))
	})

	It("Should delete a time range of the channel", func(ctx SpecContext) {
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{data},
			telem.NewRangeSeconds(11, 12),
		)).To(Succeed())
		Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{20, 22}))
		shut()
		reopen(ctx)
		Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{20, 22}))
	})

	It("Should keep the files of the deleted index until the channel is deleted",
		func(ctx SpecContext) {
			Expect(db.Delete([]cesium.ChannelKey{idx})).To(Succeed())
			Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{20, 21, 22}))
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			for _, key := range []cesium.ChannelKey{idx, data} {
				Eventually(s.Exists).WithArguments(channelKeyToPath(key)).
					Should(BeFalse())
			}
			Expect(
				values(ctx, telem.TimeRangeMax, other),
			).To(Equal([]int64{40, 41, 42}))
		})
})
