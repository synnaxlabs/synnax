// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/control"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/resource"
	xcontrol "github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// DB is a database for a single channel. It executes reads (via iterators) and writes
// (via writers) against an underlying domain.DB. It also manages the channel's control
// state, allowing for dynamic handoff between multiple writers.
type DB struct {
	// domain is the underlying domain database on which writes will be executed.
	domain     *domain.DB
	controller *control.Controller[*controlledWriter]
	// idx is the index used for resolving timestamp positions on this channel.
	idx       *index.Domain
	wrapError func(error) error
	closed    *atomic.Bool
	// pending counts the calls to OpenWriter and Retain in progress and the open
	// deletes and holds. MarkClosed refuses while it is above zero, because they run
	// with no lock on the DB.
	pending          *atomic.Int32
	leadingAlignment *telem.AlignmentCounter
	// resolver handles sample-to-byte offset translation. Fixed-density channels
	// carry a zero cache; variable-length channels carry a per-domain offset cache.
	resolver *offsetResolver
	// Config contains validated configuration parameters for the DB.
	cfg Config
}

// ErrDBClosed is returned when an operation is attempted on a closed unary database.
var ErrDBClosed = resource.NewClosedError("unary.db")

// Channel returns the channel for this unary database.
func (db *DB) Channel() channel.Channel { return db.cfg.Channel }

// Index returns the index for the unary database IF AND ONLY IF the channel is an index
// channel. Otherwise, this method will panic.
func (db *DB) Index() *index.Domain {
	if !db.cfg.Channel.IsIndex {
		// inconceivable state
		panic(fmt.Sprintf("channel %v is not an index channel", db.cfg.Channel))
	}
	return db.index()
}

func (db *DB) index() *index.Domain {
	if db.idx == nil {
		// inconceivable state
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
	if cw, ok := db.controller.ResourceAt(ts.Range(ts + 1)); ok {
		return cw.loadAlignment(), nil
	}
	return db.leadingAlignment.Next()
}

// LeadingControlState returns the first chronological gate in this unary database.
func (db *DB) LeadingControlState() *control.State {
	return db.controller.LeadingState()
}

// OpenHold holds tr so that writers that open on it wait until the caller calls
// release. It returns whether db has data in tr, or true if a writer controls part of
// tr. MarkClosed refuses until release.
func (db *DB) OpenHold(
	ctx context.Context,
	tr telem.TimeRange,
) (hasData bool, release func(), err error) {
	if release, err = db.openNonWriteOp(tr, "hold"); err != nil {
		if errors.Is(err, xcontrol.ErrUnauthorized) {
			return true, func() {}, nil
		}
		return false, nil, err
	}
	if hasData, err = db.domain.HasDataFor(ctx, tr); err != nil {
		release()
		return false, nil, db.wrapError(err)
	}
	return hasData, release, nil
}

// Size returns the total size of all data stored in the database.
func (db *DB) Size() telem.Size { return db.domain.Size() }

// Persist writes the index of the domains of the channel to disk, so that a reopen sees
// every commit made before the call. It needs no writer and no control.
func (db *DB) Persist() error { return db.wrapError(db.domain.Persist()) }

// Retain keeps db open for a user that is not one of its writers or iterators, such as
// a writer of data that db indexes. Close and MarkClosed return an error wrapping
// resource.ErrOpen until the caller calls release. Retain returns an error wrapping
// ErrDBClosed if db is closed.
func (db *DB) Retain() (release func(), err error) {
	// MarkClosed sets closed before it reads pending, so one of the two sees the other.
	db.pending.Add(1)
	defer db.pending.Add(-1)
	if db.closed.Load() {
		return nil, db.wrapError(ErrDBClosed)
	}
	return db.domain.Retain(), nil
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
	if err := db.MarkClosed(); err != nil {
		return errors.Skip(err, ErrDBClosed)
	}
	return db.Release()
}

// MarkClosed marks the database closed, so that it refuses new writers and iterators.
// It returns an error wrapping resource.ErrOpen and leaves the database open if a
// writer, iterator, delete, or hold is open or a writer is opening, or ErrDBClosed if
// the database is already closed. After a nil error, call Release or UnmarkClosed.
func (db *DB) MarkClosed() error {
	if !db.closed.CompareAndSwap(false, true) {
		return db.wrapError(ErrDBClosed)
	}
	// Each operation counts itself before it checks closed, so one of the two sees the
	// other.
	if count := db.pending.Load(); count > 0 {
		db.closed.Store(false)
		return db.wrapError(errors.Wrapf(
			resource.ErrOpen,
			"there are %d writer opens, deletes, or holds in progress on it",
			count,
		))
	}
	if err := db.domain.MarkClosed(); err != nil {
		db.closed.Store(false)
		return db.wrapError(err)
	}
	return nil
}

// UnmarkClosed opens a database that MarkClosed marked closed.
func (db *DB) UnmarkClosed() {
	db.domain.UnmarkClosed()
	db.closed.Store(false)
}

// Release frees the files of a database that MarkClosed marked closed.
func (db *DB) Release() error { return db.wrapError(db.domain.Release()) }

// RenameChannelInMeta renames the channel to the given name, and persists the change to
// the underlying file system.
func (db *DB) RenameChannelInMeta(ctx context.Context, newName string) error {
	if db.closed.Load() {
		return ErrDBClosed
	}
	if db.cfg.Channel.Name == newName {
		return nil
	}
	db.cfg.Channel.Name = newName
	return meta.Create(ctx, db.cfg.FS, db.cfg.MetaCodec, db.cfg.Channel)
}
