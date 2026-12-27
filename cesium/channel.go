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
	"maps"
	"os"
	"slices"

	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/names"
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
	db.guard.check()
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	db.engine.keys.RLock()
	defer db.engine.keys.RUnlock()
	keys, err := db.storedKeys()
	if err != nil {
		return nil, err
	}
	for key := range db.engine.keys.deleting {
		keys = append(keys, StoredKey{Key: key, Deleted: true})
	}
	listed := func(key ChannelKey) bool {
		return db.engine.keys.deleting.Contains(key) ||
			db.engine.keys.torn.Contains(key) || db.engine.state.HasSegments(key)
	}
	// After its Drop, a key leaves deleting while a read can still hold its directory.
	// The key is torn once a removal left that directory.
	waiting, left := db.engine.droppingKeys()
	for key := range waiting {
		if !listed(key) {
			keys = append(keys, StoredKey{Key: key, Deleted: true})
		}
	}
	torn := slices.Collect(maps.Keys(db.engine.keys.torn))
	for key := range left {
		if !listed(key) {
			torn = append(torn, key)
		}
	}
	for key := range db.engine.keys.skipped {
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
	users, err := db.engine.clockUsers()
	if err != nil {
		return nil, err
	}
	var keys []StoredKey
	for key := range db.engine.state.Keys() {
		if db.engine.keys.deleting.Contains(key) ||
			db.engine.keys.skipped.Contains(key) ||
			db.engine.keys.torn.Contains(key) ||
			!db.engine.state.HasSegments(key) {
			continue
		}
		keys = append(keys, StoredKey{
			Key:   key,
			Size:  storedSize(db.engine.state.Channel(key)),
			Users: slices.Sorted(maps.Keys(users[key])),
		})
	}
	return keys, nil
}

// dirSize returns the size of the files in the directory dir whose names counts
// reports. It is zero when there is no directory.
func (db *DB) dirSize(dir string, counts func(name string) bool) (telem.Size, error) {
	files, err := db.fs.List(dir)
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
