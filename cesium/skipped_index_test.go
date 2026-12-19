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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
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
		// indexOf holds the index of each data channel, and stampsOf the stamps of each
		// index.
		indexOf  = map[cesium.ChannelKey]cesium.ChannelKey{data: idx, other: otherIdx}
		stampsOf = map[cesium.ChannelKey][]telem.TimeStamp{
			idx:      {10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS},
			otherIdx: {10 * telem.SecondTS, 12 * telem.SecondTS, 14 * telem.SecondTS},
		}
		s    fs.FS
		db   *cesium.DB
		stop func()
	)
	BeforeEach(func() {
		DeferCleanup(func() { s, db, stop = nil, nil, nil })
	})
	BeforeEach(func() { DeferCleanup(func() { s, db, stop = nil, nil, nil }) })
	shut := func(ctx context.Context) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	// reopen opens the DB on s and expects it to skip and report idx only.
	reopen := func(ctx SpecContext) {
		GinkgoHelper()
		var errs <-chan error
		db, errs = openReporting(ctx, s, cesium.WithPointerLog())
		DeferCloseContext(db)
		stop = StartRun(db.Run)
		Expect(errs).To(Receive(SatisfyAll(
			HaveField("Key", idx),
			beMarked(cesium.ErrMetaInvalid),
		)))
		Expect(errs).ToNot(Receive())
	}
	BeforeEach(func(ctx SpecContext) {
		s = fs.NewMem()
		db = DeferCloseContext(openDBOnFS(ctx, s, cesium.WithPointerLog()))
		stop = StartRun(db.Run)
		for key, index := range indexOf {
			createWithIndex(ctx, db, index, key, telem.Int64T)
			first := int64(key) * 10
			Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{index, key},
				[]telem.Series{
					telem.NewSeries(stampsOf[index]),
					telem.NewSeriesV(first, first+1, first+2),
				},
			))).To(Succeed())
		}
		shut(ctx)
		damageChannelFile(s, idx)
		reopen(ctx)
	})
	// values reads key with the channels of beside in tr, and returns the samples of
	// key.
	values := func(
		ctx SpecContext,
		tr telem.TimeRange,
		key cesium.ChannelKey,
		beside ...cesium.ChannelKey,
	) []int64 {
		GinkgoHelper()
		return lo.FlatMap(
			MustSucceed(db.Read(ctx, tr, append(beside, key)...)).Get(key).Series,
			func(series telem.Series, _ int) []int64 { return series.Unmarshal[int64]() },
		)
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
		func(ctx SpecContext, backward bool, keys ...cesium.ChannelKey) {
			fr := readSpan(ctx,
				db,
				cesium.IteratorConfig{Channels: keys, Timed: keys},
				backward,
			)
			for _, key := range keys {
				index := indexOf[key]
				Expect(fr.Get(index).Series).To(HaveLen(1))
				stamps := fr.Get(index).Series[0]
				Expect(stamps.Unmarshal[telem.TimeStamp]()).To(Equal(stampsOf[index]))
				Expect(fr.Get(key).Series).To(HaveLen(1))
				samples := fr.Get(key).Series[0]
				Expect(samples.Clock).To(Equal(index))
				Expect(samples.AlignmentBounds()).To(Equal(stamps.AlignmentBounds()))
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
		shut(ctx)
		reopen(ctx)
		Expect(values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{20, 22}))
	})

	It("Should keep the files of the deleted index until the channel is deleted",
		func(ctx SpecContext) {
			Expect(db.Delete([]cesium.ChannelKey{idx})).To(Succeed())
			Consistently(s.Exists).WithArguments(channelKeyToPath(idx)).
				Should(BeTrue())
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
