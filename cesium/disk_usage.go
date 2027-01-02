// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/remove"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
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
	db.guard.Check()
	if err := db.engine.WaitForRanges(ctx, timeRanges); err != nil {
		return DiskUsage{}, err
	}
	// The registered count keeps each old data file until the read has its size.
	count := db.engine.Register()
	defer db.engine.Unregister(count)
	keys = slices.Sorted(slices.Values(lo.Uniq(keys)))
	counted := timeRanges
	if len(counted) == 0 {
		counted = []telem.TimeRange{telem.TimeRangeMax}
	}
	c := usageCount{
		e:        db.engine,
		split:    read.NewTimeSplit(counted, nil),
		channels: make(map[ChannelKey]*Usage, len(keys)),
		olds:     map[store.OldFile]telem.Size{},
		users:    map[ChannelKey]set.Set[ChannelKey]{},
		unread:   set.New[ChannelKey](),
	}
	recorded, others := db.engine.RecordedAmong(keys)
	if err := db.reads.EachRecord(ctx, recorded, c.add, c.miss); err != nil {
		return DiskUsage{}, err
	}
	c.clocks = db.engine.HiddenAmong(slices.Sorted(maps.Keys(c.users)), keys)
	if err := db.reads.EachRecord(ctx, c.clocks, c.add, c.miss); err != nil {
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

// DeletableUsage returns the DiskUsage of keys with other sizes in TimeRanges: what a
// DeleteTimeRange of all the samples of keys and clocks takes in each of timeRanges. So
// these leave out the stamps that a key outside keys uses. Clocks returns the clocks to
// pass.
//
// Like DiskUsage, it puts each of keys that the sizes can miss in Unread. When it
// cannot
// read a part that can hold samples of another key on the stamps, the sizes hold no
// stamps of clocks. It returns the errors of DiskUsage.
func (db *DB) DeletableUsage(
	ctx context.Context,
	keys, clocks []ChannelKey,
	timeRanges ...telem.TimeRange,
) (DiskUsage, error) {
	u, err := db.DiskUsage(ctx, keys, timeRanges...)
	if err != nil || len(timeRanges) == 0 {
		return u, err
	}
	sizes, missed, err := remove.Deletable(ctx, db.reads, keys, clocks, timeRanges)
	if err != nil {
		return DiskUsage{}, err
	}
	u.TimeRanges = sizes
	u.Unread = lo.Uniq(append(u.Unread, missed...))
	slices.Sort(u.Unread)
	return u, nil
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
	e        *store.Engine
	split    *read.TimeSplit
	channels map[ChannelKey]*Usage
	// olds holds the size of the samples that are left in each old data file.
	olds map[store.OldFile]telem.Size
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
	u.Stored = unionOf(u.Stored, seg.Pointers.TimeRange())
	file, live := read.DiskSizes(c.e, key, seg)
	u.Size += c.split.Add(seg.Pointers, live)
	if seg.File != 0 {
		c.olds[store.OldFile{Key: key, N: seg.File}] += live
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
		size, err := read.OldFileSize(c.e, f)
		if err != nil {
			c.e.ErrorHandler(err)
			c.miss(f.Key)
			continue
		}
		c.channels[f.Key].Deleted += max(size-live, 0)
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
		u.TimeRanges = append(u.TimeRanges, c.split.In(tr))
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

// DiskSize returns the size of the files that hold samples and of those beside them. It
// lists the directory of each channel, so its time grows with the number of files. It
// returns ErrDBClosed after Close, and the error of ctx when ctx ends first.
func (db *DB) DiskSize(ctx context.Context) (telem.Size, error) {
	db.guard.Check()
	if db.engine.Keys.Closed.Load() {
		return 0, ErrDBClosed
	}
	infos, err := db.opts.FS.List("")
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
			!isKey && !strings.Contains(info.Name(), store.DeletedDirInfix) {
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
