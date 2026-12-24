// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	"slices"
	"sync"

	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
)

// Writer writes frames to one clock and the channels it times, or to several such
// groups, and commits them. A Writer is not safe for concurrent use, except that a Sync
// or SyncClock can run beside one other call.
//
// Commit neither syncs a file nor waits for the log. When a commit seals a full
// segment, a write of earlier stamps seals one, or the records of a commit fill a log
// entry, SyncDue fires. A caller whose writes can seal a segment must then call Sync:
// until a Sync, the files of the sealed segments stay open and the full entries stay in
// memory, up to Close.
//
// The first error breaks the writer: every later call returns that error, and Close
// returns it after it releases the writer. The end of ctx in a wait for stamps does not
// break it, and neither does a LateError.
type Writer struct {
	// lock guards the writer against a Takeover and a SyncClock of another session. The
	// groups share it.
	lock *writerLock
	// order is the place of the writer in the lock order of a Takeover.
	order uint64
	// autoCommit commits each Write right after it writes.
	autoCommit bool
	// err is the error that broke the writer.
	err    error
	closed bool
	// closing is true while a Close closes the groups, which can release the lock.
	closing bool
	// writes counts the Writes. A pause marks the Write that found it, since a Write
	// can check a frame more than once.
	writes int
	// excluded holds the keys that a Write leaves out, kept between calls so that a
	// write that skips allocates nothing.
	excluded []ChannelKey
	// guard catches a skip predicate that calls into Cesium.
	guard *skipGuard
	// skip is the predicate of the running Write, Commit, or EndDomain, which guarded
	// calls.
	skip func(ChannelKey) bool
	// guarded calls skip with the goroutine marked. It is nil in a release build.
	guarded func(ChannelKey) bool
	// groups holds a writer for each group.
	groups []*logWriter
	// due is the channel of SyncDue.
	due chan struct{}
	// db is the DB of the writer, where a pause move picks a clock.
	db *DB
}

// writerLock is the lock of one Writer.
type writerLock struct {
	sync.Mutex
	// waits counts the releases for a wait. The lock guards it.
	waits int
}

// release calls f with the lock released. The caller holds the lock, and reads what the
// lock guards again after it.
func (l *writerLock) release(f func()) {
	l.waits++
	l.Unlock()
	defer l.Lock()
	f()
}

// ErrWriterClosed is returned by a call to a Writer that is closed.
var ErrWriterClosed = resource.NewClosedError("cesium.writer")

// Clocks returns the clock of each group of the writer, in the order of its config. A
// clock that the open picked has no channel. The clock of a group with TimeOf is that
// of the source at the start, also after the source moves to another clock. SyncClock
// and EndDomain name each group by the clock that Clocks returns for it.
func (w *Writer) Clocks() []ChannelKey {
	clocks := make([]ChannelKey, 0, len(w.groups))
	for _, g := range w.groups {
		if !g.moved() {
			clocks = append(clocks, g.named())
		}
	}
	return clocks
}

// check returns the error that a call to the writer must return before it runs.
func (w *Writer) check() error {
	if w.err != nil {
		return w.err
	}
	if w.closed {
		return ErrWriterClosed
	}
	return nil
}

// fail breaks the writer with err when err is not nil, and returns err. Callers run
// check first.
func (w *Writer) fail(err error) error {
	if w.closing {
		w.err = errors.Join(w.err, err)
	} else if err != nil {
		w.err = err
	}
	return err
}

// failUnlessLate breaks the writer as fail does, except with a LateError.
func (w *Writer) failUnlessLate(err error) error {
	if _, late := errors.AsType[LateError](err); late {
		return err
	}
	return w.fail(err)
}

// Sync makes the commits of the writer durable. It first waits until the stamps of its
// commits against the stored stamps of its clock are durable, and ends with an error
// that wraps ctx.Err() when ctx ends first: its commits then stay visible, and a later
// call syncs them. When Run stops first, the wait ends with an error that wraps
// ErrDBClosed, and the sync takes those commits back. It syncs every group, also after
// one that fails, and joins their errors. Its file and log syncs run with the writer
// free, so a Write, Commit, or EndDomain runs beside them, and one Sync of a group runs
// at a time. After a Close that runs meanwhile, it syncs no other group.
func (w *Writer) Sync(ctx context.Context) error {
	w.guard.check()
	w.lock.Lock()
	defer w.lock.Unlock()
	if err := w.check(); err != nil {
		return err
	}
	// A group that fails does not keep the groups after it from turning durable.
	var ended, failed error
	for _, g := range w.groups {
		if w.closed {
			break
		}
		if err := g.sync(ctx); waitEnded(err) {
			ended = errors.Join(ended, err)
		} else {
			failed = errors.Join(failed, err)
		}
	}
	if failed != nil {
		return w.fail(errors.Join(failed, ended))
	}
	return ended
}

// SyncClock makes the commits of the writer on clock durable, as Sync does for every
// clock. Another session can call it while the session of the writer uses the writer,
// as the SyncClock of a Group that writes data against the stamps of clock. It syncs
// nothing when the writer has no group of clock. While a Close runs, it syncs each
// group of clock that is not closed yet and waits for no other group, so two writers
// that close can sync each other. An error other than the end of ctx breaks the writer,
// and the next call of its session, or the Close that runs, then returns it.
func (w *Writer) SyncClock(ctx context.Context, clock ChannelKey) error {
	w.guard.check()
	w.lock.Lock()
	defer w.lock.Unlock()
	if err := w.check(); err != nil && !w.closing {
		return err
	}
	var ended, failed error
	for _, g := range w.groups {
		if g.closed || g.named() != clock {
			continue
		}
		if err := g.sync(ctx); waitEnded(err) {
			ended = errors.Join(ended, err)
		} else {
			failed = errors.Join(failed, err)
		}
	}
	if failed != nil {
		return w.fail(errors.Join(failed, ended))
	}
	return ended
}

// Uncommitted returns each channel with samples that no commit stored, which a Close
// drops. For a writer that stores nothing, that is each channel that it wrote. It does
// not name the samples that Close reports with an error.
func (w *Writer) Uncommitted() []ChannelKey {
	w.guard.check()
	w.lock.Lock()
	defer w.lock.Unlock()
	var keys []ChannelKey
	for _, g := range w.groups {
		for _, lk := range g.keys {
			// A writer of data keeps the samples before its first place in no range.
			unplaced := g.unstored || (g.stamps != nil && g.stamps.unplaced > 0)
			if len(lk.ranges) > 0 || (unplaced && lk.frame > 0) {
				keys = append(keys, lk.ch.Key)
			}
		}
	}
	return keys
}

// SyncDue returns a channel that receives a value when the writer holds work that only
// a Sync releases: a sealed segment, or log records that fill an entry.
// It holds one value at most, and a Sync after a receive releases all of the work.
func (w *Writer) SyncDue() <-chan struct{} { return w.due }

// eachGroup calls f for each group. An error breaks the writer at once.
func (w *Writer) eachGroup(f func(*logWriter) error) error {
	for _, g := range w.groups {
		if err := f(g); err != nil {
			return w.fail(err)
		}
	}
	return nil
}

// Close releases the writer and makes its commits durable, as Sync does. A writer of
// data channels without their clock first commits each channel through the samples that
// its last commit asked to store, as far as the clock stamps them. A commit asks for
// each channel that it does not skip. Close returns an error that wraps
// ErrSamplesDropped for the asked samples that the clock does not stamp, and for those
// that a takeover or a take of the clock dropped. A broken writer stores none of them.
// A sample that Close drops streamed with an alignment that a later stamp of the clock
// can take, and Close does not wait for the stamps of its commits against the stored
// stamps of the clock. When they are still not durable after SyncClock, it takes back
// the commits that no sync made durable, and returns an error. Close returns the error
// that broke the writer, if any, joined with any error from the release. A second Close
// returns the same error. Close calls SyncClock and reports its history changes on ctx.
func (w *Writer) Close(ctx context.Context) error {
	w.guard.check()
	w.lock.Lock()
	defer w.lock.Unlock()
	if w.closed {
		return w.err
	}
	w.closed = true
	broken := w.err != nil
	w.closing = true
	for _, g := range w.groups {
		// A SyncClock can set err while a group waits with the lock released.
		err := g.close(ctx, broken)
		g.closed, w.err = true, errors.Join(w.err, err)
	}
	w.closing = false
	return w.err
}

// Write writes fr except the channels for which skip returns true, and returns it
// without them. Each written series has its alignment set, and its time range when fr
// carries the series' index. A skipped index also skips the data channels it indexes in
// the writer. The returned bool is true when Write skipped a series of fr. With
// EnableAutoCommit, Write commits right after it writes, and the bool is also true when
// that commit skips. Write validates the series of the channels of the writer, and
// returns the series of other channels unwritten. A Write of a frame with a series of a
// channel that another writer claims, and that skip does not skip, fails with that
// claim's HeldError, writes nothing, and leaves the writer open. DB.Takeover moves the
// channel to the writer. Write claims such a channel itself once its holder closed, and
// goes on with the open segment that the holder left. Write asks skip once for a
// channel that another writer claims. A writer of channels without their clock takes
// its clock at the first write that holds a series of it, unless skip returns true for
// the clock. The take commits the samples that the writer wrote before, of every
// channel and with no skip, then claims the clock. It fails where that commit fails, or
// where an open of the clock at the write's first stamp fails. The writer took its
// clock when Write returns no error and a frame that holds a series of the clock,
// except for a Streamed writer that has not taken it: its frame holds the stored stamps
// of its samples as series of the clock. Write fails with ErrSamplesDropped, and keeps
// no sample of the frame, when the writer keeps samples with no stamps and the frame
// would pass the limit of such samples. Skip refused the take when Write returns true
// and a frame that holds no series of the channels of the writer. A call to skip with
// no lock held that returns true skips at once. Otherwise, Write calls skip again under
// the lock of the channel's claim. A nil skip skips nothing. A frame that one group
// refuses stores no sample in any group.
func (w *Writer) Write(
	ctx context.Context,
	fr Frame,
	skip func(ChannelKey) bool,
) (Frame, bool, error) {
	w.guard.check()
	w.lock.Lock()
	defer w.lock.Unlock()
	if err := w.check(); err != nil {
		return Frame{}, false, err
	}
	return w.writeGroups(ctx, fr, w.guardSkip(skip))
}

// writeGroups writes fr as Write does. Each step runs for every group before the next
// one, so a frame that one group refuses stores no sample in any group.
func (w *Writer) writeGroups(
	ctx context.Context,
	fr Frame,
	skip func(ChannelKey) bool,
) (Frame, bool, error) {
	w.writes++
	fr, cut := w.adaptFrame(fr, skip)
	// A plan that waits releases the lock, and a takeover can then take a key of the
	// frame, so the checks start again. The next plan waits again only for a sync that
	// started meanwhile. A pause move checks the frame again.
	counted := false
	for waits := -1; waits != w.lock.waits; {
		waits = w.lock.waits
		err := w.prepareGroups(ctx, fr, skip)
		if err == nil && !counted && waits == w.lock.waits {
			counted = true
			var moved bool
			if fr, moved, err = w.movePauses(ctx, fr); moved {
				waits = -1
			}
		}
		if err != nil {
			for _, g := range w.groups {
				g.dropPlan()
			}
			return Frame{}, false, err
		}
	}
	for _, g := range w.groups {
		if err := g.claim(ctx); err != nil {
			return Frame{}, false, w.failUnlessLate(err)
		}
	}
	partial := cut
	for _, g := range w.groups {
		var (
			skipped bool
			err     error
		)
		if fr, skipped, err = g.write(ctx, fr); err != nil {
			return Frame{}, false, w.fail(err)
		}
		partial = partial || skipped
	}
	fr = w.wrote(fr)
	if !w.autoCommit {
		return fr, partial, nil
	}
	_, skipped, err := w.commitGroups(ctx, skip)
	if err != nil {
		return Frame{}, false, err
	}
	return fr, partial || skipped, nil
}

// prepareGroups claims the free keys of fr, checks fr, settles each group, and plans
// the moves of each group with a source.
func (w *Writer) prepareGroups(
	ctx context.Context,
	fr Frame,
	skip func(ChannelKey) bool,
) error {
	for _, g := range w.groups {
		err := g.skipHeld(ctx, fr, g.skipFor(skip, true))
		if errors.Is(err, errTakeOver) {
			return w.fail(err)
		} else if err != nil {
			return err
		}
	}
	for _, g := range w.groups {
		if err := g.check(fr); err != nil {
			return w.failUnlessLate(err)
		}
	}
	for _, g := range w.groups {
		if err := g.settle(ctx); err != nil {
			return w.fail(err)
		}
	}
	for _, g := range w.groups {
		if err := g.refuse(ctx, fr); errors.Is(err, ErrSamplesDropped) {
			return err
		} else if err != nil {
			return w.fail(err)
		}
	}
	for _, g := range w.groups {
		if err := g.planMoves(ctx); waitEnded(err) {
			return err
		} else if err != nil {
			return w.fail(err)
		}
		// The commit of a move can drop samples.
		if g.passed {
			if err := g.refusePassed(fr); err != nil {
				return err
			}
		}
	}
	return nil
}

// commitGroups commits each group, and returns the latest end of their commits. A group
// commits nothing after a write that skipped one of its keys and landed in none, unless
// a later write landed in it.
func (w *Writer) commitGroups(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	var end telem.TimeStamp
	var partial bool
	err := w.eachGroup(func(g *logWriter) error {
		skip := g.skipFor(skip, false)
		g.ask(skip)
		if g.writeSkipped {
			g.writeSkipped = false
			end = max(end, g.lastCommit)
			return nil
		}
		at, skipped, err := g.commit(ctx, skip)
		end, partial = max(end, at), partial || skipped
		return err
	})
	return end, partial, err
}

// Commit makes the written samples of the writer available to reads, except the
// channels for which skip returns true. It returns the end of the commit, or the latest
// end of the groups of a writer of several groups, which commit one by one. With
// nothing to commit, it returns the end of the last commit, or the start of the writer
// before its first commit. The returned bool is true when it skipped a channel of an
// index with samples to commit. The end is then the end of the last commit, or the
// start of the writer before its first commit. The samples of a skipped channel stay
// uncommitted, and a later commit that does not skip the channel stores them. A nil
// skip skips nothing. After a write that skipped a channel and landed in no channel of
// its index, the next commit commits nothing of that index, unless a later write landed
// in one of its channels. When the commit of a group fails, the groups before it stay
// committed, and the groups after it do not commit.
//
// A writer of data channels without their clock places its samples on the stamps of the
// clock, one each, and past the stamps that the clock holds on the alignments that its
// writer stamps next. A commit stores the samples of each channel that it does not skip
// from the first on, as far as the clock stamps them, and keeps the rest for a later
// commit. With none of them stamped, it returns as with nothing to commit. When the
// clock does not stamp the start of the writer yet, the first sample takes the
// alignment of the stamp that equals the start among the stamps that the writer of the
// clock whose claim holds the start wrote and did not commit, or else the next
// alignment of that writer, and a commit stores no sample until the clock stamps the
// start there. With no such writer, the samples of each write until one finds the stamp
// of the start or such a writer stream with an alignment that is never stored. The
// writer keeps them and stores them once the clock stores their stamps. Close drops the
// samples that are still not stamped, and returns ErrSamplesDropped for them. The
// commit fails when the start lies inside the stamps of the clock and is not a stamp.
func (w *Writer) Commit(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	w.guard.check()
	w.lock.Lock()
	defer w.lock.Unlock()
	if err := w.check(); err != nil {
		return 0, false, err
	}
	end, skipped, err := w.commitGroups(ctx, w.guardSkip(skip))
	if err != nil {
		return 0, false, err
	}
	return end, skipped, nil
}

// EndDomain commits each clock of the writer and the data channels it indexes, except
// the channels for which skip returns true, then ends their domains. An end also stores
// the samples that other writers of a channel wrote in the domain and that the clock
// stamps. The next write starts a new domain at its first timestamp, which frees the
// time before that timestamp for another writer. A clock that the writer does not
// write, or that has no data, keeps its domains.
//
// A commit that skips a channel ends nothing on its clock. EndDomain calls skip again
// under the claim lock of each channel before it ends the channel's domain, and stops
// that clock at a skipped channel: the clock keeps its domain, and some of its data
// channels may end theirs. When a clock has stamps to commit and skip holds it, no
// channel of that clock ends. A skip on one clock does not stop the other clocks. It
// returns true when any clock keeps its domain for skip. A nil skip skips nothing.
// Clocks limit the end to the groups of those clocks, and the other groups neither
// commit nor end.
func (w *Writer) EndDomain(
	ctx context.Context,
	skip func(ChannelKey) bool,
	clocks ...ChannelKey,
) (bool, error) {
	w.guard.check()
	w.lock.Lock()
	defer w.lock.Unlock()
	if err := w.check(); err != nil {
		return false, err
	}
	skip = w.guardSkip(skip)
	var partial bool
	if err := w.eachGroup(func(g *logWriter) error {
		if len(clocks) > 0 && !slices.Contains(clocks, g.named()) {
			return nil
		}
		// A key with no samples to commit can lose control during the call, so skip
		// decides again for each key before the end.
		skip := g.skipFor(skip, false)
		g.ask(skip)
		kept, err := g.endStretch(ctx, skip, skip)
		partial = partial || kept
		return err
	}); err != nil {
		return false, err
	}
	return partial, nil
}

// guardSkip returns skip, called with the goroutine marked in a test build.
func (w *Writer) guardSkip(skip func(ChannelKey) bool) func(ChannelKey) bool {
	if !invariants.Enabled || skip == nil {
		return skip
	}
	w.skip = skip
	return w.guarded
}

// callSkip calls the skip of the running Write, Commit, or EndDomain with the goroutine
// marked.
func (w *Writer) callSkip(key ChannelKey) bool {
	id := w.guard.enter()
	defer w.guard.leave(id)
	return w.skip(key)
}
