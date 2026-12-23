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
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

const (
	// endGateBatch samples of 8 bytes pass the file size cap, so each batch fills a
	// segment, which needs durable stamps.
	endGateBatch = 5
	endGateCap   = 32 * telem.Byte
	// endGateOld is the first second of the samples that the deletes reach.
	endGateOld  = 10
	endGateOlds = 200
	// endGateNext is the first second of the session that opens after the others close.
	endGateNext = 100
	// endGateLimit bounds each call that could wait for a lock forever.
	endGateLimit = 10 * time.Second
)

// endGateWithin returns what f returns, and fails when f does not return in time.
func endGateWithin(call string, f func() error) error {
	GinkgoHelper()
	var (
		done = make(chan error, 1)
		err  error
	)
	go func() { done <- f() }()
	Eventually(done).WithTimeout(endGateLimit).
		Should(Receive(&err), "%s did not return", call)
	return err
}

// openEndGateDB opens a DB on the pointer log layout in fsys, whose sessions read now
// as the time. Its close is bounded, so a session that never closes fails its spec and
// does not stall the suite.
func openEndGateDB(
	ctx context.Context,
	fsys xfs.FS,
	now xtime.Clock,
	opts ...cesium.Option,
) *testDB {
	GinkgoHelper()
	id, _ := MustSucceed2(cesium.RootIdentity(fsys))
	ts := MustSucceed(cesium.Open(ctx, "", append(
		opts,
		cesium.WithIdentity(id),
		cesium.WithFS(fsys),
		cesium.WithLogFileSize(logFileSize),
		cesium.WithClockKeys(newClockKeys),
	)...))
	ts.SetRecordedClocks(nil)
	DeferCleanup(func(ctx SpecContext) {
		Expect(endGateWithin(
			"the close of the DB",
			func() error { return ts.Close(ctx) },
		)).To(Succeed())
	})
	StartRun(ts.Run)
	r := newTestRelay(10_000)
	db := &testDB{
		DB: ts,
		svc: MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           ts,
			Writes:       r,
			RelayStopped: r.stopped,
			Clock:        now,
		})),
		writes:  r.Stream,
		virtual: make(map[channel.Key]channel.Channel),
	}
	db.svc.SetChannelResolver(db)
	return db
}

// endGateSeconds returns the n seconds from first on.
func endGateSeconds(first, n int) []telem.TimeStamp {
	seconds := make([]telem.TimeStamp, n)
	for i := range n {
		seconds[i] = telem.TimeStamp(first + i)
	}
	return seconds
}

// endGateValues returns the samples of the n seconds from first on, each its second.
func endGateValues(first, n int) []int64 {
	values := make([]int64, n)
	for i := range n {
		values[i] = int64(first + i)
	}
	return values
}

// endGateCall returns the error of a call of a session, or an error when the session
// was not authorized.
func endGateCall(call string, authorized bool, err error) error {
	if err == nil && !authorized {
		return errors.Newf("%s was not authorized", call)
	}
	return err
}

// endGate is one stretch of a source channel: a session that only persists its samples,
// and a session that stores the samples of data at the stamps of the source.
type endGate struct {
	source, data *writer.Writer
	src, key     channel.Key
	first        int
}

// writeSource writes a batch of the source from second on.
func (g *endGate) writeSource(second int) (bool, error) {
	return g.source.Write(clockedFrame(
		g.source,
		channel.Keys{g.src},
		endGateSeconds(second, endGateBatch)...,
	))
}

// writeData writes a batch of the data, whose samples are the seconds from second on.
func (g *endGate) writeData(second int) (bool, error) {
	return g.data.Write(frame.NewUnary(
		g.key,
		telem.NewSeries(endGateValues(second, endGateBatch)),
	))
}

// commit commits the session of data.
func (g *endGate) commit() (bool, error) {
	_, authorized, err := g.data.Commit()
	return authorized, err
}

// feedSource writes batches of the source, which commit with no sync, and commits by
// hand and syncs each seventh one. It counts each batch on ready, and closes the
// session of the source.
func (g *endGate) feedSource(batches int, ready chan<- struct{}) (err error) {
	defer func() {
		close(ready)
		err = errors.Join(err, g.source.Close())
	}()
	for b := 1; b <= batches; b++ {
		ok, err := g.writeSource(g.first + b*endGateBatch)
		if err = endGateCall("a write of the source", ok, err); err != nil {
			return err
		}
		if b%7 == 0 {
			_, ok, err = g.source.Commit()
			if err = endGateCall("a commit of the source", ok, err); err != nil {
				return err
			}
		}
		ready <- struct{}{}
	}
	return nil
}

// feedData writes the samples of each of batches once ready has its stamps, and commits
// them. It then closes the session of data.
func (g *endGate) feedData(batches int, ready <-chan struct{}) (err error) {
	defer func() { err = errors.Join(err, g.data.Close()) }()
	for b := 1; b <= batches; b++ {
		<-ready
		ok, err := g.writeData(g.first + b*endGateBatch)
		if err = endGateCall("a write of the data", ok, err); err != nil {
			return err
		}
		ok, err = g.commit()
		if err = endGateCall("a commit of the data", ok, err); err != nil {
			return err
		}
	}
	return nil
}

// openEndGateSource opens a session of name on src that only persists.
func openEndGateSource(
	ctx context.Context,
	db *testDB,
	name string,
	second int,
	autoCommit bool,
	src channel.Key,
) *writer.Writer {
	GinkgoHelper()
	return db.openSession(
		ctx,
		name,
		writer.ModePersistOnly,
		[]cesium.ChannelKey{uint32(src)},
		telem.TimeStamp(second)*telem.SecondTS,
		autoCommit,
		255,
	)
}

// openEndGate opens the two sessions of a stretch from second first on, that of data in
// mode, writes their first batch, and commits the data. sourceCommits and autoCommit
// turn on the auto commit of the two sessions. A commit of a session of data with no
// auto commit syncs.
func openEndGate(
	ctx context.Context,
	db *testDB,
	src, data cesium.ChannelKey,
	mode writer.Mode,
	first int,
	sourceCommits, autoCommit bool,
) *endGate {
	GinkgoHelper()
	g := &endGate{first: first, src: channel.Key(src), key: channel.Key(data)}
	g.source = openEndGateSource(ctx, db, "source", first, sourceCommits, g.src)
	Expect(g.writeSource(first)).To(BeTrue())
	g.data = MustSucceed(db.svc.Open(ctx, writer.Config{
		ControlSubject:           control.Subject{Key: "data", Name: "data"},
		Keys:                     channel.Keys{g.key},
		TimeOf:                   g.src,
		Start:                    telem.TimeStamp(first) * telem.SecondTS,
		Mode:                     mode,
		Authorities:              []control.Authority{100},
		EnableAutoCommit:         new(autoCommit),
		AutoIndexPersistInterval: telem.Hour,
		Sync:                     new(true),
	}))
	Expect(g.writeData(first)).To(BeTrue())
	Expect(g.commit()).To(BeTrue())
	return g
}

// expectEndGate expects that db holds the samples want of key, each at its second.
func expectEndGate(
	ctx context.Context,
	db *testDB,
	key cesium.ChannelKey,
	want []int64,
) {
	GinkgoHelper()
	Expect(db.values(ctx, telem.TimeRangeMax, key)).To(HaveExactElements(want))
	seconds := make([]int64, 0, len(want))
	for _, stamp := range db.stamps(ctx, key) {
		seconds = append(seconds, int64(stamp/telem.SecondTS))
	}
	slices.Sort(seconds)
	Expect(seconds).To(HaveExactElements(want))
}

// endGateReports holds the reports of a DB on samples that it dropped, each as the
// counts that endGateDrops returns.
type endGateReports struct {
	mu      sync.Mutex
	reports []map[cesium.ChannelKey]int
}

// option returns the option of a DB that reports to r.
func (r *endGateReports) option() cesium.Option {
	return cesium.WithErrorHandler(func(err error) {
		if !errors.Is(err, cesium.ErrSamplesDropped) {
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.reports = append(r.reports, endGateDrops(err))
	})
}

// endGateDrops returns the count of dropped samples of each channel that err names. A
// member that names no channel or count, or a channel twice, counts -1. It returns nil
// for an error that drops no samples.
func endGateDrops(err error) map[cesium.ChannelKey]int {
	if !errors.Is(err, cesium.ErrSamplesDropped) {
		return nil
	}
	members := errors.UnwrapMulti(err)
	if members == nil {
		members = []error{err}
	}
	counts := make(map[cesium.ChannelKey]int, len(members))
	for _, member := range members {
		var chErr cesium.ChannelError
		n := -1
		if errors.As(member, &chErr) {
			if _, scanErr := fmt.Sscanf(
				chErr.Err.Error(), "count %d:", &n,
			); scanErr != nil {
				n = -1
			}
		}
		if _, twice := counts[chErr.Key]; twice {
			n = -1
		}
		counts[chErr.Key] = n
	}
	return counts
}

func (r *endGateReports) all() []map[cesium.ChannelKey]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.reports)
}

// errEndGateFault is the fault of a held sync.
var errEndGateFault = errors.New("the disk refused the sync")

// syncHold holds the first sync of a segment of its FS once armed, until free. The sync
// then fails with fault when it is not nil.
type syncHold struct {
	armed atomic.Bool
	fault error
	// dir, when set, limits the hold to the segments in dir.
	dir           string
	held, release chan struct{}
	free          func()
}

func newSyncHold() *syncHold {
	h := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
	h.free = sync.OnceFunc(func() { close(h.release) })
	return h
}

type syncHoldFS struct {
	xfs.FS
	hold *syncHold
}

func (f syncHoldFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return syncHoldFS{FS: sub, hold: f.hold}, nil
}

func (f syncHoldFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || path.Ext(name) != ".seg" ||
		(f.hold.dir != "" && path.Dir(name) != f.hold.dir) {
		return file, err
	}
	return syncHoldFile{File: file, hold: f.hold}, nil
}

type syncHoldFile struct {
	xfs.File
	hold *syncHold
}

func (f syncHoldFile) Sync() error {
	if f.hold.armed.CompareAndSwap(true, false) {
		close(f.hold.held)
		<-f.hold.release
		if f.hold.fault != nil {
			return f.hold.fault
		}
	}
	return f.File.Sync()
}

var _ = Describe("Check: a session of data whose source closes or loses its stamps",
	func() {
		DescribeTable("Should keep each committed sample at its stamp while another "+
			"session writes, commits, and syncs the source", func(
			ctx SpecContext,
			sourceBatches, dataBatches int,
		) {
			const gates = 6
			fs := xfs.NewMem()
			db := openEndGateDB(ctx, fs, xtime.Real, cesium.WithFileSizeCap(endGateCap))
			src, data := db.createStored(ctx, telem.Int64T), db.createStored(
				ctx,
				telem.Int64T,
			)
			// finished waits for an end, and fails at once with the error that it
			// holds.
			finished := func(ends <-chan error) {
				GinkgoHelper()
				var err error
				Eventually(ends).WithTimeout(30 * time.Second).Should(Receive(&err))
				Expect(err).ToNot(HaveOccurred())
			}
			keys := []cesium.ChannelKey{src, data}
			Expect(db.writeSeconds(
				ctx,
				keys,
				endGateSeconds(endGateOld, endGateOlds)...,
			)).To(Succeed())

			deletes := make(chan error, 1)
			deleteOld := func(ctx context.Context) error {
				for i := 0; i < endGateOlds; i += 2 {
					start := telem.TimeStamp(endGateOld+i) * telem.SecondTS
					if err := db.DeleteTimeRange(
						ctx,
						keys,
						nil,
						start.SpanRange(telem.Second),
					); err != nil {
						return err
					}
				}
				return nil
			}
			go func() { deletes <- deleteOld(ctx) }()

			firstOf := func(gate int) int { return 10_000 * (gate + 1) }
			for i := range gates {
				g := openEndGate(
					ctx,
					db,
					src,
					data,
					writer.ModePersistStream,
					firstOf(i),
					true,
					false,
				)
				ready := make(chan struct{}, sourceBatches)
				ends := make(chan error, 2)
				go func() { ends <- g.feedSource(sourceBatches, ready) }()
				go func() { ends <- g.feedData(dataBatches, ready) }()
				for range 2 {
					finished(ends)
				}
			}
			finished(deletes)

			image := xfs.NewMem()
			Expect(xfs.CopyDir(fs, image, "")).To(Succeed())
			reopened := mustOpenLogDBOnFS(ctx, image)
			want := func(batches int) []int64 {
				var out []int64
				for i := 1; i < endGateOlds; i += 2 {
					out = append(out, int64(endGateOld+i))
				}
				for i := range gates {
					out = append(
						out,
						endGateValues(firstOf(i), (batches+1)*endGateBatch)...,
					)
				}
				return out
			}
			expectEndGate(ctx, reopened, src, want(sourceBatches))
			expectEndGate(ctx, reopened, data, want(dataBatches))
			for i := range gates {
				for j := 0; j < (dataBatches+1)*endGateBatch; j += 13 {
					second := firstOf(i) + j
					at := (telem.TimeStamp(second) * telem.SecondTS).
						SpanRange(telem.Second)
					Expect(reopened.values(ctx, at, data)).
						To(Equal([]int64{int64(second)}))
				}
			}
		},
			Entry("until both close", 100, 100),
			Entry("and the source closes in the middle", 50, 50),
			Entry("and the session of data closes in the middle", 100, 50),
		)

		// openHeld opens a DB on fs and a gate of it in mode, writes the second batch,
		// and arms hold, so that the close of the session of the source holds in it.
		openHeld := func(
			ctx context.Context,
			fs xfs.FS,
			hold *syncHold,
			now xtime.Clock,
			mode writer.Mode,
			sourceCommits, autoCommit bool,
			opts ...cesium.Option,
		) (*testDB, *endGate) {
			GinkgoHelper()
			db := openEndGateDB(ctx, syncHoldFS{FS: fs, hold: hold}, now, opts...)
			DeferCleanup(hold.free)
			src := db.createStored(ctx, telem.Int64T)
			data := db.createStored(ctx, telem.Int64T)
			g := openEndGate(
				ctx, db, src, data, mode, endGateOld, sourceCommits, autoCommit,
			)
			Expect(g.writeSource(endGateOld + endGateBatch)).To(BeTrue())
			Expect(g.writeData(endGateOld + endGateBatch)).To(BeTrue())
			hold.armed.Store(true)
			return db, g
		}
		// commitInClose closes the session of the source, and commits the session of
		// data while that close holds in hold. The commit MAY wait for the close, as it
		// waits for a slow disk. It returns the errors of the close and of the commit.
		commitInClose := func(hold *syncHold, g *endGate) (closeErr, commitErr error) {
			GinkgoHelper()
			closed, called := make(chan error, 1), make(chan error, 1)
			go func() { closed <- g.source.Close() }()
			Eventually(hold.held).Should(BeClosed())
			go func() {
				authorized, err := g.commit()
				called <- endGateCall("the commit", authorized, err)
			}()
			select {
			case err := <-called:
				called <- err
			case <-time.After(200 * time.Millisecond):
			}
			hold.free()
			Eventually(closed).WithTimeout(endGateLimit).Should(Receive(&closeErr))
			Eventually(called).WithTimeout(endGateLimit).Should(Receive(&commitErr))
			return closeErr, commitErr
		}

		DescribeTable("Should commit when the session of the source closes meanwhile",
			func(ctx SpecContext, mode writer.Mode) {
				hold := newSyncHold()
				db, g := openHeld(
					ctx, xfs.NewMem(), hold, xtime.Real, mode, true, false,
				)
				Expect(errors.Join(commitInClose(hold, g))).To(Succeed())
				Expect(g.data.Close()).To(Succeed())
				expectEndGate(
					ctx, db, uint32(g.key), endGateValues(endGateOld, 2*endGateBatch),
				)
			},
			Entry("in a session of data that streams", writer.ModePersistStream),
			Entry("in a session of data that only persists", writer.ModePersistOnly),
		)

		// expectStored expects that db and an image of fs hold want on both channels.
		expectStored := func(
			ctx context.Context,
			db *testDB,
			fs xfs.FS,
			g *endGate,
			want []int64,
		) {
			GinkgoHelper()
			image := xfs.NewMem()
			Expect(xfs.CopyDir(fs, image, "")).To(Succeed())
			for _, from := range []*testDB{db, mustOpenLogDBOnFS(ctx, image)} {
				for _, key := range []channel.Key{g.src, g.key} {
					expectEndGate(ctx, from, uint32(key), want)
				}
			}
		}

		// A commit during the close gets its fault. After the close, the writer of the
		// source is gone, so the session of data goes on, and its close gives the count
		// of the samples that it drops, which the DB does not report again.
		DescribeTable("Should store no sample at a stamp that the failed close of the "+
			"session of the source lost, and report each loss",
			func(ctx SpecContext, mode writer.Mode, during bool) {
				fs, hold := xfs.NewMem(), newSyncHold()
				reports := &endGateReports{}
				hold.fault = errEndGateFault
				db, g := openHeld(
					ctx, fs, hold, xtime.Real, mode, true, false, reports.option(),
				)
				if during {
					closeErr, commitErr := commitInClose(hold, g)
					Expect(closeErr).To(MatchError(errEndGateFault))
					Expect(commitErr).To(MatchError(errEndGateFault))
					Expect(g.data.Commit()).Error().To(MatchError(errEndGateFault))
					Expect(g.data.Close()).To(MatchError(errEndGateFault))
				} else {
					hold.free()
					Expect(g.source.Close()).To(MatchError(errEndGateFault))
					Expect(g.commit()).To(BeTrue())
					Expect(endGateDrops(g.data.Close())).To(Equal(
						map[cesium.ChannelKey]int{uint32(g.key): endGateBatch},
					))
					Expect(reports.all()).To(BeEmpty())
				}
				expectStored(ctx, db, fs, g, endGateValues(endGateOld, endGateBatch))
			},
			Entry("when a commit comes during it", writer.ModePersistStream, true),
			Entry("when a commit comes after it", writer.ModePersistStream, false),
			Entry(
				"when a commit of a session that only persists comes during it",
				writer.ModePersistOnly, true,
			),
			Entry(
				"when a commit of a session that only persists comes after it",
				writer.ModePersistOnly, false,
			),
		)

		// goOn opens a session of both channels after the others closed, writes a
		// batch, and expects that db and an image of fs hold it after source and data,
		// the samples of the stretch before.
		goOn := func(
			ctx context.Context,
			db *testDB,
			fs xfs.FS,
			g *endGate,
			source, data []int64,
		) {
			GinkgoHelper()
			keys := []cesium.ChannelKey{uint32(g.src), uint32(g.key)}
			Expect(endGateWithin("a session after the others", func() error {
				return db.writeSeconds(
					ctx, keys, endGateSeconds(endGateNext, endGateBatch)...,
				)
			})).To(Succeed())
			next := endGateValues(endGateNext, endGateBatch)
			image := xfs.NewMem()
			Expect(xfs.CopyDir(fs, image, "")).To(Succeed())
			for _, from := range []*testDB{db, mustOpenLogDBOnFS(ctx, image)} {
				expectEndGate(ctx, from, keys[0], slices.Concat(source, next))
				expectEndGate(ctx, from, keys[1], slices.Concat(data, next))
			}
		}
		// finish commits and closes the session of data, and returns the errors.
		finish := func(g *endGate) error {
			GinkgoHelper()
			err := endGateWithin("the commit", func() error {
				authorized, err := g.commit()
				return endGateCall("the commit", authorized, err)
			})
			return errors.Join(err, endGateWithin("the close", g.data.Close))
		}

		// The failed close takes the samples out of view.
		DescribeTable(
			"Should give an error, and leave the source to the next session, "+
				"when the failed close of the session of the source lost the stamps of "+
				"committed samples",
			func(ctx SpecContext, mode writer.Mode, syncs, again bool) {
				fs, hold := xfs.NewMem(), newSyncHold()
				now := timetestutil.NewClock(time.Now())
				hold.fault = errEndGateFault
				// Each write of both sessions commits, and nothing syncs yet.
				db, g := openHeld(ctx, fs, hold, now, mode, true, true)
				data := uint32(g.key)
				all := endGateValues(endGateOld, 2*endGateBatch)
				expectEndGate(ctx, db, data, all)
				hold.free()
				Expect(endGateWithin("the close of the source", g.source.Close)).
					To(MatchError(errEndGateFault))
				Expect(db.values(ctx, telem.TimeRangeMax, data)).To(BeEmpty())
				var (
					second *writer.Writer
					kept   []int64
				)
				if again {
					second = openEndGateSource(
						ctx,
						db,
						"again",
						endGateOld,
						true,
						g.src,
					)
					Expect(second.Write(clockedFrame(
						second,
						channel.Keys{g.src},
						endGateSeconds(endGateOld, 2*endGateBatch)...,
					))).To(BeTrue())
					kept = all
				}
				if syncs {
					// Each session syncs at its next commit.
					now.Advance(2 * telem.Hour.Duration())
				}
				Expect(finish(g)).
					To(MatchError(ContainSubstring("took back the stamps")))
				if again {
					Expect(endGateWithin("the close of the new source", second.Close)).
						To(Succeed())
				}
				goOn(ctx, db, fs, g, kept, nil)
			},
			Entry("at the close", writer.ModePersistStream, false, false),
			Entry("at a commit that syncs", writer.ModePersistStream, true, false),
			Entry(
				"at the close of a session that only persists",
				writer.ModePersistOnly, false, false,
			),
			Entry(
				"at a commit that syncs of a session that only persists",
				writer.ModePersistOnly, true, false,
			),
			Entry(
				"after a new session wrote the stamps again",
				writer.ModePersistStream, false, true,
			),
			Entry(
				"in a session that only persists, after a new session wrote the stamps "+
					"again",
				writer.ModePersistOnly,
				false,
				true,
			),
		)

		// The samples of the session of data lack stamps that the session of the source
		// holds and has not committed.
		DescribeTable("Should close, and report each sample that it drops, while the "+
			"session of the source has not committed the stamps",
			func(ctx SpecContext, mode writer.Mode, commits bool) {
				fs, hold, reports := xfs.NewMem(), newSyncHold(), &endGateReports{}
				db, g := openHeld(
					ctx, fs, hold, xtime.Real, mode, false, true, reports.option(),
				)
				hold.free()
				Expect(endGateDrops(finish(g))).To(Equal(
					map[cesium.ChannelKey]int{uint32(g.key): 2 * endGateBatch},
				))
				Expect(reports.all()).To(BeEmpty())
				var source []int64
				if commits {
					Expect(endGateWithin("the commit of the source", func() error {
						_, authorized, err := g.source.Commit()
						return endGateCall("the commit of the source", authorized, err)
					})).To(Succeed())
					source = endGateValues(endGateOld, 2*endGateBatch)
				}
				Expect(endGateWithin("the close of the source", g.source.Close)).
					To(Succeed())
				goOn(ctx, db, fs, g, source, nil)
			},
			Entry("and commits them later", writer.ModePersistStream, true),
			Entry("and never commits them", writer.ModePersistStream, false),
			Entry(
				"of a session that only persists, and commits them later",
				writer.ModePersistOnly, true,
			),
			Entry(
				"of a session that only persists, and never commits them",
				writer.ModePersistOnly, false,
			),
		)

		DescribeTable("Should close while deletes of its range come in",
			func(ctx SpecContext, mode writer.Mode) {
				fs, hold := xfs.NewMem(), newSyncHold()
				db, g := openHeld(ctx, fs, hold, xtime.Real, mode, true, true)
				hold.free()
				remove := func() error {
					return db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{uint32(g.src), uint32(g.key)},
						nil,
						telem.NewRangeSeconds(endGateOld, endGateOld+endGateBatch),
					)
				}
				stop, removed := make(chan struct{}), make(chan error, 1)
				go func() {
					for {
						// A delete that reaches the claim of a session is refused.
						if err := remove(); err != nil &&
							!strings.Contains(err.Error(), "held by another writer") {
							removed <- err
							return
						}
						select {
						case <-stop:
							removed <- nil
							return
						default:
						}
					}
				}()
				Expect(endGateWithin("the close of the source", g.source.Close)).
					To(Succeed())
				Expect(finish(g)).To(Succeed())
				close(stop)
				Eventually(removed).WithTimeout(endGateLimit).Should(Receive(BeNil()))
				Expect(endGateWithin("a delete", remove)).To(Succeed())
				rest := endGateValues(endGateOld+endGateBatch, endGateBatch)
				goOn(ctx, db, fs, g, rest, rest)
			},
			Entry("in a session that streams", writer.ModePersistStream),
			Entry("in a session that only persists", writer.ModePersistOnly),
		)
	})
