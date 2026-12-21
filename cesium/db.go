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
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/resource"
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
	// ErrHandoffRefused marks an error of Handoff because the first writer cannot give
	// its keys: when it failed, closed, or is bounded, or when the commit or the sync
	// of the handoff breaks it. Handoff moved nothing. Once that writer closes, a write
	// of the next writer claims its keys.
	ErrHandoffRefused = errors.New("refused to hand off the writer")
	// ErrDeletesDamaged marks an error of the error handler: Open found damaged records
	// of deletes, and the channels that they deleted keep their data.
	ErrDeletesDamaged = errors.New("damaged channel deletes")
	// ErrMetaInvalid marks an error of the error handler: Open skipped a channel
	// directory whose metadata is missing or invalid. It also marks the error of a
	// retrieve, read, write, or time range delete that names the key of a skipped
	// directory, and of a create of a channel with that key as its index. The samples
	// of a data channel whose index Open skipped stay readable and deletable.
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
	// ErrSamplesDropped marks the samples of a channel that a writer on the pointer log
	// layout did not store, because the index of the channel has no stamps for them.
	// Close returns it for the samples that a commit asked to store and that the
	// writer dropped: at the close, at a handoff of the channel, or when the writer
	// takes the index. Write returns it when it refuses samples that would pass the
	// bytes that a writer keeps before the index has a stamp at its start. Each error
	// names the channel, the count of samples, and the index channel as a ChannelError,
	// and says what the caller must do first.
	ErrSamplesDropped = errors.Wrap(
		index.ErrDiscontinuous,
		"dropped samples that the index has no stamps for",
	)
)

// HeldError is the refusal of a writer open, a write, a commit, or a delete that
// reaches the time range of another writer. It carries the time range of the writers
// that hold the refused time range, and the WriterConfig.Holder of each.
type HeldError = claim.HeldError

// Metrics contains statistics about the Cesium database.
type Metrics struct {
	// DiskSize is the total disk space used by all channel data.
	DiskSize telem.Size
}

type DB struct {
	*options
	historyChanges observe.Observer[HistoryChange]
	// writers counts the writers that opened on the pointer log layout.
	writers atomic.Uint64
	closed  *atomic.Bool
	// guard catches a skip predicate of a writer that calls into the DB.
	guard skipGuard
	// engine is the pointer log layout of the DB.
	engine *engine
	// deletes counts the channel deletes of the pointer log layout. It grows after the
	// delete takes the channels out of mu, so a read can skip its check of mu while it
	// holds.
	deletes atomic.Uint64
	// run orders the start of Run against Close, and started is true once Run began.
	run     lifetime.Guard
	started atomic.Bool
	mu      struct {
		// torn holds the keys of the pointer log layout whose directory holds no
		// segment that the state names and no channel file that passes its check: a
		// directory that Open finds with a file other than a segment or check file,
		// such as the channel file of a create that a crash cut short, or one that a
		// removal left when it failed or stopped after its Drop. A Delete removes its
		// files. A create writes over them, but a failed removal of the directory
		// refuses a create until a Delete or the next Open removes the directory.
		torn set.Set[ChannelKey]
		// deleting holds the keys of the pointer log layout whose delete Run has not
		// finished.
		deleting set.Set[ChannelKey]
		// removeFailed holds the failed removal of each deleted key until a later
		// delete of the key asks for its removal again.
		removeFailed map[ChannelKey]error
		// held holds each deleted key that the last removal pass left for other keys to
		// go first, such as a clock that the segments of deleted channels still use.
		held set.Set[ChannelKey]
		// removed closes, and a new one replaces it, when a removal ends or fails and
		// when Run returns, so that WaitRemoved looks again.
		removed chan struct{}
		// runEnded is true once the engine stopped, after which no removal runs.
		runEnded bool
		// recorded holds the clocks that SetRecordedClocks named last, or nil before
		// its first call.
		recorded set.Set[ChannelKey]
		// skippedDirs holds the keys of the channel directories that Open skipped.
		// Their files stay until a Delete of their key.
		skippedDirs set.Set[ChannelKey]
		sync.RWMutex
	}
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
func (db *DB) Identity() Identity {
	return Identity{
		DB:        db.engine.db,
		Converted: db.engine.converted,
		Unread:    db.engine.unread,
	}
}

// Read reads from the database at the specified time range and outputs a frame.
func (db *DB) Read(
	ctx context.Context,
	tr telem.TimeRange,
	keys ...channel.Key,
) (frame Frame, err error) {
	db.guard.check()
	if db.closed.Load() {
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

// Metrics returns current metrics for the database.
func (db *DB) Metrics() Metrics {
	db.guard.check()
	db.mu.RLock()
	defer db.mu.RUnlock()
	var size telem.Size
	for key := range db.engine.state.Keys() {
		if !db.mu.deleting.Contains(key) {
			size += storedSize(db.engine.state.Channel(key))
		}
	}
	return Metrics{DiskSize: size}
}

// Run runs the garbage collector until ctx ends. It then waits for it to stop and
// returns its error. Call Run once, after Open and before Close. A second Run returns
// an error, and a Run after Close returns ErrDBClosed.
func (db *DB) Run(ctx context.Context) error {
	db.guard.check()
	if db.closed.Load() {
		return ErrDBClosed
	}
	if err := db.run.Begin(); err != nil {
		return err
	}
	defer db.run.End()
	db.started.Store(true)
	return db.runEngine(ctx)
}

// runEngine runs the engine of the pointer log layout until ctx ends, and then wakes
// each WaitRemoved, as no removal follows.
func (db *DB) runEngine(ctx context.Context) error {
	err := db.engine.run(ctx, db.removeDeleted)
	db.mu.Lock()
	db.mu.runEnded = true
	db.signalRemoved()
	db.mu.Unlock()
	return err
}

// Close closes the database. Call it only after Run returns: while Run runs, Close
// returns an error wrapping ErrOpen and closes nothing. Close waits for each
// CreateChannel in progress. A create that has not yet opened its channels returns
// ErrDBClosed and creates nothing. Close is not safe to call concurrently with any
// other DB method.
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
	db.mu.Lock()
	db.closed.Store(true)
	db.mu.Unlock()
	if !first {
		return nil
	}
	if db.started.Load() {
		return db.engine.closeErr
	}
	// The owners stop only while they run, so a DB that never ran runs them with a
	// done context, which stops them in order.
	done, cancel := context.WithCancel(ctx)
	cancel()
	return db.runEngine(done)
}
