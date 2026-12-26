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
	"cmp"
	"context"
	"io/fs"
	"slices"
	"sync"

	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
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
	// run of the compactor use it.
	files []*oldData
	mu    struct {
		sync.Mutex
		// keys holds the keys of files at the start, and changed the time range of the
		// records of each of them that changed since the last pass.
		keys    set.Set[ChannelKey]
		changed map[ChannelKey]telem.TimeRange
	}
}

// oldData is an old data file with its live version 0 segments. Its size is zero until
// the first pass.
type oldData struct {
	oldFile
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
func (e *engine) oldSegmentOf(key ChannelKey, seg state.Segment) oldSegment {
	_, ready := e.state.OldCandidate(key, seg)
	s := oldSegment{
		id:     seg.ID,
		first:  telem.TimeStampMax,
		last:   telem.TimeStampMin,
		copied: e.copySize(key, seg, int64(seg.Pointers.Size())),
		ready:  ready,
	}
	for _, p := range seg.Pointers.All() {
		s.first, s.last = min(s.first, p.First), max(s.last, p.Last)
	}
	return s
}

// copySize returns the size of the file of a raw copy of live stream bytes of seg, a
// version 0 segment of key.
func (e *engine) copySize(key ChannelKey, seg state.Segment, live int64) telem.Size {
	if live == 0 {
		return 0
	}
	com := e.committed(key, seg)
	com.Bare, com.Version = false, segment.VersionOf(seg.DataType)
	blocks := (live + segment.BlockSize - 1) / segment.BlockSize
	return telem.Size(com.FileOffset(blocks * segment.BlockSize))
}

// addOld gives c a live version 0 segment of key. Call it only before run.
func (c *compactor) addOld(key ChannelKey, seg state.Segment) {
	if c.olds.room == nil || seg.File == 0 {
		return
	}
	f := oldFile{key: key, n: seg.File}
	i, ok := c.olds.search(f)
	if !ok {
		c.olds.files = slices.Insert(c.olds.files, i, &oldData{oldFile: f})
	}
	c.olds.files[i].segs = append(c.olds.files[i].segs, c.e.oldSegmentOf(key, seg))
}

// startOld leaves out each old data file whose segments the orphan pass could not
// count, since no replace of them would remove it. Call it after the last addOld.
func (c *compactor) startOld() {
	c.e.cover.Lock()
	c.olds.files = slices.DeleteFunc(c.olds.files, func(d *oldData) bool {
		return c.e.cover.oldFiles[d.oldFile] == 0
	})
	c.e.cover.Unlock()
	c.olds.mu.Lock()
	defer c.olds.mu.Unlock()
	for _, d := range c.olds.files {
		c.olds.mu.keys.Add(d.key)
	}
}

// search returns the position of f in the files of o, or the one where it belongs, and
// whether o holds it.
func (o *oldFiles) search(f oldFile) (int, bool) {
	return slices.BinarySearchFunc(o.files, f, func(d *oldData, f oldFile) int {
		return cmp.Or(cmp.Compare(d.key, f.key), cmp.Compare(d.n, f.n))
	})
}

// changed tells c that a durable record changed the segments of key in tr, and returns
// at once. The state must have the record first. The next pass reads them again.
func (c *compactor) changed(key ChannelKey, tr telem.TimeRange) {
	c.olds.mu.Lock()
	defer c.olds.mu.Unlock()
	if !c.olds.mu.keys.Contains(key) {
		return
	}
	if last, ok := c.olds.mu.changed[key]; ok {
		tr = last.Union(tr)
	}
	c.olds.mu.changed[key] = tr
}

// takeChanged returns the changes since the last call.
func (c *compactor) takeChanged() map[ChannelKey]telem.TimeRange {
	c.olds.mu.Lock()
	defer c.olds.mu.Unlock()
	changed := c.olds.mu.changed
	c.olds.mu.changed = make(map[ChannelKey]telem.TimeRange)
	return changed
}

// refreshOld reads again the old segments that changed names, and the size of each file
// that has none yet. It drops each file with no live segment left, and each file of a
// key whose records it cannot read, whose error goes to the error handler.
func (c *compactor) refreshOld(changed map[ChannelKey]telem.TimeRange) {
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
		if d.size, err = c.e.oldFileSize(d.oldFile); err == nil {
			return false
		}
		if !errors.Is(err, fs.ErrNotExist) {
			c.e.errorHandler(err)
		}
		return true
	})
}

// refreshKey reads again the old segments of key that reach tr.
func (c *compactor) refreshKey(key ChannelKey, tr telem.TimeRange) error {
	count := c.e.register()
	defer c.e.unregister(count)
	from, _ := c.olds.search(oldFile{key: key})
	for _, d := range c.olds.files[from:] {
		if d.key != key {
			break
		}
		kept := d.segs[:0]
		for _, s := range d.segs {
			if s.first < tr.End && s.last >= tr.Start {
				seg, ok, err := c.e.record(key, s)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
				s = c.e.oldSegmentOf(key, seg)
			}
			kept = append(kept, s)
		}
		d.segs = kept
	}
	return nil
}

// record returns the live record of s, a segment of key, and false when it is gone.
// Call it between a register and its unregister. It returns the errors of reaching.
func (e *engine) record(key ChannelKey, s oldSegment) (state.Segment, bool, error) {
	segs, _, err := e.reaching(key, s.first, s.last)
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
func (c *compactor) giveUp(key ChannelKey, err error) {
	c.e.errorHandler(errors.Wrapf(
		err,
		"the old data files of channel %d stay as they are until the next open",
		key,
	))
	c.olds.files = slices.DeleteFunc(c.olds.files, func(d *oldData) bool {
		return d.key == key
	})
}

// remove takes d out of the files that wait for a copy.
func (o *oldFiles) remove(d *oldData) {
	if i, ok := o.search(d.oldFile); ok {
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
func (c *compactor) copyOld(ctx context.Context, d *oldData) error {
	for len(d.segs) > 0 {
		replaced, err := c.copyOldSegment(ctx, d.key, d.segs[0])
		switch {
		case errors.Is(err, ErrPartReadFailed):
			c.giveUp(d.key, err)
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
func (c *compactor) copyOldSegment(
	ctx context.Context,
	key ChannelKey,
	s oldSegment,
) (bool, error) {
	count := c.e.register()
	defer c.e.unregister(count)
	seg, ok, err := c.e.record(key, s)
	if err != nil || !ok {
		return !ok && err == nil, err
	}
	cand, ok := c.e.state.OldCandidate(key, seg)
	if !ok {
		return false, nil
	}
	return c.replace(ctx, cand)
}
