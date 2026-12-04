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
	"github.com/synnaxlabs/cesium/internal/claim"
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
)

var (
	ErrDBClosed        = resource.NewClosedError("cesium.db")
	ErrChannelNotFound = channel.ErrNotFound
	// ErrOpen is wrapped by the refusal to close or delete a channel that a writer or
	// iterator holds.
	ErrOpen = resource.ErrOpen
)

// HeldError is the refusal of a writer open, a commit, or a delete that reaches the
// time range of another writer. It carries the time range of the writers that hold the
// refused time range, and the WriterConfig.Holder of each.
type HeldError = claim.HeldError

// Metrics contains statistics about the Cesium database.
type Metrics struct {
	// DiskSize is the total disk space used by all channel data.
	DiskSize telem.Size
}

type DB struct {
	// removals tracks the background removals of deleted channel data.
	removals sync.WaitGroup
	// creates tracks the CreateChannel calls that started before Close, which Close
	// waits for, since they write files with no lock held.
	creates sync.WaitGroup
	*options
	historyChanges observe.Observer[HistoryChange]
	closed         *atomic.Bool
	// guard catches a skip predicate of a writer that calls into the DB.
	guard skipGuard
	// run orders the start of Run against Close.
	run lifetime.Guard
	mu  struct {
		dbs channelDBs
		// virtualDirs holds the keys of the directories whose metadata names a virtual
		// channel. A Core older than this Cesium wrote them, and an undo to it reads
		// them, so Open leaves them in place.
		virtualDirs set.Set[ChannelKey]
		// indexDeletes holds a record for each DeleteTimeRange running on an index.
		indexDeletes []*indexDelete
		// creating holds the keys of the channels that a CreateChannel writes with no
		// lock held, so no other call creates them meanwhile.
		creating set.Set[ChannelKey]
		sync.RWMutex
	}
}

// channelDBs holds the unary DB of each channel.
type channelDBs struct {
	unary map[ChannelKey]unary.DB
}

// Write writes the frame to database at the specified start time. It commits each
// index group of the frame right after it writes the group, in index key order, so a
// group that fails, for example on a validation error, leaves the groups before it
// committed.
func (db *DB) Write(ctx context.Context, start telem.TimeStamp, frame Frame) error {
	db.guard.check()
	if db.closed.Load() {
		return ErrDBClosed
	}
	_, span := db.T.Bench(ctx, "write")
	defer span.End()
	w, err := db.OpenWriter(ctx, WriterConfig{
		Start:            start,
		Channels:         frame.KeysSlice(),
		EnableAutoCommit: new(true),
	})
	if err != nil {
		return span.Error(err)
	}
	_, _, err = w.Write(ctx, frame, nil)
	return span.Error(errors.Combine(err, w.Close()))
}

// WriteSeries writes a series into the specified channel at the specified start time.
func (db *DB) WriteSeries(
	ctx context.Context,
	key channel.Key,
	start telem.TimeStamp,
	series telem.Series,
) error {
	return db.Write(ctx, start, telem.UnaryFrame(key, series))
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
	if !iter.SeekFirst() {
		return frame, err
	}
	for iter.Next(telem.TimeSpanMax) {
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
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(db.Instrumentation),
	)
	defer cancel()
	db.startGC(sCtx, db.options)
	return errors.Skip(sCtx.Wait(), context.Canceled)
}

// Close closes the database. Call it only after Run returns: while Run runs, Close
// returns an error wrapping ErrOpen and closes nothing. Close waits for each
// CreateChannel in progress. A create that has not yet opened its channels returns
// ErrDBClosed and creates nothing. Close is not safe to call concurrently with any
// other DB method.
//
// Close marks the database closed, so that it refuses new operations, and closes each
// channel with no open writer, iterator, or delete. While a channel refuses, Close
// returns an error wrapping ErrOpen. Call it again after closing what holds the
// channel: it closes the channels still open, and returns nil once all are closed.
func (db *DB) Close() error {
	db.guard.check()
	first, err := db.run.Close()
	if err != nil {
		return errors.Wrap(resource.ErrOpen, err.Error())
	}
	db.mu.Lock()
	db.closed.Store(true)
	db.mu.Unlock()
	db.creates.Wait()
	db.mu.Lock()
	defer db.mu.Unlock()
	for _, u := range db.mu.dbs.unary {
		err = errors.Join(err, u.Close())
	}
	if first {
		db.removals.Wait()
	}
	return err
}
