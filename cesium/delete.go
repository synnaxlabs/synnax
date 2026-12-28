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

	"github.com/synnaxlabs/cesium/internal/remove"
	"github.com/synnaxlabs/x/telem"
)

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
	db.guard.Check()
	if err := db.engine.WriteError(); err != nil {
		return err
	}
	<-db.engine.Ready
	return remove.DeleteChannels(db.reads, keys)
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
	return db.engine.Keys.WaitRemoved(ctx, keys)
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
	db.guard.Check()
	return remove.ClocksOfDelete(ctx, db.engine, keys, tr)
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
//
// The history changes of the delete are HistoryDeleted. ExpireTimeRange is for a caller
// that deletes samples by their age.
func (db *DB) DeleteTimeRange(
	ctx context.Context,
	keys, clocks []ChannelKey,
	timeRanges ...telem.TimeRange,
) error {
	return db.deleteTimeRanges(ctx, HistoryDeleted, keys, clocks, timeRanges)
}

// ExpireTimeRange deletes as DeleteTimeRange does, for a caller that keeps samples only
// for a time, once that time ends. The history changes of the delete are
// HistoryExpired.
func (db *DB) ExpireTimeRange(
	ctx context.Context,
	keys, clocks []ChannelKey,
	timeRanges ...telem.TimeRange,
) error {
	return db.deleteTimeRanges(ctx, HistoryExpired, keys, clocks, timeRanges)
}

func (db *DB) deleteTimeRanges(
	ctx context.Context,
	kind HistoryKind,
	keys, clocks []ChannelKey,
	timeRanges []telem.TimeRange,
) error {
	db.guard.Check()
	return remove.DeleteTimeRanges(
		ctx,
		db.engine,
		db.historyChanges.Notify,
		kind,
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
	db.guard.Check()
	return remove.PreviewDelete(ctx, db.reads, keys, clocks, timeRanges, inside)
}

// DeletePreview is the answer of DB.PreviewDelete.
type DeletePreview = remove.DeletePreview
