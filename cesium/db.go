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
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
)

type (
	Channel    = channel.Channel
	ChannelKey = channel.Key
	Frame      = channel.Frame
	// Concurrency is the concurrency of a channel's writers, kept in its metadata.
	Concurrency = channel.Concurrency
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
	// ErrOpen is wrapped by the refusal of Close while Run runs, or while a writer or
	// iterator holds a channel.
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
	// its keys: on the old layout, or when it failed, closed, or is bounded, or when
	// the commit or the sync of the handoff breaks it. Handoff moved nothing. Once that
	// writer closes, a write of the next writer claims its keys.
	ErrHandoffRefused = errors.New("refused to hand off the writer")
	// ErrPlaceFailed marks an error of the error handler: Open failed to read a domain
	// that a delete of v0.62.0 stored with a wrong start or end, or to save the right
	// one. The next Open tries again.
	ErrPlaceFailed = errors.New("failed to place the domains of a channel")
	// ErrTruncateFailed marks an error of the error handler: Open failed to truncate a
	// channel to the samples its index has stamps for, and the next Open tries again.
	ErrTruncateFailed = errors.New(
		"failed to truncate a channel to the samples its index has stamps for",
	)
	// ErrDeletesDamaged marks an error of the error handler: Open found damaged records
	// of deletes, and the channels that they deleted keep their data.
	ErrDeletesDamaged = errors.New("damaged channel deletes")
	// ErrMetaInvalid marks an error of the error handler: Open skipped a channel
	// directory whose metadata is missing or invalid, or, on the old layout, whose
	// index Open could not load. It also marks the error of a retrieve, read, write, or
	// time range delete that names the key of a skipped directory, and of a create of a
	// channel with that key as its index. On the pointer log layout, the samples of a
	// data channel whose index Open skipped stay readable and deletable.
	ErrMetaInvalid = meta.ErrInvalid
	// ErrTornDomains marks an error of the error handler: Open dropped the domains of a
	// channel that a crash left torn, with their data.
	ErrTornDomains = domain.ErrTorn
	// ErrFileMissing marks an error of the error handler: a write of a channel went on
	// without data files of the channel that do not exist. Reads of the time ranges in
	// those files fail, and the error names both. It comes once for each Open, and
	// again when the files change. Open sends it when it writes the whole index.
	ErrFileMissing = domain.ErrFileMissing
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
	// removals tracks the background removals of deleted channel data.
	removals sync.WaitGroup
	// releasing counts the removals that are releasing their retain on an index, so
	// that the free of that index starts its removal also after Close starts.
	releasing atomic.Int32
	// creates tracks the CreateChannel calls that started before Close, which Close
	// waits for, since they write files with no lock held.
	creates sync.WaitGroup
	*options
	// intents makes each delete durable until the files of its channels are gone. It is
	// nil on the pointer log layout, whose log keeps the intents.
	intents        *intents
	historyChanges observe.Observer[HistoryChange]
	// writers counts the writers that opened on the pointer log layout.
	writers atomic.Uint64
	closed  *atomic.Bool
	// guard catches a skip predicate of a writer that calls into the DB.
	guard skipGuard
	// engine is the pointer log layout of the DB, and nil on the old layout.
	engine *engine
	// deletes counts the channel deletes of the pointer log layout. It grows after the
	// delete takes the channels out of mu, so a read can skip its check of mu while it
	// holds.
	deletes atomic.Uint64
	// run orders the start of Run against Close, and started is true once Run began.
	run     lifetime.Guard
	started atomic.Bool
	// drops holds the dropped channels whose files have not gone yet. Its lock orders
	// the start of a removal against Close.
	drops struct {
		// pending holds the DB of each dropped channel that a writer, iterator, hold,
		// or retain still pins.
		pending set.Set[*unary.DB]
		// kept holds the index retains of the dropped data channels whose removal
		// failed. Close releases them.
		kept []func()
		sync.Mutex
	}
	mu struct {
		dbs channelDBs
		// channels is the channel list of the pointer log layout.
		channels map[ChannelKey]logChannel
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
		// indexRetains holds the release of the retain that each open data channel
		// takes on its index, so that the files of an index go only after the files of
		// each channel that names it.
		indexRetains map[ChannelKey]func()
		// virtualDirs holds the keys of the directories whose metadata names a virtual
		// channel. A Core older than this Cesium wrote them, and an undo to it reads
		// them, so Open leaves them in place.
		virtualDirs set.Set[ChannelKey]
		// skippedDirs holds the keys of the channel directories that Open skipped.
		// Their files stay until a Delete of their key.
		skippedDirs set.Set[ChannelKey]
		// indexDeletes holds a record for each DeleteTimeRange running on an index.
		indexDeletes []*indexDelete
		// creating holds the keys of the channels that a CreateChannel writes with no
		// lock held, so no other call creates them meanwhile.
		creating set.Set[ChannelKey]
		sync.RWMutex
	}
}

type channelDBs struct {
	unary map[ChannelKey]unary.DB
}

// Identity is the identity of a database, and what the Open that returned it did.
type Identity struct {
	// DB is the database identity, which the caller keeps and passes to WithIdentity at
	// each later Open. It is 0 on the old layout.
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
	if db.engine == nil {
		return Identity{}
	}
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
	if db.engine != nil {
		for key := range db.mu.channels {
			size += storedSize(db.engine.state.Channel(key))
		}
		return Metrics{DiskSize: size}
	}
	for _, u := range db.mu.dbs.unary {
		size += u.Size()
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
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(db.Instrumentation),
	)
	defer cancel()
	if db.engine != nil {
		return db.runEngine(ctx)
	}
	db.startGC(sCtx, db.options)
	return errors.Skip(sCtx.Wait(), context.Canceled)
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
// Close marks the database closed, so that it refuses new operations. On the old
// layout, it closes each channel with no open writer, iterator, or delete. While a
// channel, open or deleted, refuses, Close returns an error wrapping ErrOpen. Call it
// again after closing what holds the channel: it closes the channels still open, and
// returns nil once all are closed. Close waits for the removals of deleted channels. It
// starts none, except the removal of an index that a removal it waits for frees, so the
// next Open removes the files of a deleted channel that is open when Close starts. On
// the pointer log layout, Run's return waits for each writer Sync or Close and each
// DeleteTimeRange in progress, but neither Run's return nor Close waits for open
// writers and iterators. After Run returns, make no call on them but Close: the Close
// of a writer then returns ErrDBClosed at once, and only closes its own files.
//
// The end of ctx does not cut Close short. Each file removal in progress ends before
// Close returns, with no bound on the wait, as a removal that outlives Close could
// delete the directory of a new channel with the same key. Close itself waits on the
// old layout and for a DB that never ran. On the pointer log layout, Run's return
// waits, also for the read calls in progress.
func (db *DB) Close(ctx context.Context) error {
	db.guard.check()
	first, err := db.run.Close()
	if err != nil {
		return errors.Wrap(resource.ErrOpen, err.Error())
	}
	db.mu.Lock()
	db.closed.Store(true)
	db.mu.Unlock()
	db.creates.Wait()
	if db.engine != nil {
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
	// A running removal can free its index and start that index's removal, which this
	// wait covers too. closeChannels then finds no removal running, so each release
	// there keeps the files of its index for the next Open. The wait holds no lock, so
	// a call that passed the closed check before Close does not wait for the removals.
	db.removals.Wait()
	return db.closeChannels(first)
}

// closeChannels closes the channels of the old layout, as Close documents. No removal
// runs during the call. first is true in the first call, which also closes the intents.
func (db *DB) closeChannels(first bool) (err error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	// A data channel releases its retain on its index once it closes, so the data
	// channels close before the indexes.
	for key, u := range db.mu.dbs.unary {
		if u.Channel().IsIndex {
			continue
		}
		if cErr := u.Close(); cErr != nil {
			err = errors.Join(err, cErr)
			continue
		}
		if release, ok := db.mu.indexRetains[key]; ok {
			delete(db.mu.indexRetains, key)
			release()
		}
	}
	// A skipped directory has nothing to close, so its retain on its index goes here.
	for key := range db.mu.skippedDirs {
		if release, ok := db.mu.indexRetains[key]; ok {
			delete(db.mu.indexRetains, key)
			release()
		}
	}
	db.drops.Lock()
	for u := range db.drops.pending {
		if holds := u.Holds(); holds > 0 {
			err = errors.Join(err, channel.Wrap(u.Channel().Key, errors.Wrapf(
				resource.ErrOpen,
				"there are %d unclosed writers/iterators accessing it",
				holds,
			)))
		}
	}
	db.drops.Unlock()
	// A failed removal keeps its retain on its index until here.
	db.drops.Lock()
	kept := db.drops.kept
	db.drops.kept = nil
	db.drops.Unlock()
	for _, release := range kept {
		release()
	}
	for _, u := range db.mu.dbs.unary {
		if u.Channel().IsIndex {
			err = errors.Join(err, u.Close())
		}
	}
	if first {
		err = errors.Join(err, db.intents.Close())
	}
	return err
}
