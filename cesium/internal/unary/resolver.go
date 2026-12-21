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
	"fmt"
	"io"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
)

// scanBufferSize is the buffer size used by buildOffsetTable when scanning
// length prefixes during a cache miss. Sized so that a single buffered read
// covers thousands of samples for typical event-rate workloads, amortizing
// syscall overhead without holding more memory than necessary while concurrent
// rebuilds run.
const scanBufferSize = 64 * telem.Kilobyte

// offsetTable stores byte offsets for each sample in a single variable-length
// domain. Offsets are uint32, matching domain.pointer.size; domains larger than
// ~4GB are unsupported at the storage layer. end is the End timestamp of the
// pointer at the time the table was built, used to invalidate the cache when a
// subsequent write appends more data and extends the pointer's End.
type offsetTable struct {
	end         telem.TimeStamp
	offsets     []uint32
	sampleCount int64
	// size is the bytes of the range that the table covers.
	size telem.Size
}

func (t *offsetTable) byteOffsetAt(sampleIdx int64) telem.Size {
	return telem.Size(t.offsets[sampleIdx])
}

// offsetCache memoizes per-domain offset tables for variable-length channels. Tables
// are keyed by the Start timestamp of the domain pointer they describe.
type offsetCache struct {
	mu     sync.RWMutex
	tables map[telem.TimeStamp]*offsetTable
	// located holds the tables of the ranges that have a location.
	located map[domain.Location]*locatedTable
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
	return &offsetCache{
		tables:  make(map[telem.TimeStamp]*offsetTable),
		located: make(map[domain.Location]*locatedTable),
	}
}

// entry returns the table of loc, which it adds when c holds none.
func (c *offsetCache) entry(loc domain.Location) *locatedTable {
	c.mu.RLock()
	e, ok := c.located[loc]
	c.mu.RUnlock()
	if ok {
		return e
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok = c.located[loc]; !ok {
		e = &locatedTable{}
		c.located[loc] = e
	}
	return e
}

// get returns the table of the domain at start whose end was end.
func (c *offsetCache) get(start, end telem.TimeStamp) (*offsetTable, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	t, ok := c.tables[start]
	return t, ok && t.end == end
}

func (c *offsetCache) set(start telem.TimeStamp, t *offsetTable) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tables[start] = t
}

func buildOffsetTable(
	ins alamos.Instrumentation,
	r domain.RangeReader,
	domainSize telem.Size,
	tr telem.TimeRange,
) (*offsetTable, error) {
	offsets, err := appendOffsets(ins, r, nil, 0, domainSize, tr)
	if err != nil {
		return nil, err
	}
	return &offsetTable{
		end:         tr.End,
		offsets:     offsets,
		sampleCount: int64(len(offsets)),
	}, nil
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
		// The loop guard guarantees the SectionReader still has 4 bytes of
		// advertised range left, so a short read here means the on-disk file is
		// shorter than the domain pointer's recorded size — i.e. truncation or
		// corruption. Surface it as a warning, then return the recoverable
		// prefix so reads of the intact head still serve correct offsets;
		// queries past the truncation point fall through to iter.Size() and a
		// short sampleCount, which is preferable to failing the whole table
		// rebuild and breaking every read on this domain.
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
			// Discard signals "fewer bytes than requested" with io.EOF (not
			// ErrUnexpectedEOF, per bufio's contract), so the EOF-only check
			// here mirrors the ReadFull branch above for the same truncation
			// scenario.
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

// logTruncation records a warning when the on-disk file underlying a domain
// pointer is shorter than the pointer's recorded size, surfacing a class of
// corruption that buildOffsetTable would otherwise silently absorb by serving
// a partial offset table.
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

// offsetResolver translates sample indices to byte offsets within domain files.
// Fixed-density channels have a zero cache and rely on density arithmetic;
// variable-length channels carry a per-domain offset cache that is built on
// first access by scanning the length-prefixed records.
type offsetResolver struct {
	// ins is the resolver's instrumentation handle. Used by tableFor's scan
	// path to surface on-disk truncation warnings; otherwise unused.
	ins     alamos.Instrumentation
	density telem.Density
	cache   *offsetCache // nil for fixed-density channels
	// rebuilds collapses concurrent rebuilds of the same domain into a single
	// scan. Callers that miss on the same start timestamp wait for the leader
	// to finish and share its result rather than each opening their own reader
	// and walking the same length prefixes. Unused for fixed-density channels.
	rebuilds singleflight.Group
}

func newOffsetResolver(dt telem.DataType, ins alamos.Instrumentation) *offsetResolver {
	if dt.IsVariable() {
		return &offsetResolver{ins: ins, cache: newOffsetCache()}
	}
	return &offsetResolver{ins: ins, density: dt.Density()}
}

// byteOffset returns the byte offset of sampleIdx within iter's current domain. If
// sampleIdx is past the domain's total sample count, returns the end-of-domain byte
// offset.
func (r *offsetResolver) byteOffset(
	ctx context.Context,
	iter *domain.Cursor,
	sampleIdx int64,
) (telem.Size, error) {
	if r.cache == nil {
		total := r.density.SampleCount(iter.Size())
		if sampleIdx >= total {
			return iter.Size(), nil
		}
		return r.density.Size(sampleIdx), nil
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

func (r *offsetResolver) domainSampleCount(
	ctx context.Context,
	iter *domain.Cursor,
) (int64, error) {
	if r.cache == nil {
		return r.density.SampleCount(iter.Size()), nil
	}
	t, err := r.tableFor(ctx, iter)
	if err != nil {
		return 0, err
	}
	return t.sampleCount, nil
}

// count returns the number of samples in rd, the bytes of the domain tr. It returns
// false when the last of them does not end where rd does, as when the file lost its
// end.
func (r *offsetResolver) count(
	rd domain.RangeReader,
	tr telem.TimeRange,
) (int64, bool, error) {
	if r.cache == nil {
		n := r.density.SampleCount(rd.Size())
		return n, r.density.Size(n) == rd.Size(), nil
	}
	t, err := buildOffsetTable(r.ins, rd, rd.Size(), tr)
	if err != nil || t.sampleCount == 0 {
		return 0, false, err
	}
	last, prefix := t.byteOffsetAt(t.sampleCount-1), make([]byte, 4)
	if _, err = rd.ReadAt(prefix, int64(last)); err != nil {
		return 0, false, err
	}
	end := last + telem.Size(len(prefix)) + telem.Size(telem.ByteOrder.Uint32(prefix))
	return t.sampleCount, end == rd.Size(), nil
}

func (r *offsetResolver) tableFor(
	ctx context.Context,
	iter *domain.Cursor,
) (offsetTable, error) {
	if loc, ok := iter.Location(); ok {
		return r.tableAt(ctx, iter, loc)
	}
	t, err := r.scannedTable(ctx, iter)
	if err != nil {
		return offsetTable{}, err
	}
	t.size = iter.Size()
	return t, nil
}

// scannedTable returns the offsets of the samples of the domain of iter, which has no
// location, from its bytes or from the cache.
func (r *offsetResolver) scannedTable(
	ctx context.Context,
	iter *domain.Cursor,
) (offsetTable, error) {
	tr := iter.TimeRange()
	// A pointer's Start is immutable; its End advances on commit. Match End
	// exactly: a stale-behind cache (cached.end < tr.End) misses tail samples,
	// and a stale-ahead cache (cached.end > tr.End, published by a concurrent
	// commit) inflates sampleCount and yields offsets past iter.Size().
	if cached, ok := r.cache.get(tr.Start, tr.End); ok {
		return *cached, nil
	}
	// Concurrent callers missing on the same (Start, End) collapse into one scan
	// via singleflight; the leader rebuilds and the waiters share its result. End is
	// part of the key because the leader's closure runs against the leader's iter,
	// which carries a frozen (Start, End, size) snapshot of the pointer at reload time.
	// A follower that joined with a newer End would otherwise receive a table truncated
	// to the leader's older view, and byteOffset / sampleCount queries against the
	// missing tail samples would silently fall through to the iter.Size() /
	// zero-sampleCount fallback paths and lose data.
	flight := strconv.FormatInt(int64(tr.Start), 10) + ":" +
		strconv.FormatInt(int64(tr.End), 10)
	result, err, _ := r.rebuilds.Do(flight, func() (any, error) {
		// Re-check the cache: the leader of a prior call may have populated it
		// while this goroutine was waiting on the singleflight entry.
		if cached, ok := r.cache.get(tr.Start, tr.End); ok {
			return cached, nil
		}
		t, err := scanTable(ctx, r.ins, iter, tr)
		if err != nil {
			return nil, err
		}
		r.cache.set(tr.Start, t)
		return t, nil
	})
	if err != nil {
		return offsetTable{}, err
	}
	table, ok := result.(*offsetTable)
	if !ok {
		panic(fmt.Sprintf("offset table rebuild returned %T", result))
	}
	return *table, nil
}

// scanTable builds the offset table of the domain of iter, which spans tr, from its
// bytes.
func scanTable(
	ctx context.Context,
	ins alamos.Instrumentation,
	iter *domain.Cursor,
	tr telem.TimeRange,
) (t *offsetTable, err error) {
	rd, err := iter.OpenReader(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, rd.Close()) }()
	return buildOffsetTable(ins, rd, iter.Size(), tr)
}

// tableAt returns the offsets of the samples of the range of iter, which starts at loc,
// from the table of loc, which it first grows to the size of the range. It gives no
// more samples than the range stores.
func (r *offsetResolver) tableAt(
	ctx context.Context,
	iter *domain.Cursor,
	loc domain.Location,
) (offsetTable, error) {
	e := r.cache.entry(loc)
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
