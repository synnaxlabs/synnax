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
	// endGateBatch samples of 8 bytes pass the file size cap, so each end of the domain
	// fills a segment, which needs durable stamps.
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
		cesium.WithPointerLog(),
		cesium.WithLogFileSize(logFileSize),
	)...))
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
			TS:                ts,
			Writes:            r,
			RelayStopped:      r.stopped,
			Clock:             now,
			PointerLogEnabled: new(true),
		})),
		writes:  r.Stream,
		virtual: make(map[channel.Key]channel.Channel),
	}
	db.svc.SetChannelResolver(db)
	return db
}

// endGateSeconds returns the batch of seconds from first on, as stamps and as samples.
func endGateSeconds(first, n int) (telem.Series, telem.Series) {
	stamps, values := make([]telem.TimeStamp, n), make([]int64, n)
	for i := range n {
		stamps[i] = telem.TimeStamp(first+i) * telem.SecondTS
		values[i] = int64(first + i)
	}
	return telem.NewSeries(stamps), telem.NewSeries(values)
}

// endGateCall returns the error of a call of a session, or an error when the session
// was not authorized.
func endGateCall(call string, authorized bool, err error) error {
	if err == nil && !authorized {
		return errors.Newf("%s was not authorized", call)
	}
	return err
}

// endGate is one stretch of a clock: a session that only persists its stamps, and a
// session that writes data against them after it joined the clock.
type endGate struct {
	clock, data *writer.Writer
	idx, key    channel.Key
	first       int
}

// end ends the domain of the clock from the session of data.
func (g *endGate) end() (bool, error) { return g.data.EndDomain(channel.Keys{g.idx}) }

// take writes the third batch, with its stamps, from the session of data.
func (g *endGate) take() (bool, error) {
	stamps, values := endGateSeconds(g.first+2*endGateBatch, endGateBatch)
	return g.data.Write(frame.NewMulti(
		channel.Keys{g.idx, g.key},
		[]telem.Series{stamps, values},
	))
}

// writeClock writes batches of stamps, which commit with no sync, and commits by hand
// and syncs each seventh one. It counts each batch on ready, and closes the clock.
func (g *endGate) writeClock(batches int, ready chan<- struct{}) (err error) {
	defer func() {
		close(ready)
		err = errors.Join(err, g.clock.Close())
	}()
	for b := 1; b <= batches; b++ {
		stamps, _ := endGateSeconds(g.first+b*endGateBatch, endGateBatch)
		ok, err := g.clock.Write(frame.NewUnary(g.idx, stamps))
		if err = endGateCall("a write of the clock", ok, err); err != nil {
			return err
		}
		if b%7 == 0 {
			_, ok, err = g.clock.Commit()
			if err = endGateCall("a commit of the clock", ok, err); err != nil {
				return err
			}
		}
		ready <- struct{}{}
	}
	return nil
}

// writeData writes the samples of each of batches once ready has its stamps, and ends
// the domain of the clock, or commits at each fourth batch. It then ends the domain
// five times more, and closes the session.
func (g *endGate) writeData(batches int, ready <-chan struct{}) (err error) {
	defer func() { err = errors.Join(err, g.data.Close()) }()
	end := func() error {
		ok, err := g.end()
		return endGateCall("an end of the domain", ok, err)
	}
	for b := 1; b <= batches; b++ {
		<-ready
		_, values := endGateSeconds(g.first+b*endGateBatch, endGateBatch)
		ok, err := g.data.Write(frame.NewUnary(g.key, values))
		if err = endGateCall("a write of the data", ok, err); err != nil {
			return err
		}
		if b%4 != 0 {
			if err = end(); err != nil {
				return err
			}
			continue
		}
		_, ok, err = g.data.Commit()
		if err = endGateCall("a commit of the data", ok, err); err != nil {
			return err
		}
	}
	for range 5 {
		if err := end(); err != nil {
			return err
		}
	}
	return nil
}

// openEndGateWriter opens a session of name on keys.
func openEndGateWriter(
	ctx context.Context,
	db *testDB,
	name string,
	mode writer.Mode,
	authority control.Authority,
	second int,
	autoCommit bool,
	keys ...cesium.ChannelKey,
) *writer.Writer {
	GinkgoHelper()
	return MustSucceed(db.svc.Open(ctx, writer.Config{
		ControlSubject:           control.Subject{Key: name, Name: name},
		Keys:                     channel.KeysFromUint32(keys),
		Start:                    telem.TimeStamp(second) * telem.SecondTS,
		Mode:                     mode,
		Authorities:              []control.Authority{authority},
		EnableAutoCommit:         new(autoCommit),
		AutoIndexPersistInterval: telem.Hour,
		Sync:                     new(true),
	}))
}

// openEndGate opens the two sessions of a stretch from first on, that of data in mode,
// and writes their first batch. A session of data that also streams joins the clock at
// a frame that holds it, and does not take it, since another session controls it then.
// clockCommits and autoCommit turn on the auto commit of the two sessions.
func openEndGate(
	ctx context.Context,
	db *testDB,
	idx, data cesium.ChannelKey,
	mode writer.Mode,
	first int,
	clockCommits, autoCommit bool,
) *endGate {
	GinkgoHelper()
	g := &endGate{first: first, idx: channel.Key(idx), key: channel.Key(data)}
	g.clock = openEndGateWriter(
		ctx, db, "clock", writer.ModePersistOnly, 255, first, clockCommits, idx,
	)
	stamps, values := endGateSeconds(first, endGateBatch)
	Expect(g.clock.Write(frame.NewUnary(g.idx, stamps))).To(BeTrue())
	if mode == writer.ModePersistOnly {
		g.data = openEndGateWriter(ctx, db, "data", mode, 100, first, autoCommit, data)
		Expect(g.data.Write(frame.NewUnary(g.key, values))).To(BeTrue())
		return g
	}
	leader := openEndGateWriter(
		ctx, db, "leader", writer.ModeStreamOnly, 200, first, false, idx,
	)
	g.data = openEndGateWriter(ctx, db, "data", mode, 100, first, autoCommit, data)
	Expect(g.data.Write(frame.NewUnary(g.key, values))).To(BeTrue())
	Expect(g.data.Write(frame.NewMulti(
		channel.Keys{g.idx, g.key},
		[]telem.Series{stamps, values},
	))).To(BeFalse())
	Expect(leader.Close()).To(Succeed())
	// The first commit after a refused write reports the refusal and commits nothing.
	// The next commit stores the first batch.
	_, authorized := MustSucceed2(g.data.Commit())
	Expect(authorized).To(BeFalse())
	_, authorized = MustSucceed2(g.data.Commit())
	Expect(authorized).To(BeTrue())
	return g
}

// endGateReads returns the seconds that db reads in tr from key, an index of stamps or
// a channel of samples that each hold their second.
func endGateReads(
	ctx context.Context,
	db *testDB,
	tr telem.TimeRange,
	key cesium.ChannelKey,
	isIndex bool,
) []int64 {
	GinkgoHelper()
	var out []int64
	for _, s := range MustSucceed(db.Read(ctx, tr, key)).Get(key).Series {
		for i := range int(s.Len()) {
			if isIndex {
				out = append(out, int64(s.ValueAt[telem.TimeStamp](i)/telem.SecondTS))
			} else {
				out = append(out, s.ValueAt[int64](i))
			}
		}
	}
	return out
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

var _ = Describe("Check: a session of data that ends the domain of its clock", func() {
	DescribeTable("Should end, and keep each committed sample at its stamp, while "+
		"another session writes, commits, and syncs the clock", func(
		ctx SpecContext,
		clockBatches, dataBatches int,
	) {
		const gates = 6
		fs := xfs.NewMem()
		db := openEndGateDB(ctx, fs, xtime.Real, cesium.WithFileSizeCap(endGateCap))
		idx, data := db.createIndexed(ctx, telem.Int64T)
		// finished waits for an end, and fails at once with the error that it holds.
		finished := func(ends <-chan error) {
			GinkgoHelper()
			var err error
			Eventually(ends).WithTimeout(30 * time.Second).Should(Receive(&err))
			Expect(err).ToNot(HaveOccurred())
		}
		both := channel.KeysFromUint32([]cesium.ChannelKey{idx, data})
		stamps, values := endGateSeconds(endGateOld, endGateOlds)
		old := openEndGateWriter(
			ctx, db, "old", writer.ModePersistStream, 100, endGateOld, true, idx, data,
		)
		Expect(old.Write(frame.NewMulti(both, []telem.Series{stamps, values}))).
			To(BeTrue())
		Expect(old.Close()).To(Succeed())

		deletes := make(chan error, 1)
		deleteOld := func(ctx context.Context) error {
			for i := 0; i < endGateOlds; i += 2 {
				start := telem.TimeStamp(endGateOld+i) * telem.SecondTS
				if err := db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{idx, data},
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
			first := firstOf(i)
			g := openEndGate(
				ctx,
				db,
				idx,
				data,
				writer.ModePersistStream,
				first,
				true,
				false,
			)
			ready := make(chan struct{}, clockBatches)
			ends := make(chan error, 2)
			go func() { ends <- g.writeClock(clockBatches, ready) }()
			go func() { ends <- g.writeData(dataBatches, ready) }()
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
				for j := range (batches + 1) * endGateBatch {
					out = append(out, int64(firstOf(i)+j))
				}
			}
			return out
		}
		Expect(
			endGateReads(ctx, reopened, telem.TimeRangeMax, idx, true),
		).To(Equal(want(clockBatches)))
		Expect(
			endGateReads(ctx, reopened, telem.TimeRangeMax, data, false),
		).To(Equal(want(dataBatches)))
		for i := range gates {
			for j := 0; j < (dataBatches+1)*endGateBatch; j += 13 {
				second := firstOf(i) + j
				at := (telem.TimeStamp(second) * telem.SecondTS).SpanRange(telem.Second)
				Expect(endGateReads(ctx, reopened, at, data, false)).
					To(Equal([]int64{int64(second)}))
			}
		}
	},
		Entry("until both close", 100, 100),
		Entry("and the clock closes in the middle", 50, 50),
		Entry("and the session of data closes in the middle", 100, 50),
	)

	// openHeld opens a DB on fs and a gate of it in mode, writes the second batch, and
	// arms hold, so that the close of the session of the clock holds in it.
	openHeld := func(
		ctx context.Context,
		fs xfs.FS,
		hold *syncHold,
		now xtime.Clock,
		mode writer.Mode,
		clockCommits, autoCommit bool,
		opts ...cesium.Option,
	) (*testDB, *endGate) {
		GinkgoHelper()
		db := openEndGateDB(ctx, syncHoldFS{FS: fs, hold: hold}, now, opts...)
		DeferCleanup(hold.free)
		idx, data := db.createIndexed(ctx, telem.Int64T)
		g := openEndGate(ctx, db, idx, data, mode, endGateOld, clockCommits, autoCommit)
		stamps, values := endGateSeconds(endGateOld+endGateBatch, endGateBatch)
		Expect(g.clock.Write(frame.NewUnary(g.idx, stamps))).To(BeTrue())
		Expect(g.data.Write(frame.NewUnary(g.key, values))).To(BeTrue())
		hold.armed.Store(true)
		return db, g
	}
	// callInClose closes the session of the clock, and runs call from the session of
	// data while that close holds in hold. When waits is true, call waits for the
	// close. When it is false, call returns while the close holds, because a take
	// holds no lock of a writer during a sync. It returns the errors of the close and
	// of call.
	callInClose := func(
		hold *syncHold,
		g *endGate,
		call func(g *endGate) (bool, error),
		waits bool,
	) (closeErr, callErr error) {
		GinkgoHelper()
		closed, called := make(chan error, 1), make(chan error, 1)
		go func() { closed <- g.clock.Close() }()
		Eventually(hold.held).Should(BeClosed())
		go func() {
			authorized, err := call(g)
			called <- endGateCall("the call", authorized, err)
		}()
		if waits {
			Consistently(called).WithTimeout(200 * time.Millisecond).
				ShouldNot(Receive())
		} else {
			Eventually(called).WithTimeout(10 * time.Second).Should(Receive(&callErr))
			Consistently(closed).WithTimeout(100 * time.Millisecond).
				ShouldNot(Receive())
		}
		hold.free()
		Eventually(closed).WithTimeout(10 * time.Second).Should(Receive(&closeErr))
		if waits {
			Eventually(called).WithTimeout(10 * time.Second).Should(Receive(&callErr))
		}
		return closeErr, callErr
	}

	DescribeTable("Should go on when the other session of the clock closes meanwhile",
		func(
			ctx SpecContext,
			mode writer.Mode,
			call func(g *endGate) (bool, error),
			waits bool,
			want int,
		) {
			hold := newSyncHold()
			db, g := openHeld(ctx, xfs.NewMem(), hold, xtime.Real, mode, true, false)
			Expect(errors.Join(callInClose(hold, g, call, waits))).To(Succeed())
			_, authorized := MustSucceed2(g.data.Commit())
			Expect(authorized).To(BeTrue())
			Expect(g.data.Close()).To(Succeed())
			_, all := endGateSeconds(endGateOld, want)
			Expect(endGateReads(
				ctx, db, telem.TimeRangeMax, cesium.ChannelKey(g.key), false,
			)).To(Equal(all.Unmarshal[int64]()))
		},
		Entry(
			"and the session of data ends the domain",
			writer.ModePersistStream, (*endGate).end, true, 2*endGateBatch,
		),
		Entry(
			"and the session of data takes the clock",
			writer.ModePersistStream, (*endGate).take, false, 3*endGateBatch,
		),
		Entry(
			"and the session of data, which only persists, takes the clock",
			writer.ModePersistOnly, (*endGate).take, true, 3*endGateBatch,
		),
	)

	// expectFault expects that the session of data ends with the fault of the close.
	expectFault := func(g *endGate) {
		GinkgoHelper()
		Expect(g.data.Commit()).Error().To(MatchError(errEndGateFault))
		Expect(g.data.Close()).To(MatchError(errEndGateFault))
	}
	// expectDrops expects that the session of data goes on, and that its close gives the
	// count of dropped samples, which the DB does not report again.
	expectDrops := func(g *endGate, reports *endGateReports, dropped int) {
		GinkgoHelper()
		_, authorized := MustSucceed2(g.data.Commit())
		Expect(authorized).To(BeTrue())
		Expect(endGateDrops(g.data.Close())).To(Equal(
			map[cesium.ChannelKey]int{cesium.ChannelKey(g.key): dropped},
		))
		Expect(reports.all()).To(BeEmpty())
	}
	// expectStored expects that db and an image of fs read want from both channels.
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
			for _, key := range []channel.Key{g.idx, g.key} {
				Expect(endGateReads(
					ctx,
					from,
					telem.TimeRangeMax,
					cesium.ChannelKey(key),
					key == g.idx,
				)).To(Equal(want))
			}
		}
	}

	// A call that waits for the close gets its fault. After the close, the writer of
	// the clock is gone, so the session of data goes on, and the DB reports the samples
	// that it drops.
	DescribeTable(
		"Should store no sample at a stamp that the failed close of the other "+
			"session lost, and report each loss",
		func(
			ctx SpecContext,
			mode writer.Mode,
			call func(g *endGate) (bool, error),
			waits bool,
			want []int64,
			dropped int,
		) {
			fs, hold, reports := xfs.NewMem(), newSyncHold(), &endGateReports{}
			hold.fault = errEndGateFault
			db, g := openHeld(
				ctx, fs, hold, xtime.Real, mode, true, false, reports.option(),
			)
			if waits {
				closeErr, callErr := callInClose(hold, g, call, true)
				Expect(closeErr).To(MatchError(errEndGateFault))
				Expect(callErr).To(MatchError(errEndGateFault))
				expectFault(g)
			} else {
				hold.free()
				Expect(g.clock.Close()).To(MatchError(errEndGateFault))
				Expect(call(g)).To(BeTrue())
				expectDrops(g, reports, dropped)
			}
			expectStored(ctx, db, fs, g, want)
		},
		Entry(
			"when an end of the domain waits for it",
			writer.ModePersistStream, (*endGate).end, true,
			[]int64{10, 11, 12, 13, 14}, 0,
		),
		Entry(
			"when an end of the domain comes after it",
			writer.ModePersistStream, (*endGate).end, false,
			[]int64{10, 11, 12, 13, 14}, endGateBatch,
		),
		Entry(
			"when a take of the clock comes after it",
			writer.ModePersistStream, (*endGate).take, false,
			[]int64{10, 11, 12, 13, 14, 20, 21, 22, 23, 24}, endGateBatch,
		),
		// Nothing synced the first batch either.
		Entry(
			"when a take of a session that only persists comes after it",
			writer.ModePersistOnly, (*endGate).take, false,
			[]int64{20, 21, 22, 23, 24}, 2*endGateBatch,
		),
	)

	// A session that only persists joins the clock and takes it in one write, under two
	// locks. The close that the first lock waits for can end before the second one, and
	// the take then comes after the close.
	It(
		"Should give the fault of the close, or report each loss, when a take of a "+
			"session that only persists waits for it",
		func(ctx SpecContext) {
			fs, hold, reports := xfs.NewMem(), newSyncHold(), &endGateReports{}
			hold.fault = errEndGateFault
			db, g := openHeld(
				ctx,
				fs,
				hold,
				xtime.Real,
				writer.ModePersistOnly,
				true,
				false,
				reports.option(),
			)
			closeErr, callErr := callInClose(hold, g, (*endGate).take, true)
			Expect(closeErr).To(MatchError(errEndGateFault))
			if callErr != nil {
				Expect(callErr).To(MatchError(errEndGateFault))
				expectFault(g)
				expectStored(ctx, db, fs, g, nil)
				return
			}
			expectDrops(g, reports, 2*endGateBatch)
			expectStored(ctx, db, fs, g, []int64{20, 21, 22, 23, 24})
		},
	)

	// goOn opens a session of both channels after the others closed, writes a batch,
	// and expects that db and an image of fs read stamps and samples of it and of the
	// stretch before.
	goOn := func(
		ctx context.Context,
		db *testDB,
		fs xfs.FS,
		g *endGate,
		stamps, samples []int64,
	) {
		GinkgoHelper()
		Expect(endGateWithin("a session after the others", func() error {
			w, err := db.svc.Open(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "next", Name: "next"},
				Keys:           channel.Keys{g.idx, g.key},
				Start:          endGateNext * telem.SecondTS,
			})
			if err != nil {
				return err
			}
			at, values := endGateSeconds(endGateNext, endGateBatch)
			ok, err := w.Write(frame.NewMulti(
				channel.Keys{g.idx, g.key}, []telem.Series{at, values},
			))
			return errors.Join(endGateCall("a write", ok, err), w.Close())
		})).To(Succeed())
		_, next := endGateSeconds(endGateNext, endGateBatch)
		image := xfs.NewMem()
		Expect(xfs.CopyDir(fs, image, "")).To(Succeed())
		for _, from := range []*testDB{db, mustOpenLogDBOnFS(ctx, image)} {
			for key, want := range map[channel.Key][]int64{g.idx: stamps, g.key: samples} {
				Expect(endGateReads(
					ctx, from, telem.TimeRangeMax, cesium.ChannelKey(key), key == g.idx,
				)).To(Equal(slices.Concat(want, next.Unmarshal[int64]())))
			}
		}
	}
	// finish runs call, commits, and closes the session of data, and returns the
	// errors.
	finish := func(g *endGate, call func(g *endGate) (bool, error)) error {
		GinkgoHelper()
		var err error
		if call != nil {
			err = endGateWithin("the call", func() error {
				authorized, err := call(g)
				return endGateCall("the call", authorized, err)
			})
		}
		err = errors.Join(err, endGateWithin("the commit", func() error {
			_, authorized, err := g.data.Commit()
			return endGateCall("the commit", authorized, err)
		}))
		return errors.Join(err, endGateWithin("the close", g.data.Close))
	}

	// The failed close takes the samples out of view. A session of data that took the
	// clock, or that ends its domain, then syncs under a lock of the clock.
	DescribeTable(
		"Should give an error, and leave the clock to the next session, when "+
			"the failed close of the other session lost the stamps of committed samples",
		func(
			ctx SpecContext,
			mode writer.Mode,
			call func(g *endGate) (bool, error),
			syncs, again bool,
		) {
			fs, hold, now := xfs.NewMem(), newSyncHold(), timetestutil.NewClock(
				time.Now(),
			)
			hold.fault = errEndGateFault
			db, g := openHeld(ctx, fs, hold, now, mode, true, true)
			stamps, all := endGateSeconds(endGateOld, 2*endGateBatch)
			Expect(endGateReads(
				ctx, db, telem.TimeRangeMax, cesium.ChannelKey(g.key), false,
			)).To(Equal(all.Unmarshal[int64]()))
			hold.free()
			Expect(endGateWithin("the close of the clock", g.clock.Close)).
				To(MatchError(errEndGateFault))
			Expect(endGateReads(
				ctx, db, telem.TimeRangeMax, cesium.ChannelKey(g.key), false,
			)).To(BeEmpty())
			var (
				second *writer.Writer
				kept   []int64
			)
			if again {
				second = openEndGateWriter(
					ctx, db, "again", writer.ModePersistOnly, 255, endGateOld, true,
					cesium.ChannelKey(g.idx),
				)
				Expect(second.Write(frame.NewUnary(g.idx, stamps))).To(BeTrue())
				kept = all.Unmarshal[int64]()
			}
			if syncs {
				// Each session syncs at its next commit.
				now.Advance(2 * telem.Hour.Duration())
			}
			Expect(finish(g, call)).
				To(MatchError(ContainSubstring("took back the stamps")))
			if again {
				Expect(endGateWithin("the close of the new clock", second.Close)).
					To(Succeed())
			}
			goOn(ctx, db, fs, g, kept, nil)
		},
		Entry("at the close", writer.ModePersistStream, nil, false, false),
		Entry("at a commit that syncs", writer.ModePersistStream, nil, true, false),
		Entry(
			"after an end of the domain",
			writer.ModePersistStream,
			(*endGate).end,
			false,
			false,
		),
		Entry(
			"at an end of the domain that syncs",
			writer.ModePersistStream,
			(*endGate).end,
			true,
			false,
		),
		Entry(
			"after a take of the clock",
			writer.ModePersistStream,
			(*endGate).take,
			false,
			false,
		),
		Entry(
			"at a take of the clock that syncs",
			writer.ModePersistStream,
			(*endGate).take,
			true,
			false,
		),
		Entry(
			"at the close of a session that only persists",
			writer.ModePersistOnly,
			nil,
			false,
			false,
		),
		Entry(
			"after a take of a session that only persists",
			writer.ModePersistOnly,
			(*endGate).take,
			false,
			false,
		),
		Entry(
			"at a take that syncs of a session that only persists",
			writer.ModePersistOnly,
			(*endGate).take,
			true,
			false,
		),
		Entry(
			"after an end of the domain, and a new session wrote the stamps again",
			writer.ModePersistStream,
			(*endGate).end,
			false,
			true,
		),
		Entry(
			"after a take of the clock, and a new session wrote the stamps again",
			writer.ModePersistStream,
			(*endGate).take,
			false,
			true,
		),
		Entry(
			"after a take of a session that only persists, and a new session wrote the "+
				"stamps again",
			writer.ModePersistOnly,
			(*endGate).take,
			false,
			true,
		),
	)

	// The call holds the lock of the clock while the samples of its session lack stamps
	// that the other session holds and has not committed.
	DescribeTable("Should end while the other session has not committed the stamps",
		func(
			ctx SpecContext,
			mode writer.Mode,
			call func(g *endGate) (bool, error),
			commits bool,
			stamps, samples []int64,
		) {
			fs, hold, reports := xfs.NewMem(), newSyncHold(), &endGateReports{}
			db, g := openHeld(
				ctx, fs, hold, xtime.Real, mode, false, true, reports.option(),
			)
			hold.free()
			Expect(endGateDrops(finish(g, call))).To(Equal(
				map[cesium.ChannelKey]int{cesium.ChannelKey(g.key): 2 * endGateBatch},
			))
			Expect(reports.all()).To(BeEmpty())
			if commits {
				Expect(endGateWithin("the commit of the clock", func() error {
					_, authorized, err := g.clock.Commit()
					return endGateCall("the commit of the clock", authorized, err)
				})).To(Succeed())
			}
			Expect(endGateWithin("the close of the clock", g.clock.Close)).To(Succeed())
			goOn(ctx, db, fs, g, stamps, samples)
		},
		Entry(
			"at an end of the domain, and commits them later",
			writer.ModePersistStream, (*endGate).end, true,
			[]int64{10, 11, 12, 13, 14, 15, 16, 17, 18, 19}, nil,
		),
		Entry(
			"at a take of the clock, and commits them later",
			writer.ModePersistStream, (*endGate).take, true,
			[]int64{10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24},
			[]int64{20, 21, 22, 23, 24},
		),
		Entry(
			"at a take of a session that only persists, and commits them later",
			writer.ModePersistOnly, (*endGate).take, true,
			[]int64{10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24},
			[]int64{20, 21, 22, 23, 24},
		),
		Entry(
			"at an end of the domain, and never commits them",
			writer.ModePersistStream, (*endGate).end, false, nil, nil,
		),
		Entry(
			"at a take of the clock, and never commits them",
			writer.ModePersistStream, (*endGate).take, false,
			[]int64{20, 21, 22, 23, 24}, []int64{20, 21, 22, 23, 24},
		),
		Entry(
			"at a take of a session that only persists, and never commits them",
			writer.ModePersistOnly, (*endGate).take, false,
			[]int64{20, 21, 22, 23, 24}, []int64{20, 21, 22, 23, 24},
		),
	)

	DescribeTable(
		"Should give the fault when the sync of stamps that the other session "+
			"has not committed fails",
		func(
			ctx SpecContext,
			mode writer.Mode,
			call func(g *endGate) (bool, error),
			clockFault bool,
		) {
			fs, hold := xfs.NewMem(), newSyncHold()
			hold.fault = errEndGateFault
			db, g := openHeld(ctx, fs, hold, xtime.Real, mode, false, true)
			hold.free()
			Expect(finish(g, call)).To(MatchError(errEndGateFault))
			// The session of the clock committed nothing, so a sync through the writer
			// of the session of data covers no commit of it. Only a session that only
			// persists syncs through the writer of the clock.
			closeClock := Expect(endGateWithin("the close of the clock", g.clock.Close))
			if clockFault {
				closeClock.To(MatchError(errEndGateFault))
			} else {
				closeClock.To(Succeed())
			}
			goOn(ctx, db, fs, g, nil, nil)
		},
		Entry(
			"at an end of the domain",
			writer.ModePersistStream, (*endGate).end, false,
		),
		Entry(
			"at a take of the clock",
			writer.ModePersistStream, (*endGate).take, false,
		),
		Entry(
			"at a take of a session that only persists",
			writer.ModePersistOnly, (*endGate).take, true,
		),
	)

	DescribeTable(
		"Should end while deletes of its range come in",
		func(
			ctx SpecContext,
			mode writer.Mode,
			call func(g *endGate) (bool, error),
			want int,
		) {
			fs, hold := xfs.NewMem(), newSyncHold()
			db, g := openHeld(ctx, fs, hold, xtime.Real, mode, true, true)
			hold.free()
			remove := func() error {
				return db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{
						cesium.ChannelKey(g.idx),
						cesium.ChannelKey(g.key),
					},
					nil,
					telem.TimeRange{
						Start: endGateOld * telem.SecondTS,
						End:   (endGateOld + endGateBatch) * telem.SecondTS,
					},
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
			Expect(endGateWithin("the close of the clock", g.clock.Close)).To(Succeed())
			Expect(finish(g, call)).To(Succeed())
			close(stop)
			Eventually(removed).WithTimeout(endGateLimit).Should(Receive(BeNil()))
			Expect(endGateWithin("a delete", remove)).To(Succeed())
			_, rest := endGateSeconds(endGateOld+endGateBatch, want-endGateBatch)
			goOn(ctx, db, fs, g, rest.Unmarshal[int64](), rest.Unmarshal[int64]())
		},
		Entry(
			"at an end of the domain",
			writer.ModePersistStream,
			(*endGate).end,
			2*endGateBatch,
		),
		Entry(
			"at a take of the clock",
			writer.ModePersistStream,
			(*endGate).take,
			3*endGateBatch,
		),
		Entry(
			"at a take of a session that only persists",
			writer.ModePersistOnly,
			(*endGate).take,
			3*endGateBatch,
		),
	)
})
