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
	end telem.TimeStamp
	// deletes is the count of deletes of the DB at which the DB held the domain.
	deletes     uint64
	offsets     []uint32
	sampleCount int64
	// size is the bytes of the range that the table covers.
	size telem.Size
}

func (t *offsetTable) byteOffsetAt(sampleIdx int64) telem.Size {
	return telem.Size(t.offsets[sampleIdx])
}

// offsetCache memoizes per-domain offset tables for variable-length channels. Tables
// are keyed by the Start timestamp of the domain pointer they describe, and a hit also
// matches the count of deletes of the DB at which the domain was in the DB. A delete
// and a later write can put a domain with the same Start and End in place of one that a
// reader still reads, so the Start alone does not name the bytes of a domain.
type offsetCache struct {
	mu     sync.RWMutex
	tables map[telem.TimeStamp]*offsetTable
	// located holds the tables of the ranges that have a location.
	located map[domain.Location]*locatedTable
}

// deleteCount is the count of deletes of a DB at which a cursor loaded its domain.
// known is false when a delete changed the count during the load, so no count names the
// domain.
type deleteCount struct {
	n     uint64
	known bool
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

// get returns the table of the domain that the DB held at start when its count of
// deletes was deletes, and whose end was end.
func (c *offsetCache) get(
	start, end telem.TimeStamp,
	deletes uint64,
) (*offsetTable, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	t, ok := c.tables[start]
	return t, ok && t.end == end && t.deletes == deletes
}

func (c *offsetCache) set(start telem.TimeStamp, t *offsetTable) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tables[start] = t
}

func (c *offsetCache) invalidateAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.tables)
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
	ins alamos.Instrumentation
	// data is the DB of the domains, whose count of deletes names the tables that a
	// writer publishes. It is nil for the ranges of the pointer log layout, which have
	// a location.
	data    *domain.DB
	density telem.Density
	cache   *offsetCache // nil for fixed-density channels
	// rebuilds collapses concurrent rebuilds of the same domain into a single
	// scan. Callers that miss on the same start timestamp wait for the leader
	// to finish and share its result rather than each opening their own reader
	// and walking the same length prefixes. Unused for fixed-density channels.
	rebuilds singleflight.Group
	// cuts counts the deletes and truncations of the channel, after which the time
	// range of a domain can hold other samples.
	cuts atomic.Uint64
}

// newRangeResolver returns the resolver of ranges that can each name their type, as
// those of the pointer log layout do. It holds the offset tables of the ranges of a
// variable type, and computes the offsets of the others from their density. A range
// that names no type takes dt.
func newRangeResolver(dt telem.DataType, ins alamos.Instrumentation) *offsetResolver {
	return &offsetResolver{ins: ins, density: dt.Density(), cache: newOffsetCache()}
}

func newOffsetResolver(
	dt telem.DataType,
	ins alamos.Instrumentation,
	data *domain.DB,
) *offsetResolver {
	if dt.IsVariable() {
		return &offsetResolver{ins: ins, data: data, cache: newOffsetCache()}
	}
	return &offsetResolver{ins: ins, data: data, density: dt.Density()}
}

// deletes returns the count of deletes of the DB of the domains, or zero when the
// resolver has no DB.
func (r *offsetResolver) deletes() uint64 {
	if r.data == nil {
		return 0
	}
	return r.data.Deletes()
}

// byteOffset returns the byte offset of sampleIdx within iter's current domain, which
// iter loaded at the count of deletes at. If sampleIdx is past the domain's total
// sample count, returns the end-of-domain byte offset.
func (r *offsetResolver) byteOffset(
	ctx context.Context,
	iter *domain.Cursor,
	at deleteCount,
	sampleIdx int64,
) (telem.Size, error) {
	if d := r.densityOf(iter); d != telem.UnknownDensity {
		total := d.SampleCount(iter.Size())
		if sampleIdx >= total {
			return iter.Size(), nil
		}
		return d.Size(sampleIdx), nil
	}
	t, err := r.tableFor(ctx, iter, at)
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
	at deleteCount,
) (int64, error) {
	if d := r.densityOf(iter); d != telem.UnknownDensity {
		return d.SampleCount(iter.Size()), nil
	}
	t, err := r.tableFor(ctx, iter, at)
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

func (r *offsetResolver) invalidate() {
	r.cuts.Add(1)
	if r.cache != nil {
		r.cache.invalidateAll()
	}
}

func (r *offsetResolver) tableFor(
	ctx context.Context,
	iter *domain.Cursor,
	at deleteCount,
) (offsetTable, error) {
	if loc, ok := iter.Location(); ok {
		return r.tableAt(ctx, iter, loc)
	}
	t, err := r.scannedTable(ctx, iter, at)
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
	at deleteCount,
) (offsetTable, error) {
	tr := iter.TimeRange()
	if !at.known {
		t, err := scanTable(ctx, r.ins, iter, tr)
		if err != nil {
			return offsetTable{}, err
		}
		return *t, nil
	}
	// A pointer's Start is immutable; its End advances on commit. Match End
	// exactly: a stale-behind cache (cached.end < tr.End) misses tail samples,
	// and a stale-ahead cache (cached.end > tr.End, published by a concurrent
	// commit) inflates sampleCount and yields offsets past iter.Size().
	if cached, ok := r.cache.get(tr.Start, tr.End, at.n); ok {
		return *cached, nil
	}
	// Concurrent callers missing on the same (Start, End, count) collapse into one scan
	// via singleflight; the leader rebuilds and the waiters share its result. End is
	// part of the key because the leader's closure runs against the leader's iter,
	// which carries a frozen (Start, End, size) snapshot of the pointer at reload time.
	// A follower that joined with a newer End would otherwise receive a table truncated
	// to the leader's older view, and byteOffset / sampleCount queries against the
	// missing tail samples would silently fall through to the iter.Size() /
	// zero-sampleCount fallback paths and lose data.
	flight := strconv.FormatInt(int64(tr.Start), 10) + ":" +
		strconv.FormatInt(int64(tr.End), 10) + ":" +
		strconv.FormatUint(at.n, 10)
	result, err, _ := r.rebuilds.Do(flight, func() (any, error) {
		// Re-check the cache: the leader of a prior call may have populated it
		// while this goroutine was waiting on the singleflight entry.
		if cached, ok := r.cache.get(tr.Start, tr.End, at.n); ok {
			return cached, nil
		}
		t, err := scanTable(ctx, r.ins, iter, tr)
		if err != nil {
			return nil, err
		}
		t.deletes = at.n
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

// newTracker returns an offsetTracker bound to this resolver. Fixed-density trackers
// carry the resolver's density and use it to convert per-write byte counts to sample
// counts; cache-backed trackers also track per-sample offsets within the current domain
// so they can publish them to the cache on commit.
func (r *offsetResolver) newTracker() *offsetTracker {
	t := &offsetTracker{resolver: r}
	if r.cache == nil {
		t.density = r.density
	}
	return t
}

// offsetTracker tracks per-domain offset state for a unary writer chain. The tracker is
// owned by the sharedWriter, so all Writers of one claim observe the same tracker
// state. Fixed-density and variable-length channels share the cumulative-count behavior
// at the alignment math site by deriving it from the underlying domain.Writer for
// fixed-density and from the tracker's running counter for variable-length, both of
// which advance monotonically across writers. Variable-length channels additionally
// track per-domain byte offsets so they can publish them to the offset cache on commit.
type offsetTracker struct {
	// resolver is the offsetResolver this tracker was created from. Used by publish to
	// install committed offsets into the resolver's cache.
	resolver *offsetResolver
	// density is the sample density of the channel for fixed-density trackers; zero
	// for variable-length trackers.
	density telem.Density
	// currentStart is the start timestamp of the domain currently being tracked. Set
	// when the first domain starts, then updated to commitEnd on rollover so subsequent
	// publishes target the new domain. Unused for fixed-density.
	currentStart telem.TimeStamp
	// domainBytes is the byte count written to the current domain. Used as the base
	// offset for the next write so per-sample offsets are relative to the start of the
	// current domain. Unused for fixed-density.
	domainBytes int64
	// domainOffsets is the running list of per-sample byte offsets within the current
	// domain for variable-length trackers; nil for fixed-density.
	domainOffsets []uint32
	// sessionSamples is the cumulative sample count for variable-length trackers across
	// every domain in the shared resource's lifetime. Used for alignment math and the
	// end-timestamp lookup at commit time. The writers of a claim share it through
	// sharedWriter. Unused for fixed-density (count derives from dw.Len() instead).
	sessionSamples int64
}

// count returns the cumulative sample count visible to the current writer. For
// fixed-density trackers it derives from dw.Len(); for variable-length trackers it
// returns the tracker's running session count. The writers of a claim share both the
// underlying domain.Writer and the offsetTracker, so the count carries across them.
func (t *offsetTracker) count(dw *domain.Writer) int64 {
	if t.density != 0 {
		return t.density.SampleCount(telem.Size(dw.Len()))
	}
	return t.sessionSamples
}

// record advances the tracker to reflect a Write of data starting at baseByteOffset
// within the current domain. No-op for fixed-density trackers (they derive their
// state from the domain.Writer). For variable-length trackers, it walks length
// prefixes and appends per-sample offsets, advances domainBytes, and increments
// sessionSamples.
func (t *offsetTracker) record(data []byte, baseByteOffset uint32) {
	if t.density != 0 {
		return
	}
	t.domainBytes += int64(len(data))
	offset := 0
	for offset+4 <= len(data) {
		t.domainOffsets = append(t.domainOffsets, baseByteOffset+uint32(offset))
		length := int(telem.ByteOrder.Uint32(data[offset:]))
		offset += 4 + length
		t.sessionSamples++
	}
}

// publish snaps the per-domain offsets of the first k samples of the session into the
// resolver's cache under currentStart and the DB's count of deletes, gated on the
// just-committed domain's end timestamp. It is a no-op for fixed-density trackers and
// when no committed sample is in the current domain. The published offsets are cloned
// so subsequent appends to the tracker cannot mutate the cache entry.
func (t *offsetTracker) publish(end telem.TimeStamp, k int64) {
	if t.density != 0 || t.resolver.cache == nil {
		return
	}
	offsets := t.domainOffsets[:t.inDomain(k)]
	if len(offsets) == 0 {
		return
	}
	t.resolver.cache.set(t.currentStart, &offsetTable{
		end:         end,
		deletes:     t.resolver.deletes(),
		offsets:     slices.Clone(offsets),
		sampleCount: int64(len(offsets)),
	})
}

// inDomain returns the count of the first k samples of the session that are in the
// current domain of a variable-length tracker.
func (t *offsetTracker) inDomain(k int64) int64 {
	return k - (t.sessionSamples - int64(len(t.domainOffsets)))
}

// size returns the byte count of the first k samples of the session of dw, counted as
// domain.Writer.Len counts.
func (t *offsetTracker) size(dw *domain.Writer, k int64) int64 {
	if t.density != 0 {
		return int64(t.density.Size(k))
	}
	if k >= t.sessionSamples {
		return dw.Len()
	}
	return dw.Len() - t.domainBytes + int64(t.domainOffsets[t.inDomain(k)])
}

// reset clears the tracker for a new session of samples.
func (t *offsetTracker) reset() {
	t.domainBytes = 0
	t.domainOffsets = nil
	t.sessionSamples = 0
}

// rollover is the OnRollover hook the tracker installs on its underlying domain.Writer.
// It publishes the offsets of the samples in the first size bytes of the finished
// domain, and moves the offsets of the samples past them to the new domain, which
// starts at commitEnd. Cumulative session state (sessionSamples) is preserved.
func (t *offsetTracker) rollover(commitEnd telem.TimeStamp, size int64) {
	if t.density != 0 {
		return
	}
	n, _ := slices.BinarySearch(t.domainOffsets, uint32(size))
	t.publish(commitEnd, t.sessionSamples-int64(len(t.domainOffsets)-n))
	carried := t.domainOffsets[n:]
	for i := range carried {
		carried[i] -= uint32(size)
	}
	t.currentStart = commitEnd
	t.domainBytes -= size
	t.domainOffsets = carried
}
