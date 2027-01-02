// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package domain defines the cursors that move over the committed ranges of a channel
// in time order, and the search of the stamps of a range.
package domain

import (
	"context"

	"github.com/synnaxlabs/x/telem"
)

// Range describes the committed range that a Cursor is at.
type Range interface {
	// TimeRange returns the time range of the current range.
	TimeRange() telem.TimeRange
	// First returns the stamp of the first sample of the current range, which is the
	// stamp of the sample of the clock at Alignment.
	First() telem.TimeStamp
	// Alignment returns the alignment of the sample of the clock that times the first
	// sample of the current range.
	Alignment() telem.Alignment
	// Size returns the bytes of the current range.
	Size() telem.Size
	// Clock returns the key of the clock that times the current range, or 0 when the
	// cursor is at no range.
	Clock() uint32
	// Samples returns the count of samples of the current range. The range holds no
	// sample past this count, whatever its bytes hold.
	Samples() int64
	// Seekable returns true when the storage of the current range finds a sample of a
	// variable type by its position, so a RangeReader of it takes SampleOffset and
	// CountWithin.
	Seekable() bool
	// DataType returns the data type of the samples of the current range, or the empty
	// type when the cursor is at no range.
	DataType() telem.DataType
	// Unit returns the key of the unit of the samples of the current range, or 0 when
	// they have none or the cursor is at no range.
	Unit() uint16
	// Location returns the location of the current range. The cursor must be at a
	// range.
	Location() Location
	// OpenReader returns a reader of the bytes of the current range, which the caller
	// closes before it closes the cursor.
	OpenReader(ctx context.Context) (RangeReader, error)
}

// Cursor moves over the committed ranges of one channel in time order, and is the Range
// that it is at.
type Cursor interface {
	Range
	// SetBounds sets the bounds of the cursor and invalidates it.
	SetBounds(bounds telem.TimeRange)
	// SeekFirst moves to the first range in the bounds.
	SeekFirst(ctx context.Context) bool
	// SeekLast moves to the last range in the bounds.
	SeekLast(ctx context.Context) bool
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
	// Error returns the error that stopped a move, until SetBounds clears it.
	Error() error
	// Close closes the cursor.
	Close() error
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
	// SampleOffset returns the offset of the sample at position n, which the range must
	// hold, in a Seekable range of a variable type. Calls with rising positions cost
	// the least.
	SampleOffset(n int64) (int64, error)
	// CountWithin returns how many samples in a row from the sample at offset off fit
	// in size bytes, in a Seekable range of a variable type. The bytes must lie in the
	// range.
	CountWithin(off int64, size telem.Size) (int64, error)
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
	// OpenCursor opens a cursor over the ranges that overlap bounds.
	OpenCursor(bounds telem.TimeRange) Cursor
}
