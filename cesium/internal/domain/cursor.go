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

	"github.com/synnaxlabs/x/telem"
)

// Ranges moves over the committed ranges of one channel in time order. The pointer log
// layout implements it, and a Cursor holds it and is the only caller of SetBounds.
type Ranges interface {
	// SetBounds sets the bounds of the cursor and invalidates it.
	SetBounds(bounds telem.TimeRange)
	// SeekLE moves to the range that holds stamp, or else to the last range that ends
	// before it.
	SeekLE(ctx context.Context, stamp telem.TimeStamp) bool
	// SeekGE moves to the range that holds stamp, or else to the first range that
	// starts after it.
	SeekGE(ctx context.Context, stamp telem.TimeStamp) bool
	// Next moves to the next range, and returns false past the last.
	Next() bool
	// Prev moves to the previous range, and returns false before the first.
	Prev() bool
	// Valid returns true when the cursor is at a range in its bounds.
	Valid() bool
	// Current returns true when the cursor is valid and steps in the newest state of
	// its channel, so a Next or Prev misses no range that a commit added or grew.
	Current() bool
	currentRange
	// Error returns the error that stopped a move, until SetBounds clears it.
	Error() error
	// Close closes the cursor.
	Close() error
}

// currentRange describes the range that a cursor is at.
type currentRange interface {
	// TimeRange returns the time range of the current range.
	TimeRange() telem.TimeRange
	// First returns the stamp of the first sample of the current range, or the start of
	// the range when the layout does not store that stamp. With a clock, it is the
	// stamp of the sample of that clock at Alignment.
	First() telem.TimeStamp
	// Alignment returns the alignment of the first sample of the current range.
	Alignment() telem.Alignment
	// Size returns the bytes of the current range.
	Size() telem.Size
	// Clock returns the key of the clock that the segment of the current range names,
	// or 0 when the layout names no clock per range. With a clock, the Alignment of the
	// range is that of the sample of the clock that times its first sample.
	Clock() uint32
	// Samples returns the count of samples of the current range, or 0 when the layout
	// stores no count. The range holds no sample past this count, whatever its bytes
	// hold.
	Samples() int64
	// DataType returns the data type of the samples of the current range, or the empty
	// type when the layout names no type per range.
	DataType() telem.DataType
	// Location returns the location of the current range, and false when the layout
	// gives its ranges no location.
	Location() (Location, bool)
	// OpenReader returns a reader of the bytes of the current range, which the caller
	// closes before it closes the cursor.
	OpenReader(ctx context.Context) (RangeReader, error)
}

// Location is the place of the first byte of a committed range: a stream offset in a
// segment. No segment identity is used twice, and committed bytes never change, so the
// bytes at a Location stay the same for as long as a range starts there.
type Location struct {
	// Segment is the identity of the segment that holds the range.
	Segment uint64
	// Offset is the stream offset of the first byte of the range in the segment.
	Offset uint32
}

// RangeReader reads the bytes of one committed range.
type RangeReader interface {
	// ReadAt reads len(p) bytes at off of the range.
	ReadAt(p []byte, off int64) (int, error)
	// Search returns where stamp falls in a range of rising index stamps: the first
	// position that holds stamp as both lower and upper, or the positions before and
	// after it.
	Search(stamp telem.TimeStamp) (lower, upper int64, err error)
	// Size returns the bytes of the range.
	Size() telem.Size
	// Close closes the reader.
	Close() error
}

// Source opens the cursors of one channel.
type Source interface {
	OpenCursor(cfg IteratorConfig) Cursor
}

// Cursor is the cursor of one channel on either layout: an Iterator of the old layout,
// held by value so that a cursor of a read stays off the heap, or the Ranges of another
// layout. A Cursor is not safe to copy once it is in use.
type Cursor struct {
	it     Iterator
	ranges Ranges
	// bounds are the bounds of ranges, from which SeekFirst and SeekLast seek.
	bounds telem.TimeRange
}

// NewCursor sets the bounds of r, and returns the Cursor of r.
func NewCursor(r Ranges, bounds telem.TimeRange) Cursor {
	r.SetBounds(bounds)
	return Cursor{ranges: r, bounds: bounds}
}

var (
	_ Ranges      = (*Iterator)(nil)
	_ RangeReader = (*reader)(nil)
	_ Source      = (*DB)(nil)
)

// OpenCursor implements Source.
func (db *DB) OpenCursor(cfg IteratorConfig) Cursor {
	db.resourceCount.Add(1)
	c := Cursor{it: Iterator{db: db, idx: db.idx}}
	c.it.SetBounds(cfg.Bounds)
	return c
}

// SetBounds sets the bounds of the cursor and invalidates it.
func (c *Cursor) SetBounds(bounds telem.TimeRange) {
	if c.ranges == nil {
		c.it.SetBounds(bounds)
		return
	}
	c.bounds = bounds
	c.ranges.SetBounds(bounds)
}

// SeekFirst moves to the first range in the bounds.
func (c *Cursor) SeekFirst(ctx context.Context) bool {
	if c.ranges == nil {
		return c.it.SeekFirst(ctx)
	}
	return c.ranges.SeekGE(ctx, c.bounds.Start)
}

// SeekLast moves to the last range in the bounds.
func (c *Cursor) SeekLast(ctx context.Context) bool {
	if c.ranges == nil {
		return c.it.SeekLE(ctx, c.it.Bounds.End-1)
	}
	return c.ranges.SeekLE(ctx, c.bounds.End-1)
}

// SeekLE moves to the range that holds stamp, or else to the last range before it.
func (c *Cursor) SeekLE(ctx context.Context, stamp telem.TimeStamp) bool {
	if c.ranges == nil {
		return c.it.SeekLE(ctx, stamp)
	}
	return c.ranges.SeekLE(ctx, stamp)
}

// SeekGE moves to the range that holds stamp, or else to the first range after it.
func (c *Cursor) SeekGE(ctx context.Context, stamp telem.TimeStamp) bool {
	if c.ranges == nil {
		return c.it.SeekGE(ctx, stamp)
	}
	return c.ranges.SeekGE(ctx, stamp)
}

// Next moves to the next range.
func (c *Cursor) Next() bool {
	if c.ranges == nil {
		return c.it.Next()
	}
	return c.ranges.Next()
}

// Prev moves to the previous range.
func (c *Cursor) Prev() bool {
	if c.ranges == nil {
		return c.it.Prev()
	}
	return c.ranges.Prev()
}

// Reload repeats the last move of the cursor, from where that move started, against the
// DB as it is now. A move that a delete raced then loads the domain that the DB holds
// now. Reload returns what the move returns, and false after SetBounds or before the
// first move. It panics on a cursor of other ranges.
func (c *Cursor) Reload(ctx context.Context) bool {
	if c.ranges != nil {
		panic("domain: Reload of a cursor of other ranges")
	}
	return c.it.reload(ctx)
}

// Valid returns true when the cursor is at a range in its bounds.
func (c *Cursor) Valid() bool {
	if c.ranges == nil {
		return c.it.Valid()
	}
	return c.ranges.Valid()
}

// Current returns true when the cursor is valid and steps in the newest state of its
// channel. A cursor of the old layout steps in the live index.
func (c *Cursor) Current() bool {
	if c.ranges == nil {
		return c.it.Valid()
	}
	return c.ranges.Current()
}

// TimeRange returns the time range of the current range.
func (c *Cursor) TimeRange() telem.TimeRange {
	if c.ranges == nil {
		return c.it.TimeRange()
	}
	return c.ranges.TimeRange()
}

// ReadRange returns the part of the current range that a read takes, so that a read
// gets each instant once. On the old layout it is all of the domain after a seek, and
// the part that the cursor did not pass after Next or Prev. On the pointer log layout
// it is all of the range, as the steps of a cursor stay in one load.
func (c *Cursor) ReadRange() telem.TimeRange {
	if c.ranges == nil {
		return c.it.readRange
	}
	return c.ranges.TimeRange()
}

// First returns the stamp of the first sample of the current range, or the start of the
// range when its layout does not store that stamp.
func (c *Cursor) First() telem.TimeStamp {
	if c.ranges == nil {
		return c.it.First()
	}
	return c.ranges.First()
}

// Alignment returns the alignment of the first sample of the current range.
func (c *Cursor) Alignment() telem.Alignment {
	if c.ranges == nil {
		return c.it.Alignment()
	}
	return c.ranges.Alignment()
}

// Size returns the bytes of the current range.
func (c *Cursor) Size() telem.Size {
	if c.ranges == nil {
		return c.it.Size()
	}
	return c.ranges.Size()
}

// Clock returns the key of the clock of the current range, or 0 when its layout names
// no clock per range.
func (c *Cursor) Clock() uint32 {
	if c.ranges == nil {
		return c.it.Clock()
	}
	return c.ranges.Clock()
}

// Samples returns the count of samples of the current range, or 0 when its layout
// stores no count.
func (c *Cursor) Samples() int64 {
	if c.ranges == nil {
		return c.it.Samples()
	}
	return c.ranges.Samples()
}

// DataType returns the data type of the samples of the current range, or the empty type
// when
// its layout names no type per range.
func (c *Cursor) DataType() telem.DataType {
	if c.ranges == nil {
		return c.it.DataType()
	}
	return c.ranges.DataType()
}

// Location returns the location of the current range, and false when its layout gives
// its ranges none.
func (c *Cursor) Location() (Location, bool) {
	if c.ranges == nil {
		return c.it.Location()
	}
	return c.ranges.Location()
}

// OpenReader returns a reader of the bytes of the current range, which the caller
// closes before it closes c.
func (c *Cursor) OpenReader(ctx context.Context) (RangeReader, error) {
	if c.ranges == nil {
		return c.it.OpenReader(ctx)
	}
	return c.ranges.OpenReader(ctx)
}

// Error returns the error that stopped a move, until SetBounds clears it.
func (c *Cursor) Error() error {
	if c.ranges == nil {
		return c.it.Error()
	}
	return c.ranges.Error()
}

// Close closes the cursor.
func (c *Cursor) Close() error {
	if c.ranges == nil {
		return c.it.Close()
	}
	return c.ranges.Close()
}

// Error implements Ranges. A move on the old layout does no I/O.
func (*Iterator) Error() error { return nil }

// First implements Ranges. The layout stores no stamp of the first sample.
func (i *Iterator) First() telem.TimeStamp { return i.TimeRange().Start }

// Alignment implements Ranges. On the old layout, the position of a domain in the index
// is its alignment number.
func (i *Iterator) Alignment() telem.Alignment {
	return telem.NewAlignment(uint32(i.position), 0)
}

// Location implements Ranges. A garbage collection of the old layout moves committed
// bytes, so its ranges have no location.
func (*Iterator) Location() (Location, bool) { return Location{}, false }

// Clock implements Ranges. The layout names no clock per range.
func (*Iterator) Clock() uint32 { return 0 }

// Samples implements Ranges. The layout stores no count of samples.
func (*Iterator) Samples() int64 { return 0 }

// DataType implements Ranges. The layout names no type per range.
func (*Iterator) DataType() telem.DataType { return "" }
