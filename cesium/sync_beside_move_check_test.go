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
	"slices"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a Sync beside a move to another clock", func() {
	DescribeTable("Should keep the samples of a frame that moves", func(
		ctx SpecContext,
		held bool,
	) {
		idx, src, a := GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: src, Index: idx, DataType: telem.Int64T},
			testutil.Channel{Key: a, Index: idx, DataType: telem.Int64T},
		)
		lease := &clockLease{}
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithClockKeys(lease.take))
		db.SetRecordedClocks([]cesium.ChannelKey{idx})
		// frame holds values of key at the seconds at, under clock.
		frame := func(
			clock, key cesium.ChannelKey,
			at []telem.TimeStamp,
			values ...int64,
		) cesium.Frame {
			return telem.MultiFrame(
				[]cesium.ChannelKey{clock, key},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(slices.Clone(at)...),
					telem.NewSeriesV(values...),
				},
			)
		}
		first, second := []telem.TimeStamp{10, 11}, []telem.TimeStamp{12, 13}
		later := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  types,
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{src}}},
			Start:  12 * telem.SecondTS,
		}))
		Expect(later.Clocks()[0]).ToNot(Equal(idx))
		MustSucceed2(
			later.Write(ctx, frame(later.Clocks()[0], src, second, 12, 13), nil),
		)
		MustSucceed2(later.Commit(ctx, nil))
		Expect(later.Close(ctx)).To(Succeed())
		// The stamps of the first frame stay not durable until source syncs.
		source := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, src},
			Start:    10 * telem.SecondTS,
			Bounded:  true,
		}))
		MustSucceed2(source.Write(ctx, frame(idx, src, first, 10, 11), nil))
		MustSucceed2(source.Commit(ctx, nil))

		entered, resume := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types: types,
			Groups: []cesium.Group{{
				TimeOf: src,
				Keys:   []cesium.ChannelKey{a},
				// The Sync makes the first call. When held is true, that call returns
				// after the frame that moves is stored, and else at once. The Sync then
				// waits for stamps that only the call of the frame makes durable.
				SyncClock: func(ctx context.Context) error {
					if calls.Add(1) > 1 {
						return source.SyncClock(ctx, idx)
					}
					close(entered)
					if !held {
						return nil
					}
					select {
					case <-resume:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				},
			}},
			Start: 10 * telem.SecondTS,
		}))
		// Clocks names the clock of the source at the start, also after the move.
		clock := w.Clocks()[0]
		MustSucceed2(w.Write(ctx, frame(clock, a, first, 1, 2), nil))
		MustSucceed2(w.Commit(ctx, nil))
		synced := make(chan error, 1)
		go func() { synced <- w.Sync(ctx) }()
		Eventually(entered).Should(BeClosed())
		MustSucceed2(w.Write(ctx, frame(clock, a, second, 3, 4), nil))
		MustSucceed2(w.Commit(ctx, nil))
		close(resume)
		var syncErr error
		Eventually(synced).Should(Receive(&syncErr))
		closeErr := w.Close(ctx)
		Expect(source.Close(ctx)).To(Succeed())
		Expect(DataOf(MustSucceed(db.Read(ctx, telem.TimeRangeMax, a)).Get(a))).To(
			Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data),
			"moved from clock %d to clock %d, the Sync returned: %v",
			idx,
			later.Clocks()[0],
			syncErr,
		)
		Expect(syncErr).ToNot(HaveOccurred())
		Expect(closeErr).ToNot(HaveOccurred())
	},
		Entry("before a Sync starts to wait for the stamps", true),
		Entry("while a Sync waits for the stamps", false),
	)
})
