// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package unary is the database for one channel that stores its samples on disk. It
// runs the iterators, writers, and deletes of that channel.
package unary

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// DB is a database for a single channel. It executes reads (via iterators) and writes
// (via writers) against an underlying domain.DB. It also holds the claims of the
// channel's writers, so writers of one claim share a domain writer.
type DB struct {
	// domain is the underlying domain database on which writes will be executed.
	domain *domain.DB
	claims *claim.Set[*sharedWriter]
	// idx is the index used for resolving timestamp positions on this channel.
	idx       *index.Domain
	wrapError func(error) error
	// closed refuses new writers, iterators, deletes, holds, and retains. Each pins the
	// domain DB before it reads closed, and Close and Drop set closed before they read
	// the pins, so one of the two sees the other.
	closed           *atomic.Bool
	leadingAlignment *telem.AlignmentCounter
	// resolver handles sample-to-byte offset translation. Fixed-density channels
	// carry a zero cache; variable-length channels carry a per-domain offset cache.
	resolver *offsetResolver
	cfg      Config
}

// ErrDBClosed is returned when an operation is attempted on a closed unary database.
var ErrDBClosed = resource.NewClosedError("unary.db")

// Channel returns the channel for this unary database.
func (db *DB) Channel() channel.Channel { return db.cfg.Channel }

// Index returns the index for the unary database IF AND ONLY IF the channel is an index
// channel. Otherwise, this method will panic.
func (db *DB) Index() *index.Domain {
	if !db.cfg.Channel.IsIndex {
		panic(fmt.Sprintf("channel %v is not an index channel", db.cfg.Channel))
	}
	return db.index()
}

func (db *DB) index() *index.Domain {
	if db.idx == nil {
		panic(fmt.Sprintf("channel <%v> index is not set", db.cfg.Channel))
	}
	return db.idx
}

func (db *DB) SetIndex(idx *index.Domain) { db.idx = idx }

// WriteCursor returns the alignment a channel indexed by this one should stamp a write
// starting at ts with. When a writer holds the region covering ts, the cursor is that
// writer's next write position, so the indexed channel lands in the same sample space
// as the timestamps it is being written against. Otherwise a fresh leading domain is
// reserved, keeping the data ordered after everything already persisted. It returns an
// error when no leading domain is left.
func (db *DB) WriteCursor(ts telem.TimeStamp) (telem.Alignment, error) {
	if cw, ok := db.claims.ResourceAt(ts.Range(ts + 1)); ok {
		return cw.loadAlignment(), nil
	}
	return db.leadingAlignment.Next()
}

// NewAlignment returns the first alignment of a new alignment domain of the channel. No
// writer of the channel takes an alignment in that domain, so a caller stamps samples
// that it does not store with it. It returns an error when no domain is left.
func (db *DB) NewAlignment() (telem.Alignment, error) {
	return db.leadingAlignment.Next()
}

// OpenHold holds tr so that writers that open on it wait until the caller calls
// release. It returns whether db has data in tr, or true if a writer claims part of tr.
// It returns an error if samples that the next open can show again need the timestamps
// in tr, as domain.DB.CheckUnplaced does. Close refuses until release.
func (db *DB) OpenHold(
	ctx context.Context,
	tr telem.TimeRange,
) (hasData bool, release func(), err error) {
	if release, err = db.openNonWriteOp(tr); err != nil {
		if errors.Is(err, claim.ErrHeld) {
			return true, func() {}, nil
		}
		return false, nil, err
	}
	if hasData, err = db.domain.HasDataFor(ctx, tr); err == nil && !hasData {
		err = db.domain.CheckUnplaced(ctx, tr, db.locate)
	}
	if err != nil {
		release()
		return false, nil, db.wrapError(err)
	}
	return hasData, release, nil
}

// Size returns the total size of all data stored in the database.
func (db *DB) Size() telem.Size { return db.domain.Size() }

// Persist writes the index of the domains of the channel to disk, so that a reopen sees
// every commit made before the call. It needs no writer and no claim.
func (db *DB) Persist() error { return db.wrapError(db.domain.Persist()) }

// Retain keeps db open for a channel that db indexes. Close returns an error wrapping
// resource.ErrOpen, and Drop holds its free, until the caller calls release. Holds does
// not count it. Retain returns an error wrapping ErrDBClosed if db is closed.
func (db *DB) Retain() (release func(), err error) {
	release = db.domain.Retain()
	if db.closed.Load() {
		release()
		return nil, db.wrapError(ErrDBClosed)
	}
	return release, nil
}

// Close closes the unary database, releasing all resources associated with it. Close
// will return an error if there are any unclosed writers, iterators, or delete
// operations being executed on the database. Close is idempotent, and will return nil
// if the database is already closed.
//
// If close fails for a reason other than unclosed writers/readers, the database will
// still be marked closed and no read/write operations are allowed on it to protect data
// integrity.
func (db *DB) Close() error {
	if !db.closed.CompareAndSwap(false, true) {
		return nil
	}
	if err := db.domain.MarkClosed(); err != nil {
		db.closed.Store(false)
		return db.wrapError(err)
	}
	return db.wrapError(db.domain.Release())
}

// Holds returns the number of writers, iterators, deletes, and holds open on db. It
// does not count retains.
func (db *DB) Holds() int64 { return db.domain.Holds() }

// Drop marks the database closed, then releases its files and calls free once no
// writer, iterator, delete, or hold is open on it: in the call, or when the last one
// closes.
func (db *DB) Drop(free func()) {
	db.closed.Store(true)
	db.domain.Drop(free)
}
