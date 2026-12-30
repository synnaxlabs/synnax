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
	"maps"
	"os"
	"slices"

	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// StoredKey is a channel key that the DB holds files for.
type StoredKey struct {
	// Key is the channel whose files the DB holds.
	Key ChannelKey
	// Size is the size of the data of the channel. For a torn directory and one that
	// Open skipped, it is the size of its files. It leaves out the files that never
	// hold samples: the record of the channel, and the counter.domain and, but in a
	// skipped directory, the meta.json of an older Core. It is zero for a deleted
	// channel.
	Size telem.Size
	// Deleted is true when a delete of the channel has not yet removed its files.
	Deleted bool
	// Users are the other keys whose stored samples Key times, in rising order.
	Users []ChannelKey
}

// Keys returns each key that the DB holds channel files for, in key order: each key
// with segments or part records, each deleted key whose files have not gone, each
// directory that an older Core wrote for a virtual channel, and each channel directory
// that Open skipped or found torn. It leaves out a directory that holds only the files
// of an undone pointer log layout. A deleted key leaves the list once its files have
// gone, but for those that an undo or a repair set aside. From then on, a write can
// make the key again.
//
// A part that it cannot read goes to the error handler with an error that wraps
// ErrPartReadFailed, and the Users that only that part names can stay out. A caller
// that removes a key because it has no Users must then remove nothing.
func (db *DB) Keys() ([]StoredKey, error) {
	db.guard.Check()
	if db.engine.Keys.Closed.Load() {
		return nil, ErrDBClosed
	}
	db.engine.Keys.RLock()
	defer db.engine.Keys.RUnlock()
	keys, err := db.storedKeys()
	if err != nil {
		return nil, err
	}
	for key := range db.engine.Keys.Deleting {
		keys = append(keys, StoredKey{Key: key, Deleted: true})
	}
	listed := func(key ChannelKey) bool {
		return db.engine.Keys.Deleting.Contains(key) ||
			db.engine.Keys.Torn.Contains(key) || db.engine.State.HasSegments(key)
	}
	// After its Drop, a key leaves Deleting while a read can still hold its directory.
	// The key is torn once a removal left that directory.
	waiting, left := db.engine.DroppingKeys()
	for key := range waiting {
		if !listed(key) {
			keys = append(keys, StoredKey{Key: key, Deleted: true})
		}
	}
	torn := slices.Collect(maps.Keys(db.engine.Keys.Torn))
	for key := range left {
		if !listed(key) {
			torn = append(torn, key)
		}
	}
	for key := range db.engine.Keys.Skipped {
		size, err := db.dirSize(names.Dir(key), func(name string) bool {
			return name == meta.File || mayHoldSamples(name)
		})
		if err != nil {
			return nil, err
		}
		keys = append(keys, StoredKey{Key: key, Size: size})
	}
	for _, key := range torn {
		size, err := db.dirSize(names.Dir(key), mayHoldSamples)
		if err != nil {
			return nil, err
		}
		keys = append(keys, StoredKey{Key: key, Size: size})
	}
	slices.SortFunc(keys, func(a, b StoredKey) int { return cmp.Compare(a.Key, b.Key) })
	return keys, nil
}

// storedKeys returns each key that the state holds and whose directory is whole, in no
// order. The caller holds the lock of the keys.
func (db *DB) storedKeys() ([]StoredKey, error) {
	users, err := db.engine.ClockUsers()
	if err != nil {
		return nil, err
	}
	var keys []StoredKey
	for key := range db.engine.State.Keys() {
		if db.engine.Keys.Deleting.Contains(key) ||
			db.engine.Keys.Skipped.Contains(key) ||
			db.engine.Keys.Torn.Contains(key) ||
			!db.engine.State.HasSegments(key) {
			continue
		}
		keys = append(keys, StoredKey{
			Key:   key,
			Size:  store.StoredSize(db.engine.State.Channel(key)),
			Users: slices.Sorted(maps.Keys(users[key])),
		})
	}
	return keys, nil
}

// dirSize returns the size of the files in the directory dir whose names counts
// reports. It is zero when there is no directory.
func (db *DB) dirSize(dir string, counts func(name string) bool) (telem.Size, error) {
	files, err := db.opts.FS.List(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var size telem.Size
	for _, f := range files {
		if counts(f.Name()) {
			size += telem.Size(f.Size())
		}
	}
	return size, nil
}

// oldCounterFile is the file in which an older Core counts the data files of a channel.
const oldCounterFile = "counter.domain"

// mayHoldSamples reports whether a file with name in a channel directory can hold
// samples or tell of some, which any file that no layout names can.
func mayHoldSamples(name string) bool {
	return name != names.Channel && name != meta.File && name != oldCounterFile
}

// ClockGroups returns keys in groups that a read can step together: the keys of a group
// use the same clocks in their segments that can reach tr, or in all of their segments
// when tr is zero. An index is its own clock, so it is in the group of its data. The
// keys with no such segment, and those with no channel, form one group. The groups are
// in the order of their first key in keys, and the keys of a group in the order of
// keys. A key that comes twice counts once. The answer can be old once it returns. With
// a zero tr, it can also group keys by the clocks of other keys that share a part with
// them. A part that it cannot read goes to the error handler, and the clocks in that
// part stay out. It returns ErrDBClosed after Close, and the error of ctx when ctx ends
// first.
func (db *DB) ClockGroups(
	ctx context.Context,
	keys []ChannelKey,
	tr telem.TimeRange,
) ([][]ChannelKey, error) {
	db.guard.Check()
	return read.ClockGroups(ctx, db.engine, keys, tr)
}

// LatestClockGroups returns keys in groups by the clock of the newest visible sample of
// each key. The keys with no sample, and those with no channel, form the last group.
// The other groups are in the order of their first key in keys, and the keys of a group
// in the order of keys. A key that comes twice counts once. The answer can be old once
// it returns. A part that it cannot read goes to the error handler, and a key whose
// newest sample can lie in that part is in the last group. It returns ErrDBClosed after
// Close, and the error of ctx when ctx ends first.
func (db *DB) LatestClockGroups(
	ctx context.Context,
	keys []ChannelKey,
) ([][]ChannelKey, error) {
	db.guard.Check()
	return read.LatestClockGroups(ctx, db.engine, keys)
}

// End returns the time after the last sample of key, or zero for a key with no samples.
// The DB reports a write of samples from before it as HistoryAdded, and one of samples
// from it on as no change. It reads a file only when the last sample is in a part. A
// part that it cannot read goes to the error handler, and the result can then be later.
func (db *DB) End(key ChannelKey) telem.TimeStamp {
	db.guard.Check()
	return read.End(db.engine, key)
}

// TimesWithData returns the parts of tr that key holds samples for, in time order, with
// none that overlap or touch. A new domain, a delete, or a commit that skipped key
// starts a new time range. Time that passes inside a domain does not. It reads the
// pointers of the segments and no samples or stamps. A key with no samples in tr has no
// time ranges. It returns the error of a part that it cannot read, ErrDBClosed after
// Close, and the error of ctx when ctx ends first.
func (db *DB) TimesWithData(
	ctx context.Context,
	key ChannelKey,
	tr telem.TimeRange,
) ([]telem.TimeRange, error) {
	db.guard.Check()
	return read.TimesWithData(ctx, db.engine, key, tr)
}

// Types returns the data types of the segments of key that hold a stamp in tr, each
// once, oldest segment first. It reads the pointers of the segments and no samples. A
// key with no segment in tr has no types. A part that it cannot read goes to the error
// handler, and the types of the segments in that part stay out. It returns ErrDBClosed
// after Close, and the error of ctx when ctx ends first.
func (db *DB) Types(
	ctx context.Context,
	key ChannelKey,
	tr telem.TimeRange,
) ([]telem.DataType, error) {
	db.guard.Check()
	if err := db.engine.CheckRange(ctx, tr); err != nil {
		return nil, err
	}
	if tr.Start == tr.End {
		return nil, nil
	}
	// The registered count keeps each part that the read of parts uses.
	count := db.engine.Register()
	defer db.engine.Unregister(count)
	return typesOf(db.engine, key, tr), nil
}

// UnitRange is a stretch of the samples of a channel that have one unit.
type UnitRange = read.UnitRange

// Units returns the units of the samples of key in tr as stretches in time order. Two
// stretches that follow each other have different units, and a unit that comes back
// later gets a stretch of its own. It reads the pointers of the segments and no
// samples. A key with no samples in tr has no stretches. It returns the error of a part
// that it cannot read, ErrDBClosed after Close, and the error of ctx when ctx ends
// first.
func (db *DB) Units(
	ctx context.Context,
	key ChannelKey,
	tr telem.TimeRange,
) ([]UnitRange, error) {
	db.guard.Check()
	return read.Units(ctx, db.engine, key, tr)
}

// typesOf returns the types of Types, from the records of key in parts, then from its
// segments in memory.
func typesOf(e *store.Engine, key ChannelKey, tr telem.TimeRange) []telem.DataType {
	ch := e.LoadChannel(key)
	if ch == nil {
		return nil
	}
	var (
		codes []uint8
		add   = func(seg state.Segment) {
			if !slices.Contains(codes, seg.DataType) {
				codes = append(codes, seg.DataType)
			}
		}
	)
	if ch.Oldest != 0 {
		p := &state.Preload{}
		if _, err := e.Ckpt.Cache().
			Reaching(p, ch, tr.Start, tr.End-1, false); err != nil {
			e.ErrorHandler(errors.Wrapf(
				err,
				"failed to read the data types of channel %d in parts",
				key,
			))
		}
		for _, seg := range p.Segments {
			add(seg)
		}
	}
	for seg := range ch.All() {
		if _, ok := seg.Pointers.Reaching(tr.Start, tr.End-1); ok {
			add(*seg)
		}
	}
	types := make([]telem.DataType, len(codes))
	for i, c := range codes {
		types[i] = telem.DataTypeCode(c).DataType()
	}
	return types
}
