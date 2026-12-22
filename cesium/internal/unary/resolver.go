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
	"bufio"
	"context"
	"io"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// scanBufferSize is the buffer size of a scan of length prefixes. One buffered read
// covers thousands of samples of a typical event channel, and concurrent scans hold
// little memory.
const scanBufferSize = 64 * telem.Kilobyte

// offsetTable holds the byte offset of each sample of a range of a variable-length
// type. An offset is a uint32, as the storage holds no range above 4 GB.
type offsetTable struct {
	offsets     []uint32
	sampleCount int64
	// size is the bytes of the range that the table covers.
	size telem.Size
}

func (t *offsetTable) byteOffsetAt(sampleIdx int64) telem.Size {
	return telem.Size(t.offsets[sampleIdx])
}

// offsetCache holds the offset tables of the ranges of variable-length types by their
// locations.
type offsetCache struct {
	mu     sync.RWMutex
	tables map[domain.Location]*locatedTable
}

// locatedTable is the offset table of the range at one location. Committed bytes never
// change, so a scan of a longer view of the range only appends to the table.
type locatedTable struct {
	// mu serializes the scans that grow t.
	mu sync.Mutex
	// t is the table. A scan stores a longer one, whose offsets share their array with
	// the tables before it, which read only the slots that they hold.
	t atomic.Pointer[offsetTable]
}

func newOffsetCache() *offsetCache {
	return &offsetCache{tables: make(map[domain.Location]*locatedTable)}
}

// entry returns the table of loc, which it adds when c holds none.
func (c *offsetCache) entry(loc domain.Location) *locatedTable {
	c.mu.RLock()
	e, ok := c.tables[loc]
	c.mu.RUnlock()
	if ok {
		return e
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok = c.tables[loc]; !ok {
		e = &locatedTable{}
		c.tables[loc] = e
	}
	return e
}

// appendOffsets appends to offsets the offset of each sample of r that starts at or
// after from, which is the start of a sample, and ends at or before domainSize.
func appendOffsets(
	ins alamos.Instrumentation,
	r domain.RangeReader,
	offsets []uint32,
	from, domainSize telem.Size,
	tr telem.TimeRange,
) ([]uint32, error) {
	var (
		bufSize = min(scanBufferSize, domainSize-from)
		br      = bufio.NewReaderSize(
			io.NewSectionReader(r, int64(from), int64(domainSize-from)),
			int(bufSize),
		)
		lenBuf = make([]byte, 4)
		pos    = int64(from)
	)
	for pos+4 <= int64(domainSize) {
		// The range holds these 4 bytes, so a short read means that the file is
		// shorter than its range. The samples before that point stay readable.
		if _, err := io.ReadFull(br, lenBuf); err != nil {
			if errors.IsAny(err, io.EOF, io.ErrUnexpectedEOF) {
				logTruncation(ins, tr, domainSize, pos, err)
				break
			}
			return nil, err
		}
		offsets = append(offsets, uint32(pos))
		length := int64(telem.ByteOrder.Uint32(lenBuf))
		if length > 0 {
			// Discard returns io.EOF for a short read, never io.ErrUnexpectedEOF.
			if _, err := br.Discard(int(length)); err != nil {
				if errors.Is(err, io.EOF) {
					logTruncation(ins, tr, domainSize, pos, err)
					break
				}
				return nil, err
			}
		}
		pos += 4 + length
	}
	return offsets, nil
}

// logTruncation logs that a file is shorter than the recorded size of its range, since
// the read then gives fewer samples and no error.
func logTruncation(
	ins alamos.Instrumentation,
	tr telem.TimeRange,
	domainSize telem.Size,
	pos int64,
	cause error,
) {
	ins.L.Error(
		"variable-density domain truncated below recorded size",
		zap.Stringer("range", tr),
		zap.Int64("recorded_size", int64(domainSize)),
		zap.Int64("recovered_bytes", pos),
		zap.Error(cause),
	)
}

// offsetResolver translates sample positions to byte offsets in a range, by the data
// type that the range names. A range of a fixed density takes them from the density,
// and a seekable range of a variable type from its storage. Any other range takes them
// from an offset table, which the first read of the range fills by a scan of its length
// prefixes.
type offsetResolver struct {
	ins alamos.Instrumentation
	// density is that of the type of the channel, for a range that names no type.
	density telem.Density
	cache   *offsetCache
}

func newOffsetResolver(dt telem.DataType, ins alamos.Instrumentation) *offsetResolver {
	return &offsetResolver{ins: ins, density: dt.Density(), cache: newOffsetCache()}
}

// byteOffset returns the byte offset of sampleIdx within iter's current domain, which
// rd reads. If sampleIdx is past the domain's total sample count, returns the
// end-of-domain
// byte offset.
func (r *offsetResolver) byteOffset(
	ctx context.Context,
	iter *domain.Cursor,
	rd domain.RangeReader,
	sampleIdx int64,
) (telem.Size, error) {
	if d := r.densityOf(iter); d != telem.UnknownDensity {
		total := d.SampleCount(iter.Size())
		if sampleIdx >= total {
			return iter.Size(), nil
		}
		return d.Size(sampleIdx), nil
	}
	if iter.Seekable() {
		if sampleIdx >= iter.Samples() {
			return iter.Size(), nil
		}
		off, err := rd.SampleOffset(sampleIdx)
		return telem.Size(off), err
	}
	t, err := r.tableFor(ctx, iter)
	if err != nil {
		return 0, err
	}
	if sampleIdx >= t.sampleCount {
		return t.size, nil
	}
	return t.byteOffsetAt(sampleIdx), nil
}

// countWithin returns how many samples in a row from the one at from fit in size bytes
// of iter's current domain.
func (r *offsetResolver) countWithin(
	ctx context.Context,
	iter *domain.Cursor,
	rd domain.RangeReader,
	from, size telem.Size,
) (int64, error) {
	if iter.Seekable() {
		return rd.CountWithin(int64(from), size)
	}
	t, err := r.tableFor(ctx, iter)
	if err != nil {
		return 0, err
	}
	start, _ := slices.BinarySearch(t.offsets, uint32(from))
	end, exact := slices.BinarySearch(t.offsets, uint32(from+size))
	if !exact && from+size < t.size {
		// The sample before end ends past the last byte.
		end--
	}
	return int64(end - start), nil
}

func (r *offsetResolver) domainSampleCount(
	ctx context.Context,
	iter *domain.Cursor,
) (int64, error) {
	if d := r.densityOf(iter); d != telem.UnknownDensity {
		return d.SampleCount(iter.Size()), nil
	}
	if iter.Seekable() {
		return iter.Samples(), nil
	}
	t, err := r.tableFor(ctx, iter)
	if err != nil {
		return 0, err
	}
	return t.sampleCount, nil
}

// densityOf returns the density of the samples of the range of iter: that of the type
// the range names, else that of r. A variable type has UnknownDensity.
func (r *offsetResolver) densityOf(iter *domain.Cursor) telem.Density {
	if dt := iter.DataType(); dt != "" {
		return dt.Density()
	}
	return r.density
}

// tableFor returns the offsets of the samples of the range of iter from the table of
// its location, which it first grows to the size of the range. It gives no more samples
// than the range stores.
func (r *offsetResolver) tableFor(
	ctx context.Context,
	iter *domain.Cursor,
) (offsetTable, error) {
	e := r.cache.entry(iter.Location())
	size := iter.Size()
	t := e.t.Load()
	if t == nil || t.size < size {
		var err error
		if t, err = e.grow(ctx, r.ins, iter, size); err != nil {
			return offsetTable{}, err
		}
	}
	n, _ := slices.BinarySearch(t.offsets, uint32(size))
	// A converted range keeps the bytes of samples that its clock has no stamps for.
	if s := iter.Samples(); s > 0 && s < int64(n) {
		n, size = int(s), telem.Size(t.offsets[s])
	}
	return offsetTable{offsets: t.offsets[:n], sampleCount: int64(n), size: size}, nil
}

// grow scans the bytes of the range of iter from the end of the table to size, and
// stores and returns the longer table.
func (e *locatedTable) grow(
	ctx context.Context,
	ins alamos.Instrumentation,
	iter *domain.Cursor,
	size telem.Size,
) (t *offsetTable, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t = e.t.Load(); t != nil && t.size >= size {
		return t, nil
	}
	grown := &offsetTable{}
	if t != nil {
		grown.offsets, grown.size = t.offsets, t.size
	}
	rd, err := iter.OpenReader(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, rd.Close()) }()
	if grown.offsets, err = appendOffsets(
		ins,
		rd,
		grown.offsets,
		grown.size,
		size,
		iter.TimeRange(),
	); err != nil {
		return nil, err
	}
	grown.size, grown.sampleCount = size, int64(len(grown.offsets))
	e.t.Store(grown)
	return grown, nil
}
