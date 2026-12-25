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
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	alamostestutil "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var (
	errSyncFault   = xerrors.New("sync fault")
	errRemoveFault = xerrors.New("remove fault")
	errCloseFault  = xerrors.New("close fault")
)

func syncWriter(ctx context.Context, w *cesium.Writer) error { return w.Sync(ctx) }

func closeWriter(ctx context.Context, w *cesium.Writer) error { return w.Close(ctx) }

var _ = Describe("Writer storage faults on the pointer log", func() {
	var (
		faults    syncFaults
		mem       xfs.FS
		db        *cesium.DB
		ran       chan error
		cancel    context.CancelFunc
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
		types     map[cesium.ChannelKey]telem.DataType
		logs      *observer.ObservedLogs
	)
	BeforeEach(
		func() { DeferCleanup(func() { mem, db, ran, logs = nil, nil, nil, nil }) },
	)
	open := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		ins, observed := alamostestutil.ObservedInstrumentation(zapcore.ErrorLevel)
		logs = observed
		db = MustSucceed(cesium.Open(ctx, "", append([]cesium.Option{
			cesium.WithFS(syncFaultFS{FS: mem, faults: &faults}),
			heldIdentity(mem),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithInstrumentation(ins),
		}, opts...)...))
		var runCtx context.Context
		runCtx, cancel = context.WithCancel(context.Background())
		DeferCleanup(cancel)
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
	BeforeEach(func(ctx SpecContext) {
		faults = syncFaults{}
		mem = xfs.NewMem()
		open(ctx)
		DeferCleanup(func(ctx SpecContext) { Expect(shut(ctx)).To(Succeed()) })
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		types = testutil.Types(withIndex(idx, data, telem.Int64T)...)
	})
	// write opens a writer at the first of seconds, writes a sample of each key at each
	// of them, commits, and returns the first error of its write, commit, and Sync. It
	// closes the writer.
	write := func(ctx context.Context, seconds ...telem.TimeStamp) (err error) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, len(seconds))
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			stamps[i], values[i] = s*telem.SecondTS, int64(s)
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    stamps[0],
		}))
		defer func() { err = xerrors.Join(err, w.Close(ctx)) }()
		if _, _, err := w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), nil); err != nil {
			return err
		}
		if _, _, err := w.Commit(ctx, nil); err != nil {
			return err
		}
		return w.Sync(ctx)
	}
	// openTaker opens a writer of data from start on a clock of its own, which inherits
	// the claims of other writers.
	openTaker := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		own := GenerateChannelKey()
		ownTypes := maps.Clone(types)
		ownTypes[own] = telem.TimestampT
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:      ownTypes,
			Channels:   []cesium.ChannelKey{own, data},
			Clock:      own,
			Start:      start * telem.SecondTS,
			Inheriting: true,
		}))
	}
	stored := func(ctx context.Context) []int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		values := make([]int64, 0, fr.Get(data).Len())
		for _, s := range fr.Get(data).Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		return values
	}

	It("Should start a new segment at the open after a session whose segment sync "+
		"failed, and keep only the synced samples", func(ctx SpecContext) {
		Expect(write(ctx, 10, 11, 12)).To(Succeed())
		faults.segmentSyncs.Store(true)
		Expect(write(ctx, 20, 21)).To(MatchError(errSyncFault))
		faults.segmentSyncs.Store(false)
		Expect(write(ctx, 30, 31)).To(Succeed())
		segments := MustSucceed(mem.List(strconv.Itoa(int(data))))
		Expect(lo.CountBy(segments, func(info xfs.FileInfo) bool {
			return strings.HasSuffix(info.Name(), ".seg")
		})).To(Equal(2))
		Expect(stored(ctx)).To(Equal([]int64{10, 11, 12, 30, 31}))
		Expect(shut(ctx)).To(Succeed())
		open(ctx)
		Expect(stored(ctx)).To(Equal([]int64{10, 11, 12, 30, 31}))
	})

	DescribeTable("Should finish a sync in progress before Run closes the log, so the "+
		"Seals of its failure reach the log and the next open starts a new segment",
		func(
			ctx SpecContext,
			finish func(context.Context, *cesium.Writer) error,
		) {
			Expect(write(ctx, 10, 11, 12)).To(Succeed())
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: keys,
				Clock:    idx,
				Start:    20 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(20, 21),
				telem.NewSeriesV[int64](20, 21),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			hold := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
			release := sync.OnceFunc(func() { close(hold.release) })
			// Cleanups run last first, so a failed spec releases the sync before it
			// shuts the database.
			DeferCleanup(release)
			hold.armed.Store(true)
			faults.segmentHold.Store(hold)
			faults.segmentSyncs.Store(true)
			synced := make(chan error, 1)
			go func() { synced <- finish(ctx, w) }()
			Eventually(hold.held).Should(BeClosed())
			cancel()
			Consistently(ran).WithTimeout(100 * time.Millisecond).ShouldNot(Receive())
			release()
			Eventually(synced).Should(Receive(MatchError(errSyncFault)))
			Expect(shut(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(MatchError(errSyncFault))
			faults.segmentHold.Store(nil)
			faults.segmentSyncs.Store(false)
			open(ctx)
			Expect(write(ctx, 30, 31)).To(Succeed())
			segments := MustSucceed(mem.List(strconv.Itoa(int(data))))
			Expect(lo.CountBy(segments, func(info xfs.FileInfo) bool {
				return strings.HasSuffix(info.Name(), ".seg")
			})).To(Equal(2))
			Expect(stored(ctx)).To(Equal([]int64{10, 11, 12, 30, 31}))
		},
		Entry("a Sync", func(ctx context.Context, w *cesium.Writer) error {
			return w.Sync(ctx)
		}),
		Entry("a writer Close", func(ctx context.Context, w *cesium.Writer) error {
			return w.Close(ctx)
		}),
	)

	// seconds returns a frame with a sample of each key at each of seconds.
	seconds := func(from ...telem.TimeStamp) telem.Frame[cesium.ChannelKey] {
		stamps := make([]telem.TimeStamp, len(from))
		values := make([]int64, len(from))
		for i, s := range from {
			stamps[i], values[i] = s*telem.SecondTS, int64(s)
		}
		return telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		})
	}
	openAt := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    start * telem.SecondTS,
		}))
	}

	It(
		"Should finish a Sync of a full segment before Run closes the log, so the Seals "+
			"of the roll reach the log",
		func(ctx SpecContext) {
			Expect(shut(ctx)).To(Succeed())
			open(ctx, cesium.WithFileSizeCap(32*telem.Byte))
			w := openAt(ctx, 10)
			MustSucceed2(w.Write(ctx, seconds(10, 11, 12, 13), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.SyncDue()).To(Receive())
			hold := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
			release := sync.OnceFunc(func() { close(hold.release) })
			DeferCleanup(release)
			hold.armed.Store(true)
			faults.segmentHold.Store(hold)
			synced := make(chan error, 1)
			go func() { synced <- w.Sync(ctx) }()
			Eventually(hold.held).Should(BeClosed())
			cancel()
			Consistently(ran).WithTimeout(100 * time.Millisecond).ShouldNot(Receive())
			release()
			Eventually(synced).Should(Receive(Succeed()))
			Expect(shut(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
			faults.segmentHold.Store(nil)
			open(ctx)
			Expect(stored(ctx)).To(Equal([]int64{10, 11, 12, 13}))
		},
	)

	// commitUntilDue commits samples samples of each key a second apart from second 1,
	// with one Commit for each samples, until SyncDue of w fires. It returns the values
	// that it committed.
	commitUntilDue := func(ctx context.Context, w *cesium.Writer, samples int) []int64 {
		GinkgoHelper()
		var want []int64
		for i := range 100_000 {
			from := make([]telem.TimeStamp, samples)
			for j := range from {
				from[j] = telem.TimeStamp(i*samples + j + 1)
				want = append(want, int64(from[j]))
			}
			MustSucceed2(w.Write(ctx, seconds(from...), nil))
			MustSucceed2(w.Commit(ctx, nil))
			select {
			case <-w.SyncDue():
				return want
			default:
			}
		}
		Fail("SyncDue did not fire")
		return nil
	}

	DescribeTable("Should commit with no file sync, and fire SyncDue, when the commit",
		func(ctx SpecContext, samples int, opts ...cesium.Option) {
			Expect(shut(ctx)).To(Succeed())
			open(ctx, opts...)
			w := openAt(ctx, 1)
			faults.segmentSyncs.Store(true)
			want := commitUntilDue(ctx, w, samples)
			faults.segmentSyncs.Store(false)
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(stored(ctx)).To(Equal(want))
		},
		Entry("fills a segment", 4, cesium.WithFileSizeCap(32*telem.Byte)),
		Entry(
			"fills a log entry",
			1,
			cesium.WithLogDeleteReserve(log.MinDeleteReserve),
		),
	)

	It("Should let a Write and a Commit of the writer return while its Sync waits for "+
		"a segment sync", func(ctx SpecContext) {
		w := openAt(ctx, 10)
		MustSucceed2(w.Write(ctx, seconds(10, 11), nil))
		MustSucceed2(w.Commit(ctx, nil))
		hold := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
		release := sync.OnceFunc(func() { close(hold.release) })
		DeferCleanup(release)
		hold.armed.Store(true)
		faults.segmentHold.Store(hold)
		synced := make(chan error, 1)
		go func() { synced <- w.Sync(ctx) }()
		Eventually(hold.held).Should(BeClosed())
		committed := make(chan error, 1)
		go func() {
			_, _, err := w.Write(ctx, seconds(12, 13), nil)
			if err == nil {
				_, _, err = w.Commit(ctx, nil)
			}
			committed <- err
		}()
		Eventually(committed).Should(Receive(Succeed()))
		Expect(synced).ToNot(Receive())
		release()
		Eventually(synced).Should(Receive(Succeed()))
		faults.segmentHold.Store(nil)
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		Expect(stored(ctx)).To(Equal([]int64{10, 11, 12, 13}))
	})

	// holdSync starts a Sync of w and returns once its segment sync is held, with the
	// release of the hold and the answer of the Sync.
	holdSync := func(ctx context.Context, w *cesium.Writer) (func(), <-chan error) {
		GinkgoHelper()
		hold := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
		release := sync.OnceFunc(func() { close(hold.release) })
		DeferCleanup(func() {
			release()
			faults.segmentHold.Store(nil)
		})
		hold.armed.Store(true)
		faults.segmentHold.Store(hold)
		synced := make(chan error, 1)
		go func() { synced <- w.Sync(ctx) }()
		Eventually(hold.held).Should(BeClosed())
		return release, synced
	}

	DescribeTable(
		"Should fail a sync that waited for a Sync whose segment sync failed, "+
			"since that Sync took back the samples it was to make durable",
		func(
			ctx SpecContext,
			call func(context.Context, *cesium.Writer, *cesium.Writer) error,
		) {
			Expect(shut(ctx)).To(Succeed())
			open(ctx, cesium.WithFileSizeCap(32*telem.Byte))
			w := openAt(ctx, 10)
			MustSucceed2(w.Write(ctx, seconds(10, 11, 12, 13), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.SyncDue()).To(Receive())
			next := openTaker(ctx, 14)
			release, synced := holdSync(ctx, w)
			// The sealed segment is the only work, so the waiting sync has nothing of
			// its own to sync after the first Sync lands.
			waited := make(chan error, 1)
			go func() { waited <- call(ctx, w, next) }()
			Consistently(waited).WithTimeout(100 * time.Millisecond).
				ShouldNot(Receive())
			faults.segmentSyncs.Store(true)
			release()
			Eventually(synced).Should(Receive(MatchError(errSyncFault)))
			Eventually(waited).Should(Receive(MatchError(errSyncFault)))
			faults.segmentSyncs.Store(false)
			Expect(stored(ctx)).To(BeEmpty())
			Expect(w.Close(ctx)).To(MatchError(errSyncFault))
			Expect(next.Close(ctx)).To(Succeed())
		},
		Entry("a Sync", func(ctx context.Context, w, _ *cesium.Writer) error {
			return w.Sync(ctx)
		}),
		Entry("a SyncClock", func(ctx context.Context, w, _ *cesium.Writer) error {
			return w.SyncClock(ctx, idx)
		}),
		Entry("a writer Close", func(ctx context.Context, w, _ *cesium.Writer) error {
			return w.Close(ctx)
		}),
		Entry("a Takeover, which it refuses", func(
			ctx context.Context,
			w, next *cesium.Writer,
		) error {
			err := db.Takeover(ctx, w, next, keys[1])
			if !xerrors.Is(err, cesium.ErrTakeoverRefused) {
				// Only the text of err goes in, so the match fails.
				text := "no error"
				if err != nil {
					text = err.Error()
				}
				return xerrors.Newf("the Takeover was not refused: %s", text)
			}
			return err
		}),
	)

	It("Should fail a Sync that waits for stamps when a Close beside it takes back "+
		"the commits that the Sync was to make durable", func(ctx SpecContext) {
		src := GenerateChannelKey()
		types[src] = telem.Int64T
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, src},
			Start:    10 * telem.SecondTS,
			Bounded:  true,
		}))
		MustSucceed2(clock.Write(
			ctx,
			telem.MultiFrame([]cesium.ChannelKey{idx, src}, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV[int64](10, 11),
			}),
			nil,
		))
		MustSucceed2(clock.Commit(ctx, nil))
		entered, resume := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types: types,
			Groups: []cesium.Group{{
				TimeOf: src,
				Keys:   []cesium.ChannelKey{data},
				// The first call holds the Sync with the writer free. The Close then
				// finds the stamps still not durable.
				SyncClock: func(ctx context.Context) error {
					if calls.Add(1) == 1 {
						close(entered)
						select {
						case <-resume:
						case <-ctx.Done():
						}
					}
					return nil
				},
			}},
			Start:   10 * telem.SecondTS,
			Bounded: true,
		}))
		MustSucceed2(w.Write(
			ctx,
			telem.MultiFrame([]cesium.ChannelKey{idx, data}, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV[int64](10, 11),
			}),
			nil,
		))
		MustSucceed2(w.Commit(ctx, nil))
		synced := make(chan error, 1)
		go func() { synced <- w.Sync(ctx) }()
		Eventually(entered).Should(BeClosed())
		closeErr := w.Close(ctx)
		Expect(closeErr).To(MatchError(ContainSubstring("not durable")))
		close(resume)
		Expect(clock.Sync(ctx)).To(Succeed())
		Eventually(synced).Should(Receive(MatchError(closeErr)))
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(stored(ctx)).To(BeEmpty())
	})

	It("Should fail a Sync that waits for stamps when a Takeover beside it takes back "+
		"the commits that the Sync was to make durable", func(ctx SpecContext) {
		other := GenerateChannelKey()
		types[other] = telem.Int64T
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    10 * telem.SecondTS,
			Bounded:  true,
		}))
		entered, resume := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Clock:    idx,
			Channels: []cesium.ChannelKey{data, other},
			// The first call holds the Sync with the writer free, until the stamps are
			// durable and the Takeover has failed.
			SyncClock: func(ctx context.Context) error {
				if calls.Add(1) == 1 {
					close(entered)
					select {
					case <-resume:
					case <-ctx.Done():
					}
				}
				return nil
			},
			Start: 10 * telem.SecondTS,
		}))
		next := openTaker(ctx, 12)
		MustSucceed2(clock.Write(
			ctx,
			telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(10, 11)),
			nil,
		))
		MustSucceed2(clock.Commit(ctx, nil))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{data, other},
			[]telem.Series{
				telem.NewSeriesV[int64](10, 11),
				telem.NewSeriesV[int64](10, 11),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		synced := make(chan error, 1)
		go func() { synced <- w.Sync(ctx) }()
		Eventually(entered).Should(BeClosed())
		Expect(clock.Sync(ctx)).To(Succeed())
		faults.segmentSyncs.Store(true)
		Expect(db.Takeover(ctx, w, next, data)).To(SatisfyAll(
			Satisfy(func(err error) bool {
				return xerrors.Is(err, cesium.ErrTakeoverRefused)
			}),
			MatchError(errSyncFault),
		))
		faults.segmentSyncs.Store(false)
		close(resume)
		Eventually(synced).Should(Receive(MatchError(errSyncFault)))
		Expect(w.Close(ctx)).To(MatchError(errSyncFault))
		Expect(next.Close(ctx)).To(Succeed())
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(stored(ctx)).To(BeEmpty())
	})

	DescribeTable("Should wait for a Sync whose file syncs run with the writer free, "+
		"then go on",
		func(
			ctx SpecContext,
			call func(context.Context, *cesium.Writer, *cesium.Writer) error,
		) {
			w := openAt(ctx, 10)
			MustSucceed2(w.Write(ctx, seconds(10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			next := openTaker(ctx, 11)
			release, synced := holdSync(ctx, w)
			called := make(chan error, 1)
			go func() { called <- call(ctx, w, next) }()
			Consistently(called).WithTimeout(100 * time.Millisecond).
				ShouldNot(Receive())
			release()
			Eventually(synced).Should(Receive(Succeed()))
			Eventually(called).Should(Receive(Succeed()))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(next.Close(ctx)).To(Succeed())
			Expect(stored(ctx)).To(Equal([]int64{10, 11}))
		},
		Entry("a Takeover", func(
			ctx context.Context,
			w, next *cesium.Writer,
		) error {
			return db.Takeover(ctx, w, next, keys[1])
		}),
		Entry("a writer Close", func(
			ctx context.Context,
			w, _ *cesium.Writer,
		) error {
			return w.Close(ctx)
		}),
	)

	It(
		"Should take back the commits of a full segment whose Seal a failed Sync did not "+
			"log, and report them in one error",
		func(ctx SpecContext) {
			Expect(shut(ctx)).To(Succeed())
			var (
				mu      sync.Mutex
				reports []error
			)
			taken := func() []error {
				mu.Lock()
				defer mu.Unlock()
				return lo.Filter(reports, func(err error, _ int) bool {
					return xerrors.Is(err, cesium.ErrSamplesTakenBack)
				})
			}
			open(
				ctx,
				cesium.WithFileSizeCap(32*telem.Byte),
				cesium.WithErrorHandler(func(err error) {
					mu.Lock()
					defer mu.Unlock()
					reports = append(reports, err)
				}),
			)
			w := openAt(ctx, 10)
			MustSucceed2(w.Write(ctx, seconds(10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			faults.segmentSyncs.Store(true)
			MustSucceed2(w.Write(ctx, seconds(12, 13, 14, 15), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.SyncDue()).To(Receive())
			MustSucceed2(w.Write(ctx, seconds(16), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(stored(ctx)).To(Equal([]int64{10, 11, 12, 13, 14, 15, 16}))
			Expect(w.Sync(ctx)).To(MatchError(errSyncFault))
			Expect(stored(ctx)).To(Equal([]int64{10, 11}))
			Expect(taken()).To(HaveLen(1))
			report := taken()[0]
			Expect(report).To(MatchError(errSyncFault))
			// A span per segment: the full one past its durable 11s, and the open one.
			span := func(start, end telem.TimeStamp) string {
				return fmt.Sprintf("took back the samples from %s to %s", start, end)
			}
			for _, sp := range []string{
				span(11*telem.SecondTS+1, 15*telem.SecondTS+1),
				span(16*telem.SecondTS, 16*telem.SecondTS+1),
			} {
				Expect(strings.Count(report.Error(), sp)).To(Equal(len(keys)))
			}
			for _, key := range keys {
				Expect(
					report.Error(),
				).To(ContainSubstring(fmt.Sprintf("channel <%d>", key)))
			}
			Expect(w.Close(ctx)).To(MatchError(errSyncFault))
			faults.segmentSyncs.Store(false)
			Expect(shut(ctx)).To(Succeed())
			open(ctx, cesium.WithFileSizeCap(32*telem.Byte))
			Expect(stored(ctx)).To(Equal([]int64{10, 11}))
			Expect(write(ctx, 30, 31)).To(Succeed())
			Expect(stored(ctx)).To(Equal([]int64{10, 11, 30, 31}))
		},
	)

	It(
		"Should refuse the takeover of a channel when the sync of the writer fails, and "+
			"let the next writer claim it after the close",
		func(ctx SpecContext) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV[int64](10, 11),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			next := openTaker(ctx, 11)
			faults.segmentSyncs.Store(true)
			Expect(db.Takeover(ctx, w, next, keys[1])).Error().To(SatisfyAll(
				MatchError(errSyncFault),
				beMarked(cesium.ErrTakeoverRefused),
			))
			faults.segmentSyncs.Store(false)
			Expect(w.Close(ctx)).To(MatchError(errSyncFault))
			MustSucceed2(next.Write(
				ctx,
				telem.MultiFrame(
					[]cesium.ChannelKey{next.Clocks()[0], keys[1]},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(11),
						telem.NewSeriesV[int64](11),
					},
				),
				nil,
			))
			Expect(next.Close(ctx)).To(Succeed())
		},
	)

	It("Should keep running after a failed directory sync of a new segment, and sync "+
		"the directory at the next segment", func(ctx SpecContext) {
		faults.dirs.Store(true)
		Expect(write(ctx, 10, 11, 12)).To(MatchError(errSyncFault))
		Consistently(ran).ShouldNot(Receive())
		faults.dirs.Store(false)
		before := faults.synced.Load()
		Expect(write(ctx, 20, 21)).To(Succeed())
		Expect(faults.synced.Load()).To(BeNumerically(">", before))
		Consistently(ran).ShouldNot(Receive())
		Expect(stored(ctx)).To(Equal([]int64{20, 21}))
	})

	Context("On a disk that loses power after a session found no room for its samples",
		func() {
			var disk *fault.FS
			BeforeEach(func() {
				DeferCleanup(func() { disk = nil })
			})
			BeforeEach(func(ctx SpecContext) {
				Expect(shut(ctx)).To(Succeed())
				disk = MustSucceed(fault.New(fault.Config{}))
				mem = disk
				open(ctx)
			})
			// losePower opens the database on what the disk holds after a power loss.
			losePower := func(ctx context.Context) {
				GinkgoHelper()
				image := MustSucceed(disk.Crash(fault.CrashConfig{}))
				Expect(shut(ctx)).To(Succeed())
				mem = image
				open(ctx)
			}
			// segments returns the number of segment files of the clock on the disk.
			segments := func() int {
				GinkgoHelper()
				infos := MustSucceed(disk.List(strconv.Itoa(int(idx))))
				return lo.CountBy(infos, func(info xfs.FileInfo) bool {
					return strings.HasSuffix(info.Name(), ".seg")
				})
			}

			It("Should keep the synced samples of the next session, which takes over "+
				"the empty segment", func(ctx SpecContext) {
				faults.segmentsFull.Store(true)
				Expect(write(ctx, 10, 11)).To(MatchError(syscall.ENOSPC))
				faults.segmentsFull.Store(false)
				Expect(write(ctx, 20, 21)).To(Succeed())
				Expect(segments()).To(Equal(1))
				losePower(ctx)
				Expect(stored(ctx)).To(Equal([]int64{20, 21}))
			})

			It("Should drop the empty segment when the sync of its directory fails",
				func(ctx SpecContext) {
					faults.segmentsFull.Store(true)
					faults.dirs.Store(true)
					Expect(write(ctx, 10, 11)).To(SatisfyAll(
						MatchError(syscall.ENOSPC),
						MatchError(errSyncFault),
					))
					faults.segmentsFull.Store(false)
					faults.dirs.Store(false)
					Eventually(segments).Should(BeZero())
					Expect(write(ctx, 20, 21)).To(Succeed())
					losePower(ctx)
					Expect(stored(ctx)).To(Equal([]int64{20, 21}))
				})
		})

	DescribeTable("Should keep running after a failed log sync, fail every later Sync "+
		"until a restart, and replay or drop the failed frame at the restart", func(
		ctx SpecContext,
		lost bool,
		want []int64,
	) {
		Expect(write(ctx, 10, 11, 12)).To(Succeed())
		faults.logSyncs.Store(true)
		faults.lose.Store(lost)
		Expect(write(ctx, 20, 21)).To(MatchError(errSyncFault))
		Consistently(ran).ShouldNot(Receive())
		faults.logSyncs.Store(false)
		Expect(write(ctx, 30, 31)).To(SatisfyAll(
			MatchError(errSyncFault),
			MatchError(cesium.ErrLogSyncFailed),
		))
		Consistently(ran).ShouldNot(Receive())
		Expect(shut(ctx)).To(MatchError(errSyncFault))
		open(ctx)
		Expect(stored(ctx)).To(Equal(want))
		segments := func() int {
			GinkgoHelper()
			infos := MustSucceed(mem.List(strconv.Itoa(int(data))))
			return len(lo.Filter(infos, func(info xfs.FileInfo, _ int) bool {
				return strings.HasSuffix(info.Name(), ".seg")
			}))
		}
		// The session at 20 wrote into the open segment of the session at 10.
		Eventually(segments).Should(Equal(1))
		Expect(write(ctx, 40, 41)).To(Succeed())
		Expect(stored(ctx)).To(Equal(append(want, 40, 41)))
	},
		Entry("that the disk holds", false, []int64{10, 11, 12, 20, 21}),
		Entry("that the disk lost", true, []int64{10, 11, 12}),
	)

	// reported counts the errors of the error handler that hold text.
	reported := func(text string) int {
		return logs.Filter(func(e observer.LoggedEntry) bool {
			return strings.Contains(fmt.Sprint(e.ContextMap()["error"]), text)
		}).Len()
	}
	failedSyncs := func() int { return reported("the log failed a sync") }

	It("Should log a failed log sync once, and a full log disk not at all", func(
		ctx SpecContext,
	) {
		Expect(write(ctx, 10, 11, 12)).To(Succeed())
		faults.logFull.Store(true)
		Expect(write(ctx, 20, 21)).To(MatchError(syscall.ENOSPC))
		faults.logFull.Store(false)
		Expect(failedSyncs()).To(BeZero())
		faults.logSyncs.Store(true)
		Expect(write(ctx, 30, 31)).To(MatchError(errSyncFault))
		Expect(write(ctx, 40, 41)).To(MatchError(errSyncFault))
		Expect(failedSyncs()).To(Equal(1))
		faults.logSyncs.Store(false)
		Expect(shut(ctx)).To(MatchError(errSyncFault))
		open(ctx)
	})

	It("Should log a failed sync of an idle log mark once, before the next write",
		func(ctx SpecContext) {
			// A Commit logs nothing, so the idle mark is the one after the entry of
			// OpenWriter, which the owner may write before OpenWriter returns.
			faults.markSyncs.Store(true)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: keys,
				Clock:    idx,
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries([]telem.TimeStamp{10 * telem.SecondTS}),
				telem.NewSeries([]int64{10}),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Eventually(failedSyncs).Should(Equal(1))
			Expect(w.Close(ctx)).To(MatchError(errSyncFault))
			faults.markSyncs.Store(false)
			Expect(failedSyncs()).To(Equal(1))
			Expect(shut(ctx)).To(MatchError(errSyncFault))
			open(ctx)
		})

	It("Should not log a failed sync of the mark of Close, which Close returns",
		func(ctx SpecContext) {
			Expect(write(ctx, 10, 11)).To(Succeed())
			Expect(shut(ctx)).To(Succeed())
			open(ctx)
			faults.markSyncs.Store(true)
			Expect(shut(ctx)).To(MatchError(errSyncFault))
			faults.markSyncs.Store(false)
			Expect(failedSyncs()).To(BeZero())
			open(ctx)
		})

	It("Should log a failed sync of the header of the next log at a switch once",
		func(ctx SpecContext) {
			faults.headerSyncs.Store(true)
			var err error
			for s := telem.TimeStamp(10); err == nil && s < 100_000; s += 10 {
				err = write(ctx, s, s+1)
			}
			Expect(err).To(SatisfyAll(
				MatchError(errSyncFault),
				MatchError(cesium.ErrLogSyncFailed),
			))
			Expect(faults.headerSyncs.Load()).To(BeFalse())
			Expect(write(ctx, 200_000, 200_001)).To(MatchError(errSyncFault))
			Expect(failedSyncs()).To(Equal(1))
			Expect(shut(ctx)).To(MatchError(errSyncFault))
			open(ctx)
		})

	It("Should log a failed close of the old log at a switch once", func(
		ctx SpecContext,
	) {
		faults.logCloses.Store(true)
		var err error
		for s := telem.TimeStamp(10); err == nil && s < 100_000; s += 10 {
			err = write(ctx, s, s+1)
		}
		Expect(err).To(MatchError(errCloseFault))
		Expect(faults.logCloses.Load()).To(BeFalse())
		Expect(write(ctx, 200_000, 200_001)).To(MatchError(errCloseFault))
		Expect(reported("the log failed, and no write is durable")).To(Equal(1))
		Expect(failedSyncs()).To(BeZero())
		Expect(shut(ctx)).To(MatchError(errCloseFault))
		open(ctx)
	})

	DescribeTable("Should fail only the write that a full disk refuses, and write "+
		"again with no restart once space frees", func(
		ctx SpecContext,
		full *atomic.Bool,
	) {
		Expect(write(ctx, 10, 11, 12)).To(Succeed())
		full.Store(true)
		Expect(write(ctx, 20, 21)).To(MatchError(syscall.ENOSPC))
		Consistently(ran).ShouldNot(Receive())
		full.Store(false)
		Expect(write(ctx, 30, 31)).To(Succeed())
		Consistently(ran).ShouldNot(Receive())
		Expect(stored(ctx)).To(Equal([]int64{10, 11, 12, 30, 31}))
	},
		Entry("on a segment", &faults.segmentsFull),
		Entry("on the log", &faults.logFull),
	)

	DescribeTable("Should report the samples that a failed sync takes out of view "+
		"to history, and mark the error that it returns", func(
		ctx SpecContext,
		fault *atomic.Bool,
		err error,
		restart bool,
	) {
		Expect(write(ctx, 10, 11, 12)).To(Succeed())
		var changes []cesium.HistoryChange
		DeferCleanup(db.OnHistoryChange(
			func(_ context.Context, c cesium.HistoryChange) {
				changes = append(changes, c)
			},
		))
		fault.Store(true)
		Expect(write(ctx, 20, 21)).To(SatisfyAll(
			MatchError(err),
			beMarked(cesium.ErrSamplesTakenBack),
		))
		fault.Store(false)
		tr := (20 * telem.SecondTS).Range(21*telem.SecondTS + 1)
		Expect(changes).To(ConsistOf(
			cesium.HistoryChange{Key: idx, TimeRange: tr},
			cesium.HistoryChange{Key: data, TimeRange: tr},
		))
		Expect(stored(ctx)).To(Equal([]int64{10, 11, 12}))
		if restart {
			Expect(shut(ctx)).To(MatchError(errSyncFault))
			open(ctx)
		}
	},
		Entry("of a segment", &faults.segmentSyncs, errSyncFault, false),
		Entry("of the log", &faults.logSyncs, errSyncFault, true),
		Entry("that a full log disk refuses", &faults.logFull, syscall.ENOSPC, false),
	)

	DescribeTable(
		"Should fail without a call of SyncClock once the clock took back the "+
			"stamps of its commits",
		func(
			ctx SpecContext,
			take bool,
			call func(ctx context.Context, w *cesium.Writer) error,
		) {
			openOn := func(
				key cesium.ChannelKey,
				syncClock func(context.Context) error,
			) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:     types,
					Clock:     idx,
					Channels:  []cesium.ChannelKey{key},
					SyncClock: syncClock,
					Start:     10 * telem.SecondTS,
					Bounded:   true,
				}))
			}
			calls := 0
			clock := openOn(idx, nil)
			w := openOn(data, func(context.Context) error {
				calls++
				return nil
			})
			MustSucceed2(clock.Write(
				ctx,
				telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(10, 11)),
				nil,
			))
			MustSucceed2(clock.Commit(ctx, nil))
			MustSucceed2(w.Write(
				ctx,
				telem.UnaryFrame(data, telem.NewSeriesV[int64](10, 11)),
				nil,
			))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(stored(ctx)).To(Equal([]int64{10, 11}))
			faults.segmentSyncs.Store(true)
			Expect(clock.Close(ctx)).To(MatchError(errSyncFault))
			faults.segmentSyncs.Store(false)
			Expect(stored(ctx)).To(BeEmpty())
			if take {
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(12),
					telem.NewSeriesV[int64](12),
				}), nil))
			}
			tookBack := SatisfyAll(
				MatchError(index.ErrDiscontinuous),
				MatchError(ContainSubstring("clock %d took back the stamps", idx)),
			)
			Expect(call(ctx, w)).To(tookBack)
			Expect(w.Close(ctx)).To(tookBack)
			Expect(calls).To(BeZero())
			Expect(stored(ctx)).To(BeEmpty())
		},
		Entry("in Sync", false, syncWriter),
		Entry("in Close", false, closeWriter),
		Entry("in Sync, after it took the clock", true, syncWriter),
		Entry("in Close, after it took the clock", true, closeWriter),
	)

	It("Should fail the commit of samples whose stamps the clock took back after the "+
		"write, and store none of them", func(ctx SpecContext) {
		src := GenerateChannelKey()
		types[src] = telem.Int64T
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, src},
			Start:    10 * telem.SecondTS,
		}))
		mustWrite(ctx, clock, telem.MultiFrame(
			[]cesium.ChannelKey{idx, src},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11), telem.NewSeriesV[int64](10, 11),
			},
		))
		MustSucceed2(clock.Commit(ctx, nil))
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  types,
			Groups: []cesium.Group{{TimeOf: src, Keys: []cesium.ChannelKey{data}}},
			Start:  10 * telem.SecondTS,
		}))
		mustWrite(ctx, w, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11), telem.NewSeriesV[int64](10, 11),
		}))
		faults.segmentSyncs.Store(true)
		Expect(clock.Close(ctx)).To(MatchError(errSyncFault))
		faults.segmentSyncs.Store(false)
		gone := SatisfyAll(
			MatchError(index.ErrDiscontinuous),
			MatchError(ContainSubstring("channel <%d>", data)),
		)
		Expect(w.Commit(ctx, nil)).Error().To(gone)
		Expect(w.Close(ctx)).To(gone)
		Expect(stored(ctx)).To(BeEmpty())
	})

	It("Should sync the groups after one whose sync fails, and call no SyncClock for "+
		"stamps that their clock took back", func(ctx SpecContext) {
		idx2, data2 := GenerateChannelKey(), GenerateChannelKey()
		src, src2 := GenerateChannelKey(), GenerateChannelKey()
		types[idx2], types[data2] = telem.TimestampT, telem.Int64T
		types[src], types[src2] = telem.Int64T, telem.Int64T
		// stamp commits a sample of source at 10 seconds on clock.
		stamp := func(clock, source cesium.ChannelKey) *cesium.Writer {
			GinkgoHelper()
			keys := []cesium.ChannelKey{clock, source}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Clock:    clock,
				Channels: keys,
				Start:    10 * telem.SecondTS,
			}))
			mustWrite(ctx, w, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10), telem.NewSeriesV[int64](10),
			}))
			MustSucceed2(w.Commit(ctx, nil))
			return w
		}
		clock, clock2 := stamp(idx, src), stamp(idx2, src2)
		tookBackCalls, synced := 0, 0
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types: types,
			Groups: []cesium.Group{
				{
					TimeOf: src,
					Keys:   []cesium.ChannelKey{data},
					SyncClock: func(context.Context) error {
						tookBackCalls++
						return nil
					},
				},
				{
					TimeOf: src2,
					Keys:   []cesium.ChannelKey{data2},
					SyncClock: func(ctx context.Context) error {
						synced++
						return clock2.Sync(ctx)
					},
				},
			},
			Start: 10 * telem.SecondTS,
		}))
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data, idx2, data2},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10), telem.NewSeriesV[int64](1),
				telem.NewSeriesSecondsTSV(10), telem.NewSeriesV[int64](2),
			},
		))
		MustSucceed2(w.Commit(ctx, nil))
		faults.segmentSyncs.Store(true)
		Expect(clock.Close(ctx)).To(MatchError(errSyncFault))
		faults.segmentSyncs.Store(false)
		tookBack := MatchError(
			ContainSubstring("clock %d took back the stamps", idx),
		)
		Expect(w.Sync(ctx)).To(tookBack)
		Expect(tookBackCalls).To(BeZero())
		Expect(synced).To(Equal(1))
		Expect(w.Close(ctx)).To(tookBack)
		Expect(clock2.Close(ctx)).To(Succeed())
		Expect(stored(ctx)).To(BeEmpty())
		Expect(DataOf(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data2)).Get(data2))).
			To(Equal(telem.NewSeriesV[int64](2).Data))
	})

	It("Should report to history the data of another writer that a failed sync of "+
		"its clock takes out of view, once", func(ctx SpecContext) {
		var changes []cesium.HistoryChange
		DeferCleanup(db.OnHistoryChange(
			func(_ context.Context, c cesium.HistoryChange) {
				changes = append(changes, c)
			},
		))
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: []cesium.ChannelKey{idx},
			Clock:    idx,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(clock.Write(
			ctx,
			telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(10)),
			nil,
		))
		MustSucceed2(clock.Commit(ctx, nil))
		values := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: []cesium.ChannelKey{data},
			Clock:    idx,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(values.Write(
			ctx,
			telem.UnaryFrame(data, telem.NewSeriesV[int64](10)),
			nil,
		))
		MustSucceed2(values.Commit(ctx, nil))
		faults.segmentSyncs.Store(true)
		Expect(clock.Sync(ctx)).To(MatchError(errSyncFault))
		faults.segmentSyncs.Store(false)
		tr := (10 * telem.SecondTS).Range(10*telem.SecondTS + 1)
		Expect(changes).To(ConsistOf(
			cesium.HistoryChange{Key: idx, TimeRange: tr},
			cesium.HistoryChange{Key: data, TimeRange: tr},
		))
		Expect(values.Sync(ctx)).To(MatchError(
			ContainSubstring("took back the stamps"),
		))
		Expect(stored(ctx)).To(BeEmpty())
		Expect(
			values.Close(ctx),
		).To(MatchError(ContainSubstring("took back the stamps")))
		Expect(clock.Close(ctx)).To(MatchError(errSyncFault))
		Expect(changes).To(HaveLen(2))
	})
})

// syncFaults are the faults that a syncFaultFS injects while each is set: a failed
// SyncDir, a failed Sync of a log file or of the marks alone in it, which also zeros
// the writes since the last sync when lose is set, a failed Sync of a segment or head
// file, a full disk for writes of segment files or log files, and a failed Remove of a
// segment file or a log file. synced counts each SyncDir that passes. segmentHold holds
// each Sync of a segment file, before its fault, while it holds an armed syncHold.
// logHold does the same for the first log file. channelHold holds each Remove of a
// channel file the same way. logCloses fails the next Close of the first log file, then
// clears itself. headerSyncs fails the next Sync of a header that a log file opened
// without O_CREATE wrote, as at a switch, then clears itself.
type syncFaults struct {
	dirs, logSyncs, markSyncs, segmentSyncs, headSyncs, lose atomic.Bool
	segmentsFull, logFull, segmentRemoves, logRemoves        atomic.Bool
	logCloses, headerSyncs                                   atomic.Bool
	synced                                                   atomic.Int64
	segmentHold, logHold, channelHold                        atomic.Pointer[syncHold]
}

type syncFaultFS struct {
	xfs.FS
	faults *syncFaults
}

func (f syncFaultFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return syncFaultFS{FS: sub, faults: f.faults}, nil
}

func (f syncFaultFS) SyncDir(name string) error {
	// A new segment syncs its own directory. The root syncs of the work at Run's start
	// stay out of the fault, so they cannot fail the spec's Close.
	if f.faults.dirs.Load() && name != "" {
		return errSyncFault
	}
	if err := f.FS.SyncDir(name); err != nil {
		return err
	}
	f.faults.synced.Add(1)
	return nil
}

func (f syncFaultFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return file, err
	}
	switch {
	case strings.HasSuffix(name, ".log"):
		sf := &syncFaultFile{
			File:     file,
			sync:     &f.faults.logSyncs,
			markSync: &f.faults.markSyncs,
			lose:     &f.faults.lose,
			full:     &f.faults.logFull,
			marks:    true,
		}
		// The checkpointer fills the next log file from Run's start, so only log 1
		// takes the hold.
		if path.Base(name) == log.Name(1) {
			sf.hold = &f.faults.logHold
			sf.closes = &f.faults.logCloses
		}
		if flag&os.O_CREATE == 0 {
			sf.headers = &f.faults.headerSyncs
		}
		return sf, nil
	case strings.HasSuffix(name, ".seg"):
		return &syncFaultFile{
			File: file,
			sync: &f.faults.segmentSyncs,
			full: &f.faults.segmentsFull,
			hold: &f.faults.segmentHold,
		}, nil
	case strings.HasSuffix(name, ".head"):
		return &syncFaultFile{File: file, sync: &f.faults.headSyncs}, nil
	}
	return file, nil
}

func (f syncFaultFS) Remove(name string) error {
	if h := f.faults.channelHold.Load(); h != nil && path.Base(name) == "channel" {
		h.wait()
	}
	if f.faults.segmentRemoves.Load() && strings.HasSuffix(name, ".seg") {
		return errRemoveFault
	}
	if f.faults.logRemoves.Load() && strings.HasSuffix(name, ".log") {
		return errRemoveFault
	}
	return f.FS.Remove(name)
}

// syncFaultFile fails each Sync while sync is set, and zeros the writes since its last
// Sync then when lose is set. It fails each WriteAt with ENOSPC while full is set. Each
// Sync first waits for the syncHold of hold. A Close while closes is set fails once and
// clears closes, and so does a Sync of a write at offset 0 while headers is set. lose,
// full, markSync, closes, headers, and hold may be nil. With marks set, a
// Sync of marks alone fails only while markSync is set: the log writes a mark after it
// acks a frame, so a spec that sets sync after a write would otherwise fail the mark of
// that write, not the frame of the next one.
type syncFaultFile struct {
	xfs.File
	sync, markSync, lose, full, closes, headers *atomic.Bool
	hold                                        *atomic.Pointer[syncHold]
	marks                                       bool
	// unsynced holds the offsets and lengths of the writes since the last Sync.
	unsynced [][2]int64
}

// onlyMarks returns whether the file has writes since the last Sync, each the size of a
// mark.
func (f *syncFaultFile) onlyMarks() bool {
	return f.marks && len(f.unsynced) > 0 &&
		!slices.ContainsFunc(f.unsynced, func(w [2]int64) bool {
			return w[1] != log.FrameHeaderSize
		})
}

func (f *syncFaultFile) Sync() error {
	if f.hold != nil {
		if h := f.hold.Load(); h != nil {
			h.wait()
		}
	}
	if f.headers != nil &&
		slices.ContainsFunc(f.unsynced, func(w [2]int64) bool { return w[0] == 0 }) &&
		f.headers.CompareAndSwap(true, false) {
		f.unsynced = f.unsynced[:0]
		return errSyncFault
	}
	fault := f.sync
	if f.onlyMarks() {
		fault = f.markSync
	}
	if fault == nil || !fault.Load() {
		f.unsynced = f.unsynced[:0]
		return f.File.Sync()
	}
	if f.lose != nil && f.lose.Load() {
		for _, w := range f.unsynced {
			if _, err := f.File.WriteAt(make([]byte, w[1]), w[0]); err != nil {
				return err
			}
		}
	}
	f.unsynced = f.unsynced[:0]
	return errSyncFault
}

func (f *syncFaultFile) Close() error {
	if f.closes != nil && f.closes.CompareAndSwap(true, false) {
		return xerrors.Join(errCloseFault, f.File.Close())
	}
	return f.File.Close()
}

func (f *syncFaultFile) WriteAt(p []byte, off int64) (int, error) {
	if f.full != nil && f.full.Load() {
		return 0, syscall.ENOSPC
	}
	f.unsynced = append(f.unsynced, [2]int64{off, int64(len(p))})
	return f.File.WriteAt(p, off)
}
