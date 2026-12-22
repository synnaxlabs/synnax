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
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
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
	if db.engine != nil {
		return db.mu.deleting.Contains(key) || db.engine.dropping(key)
	}
	return db.intents.has(key)
}

// StoredKey is a channel key that the DB holds files for.
type StoredKey struct {
	// Key is the channel whose files the DB holds.
	Key ChannelKey
	// Size is the size of the data of the channel. It is zero for a deleted channel
	// and for the directory that an older Core wrote for a virtual channel. For a
	// directory that Open skipped, it is the size of its files. For a torn directory,
	// it is the size of its files other than the meta.json of an older Core.
	Size telem.Size
	// Deleted is true when a delete of the channel has not yet removed its files.
	Deleted bool
	// Users are the other keys whose kept segments or part records can name Key as
	// their clock, in rising order. A part that is not packed counts each key of its
	// clocks.
	Users []ChannelKey
}

// Keys returns each key that the DB holds channel files for, in key order: each key
// with segments or part records, each deleted key whose files have not gone, each
// directory that an older Core wrote for a virtual channel, and each channel directory
// that Open skipped or found torn. It leaves out a directory that holds only the files
// of an undone pointer log layout. On the pointer log layout, a deleted key leaves the
// list once Run takes it out of the state, while a read may still hold its segment
// files. A part that it cannot read goes to the error handler, and the Users that only
// that part names stay out.
func (db *DB) Keys() ([]StoredKey, error) {
	db.guard.check()
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	var keys []StoredKey
	if db.engine != nil {
		users := db.engine.clockUsers()
		for key := range db.engine.state.Keys() {
			if db.mu.deleting.Contains(key) || db.mu.skippedDirs.Contains(key) ||
				db.mu.torn.Contains(key) || !db.engine.known(key) {
				continue
			}
			keys = append(keys, StoredKey{
				Key:   key,
				Size:  storedSize(db.engine.state.Channel(key)),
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
	} else {
		for key, u := range db.mu.dbs.unary {
			keys = append(keys, StoredKey{Key: key, Size: u.Size()})
		}
		for key := range db.mu.virtualDirs {
			keys = append(keys, StoredKey{Key: key})
		}
		for _, key := range db.intents.live() {
			keys = append(keys, StoredKey{Key: key, Deleted: true})
		}
	}
	for _, dirs := range []struct {
		keys set.Set[ChannelKey]
		// skip names a file that holds no data: the meta.json that an older Core
		// wrote in a directory that the conversion left torn, such as that of a
		// virtual channel.
		skip string
	}{{keys: db.mu.skippedDirs}, {keys: db.mu.torn, skip: meta.File}} {
		for key := range dirs.keys {
			files, err := db.fs.List(keyToDirName(key))
			if err != nil {
				return nil, err
			}
			var size telem.Size
			for _, f := range files {
				if f.Name() != dirs.skip {
					size += telem.Size(f.Size())
				}
			}
			keys = append(keys, StoredKey{Key: key, Size: size})
		}
	}
	slices.SortFunc(keys, func(a, b StoredKey) int { return cmp.Compare(a.Key, b.Key) })
	return keys, nil
}
