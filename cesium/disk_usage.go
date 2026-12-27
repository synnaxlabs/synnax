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
	"github.com/synnaxlabs/cesium/internal/names"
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
	// Deleted is the disk space that deleted samples, at any time, leave in files.
	Deleted telem.Size
	// Stored is the time range from the first to the last sample, or zero with none.
	Stored telem.TimeRange
}

// DiskUsage returns the disk space of the samples of keys in timeRanges, or at any time
// when there is none. It reads the records of the samples and no sample, so it
// estimates the size of a time range that starts or ends inside a stretch of samples. A
// key with no samples uses nothing, nor does one that a delete removes.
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
		channels: make(map[ChannelKey]*Usage, len(keys)),
		olds:     map[oldFile]telem.Size{},
		users:    map[ChannelKey]set.Set[ChannelKey]{},
		unread:   set.New[ChannelKey](),
	}
	recorded, others := db.recordedAmong(keys)
	if err := db.eachRecord(ctx, recorded, c.add, c.miss); err != nil {
		return DiskUsage{}, err
	}
	c.clocks = db.hiddenAmong(slices.Sorted(maps.Keys(c.users)), keys)
	if err := db.eachRecord(ctx, c.clocks, c.add, c.miss); err != nil {
		return DiskUsage{}, err
	}
	c.addOldFiles()
	if len(timeRanges) > 0 {
		c.unread.Add(others...)
	} else if err := db.addFiles(&c, others); err != nil {
		return DiskUsage{}, err
	}
	return c.usage(keys, timeRanges), nil
}

// addFiles counts in c the files of each of keys, whose samples no record tells of.
func (db *DB) addFiles(c *usageCount, keys []ChannelKey) error {
	for _, key := range keys {
		size, err := db.dirSize(names.Dir(key), mayHoldSamples)
		if err != nil {
			return err
		}
		c.channels[key] = &Usage{Size: size}
	}
	return nil
}

// usageCount adds up the usage of channels, and then of clocks, from their records.
type usageCount struct {
	e        *engine
	split    *timeSplit
	channels map[ChannelKey]*Usage
	// olds holds the size of the samples that are left in each old data file.
	olds map[oldFile]telem.Size
	// users holds the channels whose records name each clock that is not their own.
	users map[ChannelKey]set.Set[ChannelKey]
	// clocks holds, in rising order, the clocks with no channel, once the channels are
	// counted.
	clocks []ChannelKey
	unread set.Set[ChannelKey]
}

// add counts seg, a record of key.
func (c *usageCount) add(key ChannelKey, seg state.Segment) {
	if seg.Clock != key {
		if c.users[seg.Clock] == nil {
			c.users[seg.Clock] = set.New[ChannelKey]()
		}
		c.users[seg.Clock].Add(key)
	}
	u := c.channels[key]
	if u == nil {
		u = &Usage{}
		c.channels[key] = u
	}
	if seg.Pointers.Len() > 0 {
		u.Stored = unionOf(u.Stored, spanOf(seg.Pointers))
	}
	file, live := diskSizes(c.e, key, seg)
	u.Size += c.split.add(seg.Pointers, live)
	if seg.File != 0 {
		c.olds[oldFile{key: key, n: seg.File}] += live
		return
	}
	u.Deleted += file - live
}

// miss marks each channel whose usage can leave out samples of key, or stamps of it
// when key is one of clocks.
func (c *usageCount) miss(key ChannelKey) {
	if _, clock := slices.BinarySearch(c.clocks, key); clock {
		c.unread.Add(c.users[key].Slice()...)
		return
	}
	c.unread.Add(key)
}

// addOldFiles counts the deleted samples of the old data files that add saw. It sends
// the error of a file whose size it cannot read to the error handler.
func (c *usageCount) addOldFiles() {
	for f, live := range c.olds {
		size, err := oldFileSize(c.e, f)
		if err != nil {
			c.e.errorHandler(err)
			c.miss(f.key)
			continue
		}
		c.channels[f.key].Deleted += max(size-live, 0)
	}
}

// usage returns the usage of keys and of the clocks, once all records are counted.
func (c *usageCount) usage(keys []ChannelKey, timeRanges []telem.TimeRange) DiskUsage {
	u := DiskUsage{Channels: make(map[ChannelKey]Usage, len(keys))}
	for _, key := range keys {
		u.Channels[key] = lo.FromPtr(c.channels[key])
	}
	for _, clock := range c.clocks {
		of := lo.FromPtr(c.channels[clock])
		u.Clocks.Size += of.Size
		u.Clocks.Deleted += of.Deleted
		u.Clocks.Stored = unionOf(u.Clocks.Stored, of.Stored)
	}
	for _, tr := range timeRanges {
		u.TimeRanges = append(u.TimeRanges, c.split.in(tr))
	}
	u.Unread = lo.Filter(keys, func(key ChannelKey, _ int) bool {
		return c.unread.Contains(key)
	})
	return u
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
func diskSizes(e *engine, key ChannelKey, seg state.Segment) (file, live telem.Size) {
	com := e.files.committed(key, seg)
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
func oldFileSize(e *engine, f oldFile) (telem.Size, error) {
	name := names.Data(f.key, 0, f.n)
	info, err := e.files.data(f.n).Stat(name)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to read the size of old data file %s", name)
	}
	return telem.Size(info.Size()), nil
}

// DiskSize returns the size of the files that hold samples and of those beside them. It
// lists the directory of each channel, so its time grows with the number of files. It
// returns ErrDBClosed after Close, and the error of ctx when ctx ends first.
func (db *DB) DiskSize(ctx context.Context) (telem.Size, error) {
	db.guard.check()
	if db.engine.keys.closed.Load() {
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
		_, isKey := names.ParseDir(info.Name())
		if !info.IsDir() ||
			!isKey && !strings.Contains(info.Name(), deletedDirInfix) {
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
		if err := db.engine.checkRange(ctx, tr); err != nil {
			return err
		}
	}
	return waitForRange(ctx, db.engine, telem.TimeRange{})
}

// recordedAmong returns each of keys whose samples the records tell of, and apart from
// them each one whose directory Open skipped or found torn. It leaves out a key that a
// delete removes, whose records stay until Run drops them.
func (db *DB) recordedAmong(keys []ChannelKey) (recorded, others []ChannelKey) {
	db.engine.keys.RLock()
	defer db.engine.keys.RUnlock()
	for _, key := range keys {
		switch {
		case db.engine.deleteRunning(key):
		case db.engine.keys.skipped.Contains(key) || db.engine.keys.torn.Contains(key):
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
	db.engine.keys.RLock()
	defer db.engine.keys.RUnlock()
	return lo.Filter(clocks, func(clock ChannelKey, _ int) bool {
		_, asked := slices.BinarySearch(keys, clock)
		return !asked && db.engine.keys.mayHideClock(clock)
	})
}

// liveKeys returns, in rising order, each stored key that no delete removes.
func (db *DB) liveKeys() []ChannelKey {
	db.engine.keys.RLock()
	defer db.engine.keys.RUnlock()
	var keys []ChannelKey
	for key := range db.engine.state.Keys() {
		if !db.engine.deleteRunning(key) {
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
		return readRecords(ctx, db.engine, keys, f, unread)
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
func readRecords(
	ctx context.Context,
	e *engine,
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
