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
	"os"
	"path"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// deleteChannels deletes keys as Delete does. It logs a delete intent for each key in
// one entry, and returns once the entry is durable. Run then removes their files. A key
// that already has a live intent gets no new intent, and Run tries its removal again. A
// clock with no channel gets an intent only when no key outside keys stays on it. It
// takes the lock of the keys only for the entry: the wait for a delete in flight on a
// clock of keys, and the load of the users of each clock in parts, come before it. It
// returns ErrDBClosed after Close, or when the stop of Run closed the log first.
func deleteChannels(r *reads, asked []ChannelKey) error {
	asked = lo.Uniq(asked)
	for {
		// isClock can read a part, so it runs between the locks, and only for the keys
		// that can be hidden clocks. A writer can turn a clock into a data key in
		// between. The delete then ends it as a clock, which logs the same intent.
		r.e.keys.RLock()
		maybe := lo.Filter(asked, func(key ChannelKey, _ int) bool {
			return r.e.keys.mayHideClock(key)
		})
		r.e.keys.RUnlock()
		checked, own := set.New(maybe...), clocksAmong(r.e, maybe)
		r.e.keys.Lock()
		if r.e.keys.closed.Load() {
			r.e.keys.Unlock()
			return ErrDBClosed
		}
		keys, clocks, ok := splitDelete(r.e, asked, own, checked)
		r.e.keys.Unlock()
		if !ok {
			continue
		}
		var (
			d   *state.Delete
			err error
		)
		if len(clocks) > 0 {
			if d, err = beginIntents(r.e, keys, clocks); err != nil {
				return err
			}
		}
		r.e.keys.Lock()
		err = logDelete(r, asked, own, checked, keys, clocks, d)
		r.e.keys.Unlock()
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
	e *engine,
	asked []ChannelKey,
	own, checked set.Set[ChannelKey],
) (keys, clocks []ChannelKey, ok bool) {
	for _, key := range asked {
		switch {
		case e.keys.deleting.Contains(key):
		case e.keys.mayHideClock(key) && !checked.Contains(key):
			return nil, nil, false
		case own.Contains(key) && e.keys.mayHideClock(key):
			clocks = append(clocks, key)
		// A key with no data takes an intent too, as a writer that opened on it can
		// still commit, and the removal then takes those commits.
		default:
			keys = append(keys, key)
		}
	}
	return keys, clocks, true
}

// logDelete logs the entry of deleteChannels for keys and clocks, which splitDelete
// gave for asked, own and checked, through d, the delete that the engine began for
// clocks, or nil when clocks is empty. It returns an error that wraps state.ErrStale,
// and logs nothing, when keys or clocks changed since the split, or when d must begin
// again. The caller holds the lock of the keys.
func logDelete(
	r *reads,
	asked []ChannelKey,
	own, checked set.Set[ChannelKey],
	keys, clocks []ChannelKey,
	d *state.Delete,
) error {
	if r.e.keys.closed.Load() {
		return ErrDBClosed
	}
	if now, nowClocks, ok := splitDelete(r.e, asked, own, checked); !ok ||
		!slices.Equal(now, keys) || !slices.Equal(nowClocks, clocks) {
		return errors.Wrap(state.ErrStale, "the keys of a delete changed")
	}
	if d != nil {
		ended, err := logIntents(r.e, d)
		if err != nil {
			return err
		}
		keys = append(keys, ended...)
	} else if len(keys) > 0 {
		var entry log.Entry
		for _, key := range keys {
			entry.Add(&log.Intent{Key: key})
		}
		if _, err := r.e.log.Append(&entry).Wait(); err != nil {
			return closedError(err)
		}
	}
	r.e.askAgain(asked)
	if len(keys) == 0 {
		if r.e.keys.retry(asked) {
			r.e.askDelete()
		}
		return nil
	}
	for _, key := range keys {
		r.drop(key)
	}
	r.e.keys.markAsked(keys, asked)
	r.e.askDelete()
	return nil
}

// beginIntents begins the delete of keys and clocks through their delete intents, as
// state.BeginIntents does. It returns ErrDBClosed once the engine starts to close.
func beginIntents(e *engine, keys, clocks []ChannelKey) (*state.Delete, error) {
	if !e.appends.enter() {
		return nil, ErrDBClosed
	}
	defer e.appends.exit()
	d, err := e.state.BeginIntents(keys, clocks)
	return d, closedError(err)
}

// logIntents logs the entry of d, a delete of beginIntents, and returns the clocks
// that the entry ends. It returns ErrDBClosed once the engine starts to close.
func logIntents(e *engine, d *state.Delete) ([]ChannelKey, error) {
	if !e.appends.enter() {
		return nil, ErrDBClosed
	}
	defer e.appends.exit()
	if err := d.LogIntents(); err != nil {
		return nil, closedError(err)
	}
	return d.EndedClocks, nil
}

// removeDeleted removes the files of each key with a live delete intent that no open
// writer claims. The close of a writer asks for it again. A clock goes only once no
// other key stores a segment on it and no channel names it as its index, so it keeps
// its intent until then. A key whose removal failed waits for its next delete or the
// next Open. removeDeleted returns when ctx ends.
func removeDeleted(ctx context.Context, e *engine) {
	idle, failed := e.keys.removals()
	if idle {
		return
	}
	// A key with a live intent gains no writer claim, as OpenWriter refuses it. A
	// delete may still claim it, and the state then refuses its Tombstone of the key.
	snapshot, claimed, err := e.state.Claimed()
	if err != nil {
		e.errorHandler(errors.Mark(
			errors.Wrap(err, "failed to remove the files of the deleted channels"),
			ErrRemoveFailed,
		))
		return
	}
	pending := set.New(snapshot.Intents...)
	for key := range failed {
		pending.Remove(key)
	}
	users := clockUsers(snapshot)
	kills := lo.GroupBy(
		snapshot.Kills,
		func(k state.Kill) ChannelKey { return k.Key },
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
			used, err := e.usedInParts(key, kills, nil)
			if err != nil {
				pending.Remove(key)
				err = removeFailedError(key, err)
				e.removalEnded(key, false, false, err)
				e.errorHandler(err)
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
	e.keys.hold(pending)
}

// removeKey removes the files of the deleted key, and reports whether its Drop is
// durable. A failure goes to the error handler, and a stop of Run to the Debug log. A
// key whose removal fails before its Drop keeps its intent, so a Delete of the key, a
// later pass, or the next Open finishes it. A key whose directory a failed or stopped
// removal leaves after the Drop is torn, so a Delete of the key or the next Open
// removes the directory.
func removeKey(ctx context.Context, e *engine, key ChannelKey) (dropped bool) {
	sequence, err := dropKey(e, key)
	if dropped = err == nil; dropped {
		err = removeDropped(ctx, e, key, sequence)
	}
	stopped := err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err())
	if err != nil && !stopped {
		err = removeFailedError(key, err)
	}
	for e.removalEnded(key, dropped, stopped, err) {
		if err = e.dropDir(key); err != nil {
			err = removeFailedError(key, err)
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
		e.errorHandler(err)
	}
	return dropped
}

// markDropped writes names.Dropped in the channel directory dir when dir holds a file
// that cutShortFile does not report. The caller syncs dir.
func markDropped(fs xfs.FS, dir string) error {
	infos, err := fs.List(dir)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(infos, func(info xfs.FileInfo) bool {
		return !cutShortFile(info)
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
func dropKey(e *engine, key ChannelKey) (uint64, error) {
	dir := names.Dir(key)
	exists, err := e.fs.Exists(dir)
	if err != nil {
		return 0, err
	}
	if exists {
		if err = markDropped(e.fs, dir); err != nil {
			return 0, err
		}
		if err = e.fs.Remove(path.Join(dir, names.Channel)); err != nil {
			return 0, err
		}
		if err = e.fs.SyncDir(dir); err != nil {
			return 0, err
		}
	}
	var entry log.Entry
	entry.Add(&log.Drop{Key: key})
	return e.log.Append(&entry).Wait()
}

// removeDropped hands the directory of the dropped key to the engine once the log
// covers the Drop of sequence. The engine removes the directory when no read may use a
// segment file in it.
func removeDropped(
	ctx context.Context,
	e *engine,
	key ChannelKey,
	sequence uint64,
) error {
	// Once Settle returns, the state has pushed the Deads of the Drop into cover.
	if err := e.state.Settle(); err != nil {
		return err
	}
	if err := e.waitCovered(ctx, sequence); err != nil {
		return err
	}
	return e.dropDir(key)
}
