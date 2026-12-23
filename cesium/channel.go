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
	"strings"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// noChannelError returns the error of a call that names key when db holds no channel
// with key. The error wraps ErrMetaInvalid when Open skipped the directory of key, and
// ErrChannelNotFound otherwise. The caller holds db.mu.
func (db *DB) noChannelError(key ChannelKey) error {
	if db.mu.skippedDirs.Contains(key) {
		return channel.Wrap(key, errors.Wrap(
			ErrMetaInvalid,
			"Open skipped the directory of the channel",
		))
	}
	return channel.Wrap(key, channel.ErrNotFound)
}

// deleteRunning reports whether the delete of key has not finished. The caller holds
// db.mu.
func (db *DB) deleteRunning(key ChannelKey) bool {
	return db.mu.deleting.Contains(key) || db.engine.dropping(key)
}

// StoredKey is a channel key that the DB holds files for.
type StoredKey struct {
	// Key is the channel whose files the DB holds.
	Key ChannelKey
	// Size is the size of the data of the channel. For a channel with no samples that
	// readers see, it is the size of the files of an older Core in its directory, which
	// can hold samples that Open could not read. For a torn directory and one that Open
	// skipped, it is the size of its files. It leaves out the files that never hold
	// samples: the record of the channel, and the counter.domain and, but in a skipped
	// directory, the meta.json of an older Core. It is zero for a deleted channel.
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
// of an undone pointer log layout. A deleted key leaves the list once Run takes it out
// of the state, while a read may still hold its segment files.
//
// A part that it cannot read goes to the error handler with an error that wraps
// ErrPartReadFailed, and the Users that only that part names stay out. A caller that
// removes a key because it has no Users must then remove nothing.
func (db *DB) Keys() ([]StoredKey, error) {
	db.guard.check()
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	var keys []StoredKey
	users, err := db.engine.clockUsers()
	if err != nil {
		return nil, err
	}
	for key := range db.engine.state.Keys() {
		if db.mu.deleting.Contains(key) || db.mu.skippedDirs.Contains(key) ||
			db.mu.torn.Contains(key) || !db.engine.known(key) {
			continue
		}
		size := storedSize(db.engine.state.Channel(key))
		if size == 0 {
			if size, err = db.dirSize(key, oldDataFile); err != nil {
				return nil, err
			}
		}
		keys = append(keys, StoredKey{
			Key:   key,
			Size:  size,
			Users: slices.Sorted(maps.Keys(users[key])),
		})
	}
	for key := range db.mu.deleting {
		keys = append(keys, StoredKey{Key: key, Deleted: true})
	}
	// After its Drop, a key leaves deleting while a read can still hold its
	// directory.
	for _, key := range db.engine.droppingKeys() {
		if !db.mu.deleting.Contains(key) && !db.mu.torn.Contains(key) &&
			!db.engine.known(key) {
			keys = append(keys, StoredKey{Key: key, Deleted: true})
		}
	}
	for key := range db.mu.skippedDirs {
		size, err := db.dirSize(key, func(name string) bool {
			return name == meta.File || mayHoldSamples(name)
		})
		if err != nil {
			return nil, err
		}
		keys = append(keys, StoredKey{Key: key, Size: size})
	}
	for key := range db.mu.torn {
		size, err := db.dirSize(key, mayHoldSamples)
		if err != nil {
			return nil, err
		}
		keys = append(keys, StoredKey{Key: key, Size: size})
	}
	slices.SortFunc(keys, func(a, b StoredKey) int { return cmp.Compare(a.Key, b.Key) })
	return keys, nil
}

// dirSize returns the size of the files in the directory of key whose names counts
// reports. It is zero when there is no directory.
func (db *DB) dirSize(
	key ChannelKey,
	counts func(name string) bool,
) (telem.Size, error) {
	files, err := db.fs.List(keyToDirName(key))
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
	return name != channelFile && name != meta.File && name != oldCounterFile
}

// oldDataFile reports whether name is that of a file of the old layout that holds
// samples or tells of some, one that an old compaction left included.
func oldDataFile(name string) bool {
	return name != oldCounterFile && strings.Contains(name, ".domain")
}
