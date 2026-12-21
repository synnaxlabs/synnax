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
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Engine storage faults on the pointer log", func() {
	var (
		faults  *syncFaults
		mem     xfs.FS
		db      *cesium.DB
		ran     chan error
		cancel  context.CancelFunc
		idx     cesium.ChannelKey
		idxCh   testutil.Channel
		next    telem.TimeStamp
		handled struct {
			sync.Mutex
			errs, cleared []error
		}
	)
	BeforeEach(func() {
		DeferCleanup(func() { faults, mem, db, ran = nil, nil, nil, nil })
	})
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(syncFaultFS{FS: mem, faults: faults}),
			heldIdentity(mem),
			cesium.WithPointerLog(),
			cesium.WithLogDeleteReserve(log.MinDeleteReserve),
			cesium.WithLogFileSize(8*log.MinDeleteReserve),
			cesium.WithErrorHandler(func(err error) {
				handled.Lock()
				handled.errs = append(handled.errs, err)
				handled.Unlock()
			}),
			cesium.WithClearHandler(func(marker error) {
				handled.Lock()
				handled.cleared = append(handled.cleared, marker)
				handled.Unlock()
			}),
		))
		var runCtx context.Context
		runCtx, cancel = context.WithCancel(context.Background())
		ran = make(chan error, 1)
		go func() { ran <- db.Run(runCtx) }()
	}
	// shut stops Run and closes the DB, and returns the errors of both.
	shut := func(ctx context.Context) error {
		GinkgoHelper()
		cancel()
		var runErr error
		Eventually(ran).Should(Receive(&runErr))
		return xerrors.Join(runErr, db.Close(ctx))
	}
	errs := func() []error {
		handled.Lock()
		defer handled.Unlock()
		return append([]error(nil), handled.errs...)
	}
	cleared := func() []error {
		handled.Lock()
		defer handled.Unlock()
		return append([]error(nil), handled.cleared...)
	}
	BeforeEach(func(ctx SpecContext) {
		faults = &syncFaults{}
		handled.errs, handled.cleared = nil, nil
		mem = xfs.NewMem()
		open(ctx)
		DeferCleanup(func(ctx SpecContext) { Expect(shut(ctx)).To(Succeed()) })
		idx, next = GenerateChannelKey(), telem.SecondTS
		idxCh = testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT}
	})
	// write opens a writer of idx, writes one stamp, commits it when committed is
	// true, then syncs and closes the writer. It returns the errors of the Sync and
	// the Close.
	write := func(ctx context.Context, committed bool) error {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Types:    testutil.Types(idxCh),
			Start:    next,
		}))
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(
			idx,
			telem.NewSeries([]telem.TimeStamp{next}),
		), nil))
		next += telem.SecondTS
		if committed {
			MustSucceed2(w.Commit(ctx, nil))
		}
		return xerrors.Join(w.Sync(ctx), w.Close(ctx))
	}
	// commitUntil commits one stamp of idx at a time, and syncs on SyncDue, until got
	// holds an error that matches want. A log switches only at a frame that passes
	// three quarters of its file once the next file is ready, so a fixed count of
	// commits cannot be sure to switch it.
	commitUntil := func(
		ctx context.Context,
		got func() []error,
		want types.GomegaMatcher,
	) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Types:    testutil.Types(idxCh),
			Start:    next,
		}))
		Eventually(func() []error {
			for range 50 {
				MustSucceed2(w.Write(ctx, telem.UnaryFrame(
					idx,
					telem.NewSeries([]telem.TimeStamp{next}),
				), nil))
				next += telem.SecondTS
				MustSucceed2(w.Commit(ctx, nil))
				select {
				case <-w.SyncDue():
					Expect(w.Sync(ctx)).To(Succeed())
				default:
				}
			}
			return got()
		}).WithTimeout(time.Minute).WithPolling(time.Millisecond).
			Should(ContainElement(want))
		Expect(xerrors.Join(w.Sync(ctx), w.Close(ctx))).To(Succeed())
	}

	syncFails := func(ctx context.Context) {
		GinkgoHelper()
		Expect(write(ctx, true)).To(Succeed())
		faults.logSyncs.Store(true)
		Expect(write(ctx, true)).To(MatchError(errSyncFault))
		faults.logSyncs.Store(false)
	}
	headFails := func(ctx context.Context) {
		GinkgoHelper()
		faults.headSyncs.Store(true)
		commitUntil(ctx, errs, MatchError(ContainSubstring("head of log")))
		faults.headSyncs.Store(false)
	}
	cleanFails := func(ctx context.Context) {
		GinkgoHelper()
		faults.logRemoves.Store(true)
		commitUntil(ctx, errs, MatchError(errRemoveFault))
		faults.logRemoves.Store(false)
	}
	// unlinkFails leaves an open segment with no commit and opens on an image of the
	// files taken before the close, as after a crash. The Restart of that open seals
	// the segment and the state buries it, and the unlink of its file fails once the
	// log covers the Restart.
	unlinkFails := func(ctx context.Context) {
		GinkgoHelper()
		Expect(write(ctx, false)).To(Succeed())
		image := xfs.NewMem()
		Expect(xfs.CopyDir(mem, image, "")).To(Succeed())
		Expect(shut(ctx)).To(Succeed())
		mem = image
		faults.segmentRemoves.Store(true)
		open(ctx)
		commitUntil(ctx, errs, MatchError(ContainSubstring("dead segment")))
		faults.segmentRemoves.Store(false)
	}
	// tailsMissing commits to idx and to a data channel on it, then opens on an image
	// of the files taken before the close of the DB, as after a crash, with the files
	// of both open segments removed. The tail check of that open cannot read either
	// segment, and the open goes on.
	tailsMissing := func(ctx context.Context) {
		GinkgoHelper()
		data := GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: keys,
			Types: testutil.Types(
				idxCh,
				testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			),
			Start: next,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries([]telem.TimeStamp{next}),
			telem.NewSeriesV[int64](1),
		}), nil))
		next += telem.SecondTS
		MustSucceed2(w.Commit(ctx, nil))
		Expect(xerrors.Join(w.Sync(ctx), w.Close(ctx))).To(Succeed())
		image := xfs.NewMem()
		Expect(xfs.CopyDir(mem, image, "")).To(Succeed())
		Expect(shut(ctx)).To(Succeed())
		for _, key := range keys {
			dir := strconv.Itoa(int(key))
			for _, info := range MustSucceed(image.List(dir)) {
				if strings.HasSuffix(info.Name(), ".seg") {
					Expect(image.Remove(dir + "/" + info.Name())).To(Succeed())
				}
			}
		}
		mem = image
		open(ctx)
	}
	orphanFails := func(ctx context.Context) {
		GinkgoHelper()
		Expect(write(ctx, true)).To(Succeed())
		Expect(shut(ctx)).To(Succeed())
		orphan := MustSucceed(mem.Open(
			strconv.Itoa(int(idx))+"/00000000000000ff.seg",
			os.O_CREATE|os.O_RDWR,
		))
		Expect(orphan.Close()).To(Succeed())
		faults.segmentRemoves.Store(true)
		open(ctx)
		Eventually(errs).Should(ContainElement(
			MatchError(ContainSubstring("orphan pass")),
		))
		faults.segmentRemoves.Store(false)
	}

	It("Should hand no refusal of the closed state to the error handler when an entry "+
		"is durable after the state closes", func(ctx SpecContext) {
		Expect(write(ctx, true)).To(Succeed())
		hold := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
		release := sync.OnceFunc(func() { close(hold.release) })
		// Cleanups run last first, so a failed spec releases the sync before it shuts
		// the database.
		DeferCleanup(release)
		hold.armed.Store(true)
		faults.logHold.Store(hold)
		deleted := make(chan error, 1)
		go func() { deleted <- db.Delete([]cesium.ChannelKey{idx}) }()
		Eventually(hold.held).Should(BeClosed())
		cancel()
		Consistently(ran).WithTimeout(50 * time.Millisecond).ShouldNot(Receive())
		release()
		Eventually(deleted).Should(Receive(Succeed()))
		Expect(shut(ctx)).To(Succeed())
		Expect(errs()).To(BeEmpty())
		faults.logHold.Store(nil)
		open(ctx)
		// Run removes the files of the deleted key after the Open.
		Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{idx})).To(Succeed())
		Eventually(db.Keys).ShouldNot(ContainElement(HaveField("Key", idx)))
	})

	It("Should finish a range delete in progress before Run closes the state, so the "+
		"delete succeeds when its Tombstones become durable", func(ctx SpecContext) {
		for range 3 {
			Expect(write(ctx, true)).To(Succeed())
		}
		hold := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
		release := sync.OnceFunc(func() { close(hold.release) })
		// Cleanups run last first, so a failed spec releases the sync before it shuts
		// the database.
		DeferCleanup(release)
		hold.armed.Store(true)
		faults.logHold.Store(hold)
		deleted := make(chan error, 1)
		go func() {
			deleted <- db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{idx},
				nil,
				telem.TimeRange{Start: 2 * telem.SecondTS, End: 3 * telem.SecondTS},
			)
		}()
		Eventually(hold.held).Should(BeClosed())
		// The delete waits for its Tombstones, which wait in the held log sync.
		Consistently(deleted).WithTimeout(50 * time.Millisecond).ShouldNot(Receive())
		cancel()
		Consistently(ran).WithTimeout(50 * time.Millisecond).ShouldNot(Receive())
		release()
		Eventually(deleted).Should(Receive(Succeed()))
		Expect(shut(ctx)).To(Succeed())
		Expect(errs()).To(BeEmpty())
		faults.logHold.Store(nil)
		open(ctx)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
		stamps := make([]telem.TimeStamp, 0, fr.Get(idx).Len())
		for _, s := range fr.Get(idx).Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(stamps).To(Equal([]telem.TimeStamp{telem.SecondTS, 3 * telem.SecondTS}))
	})

	It("Should write the log entries queued when the context of Run ends, and a clean "+
		"mark after them", func(ctx SpecContext) {
		hold := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
		release := sync.OnceFunc(func() { close(hold.release) })
		// Cleanups run last first, so a failed spec releases the sync before it shuts
		// the database.
		DeferCleanup(release)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Types:    testutil.Types(idxCh),
			Start:    next,
		}))
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(
			idx,
			telem.NewSeries([]telem.TimeStamp{next}),
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		hold.armed.Store(true)
		faults.logHold.Store(hold)
		synced := make(chan error, 1)
		go func() { synced <- w.Sync(ctx) }()
		Eventually(hold.held).Should(BeClosed())
		cancel()
		Consistently(ran).WithTimeout(50 * time.Millisecond).ShouldNot(Receive())
		release()
		Eventually(synced).Should(Receive(Succeed()))
		Expect(shut(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
		Expect(errs()).To(BeEmpty())
		Expect(brkView(log.Name(1), brkReadFile(mem, log.Name(1))).clean).To(BeTrue())
		faults.logHold.Store(nil)
		open(ctx)
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
		series := fr.Get(idx).Series
		stamps := make([]telem.TimeStamp, 0, len(series))
		for _, s := range series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(stamps).To(Equal([]telem.TimeStamp{telem.SecondTS}))
	})

	It("Should finish a removal of the files of a deleted channel before Run stops "+
		"the state and the log", func(ctx SpecContext) {
		Expect(write(ctx, true)).To(Succeed())
		hold := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
		release := sync.OnceFunc(func() { close(hold.release) })
		// Cleanups run last first, so a failed spec releases the removal before it
		// shuts the database.
		DeferCleanup(release)
		hold.armed.Store(true)
		faults.channelHold.Store(hold)
		deleted := make(chan error, 1)
		go func() { deleted <- db.Delete([]cesium.ChannelKey{idx}) }()
		Eventually(hold.held).Should(BeClosed())
		cancel()
		Consistently(ran).WithTimeout(50 * time.Millisecond).ShouldNot(Receive())
		release()
		Eventually(deleted).Should(Receive(Succeed()))
		Expect(shut(ctx)).To(Succeed())
		Expect(errs()).ToNot(ContainElement(beMarked(cesium.ErrRemoveFailed)))
		faults.channelHold.Store(nil)
		open(ctx)
		// Run removes the files of the deleted key after the Open.
		Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{idx})).To(Succeed())
		Eventually(db.Keys).ShouldNot(ContainElement(HaveField("Key", idx)))
	})

	It("Should return ErrDBClosed from a Delete after the stop of Run closes the log, "+
		"and delete nothing", func(ctx SpecContext) {
		Expect(write(ctx, true)).To(Succeed())
		cancel()
		Eventually(ran).Should(Receive(Succeed()))
		Expect(db.Delete([]cesium.ChannelKey{idx})).To(MatchError(cesium.ErrDBClosed))
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx)
		Expect(db.Keys()).To(ContainElement(HaveField("Key", idx)))
	})

	It("Should keep writes and reads going after a failed head write, and hand the "+
		"fault to the clear handler only at the next head that commits", func(
		ctx SpecContext,
	) {
		// The heads of cleanFails commit, and only the first one of an open clears.
		cleanFails(ctx)
		Expect(cleared()).To(ConsistOf(beMarked(cesium.ErrCheckpointFailed)))
		later := func() []error { return cleared()[1:] }
		faults.headSyncs.Store(true)
		commitUntil(ctx, errs, beMarked(cesium.ErrCheckpointFailed))
		// No head can commit until the fault goes.
		Expect(later()).To(BeEmpty())
		faults.headSyncs.Store(false)
		Expect(write(ctx, true)).To(Succeed())
		var samples int64
		frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
		for _, s := range frame.Get(idx).Series {
			samples += s.Len()
		}
		Expect(samples).To(Equal(int64(next/telem.SecondTS) - 1))
		commitUntil(ctx, later, beMarked(cesium.ErrCheckpointFailed))
		Expect(later()).To(HaveLen(1))
	})

	DescribeTable("Should hand each storage fault that it survives to the error "+
		"handler", func(
		ctx SpecContext,
		provoke func(context.Context),
		fault types.GomegaMatcher,
		closed types.GomegaMatcher,
	) {
		provoke(ctx)
		Eventually(errs).Should(ContainElement(fault))
		Expect(shut(ctx)).To(closed)
		open(ctx)
	},
		Entry(
			"a failed log sync",
			syncFails,
			SatisfyAll(
				MatchError(cesium.ErrLogSyncFailed),
				MatchError(errSyncFault),
				MatchError(ContainSubstring("no write is durable")),
			),
			MatchError(errSyncFault),
		),
		Entry(
			"a failed head write",
			headFails,
			SatisfyAll(
				MatchError(errSyncFault),
				MatchError(ContainSubstring("failed to write the head of log 2")),
				beMarked(cesium.ErrCheckpointFailed),
				Not(beMarked(cesium.ErrCleanFailed)),
			),
			Succeed(),
		),
		Entry(
			"a failed removal of a log that the switch no longer needs",
			cleanFails,
			SatisfyAll(
				beMarked(cesium.ErrCleanFailed),
				MatchError(errRemoveFault),
				MatchError(ContainSubstring(
					"failed to remove the heads, logs, and parts that log 3 no longer needs",
				)),
				Not(MatchError(ContainSubstring("failed to write the head"))),
				Not(beMarked(cesium.ErrCheckpointFailed)),
			),
			Succeed(),
		),
		Entry(
			"a failed unlink of a dead segment",
			unlinkFails,
			SatisfyAll(
				beMarked(cesium.ErrCleanFailed),
				MatchError(errRemoveFault),
				MatchError(ContainSubstring(
					"failed to unlink the file of a dead segment",
				)),
			),
			Succeed(),
		),
		Entry(
			"open segments that a tail check after a crash cannot read",
			tailsMissing,
			SatisfyAll(
				beMarked(place.ErrCorrupt),
				MatchError(os.ErrNotExist),
				MatchError(MatchRegexp(
					`(?s)(the tail of segment \d+ of channel \d+ fails its check at `+
						`Open: .*segment file \S+ is missing.*){2}`,
				)),
			),
			Succeed(),
		),
		Entry(
			"a failed orphan pass",
			orphanFails,
			SatisfyAll(
				beMarked(cesium.ErrCleanFailed),
				MatchError(errRemoveFault),
				MatchError(ContainSubstring("the orphan pass failed")),
			),
			Succeed(),
		),
	)
})

var _ = Describe("Dead segments on the pointer log, with a failed unlink", func() {
	It("Should hand each fault to the error handler, and try to unlink every dead "+
		"segment", func(ctx SpecContext) {
		var (
			faults  = &syncFaults{}
			other   = GenerateChannelKey()
			idx     = GenerateChannelKey()
			data    = GenerateChannelKey()
			keys    = []cesium.ChannelKey{idx, data}
			handled struct {
				sync.Mutex
				errs []error
			}
			db = MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(syncFaultFS{FS: xfs.NewMem(), faults: faults}),
				cesium.WithPointerLog(),
				cesium.WithLogDeleteReserve(log.MinDeleteReserve),
				cesium.WithLogFileSize(8*log.MinDeleteReserve),
				cesium.WithErrorHandler(func(err error) {
					handled.Lock()
					defer handled.Unlock()
					handled.errs = append(handled.errs, err)
				}),
			))
			runCtx, cancel = context.WithCancel(ctx)
			stop           = GoRun(runCtx, db.Run)
		)
		DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
		DeferCleanup(func() { Expect(stop()).To(Succeed()) })
		DeferCleanup(cancel)
		chTypes := testutil.Types(
			testutil.Channel{Key: other, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		write := func(w *cesium.Writer, frame telem.Frame[cesium.ChannelKey]) {
			GinkgoHelper()
			MustSucceed2(w.Write(ctx, frame, nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		clean := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{other},
			Clock:    other,
			Types:    chTypes,
			Start:    telem.SecondTS,
		}))
		for _, s := range []telem.TimeStamp{1, 2} {
			write(clean, telem.UnaryFrame(other, telem.NewSeriesSecondsTSV(s)))
			Expect(clean.Sync(ctx)).To(Succeed())
		}
		// A failed directory sync discards both new segments of faulted. Once the log
		// covers the discard, which the next commit of clean makes sure of, the
		// executor unlinks them, in one batch or more.
		faulted := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Types:    chTypes,
			Start:    telem.SecondTS,
		}))
		write(faulted, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1),
			telem.NewSeriesV[int64](1),
		}))
		faults.segmentRemoves.Store(true)
		faults.dirs.Store(true)
		Expect(faulted.Sync(ctx)).To(MatchError(errSyncFault))
		faults.dirs.Store(false)
		write(clean, telem.UnaryFrame(other, telem.NewSeriesSecondsTSV(3)))
		Expect(clean.Close(ctx)).To(Succeed())
		unlinkFault := func(key cesium.ChannelKey) types.GomegaMatcher {
			return SatisfyAll(
				beMarked(cesium.ErrCleanFailed),
				MatchError(errRemoveFault),
				MatchError(ContainSubstring(
					"failed to unlink the file of a dead segment",
				)),
				MatchError(ContainSubstring(fmt.Sprintf("of channel %d", key))),
			)
		}
		Eventually(func() []error {
			handled.Lock()
			defer handled.Unlock()
			return append([]error(nil), handled.errs...)
		}).Should(SatisfyAll(
			ContainElement(unlinkFault(idx)),
			ContainElement(unlinkFault(data)),
		))
		faults.segmentRemoves.Store(false)
		Expect(faulted.Close(ctx)).To(MatchError(errSyncFault))
	})
})
