// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package cesium is an embedded time-series database for telemetry. It stores the
// samples of each channel on disk and lets callers write, read, and delete them by time
// range.
package cesium

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

type (
	ChannelKey = channel.Key
	Frame      = channel.Frame
	// ChannelError is an error of one channel. It carries the key of the channel, so a
	// caller that holds channel records can name it.
	ChannelError = channel.Error
	// PartError is the error of a failed read of a part, which holds old records. It
	// carries the identity of the part and the time range of its samples, and wraps
	// ErrPartReadFailed.
	PartError = checkpoint.PartError
)

var (
	ErrDBClosed        = resource.NewClosedError("cesium.db")
	ErrChannelNotFound = channel.ErrNotFound
	// ErrOpen is wrapped by the refusal of Close while Run runs.
	ErrOpen = resource.ErrOpen
	// ErrRemoveFailed marks an error of the error handler: a removal of the files of a
	// deleted channel failed, and the next Open removes them.
	ErrRemoveFailed = errors.New("failed to remove the files of a deleted channel")
	// ErrCleanFailed marks an error of the error handler: storage failed to clean the
	// files, or the ends of files, that no data needs, such as a segment file with no
	// live data or an old log. The next Open tries again, and so does each later log
	// switch for an old log.
	ErrCleanFailed = checkpoint.ErrCleanFailed
	// ErrCheckpointFailed marks an error of the error handler: a log switch failed to
	// write the checkpoint of the log. Writes go on, and the logs grow until a later
	// switch writes one, when the clear handler gets ErrCheckpointFailed. Once the root
	// holds 16 logs, the log stops switching, and writes fail when it fills.
	ErrCheckpointFailed = checkpoint.ErrWriteFailed
	// ErrPartReadFailed marks an error of the error handler: the start or a log switch
	// could not read the records of a part, which a PartError names. Its file stays,
	// and each later switch tries the read again. It also marks the error of a call
	// that needs those records.
	ErrPartReadFailed = checkpoint.ErrPartReadFailed
	// ErrTakeoverRefused marks an error of Takeover because the first writer cannot
	// give its keys: when it failed, closed, or is bounded, or when the commit or the
	// sync of the move breaks it. Takeover moved no key of the clock that failed. Once
	// that writer closes, a write of the next writer claims its keys.
	ErrTakeoverRefused = errors.New("refused the takeover of the writer")
	// ErrDeletesDamaged marks an error of the error handler: Open found damaged records
	// of deletes, and the channels that they deleted keep their data.
	ErrDeletesDamaged = errors.New("damaged channel deletes")
	// ErrMetaInvalid marks an error of the error handler: Open skipped a channel
	// directory whose metadata is missing or invalid. It also marks the error of a
	// read, write, or time range delete that names the key of a skipped directory. The
	// samples of a data channel whose index Open skipped stay readable and deletable.
	ErrMetaInvalid = meta.ErrInvalid
	// ErrCorrupt marks the error of an Open on the pointer log, or of a read from it,
	// that found bytes which fail their checks. Repair can repair the root after such
	// an Open.
	ErrCorrupt = place.ErrCorrupt
	// ErrHeadsLost marks the ErrCorrupt of an Open on the pointer log of a root that
	// holds a part or a segment file and no head or log of its database. Repair makes a
	// new database in such a root and sets aside each segment file.
	ErrHeadsLost = errors.New("the heads and logs of the database are lost")
	// ErrLogSyncFailed marks an error of the error handler, and of each later Sync or
	// Close of a writer: a sync of the pointer log failed, and no write is durable
	// until the next Open.
	ErrLogSyncFailed = log.ErrSyncFailed
	// ErrSamplesTakenBack marks each error of the error handler for committed samples
	// that a failed Sync took out of view, which readers may have seen. The error names
	// the channel and the time range, and wraps the error of the Sync. It also marks
	// the error of that Sync where the call that ran it returns the error.
	ErrSamplesTakenBack = errors.New("took back committed samples that a sync lost")
	// ErrIdentity is the refusal of an Open on the pointer log of a root whose newest
	// head names a database other than the one that WithIdentity states, or names one
	// when WithIdentity states none. The Open changed no file. A lost or restored
	// record of the identity causes it, and so does an undo that left the files of the
	// pointer log in place.
	ErrIdentity = errors.New("the root holds the files of another database")
)

// HeldError is the refusal of a writer open, a write, a commit, or a delete that
// reaches the time range of another writer. It carries the time range of the writers
// that hold the refused time range, and the WriterConfig.Holder of each.
type HeldError = claim.HeldError

type DB struct {
	*options
	historyChanges observe.Observer[HistoryChange]
	// writers holds what the opens of the writers share.
	writers *writers
	// guard catches a skip predicate of a writer that calls into the DB.
	guard *skipGuard
	// engine holds the state and the files of the DB.
	engine *engine
	// reads holds what the iterators share.
	reads *reads
	// compact rewrites the segments that pass the candidate test of the state.
	compact *compactor
	// check gives each unchecked version 0 segment its check file and its checks.
	check *checker
	// run orders the start of Run against Close, and started is true once Run began.
	run     lifetime.Guard
	started atomic.Bool
	// runErr is the error of the engine, which Close returns again after Run.
	runErr error
}

// Identity is the identity of a database, and what the Open that returned it did.
type Identity struct {
	// DB is the database identity, which the caller keeps and passes to WithIdentity at
	// each later Open.
	DB uint64
	// Converted is true when the Open converted the old layout.
	Converted bool
	// Unread holds the old files and channel directories that the conversion left
	// unread, in rising order of channel key, then of file number, with the index file
	// of a key first.
	Unread []UnreadFile
}

// UnreadFile is a file of the old layout with no two agreeing reads in three, or the
// directory of a channel that does not convert. A conversion leaves it unread in place,
// where an undo still finds it. It converts the channel of a file without the samples
// of that file, and no sample of a directory.
type UnreadFile struct {
	// Channel is the key of the channel of the file.
	Channel ChannelKey
	// Name is the path of the file or directory from the root of the DB.
	Name string
	// Cause is why the channel of a directory does not convert. It is nil for a file.
	Cause error
	// TimeRange is the time range of the samples of the file. It is zero for the index
	// file of a channel, whose time ranges are unread, so its channel converts with no
	// samples, and for a directory.
	TimeRange telem.TimeRange
}

// Identity returns the identity of the database, and what its Open did.
func (db *DB) Identity() Identity { return db.engine.opened }

// Read reads from the database at the specified time range and outputs a frame.
func (db *DB) Read(
	ctx context.Context,
	tr telem.TimeRange,
	keys ...channel.Key,
) (frame Frame, err error) {
	db.guard.check()
	if db.engine.keys.closed.Load() {
		return frame, ErrDBClosed
	}
	_, span := db.T.Bench(ctx, "read")
	defer func() { err = span.EndWith(err) }()
	iter, err := db.OpenIterator(IteratorConfig{Channels: keys, Bounds: tr})
	if err != nil {
		return frame, err
	}
	defer func() { err = errors.Combine(err, iter.Close()) }()
	if !iter.SeekFirst(ctx) {
		return frame, err
	}
	for iter.Next(ctx, telem.TimeSpanMax) {
		frame = frame.Extend(iter.Value())
	}
	return frame, err
}

// OpenWriter opens a Writer of cfgs. EnableAutoCommit defaults to false. It returns
// ErrDBClosed if db is closed. It refuses a writer that stores data while the recovery
// entry of Open is pending, and returns the cause. When a group needs a new clock, it
// returns the error of the function of WithClockKeys, or an error when db has none.
func (db *DB) OpenWriter(ctx context.Context, cfgs ...WriterConfig) (*Writer, error) {
	db.guard.check()
	return db.writers.openWriter(ctx, cfgs...)
}

// SetRecordedClocks replaces the set of keys that can hold stamps and that the caller
// records as channels, one that times no other key included. A writer open never picks
// one of them as the clock of a group, and no delete of other keys takes their stamps.
// An open that must pick a clock fails until the first call. Make each call with the
// whole set, and make no two calls at once.
func (db *DB) SetRecordedClocks(keys []ChannelKey) {
	db.guard.check()
	db.engine.keys.Lock()
	defer db.engine.keys.Unlock()
	db.engine.keys.recorded = set.New(keys...)
}

// Takeover moves keys from the writer from to the writer to, which writes them on
// another clock. Open to with Inheriting, so that the claims of from do not refuse its
// open. Takeover first commits the samples of from on the clock of each key, with no
// skip, and syncs them. It leaves out a key that from does not claim, or that to claims
// or does not write.
//
// to claims each moved key from its start, after the newest stored sample of the key
// when that is later, or from its first write when it opened with no start. to starts a
// new segment of the key, in its own data type. A write of a moved key on from fails as
// a write of a key that another writer claims, until a Takeover moves the key back.
// Takeover waits for a time range delete of a moved key, and never fails for stored
// data: each commit of to checks it.
//
// Each clock of from moves its keys as one event. After an error, the keys of an
// earlier clock have moved, and those of the failed clock have not. An error that is
// marked with ErrTakeoverRefused is one of from: the caller closes from, and the next
// write of to claims the keys. Takeover fails with a validation error when one of the
// writers stores no samples or when both write a key on one clock, and with an error
// that wraps errors.ErrUnsupported when from is bounded, or when a group of either
// writer that holds a key has TimeOf. Other sessions may use from during Takeover, and
// to may not be in use.
func (db *DB) Takeover(
	ctx context.Context,
	from, to *Writer,
	keys ...ChannelKey,
) error {
	db.guard.check()
	if db.engine.keys.closed.Load() {
		return ErrDBClosed
	}
	return moveKeys(ctx, db.engine, from, to, keys)
}

// Run runs the engine until ctx ends. It then waits for it to stop and returns its
// error. Call Run once, after Open and before Close. A second Run returns an error,
// and a Run after Close returns ErrDBClosed.
func (db *DB) Run(ctx context.Context) error {
	db.guard.check()
	if db.engine.keys.closed.Load() {
		return ErrDBClosed
	}
	if err := db.run.Begin(); err != nil {
		return err
	}
	defer db.run.End()
	db.started.Store(true)
	return db.runEngine(ctx)
}

// runEngine runs the engine until ctx ends, and then wakes each WaitRemoved, as no
// removal follows.
func (db *DB) runEngine(ctx context.Context) error {
	db.runErr = db.engine.run(ctx, background{
		segment: func(key ChannelKey, seg state.Segment) {
			db.check.add(key, seg)
			db.compact.addOld(key, seg)
		},
		start:         db.startWork,
		removeDeleted: func(ctx context.Context) { removeDeleted(ctx, db.engine) },
	})
	db.engine.keys.end()
	return db.runErr
}

// startWork starts the check pass and the compactor. The returned stop stops the check
// pass, and waits for it and for the compactor, which drops its rewrite when ctx ends.
func (db *DB) startWork(ctx context.Context) (stop func()) {
	var work sync.WaitGroup
	work.Go(func() { db.compact.run(ctx) })
	work.Go(func() {
		// A failed state also fails each owner, so this only reports the error.
		if err := db.check.run(ctx); err != nil && ctx.Err() == nil {
			db.errorHandler(
				errors.Wrap(err, "the check of the converted segments stopped"),
			)
		}
	})
	return func() {
		close(db.check.stop)
		work.Wait()
	}
}

// Close closes the database. Call it only after Run returns: while Run runs, Close
// returns an error wrapping ErrOpen and closes nothing. Close is not safe to call
// concurrently with any other DB method.
//
// Close marks the database closed, so that it refuses new operations. Run's return
// waits for each writer Sync or Close and each DeleteTimeRange in progress, but neither
// Run's return nor Close waits for open writers and iterators. After Run returns, make
// no call on them but Close: the Close of a writer then returns ErrDBClosed at once,
// and only closes its own files.
//
// The end of ctx does not cut Close short. Close itself waits for a DB that never ran.
// Run's return waits for the read calls in progress.
func (db *DB) Close(ctx context.Context) error {
	db.guard.check()
	first, err := db.run.Close()
	if err != nil {
		return errors.Wrap(resource.ErrOpen, err.Error())
	}
	db.engine.keys.Lock()
	db.engine.keys.closed.Store(true)
	db.engine.keys.Unlock()
	if !first {
		return nil
	}
	if db.started.Load() {
		return db.runErr
	}
	// The owners stop only while they run, so a DB that never ran runs them with a
	// done context, which stops them in order.
	done, cancel := context.WithCancel(ctx)
	cancel()
	return db.runEngine(done)
}

// HistoryChange names a time range of a channel's stored data that changed: by a
// delete, by a write before the channel's newest data, by a failed sync that took
// committed samples out of view, or by the check of converted data that took out
// samples whose stamps do not rise.
type HistoryChange struct {
	// Key is the channel whose data changed.
	Key ChannelKey `json:"key"`
	// TimeRange holds every sample the change added or removed.
	TimeRange telem.TimeRange `json:"time_range"`
}

// OnHistoryChange registers handler to receive every HistoryChange. The DB calls
// handlers after it releases its locks, so a handler may call the DB. The returned
// function unregisters the handler.
func (db *DB) OnHistoryChange(
	handler func(context.Context, HistoryChange),
) observe.Disconnect {
	db.guard.check()
	return db.historyChanges.OnChange(handler)
}
