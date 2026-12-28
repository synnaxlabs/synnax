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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the data types of segments that parts hold", func() {
	const s = telem.SecondTS
	var (
		r     *partLoadRun
		mu    sync.Mutex
		fails []error
	)
	failures := func() []error {
		mu.Lock()
		defer mu.Unlock()
		return fails
	}
	// reopen opens the DB of r again, with a part cache that holds nothing, and an
	// error handler that adds to fails.
	reopen := func(ctx context.Context) {
		GinkgoHelper()
		r.close(ctx)
		mu.Lock()
		fails = nil
		mu.Unlock()
		r.db = MustSucceed(partDelOpen(
			ctx,
			partLoadFS{FS: r.disk, hook: r.hook},
			r.clock,
			r.sizeCap,
			r.watch,
			cesium.WithErrorHandler(func(err error) {
				mu.Lock()
				defer mu.Unlock()
				fails = append(fails, err)
			}),
		))
		r.stop = StartRun(r.db.Run)
		r.barrier(ctx)
	}
	BeforeEach(func(ctx SpecContext) {
		r = newPartLoadRun(ctx, telem.Megabyte)
		for _, seg := range []struct {
			stamps, values telem.Series
		}{
			{telem.NewSeriesSecondsTSV(10, 11, 12), telem.NewSeriesV[float32](1, 2, 3)},
			{telem.NewSeriesSecondsTSV(20, 21), telem.NewSeriesV(4.0, 5)},
			{telem.NewSeriesSecondsTSV(30, 31), telem.NewSeriesV("a", "bb")},
			{telem.NewSeriesSecondsTSV(40), telem.NewSeriesV[float32](6)},
		} {
			keys := []cesium.ChannelKey{partDelIndex, partDelData}
			w := MustSucceed(r.db.OpenWriter(ctx, cesium.WriterConfig{
				Types: testutil.Types(
					withIndex(partDelIndex, partDelData, seg.values.DataType)...,
				),
				Clock:    partDelIndex,
				Channels: keys,
				Start:    seg.stamps.Unmarshal[telem.TimeStamp]()[0],
			}))
			mustWrite(
				ctx,
				w,
				telem.MultiFrame(keys, []telem.Series{seg.stamps, seg.values}),
			)
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		r.switchHead(ctx)
		r.switchHead(ctx)
		_, parts := partedNewest(r.disk)
		Expect(parts).To(BeNumerically(">", 0))
		reopen(ctx)
		DeferCleanup(func(ctx SpecContext) { r.close(ctx) })
	})

	DescribeTable("Should give the types of the segments with a stamp in the range",
		func(ctx SpecContext, tr telem.TimeRange, want ...telem.DataType) {
			Expect(r.db.Types(ctx, partDelData, tr)).To(Equal(want))
			Expect(failures()).To(BeEmpty())
		},
		Entry("over every segment", telem.TimeRangeMax,
			telem.Float32T, telem.Float64T, telem.StringT),
		Entry("up to the first stamp of a segment", (10*s).Range(20*s),
			telem.Float32T),
		Entry("one past the first stamp of a segment", (10*s).Range(20*s+1),
			telem.Float32T, telem.Float64T),
		Entry("from the last stamp of a segment", (21*s).Range(30*s),
			telem.Float64T),
	)

	It("Should report a part that it cannot read, and give every type once the part "+
		"reads again", func(ctx SpecContext) {
		r.hook.set(0, nil, errPartLoad)
		types := MustSucceed(r.db.Types(ctx, partDelData, telem.TimeRangeMax))
		r.hook.set(0, nil, nil)
		Expect(types).ToNot(ContainElement(telem.Float64T))
		Expect(failures()).To(ContainElement(SatisfyAll(
			MatchError(errPartLoad),
			MatchError(ContainSubstring("failed to read the data types of channel 2")),
		)))
		Expect(r.db.Types(ctx, partDelData, telem.TimeRangeMax)).To(
			Equal([]telem.DataType{telem.Float32T, telem.Float64T, telem.StringT}),
		)
	})
})
