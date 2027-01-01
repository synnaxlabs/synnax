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
	"github.com/synnaxlabs/cesium/internal/check"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/recovery"
	"github.com/synnaxlabs/cesium/internal/remove"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/cesium/internal/upgrade"
	"github.com/synnaxlabs/cesium/internal/write"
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
	ErrDBClosed        = store.ErrDBClosed
	ErrChannelNotFound = channel.ErrNotFound
	// ErrOpen is wrapped by the refusal of Close while Run runs.
	ErrOpen = resource.ErrOpen
	// ErrRemoveFailed marks an error of the error handler: a removal of the files of a
	// deleted channel failed, and the next Open removes them.
	ErrRemoveFailed = store.ErrRemoveFailed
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
	ErrTakeoverRefused = write.ErrTakeoverRefused
	// ErrDeletesDamaged marks an error of the error handler: Open found damaged records
	// of deletes, and the channels that they deleted keep their data.
	ErrDeletesDamaged = upgrade.ErrDeletesDamaged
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
	ErrHeadsLost = recovery.ErrHeadsLost
	// ErrRecordRefused marks the error of an Open on the pointer log whose log holds a
	// record that passes its checks and breaks a rule. Repair can skip a Seal.
	ErrRecordRefused = recovery.ErrRecordRefused
	// ErrLogSyncFailed marks an error of the error handler, and of each later Sync or
	// Close of a writer: a sync of the pointer log failed, and no write is durable
	// until the next Open.
	ErrLogSyncFailed = log.ErrSyncFailed
	// ErrSamplesTakenBack marks each error of the error handler for committed samples
	// that a failed Sync took out of view, which readers may have seen. The error names
	// the channel and the time range, and wraps the error of the Sync. It also marks
	// the error of that Sync where the call that ran it returns the error.
	ErrSamplesTakenBack = write.ErrSamplesTakenBack
	// ErrIdentity is the refusal of an Open on the pointer log of a root whose newest
	// head names a database other than the one that WithIdentity states, or names one
	// when WithIdentity states none. The Open changed no file. A lost or restored
	// record of the identity causes it, and so does an undo that left the files of the
	// pointer log in place.
	ErrIdentity = recovery.ErrIdentity
)

// HeldError is the refusal of a writer open, a write, a commit, or a delete that
// reaches the time range of another writer. It carries the time range of the writers
// that hold the refused time range, and the WriterConfig.Holder of each.
type HeldError = claim.HeldError

type DB struct {
	opts           *options
	historyChanges observe.Observer[HistoryChange]
	// writers holds what the opens of the writers share.
	writers *write.Writers
	// guard catches a skip predicate of a writer that calls into the DB.
	guard *write.SkipGuard
	// engine holds the state and the files of the DB.
	engine *store.Engine
	// reads holds what the iterators share.
	reads *read.Reads
	// compact rewrites the segments that pass the candidate test of the state.
	compact *rewrite.Compactor
	// check gives each unchecked version 0 segment its check file and its checks.
	check *check.Checker
	// run orders the start of Run against Close, and started is true once Run began.
	run     lifetime.Guard
	started atomic.Bool
	// runErr is the error of the engine, which Close returns again after Run.
	runErr error
}

// Identity is the identity of a database, and what the Open that returned it did.
type Identity = store.Identity

// UnreadFile is a file or a directory of the old layout that a conversion left unread.
type UnreadFile = store.UnreadFile

// Identity returns the identity of the database, and what its Open did.
func (db *DB) Identity() Identity { return db.engine.Opened }

// Read reads from the database at the specified time range and outputs a frame.
func (db *DB) Read(
	ctx context.Context,
	tr telem.TimeRange,
	keys ...channel.Key,
) (frame Frame, err error) {
	db.guard.Check()
	if db.engine.Keys.Closed.Load() {
		return frame, ErrDBClosed
	}
	_, span := db.opts.T.Bench(ctx, "read")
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
	db.guard.Check()
	return db.writers.OpenWriter(ctx, cfgs...)
}

// SetRecordedClocks replaces the set of keys that can hold stamps and that the caller
// records as channels, one that times no other key included. A writer open never picks
// one of them as the clock of a group, and no delete of other keys takes their stamps.
// An open that must pick a clock fails until the first call. Make each call with the
// whole set, and make no two calls at once.
func (db *DB) SetRecordedClocks(keys []ChannelKey) {
	db.guard.Check()
	db.engine.Keys.Lock()
	defer db.engine.Keys.Unlock()
	db.engine.Keys.Recorded = set.New(keys...)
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
	db.guard.Check()
	if db.engine.Keys.Closed.Load() {
		return ErrDBClosed
	}
	return write.MoveKeys(ctx, db.engine, from, to, keys)
}

// Run runs the engine until ctx ends. It then waits for it to stop and returns its
// error. Call Run once, after Open and before Close. A second Run returns an error,
// and a Run after Close returns ErrDBClosed.
func (db *DB) Run(ctx context.Context) error {
	db.guard.Check()
	if db.engine.Keys.Closed.Load() {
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
	db.runErr = db.engine.Run(ctx, store.Background{
		Segment: func(key ChannelKey, seg state.Segment) {
			db.check.Add(key, seg)
			db.compact.AddOld(key, seg)
		},
		Start:         db.startWork,
		RemoveDeleted: func(ctx context.Context) { remove.RemoveDeleted(ctx, db.engine) },
	})
	db.engine.Keys.End()
	return db.runErr
}

// startWork starts the check pass and the compactor, which end with ctx. The returned
// wait waits for both.
func (db *DB) startWork(ctx context.Context) (wait func()) {
	var work sync.WaitGroup
	work.Go(func() { db.compact.Run(ctx) })
	work.Go(func() {
		// A failed state also fails each owner, so this only reports the error.
		if err := db.check.Run(ctx); err != nil && ctx.Err() == nil {
			db.opts.ErrorHandler(
				errors.Wrap(err, "the check of the converted segments stopped"),
			)
		}
	})
	return work.Wait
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
	db.guard.Check()
	first, err := db.run.Close()
	if err != nil {
		return errors.Wrap(resource.ErrOpen, err.Error())
	}
	db.engine.Keys.Lock()
	db.engine.Keys.Closed.Store(true)
	db.engine.Keys.Unlock()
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

type (
	// HistoryChange names a time range of the stored data of a channel that changed.
	HistoryChange = store.HistoryChange
	// HistoryKind is how a HistoryChange changed the stored data.
	HistoryKind = store.HistoryKind
)

const (
	// HistoryAdded is a write of samples before the newest data of the channel.
	HistoryAdded = store.HistoryAdded
	// HistoryDeleted is a delete that a caller of the DB asked for.
	HistoryDeleted = store.HistoryDeleted
	// HistoryLost is a loss of samples that no caller asked for, such as a failed sync.
	HistoryLost = store.HistoryLost
	// HistoryCommitted is a commit, by a writer with WriterConfig.ReportsLateCommits,
	// of samples that start more than a second before it. They can be the newest data
	// of the
	// channel. A commit of a channel that is also a HistoryAdded reports both.
	HistoryCommitted = store.HistoryCommitted
)

// OnHistoryChange registers handler to receive every HistoryChange. The DB calls
// handlers after it releases its locks, so a handler may call the DB. The returned
// function unregisters the handler.
func (db *DB) OnHistoryChange(
	handler func(context.Context, HistoryChange),
) observe.Disconnect {
	db.guard.Check()
	return db.historyChanges.OnChange(handler)
}
