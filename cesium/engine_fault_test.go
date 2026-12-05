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
	"os"
	"strconv"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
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
		next    telem.TimeStamp
		handled struct {
			sync.Mutex
			errs []error
		}
	)
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(syncFaultFS{FS: mem, faults: faults}),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(telem.Size(log.MinFileSize)),
			cesium.WithErrorHandler(func(err error) {
				handled.Lock()
				handled.errs = append(handled.errs, err)
				handled.Unlock()
			}),
		))
		var runCtx context.Context
		runCtx, cancel = context.WithCancel(context.Background())
		ran = make(chan error, 1)
		go func() { ran <- db.Run(runCtx) }()
	}
	// shut stops Run and closes the DB, and returns the errors of both.
	shut := func() error {
		GinkgoHelper()
		cancel()
		var runErr error
		Eventually(ran).Should(Receive(&runErr))
		return xerrors.Join(runErr, db.Close())
	}
	errs := func() []error {
		handled.Lock()
		defer handled.Unlock()
		return append([]error(nil), handled.errs...)
	}
	BeforeEach(func(ctx SpecContext) {
		faults = &syncFaults{}
		handled.errs = nil
		mem = xfs.NewMem()
		open(ctx)
		DeferCleanup(func() { Expect(shut()).To(Succeed()) })
		idx, next = GenerateChannelKey(), telem.SecondTS
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      idx,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
	})
	// write opens a writer of idx, writes one stamp, commits it when committed is
	// true, then syncs and closes the writer. It returns the errors of the Sync and
	// the Close.
	write := func(ctx context.Context, committed bool) error {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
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
		return xerrors.Join(w.Sync(), w.Close())
	}
	// commitUntil commits one stamp of idx at a time until the error handler gets an
	// error that matches fault. A log switches only at a frame that passes three
	// quarters of its file once the next file is ready, so a fixed count of commits
	// cannot be sure to switch it.
	commitUntil := func(ctx context.Context, fault types.GomegaMatcher) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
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
			}
			return errs()
		}).WithTimeout(time.Minute).WithPolling(time.Millisecond).
			Should(ContainElement(fault))
		Expect(xerrors.Join(w.Sync(), w.Close())).To(Succeed())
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
		commitUntil(ctx, MatchError(ContainSubstring("head of log")))
		faults.headSyncs.Store(false)
	}
	cleanFails := func(ctx context.Context) {
		GinkgoHelper()
		faults.logRemoves.Store(true)
		commitUntil(ctx, MatchError(errRemoveFault))
		faults.logRemoves.Store(false)
	}
	// unlinkFails leaves an open segment with no commit, which the next writer of idx
	// seals and the state buries, and fails the unlink of its file once the log covers
	// the seal.
	unlinkFails := func(ctx context.Context) {
		GinkgoHelper()
		Expect(write(ctx, false)).To(Succeed())
		faults.segmentRemoves.Store(true)
		commitUntil(ctx, MatchError(ContainSubstring("dead segment")))
		faults.segmentRemoves.Store(false)
	}
	orphanFails := func(ctx context.Context) {
		GinkgoHelper()
		Expect(write(ctx, true)).To(Succeed())
		Expect(shut()).To(Succeed())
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

	DescribeTable("Should hand each storage fault that it survives to the error "+
		"handler", func(
		ctx SpecContext,
		provoke func(context.Context),
		fault types.GomegaMatcher,
		closed types.GomegaMatcher,
	) {
		provoke(ctx)
		Eventually(errs).Should(ContainElement(fault))
		Expect(shut()).To(closed)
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
			),
			Succeed(),
		),
		Entry(
			"a failed removal of a log that the switch no longer needs",
			cleanFails,
			SatisfyAll(
				MatchError(errRemoveFault),
				MatchError(ContainSubstring(
					"failed to remove the heads and logs that log 3 no longer needs",
				)),
				Not(MatchError(ContainSubstring("failed to write the head"))),
			),
			Succeed(),
		),
		Entry(
			"a failed unlink of a dead segment",
			unlinkFails,
			SatisfyAll(
				MatchError(errRemoveFault),
				MatchError(ContainSubstring(
					"failed to unlink the file of a dead segment",
				)),
			),
			Succeed(),
		),
		Entry(
			"a failed orphan pass",
			orphanFails,
			SatisfyAll(
				MatchError(errRemoveFault),
				MatchError(ContainSubstring("the orphan pass failed")),
			),
			Succeed(),
		),
	)
})
