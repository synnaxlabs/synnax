// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"slices"

	"github.com/synnaxlabs/cesium/internal/domain"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
)

// Range is a committed range of a Source.
type Range struct {
	// TimeRange is the time range of the range.
	TimeRange telem.TimeRange
	// First is the stamp of the first sample.
	First telem.TimeStamp
	// Alignment is the alignment of the first sample.
	Alignment telem.Alignment
	// Clock is the key of the clock that times the range.
	Clock uint32
	// Location is the place of the first byte.
	Location domain.Location
	// Samples is the count of samples.
	Samples int64
	// Offsets are the offsets of the samples of a Seekable range of a variable type, or
	// nil for a range that is not Seekable.
	Offsets []int64
	// DataType is the data type of the samples, or empty for the type of the channel.
	DataType telem.DataType
	// Data is the bytes of the range.
	Data []byte
}

// Source opens cursors over fixed ranges. It counts their work, and can fail it. It is
// not safe for concurrent use.
type Source struct {
	// Ranges are the ranges, in time order.
	Ranges []Range
	// Cursors is the number of cursors opened.
	Cursors int
	// Moves is the number of seeks and steps of the cursors.
	Moves int
	// Readers is the number of range readers opened.
	Readers int
	// Reads is the number of ReadAt calls, those of a Search included.
	Reads int
	// Lowest is the lowest offset that a ReadAt asked for since the last Reset.
	Lowest int64
	// FailMove is the number of the move that fails with ErrFault, or 0 for none.
	FailMove int
	// FailReader is the number of the open of a range reader that fails with ErrFault,
	// or 0 for none.
	FailReader int
	// FailRead is the number of the ReadAt call that fails with ErrFault, or 0 for
	// none.
	FailRead int
}

var _ domain.Source = (*Source)(nil)

// Reset sets every count to zero and clears the failures.
func (s *Source) Reset() { *s = Source{Ranges: s.Ranges, Lowest: math.MaxInt64} }

// OpenCursor implements domain.Source.
func (s *Source) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	s.Cursors++
	return domain.NewCursor(&ranges{src: s}, cfg.Bounds)
}

// ranges moves over the ranges of src. As the cursor of the pointer log does, it is at
// no range after a seek that finds none, and stays at its range after a step that
// finds none.
type ranges struct {
	src    *Source
	bounds telem.TimeRange
	pos    int
	at     Range
	valid  bool
	err    error
}

var _ domain.Ranges = (*ranges)(nil)

func (r *ranges) SetBounds(bounds telem.TimeRange) {
	r.bounds, r.valid, r.err = bounds, false, nil
}

func (r *ranges) move(pos int) bool {
	r.src.Moves++
	if r.src.Moves == r.src.FailMove {
		r.err = fstestutil.ErrFault
	}
	r.valid = r.err == nil && pos >= 0 && pos < len(r.src.Ranges) &&
		r.src.Ranges[pos].TimeRange.OverlapsWith(r.bounds)
	if r.valid {
		r.pos, r.at = pos, r.src.Ranges[pos]
	}
	return r.valid
}

func (r *ranges) seek(pos int) bool {
	if !r.move(pos) {
		r.at = Range{}
	}
	return r.valid
}

func (r *ranges) SeekLE(_ context.Context, stamp telem.TimeStamp) bool {
	pos := slices.IndexFunc(r.src.Ranges, func(x Range) bool {
		return x.TimeRange.Start > stamp
	})
	if pos < 0 {
		pos = len(r.src.Ranges)
	}
	return r.seek(pos - 1)
}

func (r *ranges) SeekGE(_ context.Context, stamp telem.TimeStamp) bool {
	return r.seek(slices.IndexFunc(r.src.Ranges, func(x Range) bool {
		return x.TimeRange.End > stamp
	}))
}

func (r *ranges) Next() bool { return r.valid && r.move(r.pos+1) }

func (r *ranges) Prev() bool { return r.valid && r.move(r.pos-1) }

func (r *ranges) Valid() bool { return r.valid }

func (r *ranges) Current() bool { return r.valid }

func (r *ranges) TimeRange() telem.TimeRange { return r.at.TimeRange }

func (r *ranges) First() telem.TimeStamp { return r.at.First }

func (r *ranges) Alignment() telem.Alignment { return r.at.Alignment }

func (r *ranges) Size() telem.Size { return telem.Size(len(r.at.Data)) }

func (r *ranges) Clock() uint32 { return r.at.Clock }

func (r *ranges) Samples() int64 { return r.at.Samples }

func (r *ranges) Seekable() bool { return r.at.Offsets != nil }

func (r *ranges) DataType() telem.DataType { return r.at.DataType }

func (r *ranges) Location() domain.Location {
	if r.at.TimeRange.IsZero() {
		panic("testutil: a Location of a cursor at no range")
	}
	return r.at.Location
}

func (r *ranges) OpenReader(context.Context) (domain.RangeReader, error) {
	r.src.Readers++
	if r.src.Readers == r.src.FailReader {
		return nil, fstestutil.ErrFault
	}
	return &rangeReader{src: r.src, data: r.at.Data, offsets: r.at.Offsets}, nil
}

func (r *ranges) Error() error { return r.err }

func (r *ranges) Close() error { return r.err }

type rangeReader struct {
	src     *Source
	data    []byte
	offsets []int64
}

func (r *rangeReader) SampleOffset(n int64) (int64, error) { return r.offsets[n], nil }

func (r *rangeReader) CountWithin(off int64, size telem.Size) (int64, error) {
	var n int64
	for _, start := range append(slices.Clone(r.offsets), int64(len(r.data))) {
		if start > off && start <= off+int64(size) {
			n++
		}
	}
	return n, nil
}

func (r *rangeReader) Keyframe(n int64) (at int64, ok bool, err error) {
	for i, data := int64(0), r.data; i <= n; i++ {
		size := binary.LittleEndian.Uint32(data)
		sample := data[4 : 4+size]
		if telem.IsVideoKeyframe(sample) {
			at, ok = i, true
		}
		data = data[4+size:]
	}
	return at, ok, nil
}

func (r *rangeReader) ReadAt(p []byte, off int64) (int, error) {
	r.src.Reads++
	r.src.Lowest = min(r.src.Lowest, off)
	if r.src.Reads == r.src.FailRead {
		return 0, fstestutil.ErrFault
	}
	n := copy(p, r.data[min(off, int64(len(r.data))):])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (r *rangeReader) Search(
	stamp telem.TimeStamp,
) (lower, upper int64, err error) {
	return domain.SearchStamps(r, r.Size(), stamp)
}

func (r *rangeReader) Size() telem.Size { return telem.Size(len(r.data)) }

func (*rangeReader) Close() error { return nil }
