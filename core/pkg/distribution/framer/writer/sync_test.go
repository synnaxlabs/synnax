// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// stoppingSyncs reports whether the flow of a session waits for its background syncs
// to end, after it ended their context.
func stoppingSyncs() bool {
	stacks := make([]byte, 1<<20)
	stacks = stacks[:runtime.Stack(stacks, true)]
	for g := range strings.SplitSeq(string(stacks), "\n\n") {
		_, after, waits := strings.Cut(g, "(*WaitGroup).Wait(")
		if !waits {
			continue
		}
		// The frame of the caller of Wait follows the file line of Wait.
		lines := strings.SplitN(after, "\n", 4)
		if len(lines) > 2 && strings.Contains(lines[2], ").serveSyncs.") {
			return true
		}
	}
	return false
}

var _ = Describe("Background sync", func() {
	It("Should make a segment that an auto commit seals durable before the persist "+
		"interval passes", func(ctx SpecContext) {
		fsys := MustSucceed(fault.New(fault.Config{}))
		db := openTestDB(ctx, fsys, true, cesium.WithFileSizeCap(64))
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesiumtestutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesiumtestutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		keys := channel.Keys{channel.Key(idx), channel.Key(data)}
		w := DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: "auto", Name: "auto"},
			Keys:                     keys,
			Start:                    10 * telem.SecondTS,
			Authorities:              []control.Authority{1},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Hour,
		})))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15, 16, 17, 18, 19),
			telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7, 8, 9, 10),
		}))).To(BeTrue())
		// The session syncs at most once an hour, so only the wake of SyncDue makes
		// the sealed segment durable.
		stored := func(ctx context.Context) int64 {
			GinkgoHelper()
			image := MustSucceed(fsys.Crash(fault.CrashConfig{}))
			reopened := mustOpenLogDBOnFS(ctx, image)
			return MustSucceed(reopened.Read(ctx, telem.TimeRangeMax, data)).
				Get(data).Len()
		}
		Eventually(stored).WithContext(ctx).Should(BeEquivalentTo(10))
	})

	It("Should make the last frames of an auto commit writer that goes idle durable "+
		"once the persist interval passes", func(ctx SpecContext) {
		fsys := MustSucceed(fault.New(fault.Config{}))
		now := timetestutil.NewClock(time.Now())
		db := openEndGateDB(ctx, fsys, now)
		idx, data := db.createIndexed(ctx, telem.Int64T)
		keys := channel.Keys{channel.Key(idx), channel.Key(data)}
		w := DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: "idle", Name: "idle"},
			Keys:                     keys,
			Start:                    10 * telem.SecondTS,
			Authorities:              []control.Authority{1},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Second,
			Sync:                     new(true),
		})))
		stamps, values := endGateSeconds(10, 3)
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{stamps, values}))).
			To(BeTrue())
		stored := func(ctx context.Context) int64 {
			GinkgoHelper()
			image := MustSucceed(fsys.Crash(fault.CrashConfig{}))
			reopened := mustOpenLogDBOnFS(ctx, image)
			return MustSucceed(reopened.Read(ctx, telem.TimeRangeMax, data)).
				Get(data).Len()
		}
		// The session handled the write before the persist interval passed, and no call
		// follows it.
		now.Advance(2 * time.Second)
		Eventually(stored).WithContext(ctx).Should(BeEquivalentTo(3))
	})

	It("Should stop the pending wake of an auto commit writer that closes before the "+
		"persist interval passes", func(ctx SpecContext) {
		now := timetestutil.NewClock(time.Now())
		db := openEndGateDB(ctx, MustSucceed(fault.New(fault.Config{})), now)
		idx, data := db.createIndexed(ctx, telem.Int64T)
		keys := channel.Keys{channel.Key(idx), channel.Key(data)}
		w := MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: "closed", Name: "closed"},
			Keys:                     keys,
			Start:                    10 * telem.SecondTS,
			Authorities:              []control.Authority{1},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Second,
			Sync:                     new(true),
		}))
		stamps, values := endGateSeconds(10, 3)
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{stamps, values}))).
			To(BeTrue())
		Expect(now.Pending()).To(Equal(1))
		Expect(w.Close()).To(Succeed())
		Expect(now.Pending()).To(BeZero())
	})

	It("Should write and relay frames while the sync of an auto commit holds, "+
		"once the persist interval passes", func(ctx SpecContext) {
		fs, hold := xfs.NewMem(), newSyncHold()
		now := timetestutil.NewClock(time.Now())
		db := openEndGateDB(ctx, syncHoldFS{FS: fs, hold: hold}, now)
		idx, data := db.createIndexed(ctx, telem.Int64T)
		keys := channel.Keys{channel.Key(idx), channel.Key(data)}
		w := MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: "relay", Name: "relay"},
			Keys:                     keys,
			Start:                    10 * telem.SecondTS,
			Mode:                     writer.ModePersistStream,
			Authorities:              []control.Authority{1},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Second,
			Sync:                     new(true),
		}))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		DeferCleanup(hold.free)
		write := func(first int) {
			GinkgoHelper()
			stamps, values := endGateSeconds(first, 3)
			Expect(endGateWithin("the write", func() error {
				authorized, err := w.Write(frame.NewMulti(
					keys,
					[]telem.Series{stamps, values},
				))
				return endGateCall("the write", authorized, err)
			})).To(Succeed())
			Eventually(ctx, db.writes.Outlet()).Should(Receive())
		}
		write(10)
		hold.armed.Store(true)
		now.Advance(2 * time.Second)
		write(13)
		Eventually(ctx, hold.held).Should(BeClosed())
		write(16)
		hold.free()
	})

	It("Should return at the next call of a session the loss that its background "+
		"sync finds, of samples that a handoff moved to a writer whose sync "+
		"failed", func(ctx SpecContext) {
		fsys := &segmentSyncFaultFS{FS: xfs.NewMem(), failing: &atomic.Bool{}}
		now := timetestutil.NewClock(time.Now())
		db := openEndGateDB(ctx, fsys, now)
		idx, data := db.createIndexed(ctx, telem.Int64T)
		keys := channel.Keys{channel.Key(idx), channel.Key(data)}
		open := func(key string, authority control.Authority, auto bool) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject:           control.Subject{Key: key, Name: key},
				Keys:                     keys,
				Start:                    10 * telem.SecondTS,
				Mode:                     writer.ModePersistStream,
				Authorities:              []control.Authority{authority},
				EnableAutoCommit:         new(auto),
				AutoIndexPersistInterval: telem.Second,
				Sync:                     new(true),
			}))
		}
		frameAt := func(first int) frame.Frame {
			stamps, values := endGateSeconds(first, 3)
			return frame.NewMulti(keys, []telem.Series{stamps, values})
		}
		// The persist interval has not passed, so no sync covers the holder's samples
		// before the taker takes the clock.
		holder := open("holder", 100, true)
		Expect(holder.Write(frameAt(10))).To(BeTrue())
		taker := open("taker", 200, false)
		Expect(taker.Write(frameAt(13))).To(BeTrue())
		fsys.failing.Store(true)
		Expect(taker.Commit()).Error().To(MatchError(errSegmentSyncFault))
		fsys.failing.Store(false)
		now.Advance(2 * time.Second)
		lost := SatisfyAll(
			MatchError(errSegmentSyncFault),
			MatchError(ContainSubstring("durable after its transfer")),
		)
		// Each write of the holder wakes its background sync, which finds the loss.
		next := 16
		Eventually(ctx, func() error {
			_, err := holder.Write(frameAt(next))
			next += 3
			return err
		}).Should(lost)
		Expect(holder.Close()).To(lost)
		Expect(taker.Close()).To(MatchError(errSegmentSyncFault))
	})

	It("Should return no loss to a session whose background sync made its samples "+
		"durable before a handoff moved them to a writer whose sync failed",
		func(ctx SpecContext) {
			// Each hold holds one background sync of the holder: first the sync of the
			// clock, then two syncs of the other clock. A background sync starts only
			// once the one before it ends.
			first, next, last := newSyncHold(), newSyncHold(), newSyncHold()
			for _, h := range []*syncHold{first, next, last} {
				DeferCleanup(h.free)
			}
			// The faults wrap the holds, so a held sync does not see them.
			fsys := &segmentSyncFaultFS{
				FS: syncHoldFS{
					FS: syncHoldFS{
						FS:   syncHoldFS{FS: xfs.NewMem(), hold: first},
						hold: next,
					},
					hold: last,
				},
				failing: &atomic.Bool{},
			}
			now := timetestutil.NewClock(time.Now())
			db := openEndGateDB(ctx, fsys, now)
			idx, data := db.createIndexed(ctx, telem.Int64T)
			otherIdx, otherData := db.createIndexed(ctx, telem.Int64T)
			// A sync of the holder syncs its clocks in rising order, so a write of the
			// other clock while the sync of the clock holds waits for the next sync.
			if otherIdx > idx {
				idx, data, otherIdx, otherData = otherIdx, otherData, idx, data
			}
			first.dir = strconv.FormatUint(uint64(idx), 10)
			next.dir = strconv.FormatUint(uint64(otherIdx), 10)
			last.dir = next.dir
			first.armed.Store(true)
			next.armed.Store(true)
			keys := channel.Keys{channel.Key(idx), channel.Key(data)}
			others := channel.Keys{channel.Key(otherIdx), channel.Key(otherData)}
			open := func(
				key string,
				authority control.Authority,
				auto bool,
				chs channel.Keys,
			) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(db.svc.Open(ctx, writer.Config{
					ControlSubject:           control.Subject{Key: key, Name: key},
					Keys:                     chs,
					Start:                    10 * telem.SecondTS,
					Mode:                     writer.ModePersistStream,
					Authorities:              []control.Authority{authority},
					EnableAutoCommit:         new(auto),
					AutoIndexPersistInterval: telem.Second,
					Sync:                     new(true),
				}))
			}
			frameAt := func(chs channel.Keys, start int) frame.Frame {
				stamps, values := endGateSeconds(start, 3)
				return frame.NewMulti(chs, []telem.Series{stamps, values})
			}
			holder := open("holder", 100, true, slices.Concat(keys, others))
			Expect(holder.Write(frameAt(keys, 10))).To(BeTrue())
			Expect(holder.Write(frameAt(keys, 13))).To(BeTrue())
			// The persist interval passes after both writes, so one wake syncs them.
			now.Advance(2 * time.Second)
			Eventually(ctx, first.held).Should(BeClosed())
			first.free()
			now.Advance(2 * time.Second)
			Expect(holder.Write(frameAt(others, 10))).To(BeTrue())
			// The sync of the clock ended before the taker takes the clock.
			Eventually(ctx, next.held).Should(BeClosed())
			taker := open("taker", 200, false, keys)
			Expect(taker.Write(frameAt(keys, 16))).To(BeTrue())
			fsys.failing.Store(true)
			Expect(taker.Commit()).Error().To(MatchError(errSegmentSyncFault))
			fsys.failing.Store(false)
			last.armed.Store(true)
			next.free()
			now.Advance(2 * time.Second)
			Expect(holder.Write(frameAt(others, 13))).To(BeTrue())
			// The sync that held through the handoff ended, so its error waits for the
			// next call of the holder.
			Eventually(ctx, last.held).Should(BeClosed())
			last.free()
			MustSucceed2(holder.Commit())
			Expect(holder.Close()).To(Succeed())
			Expect(taker.Close()).To(MatchError(errSegmentSyncFault))
		})

	It("Should return at the close of a session the loss that its background sync "+
		"finds after the context of the session ended", func(ctx SpecContext) {
		hold := newSyncHold()
		DeferCleanup(hold.free)
		fsys := &segmentSyncFaultFS{
			FS:      syncHoldFS{FS: xfs.NewMem(), hold: hold},
			failing: &atomic.Bool{},
		}
		now := timetestutil.NewClock(time.Now())
		db := openEndGateDB(ctx, fsys, now)
		idx, data := db.createIndexed(ctx, telem.Int64T)
		otherIdx, otherData := db.createIndexed(ctx, telem.Int64T)
		hold.dir = strconv.FormatUint(uint64(otherIdx), 10)
		keys := channel.Keys{channel.Key(idx), channel.Key(data)}
		others := channel.Keys{channel.Key(otherIdx), channel.Key(otherData)}
		open := func(
			key string,
			authority control.Authority,
			auto bool,
			chs channel.Keys,
		) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject:           control.Subject{Key: key, Name: key},
				Keys:                     chs,
				Start:                    10 * telem.SecondTS,
				Mode:                     writer.ModePersistStream,
				Authorities:              []control.Authority{authority},
				EnableAutoCommit:         new(auto),
				AutoIndexPersistInterval: telem.Second,
				Sync:                     new(true),
			}))
		}
		frameAt := func(chs channel.Keys, start int) frame.Frame {
			stamps, values := endGateSeconds(start, 3)
			return frame.NewMulti(chs, []telem.Series{stamps, values})
		}
		holder := open("holder", 100, true, slices.Concat(keys, others))
		Expect(holder.Write(frameAt(keys, 10))).To(BeTrue())
		taker := open("taker", 200, false, keys)
		Expect(taker.Write(frameAt(keys, 13))).To(BeTrue())
		fsys.failing.Store(true)
		Expect(taker.Commit()).Error().To(MatchError(errSegmentSyncFault))
		fsys.failing.Store(false)
		// The write comes before the persist interval ends, so only the idle sync
		// timer wakes the background sync, and no write races it.
		Expect(holder.Write(frameAt(others, 10))).To(BeTrue())
		hold.armed.Store(true)
		now.Advance(2 * time.Second)
		Eventually(ctx, hold.held).Should(BeClosed())
		closed := make(chan error, 1)
		go func() { closed <- holder.Close() }()
		// The close ends the context of the held background sync, and then waits for
		// it.
		Eventually(stoppingSyncs).Should(BeTrue())
		hold.free()
		var closeErr error
		Eventually(ctx, closed).Should(Receive(&closeErr))
		Expect(closeErr).To(SatisfyAll(
			MatchError(errSegmentSyncFault),
			MatchError(ContainSubstring("durable after its transfer")),
		))
		Expect(taker.Close()).To(MatchError(errSegmentSyncFault))
	})
})
