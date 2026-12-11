// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain

import (
	"context"
	"io"

	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/x/telem"
)

// IteratorConfig is the configuration for opening a new iterator.
type IteratorConfig struct {
	// Bounds represent the interval of time that the iterator will be able to access.
	// Any domains whose Bounds overlap with the iterator's Bounds will be accessible. A
	// zero span domain is valid, but is relatively useless.
	//
	// [REQUIRED]
	Bounds telem.TimeRange
}

var ErrIteratorClosed = resource.NewClosedError("domain.iterator")

// IterRange generates an IteratorConfig that iterates over the provided time domain.
func IterRange(tr telem.TimeRange) IteratorConfig { return IteratorConfig{Bounds: tr} }

// Iterator iterates over the telemetry domains of a DB in time order. Iterator does not
// read any of the underlying data of a domain, but instead provides a means to access
// it via calls to Iterator.OpenReader.
//
// Iterator is not safe for concurrent use, but it is safe to have multiple iterators
// over the same DB.
//
// An Iterator does not iterate over a snapshot of the DB, and is not isolated from
// writes that commit during its lifetime, so its position may shift unexpectedly.
type Iterator struct {
	// db is the DB that the iterator is iterating over.
	db *DB
	// idx is the index that the iterator moves over: the index of db, or the copy of a
	// Snapshot.
	idx *index
	// base is the position in the index of db of the first domain of idx.
	base int
	IteratorConfig
	// position stores the current position of the iterator in the idx. NOTE: At the
	// moment, this position may not hold a consistent reference to the same domain if
	// the idx is modified during iteration.
	position int
	// currPtr stores the current domain that the iterator is pointing to. This value
	// is only valid if the iterator is valid.
	currPtr pointer
	// readRange is the part of currPtr that a read takes.
	readRange telem.TimeRange
	// rewrites is the GC rewrite count of currPtr's file when the iterator reached it.
	rewrites uint64
	// valid stores whether the iterator is currently valid.
	valid bool
	// placed is true from a seek that found a domain until a seek that finds none,
	// SetBounds, or Close. A step that finds no domain keeps the iterator placed on its
	// domain, so a later step goes on from its read part.
	placed bool
	// closed is true once the iterator is closed.
	closed bool
	// moved is the last move of the iterator, and movedAt the stamp it started from,
	// which reload repeats.
	moved   move
	movedAt telem.TimeStamp
}

// move is a move of an Iterator that reload repeats.
type move uint8

const (
	movedNone move = iota
	movedNext
	movedPrev
	movedLE
	movedGE
)

var _ io.Closer = (*Iterator)(nil)

// OpenIterator opens a new invalidated Iterator using the given configuration. A
// seeking call is required before it can be used.
func (db *DB) OpenIterator(cfg IteratorConfig) *Iterator {
	db.resourceCount.Add(1)
	i := &Iterator{db: db, idx: db.idx}
	i.SetBounds(cfg.Bounds)
	return i
}

// SetBounds sets the iterator's bounds. The iterator is invalidated, and will not be
// valid until a seeking call is made.
func (i *Iterator) SetBounds(bounds telem.TimeRange) {
	i.Bounds = bounds
	i.valid, i.placed, i.moved = false, false, movedNone
}

// SeekFirst seeks to the first domain in the iterator's bounds. If no such domain
// exists, SeekFirst returns false.
func (i *Iterator) SeekFirst(ctx context.Context) bool {
	if i.closed {
		return false
	}
	return i.SeekGE(ctx, i.Bounds.Start)
}

// SeekLE seeks to the domain whose TimeRange contain the provided timestamp. If no such
// domain exists, SeekLE seeks to the closest domain whose ending timestamp is less than
// the provided timestamp. If no such domain exists, SeekLE returns false.
func (i *Iterator) SeekLE(ctx context.Context, stamp telem.TimeStamp) bool {
	if i.closed {
		return false
	}
	i.moved, i.movedAt = movedLE, stamp
	return i.load(i.idx.searchLE(ctx, stamp))
}

// SeekGE seeks to the domain whose TimeRange contain the provided timestamp. If no such
// domain exists, SeekGE seeks to the closest domain whose starting timestamp is greater
// than the provided timestamp. If no such domain exists, SeekGE returns false.
func (i *Iterator) SeekGE(ctx context.Context, stamp telem.TimeStamp) bool {
	if i.closed {
		return false
	}
	i.moved, i.movedAt = movedGE, stamp
	return i.load(i.idx.searchGE(ctx, stamp))
}

// Next advances the iterator to the first domain that ends after the end of ReadRange.
// ReadRange then starts at that end, or at the start of the domain when it is after
// that end. If no such domain exists, Next returns false and keeps the iterator on its
// domain, so a later Next or Prev goes on from ReadRange. After a seek that found no
// domain, Next returns false.
func (i *Iterator) Next() bool {
	if !i.placed {
		return false
	}
	i.moved, i.movedAt = movedNext, i.readRange.End
	return i.next(i.movedAt)
}

// next loads the first domain that ends after from, of which a read takes the part
// after from.
func (i *Iterator) next(from telem.TimeStamp) bool {
	position, ptr, rewrites, ok := i.idx.next(from)
	read := telem.TimeRange{Start: max(ptr.Start, from), End: ptr.End}
	return i.loadRange(position, ptr, rewrites, ok, read)
}

// Prev advances the iterator to the last domain that starts before the start of
// ReadRange. ReadRange then ends at that start, or at the end of the domain when it is
// before that start. Prev mirrors Next when no such domain exists.
func (i *Iterator) Prev() bool {
	if !i.placed {
		return false
	}
	i.moved, i.movedAt = movedPrev, i.readRange.Start
	return i.prev(i.movedAt)
}

// prev loads the last domain that starts before to, of which a read takes the part
// before to.
func (i *Iterator) prev(to telem.TimeStamp) bool {
	position, ptr, rewrites, ok := i.idx.prev(to)
	read := telem.TimeRange{Start: ptr.Start, End: min(ptr.End, to)}
	return i.loadRange(position, ptr, rewrites, ok, read)
}

// reload repeats the last move of the iterator, from where that move started, against
// the index as it is now. It returns what the move returns, and false after SetBounds
// or before the first move.
func (i *Iterator) reload(ctx context.Context) bool {
	if i.closed {
		return false
	}
	switch i.moved {
	case movedNone:
		return false
	case movedNext:
		return i.next(i.movedAt)
	case movedPrev:
		return i.prev(i.movedAt)
	case movedLE:
		return i.load(i.idx.searchLE(ctx, i.movedAt))
	case movedGE:
		return i.load(i.idx.searchGE(ctx, i.movedAt))
	}
	return false
}

// Valid returns true if the iterator is currently pointing to a valid domain and has
// not accumulated an error. Returns false otherwise.
func (i *Iterator) Valid() bool { return i.valid }

// TimeRange returns the time interval occupied by current domain.
func (i *Iterator) TimeRange() telem.TimeRange { return i.currPtr.TimeRange }

// ReadRange returns the part of TimeRange that a read of the current domain takes, so
// that a read gets each instant once. It is all of TimeRange after a seek, and the part
// that the iterator did not pass after Next or Prev.
func (i *Iterator) ReadRange() telem.TimeRange { return i.readRange }

// OpenReader returns a new Reader that can be used to read telemetry from the current
// domain. The returned Reader is not safe for concurrent use, but it is safe to have
// multiple Readers open over the same domain. The caller must close the reader. It
// returns ErrDeletedDuringRead when GC moved the domain and a delete changed it after
// the iterator loaded it.
func (i *Iterator) OpenReader(ctx context.Context) (RangeReader, error) {
	if i.closed {
		return nil, ErrIteratorClosed
	}
	r, err := i.db.newReader(ctx, i.currPtr, i.rewrites)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// Size returns the number of bytes occupied by the telemetry in the current domain.
func (i *Iterator) Size() telem.Size { return telem.Size(i.currPtr.size) }

// Close closes the iterator. Close is idempotent.
func (i *Iterator) Close() error {
	if i.closed {
		return nil
	}
	i.closed = true
	i.valid, i.placed = false, false
	i.db.unpin()
	return nil
}

// load seeks the iterator to ptr at position.
func (i *Iterator) load(position int, ptr pointer, rewrites uint64, ok bool) bool {
	i.placed = i.loadRange(position, ptr, rewrites, ok, ptr.TimeRange)
	return i.placed
}

// loadRange loads ptr, of which a read takes read, when read overlaps the bounds of the
// iterator. Else it keeps the last domain.
func (i *Iterator) loadRange(
	position int,
	ptr pointer,
	rewrites uint64,
	ok bool,
	read telem.TimeRange,
) bool {
	i.valid = ok && read.OverlapsWith(i.Bounds)
	if i.valid {
		i.position, i.currPtr, i.rewrites, i.readRange = position, ptr, rewrites, read
	}
	return i.valid
}
