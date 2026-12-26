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
	"maps"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// DiskUsage is the disk space that the samples of channels use.
type DiskUsage struct {
	// Channels holds the usage of each channel.
	Channels map[ChannelKey]Usage
	// Clocks is the usage of the clocks with no channel that time the samples of the
	// channels. A clock that also times other channels counts in full.
	Clocks Usage
	// TimeRanges holds the size of the samples of the channels and of Clocks in each
	// time range.
	TimeRanges []telem.Size
	// Unread holds, in rising order, each channel whose samples or clocks the sizes can
	// leave out.
	Unread []ChannelKey
}

// Usage is the disk space of samples.
type Usage struct {
	// Size is the disk space of the samples in the time ranges, each byte once.
	Size telem.Size
	// Deleted is the disk space of the deleted samples, at any time, that files still
	// hold.
	Deleted telem.Size
	// Stored is the time range from the first to the last sample, or zero with none.
	Stored telem.TimeRange
}

// DiskUsage returns the disk space of the samples of keys in timeRanges, or at any time
// when there is none. It reads the records of the samples and no sample, so it
// estimates the size of a time range that starts or ends inside a stretch of samples. A
// key with no samples uses nothing.
//
// What it cannot read goes to the error handler, and to Unread each of keys that the
// sizes can then miss. A key whose directory Open skipped or found torn has no records:
// its size is that of its files, and with time ranges it counts as unread. DiskUsage
// waits until Run or Close starts. It returns an error that wraps
// validate.ErrValidation when a time range starts after its end, ErrDBClosed after
// Close, the cause while the recovery entry of Open is pending, and the error of ctx
// when ctx ends first.
func (db *DB) DiskUsage(
	ctx context.Context,
	keys []ChannelKey,
	timeRanges ...telem.TimeRange,
) (DiskUsage, error) {
	db.guard.check()
	if err := db.waitForRanges(ctx, timeRanges); err != nil {
		return DiskUsage{}, err
	}
	// The registered count keeps each old data file until the read has its size.
	count := db.engine.register()
	defer db.engine.unregister(count)
	keys = slices.Sorted(slices.Values(lo.Uniq(keys)))
	counted := timeRanges
	if len(counted) == 0 {
		counted = []telem.TimeRange{telem.TimeRangeMax}
	}
	c := usageCount{
		e:        db.engine,
		split:    newTimeSplit(counted, nil),
		channels: map[ChannelKey]*Usage{},
		olds:     map[oldFile]telem.Size{},
	}
	var (
		users  = map[ChannelKey]set.Set[ChannelKey]{}
		unread = set.New[ChannelKey]()
	)
	recorded, others := db.recordedAmong(keys)
	err := db.eachRecord(ctx, recorded, func(key ChannelKey, seg state.Segment) {
		if seg.Clock != key {
			if users[seg.Clock] == nil {
				users[seg.Clock] = set.New[ChannelKey]()
			}
			users[seg.Clock].Add(key)
		}
		c.add(key, seg)
	}, func(key ChannelKey) { unread.Add(key) })
	if err != nil {
		return DiskUsage{}, err
	}
	clocks := db.hiddenAmong(slices.Sorted(maps.Keys(users)), keys)
	if err = db.eachRecord(ctx, clocks, c.add, func(clock ChannelKey) {
		unread.Add(users[clock].Slice()...)
	}); err != nil {
		return DiskUsage{}, err
	}
	for _, key := range c.addOldFiles() {
		unread.Add(key)
		unread.Add(users[key].Slice()...)
	}
	usage := DiskUsage{Channels: make(map[ChannelKey]Usage, len(keys))}
	for _, key := range keys {
		usage.Channels[key] = lo.FromPtr(c.channels[key])
	}
	for _, key := range others {
		if len(timeRanges) > 0 {
			unread.Add(key)
			continue
		}
		size, err := db.dirSize(keyToDirName(key), mayHoldSamples)
		if err != nil {
			return DiskUsage{}, err
		}
		usage.Channels[key] = Usage{Size: size}
	}
	for _, clock := range clocks {
		if u := c.channels[clock]; u != nil {
			usage.Clocks.Size += u.Size
			usage.Clocks.Deleted += u.Deleted
			usage.Clocks.Stored = unionOf(usage.Clocks.Stored, u.Stored)
		}
	}
	for _, tr := range timeRanges {
		usage.TimeRanges = append(usage.TimeRanges, c.split.in(tr))
	}
	usage.Unread = lo.Filter(keys, func(key ChannelKey, _ int) bool {
		return unread.Contains(key)
	})
	return usage, nil
}

// usageCount adds up the usage of keys from their records.
type usageCount struct {
	e        *engine
	split    *timeSplit
	channels map[ChannelKey]*Usage
	// olds holds the size of the samples that are left in each old data file.
	olds map[oldFile]telem.Size
}

// add counts seg, a record of key.
func (c *usageCount) add(key ChannelKey, seg state.Segment) {
	u := c.channels[key]
	if u == nil {
		u = &Usage{}
		c.channels[key] = u
	}
	if seg.Pointers.Len() > 0 {
		u.Stored = unionOf(u.Stored, spanOf(seg.Pointers))
	}
	file, live := c.e.diskSizes(key, seg)
	u.Size += c.split.add(seg.Pointers, live)
	if seg.File != 0 {
		c.olds[oldFile{key: key, n: seg.File}] += live
		return
	}
	u.Deleted += file - live
}

// addOldFiles counts the deleted samples of the old data files that add saw. It sends
// the error of a file whose size it cannot read to the error handler, and returns the
// keys of those files.
func (c *usageCount) addOldFiles() []ChannelKey {
	var unread []ChannelKey
	for f, live := range c.olds {
		size, err := c.e.oldFileSize(f)
		if err != nil {
			c.e.errorHandler(err)
			unread = append(unread, f.key)
			continue
		}
		c.channels[f.key].Deleted += max(size-live, 0)
	}
	return unread
}

// unionOf returns the time range from the start of the first to the end of the last of
// a and b, where a zero range holds nothing.
func unionOf(a, b telem.TimeRange) telem.TimeRange {
	switch {
	case a.IsZero():
		return b
	case b.IsZero():
		return a
	}
	return a.Union(b)
}

// diskSizes returns the size of the file of seg, a segment of key, up to its committed
// length, and the part of it that its samples use. For a segment in an old data file,
// both leave out what other segments use of that file.
func (e *engine) diskSizes(key ChannelKey, seg state.Segment) (file, live telem.Size) {
	com := e.committed(key, seg)
	file, live = telem.Size(com.FileOffset(com.Length)), seg.Pointers.Size()
	switch {
	case live == 0:
	case seg.Version == segment.ProgressionVersion:
		// Its pointers keep the offsets of raw stamps, so they do not tell how much of
		// the file is deleted.
		live = file
	default:
		live = telem.Size(com.FileOffset(int64(live)))
	}
	return file, live
}

// oldFileSize returns the size of the old data file f.
func (e *engine) oldFileSize(f oldFile) (telem.Size, error) {
	name := dataFileName(f.key, 0, f.n)
	info, err := e.dataFS(f.n).Stat(name)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to read the size of old data file %s", name)
	}
	return telem.Size(info.Size()), nil
}

// DeletePreview is what a delete takes, by an estimate from the records of the samples.
type DeletePreview struct {
	// Size is the disk space of the samples that the delete takes, each byte once.
	Size telem.Size
	// Freed is the disk space that returns once Run removed and rewrote the files that
	// the delete leaves with little or no data.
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
// a part that can hold samples of the delete.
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
		olds:    map[oldFile]*oldRest{},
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
		free := newTimeSplit(without(timeRanges, u.others), c.inside)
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
	olds    map[oldFile]*oldRest
}

// oldRest is what a delete does to an old data file.
type oldRest struct {
	// taken is true when the delete takes samples of the file.
	taken bool
	// left is true when samples of the file are left after the delete.
	left bool
}

// add counts the delete of the counted time ranges of split from seg, a record of key,
// and reports whether it takes samples.
func (c *deleteCount) add(split *timeSplit, key ChannelKey, seg state.Segment) bool {
	_, live := c.e.diskSizes(key, seg)
	taken := split.add(seg.Pointers, live)
	c.preview.Size += taken
	if seg.File != 0 {
		f := oldFile{key: key, n: seg.File}
		if c.olds[f] == nil {
			c.olds[f] = &oldRest{}
		}
		c.olds[f].taken = c.olds[f].taken || taken > 0
		c.olds[f].left = c.olds[f].left || taken < live
		return taken > 0
	}
	if taken > 0 {
		bytes := int64(seg.Pointers.Size())
		left := bytes - int64(float64(bytes)*float64(taken)/float64(live))
		c.preview.Freed += c.e.freed(key, seg, left)
	}
	return taken > 0
}

// close adds the sizes of split, which counted its last record, to the preview.
func (c *deleteCount) close(split *timeSplit) {
	for i, tr := range c.inside {
		c.preview.Inside[i] += split.in(tr)
	}
}

// addOldFiles counts the old data files that the delete leaves with no sample.
func (c *deleteCount) addOldFiles() error {
	for f, rest := range c.olds {
		if !rest.taken || rest.left {
			continue
		}
		size, err := c.e.oldFileSize(f)
		if err != nil {
			return err
		}
		c.preview.Freed += size
	}
	return nil
}

// freed returns the disk space that a delete from seg, a segment of key in a file of
// its own, frees when it leaves left stream bytes of its samples. It leaves out what a
// rewrite frees without the delete.
func (e *engine) freed(key ChannelKey, seg state.Segment, left int64) telem.Size {
	com := e.committed(key, seg)
	end := com.FileOffset(com.Length)
	if live := int64(seg.Pointers.Size()); seg.Part == 0 && e.state.Reclaims(&seg, live) {
		end = com.FileOffset(live)
	}
	switch {
	case left == 0:
		return telem.Size(end)
	case e.state.Reclaims(&seg, left):
		return telem.Size(max(end-com.FileOffset(left), 0))
	}
	return 0
}

// DiskSize returns the size of the files that hold samples and of those beside them. It
// lists the directory of each channel, so its time grows with the number of files. It
// returns ErrDBClosed after Close, and the error of ctx when ctx ends first.
func (db *DB) DiskSize(ctx context.Context) (telem.Size, error) {
	db.guard.check()
	if db.closed.Load() {
		return 0, ErrDBClosed
	}
	infos, err := db.fs.List("")
	if err != nil {
		return 0, err
	}
	var size telem.Size
	for _, info := range infos {
		if err = ctx.Err(); err != nil {
			return 0, err
		}
		_, notKey := dirNameToKey(info.Name())
		if !info.IsDir() ||
			notKey != nil && !strings.Contains(info.Name(), deletedDirInfix) {
			continue
		}
		n, err := db.dirSize(info.Name(), func(string) bool { return true })
		if err != nil {
			return 0, err
		}
		size += n
	}
	return size, nil
}

// waitForRanges returns the errors of waitForRange for each of trs, and waits once.
func (db *DB) waitForRanges(ctx context.Context, trs []telem.TimeRange) error {
	for _, tr := range trs {
		if err := db.checkRange(ctx, tr); err != nil {
			return err
		}
	}
	return db.waitForRange(ctx, telem.TimeRange{})
}

// recordedAmong returns each of keys whose samples the records tell of, and apart from
// them each one whose directory Open skipped or found torn. It leaves out a key that a
// delete removes.
func (db *DB) recordedAmong(keys []ChannelKey) (recorded, others []ChannelKey) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	for _, key := range keys {
		switch {
		case db.deleteRunning(key):
		case db.mu.skippedDirs.Contains(key) || db.mu.torn.Contains(key):
			others = append(others, key)
		default:
			recorded = append(recorded, key)
		}
	}
	return recorded, others
}

// hiddenAmong returns each of clocks, the clocks of samples, that has no channel and
// that keys, which rise, do not hold.
func (db *DB) hiddenAmong(clocks, keys []ChannelKey) []ChannelKey {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return lo.Filter(clocks, func(clock ChannelKey, _ int) bool {
		_, asked := slices.BinarySearch(keys, clock)
		return !asked && db.mayHideClock(clock)
	})
}

// liveKeys returns, in rising order, each stored key that no delete removes.
func (db *DB) liveKeys() []ChannelKey {
	db.mu.RLock()
	defer db.mu.RUnlock()
	var keys []ChannelKey
	for key := range db.engine.state.Keys() {
		if !db.deleteRunning(key) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// maxKeyReads is the largest number of keys whose records eachRecord reads one key at a
// time. A scan of whole parts is faster for more.
const maxKeyReads = 64

// eachRecord calls f with each live record of keys, which rise. The records of a key
// with a part that it cannot read are not whole: it sends the error to the error
// handler and calls unread with the key. One call at a time scans whole parts, and
// another waits for it until ctx ends.
func (db *DB) eachRecord(
	ctx context.Context,
	keys []ChannelKey,
	f func(key ChannelKey, seg state.Segment),
	unread func(key ChannelKey),
) error {
	if len(keys) <= maxKeyReads {
		return db.engine.readRecords(ctx, keys, f, unread)
	}
	select {
	case db.scan <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-db.scan }()
	return db.engine.scanSegments(keys, f, func(p state.Part, chs []*state.Channel) {
		for i, ch := range chs {
			if mayHold(p, ch) {
				unread(keys[i])
			}
		}
	})
}

// readRecords is eachRecord for few keys. It reads only the chunks of parts that hold
// their records.
func (e *engine) readRecords(
	ctx context.Context,
	keys []ChannelKey,
	f func(key ChannelKey, seg state.Segment),
	unread func(key ChannelKey),
) error {
	// The registered count keeps the parts that the load names.
	count := e.register()
	defer e.unregister(count)
	chs := make([]*state.Channel, len(keys))
	e.state.Load(keys, chs)
	for _, ch := range chs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ch == nil {
			continue
		}
		for seg := range ch.All() {
			if seg.Part == 0 {
				f(ch.Key, *seg)
			}
		}
		if ch.Oldest == 0 {
			continue
		}
		p := &state.Preload{}
		if _, err := e.ckpt.Cache().Reaching(
			p,
			ch,
			telem.TimeStampMin,
			telem.TimeStampMax,
			false,
		); err != nil {
			if !errors.Is(err, ErrPartReadFailed) {
				return err
			}
			e.errorHandler(err)
			unread(ch.Key)
			continue
		}
		for _, seg := range p.Segments {
			f(ch.Key, seg)
		}
	}
	return nil
}
