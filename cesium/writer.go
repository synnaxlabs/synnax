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

	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
)

// Writer writes frames to a set of channels and commits them. A Writer is not safe for
// concurrent use.
//
// The first error breaks the writer: every later call returns that error, and Close
// returns it after it releases the writer.
type Writer struct {
	// internal holds a writer for each index group, in the order of their index keys.
	internal []*idxWriter
	// autoCommit commits each index group right after Write writes it.
	autoCommit bool
	// err is the error that broke the writer.
	err    error
	closed bool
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
	// log is the writer of the pointer log layout, and nil on the old layout.
	log *logWriter
}

// ErrWriterClosed is returned by a call to a Writer that is closed.
var ErrWriterClosed = resource.NewClosedError("cesium.writer")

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
	if err != nil {
		w.err = err
	}
	return err
}

// Sync makes the commits of the writer durable. On the old layout, it persists the
// index of each channel that the writer stores, and syncs no file.
func (w *Writer) Sync() error {
	w.guard.check()
	if err := w.check(); err != nil {
		return err
	}
	if w.log != nil {
		return w.fail(w.log.sync(context.Background()))
	}
	return w.fail(w.persist())
}

// persist persists each index before the data channels it indexes, as Commit commits
// them, so a reopen never sees data that its index cannot resolve. The index of a group
// that another writer writes persists through its DB.
func (w *Writer) persist() error {
	for _, idx := range w.internal {
		if idx.writingToIdx {
			if err := idx.internal[idx.idx.ch.Key].Persist(); err != nil {
				return err
			}
		} else if err := idx.idx.db.Persist(); err != nil {
			return err
		}
		for key, u := range idx.internal {
			if key == idx.idx.ch.Key {
				continue
			}
			if err := u.Persist(); err != nil {
				return err
			}
		}
	}
	return nil
}

// Close releases the writer and makes its commits durable, as Sync does. It does not
// commit. It returns the error that broke the writer, if any, joined with any error
// from the release. A second Close returns the same error.
func (w *Writer) Close() error {
	w.guard.check()
	if w.closed {
		return w.err
	}
	w.closed = true
	if w.log != nil {
		w.err = errors.Join(w.err, w.log.close())
		return w.err
	}
	err := w.persist()
	for _, idx := range w.internal {
		err = errors.Join(err, idx.Close())
	}
	w.err = errors.Combine(w.err, err)
	return w.err
}

// Write writes fr except the channels for which skip returns true, and returns it
// without them. Each written series has its alignment set, and its time range when fr
// carries the series' index. A skipped index also skips the data channels it indexes
// in the writer. The returned bool is true when Write skipped a series of fr, and the
// next commit of that index then commits nothing. With EnableAutoCommit, Write commits
// each index group right after it writes the group, and the bool is also true when that
// commit skips. Write validates every series of fr. A call to skip with no lock held
// that returns true skips at once. Otherwise, Write calls skip again under the lock of
// the channel's claim. A nil skip skips nothing.
func (w *Writer) Write(
	ctx context.Context,
	fr Frame,
	skip func(ChannelKey) bool,
) (Frame, bool, error) {
	w.guard.check()
	if err := w.check(); err != nil {
		return Frame{}, false, err
	}
	skip = w.guardSkip(skip)
	if w.log != nil {
		fr, skipped, err := w.log.write(ctx, fr, skip)
		if err == nil && w.autoCommit {
			var commitSkipped bool
			_, commitSkipped, err = w.log.commit(ctx, skip)
			skipped = skipped || commitSkipped
		}
		if err != nil {
			return Frame{}, false, w.fail(err)
		}
		return fr, skipped, nil
	}
	var (
		err           error
		commitSkipped bool
	)
	w.excluded = w.excluded[:0]
	for _, idx := range w.internal {
		if fr, err = idx.write(skip, &w.excluded, fr); err != nil {
			return Frame{}, false, w.fail(err)
		}
		if w.autoCommit {
			_, idxSkipped, err := idx.Commit(ctx, skip)
			if err != nil {
				return Frame{}, false, w.fail(err)
			}
			commitSkipped = commitSkipped || idxSkipped
		}
	}
	return fr.ExcludeKeys(w.excluded), commitSkipped || len(w.excluded) > 0, nil
}

// Commit makes the written samples of the groups of the given indexes, or of every
// group when it names none, available to reads, except the channels for which skip
// returns true. It returns the end of the commit. The returned bool is true when it
// skipped a channel of an index with samples to commit, and the end is then zero. The
// samples of a skipped channel stay uncommitted. Commit calls skip as Write does. A nil
// skip skips nothing. A group that a write skipped since its last commit, with no later
// write landing in it, commits nothing.
func (w *Writer) Commit(
	ctx context.Context,
	skip func(ChannelKey) bool,
	indexes ...ChannelKey,
) (telem.TimeStamp, bool, error) {
	w.guard.check()
	if err := w.check(); err != nil {
		return 0, false, err
	}
	skip = w.guardSkip(skip)
	if w.log != nil {
		if len(indexes) > 0 && !slices.Contains(indexes, w.log.clock) {
			return telem.TimeStampMin, false, nil
		}
		end, skipped, err := w.log.commit(ctx, skip)
		if err != nil {
			return 0, false, w.fail(err)
		}
		return end, skipped, nil
	}
	var (
		maxTS   = telem.TimeStampMin
		skipped bool
	)
	for _, idxW := range w.internal {
		if len(indexes) > 0 && !slices.Contains(indexes, idxW.idx.ch.Key) {
			continue
		}
		ts, idxSkipped, err := idxW.Commit(ctx, skip)
		if err != nil {
			return 0, false, w.fail(err)
		}
		skipped = skipped || idxSkipped
		if ts > maxTS {
			maxTS = ts
		}
	}
	if skipped {
		return 0, true, nil
	}
	return maxTS, false, nil
}

// EndDomain commits the given indexes and the data channels they index, except the
// channels for which skip returns true, then ends their domains. The next write to an
// index starts a new domain at its first timestamp, which frees the time before that
// timestamp for another writer. Indexes the writer does not write are ignored, and an
// index with no data keeps its domains.
//
// An index group whose commit skips a channel ends nothing. EndDomain calls skip again
// under the claim lock of each channel before it ends the channel's domain, and stops
// the group at a skipped channel: the index keeps its domain, and some of its data
// channels may end theirs. It returns true when an index keeps its domain for skip. A
// nil skip skips nothing.
func (w *Writer) EndDomain(
	ctx context.Context,
	skip func(ChannelKey) bool,
	indexes ...ChannelKey,
) (bool, error) {
	w.guard.check()
	if err := w.check(); err != nil {
		return false, err
	}
	skip = w.guardSkip(skip)
	if w.log != nil {
		if !slices.Contains(indexes, w.log.clock) {
			return false, nil
		}
		kept, err := w.log.endStretch(ctx, skip)
		if err != nil {
			return false, w.fail(err)
		}
		return kept, nil
	}
	kept := false
	for _, idx := range w.internal {
		if !idx.writingToIdx || !slices.Contains(indexes, idx.idx.ch.Key) {
			continue
		}
		idxKept, err := idx.endDomain(ctx, skip)
		if err != nil {
			return false, w.fail(err)
		}
		kept = kept || idxKept
	}
	return kept, nil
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
