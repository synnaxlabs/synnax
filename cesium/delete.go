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
	"os"
	"path"
	"slices"
	"strconv"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

type GCConfig struct {
	// MaxGoroutine is the maximum number of Goroutines that can be launched for each
	// try of garbage collection.
	MaxGoroutine uint
	// TryInterval is the time between the starts of two tries of garbage collection on
	// the old layout. On the pointer log layout, it is the time that the check of the
	// converted segments waits before it tries again a cut that a claim held back.
	//
	// [OPTIONAL] Default: 30 seconds
	TryInterval time.Duration
	// Threshold is the minimum tombstone proportion of the Filesize to trigger a GC.
	// Must be in (0, 1]. Zero takes the default, so set a small positive value instead.
	//
	// [OPTIONAL] Default: 0.2
	Threshold float32
	// Rate is the most bytes a second that the background reads of the pointer log
	// layout take together: the rewrites of the segments that pass Threshold, and the
	// check of the converted segments.
	//
	// [OPTIONAL] Default: 16 MiB
	Rate telem.Size
}

var _ config.Config[GCConfig] = GCConfig{}

// Override implements config.Config.
func (cfg GCConfig) Override(other GCConfig) GCConfig {
	cfg.TryInterval = override.Numeric(cfg.TryInterval, other.TryInterval)
	cfg.Threshold = override.Numeric(cfg.Threshold, other.Threshold)
	cfg.MaxGoroutine = override.Numeric(cfg.MaxGoroutine, other.MaxGoroutine)
	cfg.Rate = override.Numeric(cfg.Rate, other.Rate)
	return cfg
}

// Validate implements config.Config.
func (cfg GCConfig) Validate() error {
	v := validate.New()
	v.Positive("gc_try_interval", cfg.TryInterval)
	v.Positive("gc_threshold", cfg.Threshold)
	v.Positive("max_goroutine", cfg.MaxGoroutine)
	v.Positive("gc_rate", cfg.Rate)
	return v.Error()
}

func keyToDirName(ch ChannelKey) string { return strconv.FormatUint(uint64(ch), 10) }

// dirNameToKey returns the key whose directory is name. A name that keyToDirName does
// not write, such as 07, names no channel.
func dirNameToKey(name string) (ChannelKey, error) {
	key, err := strconv.ParseUint(name, 10, 32)
	if err != nil {
		return 0, err
	}
	if keyToDirName(ChannelKey(key)) != name {
		return 0, errors.Newf("%s is not the directory of a channel", name)
	}
	return ChannelKey(key), nil
}

// Delete deletes the channels with the given keys and skips keys with no channel. It
// never refuses. It returns once the delete is durable, so a crash before the files go
// leaves the next Open to remove them. When it cannot make the delete durable, Delete
// returns the error before it drops a channel. Each later Delete then fails until the
// next Open. A new writer or iterator on a deleted channel fails at once, and the files
// of the channel go in the background once no writer, iterator, or hold is open on it,
// in the call or at the close of the last one. The files of an index go only after the
// files of each channel that it indexes. Delete also removes the directory that an
// older Core wrote for a virtual channel with one of the keys, and the directory of a
// key that Open skipped. Close waits for the removals. A removal that fails goes to the
// error handler, and the next Open removes the files.
//
// On the pointer log layout, Delete waits until Run or Close starts, and returns
// ErrDBClosed at a Close or once the stop of Run closes the log. While the recovery
// entry of Open is pending, it deletes nothing and returns the cause. The files go
// while Run runs. A segment file that an open read uses stays until no read uses it,
// and the directory of the key goes with its last segment file. Until that removal
// ends, which is after the root syncs, a channel of the key cannot be created. A
// removal that an open read still holds when Run ends finishes at the next Open. A
// Delete of a key whose removal failed also tries the removal again. A key of keys can
// also be a clock with no channel, such as one that Clocks returns. Delete deletes such
// a clock only when no key outside keys uses it after the delete: a writer that claims
// it, samples on it that are not durable, or a segment of another key on it keeps it,
// and Delete then leaves it with no error.
func (db *DB) Delete(keys []ChannelKey) error {
	db.guard.check()
	if db.engine != nil {
		if err := db.restartError(); err != nil {
			return err
		}
		<-db.engine.ready
		return db.deleteLog(keys)
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.closed.Load() {
		return ErrDBClosed
	}
	keys = lo.Filter(lo.Uniq(keys), func(key ChannelKey, _ int) bool {
		_, ok := db.mu.dbs.unary[key]
		return ok || db.mu.virtualDirs.Contains(key) || db.mu.skippedDirs.Contains(key)
	})
	if len(keys) == 0 {
		return nil
	}
	if err := db.intents.add(keys); err != nil {
		return err
	}
	for _, key := range keys {
		db.drop(key)
	}
	return nil
}

// drop removes the channel key, which has a live intent, from db and drops its files.
// The caller must hold db.mu.
func (db *DB) drop(key ChannelKey) {
	if db.mu.virtualDirs.Contains(key) || db.mu.skippedDirs.Contains(key) {
		db.mu.virtualDirs.Remove(key)
		db.mu.skippedDirs.Remove(key)
		releaseIndex := db.mu.indexRetains[key]
		delete(db.mu.indexRetains, key)
		db.startRemoval(key, releaseIndex)
		return
	}
	u := db.mu.dbs.unary[key]
	delete(db.mu.dbs.unary, key)
	releaseIndex := db.mu.indexRetains[key]
	delete(db.mu.indexRetains, key)
	db.drops.Lock()
	db.drops.pending.Add(&u)
	db.drops.Unlock()
	u.Drop(func() { db.free(&u, releaseIndex) })
}

// free starts the removal of the files of the dropped channel u. Once Close starts,
// free removes nothing, and the next Open removes the files, unless a removal that
// Close waits for frees u as its index.
func (db *DB) free(u *unary.DB, releaseIndex func()) {
	db.drops.Lock()
	defer db.drops.Unlock()
	db.drops.pending.Remove(u)
	if db.closed.Load() && db.releasing.Load() == 0 {
		if releaseIndex != nil {
			db.drops.kept = append(db.drops.kept, releaseIndex)
		}
		return
	}
	db.startRemoval(u.Channel().Key, releaseIndex)
}

// startRemoval removes the directory of key in the background, then clears the intent
// of key and releases its retain on its index. A failed removal goes to the error
// handler and keeps the retain until Close, so that the index stays for the next Open,
// which loads both channels and removes the files.
func (db *DB) startRemoval(key ChannelKey, releaseIndex func()) {
	db.removals.Go(func() {
		// The removal is durable only after the root syncs, so the clear waits for it.
		err := removeChannelDir(db.fs, keyToDirName(key))
		if err == nil {
			err = db.fs.SyncDir("")
		}
		if err != nil {
			db.errorHandler(removeFailedError(key, err))
			if releaseIndex != nil {
				db.drops.Lock()
				db.drops.kept = append(db.drops.kept, releaseIndex)
				db.drops.Unlock()
			}
			return
		}
		if err := db.intents.clear(key); err != nil {
			db.errorHandler(channel.Wrap(key, err))
		}
		if releaseIndex != nil {
			// The free of the index runs in the release, and Close waits for this
			// removal, so the index's removal can start after Close starts.
			db.releasing.Add(1)
			releaseIndex()
			db.releasing.Add(-1)
		}
	})
}

// removeFailedError returns err, a failed removal of the files of the deleted key,
// marked with ErrRemoveFailed.
func removeFailedError(key ChannelKey, err error) error {
	return channel.Wrap(key, errors.Mark(
		errors.Wrap(err, "failed to remove the files of a deleted channel"),
		ErrRemoveFailed,
	))
}

// removeChannelDir removes the data files of the channel directory name in fs, then its
// metadata, then the directory, so that a directory with no metadata holds no data. It
// keeps the files of an undone pointer log layout, and then syncs the directory in
// place of removing it.
func removeChannelDir(fs xfs.FS, name string) error {
	entries, err := fs.List(name)
	if err != nil {
		return err
	}
	undone := false
	for _, e := range entries {
		if undoneFile(e.Name()) {
			undone = true
			continue
		}
		if e.Name() == meta.File {
			continue
		}
		if err = fs.Remove(path.Join(name, e.Name())); err != nil {
			return err
		}
	}
	if err = fs.Remove(path.Join(name, meta.File)); err != nil {
		return err
	}
	if undone {
		return fs.SyncDir(name)
	}
	return fs.Remove(name)
}

// undoneOnly reports whether the channel directory name in fs holds only files of an
// undone pointer log layout, which a delete keeps.
func undoneOnly(fs xfs.FS, name string) (bool, error) {
	entries, err := fs.List(name)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if !undoneFile(e.Name()) {
			return false, nil
		}
	}
	return len(entries) > 0, nil
}

// removeUncreated removes name from fs. When name is a directory that holds files of an
// undone pointer log layout, it keeps those files, as a delete does.
func removeUncreated(fs xfs.FS, name string) error {
	info, err := fs.Stat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fs.Remove(name)
	}
	entries, err := fs.List(name)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(entries, func(e xfs.FileInfo) bool {
		return undoneFile(e.Name())
	}) {
		return removeChannelDir(fs, name)
	}
	return fs.Remove(name)
}

// deletedDirInfix marks a channel directory that a delete of an older Core renamed and
// that waits for removal.
const deletedDirInfix = "-DELETE-"

// removeDirs removes the named directories in the background. A failed removal goes to
// the error handler, and the next Open retries it.
func (db *DB) removeDirs(names ...string) {
	if len(names) == 0 {
		return
	}
	db.removals.Go(func() {
		for _, name := range names {
			if err := db.fs.Remove(name); err != nil {
				db.errorHandler(errors.Mark(
					errors.Wrapf(
						err,
						"failed to remove the deleted channel directory %s",
						name,
					),
					ErrRemoveFailed,
				))
			}
		}
	})
}

// Clocks returns, in rising order, the clocks with no channel that the deletes of keys
// can end. With a zero tr, it returns each clock of a segment of keys, in memory or in
// parts, that no other key stores a segment on, for a Delete of keys and the clocks. A
// key with a delete intent counts as gone. With a non-zero tr, it returns each clock of
// a segment of keys that can reach tr, for a DeleteTimeRange of keys over tr with the
// clocks. A record of keys in a part that is not packed can make it return each clock
// of that part, also one that keys do not use in tr; DeleteTimeRange skips such a
// clock. It never returns a clock with a channel, such as an index. The answer can be
// old once it returns, and the delete checks it again. A part that it cannot read goes
// to the error handler, and it leaves out each clock that it could find or prove
// unused only through that part, so the delete of keys goes on and the clock stays for
// a later delete. On the old layout, it returns no clock. It returns ErrDBClosed after
// Close, and the error of ctx when ctx ends first.
func (db *DB) Clocks(
	ctx context.Context,
	keys []ChannelKey,
	tr telem.TimeRange,
) ([]ChannelKey, error) {
	db.guard.check()
	if db.engine == nil {
		return nil, nil
	}
	return db.clocksLog(ctx, keys, tr)
}

// DeleteTimeRange deletes a time range of data in the database in the given channels
// This method return an error if the channel to be deleted is an index channel and
// there are other channels depending on it in the time range. DeleteTimeRange is
// idempotent, but when the channel does not exist, it returns ErrChannelNotFound, and
// ErrMetaInvalid when Open skipped its directory. It deletes nothing and returns
// ctx.Err() if ctx is already canceled. It also deletes nothing and returns an error
// when tr reaches only a part of a domain that no read shows, because a delete of
// v0.62.0 lost its start or end, and that the next Open can show again. The same holds
// for a delete of an index whose timestamps such a domain of one of its channels needs,
// unless keys holds that channel.
//
// Writers that open on tr in a channel it deletes, or in a dependent of an index it
// deletes, wait until it releases tr. So does CreateChannel of a new dependent. It
// releases tr before it calls the history handlers, so a handler may call the DB. On
// the pointer log layout, DeleteTimeRange waits until Run or Close starts, deletes from
// every channel or from none, and returns ErrDBClosed after Close or the stop of Run.
// While the recovery entry of Open is pending, it deletes nothing and returns the
// cause. A commit that reaches tr fails with a HeldError that also wraps
// validate.ErrValidation, and DeleteTimeRange fails with a HeldError when the claim of
// an open writer, or the range of a DeleteTimeRange in flight on one of its channels,
// reaches tr. Otherwise, it waits until no other DeleteTimeRange is in flight on one of
// its channels.
//
// On the pointer log layout, DeleteTimeRange also deletes, in the same entry, the parts
// of tr in the stamps of each of clocks, a clock with no channel, that no key outside
// keys uses. Clocks returns the clocks to pass, and nil passes none. The reach of a
// writer claim, and samples that are not durable yet, keep their stamps, and never
// refuse the delete. When no key uses a clock after the delete, DeleteTimeRange deletes
// the whole clock as Delete does. It skips a key of clocks that has a channel or that
// is not a clock, and reports no history change for a clock.
func (db *DB) DeleteTimeRange(
	ctx context.Context,
	keys, clocks []ChannelKey,
	tr telem.TimeRange,
) error {
	db.guard.check()
	var (
		changes []HistoryChange
		err     error
	)
	if db.engine != nil {
		changes, err = db.deleteTimeRangeLog(ctx, keys, tr, clocks)
	} else {
		changes, err = db.deleteTimeRange(ctx, keys, tr)
	}
	for _, c := range changes {
		db.historyChanges.Notify(ctx, c)
	}
	return err
}

// deleteTimeRange deletes as DeleteTimeRange does, and returns the history change of
// each channel that it removed data from, also when it fails after a delete.
func (db *DB) deleteTimeRange(
	ctx context.Context,
	chs []ChannelKey,
	tr telem.TimeRange,
) (changes []HistoryChange, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	targets, end, err := db.startTimeRangeDelete(chs)
	if err != nil {
		return nil, err
	}
	defer end()
	dels, releases, err := openTimeRangeDeletes(ctx, targets, tr)
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	for _, del := range dels {
		trs, err := del.del(ctx)
		for _, tr := range trs {
			changes = append(changes, HistoryChange{Key: del.key, TimeRange: tr})
		}
		if err != nil {
			return changes, err
		}
	}
	return changes, nil
}

// openTimeRangeDeletes takes each target for a delete of tr, and returns the deletes
// with their data channels first, since those resolve their offsets through the index.
// It returns the release of each target it took. When it fails, it releases each
// target it took and returns none.
func openTimeRangeDeletes(
	ctx context.Context,
	targets []deleteTarget,
	tr telem.TimeRange,
) (dels []keyDelete, releases []func(), err error) {
	var (
		dataDels  = make([]keyDelete, 0, len(targets))
		indexDels = make([]keyDelete, 0, len(targets))
		held      = make([]func(), 0, len(targets))
	)
	defer func() {
		if err != nil {
			for _, release := range held {
				release()
			}
		}
	}()
	// Take every channel before the first delete, so that a channel a writer claims
	// refuses the call before it deletes anything. The key order keeps two deletes from
	// waiting on each other.
	for _, t := range targets {
		if t.dependent {
			hasData, release, err := t.db.OpenHold(ctx, tr)
			if err != nil {
				return nil, nil, err
			}
			held = append(held, release)
			if hasData {
				return nil, nil, indexInUse(t.index.Key, t.db.Channel().Key, tr)
			}
			continue
		}
		del, release, err := t.db.OpenDelete(ctx, tr)
		if err != nil {
			return nil, nil, err
		}
		held = append(held, release)
		kd := keyDelete{key: t.db.Channel().Key, del: del}
		if t.db.Channel().IsIndex {
			indexDels = append(indexDels, kd)
		} else {
			dataDels = append(dataDels, kd)
		}
	}
	return slices.Concat(dataDels, indexDels), held, nil
}

// keyDelete is the delete of one channel that DeleteTimeRange opened.
type keyDelete struct {
	key ChannelKey
	del func(context.Context) ([]telem.TimeRange, error)
}

// deleteTarget is a channel that DeleteTimeRange takes before it deletes.
type deleteTarget struct {
	db unary.DB
	// index is the channel that db depends on, set when dependent is true.
	index channel.Channel
	// dependent is true when DeleteTimeRange only holds db to keep data out of the
	// time range of an index it deletes.
	dependent bool
}

// indexDelete records the index channels that a DeleteTimeRange deletes from. done
// closes when the delete returns.
type indexDelete struct {
	indexes set.Set[ChannelKey]
	done    chan struct{}
}

// startTimeRangeDelete returns the unary channels in chs and the dependents of the
// index channels in chs, sorted by key. It records the index channels until end runs,
// so that CreateChannel waits to add a dependent of one of them.
func (db *DB) startTimeRangeDelete(
	chs []ChannelKey,
) (targets []deleteTarget, end func(), err error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	var (
		deleted = make(set.Set[ChannelKey], len(chs))
		indexes = make(set.Set[ChannelKey])
	)
	for _, ch := range lo.Uniq(chs) {
		uDB, ok := db.mu.dbs.unary[ch]
		if !ok {
			return nil, nil, db.noChannelError(ch)
		}
		deleted.Add(ch)
		targets = append(targets, deleteTarget{db: uDB})
		if uDB.Channel().IsIndex {
			indexes.Add(ch)
		}
	}
	for key, uDB := range db.mu.dbs.unary {
		idx := uDB.Channel().Index
		if key == idx || !indexes.Contains(idx) || deleted.Contains(key) {
			continue
		}
		idxDB := db.mu.dbs.unary[idx]
		targets = append(targets, deleteTarget{
			db:        uDB,
			index:     idxDB.Channel(),
			dependent: true,
		})
	}
	slices.SortFunc(targets, func(a, b deleteTarget) int {
		return cmp.Compare(a.db.Channel().Key, b.db.Channel().Key)
	})
	return targets, db.recordIndexDelete(indexes), nil
}

// recordIndexDelete records a DeleteTimeRange on indexes until end runs, so that
// CreateChannel waits to add a channel on one of them. The caller holds db.mu.
func (db *DB) recordIndexDelete(indexes set.Set[ChannelKey]) (end func()) {
	if len(indexes) == 0 {
		return func() {}
	}
	del := &indexDelete{indexes: indexes, done: make(chan struct{})}
	db.mu.indexDeletes = append(db.mu.indexDeletes, del)
	return func() {
		db.mu.Lock()
		defer db.mu.Unlock()
		db.mu.indexDeletes = slices.DeleteFunc(
			db.mu.indexDeletes,
			func(d *indexDelete) bool { return d == del },
		)
		close(del.done)
	}
}

// indexInUse returns the refusal of a delete of tr from index while dependent, a
// channel on index, holds data in tr.
func indexInUse(index, dependent ChannelKey, tr telem.TimeRange) error {
	return channel.Wrap(index, errors.Wrapf(
		channel.Wrap(dependent, errors.New("depends on the index")),
		"cannot delete the index on the time range %s",
		tr,
	))
}

// uncheckedFall returns the refusal of a delete of tr from key, which would cut a
// pointer at a stamp above its last one, where converted stamps fall that no check
// cut yet.
func uncheckedFall(key ChannelKey, tr telem.TimeRange) error {
	return channel.Wrap(key, errors.Wrapf(
		validate.ErrValidation,
		"cannot delete the time range %s yet, since the stamps of the converted data "+
			"fall at one of its ends; the delete works once the check has checked "+
			"those samples",
		tr,
	))
}

// indexDeleteDone returns a channel that closes when a running DeleteTimeRange on the
// index of a channel in chs returns, or nil if none runs. The caller must hold db.mu.
func (db *DB) indexDeleteDone(chs []Channel) <-chan struct{} {
	for _, del := range db.mu.indexDeletes {
		for _, ch := range chs {
			if !ch.IsIndex && del.indexes.Contains(ch.Index) {
				return del.done
			}
		}
	}
	return nil
}

func (db *DB) garbageCollect(ctx context.Context, maxGoRoutine uint) error {
	_, span := db.T.Debug(ctx, "garbage_collect")
	defer span.End()
	sCtx, cancel := signal.WithCancel(ctx)
	defer cancel()
	db.mu.RLock()
	pending := make(chan unary.DB, len(db.mu.dbs.unary))
	for _, uDB := range db.mu.dbs.unary {
		pending <- uDB
	}
	db.mu.RUnlock()
	close(pending)
	for i := range min(int(maxGoRoutine), len(pending)) {
		sCtx.Go(func(ctx context.Context) error {
			for uDB := range pending {
				// A collection rewrites files and does not stop for ctx.
				select {
				case <-ctx.Done():
					return nil
				default:
				}
				if err := uDB.GarbageCollect(ctx); err != nil {
					return err
				}
			}
			return nil
		}, signal.RecoverWithErrOnPanic(), signal.WithKeyf("garbage_collect_%d", i))
	}
	return sCtx.Wait()
}

func (db *DB) startGC(sCtx signal.Context, opts *options) {
	signal.GoTick(
		sCtx,
		opts.gcCfg.TryInterval,
		func(ctx context.Context, time time.Time) error {
			err := db.garbageCollect(ctx, opts.gcCfg.MaxGoroutine)
			if err != nil {
				db.L.Error("garbage collection error", zap.Error(err))
			}
			return nil
		},
		signal.WithRetryOnPanic(10),
		signal.WithBaseRetryInterval(opts.restartInterval),
		signal.RecoverWithoutErrOnPanic(),
		signal.WithKey("gc-ticker"),
	)
}
