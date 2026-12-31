// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"context"
	"slices"
	"sync"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/files"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"golang.org/x/sync/errgroup"
)

// Writer writes frames to one clock and the channels it times, or to several such
// groups, and commits them. A Writer is not safe for concurrent use, except that a Sync
// or SyncClock can run beside one other call.
//
// Commit neither syncs a file nor waits for the log. When a commit seals a full
// segment, a write of earlier stamps or of a keyframe seals one, or the records of a
// commit fill a log entry, SyncDue fires. A caller whose writes can seal a segment must
// then call Sync: until a Sync, the files of the sealed segments stay open and the full
// entries stay in memory, up to Close.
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
	excluded []channel.Key
	// skips holds the skip predicate of the running call, which groups share.
	skips *skips
	// groups holds a writer for each group.
	groups []*groupWriter
	// adaptive is true for a writer with an adaptive group.
	adaptive bool
	// byKey holds the groups that a series of each key belongs to, for a writer of
	// several groups. It is nil for an adaptive writer, whose moves change its groups.
	byKey map[channel.Key][]*groupWriter
	// written holds the groups of the running Write, kept between calls.
	written []*groupWriter
	// due is the channel of SyncDue.
	due chan struct{}
	// writers is the owner of the writer, where a pause move picks a clock.
	writers *Writers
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
func (w *Writer) Clocks() []channel.Key {
	clocks := make([]channel.Key, 0, len(w.groups))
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

// syncWidth is the most groups of a writer that one Sync syncs at once. Most groups
// sync the files of a clock and of a data channel.
const syncWidth = files.SyncWidth / 2

// Sync makes the commits of the writer durable. It first waits until the stamps of its
// commits against the stored stamps of its clock are durable, and ends with an error
// that wraps ctx.Err() when ctx ends first: its commits then stay visible, and a later
// call syncs them. When Run stops first, the wait ends with an error that wraps
// ErrDBClosed, and the sync takes those commits back. It syncs every group, also after
// one that fails, and joins their errors. Its file and log syncs run with the writer
// free, so a Write, Commit, or EndDomain runs beside them, and one Sync of a group runs
// at a time. After a Close that runs meanwhile, it syncs no other group. It returns the
// error of a call that breaks the writer meanwhile.
func (w *Writer) Sync(ctx context.Context) error {
	w.skips.guard.Check()
	w.lock.Lock()
	defer w.lock.Unlock()
	if err := w.check(); err != nil {
		return err
	}
	var ended, failed, err error
	syncAll := func(groups []*groupWriter) error {
		// A group that fails does not keep another from turning durable.
		for _, g := range groups {
			if w.closed {
				break
			}
			if err := g.sync(ctx); waitEnded(err) {
				ended = errors.Join(ended, err)
			} else {
				failed = errors.Join(failed, err)
			}
		}
		return failed
	}
	if groups := w.groups; len(groups) == 1 {
		err = syncAll(groups)
	} else {
		w.lock.release(func() {
			var beside errgroup.Group
			beside.SetLimit(syncWidth)
			for len(groups) > 0 {
				// A group that a move made is behind the group that its keys left, and
				// syncs after it, since the log must hold their older samples first.
				end := 1
				for end < len(groups) && groups[end].moved() {
					end++
				}
				chain := groups[:end]
				groups = groups[end:]
				beside.Go(func() error {
					w.lock.Lock()
					defer w.lock.Unlock()
					return syncAll(chain)
				})
			}
			err = beside.Wait()
		})
	}
	if err != nil {
		return w.fail(errors.Join(failed, ended))
	}
	// A takeover can take back the commits of a group and break the writer meanwhile. A
	// Close after it ends this sync before it reaches that group.
	return errors.Join(w.err, ended)
}

// SyncClock makes the commits of the writer on clock durable, as Sync does for every
// clock. Another session can call it while the session of the writer uses the writer,
// as the SyncClock of a Group that writes data against the stamps of clock. It syncs
// nothing when the writer has no group of clock. While a Close runs, it syncs each
// group of clock that is not closed yet and waits for no other group, so two writers
// that close can sync each other. An error other than the end of ctx breaks the writer,
// and the next call of its session, or the Close that runs, then returns it.
func (w *Writer) SyncClock(ctx context.Context, clock channel.Key) error {
	w.skips.guard.Check()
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

// SyncDue returns a channel that receives a value when the writer holds work that only
// a Sync releases: a sealed segment, or log records that fill an entry.
// It holds one value at most, and a Sync after a receive releases all of the work.
func (w *Writer) SyncDue() <-chan struct{} { return w.due }

// eachGroup calls f for each group. An error breaks the writer at once.
func (w *Writer) eachGroup(f func(*groupWriter) error) error {
	for _, g := range w.groups {
		if err := f(g); err != nil {
			return w.fail(err)
		}
	}
	return nil
}

// Close releases the writer and makes its commits durable, as Sync does. It drops the
// samples that no commit stored. It does not wait for the stamps of its commits against
// the stored stamps of a clock. When they are still not durable after SyncClock, it
// takes back the commits that no sync made durable, and returns an error. Close returns
// the error that broke the writer, if any, joined with any error from the release. A
// second Close returns the same error. Close calls SyncClock and reports its history
// changes on ctx.
func (w *Writer) Close(ctx context.Context) error {
	w.skips.guard.Check()
	w.lock.Lock()
	defer w.lock.Unlock()
	if w.closed {
		return w.err
	}
	w.closed = true
	w.closing = true
	for _, g := range w.groups {
		// A SyncClock can set err while a group waits with the lock released.
		err := g.close(ctx)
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
// channel that another writer claims. A writer of channels without their clock fails at
// a frame that holds a series of the clock, also when skip returns true for the clock.
// A call to skip with no lock held that returns true skips at once. Otherwise, Write
// calls skip again under the lock of the channel's claim. A nil skip skips nothing. A
// frame that one group refuses stores no sample in any group.
//
// A group with TimeOf finds the stored sample of its source at each time of the frame.
// When the source holds none at one of them, or when the times do not go forward, Write
// fails with an error that wraps validate.ErrValidation and names the time. A writer of
// channels without their clock places its samples on the next visible stamps of the
// clock, one each from the stamp of its start on, and fails when the clock holds fewer.
// Both refusals store nothing in any group and leave the writer open. A write of a
// group with TimeOf that goes on to another clock commits the samples before it. When a
// storage fault or a delete of that clock then fails the write, the samples up to there
// stay stored at their times, and the writer ends.
func (w *Writer) Write(
	ctx context.Context,
	fr channel.Frame,
	skip func(channel.Key) bool,
) (channel.Frame, bool, error) {
	w.skips.guard.Check()
	w.lock.Lock()
	defer w.lock.Unlock()
	if err := w.check(); err != nil {
		return channel.Frame{}, false, err
	}
	w.skips.begin(skip, true)
	return w.writeGroups(ctx, fr)
}

// indexGroups fills byKey.
func (w *Writer) indexGroups() {
	if w.adaptive || len(w.groups) == 1 {
		return
	}
	w.byKey = make(map[channel.Key][]*groupWriter)
	for i, g := range w.groups {
		g.position = i
		for _, lk := range g.keys {
			w.byKey[lk.ch.Key] = append(w.byKey[lk.ch.Key], g)
		}
		if k := g.timesKey(); g.byKey[k] == nil {
			w.byKey[k] = append(w.byKey[k], g)
		}
	}
}

// groupsOf returns the groups that the running Write of fr writes, in the order of the
// writer. A writer of many groups can get a frame for each, so a Write must not visit
// them all.
func (w *Writer) groupsOf(fr channel.Frame) []*groupWriter {
	if w.byKey == nil {
		return w.groups
	}
	w.written = w.written[:0]
	for i, k := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		for _, g := range w.byKey[k] {
			if g.seen != w.writes {
				g.seen = w.writes
				w.written = append(w.written, g)
			}
		}
	}
	slices.SortFunc(w.written, func(a, b *groupWriter) int {
		return a.position - b.position
	})
	return w.written
}

// writeGroups writes fr as Write does. Each step runs for every group of fr before the
// next one, so a frame that one group refuses stores no sample in any group.
func (w *Writer) writeGroups(
	ctx context.Context,
	fr channel.Frame,
) (channel.Frame, bool, error) {
	w.writes++
	fr, cut := w.adaptFrame(fr)
	groups := w.groupsOf(fr)
	// A plan that waits releases the lock, and a takeover can then take a key of the
	// frame, so the checks start again. The next plan waits again only for a sync that
	// started meanwhile. A pause move checks the frame again.
	counted := false
	for waits := -1; waits != w.lock.waits; {
		waits = w.lock.waits
		err := w.prepareGroups(ctx, fr, groups)
		if err == nil && !counted && waits == w.lock.waits {
			counted = true
			var moved bool
			if fr, moved, err = w.movePauses(ctx, fr); moved {
				groups, waits = w.groups, -1
			}
		}
		if err != nil {
			for _, g := range groups {
				g.dropPlan()
			}
			return channel.Frame{}, false, err
		}
	}
	for _, g := range groups {
		if err := g.claim(ctx); err != nil {
			return channel.Frame{}, false, w.failUnlessLate(err)
		}
	}
	partial := cut
	for _, g := range groups {
		var (
			skipped bool
			err     error
		)
		if fr, skipped, err = g.write(ctx, fr); err != nil {
			return channel.Frame{}, false, w.fail(err)
		}
		partial = partial || skipped
	}
	fr = w.wrote(fr)
	if !w.autoCommit {
		return fr, partial, nil
	}
	w.skips.kept = false
	_, skipped, err := w.commitGroups(ctx)
	if err != nil {
		return channel.Frame{}, false, err
	}
	return fr, partial || skipped, nil
}

// prepareGroups claims the free keys of fr, a frame of groups, checks fr, places its
// samples, and plans the moves of each group with a source.
func (w *Writer) prepareGroups(
	ctx context.Context,
	fr channel.Frame,
	groups []*groupWriter,
) error {
	for _, g := range groups {
		err := g.claimWanted(ctx, fr)
		if errors.Is(err, errTakeOver) {
			return w.fail(err)
		} else if err != nil {
			return err
		}
	}
	for _, g := range groups {
		if err := g.check(fr); err != nil {
			return w.failUnlessLate(err)
		}
	}
	for _, g := range groups {
		if err := g.place(); err != nil {
			return err
		}
	}
	for _, g := range groups {
		if err := g.planMoves(ctx); waitEnded(err) {
			return err
		} else if err != nil {
			return w.fail(err)
		}
	}
	return nil
}

// commitGroups commits each group, and returns the latest end of their commits. A group
// commits nothing after a write that skipped one of its keys and landed in none, unless
// a later write landed in it.
func (w *Writer) commitGroups(ctx context.Context) (telem.TimeStamp, bool, error) {
	var end telem.TimeStamp
	var partial bool
	err := w.eachGroup(func(g *groupWriter) error {
		if g.writeSkipped {
			g.writeSkipped = false
			end = max(end, g.lastCommit)
			return nil
		}
		at, skipped, err := g.commit(ctx, w.skips)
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
// committed, and the groups after it do not commit. A group commits the samples from a
// keyframe that starts a new file after its other samples, so a failure there keeps the
// others committed.
//
// A commit of samples on the stored stamps of a clock fails when the clock no longer
// stores those stamps, since a failed sync takes them back.
func (w *Writer) Commit(
	ctx context.Context,
	skip func(channel.Key) bool,
) (telem.TimeStamp, bool, error) {
	w.skips.guard.Check()
	w.lock.Lock()
	defer w.lock.Unlock()
	if err := w.check(); err != nil {
		return 0, false, err
	}
	w.skips.begin(skip, false)
	end, skipped, err := w.commitGroups(ctx)
	if err != nil {
		return 0, false, err
	}
	return end, skipped, nil
}

// EndDomain commits each clock of the writer and the data channels it indexes, except
// the channels for which skip returns true, then ends their domains. The next write
// starts a new domain at its first timestamp, which frees the time before that
// timestamp for another writer. A clock that the writer does not write, or that has no
// data, keeps its domains.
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
	skip func(channel.Key) bool,
	clocks ...channel.Key,
) (bool, error) {
	w.skips.guard.Check()
	w.lock.Lock()
	defer w.lock.Unlock()
	if err := w.check(); err != nil {
		return false, err
	}
	w.skips.begin(skip, false)
	var partial bool
	if err := w.eachGroup(func(g *groupWriter) error {
		if len(clocks) > 0 && !slices.Contains(clocks, g.named()) {
			return nil
		}
		// A key with no samples to commit can lose control during the call, so skip
		// decides again for each key before the end.
		kept, err := g.endStretch(ctx, w.skips, w.skips)
		partial = partial || kept
		return err
	}); err != nil {
		return false, err
	}
	return partial, nil
}
