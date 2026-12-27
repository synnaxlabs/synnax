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
	"path"
	"time"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type GCConfig struct {
	// TryInterval is the time that the check of the converted segments waits before it
	// tries again a cut that a claim held back.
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
	// check of the converted segments. It also limits the files that this work makes,
	// each of which counts as 4 MiB. A file that frees space does not count.
	//
	// [OPTIONAL] Default: 16 MiB
	Rate telem.Size
}

var _ config.Config[GCConfig] = GCConfig{}

// Override implements config.Config.
func (cfg GCConfig) Override(other GCConfig) GCConfig {
	cfg.TryInterval = override.Numeric(cfg.TryInterval, other.TryInterval)
	cfg.Threshold = override.Numeric(cfg.Threshold, other.Threshold)
	cfg.Rate = override.Numeric(cfg.Rate, other.Rate)
	return cfg
}

// Validate implements config.Config.
func (cfg GCConfig) Validate() error {
	v := validate.New()
	v.Positive("gc_try_interval", cfg.TryInterval)
	v.Positive("gc_threshold", cfg.Threshold)
	v.Positive("gc_rate", cfg.Rate)
	return v.Error()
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
// key that Open skipped. A removal that fails goes to the error handler, and the next
// Open removes the files.
//
// Delete waits until Run or Close starts, and returns ErrDBClosed at a Close or once
// the stop of Run closes the log. While the recovery entry of Open is pending, it
// deletes nothing and returns the cause. The files go while Run runs. A segment file
// that an open read uses stays until no read uses it, and the directory of the key goes
// with its last segment file. Until that removal ends, which is after the root syncs, a
// read or a write of the key fails with ErrChannelNotFound. A removal that an open read
// still holds when Run ends finishes at the next Open. A Delete of a key whose removal
// failed also tries the removal again. A key of keys can also be a clock with no
// channel, such as one that Clocks returns. Delete deletes such a clock only when no
// key outside keys uses it after the delete: a writer that claims it, samples on it
// that are not durable, or a segment of another key on it keeps it, and Delete then
// leaves it with no error.
func (db *DB) Delete(keys []ChannelKey) error {
	db.guard.check()
	if err := db.engine.writeError(); err != nil {
		return err
	}
	<-db.engine.ready
	return deleteChannels(db.reads, keys)
}

// WaitRemoved returns nil once the removal by Run ended for each key of keys. It
// returns at once for a key with no pending removal, and a key whose directory a
// removal left after its Drop counts as done. The directory of a key can outlast the
// wait, until each read that uses its files and each removal of one of its files in
// progress ends. A failure of that later removal goes only to the error handler. It
// returns the failed removal of a key of keys, marked with ErrRemoveFailed, until a
// later delete of the key asks for its removal again. While a key of keys waits for
// other keys to go, such as an index for its deleted data channels, it also returns the
// failed removal of another key, as Run tries that key again only at its next delete or
// at the next Open. Otherwise a failed removal of another key does not end the wait. It
// returns an error when Run returns before the removals end, and ctx.Err() when ctx
// ends.
func (db *DB) WaitRemoved(ctx context.Context, keys []ChannelKey) error {
	return db.engine.keys.waitRemoved(ctx, keys)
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
		if names.IsUndone(e.Name()) {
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
// a later delete. While the recovery entry of Open is pending, it returns the cause, as
// the delete does. It returns ErrDBClosed after Close, and the error of ctx when ctx
// ends first.
func (db *DB) Clocks(
	ctx context.Context,
	keys []ChannelKey,
	tr telem.TimeRange,
) ([]ChannelKey, error) {
	db.guard.check()
	return clocksOfDelete(ctx, db.engine, keys, tr)
}

// DeleteTimeRange deletes the data of the given channels in each of timeRanges. It
// deletes nothing with no time range. It returns an error if one of the channels is an
// index channel and other channels depend on it in a time range. DeleteTimeRange is
// idempotent, but when the channel does not exist, it returns ErrChannelNotFound, and
// ErrMetaInvalid when Open skipped its directory. It deletes nothing and returns
// ctx.Err() if ctx is already canceled. A step, as below, deletes nothing and returns
// an error when one of its time ranges reaches only a part of a domain that no read
// shows, because a delete of v0.62.0 lost its start or end, and that the next Open can
// show again. The same holds for a delete of an index whose timestamps such a domain of
// one of its channels needs, unless keys holds that channel.
//
// It deletes the time ranges from the newest to the oldest, in as few steps as the log
// can take. Each step deletes its time ranges from every channel or from none. A step
// that fails, or a ctx that ends, ends the call, and what the steps before it deleted
// stays deleted.
//
// Writers that open on a time range in a channel it deletes, or in a dependent of an
// index it deletes, wait until its step ends. It calls the history handlers after each
// step ends, so a handler may call the DB. DeleteTimeRange waits until Run or Close
// starts, and returns ErrDBClosed after Close or the stop of Run. While the recovery
// entry of Open is pending, it deletes nothing and returns the cause. A commit that
// reaches a time range waits until its step ends. A step fails with a HeldError when
// the claim of a bounded writer, or the range of a DeleteTimeRange in flight on one of
// its channels, reaches one of its time ranges. Otherwise, it waits until no other
// DeleteTimeRange is in flight on one of its channels. A claim between the time ranges
// changes nothing.
//
// A writer that is not bounded goes on during the delete. In each channel that it
// records, the delete keeps the newest durable sample and each sample that is not
// durable yet, and in an index each timestamp that a sample left needs. When a time
// range also holds data of such a channel that is newer than its recording, its step
// deletes nothing and returns an error that wraps validate.ErrValidation.
//
// In a channel of a type with keyframes, the delete can end before a time range does:
// at the keyframe that the first sample after it needs. The delete of the clock of that
// channel then ends there too, and a delete with nothing left before that keyframe
// takes no sample of the channel.
//
// DeleteTimeRange also deletes, in the same steps, the parts of timeRanges in the
// stamps of each of clocks, a clock with no channel, that no key outside keys uses.
// Clocks returns the clocks to pass, and nil passes none. The reach of a writer claim,
// and samples that are not durable yet, keep their stamps, and never refuse the delete.
// When no key uses a clock after the delete, DeleteTimeRange deletes the whole clock as
// Delete does. It skips a key of clocks that has a channel or that is not a clock, and
// reports no history change for a clock.
func (db *DB) DeleteTimeRange(
	ctx context.Context,
	keys, clocks []ChannelKey,
	timeRanges ...telem.TimeRange,
) error {
	db.guard.check()
	return deleteTimeRanges(
		ctx,
		db.engine,
		db.historyChanges.Notify,
		keys,
		clocks,
		timeRanges,
	)
}

// PreviewDelete returns what a DeleteTimeRange of keys and clocks over each of
// timeRanges takes and frees, and how much of it lies in each of inside. It deletes
// nothing, claims nothing, and never makes a write wait. It reads the records of the
// samples and no sample, so it estimates a time range that starts or ends inside a
// stretch of samples. It counts the samples that a delete keeps for a recording or for
// later video as deleted.
//
// It returns the errors of DeleteTimeRange for a key, a time range, a closed DB, and a
// pending recovery entry, but not the refusals of a delete that a writer or the use of
// an index causes. It returns an error that wraps ErrPartReadFailed when it cannot read
// a part that can hold samples of the delete, or any part when it counts clocks, since
// that part can hold samples that use their stamps.
func (db *DB) PreviewDelete(
	ctx context.Context,
	keys, clocks []ChannelKey,
	timeRanges, inside []telem.TimeRange,
) (DeletePreview, error) {
	db.guard.check()
	return previewDelete(ctx, db.reads, keys, clocks, timeRanges, inside)
}

// clockInUse returns the refusal of a delete of tr from clock while dependent, a
// channel that clock times, holds data in tr.
func clockInUse(clock, dependent ChannelKey, tr telem.TimeRange) error {
	return channel.Wrap(clock, errors.Wrapf(
		channel.Wrap(dependent, errors.New("needs these timestamps")),
		"cannot delete the timestamps in the time range %s",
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
