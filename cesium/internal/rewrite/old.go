// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rewrite

import (
	"cmp"
	"context"
	"io/fs"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// oldFiles holds the old data files that the compactor has yet to copy into segment
// files. An old data file goes once each live segment that names it is replaced, so the
// compactor takes whole files only. They are no candidates of the state, which would
// hold each of their records in memory until the last copy.
type oldFiles struct {
	// room returns the free space of the disk that a copy which frees nothing may use.
	// It is nil without WithVersion0Rewritable, and then files stays empty.
	room func() telem.Size
	// threshold is the share of dead bytes from which a file goes first.
	threshold float32
	// files holds the files in rising order of key, then of number. Only the start and
	// Run of the compactor use it.
	files []*oldData
	// short is true once a pass ended for want of room.
	short bool
}

// oldData is an old data file with its live version 0 segments. Its size is zero until
// the first pass.
type oldData struct {
	store.OldFile
	size telem.Size
	segs []oldSegment
}

// oldSegment is a live version 0 segment.
type oldSegment struct {
	id          uint64
	first, last telem.TimeStamp
	// copied is the size of the raw copy of its live bytes.
	copied telem.Size
	// ready is true when a Replace takes the segment.
	ready bool
}

// oldSegmentOf returns seg, a live version 0 segment of key.
func oldSegmentOf(e *store.Engine, key channel.Key, seg state.Segment) oldSegment {
	_, ready := e.State.OldCandidate(key, seg)
	s := oldSegment{
		id:     seg.ID,
		first:  telem.TimeStampMax,
		last:   telem.TimeStampMin,
		copied: read.CopySize(e, key, seg, int64(seg.Pointers.Size())),
		ready:  ready,
	}
	for _, p := range seg.Pointers.All() {
		s.first, s.last = min(s.first, p.First), max(s.last, p.Last)
	}
	return s
}

// AddOld gives c a live version 0 segment of key. Call it only before Run.
func (c *Compactor) AddOld(key channel.Key, seg state.Segment) {
	if c.olds.room == nil || seg.File == 0 {
		return
	}
	// A delete can change the records from the end of the orphan pass on.
	c.e.Rewrites.Track(key)
	f := store.OldFile{Key: key, N: seg.File}
	i, ok := c.olds.search(f)
	if !ok {
		c.olds.files = slices.Insert(c.olds.files, i, &oldData{OldFile: f})
	}
	c.olds.files[i].segs = append(c.olds.files[i].segs, oldSegmentOf(c.e, key, seg))
}

// startOld leaves out each old data file whose segments the orphan pass could not
// count, since no replace of them would remove it. Call it after the last AddOld.
func (c *Compactor) startOld() {
	c.e.Cover.Lock()
	c.olds.files = slices.DeleteFunc(c.olds.files, func(d *oldData) bool {
		return c.e.Cover.OldFiles[d.OldFile] == 0
	})
	c.e.Cover.Unlock()
}

// search returns the position of f in the files of o, or the one where it belongs, and
// whether o holds it.
func (o *oldFiles) search(f store.OldFile) (int, bool) {
	return slices.BinarySearchFunc(o.files, f, func(d *oldData, f store.OldFile) int {
		return cmp.Or(cmp.Compare(d.Key, f.Key), cmp.Compare(d.N, f.N))
	})
}

// has reports whether d still waits for a copy. A failed read of the records of a key
// takes out each file of the key, those that a pass has yet to reach too.
func (o *oldFiles) has(d *oldData) bool {
	_, ok := o.search(d.OldFile)
	return ok
}

// refreshOld reads again the old segments that changed names, and the size of each file
// that has none yet. It drops each file that is gone or has no live segment left. It
// also drops each file whose size it cannot read, and each file of a key whose records
// it cannot read, and sends the error to the error handler.
func (c *Compactor) refreshOld(changed map[channel.Key]telem.TimeRange) {
	for key, tr := range changed {
		if err := c.refreshKey(key, tr); err != nil {
			c.giveUp(key, err)
		}
	}
	c.olds.files = slices.DeleteFunc(c.olds.files, func(d *oldData) bool {
		if len(d.segs) == 0 {
			return true
		}
		if d.size != 0 {
			return false
		}
		var err error
		if d.size, err = read.OldFileSize(c.e, d.OldFile); err == nil {
			return false
		}
		if !errors.Is(err, fs.ErrNotExist) {
			c.e.ErrorHandler(err)
		}
		return true
	})
}

// refreshKey reads again the old segments of key that reach tr.
func (c *Compactor) refreshKey(key channel.Key, tr telem.TimeRange) error {
	count := c.e.Register()
	defer c.e.Unregister(count)
	from, _ := c.olds.search(store.OldFile{Key: key})
	for _, d := range c.olds.files[from:] {
		if d.Key != key {
			break
		}
		kept := d.segs[:0]
		for _, s := range d.segs {
			if s.first < tr.End && s.last >= tr.Start {
				seg, ok, err := recordOfOld(c.e, key, s)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
				s = oldSegmentOf(c.e, key, seg)
			}
			kept = append(kept, s)
		}
		d.segs = kept
	}
	return nil
}

// recordOfOld returns the live record of s, a segment of key, and false when it is
// gone. Call it between a register and its unregister. It returns the errors of
// SegmentsReaching.
func recordOfOld(
	e *store.Engine,
	key channel.Key,
	s oldSegment,
) (state.Segment, bool, error) {
	segs, _, err := read.SegmentsReaching(e, key, s.first, s.last)
	if err != nil {
		return state.Segment{}, false, err
	}
	i := slices.IndexFunc(segs, func(seg state.Segment) bool { return seg.ID == s.id })
	if i < 0 {
		return state.Segment{}, false, nil
	}
	return segs[i], true, nil
}

// giveUp leaves the old data files of key as they are until the next open, for err, a
// failed read of the records of key, which goes to the error handler.
func (c *Compactor) giveUp(key channel.Key, err error) {
	c.e.ErrorHandler(errors.Wrapf(
		err,
		"the old data files of channel %d stay as they are until the next open",
		key,
	))
	c.olds.files = slices.DeleteFunc(c.olds.files, func(d *oldData) bool {
		return d.Key == key
	})
}

// remove takes d out of the files that wait for a copy.
func (o *oldFiles) remove(d *oldData) {
	if i, ok := o.search(d.OldFile); ok {
		o.files = slices.Delete(o.files, i, i+1)
	}
}

// copied returns the size of the raw copies of the segments of d, and whether a Replace
// takes each of them.
func (d *oldData) copied() (size telem.Size, ready bool) {
	for _, s := range d.segs {
		if !s.ready {
			return 0, false
		}
		size += s.copied
	}
	return size, true
}

// reclaimable reports whether the copies of d, which take copied, free enough of it.
func (o *oldFiles) reclaimable(d *oldData, copied telem.Size) bool {
	return float64(d.size-copied) > float64(o.threshold)*float64(d.size)
}

// copyOld replaces each live segment of d with a copy in a segment file, so that d
// goes. A copy that a change of its segment makes stale leaves d for a later pass, and
// a segment that fails a read leaves it out until the next open.
func (c *Compactor) copyOld(ctx context.Context, d *oldData) error {
	for len(d.segs) > 0 {
		replaced, err := c.copyOldSegment(ctx, d.Key, d.segs[0])
		switch {
		case errors.Is(err, checkpoint.ErrPartReadFailed):
			c.giveUp(d.Key, err)
			return nil
		case err != nil:
			return err
		case c.failed.Contains(d.segs[0].id):
			c.olds.remove(d)
			return nil
		case !replaced:
			return nil
		}
		d.segs = d.segs[1:]
	}
	c.olds.remove(d)
	return nil
}

// copyOldSegment replaces s, a live segment of key, with its copy, and reports whether
// no live record of s is left.
func (c *Compactor) copyOldSegment(
	ctx context.Context,
	key channel.Key,
	s oldSegment,
) (bool, error) {
	count := c.e.Register()
	defer c.e.Unregister(count)
	seg, ok, err := recordOfOld(c.e, key, s)
	if err != nil {
		return false, err
	}
	if !ok {
		return true, nil
	}
	cand, ok := c.e.State.OldCandidate(key, seg)
	if !ok {
		return false, nil
	}
	return c.replace(ctx, cand)
}
