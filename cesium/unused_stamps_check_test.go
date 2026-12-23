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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Check: unused stamps", func() {
	It("Should copy none while the part of a user cannot be read", func(
		ctx SpecContext,
	) {
		disk := WrapFaultyFS(xfs.NewMem())
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		var taken *heads
		start := func() (*cesium.DB, func()) {
			GinkgoHelper()
			var watch cesium.Option
			watch, taken = watchHeads()
			db := DeferCloseContext(openDBOnFS(
				ctx,
				disk,
				cesium.WithClockKeys((&clockLease{}).take),
				cesium.WithClock(clock),
				cesium.WithPartSize(telem.Byte),
				cesium.WithErrorHandler(func(error) {}),
				watch,
			))
			return db, StartRun(db.Run)
		}
		db, stop := start()
		idx, data, to := GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		chs := withIndex(idx, data, telem.Int64T)
		db.SetRecordedClocks([]cesium.ChannelKey{idx})
		Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
			idx, telem.NewSeriesSecondsTSV(10, 11, 12),
		), chs...)).To(Succeed())
		switchTwice(clock, taken)
		stamps := partNames(disk)
		// The records of the user go to a part that holds none of the clock.
		Expect(write(ctx, db, 11*telem.SecondTS, telem.UnaryFrame(
			data, telem.NewSeriesV[int64](1),
		), chs...)).To(Succeed())
		switchTwice(clock, taken)
		users := lo.Without(partNames(disk), stamps...)
		Expect(users).ToNot(BeEmpty())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		db, _ = start()
		db.SetRecordedClocks([]cesium.ChannelKey{idx})

		disk.SetOptions(WithFailReadAt(users...))
		clocks := []cesium.ChannelKey{idx}
		Expect(db.UnusedStamps(ctx, clocks)).To(BeEmpty())
		Expect(db.CopyUnusedStamps(ctx, idx, to)).Error().
			To(MatchError(cesium.ErrPartReadFailed))
		disk.SetOptions()
		Expect(db.UnusedStamps(ctx, clocks)).
			To(Equal(map[cesium.ChannelKey]int64{idx: 2}))
		Expect(db.CopyUnusedStamps(ctx, idx, to)).To(Equal(int64(2)))
	})

	It("Should copy no stamp of a block that a crash left unwritten", func(
		ctx SpecContext,
	) {
		const block = 4096 / 8
		// The second block of the index file reads as zeros.
		root := fallenRoot{
			index:  1,
			data:   2,
			first:  100,
			stamps: make([]int64, 4*block),
		}
		root.from = len(root.stamps)
		var want []telem.TimeStamp
		for i := range root.stamps {
			if i >= block && i < 2*block {
				continue
			}
			root.stamps[i] = int64(1000 + i)
			if i >= root.first {
				want = append(want, telem.TimeStamp(root.stamps[i])*telem.SecondTS)
			}
		}
		disk := xfs.NewMem()
		root.write(disk)
		db := DeferCloseContext(openDBOnFS(
			ctx,
			disk,
			cesium.WithInstrumentation(alamos.Instrumentation{}),
			cesium.WithClockKeys((&clockLease{}).take),
			cesium.WithErrorHandler(func(error) {}),
		))
		db.SetRecordedClocks([]cesium.ChannelKey{root.index})
		StartRun(db.Run)
		to := GenerateChannelKey()
		Expect(db.CopyUnusedStamps(ctx, root.index, to)).To(Equal(int64(len(want))))
		got := make([]telem.TimeStamp, 0, len(want))
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, to)).
			Get(to).Series {
			got = append(got, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(got).To(Equal(want))
	})
})
