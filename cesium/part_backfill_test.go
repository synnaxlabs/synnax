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
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Commits before the last stamp in parts", func() {
	It("Should report a history change only when a live part record comes after it",
		func(ctx SpecContext) {
			// One sample fills a file, so each commit of one sample seals a segment.
			db := openSizedPartedDB(ctx, true, 8*telem.Byte)
			keys := []cesium.ChannelKey{clock1, data1}
			chs := []testutil.Channel{
				{Key: clock1, IsIndex: true, DataType: telem.TimestampT},
				{Key: data1, Index: clock1, DataType: telem.Int64T},
				{Key: clock2, IsIndex: true, DataType: telem.TimestampT},
			}
			// commit commits one sample of keys at each of stamps, in seconds.
			commit := func(stamps ...telem.TimeStamp) {
				GinkgoHelper()
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Start:    stamps[0] * telem.SecondTS,
					Channels: keys,
					Types:    testutil.Types(chs...),
					Clock:    clock1,
				}))
				for _, stamp := range stamps {
					MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(stamp),
						telem.NewSeriesV[int64](int64(stamp)),
					}), nil))
					MustSucceed2(w.Commit(ctx, nil))
				}
				Expect(w.Close(ctx)).To(Succeed())
			}
			commit(10, 11)
			commit(50, 51)
			db.catchUp()
			db.switchHead()
			// Writes of another channel give the later switches their log entries.
			for i := range 2 {
				Expect(write(ctx, db.DB, slot(i+1), telem.UnaryFrame(
					clock2,
					telem.NewSeriesV(slot(i+1)),
				), chs...)).To(Succeed())
				db.switchHead()
			}
			// After the reopen the state holds no segment of keys, so only the last
			// stamp in parts is later than a commit before it.
			db.reopen(ctx)
			var (
				mu      sync.Mutex
				changes []cesium.HistoryChange
			)
			DeferCleanup(db.OnHistoryChange(
				func(_ context.Context, c cesium.HistoryChange) {
					mu.Lock()
					defer mu.Unlock()
					changes = append(changes, c)
				},
			))
			// take returns the changes so far, and forgets them.
			take := func() []cesium.HistoryChange {
				mu.Lock()
				defer mu.Unlock()
				out := slices.Clone(changes)
				changes = nil
				return out
			}
			// of returns the change of each key at stamp, in seconds.
			of := func(stamp telem.TimeStamp) []cesium.HistoryChange {
				tr := (stamp * telem.SecondTS).Range(stamp*telem.SecondTS + 1)
				return []cesium.HistoryChange{
					{Key: clock1, TimeRange: tr, Kind: cesium.HistoryAdded},
					{Key: data1, TimeRange: tr, Kind: cesium.HistoryAdded},
				}
			}
			commit(30)
			Expect(take()).To(ConsistOf(of(30)))
			Expect(db.DeleteTimeRange(
				ctx,
				keys,
				nil,
				(40 * telem.SecondTS).Range(60*telem.SecondTS),
			)).To(Succeed())
			take()
			// The delete takes the part records after the commit, and moves the last
			// stamp in parts back only to its start, which is still later.
			commit(33)
			// The segment at 30 s makes this commit a history change without parts.
			commit(20)
			Expect(take()).To(ConsistOf(of(20)))
		})
})
