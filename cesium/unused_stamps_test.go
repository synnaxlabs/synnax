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
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Unused stamps", func() {
	var (
		db               *cesium.DB
		disk             *FaultyFS
		clock            *timetestutil.Clock
		taken            *heads
		faults           chan error
		stop             func()
		idx, d1, d2, dst cesium.ChannelKey
		chs              []testutil.Channel
	)
	start := func(ctx SpecContext) {
		GinkgoHelper()
		var watch cesium.Option
		watch, taken = watchHeads()
		db = DeferCloseContext(openDBOnFS(
			ctx,
			disk,
			cesium.WithClockKeys((&clockLease{}).take),
			cesium.WithClock(clock),
			cesium.WithPartSize(telem.Byte),
			cesium.WithErrorHandler(func(err error) {
				select {
				case faults <- err:
				default:
				}
			}),
			watch,
		))
		db.SetRecordedClocks([]cesium.ChannelKey{idx})
		stop = StartRun(db.Run)
	}
	reopen := func(ctx SpecContext) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		start(ctx)
	}
	BeforeEach(func(ctx SpecContext) {
		disk, faults = WrapFaultyFS(xfs.NewMem()), make(chan error, 64)
		clock = timetestutil.NewClock(
			time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
		)
		idx, d1 = GenerateChannelKey(), GenerateChannelKey()
		d2, dst = GenerateChannelKey(), GenerateChannelKey()
		chs = append(
			withIndex(idx, d1, telem.Int64T),
			testutil.Channel{Key: d2, Index: idx, DataType: telem.Int64T},
		)
		start(ctx)
	})
	seconds := func(at ...telem.TimeStamp) []telem.TimeStamp {
		if len(at) == 0 {
			return nil
		}
		out := make([]telem.TimeStamp, len(at))
		for i, t := range at {
			out[i] = t * telem.SecondTS
		}
		return out
	}
	// stamp writes a sample at each of the seconds at to idx, and to each of data.
	stamp := func(ctx SpecContext, at []telem.TimeStamp, data ...cesium.ChannelKey) {
		GinkgoHelper()
		series := make([]telem.Series, 0, 1+len(data))
		series = append(series, telem.NewSeries(seconds(at...)))
		for range data {
			series = append(series, telem.NewSeries(make([]int64, len(at))))
		}
		Expect(write(ctx, db, at[0]*telem.SecondTS, telem.MultiFrame(
			append([]cesium.ChannelKey{idx}, data...), series,
		), chs...)).To(Succeed())
	}
	unused := func(ctx SpecContext) map[cesium.ChannelKey]int64 {
		GinkgoHelper()
		return MustSucceed(db.UnusedStamps(ctx, []cesium.ChannelKey{idx}))
	}
	read := func(ctx context.Context, tr telem.TimeRange) []telem.TimeStamp {
		GinkgoHelper()
		var out []telem.TimeStamp
		for _, s := range MustSucceed(db.Read(ctx, tr, dst)).Get(dst).Series {
			for i := range int(s.Len()) {
				out = append(out, s.ValueAt[telem.TimeStamp](i))
			}
		}
		return out
	}
	// copied checks that idx holds the seconds at with no data, copies them, and reads
	// them back before and after a reopen.
	copied := func(ctx SpecContext, at ...telem.TimeStamp) {
		GinkgoHelper()
		n := int64(len(at))
		Expect(unused(ctx)).To(Equal(map[cesium.ChannelKey]int64{idx: n}))
		Expect(db.CopyUnusedStamps(ctx, idx, dst)).To(Equal(n))
		Expect(read(ctx, telem.TimeRangeMax)).To(Equal(seconds(at...)))
		reopen(ctx)
		Expect(read(ctx, telem.TimeRangeMax)).To(Equal(seconds(at...)))
		Expect(unused(ctx)).To(Equal(map[cesium.ChannelKey]int64{idx: n}))
	}

	It("Should copy marks between data and after it", func(ctx SpecContext) {
		stamp(ctx, []telem.TimeStamp{10, 11}, d1)
		stamp(ctx, []telem.TimeStamp{20, 21})
		stamp(ctx, []telem.TimeStamp{30, 31}, d1)
		stamp(ctx, []telem.TimeStamp{40})
		copied(ctx, 20, 21, 40)
	})

	It("Should copy the stamps that a deleted channel alone used", func(
		ctx SpecContext,
	) {
		stamp(ctx, []telem.TimeStamp{10, 11}, d1, d2)
		stamp(ctx, []telem.TimeStamp{20, 21}, d2)
		Expect(unused(ctx)).To(Equal(map[cesium.ChannelKey]int64{idx: 0}))
		Expect(db.Delete([]cesium.ChannelKey{d2})).To(Succeed())
		copied(ctx, 20, 21)
	})

	It("Should copy the stamps that neither of two channels uses", func(
		ctx SpecContext,
	) {
		stamp(ctx, []telem.TimeStamp{10, 11, 12, 13, 14})
		for key, at := range map[cesium.ChannelKey]telem.TimeStamp{d1: 11, d2: 13} {
			Expect(write(ctx, db, at*telem.SecondTS,
				telem.UnaryFrame(key, telem.NewSeriesV[int64](1)), chs...,
			)).To(Succeed())
		}
		copied(ctx, 10, 12, 14)
	})

	It("Should copy the stamps whose data a time range delete removed", func(
		ctx SpecContext,
	) {
		stamp(ctx, []telem.TimeStamp{10, 11, 12, 13}, d1)
		Expect(db.DeleteTimeRange(
			ctx, []cesium.ChannelKey{d1}, nil, telem.NewRangeSeconds(11, 13),
		)).To(Succeed())
		copied(ctx, 11, 12)
	})

	It("Should write nothing when a channel uses each stamp", func(ctx SpecContext) {
		stamp(ctx, []telem.TimeStamp{10, 11}, d1)
		copied(ctx)
		Expect(db.Keys()).ToNot(ContainElement(HaveField("Key", dst)))
	})

	It("Should copy stamps of several segments and parts", func(ctx SpecContext) {
		stamp(ctx, []telem.TimeStamp{10, 11})
		switchTwice(clock, taken)
		stamp(ctx, []telem.TimeStamp{20, 21}, d1)
		stamp(ctx, []telem.TimeStamp{30, 31})
		switchTwice(clock, taken)
		stamp(ctx, []telem.TimeStamp{40}, d1)
		stamp(ctx, []telem.TimeStamp{50})
		copied(ctx, 10, 11, 30, 31, 50)
	})

	It("Should copy more stamps than one write holds", func(ctx SpecContext) {
		at := make([]telem.TimeStamp, 200_000)
		for i := range at {
			at[i] = telem.TimeStamp(10 + i)
		}
		stamp(ctx, at)
		copied(ctx, at...)
	})

	It("Should make a channel that reads by time and takes later samples", func(
		ctx SpecContext,
	) {
		stamp(ctx, []telem.TimeStamp{10, 11, 12})
		Expect(db.CopyUnusedStamps(ctx, idx, dst)).To(Equal(int64(3)))
		Expect(read(ctx, telem.NewRangeSeconds(11, 12))).To(Equal(seconds(11)))
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{dst}}},
			Types:  map[cesium.ChannelKey]telem.DataType{dst: telem.TimestampT},
			Start:  20 * telem.SecondTS,
		}))
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{w.Clocks()[0], dst},
			[]telem.Series{telem.NewSeriesSecondsTSV(20), telem.NewSeriesSecondsTSV(5)},
		))
		mustCommit(ctx, w)
		Expect(w.Close(ctx)).To(Succeed())
		Expect(read(ctx, telem.TimeRangeMax)).To(Equal(seconds(10, 11, 12, 5)))
		Expect(unused(ctx)).To(Equal(map[cesium.ChannelKey]int64{idx: 3}))
	})

	It("Should leave out the clocks that a part it cannot read can name", func(
		ctx SpecContext,
	) {
		stamp(ctx, []telem.TimeStamp{10, 11}, d1)
		switchTwice(clock, taken)
		first := partNames(disk)
		later, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(write(ctx, db, 20*telem.SecondTS, telem.UnaryFrame(
			later, telem.NewSeriesSecondsTSV(20, 21),
		), withIndex(later, data, telem.Int64T)...)).To(Succeed())
		// The DB keeps the parts that it wrote in memory, and a new one reads them.
		reopen(ctx)
		disk.SetOptions(WithFailReadAt(first...))
		clocks := []cesium.ChannelKey{idx, later}
		Expect(db.UnusedStamps(ctx, clocks)).
			To(Equal(map[cesium.ChannelKey]int64{later: 2}))
		Eventually(faults).Should(Receive(MatchError(cesium.ErrPartReadFailed)))
		Expect(db.CopyUnusedStamps(ctx, idx, dst)).Error().
			To(MatchError(cesium.ErrPartReadFailed))
		Expect(db.CopyUnusedStamps(ctx, later, dst)).To(Equal(int64(2)))
		disk.SetOptions()
		Expect(db.UnusedStamps(ctx, clocks)).
			To(Equal(map[cesium.ChannelKey]int64{idx: 0, later: 2}))
	})

	It("Should copy none while the part of a user cannot be read", func(
		ctx SpecContext,
	) {
		stamp(ctx, []telem.TimeStamp{10, 11, 12})
		switchTwice(clock, taken)
		stamps := partNames(disk)
		// The records of the user go to a part that holds none of the clock.
		Expect(write(ctx, db, 11*telem.SecondTS, telem.UnaryFrame(
			d1, telem.NewSeriesV[int64](1),
		), chs...)).To(Succeed())
		switchTwice(clock, taken)
		users := lo.Without(partNames(disk), stamps...)
		Expect(users).ToNot(BeEmpty())
		reopen(ctx)
		disk.SetOptions(WithFailReadAt(users...))
		Expect(unused(ctx)).To(BeEmpty())
		Expect(db.CopyUnusedStamps(ctx, idx, dst)).Error().
			To(MatchError(cesium.ErrPartReadFailed))
		disk.SetOptions()
		Expect(unused(ctx)).To(Equal(map[cesium.ChannelKey]int64{idx: 2}))
		Expect(db.CopyUnusedStamps(ctx, idx, dst)).To(Equal(int64(2)))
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
				want = append(want, telem.TimeStamp(root.stamps[i]))
			}
		}
		disk = WrapFaultyFS(xfs.NewMem())
		root.write(disk)
		idx = root.index
		start(ctx)
		// The check pass cuts the block. It waits on the clock, so the first copy reads
		// the zeros, and the second one reads series that end before them.
		expectCopy := func() {
			GinkgoHelper()
			Expect(db.CopyUnusedStamps(ctx, idx, dst)).To(Equal(int64(len(want))))
			Expect(read(ctx, telem.TimeRangeMax)).To(Equal(seconds(want...)))
		}
		expectCopy()
		Expect(counted(taken.logs, riseCut)()).To(BeZero())
		Eventually(func() int {
			clock.Advance(time.Second)
			return counted(taken.logs, roundDone)()
		}).Should(BeNumerically(">", 0))
		Expect(counted(taken.logs, riseCut)()).To(Equal(1))
		dst = GenerateChannelKey()
		expectCopy()
	})

	It("Should copy stamps of an old store that fall back in rising order", func(
		ctx SpecContext,
	) {
		root := fallenRoot{
			index: 1, data: 2, first: 3, from: 6,
			stamps: []int64{1, 2, 3, 5, 4, 6, 7, 8},
		}
		disk = WrapFaultyFS(xfs.NewMem())
		root.write(disk)
		idx = root.index
		start(ctx)
		written := MustSucceed(db.CopyUnusedStamps(ctx, idx, dst))
		// The check pass cuts the stamp that falls back, before or after the copy.
		Expect(read(ctx, telem.TimeRangeMax)).
			To(And(HaveLen(int(written)), Or(
				Equal(seconds(4, 5, 6)), Equal(seconds(5, 6)),
			)))
	})

	It("Should go on after the last stamp of an earlier copy", func(ctx SpecContext) {
		stamp(ctx, []telem.TimeStamp{10, 11}, d1)
		stamp(ctx, []telem.TimeStamp{20, 21, 22})
		Expect(write(ctx, db, 20*telem.SecondTS, telem.UnaryFrame(
			dst, telem.NewSeriesSecondsTSV(20, 21),
		), testutil.Channel{
			Key: dst, Index: dst, IsIndex: true, DataType: telem.TimestampT,
		})).To(Succeed())
		reopen(ctx)
		Expect(db.CopyUnusedStamps(ctx, idx, dst)).To(Equal(int64(1)))
		Expect(db.CopyUnusedStamps(ctx, idx, dst)).To(BeZero())
		Expect(read(ctx, telem.TimeRangeMax)).To(Equal(seconds(20, 21, 22)))
	})

	It("Should make the whole copy after one whose sync failed", func(ctx SpecContext) {
		stamp(ctx, []telem.TimeStamp{10, 11, 12})
		dir := strconv.Itoa(int(dst)) + "/"
		disk.SetOptions(WithFailWhere(FaultOpSync, func(name string) bool {
			return strings.HasPrefix(name, dir) && strings.HasSuffix(name, ".seg")
		}))
		Expect(db.CopyUnusedStamps(ctx, idx, dst)).Error().To(MatchError(ErrFault))
		disk.SetOptions()
		reopen(ctx)
		Expect(db.CopyUnusedStamps(ctx, idx, dst)).To(Equal(int64(3)))
		Expect(read(ctx, telem.TimeRangeMax)).To(Equal(seconds(10, 11, 12)))
	})

	It(
		"Should refuse a copy to a channel whose samples have another clock",
		func(ctx SpecContext) {
			stamp(ctx, []telem.TimeStamp{10}, d1)
			Expect(db.CopyUnusedStamps(ctx, idx, d1)).Error().
				To(MatchError(validate.ErrValidation))
		},
	)

	It("Should return ErrDBClosed after Close", func(ctx SpecContext) {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.UnusedStamps(ctx, nil)).Error().To(MatchError(cesium.ErrDBClosed))
		Expect(db.CopyUnusedStamps(ctx, idx, dst)).Error().
			To(MatchError(cesium.ErrDBClosed))
	})
})
