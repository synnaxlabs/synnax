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
	"math/rand/v2"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var errNoLog2 = errors.New("no room for log 2")

// createsLog2 matches an open that can create log 2.
func createsLog2(c *fstestutil.Call) bool {
	return c.Op == fstestutil.OpOpen && c.Path == log.Name(2) && c.Flag&os.O_CREATE != 0
}

// syncedEnd returns the furthest end of a synced write of disk to log 1 from now on. A
// crash keeps each byte before it.
func syncedEnd(disk *fstestutil.Interceptor) *atomic.Int64 {
	GinkgoHelper()
	var pending, end atomic.Int64
	raise := func(v *atomic.Int64, n int64) {
		for last := v.Load(); n > last && !v.CompareAndSwap(last, n); {
			last = v.Load()
		}
	}
	disk.Add(func(c *fstestutil.Call) bool {
		return c.Path == log.Name(1) &&
			(c.Op == fstestutil.OpWriteAt || c.Op == fstestutil.OpSync)
	}, func(c *fstestutil.Call, next func() error) error {
		to, written := &pending, c.Offset+int64(len(c.Data))
		if c.Op == fstestutil.OpSync {
			// A write that comes in during the sync waits for the next one.
			to, written = &end, pending.Swap(0)
		}
		if err := next(); err != nil {
			return err
		}
		raise(to, written)
		return nil
	})
	return &end
}

// openClock opens a writer of the index clock. The commit it returns
// writes the sample at second, commits it, and syncs it, which takes one block of the
// log.
func openClock(
	ctx context.Context,
	db *cesium.DB,
	clock cesium.ChannelKey,
) (*cesium.Writer, func(second telem.TimeStamp) error) {
	GinkgoHelper()
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{clock},
		Clock:    clock,
		Start:    telem.SecondTS,
		Types: testutil.Types(
			testutil.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
		),
	}))
	return w, func(second telem.TimeStamp) error {
		if _, _, err := w.Write(ctx, telem.UnaryFrame(
			clock,
			telem.NewSeriesSecondsTSV(second),
		), nil); err != nil {
			return err
		}
		if _, _, err := w.Commit(ctx, nil); err != nil {
			return err
		}
		return w.Sync(ctx)
	}
}

// fillLog commits one synced sample of it at a time until
// done reports true or the log refuses a commit. It returns the error of done or of the
// refused commit.
func fillLog(
	ctx context.Context,
	db *cesium.DB,
	clock cesium.ChannelKey,
	done func() (bool, error),
) error {
	GinkgoHelper()
	w, commit := openClock(ctx, db, clock)
	var (
		full bool
		err  error
	)
	for second := telem.TimeStamp(1); ; second++ {
		if full, err = done(); full || err != nil {
			break
		}
		if err = commit(second); err != nil {
			break
		}
	}
	return errors.Join(err, w.Close(ctx))
}

// endsPast reports whether a write to log 1 ended past n.
func endsPast(end *atomic.Int64, n int64) func() (bool, error) {
	return func() (bool, error) { return end.Load() > n, nil }
}

var _ = Describe("Check: the next log of a recovery past three quarters of a small log",
	func() {
		const size = minLogFileSize
		full := MatchError(ContainSubstring("does not fit in log 1: log file is full"))
		// recovered opens fs, which recovers it, and returns the bytes of log 2 before
		// the DB runs, or nil when there is no log 2.
		recovered := func(ctx context.Context, fs xfs.FS) []byte {
			GinkgoHelper()
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithLogFileSize(telem.Size(size)),
			))
			var b []byte
			if MustSucceed(fs.Exists(log.Name(2))) {
				b = MustSucceed(xfs.ReadFile(fs, log.Name(2)))
			}
			Expect(errors.Join(GoRun(ctx, db.Run)(), db.Close(ctx))).To(Succeed())
			return b
		}
		// opened opens and runs a DB on a disk where log 2 cannot be made, so the DB
		// never switches. It returns the disk, the DB, the end of the writes to log 1
		// after the open, and the stop of Run.
		opened := func(
			ctx SpecContext,
		) (*fault.FS, *cesium.DB, *atomic.Int64, func() error) {
			GinkgoHelper()
			disk := MustSucceed(fault.New(fault.Config{}))
			full := fstestutil.Intercept(disk)
			failEach(full, createsLog2, errNoLog2)
			end := syncedEnd(full)
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(full), heldIdentity(disk),
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithLogFileSize(telem.Size(size)),
			))
			// The open fills log 1 with zeros.
			end.Store(0)
			return disk, db, end, GoRun(ctx, db.Run)
		}

		exhaust := func(ctx SpecContext, db *cesium.DB, end *atomic.Int64) {
			GinkgoHelper()
			// Only a key with segments takes an intent, so each key that a delete
			// below names gets one sample first, before the clock samples of fillLog.
			channels := make([]testutil.Channel, 400)
			for i := range channels {
				channels[i] = testutil.Channel{
					Key:      cesium.ChannelKey(1000 + i),
					Index:    1,
					DataType: telem.Int64T,
				}
			}
			clock := testutil.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT}
			for batch := range 4 {
				chs := append(
					[]testutil.Channel{clock},
					channels[batch*100:(batch+1)*100]...,
				)
				keys := make([]cesium.ChannelKey, len(chs))
				series := make([]telem.Series, len(chs))
				start := telem.TimeStamp(batch + 1)
				for i, ch := range chs {
					keys[i] = ch.Key
					series[i] = telem.NewSeriesV[int64](int64(i))
				}
				series[0] = telem.NewSeries([]telem.TimeStamp{start})
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    clock.Key,
					Start:    start,
					Types:    testutil.Types(chs...),
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			Expect(fillLog(ctx, db, 1, func() (bool, error) {
				return false, nil
			})).To(full)
			// The commits stop at the delete reserve, which deletes then fill.
			var err error
			for i := 0; err == nil; i++ {
				Expect(i).To(BeNumerically("<", len(channels)))
				err = db.Delete([]cesium.ChannelKey{channels[i].Key})
			}
			Expect(err).To(full)
			// The log answers the refused delete before it writes the idle mark of the
			// last delete that fit. The mark takes the second to last block, so the
			// Restart of a recovery starts in the last block.
			Eventually(end.Load).Should(BeNumerically(">", size-2*log.BlockSize))
		}

		It(
			"Should keep the Restart in a full log, whose last two blocks only marks "+
				"and the Restart may take",
			func(ctx SpecContext) {
				disk, db, end, stop := opened(ctx)
				exhaust(ctx, db, end)
				image := MustSucceed(disk.Crash(fault.CrashConfig{}))
				Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
				Expect(recovered(ctx, image)).To(BeNil())
			},
		)

		It("Should switch to a whole new log of the log file size",
			func(ctx SpecContext) {
				disk, db, end, stop := opened(ctx)
				Expect(
					fillLog(ctx, db, 1, endsPast(end, size/4*3+32*log.BlockSize)),
				).To(Succeed())
				image := MustSucceed(disk.Crash(fault.CrashConfig{}))
				Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
				Expect(log.Prepare(image, 2, size)).To(Succeed())
				b := recovered(ctx, image)
				Expect(b).To(HaveLen(int(size)))
				// The switch writes the header of log 2.
				Expect(b[:log.HeaderSize]).ToNot(Equal(make([]byte, log.HeaderSize)))
				// The head of log 2 must not hold the Restart that log 2 holds.
				Expect(recovered(ctx, image)).To(HaveLen(int(size)))
			})

		It("Should keep a repair pending across Close and put it first in the "+
			"next log when space returns", func(ctx SpecContext) {
			const clock = cesium.ChannelKey(2)
			// kept is the count of samples in the first full block of a data
			// segment, which a repair of the tail after it keeps.
			const kept = segment.BlockSize / 8
			disk, db, end, stop := opened(ctx)
			keys := make([]cesium.ChannelKey, 101)
			chs := make([]testutil.Channel, len(keys))
			for i := range keys {
				keys[i] = clock + cesium.ChannelKey(i)
				chs[i] = testutil.Channel{
					Key:      keys[i],
					Index:    clock,
					DataType: telem.Int64T,
				}
			}
			chs[0] = testutil.Channel{
				Key:      clock,
				IsIndex:  true,
				DataType: telem.TimestampT,
			}
			stamps := make([]telem.TimeStamp, kept+2)
			values := make([]int64, len(stamps))
			for i := range stamps {
				stamps[i], values[i] = telem.TimeStamp(i+1)*telem.SecondTS, int64(i)
			}
			series := make([]telem.Series, len(keys))
			series[0] = telem.NewSeries(stamps)
			for i := 1; i < len(series); i++ {
				series[i] = telem.NewSeries(values)
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    clock,
				Start:    telem.SecondTS,
				Types:    testutil.Types(chs...),
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			exhaust(ctx, db, end)
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
			// A crash lost the last byte of each data segment.
			for _, key := range keys[1:] {
				names := segments(image, key)
				Expect(names).To(HaveLen(1))
				f := MustSucceed(image.Open(names[0], os.O_RDWR))
				last := MustSucceed(f.Stat()).Size() - 1
				Expect(f.Truncate(last)).To(Succeed())
				Expect(f.Sync()).To(Succeed())
				Expect(f.Close()).To(Succeed())
			}
			// repaired checks that the repair dropped the tail of each key and kept
			// the samples before it.
			repaired := func(db *cesium.DB) {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
				read := make([]telem.TimeStamp, 0, kept)
				for _, s := range fr.Get(clock).Series {
					read = append(read, s.Unmarshal[telem.TimeStamp]()...)
				}
				Expect(read).To(Equal(stamps[:kept]))
				for _, key := range keys[1:] {
					got := make([]int64, 0, kept)
					for _, s := range fr.Get(key).Series {
						got = append(got, s.Unmarshal[int64]()...)
					}
					Expect(got).To(Equal(values[:kept]), "key %d", key)
				}
			}
			timer := timetestutil.NewClock(time.Unix(1_000_000, 0))
			noSpace, reported := &atomic.Bool{}, &atomic.Bool{}
			noSpace.Store(true)
			open := func(fs xfs.FS) *cesium.DB {
				GinkgoHelper()
				return MustSucceed(cesium.Open(
					ctx, "",
					cesium.WithFS(noLogSpace(fs, noSpace)), heldIdentity(fs),
					cesium.WithClock(timer),
					cesium.WithRandom(rand.NewPCG(1, 2)),
					cesium.WithLogFileSize(2*size),
					cesium.WithErrorHandler(func(err error) {
						if errors.Is(err, syscall.ENOSPC) {
							reported.Store(true)
						}
					}),
				))
			}
			// A pending repair must leave the replayed clock intact. Even a clean
			// Close must leave the next open to check the damaged segments again.
			live := MustSucceed(xfs.ReadFile(image, log.Name(1)))
			for attempt := range 2 {
				reported.Store(false)
				db = open(image)
				stop = GoRun(ctx, db.Run)
				Eventually(reported.Load).Should(BeTrue())
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock))
				Expect(fr.Get(clock).Len()).To(BeEquivalentTo(len(stamps)))
				Expect(db.DeleteTimeRange(ctx, keys, nil, telem.TimeRangeMax)).
					To(MatchError(ContainSubstring("repair pending")))
				Expect(image.Exists(checkpoint.Name(2))).To(BeFalse())
				if attempt == 0 {
					Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
					Expect(
						MustSucceed(xfs.ReadFile(image, log.Name(1))),
					).To(Equal(live))
				}
			}
			noSpace.Store(false)
			Eventually(func() error {
				timer.Advance(time.Second)
				_, _, err := checkpoint.Read(image, 2)
				return err
			}).WithTimeout(time.Minute).Should(Succeed())
			repaired(db)
			crashed := MustSucceed(image.Crash(fault.CrashConfig{}))
			Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
			checkRepairHead(image, keys, len(stamps), 2*size)
			db = open(crashed)
			repaired(db)
			Expect(errors.Join(GoRun(ctx, db.Run)(), db.Close(ctx))).To(Succeed())
		}, SpecTimeout(3*time.Minute))
	})

// The new head precedes every cut. A head after the cuts with its sequence moved
// back would give the same samples on replay, but would no longer describe that point.
func checkRepairHead(fs xfs.FS, keys []cesium.ChannelKey, n, size int) {
	GinkgoHelper()
	h, snapshot := MustSucceed2(checkpoint.Read(fs, 2))
	seen := 0
	for _, ch := range snapshot.Channels {
		if ch.Key < keys[0] || ch.Key > keys[len(keys)-1] {
			continue
		}
		for seg := range ch.All() {
			Expect(seg.Sealed).To(BeFalse())
			Expect(seg.Length).To(BeEquivalentTo(8 * n))
			Expect(seg.Pointers.Len()).To(Equal(1))
			Expect(seg.Pointers.At(0).Samples).To(BeEquivalentTo(n))
			seen++
		}
	}
	Expect(seen).To(Equal(len(keys)))
	b := MustSucceed(xfs.ReadFile(fs, log.Name(2)))
	Expect(b).To(HaveLen(size))
	f := MustSucceed(log.DecodeFrame(b[log.FramesStart:], h.DB, 2, log.FramesStart))
	Expect(f.Sequence).To(Equal(snapshot.Sequence + 1))
	Expect(f.Count).To(Equal(uint32(1)))
	var d log.Decoder
	Expect(MustSucceed(d.Reset(f.Entries))).To(Equal(len(f.Entries)))
	var cut []cesium.ChannelKey
	for {
		rec, ok := MustSucceed2(d.Next())
		Expect(ok).To(BeTrue())
		if _, restart := rec.(*log.Restart); restart {
			break
		}
		tomb, ok := rec.(*log.Tombstone)
		Expect(ok).To(BeTrue())
		cut = append(cut, tomb.Key)
	}
	Expect(cut).To(ConsistOf(keys))
	Expect(cut[len(cut)-1]).To(Equal(keys[0]))
	_, more := MustSucceed2(d.Next())
	Expect(more).To(BeFalse())
}
