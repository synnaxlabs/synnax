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
	"slices"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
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

var _ = Describe("Background sync", func() {
	It("Should make a segment that an auto commit seals durable before the persist "+
		"interval passes", func(ctx SpecContext) {
		fsys := MustSucceed(fault.New(fault.Config{}))
		db := openTestDB(ctx, fsys, cesium.WithFileSizeCap(64))
		data := db.createStored(ctx, telem.Int64T)
		keys := channel.Keys{channel.Key(data)}
		w := DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: "auto", Name: "auto"},
			Keys:                     keys,
			Start:                    10 * telem.SecondTS,
			Authorities:              []control.Authority{1},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Hour,
		})))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[keys[0]], keys[0]},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15, 16, 17, 18, 19),
				telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7, 8, 9, 10),
			},
		))).To(BeTrue())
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
		data := db.createStored(ctx, telem.Int64T)
		keys := channel.Keys{channel.Key(data)}
		w := DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: "idle", Name: "idle"},
			Keys:                     keys,
			Start:                    10 * telem.SecondTS,
			Authorities:              []control.Authority{1},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Second,
			Sync:                     new(true),
		})))
		Expect(w.Write(endGateFrame(w, keys[0], 10))).To(BeTrue())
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
		data := db.createStored(ctx, telem.Int64T)
		keys := channel.Keys{channel.Key(data)}
		w := MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: "closed", Name: "closed"},
			Keys:                     keys,
			Start:                    10 * telem.SecondTS,
			Authorities:              []control.Authority{1},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Second,
			Sync:                     new(true),
		}))
		Expect(w.Write(endGateFrame(w, keys[0], 10))).To(BeTrue())
		Expect(now.Pending()).To(Equal(1))
		Expect(w.Close()).To(Succeed())
		Expect(now.Pending()).To(BeZero())
	})

	It("Should write and relay frames while the sync of an auto commit holds, "+
		"once the persist interval passes", func(ctx SpecContext) {
		fs, hold := xfs.NewMem(), newSyncHold()
		now := timetestutil.NewClock(time.Now())
		db := openEndGateDB(ctx, syncHoldFS{FS: fs, hold: hold}, now)
		data := db.createStored(ctx, telem.Int64T)
		keys := channel.Keys{channel.Key(data)}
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
			fr := endGateFrame(w, keys[0], first)
			Expect(endGateWithin("the write", func() error {
				authorized, err := w.Write(fr)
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

	It("Should make the samples of an auto commit writer durable before Commit returns",
		func(ctx SpecContext) {
			fsys := MustSucceed(fault.New(fault.Config{}))
			// The persist interval never passes on this clock.
			db := openEndGateDB(ctx, fsys, timetestutil.NewClock(time.Now()))
			first := db.createStored(ctx, telem.Int64T)
			second := db.createStored(ctx, telem.Int64T)
			keys := channel.Keys{channel.Key(first), channel.Key(second)}
			w := DeferClose(db.openSyncing(ctx, "auto", 100, true, keys[:1], keys[1:]))
			for _, key := range keys {
				Expect(w.Write(endGateFrame(w, key, 10))).To(BeTrue())
			}
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			reopened := mustOpenLogDBOnFS(
				ctx, MustSucceed(fsys.Crash(fault.CrashConfig{})),
			)
			for _, key := range keys {
				Expect(reopened.stamps(ctx, uint32(key))).To(HaveLen(3))
			}
		})

	It("Should return the error of its sync from a Commit of an auto commit writer",
		func(ctx SpecContext) {
			fsys := &segmentSyncFaultFS{FS: xfs.NewMem(), failing: &atomic.Bool{}}
			db := openEndGateDB(ctx, fsys, timetestutil.NewClock(time.Now()))
			key := channel.Key(db.createStored(ctx, telem.Int64T))
			w := db.openSyncing(ctx, "auto", 100, true, channel.Keys{key})
			Expect(w.Write(endGateFrame(w, key, 10))).To(BeTrue())
			fsys.failing.Store(true)
			Expect(w.Commit()).Error().To(MatchError(errSegmentSyncFault))
			Expect(w.Close()).To(MatchError(errSegmentSyncFault))
		})

	It("Should return the error of a background sync at the next call of the session "+
		"and at its close", func(ctx SpecContext) {
		fsys := &segmentSyncFaultFS{FS: xfs.NewMem(), failing: &atomic.Bool{}}
		now := timetestutil.NewClock(time.Now())
		db := openEndGateDB(ctx, fsys, now)
		key := channel.Key(db.createStored(ctx, telem.Int64T))
		w := db.openSyncing(ctx, "auto", 100, true, channel.Keys{key})
		fsys.failing.Store(true)
		// The persist interval has not passed, so no sync covers this write yet.
		Expect(w.Write(endGateFrame(w, key, 10))).To(BeTrue())
		now.Advance(2 * time.Second)
		next := 13
		Eventually(ctx, func() error {
			_, err := w.Write(endGateFrame(w, key, next))
			next += 3
			return err
		}).Should(MatchError(errSegmentSyncFault))
		Expect(w.Close()).To(MatchError(errSegmentSyncFault))
	})

	It("Should keep the samples of a session whose key moved to a writer whose sync "+
		"failed", func(ctx SpecContext) {
		fsys := &segmentSyncFaultFS{FS: xfs.NewMem(), failing: &atomic.Bool{}}
		db := openEndGateDB(ctx, fsys, timetestutil.NewClock(time.Now()))
		data := db.createStored(ctx, telem.Int64T)
		keys := channel.Keys{channel.Key(data)}
		// The persist interval has not passed, so no sync covers the holder's samples
		// before the taker takes the key.
		holder := db.openSyncing(ctx, "holder", 100, true, keys)
		Expect(holder.Write(endGateFrame(holder, keys[0], 10))).To(BeTrue())
		taker := db.openSyncing(ctx, "taker", 200, false, keys)
		Expect(taker.Write(endGateFrame(taker, keys[0], 13))).To(BeTrue())
		fsys.failing.Store(true)
		Expect(taker.Commit()).Error().To(MatchError(errSegmentSyncFault))
		fsys.failing.Store(false)
		Expect(holder.Close()).To(Succeed())
		Expect(taker.Close()).To(MatchError(errSegmentSyncFault))
		Expect(db.stamps(ctx, data)).To(Equal([]telem.TimeStamp{
			10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
		}))
	})
})

// openSyncing opens a writer for key on groups from 10 seconds at authority. The writer
// syncs each commit and persists its auto-index each second.
func (db *testDB) openSyncing(
	ctx context.Context,
	key string,
	authority control.Authority,
	auto bool,
	groups ...channel.Keys,
) *writer.Writer {
	GinkgoHelper()
	return MustSucceed(db.svc.Open(ctx, writer.Config{
		ControlSubject:           control.Subject{Key: key, Name: key},
		Keys:                     slices.Concat(groups...),
		TimeGroups:               groups,
		Start:                    10 * telem.SecondTS,
		Mode:                     writer.ModePersistStream,
		Authorities:              []control.Authority{authority},
		EnableAutoCommit:         new(auto),
		AutoIndexPersistInterval: telem.Second,
		Sync:                     new(true),
	}))
}

// endGateFrame returns a frame of w with three samples of key from the second first.
func endGateFrame(w *writer.Writer, key channel.Key, first int) frame.Frame {
	GinkgoHelper()
	return clockedFrame(w, channel.Keys{key}, endGateSeconds(first, 3)...)
}
