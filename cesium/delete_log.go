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
	"path"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// deleteLog deletes keys as Delete does on the pointer log layout. It logs a delete
// intent for each key in one entry, and returns once the entry is durable. Run then
// removes their files. The caller holds db.mu.
func (db *DB) deleteLog(keys []ChannelKey) error {
	keys = lo.Filter(lo.Uniq(keys), func(key ChannelKey, _ int) bool {
		_, ok := db.mu.channels[key]
		return ok || db.mu.skippedDirs.Contains(key) || db.mu.torn.Contains(key)
	})
	if len(keys) == 0 {
		return nil
	}
	var entry log.Entry
	for _, key := range keys {
		entry.Add(&log.Intent{Key: key})
	}
	if _, err := db.engine.log.Append(&entry).Wait(); err != nil {
		return err
	}
	for _, key := range keys {
		delete(db.mu.channels, key)
		db.mu.skippedDirs.Remove(key)
		db.mu.torn.Remove(key)
		db.mu.deleting.Add(key)
	}
	db.engine.askDelete()
	return nil
}

// removeDeleted removes the files of each key with a live delete intent that no open
// writer claims. The close of a writer asks for it again. A clock goes only once no
// other key stores a segment on it and no channel names it as its index, so it keeps
// its intent until then. A failed removal goes to the error handler. A key whose
// removal fails before its Drop, or does not start, keeps its intent, and the next Open
// finishes it. After the Drop, a directory that a failed or stopped removal leaves
// loads as torn at the next Open. removeDeleted returns when ctx ends.
func (db *DB) removeDeleted(ctx context.Context) {
	db.mu.RLock()
	idle := len(db.mu.deleting) == 0
	db.mu.RUnlock()
	if idle {
		return
	}
	snapshot, err := db.engine.state.Snapshot()
	if err != nil {
		db.errorHandler(errors.Mark(
			errors.Wrap(err, "failed to remove the files of the deleted channels"),
			ErrRemoveFailed,
		))
		return
	}
	// A key with a live intent gains no claim, as OpenWriter refuses it.
	claimed, err := db.engine.state.Claimed(snapshot.Intents)
	if err != nil {
		db.errorHandler(errors.Mark(
			errors.Wrap(err, "failed to remove the files of the deleted channels"),
			ErrRemoveFailed,
		))
		return
	}
	pending := set.New(snapshot.Intents...)
	users := clockUsers(snapshot)
	for progress := true; progress; {
		progress = false
		for _, key := range slices.Sorted(maps.Keys(pending)) {
			if ctx.Err() != nil {
				return
			}
			if len(users[key]) > 0 || claimed.Contains(key) || db.namedAsIndex(key) {
				continue
			}
			pending.Remove(key)
			if err = db.removeLogKey(ctx, key); err != nil {
				switch {
				case ctx.Err() == nil:
					db.errorHandler(channel.Wrap(key, errors.Mark(
						errors.Wrap(
							err,
							"failed to remove the files of a deleted channel",
						),
						ErrRemoveFailed,
					)))
				case errors.Is(err, ctx.Err()):
					db.L.Debug(
						"removal of a deleted channel stopped with Run; its key loads as "+
							"torn at the next Open, and a Delete of the key removes its "+
							"directory",
						zap.Uint32("key", key),
					)
				}
				continue
			}
			for _, u := range users {
				u.Remove(key)
			}
			db.mu.Lock()
			db.mu.deleting.Remove(key)
			db.mu.Unlock()
			progress = true
		}
	}
}

// clockUsers returns, for each clock in s, the other keys that store a segment on it.
func clockUsers(s *state.Snapshot) map[ChannelKey]set.Set[ChannelKey] {
	users := make(map[ChannelKey]set.Set[ChannelKey])
	for _, ch := range s.Channels {
		for seg := range ch.All() {
			if seg.Clock == ch.Key {
				continue
			}
			if users[seg.Clock] == nil {
				users[seg.Clock] = set.New[ChannelKey]()
			}
			users[seg.Clock].Add(ch.Key)
		}
	}
	return users
}

// namedAsIndex reports whether a channel other than index names it as its index.
func (db *DB) namedAsIndex(index ChannelKey) bool {
	db.mu.RLock()
	defer db.mu.RUnlock()
	for key, ch := range db.mu.channels {
		if key != index && ch.Index == index {
			return true
		}
	}
	return false
}

// removeLogKey removes the files of the deleted key: its channel file first, so that a
// crash after the Drop leaves no channel to load, then the Drop, which takes its
// segments out of the state and clears its intent, then its directory with the segment
// files once the log covers the Drop.
func (db *DB) removeLogKey(ctx context.Context, key ChannelKey) error {
	dir := keyToDirName(key)
	exists, err := db.fs.Exists(dir)
	if err != nil {
		return err
	}
	if exists {
		if err = db.fs.Remove(path.Join(dir, channelFile)); err != nil {
			return err
		}
		if err = db.fs.SyncDir(dir); err != nil {
			return err
		}
	}
	var entry log.Entry
	entry.Add(&log.Drop{Key: key})
	sequence, err := db.engine.log.Append(&entry).Wait()
	if err != nil {
		return err
	}
	if err = db.engine.waitCovered(ctx, sequence); err != nil {
		return err
	}
	if err = db.engine.closeHandles(key); err != nil {
		return err
	}
	if err = db.fs.Remove(dir); err != nil {
		return err
	}
	return db.fs.SyncDir("")
}
