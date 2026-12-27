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

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// DeletePreview is what a delete takes, by an estimate from the records of the samples.
type DeletePreview struct {
	// Size is the disk space of the samples that the delete takes, each byte once.
	Size telem.Size
	// Freed is the disk space that returns once Run removed and rewrote the files that
	// the delete leaves with little or no data. It counts what earlier deletes left in
	// them, so it can be more than Size.
	Freed telem.Size
	// Inside holds the part of Size in each time range of inside.
	Inside []telem.Size
}

// PreviewDelete returns what a DeleteTimeRange of keys and clocks over each of
// timeRanges takes and frees, and how much of it lies in each of inside. It deletes
// nothing, claims nothing, and never makes a write wait. It reads the records of the
// samples and no sample, so it estimates a time range that starts or ends inside a
// stretch of samples. It counts the samples that a delete keeps for a recording or for
// later video as deleted.
//
// It returns the errors of DeleteTimeRange for a key, a time range, a closed DB, and a
// pending recovery entry, but not the refusals of a delete that a writer or the use of
// an index causes. It returns an error that wraps ErrPartReadFailed when it cannot read
// a part that can hold samples of the delete, or any part when it counts clocks, since
// that part can hold samples that use their stamps.
func (db *DB) PreviewDelete(
	ctx context.Context,
	keys, clocks []ChannelKey,
	timeRanges, inside []telem.TimeRange,
) (DeletePreview, error) {
	db.guard.check()
	if err := db.waitForRanges(ctx, slices.Concat(timeRanges, inside)); err != nil {
		return DeletePreview{}, err
	}
	c := deleteCount{
		e:       db.engine,
		inside:  inside,
		preview: DeletePreview{Inside: make([]telem.Size, len(inside))},
		olds:    make(map[oldFile]*oldDelete),
	}
	if len(timeRanges) == 0 {
		return c.preview, nil
	}
	whole := timeRanges[0]
	for _, tr := range timeRanges[1:] {
		whole = whole.Union(tr)
	}
	keys, clocks, _, err := db.readRangeDelete(keys, clocks, whole)
	if err != nil {
		return DeletePreview{}, err
	}
	count := db.engine.register()
	defer db.engine.unregister(count)
	var (
		unread bool
		fail   = func(ChannelKey) { unread = true }
		split  = newTimeSplit(timeRanges, inside)
	)
	slices.Sort(keys)
	if len(clocks) == 0 {
		err = db.eachRecord(ctx, keys, func(key ChannelKey, seg state.Segment) {
			c.add(split, key, seg)
		}, fail)
	} else {
		err = db.eachDeleted(ctx, &c, split, keys, clocks, timeRanges, fail)
	}
	if err != nil {
		return DeletePreview{}, err
	}
	if unread {
		return DeletePreview{}, errors.Wrap(
			ErrPartReadFailed, "failed to find the samples that the delete takes",
		)
	}
	c.close(split)
	if err = c.addOldFiles(); err != nil {
		return DeletePreview{}, err
	}
	return c.preview, nil
}

// eachDeleted counts in c the records of keys, and those of clocks in the parts of
// timeRanges whose stamps keys use and no other key does.
func (db *DB) eachDeleted(
	ctx context.Context,
	c *deleteCount,
	split *timeSplit,
	keys, clocks []ChannelKey,
	timeRanges []telem.TimeRange,
	unread func(key ChannelKey),
) error {
	type use struct {
		stamps []state.Segment
		others []telem.TimeRange
		taken  bool
	}
	uses := make(map[ChannelKey]*use, len(clocks))
	for _, clock := range clocks {
		uses[clock] = &use{}
	}
	if err := db.eachRecord(
		ctx,
		db.liveKeys(),
		func(key ChannelKey, seg state.Segment) {
			u := uses[seg.Clock]
			switch _, ok := slices.BinarySearch(keys, key); {
			case ok:
				if c.add(split, key, seg) && u != nil {
					u.taken = true
				}
			case u == nil:
			case key == seg.Clock:
				u.stamps = append(u.stamps, seg)
			default:
				for _, p := range seg.Pointers.All() {
					u.others = append(
						u.others,
						telem.TimeRange{Start: p.First, End: p.Last + 1},
					)
				}
			}
		},
		unread,
	); err != nil {
		return err
	}
	for clock, u := range uses {
		if !u.taken {
			continue
		}
		free := newTimeSplit(telem.SubtractTimeRanges(timeRanges, u.others), c.inside)
		for _, seg := range u.stamps {
			c.add(free, clock, seg)
		}
		c.close(free)
	}
	return nil
}

// deleteCount adds up what a delete takes and frees.
type deleteCount struct {
	e       *engine
	inside  []telem.TimeRange
	preview DeletePreview
	// olds holds the old data files of the counted records.
	olds map[oldFile]*oldDelete
}

// oldDelete is what a delete does to an old data file.
type oldDelete struct {
	// shrinks is how much smaller the delete makes the copies of its segments.
	shrinks telem.Size
	// left is true when the delete leaves a sample in the file, and stays when the
	// compactor does not copy the file.
	left, stays bool
}

// add counts the delete of the counted time ranges of split from seg, a record of key,
// and reports whether it takes samples.
func (c *deleteCount) add(split *timeSplit, key ChannelKey, seg state.Segment) bool {
	_, live := c.e.diskSizes(key, seg)
	taken := split.add(seg.Pointers, live)
	c.preview.Size += taken
	if seg.File == 0 && taken == 0 {
		return false
	}
	bytes := int64(seg.Pointers.Size())
	left := bytes - int64(scale(uint64(bytes), uint64(taken), uint64(live)))
	if seg.File == 0 {
		c.preview.Freed += c.e.freed(key, seg, left)
		return true
	}
	f := oldFile{key: key, n: seg.File}
	old := c.olds[f]
	if old == nil {
		old = &oldDelete{}
		c.olds[f] = old
	}
	_, copied := c.e.state.OldCandidate(key, seg)
	old.stays = old.stays || !copied
	old.left = old.left || taken < live
	old.shrinks += c.e.copySize(key, seg, bytes) - c.e.copySize(key, seg, left)
	return taken > 0
}

// close adds the sizes of split, which counted its last record, to the preview.
func (c *deleteCount) close(split *timeSplit) {
	for i, tr := range c.inside {
		c.preview.Inside[i] += split.in(tr)
	}
}

// addOldFiles counts what the delete frees of the old data files: what it takes out of
// the copy of each file that the compactor copies, and each other file that it leaves
// with no sample.
func (c *deleteCount) addOldFiles() error {
	for f, old := range c.olds {
		switch {
		case !old.stays:
			c.preview.Freed += old.shrinks
		case !old.left:
			size, err := c.e.oldFileSize(f)
			if err != nil {
				return err
			}
			c.preview.Freed += size
		}
	}
	return nil
}

// freed returns the disk space that a delete from seg, a segment of key in a file of
// its own, frees when it leaves left stream bytes of its samples. It leaves out what a
// rewrite frees without the delete.
func (e *engine) freed(key ChannelKey, seg state.Segment, left int64) telem.Size {
	com := e.files.committed(key, seg)
	before, after := com.Length, int64(0)
	if seg.Part == 0 {
		before = e.state.RewrittenLength(&seg, int64(seg.Pointers.Size()))
	}
	if left > 0 {
		after = e.state.RewrittenLength(&seg, left)
	}
	return telem.Size(com.FileOffset(before) - com.FileOffset(after))
}
