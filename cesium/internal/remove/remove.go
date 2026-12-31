// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package remove deletes channels and time ranges, and removes their files.
package remove

import (
	"context"
	"maps"
	"os"
	"path"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// DeleteChannels deletes keys as DB.Delete does. It logs a delete intent for each key
// in one entry, and returns once the entry is durable. Run then removes their files. A
// key that already has a live intent gets no new intent, and Run tries its removal
// again. A clock with no channel gets an intent only when no key outside keys stays on
// it. It takes the lock of the keys only for the entry: the wait for a delete in flight
// on a clock of keys, and the load of the users of each clock in parts, come before it.
// It returns ErrDBClosed after Close, or when the stop of Run closed the log first.
func DeleteChannels(r *read.Reads, asked []channel.Key) error {
	asked = lo.Uniq(asked)
	for {
		// read.IsClock can read a part, so it runs between the locks, and only for the
		// keys that can be hidden clocks. A writer can turn a clock into a data key in
		// between. The delete then ends it as a clock, which logs the same intent.
		r.E.Keys.RLock()
		maybe := lo.Filter(asked, func(key channel.Key, _ int) bool {
			return r.E.Keys.MayHideClock(key)
		})
		r.E.Keys.RUnlock()
		checked, own := set.New(maybe...), read.ClocksAmong(r.E, maybe)
		r.E.Keys.Lock()
		if r.E.Keys.Closed.Load() {
			r.E.Keys.Unlock()
			return store.ErrDBClosed
		}
		keys, clocks, ok := splitDelete(r.E, asked, own, checked)
		r.E.Keys.Unlock()
		if !ok {
			continue
		}
		var (
			d   *state.Delete
			err error
		)
		if len(clocks) > 0 {
			if d, err = beginIntents(r.E, keys, clocks); err != nil {
				return err
			}
		}
		r.E.Keys.Lock()
		err = logDelete(r, asked, own, checked, keys, clocks, d)
		r.E.Keys.Unlock()
		if !errors.Is(err, state.ErrStale) {
			return err
		}
	}
}

// splitDelete returns the keys of asked that Delete gives an intent, and apart from
// them the hidden clocks of asked, where own holds the keys of checked that store their
// own stamps. It returns false when a key outside checked can now be a hidden clock.
// The caller holds the lock of the keys.
func splitDelete(
	e *store.Engine,
	asked []channel.Key,
	own, checked set.Set[channel.Key],
) (keys, clocks []channel.Key, ok bool) {
	for _, key := range asked {
		switch {
		case e.Keys.Deleting.Contains(key):
		case e.Keys.MayHideClock(key) && !checked.Contains(key):
			return nil, nil, false
		case own.Contains(key) && e.Keys.MayHideClock(key):
			clocks = append(clocks, key)
		// A key with no data takes an intent too, as a writer that opened on it can
		// still commit, and the removal then takes those commits.
		default:
			keys = append(keys, key)
		}
	}
	return keys, clocks, true
}

// logDelete logs the entry of DeleteChannels for keys and clocks, which splitDelete
// gave for asked, own and checked, through d, the delete that the engine began for
// clocks, or nil when clocks is empty. It returns an error that wraps state.ErrStale,
// and logs nothing, when keys or clocks changed since the split, or when d must begin
// again. The caller holds the lock of the keys.
func logDelete(
	r *read.Reads,
	asked []channel.Key,
	own, checked set.Set[channel.Key],
	keys, clocks []channel.Key,
	d *state.Delete,
) error {
	if r.E.Keys.Closed.Load() {
		return store.ErrDBClosed
	}
	if now, nowClocks, ok := splitDelete(r.E, asked, own, checked); !ok ||
		!slices.Equal(now, keys) || !slices.Equal(nowClocks, clocks) {
		return errors.Wrap(state.ErrStale, "the keys of a delete changed")
	}
	if d != nil {
		ended, err := logIntents(r.E, d)
		if err != nil {
			return err
		}
		keys = append(keys, ended...)
	} else if len(keys) > 0 {
		var entry log.Entry
		for _, key := range keys {
			entry.Add(&log.Intent{Key: key})
		}
		if _, err := r.E.Log.Append(&entry).Wait(); err != nil {
			return store.ClosedError(err)
		}
	}
	r.E.AskAgain(asked)
	if len(keys) == 0 {
		if r.E.Keys.Retry(asked) {
			r.E.AskDelete()
		}
		return nil
	}
	for _, key := range keys {
		r.Drop(key)
	}
	r.E.Keys.MarkAsked(keys, asked)
	r.E.AskDelete()
	return nil
}

// beginIntents begins the delete of keys and clocks through their delete intents, as
// state.BeginIntents does. It returns ErrDBClosed once the engine starts to close.
func beginIntents(e *store.Engine, keys, clocks []channel.Key) (*state.Delete, error) {
	if !e.Appends.Enter() {
		return nil, store.ErrDBClosed
	}
	defer e.Appends.Exit()
	d, err := e.State.BeginIntents(keys, clocks)
	return d, store.ClosedError(err)
}

// logIntents logs the entry of d, a delete of beginIntents, and returns the clocks
// that the entry ends. It returns ErrDBClosed once the engine starts to close.
func logIntents(e *store.Engine, d *state.Delete) ([]channel.Key, error) {
	if !e.Appends.Enter() {
		return nil, store.ErrDBClosed
	}
	defer e.Appends.Exit()
	if err := d.LogIntents(); err != nil {
		return nil, store.ClosedError(err)
	}
	return d.EndedClocks, nil
}

// RemoveDeleted removes the files of each key in Keys.Deleting with a live delete
// intent that no open writer claims. The close of a writer asks for it again. A clock
// goes only once no other key stores a segment on it and no channel names it as its
// index, so it keeps its intent until then. A key whose removal failed waits for its
// next delete or the next Open. RemoveDeleted returns when ctx ends.
func RemoveDeleted(ctx context.Context, e *store.Engine) {
	deleting, failed := e.Keys.Removals()
	if len(deleting) == 0 {
		return
	}
	// A key with a live intent gains no writer claim, as OpenWriter refuses it. A
	// delete may still claim it, and the state then refuses its Tombstone of the key.
	snapshot, claimed, err := e.State.Claimed()
	if err != nil {
		e.ErrorHandler(errors.Mark(
			errors.Wrap(err, "failed to remove the files of the deleted channels"),
			store.ErrRemoveFailed,
		))
		return
	}
	// A range delete marks the clocks that it ends once their intents are durable, so
	// a key whose intent is not marked yet waits for the pass that the mark asks for.
	pending := set.New(lo.Filter(snapshot.Intents, func(key channel.Key, _ int) bool {
		return deleting.Contains(key)
	})...).Difference(failed)
	users := store.SnapshotClockUsers(snapshot)
	kills := lo.GroupBy(
		snapshot.Kills,
		func(k state.Kill) channel.Key { return k.Key },
	)
	for progress := true; progress; {
		progress = false
		for _, key := range slices.Sorted(maps.Keys(pending)) {
			if ctx.Err() != nil {
				return
			}
			if len(users[key]) > 0 || claimed.Contains(key) {
				continue
			}
			used, err := e.UsedInParts(key, kills, nil)
			if err != nil {
				pending.Remove(key)
				err = store.RemoveFailedError(key, err)
				e.RemovalEnded(key, false, false, err)
				e.ErrorHandler(err)
				continue
			}
			if used {
				continue
			}
			pending.Remove(key)
			if !removeKey(ctx, e, key) {
				continue
			}
			for _, u := range users {
				u.Remove(key)
			}
			progress = true
		}
	}
	e.Keys.Hold(pending)
}

// removeKey removes the files of the deleted key, and reports whether its Drop is
// durable. A failure goes to the error handler, and a stop of Run to the Debug log. A
// key whose removal fails before its Drop keeps its intent, so a Delete of the key, a
// later pass, or the next Open finishes it. A key whose directory a failed or stopped
// removal leaves after the Drop is torn, so a Delete of the key or the next Open
// removes the directory.
func removeKey(ctx context.Context, e *store.Engine, key channel.Key) (dropped bool) {
	sequence, err := dropKey(e, key)
	if dropped = err == nil; dropped {
		err = removeDropped(ctx, e, key, sequence)
	}
	stopped := err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err())
	if err != nil && !stopped {
		err = store.RemoveFailedError(key, err)
	}
	for e.RemovalEnded(key, dropped, stopped, err) {
		if err = e.DropDir(key); err != nil {
			err = store.RemoveFailedError(key, err)
		}
	}
	switch {
	case err == nil:
	case stopped:
		e.L.Debug(
			"removal of a deleted channel stopped with Run; the next Open removes its "+
				"directory",
			zap.Uint32("key", key),
		)
	default:
		e.ErrorHandler(err)
	}
	return dropped
}

// markDropped writes names.Dropped in the channel directory dir when dir holds a file
// that CutShortFile does not report. The caller syncs dir.
func markDropped(fs xfs.FS, dir string) error {
	infos, err := fs.List(dir)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(infos, func(info xfs.FileInfo) bool {
		return !store.CutShortFile(info)
	}) {
		return nil
	}
	f, err := fs.Open(path.Join(dir, names.Dropped), os.O_CREATE|os.O_WRONLY)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// dropKey marks the directory of the deleted key as markDropped does and removes its
// channel file, so that a crash after the Drop leaves no channel to load, then logs the
// Drop, which takes the key's segments out of the state and clears its intent. It
// returns the sequence of the Drop.
func dropKey(e *store.Engine, key channel.Key) (uint64, error) {
	dir := names.Dir(key)
	exists, err := e.FS.Exists(dir)
	if err != nil {
		return 0, err
	}
	if exists {
		if err = markDropped(e.FS, dir); err != nil {
			return 0, err
		}
		if err = e.FS.Remove(path.Join(dir, names.Channel)); err != nil {
			return 0, err
		}
		if err = e.FS.SyncDir(dir); err != nil {
			return 0, err
		}
	}
	var entry log.Entry
	entry.Add(&log.Drop{Key: key})
	return e.Log.Append(&entry).Wait()
}

// removeDropped hands the directory of the dropped key to the engine once the log
// covers the Drop of sequence. The engine removes the directory when no read may use a
// segment file in it.
func removeDropped(
	ctx context.Context,
	e *store.Engine,
	key channel.Key,
	sequence uint64,
) error {
	// Once Settle returns, the state has pushed the Deads of the Drop into cover.
	if err := e.State.Settle(); err != nil {
		return err
	}
	if err := e.WaitCovered(ctx, sequence); err != nil {
		return err
	}
	return e.DropDir(key)
}
