// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remove

import (
	"context"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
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

// PreviewDelete counts what a delete of timeRanges takes, as DB.PreviewDelete does.
func PreviewDelete(
	ctx context.Context,
	r *read.Reads,
	keys, clocks []channel.Key,
	timeRanges, inside []telem.TimeRange,
) (DeletePreview, error) {
	if err := r.E.WaitForRanges(ctx, slices.Concat(timeRanges, inside)); err != nil {
		return DeletePreview{}, err
	}
	c := deleteCount{
		e:       r.E,
		inside:  inside,
		preview: DeletePreview{Inside: make([]telem.Size, len(inside))},
		olds:    make(map[store.OldFile]*oldDelete),
	}
	if len(timeRanges) == 0 {
		return c.preview, nil
	}
	whole := timeRanges[0]
	for _, tr := range timeRanges[1:] {
		whole = whole.Union(tr)
	}
	keys, clocks, _, err := readRangeDelete(r.E, keys, clocks, whole)
	if err != nil {
		return DeletePreview{}, err
	}
	count := r.E.Register()
	defer r.E.Unregister(count)
	var (
		unread bool
		fail   = func(channel.Key) { unread = true }
		split  = read.NewTimeSplit(timeRanges, inside)
	)
	slices.Sort(keys)
	if len(clocks) == 0 {
		err = r.EachRecord(ctx, keys, func(key channel.Key, seg state.Segment) {
			c.add(split, key, seg)
		}, fail)
	} else {
		err = eachDeleted(ctx, r, &c, split, keys, clocks, timeRanges, fail)
	}
	if err != nil {
		return DeletePreview{}, err
	}
	if unread {
		return DeletePreview{}, errors.Wrap(
			checkpoint.ErrPartReadFailed,
			"failed to find the samples that the delete takes",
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
func eachDeleted(
	ctx context.Context,
	r *read.Reads,
	c *deleteCount,
	split *read.TimeSplit,
	keys, clocks []channel.Key,
	timeRanges []telem.TimeRange,
	unread func(key channel.Key),
) error {
	type use struct {
		stamps []state.Segment
		others []telem.TimeRange
		taken  bool
	}
	uses := make(map[channel.Key]*use, len(clocks))
	for _, clock := range clocks {
		uses[clock] = &use{}
	}
	if err := r.EachRecord(
		ctx,
		r.E.LiveKeys(),
		func(key channel.Key, seg state.Segment) {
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
		free := read.NewTimeSplit(
			telem.SubtractTimeRanges(timeRanges, u.others),
			c.inside,
		)
		for _, seg := range u.stamps {
			c.add(free, clock, seg)
		}
		c.close(free)
	}
	return nil
}

// deleteCount adds up what a delete takes and frees.
type deleteCount struct {
	e       *store.Engine
	inside  []telem.TimeRange
	preview DeletePreview
	// olds holds the old data files of the counted records.
	olds map[store.OldFile]*oldDelete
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
func (c *deleteCount) add(
	split *read.TimeSplit,
	key channel.Key,
	seg state.Segment,
) bool {
	_, live := read.DiskSizes(c.e, key, seg)
	taken := split.Add(seg.Pointers, live)
	c.preview.Size += taken
	if seg.File == 0 && taken == 0 {
		return false
	}
	bytes := int64(seg.Pointers.Size())
	left := bytes - int64(read.Scale(uint64(bytes), uint64(taken), uint64(live)))
	if seg.File == 0 {
		c.preview.Freed += freedBy(c.e, key, seg, left, split.LeftEnd(seg.Pointers))
		return true
	}
	f := store.OldFile{Key: key, N: seg.File}
	old := c.olds[f]
	if old == nil {
		old = &oldDelete{}
		c.olds[f] = old
	}
	_, copied := c.e.State.OldCandidate(key, seg)
	old.stays = old.stays || !copied
	old.left = old.left || taken < live
	old.shrinks += read.CopySize(
		c.e,
		key,
		seg,
		bytes,
	) - read.CopySize(
		c.e,
		key,
		seg,
		left,
	)
	return taken > 0
}

// close adds the sizes of split, which counted its last record, to the preview.
func (c *deleteCount) close(split *read.TimeSplit) {
	for i, tr := range c.inside {
		c.preview.Inside[i] += split.In(tr)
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
			size, err := read.OldFileSize(c.e, f)
			if err != nil {
				return err
			}
			c.preview.Freed += size
		}
	}
	return nil
}

// freedBy returns the disk space that a delete from seg, a segment of key in a file of
// its own, frees when it leaves left bytes of its samples, the last of which ends at
// offset end. It leaves out what a rewrite frees without the delete.
func freedBy(
	e *store.Engine,
	key channel.Key,
	seg state.Segment,
	left, end int64,
) telem.Size {
	com := e.Files.Committed(key, seg)
	before, after := com.Length, int64(0)
	if seg.Part == 0 {
		before = e.State.RewrittenLength(
			&seg,
			int64(seg.Pointers.Size()),
			seg.Pointers.End(),
		)
	}
	if left > 0 {
		after = e.State.RewrittenLength(&seg, left, end)
	}
	return telem.Size(com.FileOffset(before) - com.FileOffset(after))
}
