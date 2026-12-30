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
	"path"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// noNextLog returns mem as a full disk, which fails each write to a log file other than
// log 1. Log 1 is whole from its start, so its writes need no new room.
func noNextLog(mem xfs.FS) *fstestutil.Interceptor {
	GinkgoHelper()
	disk := fstestutil.Intercept(mem)
	failEach(disk, func(c *fstestutil.Call) bool {
		return logWrite(c) && path.Base(c.Path) != log.Name(1)
	}, syscall.ENOSPC)
	return disk
}

// entryWrite matches a write of a frame with entries to log 1. It leaves out the marks,
// which hold no entry, since the log can write one after it acks the entry before it.
func entryWrite(c *fstestutil.Call) bool {
	return logWrite(c) && path.Base(c.Path) == log.Name(1) &&
		len(c.Data) > log.FrameHeaderSize
}

// writeSynced writes, commits, and syncs the sample of key at i seconds.
func writeSynced(
	ctx context.Context,
	w *cesium.Writer,
	key cesium.ChannelKey,
	i int,
) error {
	return commitSeconds(ctx, w, []cesium.ChannelKey{key}, telem.TimeStamp(i))
}

var _ = Describe("Deletes on a full disk", func() {
	It("Should log the Seals of a refused entry and a failed segment sync, and a "+
		"Tombstone, in the delete reserve, and free the files", func(ctx SpecContext) {
		mem := xfs.NewMem()
		disk := noNextLog(mem)
		db := mustOpenDBOnFS(ctx, disk)
		idx := GenerateChannelKey()
		keys := make([]cesium.ChannelKey, 1, 64)
		types := map[cesium.ChannelKey]telem.DataType{idx: telem.TimestampT}
		keys[0] = idx
		for range 63 {
			key := GenerateChannelKey()
			keys = append(keys, key)
			types[key] = telem.Int64T
		}
		// write writes and commits one sample of each key at i seconds, and syncs, so
		// each commit goes to the log as its own entry.
		write := func(w *cesium.Writer, i int) error {
			series := make([]telem.Series, len(keys))
			series[0] = telem.NewSeriesSecondsTSV(telem.TimeStamp(i))
			for k := range keys[1:] {
				series[k+1] = telem.NewSeriesV(int64(i))
			}
			if _, _, err := w.Write(
				ctx,
				telem.MultiFrame(keys, series),
				nil,
			); err != nil {
				return err
			}
			if _, _, err := w.Commit(ctx, nil); err != nil {
				return err
			}
			return w.Sync(ctx)
		}
		filler := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    telem.SecondTS,
		}))
		var (
			err  error
			last int
		)
		for err == nil {
			last++
			err = write(filler, last)
		}
		Expect(err).To(isLogFull)
		Expect(filler.Close(ctx)).To(isLogFull)
		failEach(disk, segmentSync, syscall.ENOSPC)
		held := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    telem.TimeStamp(last+1) * telem.SecondTS,
		}))
		// The full log refuses the Seals of the failed segment sync, so the state holds
		// them until the delete logs them in the delete reserve.
		Expect(write(held, last+1)).To(MatchError(syscall.ENOSPC))
		Expect(held.Close(ctx)).To(MatchError(syscall.ENOSPC))
		Expect(
			db.DeleteTimeRange(ctx, keys[1:2], nil, telem.TimeRangeMax),
		).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys[1])).Len()).
			To(BeZero())
		Eventually(
			segments,
		).WithArguments(mem, keys[1]).
			WithTimeout(10 * time.Second).
			Should(BeEmpty())
	})

	DescribeTable("Should log the Seal of a segment that a writer took over and "+
		"sealed, after a take back, so a delete that empties it unlinks its file", func(
		ctx SpecContext,
		logFull bool,
		failure types.GomegaMatcher,
	) {
		mem := xfs.NewMem()
		disk := noNextLog(mem)
		db := mustOpenDBOnFS(ctx, disk)
		idx, data, other := GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
		types := map[cesium.ChannelKey]telem.DataType{
			idx:   telem.TimestampT,
			data:  telem.Int64T,
			other: telem.TimestampT,
		}
		// write writes and commits one sample of each of keys at i seconds, and syncs.
		write := func(keys []cesium.ChannelKey, i int, w *cesium.Writer) error {
			series := []telem.Series{telem.NewSeriesSecondsTSV(telem.TimeStamp(i))}
			if len(keys) > 1 {
				series = append(series, telem.NewSeriesV(int64(i)))
			}
			fr := telem.MultiFrame(keys, series)
			if _, _, err := w.Write(ctx, fr, nil); err != nil {
				return err
			}
			if _, _, err := w.Commit(ctx, nil); err != nil {
				return err
			}
			return w.Sync(ctx)
		}
		open := func(keys []cesium.ChannelKey, i int) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: keys,
				Clock:    keys[0],
				Start:    telem.TimeStamp(i) * telem.SecondTS,
			}))
		}
		keys := []cesium.ChannelKey{idx, data}
		first := open(keys, 1)
		Expect(write(keys, 1, first)).To(Succeed())
		Expect(first.Close(ctx)).To(Succeed())
		if logFull {
			filler := open([]cesium.ChannelKey{other}, 1)
			var err error
			for i := 1; err == nil; i++ {
				err = write([]cesium.ChannelKey{other}, i, filler)
			}
			Expect(err).To(failure)
			Expect(filler.Close(ctx)).To(failure)
		} else {
			failEach(disk, segmentSync, syscall.ENOSPC)
		}
		// The next writer takes over the open segments of first and seals them in its
		// own entry, which the failure loses.
		next := open(keys, 2)
		Expect(write(keys, 2, next)).To(failure)
		Expect(next.Close(ctx)).To(failure)
		Expect(db.DeleteTimeRange(ctx, keys[1:], nil, telem.TimeRangeMax)).To(Succeed())
		Eventually(
			segments,
		).WithArguments(mem, data).
			WithTimeout(10 * time.Second).
			Should(BeEmpty())
	},
		Entry("when a full log refuses its entry", true, isLogFull),
		Entry("when its segment sync fails", false, MatchError(syscall.ENOSPC)),
	)

	It("Should log a refused Seal once when a later entry of its writer reaches the "+
		"log after a failed segment sync", func(ctx SpecContext) {
		mem := xfs.NewMem()
		disk := fstestutil.Intercept(mem)
		db := mustOpenDBOnFS(ctx, disk)
		idx, filler := GenerateChannelKey(), GenerateChannelKey()
		types := map[cesium.ChannelKey]telem.DataType{
			idx:    telem.TimestampT,
			filler: telem.TimestampT,
		}
		open := func(key cesium.ChannelKey, i int) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
				Start:    telem.TimeStamp(i) * telem.SecondTS,
			}))
		}
		first := open(idx, 1)
		Expect(writeSynced(ctx, first, idx, 1)).To(Succeed())
		Expect(first.Close(ctx)).To(Succeed())
		// next seals the segment of first that it takes over in its entry, which the
		// failed segment sync and the failed log write lose. Its close syncs the
		// segment again, which fails, and its entry reaches the log.
		next := open(idx, 2)
		segmentsFull := failEach(disk, segmentSync, syscall.ENOSPC)
		logsFull := failEach(disk, logWrite, syscall.ENOSPC)
		Expect(writeSynced(ctx, next, idx, 2)).To(MatchError(syscall.ENOSPC))
		logsFull.Stop()
		Expect(next.Close(ctx)).To(MatchError(syscall.ENOSPC))
		segmentsFull.Stop()
		// The switch to log 2 logs each Seal that the state holds, and the log asks for
		// log 3 after it.
		w := open(filler, 1)
		i := 1
		for ; !MustSucceed(mem.Exists(log.Name(3))); i++ {
			Expect(i).To(BeNumerically("<", 100_000))
			Expect(writeSynced(ctx, w, filler, i)).To(Succeed())
		}
		Expect(writeSynced(ctx, w, filler, i)).To(Succeed())
		Expect(writeSynced(ctx, w, filler, i+1)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should keep writing, and open again, after one log write of a close fails on "+
		"segments that a delete emptied", func(ctx SpecContext) {
		mem := xfs.NewMem()
		disk := fstestutil.Intercept(mem)
		db := openDBOnFS(ctx, disk)
		stop := StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		open := func(start telem.TimeStamp) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(withIndex(idx, data, telem.Int64T)...),
				Channels: keys,
				Clock:    idx,
				Start:    start * telem.SecondTS,
			}))
		}
		first := open(1)
		Expect(commitSeconds(ctx, first, keys, 1)).To(Succeed())
		Expect(first.Close(ctx)).To(Succeed())
		next := open(2)
		Expect(db.DeleteTimeRange(ctx, keys, nil, telem.NewRangeSeconds(1, 2))).
			To(Succeed())
		// The first entry write fails, and the second one, which holds a Seal that the
		// state logs again, waits until the writer took back and closed.
		retried := disk.Hold(entryWrite)
		failNext(disk, entryWrite, syscall.ENOSPC)
		closed := make(chan error, 1)
		go func() { closed <- next.Close(ctx) }()
		Eventually(closed).Should(Receive(MatchError(syscall.ENOSPC)))
		Eventually(retried.Held).Should(BeClosed())
		retried.Release()
		last := open(5)
		Expect(commitSeconds(ctx, last, keys, 5)).To(Succeed())
		Expect(last.Close(ctx)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		for range 2 {
			db = openDBOnFS(ctx, mem)
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
			for _, key := range keys {
				Expect(fr.Get(key).Len()).To(Equal(int64(1)), "key %d", key)
			}
			Expect(db.Close(ctx)).To(Succeed())
		}
	})

	DescribeTable(
		"Should free the files of the segments that a delete emptied while a "+
			"writer held them, with no switch of the log, and keep them empty after a "+
			"restart",
		func(ctx SpecContext, logFull, written bool) {
			mem := xfs.NewMem()
			disk := noNextLog(mem)
			db := openDBOnFS(ctx, disk)
			stop := StartRun(db.Run)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{idx, data}
			open := func(start telem.TimeStamp) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(withIndex(idx, data, telem.Int64T)...),
					Channels: keys,
					Clock:    idx,
					Start:    start * telem.SecondTS,
				}))
			}
			expectEmpty := func() {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
				for _, key := range keys {
					Expect(fr.Get(key).Len()).To(BeZero(), "key %d", key)
				}
			}
			first := open(1)
			Expect(commitSeconds(ctx, first, keys, 1)).To(Succeed())
			Expect(first.Close(ctx)).To(Succeed())
			if logFull {
				fillToCommitLimit(ctx, db)
			}
			// next takes over the segments of first, which the delete then empties.
			next := open(2)
			Expect(db.DeleteTimeRange(ctx, keys, nil, telem.NewRangeSeconds(1, 2))).
				To(Succeed())
			expectEmpty()
			switch {
			case !written:
				Expect(next.Close(ctx)).To(Succeed())
			case logFull:
				Expect(commitSeconds(ctx, next, keys, 2)).To(isLogFull)
				Expect(next.Close(ctx)).To(isLogFull)
			default:
				MustSucceed2(next.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(2),
					telem.NewSeriesV[int64](2),
				}), nil))
				fault := failEach(disk, segmentSync, syscall.ENOSPC)
				Expect(next.Close(ctx)).To(MatchError(syscall.ENOSPC))
				fault.Stop()
			}
			for _, key := range keys {
				Eventually(segments).WithArguments(mem, key).
					WithTimeout(10*time.Second).Should(BeEmpty(), "key %d", key)
			}
			expectEmpty()
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			db = mustOpenDBOnFS(ctx, mem)
			expectEmpty()
		},
		Entry("after a write that a full log refuses", true, true),
		Entry("at a close with no write, with a full log", true, false),
		Entry("at a close with no write, with room in the log", false, false),
		// With room, the log takes the Seals of the take back itself.
		Entry(
			"when the sync of samples with no commit fails at the close",
			false,
			true,
		),
	)

	It(
		"Should log many time ranges and the Seal of the segment that they empty, with a "+
			"full log",
		func(ctx SpecContext) {
			mem := xfs.NewMem()
			db := mustOpenDBOnFS(ctx, noNextLog(mem))
			idx, filler := GenerateChannelKey(), GenerateChannelKey()
			types := map[cesium.ChannelKey]telem.DataType{
				idx:    telem.TimestampT,
				filler: telem.TimestampT,
			}
			open := func(key cesium.ChannelKey) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    types,
					Channels: []cesium.ChannelKey{key},
					Clock:    key,
					Start:    telem.SecondTS,
				}))
			}
			stamps := make([]telem.TimeStamp, 1000)
			times := make([]telem.TimeRange, len(stamps))
			for i := range stamps {
				stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
				times[i] = stamps[i].SpanRange(telem.Millisecond)
			}
			w := open(idx)
			MustSucceed2(
				w.Write(ctx, telem.UnaryFrame(idx, telem.NewSeries(stamps)), nil),
			)
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			w = open(filler)
			var err error
			for i := 1; err == nil; i++ {
				err = writeSynced(ctx, w, filler, i)
			}
			Expect(err).To(isLogFull)
			Expect(w.Close(ctx)).To(isLogFull)
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, times...)).
				To(Succeed())
			Expect(
				MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).Len(),
			).To(BeZero())
			Eventually(
				segments,
			).WithArguments(mem, idx).
				WithTimeout(10 * time.Second).
				Should(BeEmpty())
		},
	)

	It("Should leave the delete reserve to deletes when writers past the commit limit "+
		"take back their samples", func(ctx SpecContext) {
		mem := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, noNextLog(mem))
		// Each refused writer takes back the sample of its own segment, and a Seal of
		// one segment fills at least a block of 4 KiB, so 400 writers pass the 1 MiB
		// reserve.
		const writers = 400
		keys := make([]cesium.ChannelKey, writers)
		types := make(map[cesium.ChannelKey]telem.DataType, writers)
		for i := range keys {
			keys[i] = GenerateChannelKey()
			types[keys[i]] = telem.TimestampT
		}
		open := func(key cesium.ChannelKey) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
				Start:    telem.SecondTS,
			}))
		}
		held := make([]*cesium.Writer, writers)
		for i := range held {
			held[i] = open(keys[i])
			Expect(writeSynced(ctx, held[i], keys[i], 1)).To(Succeed())
		}
		filler := fillToCommitLimit(ctx, db)
		for i, w := range held {
			Expect(writeSynced(ctx, w, keys[i], 2)).To(isLogFull)
			Expect(w.Close(ctx)).To(isLogFull)
		}
		Expect(db.DeleteTimeRange(ctx, keys[:1], nil, telem.TimeRangeMax)).To(Succeed())
		Eventually(
			segments,
		).WithArguments(mem, keys[0]).
			WithTimeout(10 * time.Second).
			Should(BeEmpty())
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{filler},
			nil,
			telem.TimeRangeMax,
		)).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, filler)).Len()).To(BeZero())
		for _, key := range keys[1:5] {
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Len()).
				To(Equal(int64(1)), "the take back keeps the durable commit")
		}
	})
})
