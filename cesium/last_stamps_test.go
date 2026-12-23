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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("LastStamps", func() {
	type stamps = map[cesium.ChannelKey]telem.TimeStamp
	var (
		db              *cesium.DB
		disk            *FaultyFS
		clock           *timetestutil.Clock
		taken           *heads
		lease           *clockLease
		faults          chan error
		stop            func()
		d1, d2, unknown cesium.ChannelKey
	)
	start := func(ctx SpecContext) {
		GinkgoHelper()
		var watch cesium.Option
		watch, taken = watchHeads()
		db = DeferCloseContext(openDBOnFS(
			ctx,
			disk,
			cesium.WithClockKeys(lease.take),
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
		db.SetRecordedClocks(nil)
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
		clock = timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		d1, d2 = GenerateChannelKey(), GenerateChannelKey()
		unknown, lease = GenerateChannelKey(), &clockLease{}
		start(ctx)
	})
	// store writes a sample at each of the seconds at to each of keys, with one writer
	// on one clock, and returns the clock.
	store := func(
		ctx SpecContext,
		at []telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) cesium.ChannelKey {
		GinkgoHelper()
		chs := make([]testutil.Channel, 0, len(keys))
		for _, key := range keys {
			chs = append(chs, testutil.Channel{Key: key, DataType: telem.Int64T})
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: keys}},
			Types:  testutil.Types(chs...),
			Start:  at[0] * telem.SecondTS,
		}))
		series := make([]telem.Series, 0, 1+len(keys))
		series = append(series, telem.NewSeriesSecondsTSV(at...))
		for range keys {
			series = append(series, telem.NewSeries(make([]int64, len(at))))
		}
		clock := w.Clocks()[0]
		mustWrite(ctx, w, telem.MultiFrame(
			append([]cesium.ChannelKey{clock}, keys...), series,
		))
		mustCommit(ctx, w)
		Expect(w.Close(ctx)).To(Succeed())
		return clock
	}
	// newest returns the stamp of the newest sample of key that an iterator reads, or 0
	// when it reads none.
	newest := func(ctx SpecContext, key cesium.ChannelKey) (t telem.TimeStamp) {
		GinkgoHelper()
		it, err := db.OpenIterator(cesium.IteratorConfig{
			Channels:      []cesium.ChannelKey{key},
			Bounds:        telem.TimeRangeMax,
			AutoChunkSize: 1,
			Timed:         []cesium.ChannelKey{key},
		})
		if err != nil {
			Expect(err).To(MatchError(cesium.ErrChannelNotFound))
			return 0
		}
		defer func() { Expect(it.Close()).To(Succeed()) }()
		if it.SeekLast(ctx) && it.Prev(ctx, cesium.AutoSpan) {
			for _, s := range it.Value().Times() {
				if s.Len() > 0 {
					t = max(t, s.ValueAt[telem.TimeStamp](-1))
				}
			}
		}
		return t
	}
	// last returns the newest stamps of keys, each checked against the iterator.
	last := func(ctx SpecContext, keys ...cesium.ChannelKey) stamps {
		GinkgoHelper()
		found := MustSucceed(db.LastStamps(ctx, keys))
		for _, key := range keys {
			Expect(newest(ctx, key)).To(Equal(found[key]))
		}
		return found
	}

	It("Should return the time of the newest sample of each key", func(
		ctx SpecContext,
	) {
		store(ctx, []telem.TimeStamp{10, 11, 12}, d1)
		store(ctx, []telem.TimeStamp{20, 21}, d2)
		want := stamps{d1: 12 * telem.SecondTS, d2: 21 * telem.SecondTS}
		Expect(last(ctx, d2, d1, d2)).To(Equal(want))
		Expect(last(ctx, d1)).To(Equal(stamps{d1: 12 * telem.SecondTS}))
		Expect(last(ctx)).To(BeEmpty())
		reopen(ctx)
		Expect(last(ctx, d1, d2)).To(Equal(want))
	})

	It("Should leave out a key with no sample and one with no channel", func(
		ctx SpecContext,
	) {
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{d1}}},
			Types:  map[cesium.ChannelKey]telem.DataType{d1: telem.Int64T},
			Start:  10 * telem.SecondTS,
		}))
		Expect(w.Close(ctx)).To(Succeed())
		store(ctx, []telem.TimeStamp{10}, d2)
		Expect(last(ctx, d1, d2, unknown)).To(Equal(stamps{d2: 10 * telem.SecondTS}))
	})

	It("Should leave out a deleted channel", func(ctx SpecContext) {
		store(ctx, []telem.TimeStamp{10, 11}, d1, d2)
		Expect(db.Delete([]cesium.ChannelKey{d1})).To(Succeed())
		Expect(last(ctx, d1, d2)).To(Equal(stamps{d2: 11 * telem.SecondTS}))
	})

	It("Should return the time of the newest sample that a delete left", func(
		ctx SpecContext,
	) {
		store(ctx, []telem.TimeStamp{10, 11, 12, 13, 14}, d1, d2)
		remove := func(from, to int) {
			GinkgoHelper()
			Expect(db.DeleteTimeRange(
				ctx, []cesium.ChannelKey{d1}, nil, telem.NewRangeSeconds(from, to),
			)).To(Succeed())
		}
		remove(13, 20)
		want := stamps{d1: 12 * telem.SecondTS, d2: 14 * telem.SecondTS}
		Expect(last(ctx, d1, d2)).To(Equal(want))
		reopen(ctx)
		Expect(last(ctx, d1, d2)).To(Equal(want))
		remove(0, 20)
		Expect(last(ctx, d1, d2)).To(Equal(stamps{d2: 14 * telem.SecondTS}))
	})

	It("Should return the time of the newest sample after new samples take the place "+
		"of deleted ones", func(ctx SpecContext) {
		store(ctx, []telem.TimeStamp{10, 11, 12, 13, 14}, d1)
		Expect(db.DeleteTimeRange(
			ctx, []cesium.ChannelKey{d1}, nil, telem.NewRangeSeconds(12, 20),
		)).To(Succeed())
		store(ctx, []telem.TimeStamp{12, 13}, d1)
		Expect(last(ctx, d1)).To(Equal(stamps{d1: 13 * telem.SecondTS}))
		reopen(ctx)
		Expect(last(ctx, d1)).To(Equal(stamps{d1: 13 * telem.SecondTS}))
	})

	It("Should return the time of the newest sample on any of the clocks of a key",
		func(ctx SpecContext) {
			first := store(ctx, []telem.TimeStamp{30, 31}, d1, d2)
			store(ctx, []telem.TimeStamp{40}, d2)
			// d2 holds the first clock, so d1 gets another one, for older samples.
			second := store(ctx, []telem.TimeStamp{10, 11}, d1)
			Expect(second).ToNot(Equal(first))
			Expect(last(ctx, d1, d2)).
				To(Equal(stamps{d1: 31 * telem.SecondTS, d2: 40 * telem.SecondTS}))
		})

	It("Should find the newest sample in a part, and leave out a key of a part that "+
		"it cannot read", func(ctx SpecContext) {
		store(ctx, []telem.TimeStamp{10, 11}, d1)
		switchTwice(clock, taken)
		store(ctx, []telem.TimeStamp{20}, d2)
		// The DB keeps the parts that it wrote in memory, and a new one reads them.
		reopen(ctx)
		disk.SetOptions(WithFailReadAt(partNames(disk)...))
		Expect(last(ctx, d1, d2)).To(Equal(stamps{d2: 20 * telem.SecondTS}))
		Eventually(faults).Should(Receive(MatchError(cesium.ErrPartReadFailed)))
		disk.SetOptions()
		Expect(last(ctx, d1, d2)).
			To(Equal(stamps{d1: 11 * telem.SecondTS, d2: 20 * telem.SecondTS}))
	})

	It("Should return the error of an ended context", func(ctx SpecContext) {
		ended, cancel := context.WithCancel(ctx)
		cancel()
		Expect(db.LastStamps(ended, nil)).Error().To(MatchError(context.Canceled))
	})

	It("Should refuse a call after Close", func(ctx SpecContext) {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.LastStamps(ctx, nil)).Error().To(MatchError(cesium.ErrDBClosed))
	})
})
