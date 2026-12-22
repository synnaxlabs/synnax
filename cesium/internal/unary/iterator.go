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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

type IteratorConfig struct {
	Bounds telem.TimeRange
	// AutoChunkSize sets the target size of a chunk that will be returned by the
	// iterator when using AutoSpan in calls to Next or Prev. A chunk grows past it to
	// hold a whole run of equal timestamps.
	AutoChunkSize int64
	// Reduction reduces the samples the iterator reads. A stride keeps the samples
	// whose alignment is a multiple of its factor. A limit reduces numeric channels to
	// about PointLimit points over groups anchored at sample 0 of each index domain.
	// Under a limit, AutoChunkSize counts points, auto spans end on group boundaries,
	// and a fixed span clips groups at the view edges.
	Reduction telem.Reduction
	// Cache memoizes the iterator's index lookups. Iterators that share it resolve each
	// lookup on a shared index once. The caller resets it before each read.
	Cache *index.Cache
	// Index gives the index of the clock that each range of the channel names. When it
	// is nil, or a range names no clock, the range takes the index of the channel.
	Index Indexes
	// Timed makes the iterator read the stamps of each series it reads. See Time.
	Timed bool
	// Stamps memoizes the stamps that timed iterators read. Iterators that share it
	// read the stamps of each segment of a shared clock once. The caller resets it
	// before each read.
	Stamps *StampCache
}

// Indexes gives the index of each clock that the ranges of a read name.
type Indexes interface {
	// Of returns the index of clock.
	Of(clock uint32) *index.Domain
}

func (i IteratorConfig) domainIteratorConfig() domain.IteratorConfig {
	return domain.IteratorConfig{Bounds: i.Bounds}
}

// Override implements config.Config.
func (i IteratorConfig) Override(other IteratorConfig) IteratorConfig {
	i.Bounds = override.Zero(i.Bounds, other.Bounds)
	i.AutoChunkSize = override.Numeric(i.AutoChunkSize, other.AutoChunkSize)
	i.Reduction.Variant = override.Nil(i.Reduction.Variant, other.Reduction.Variant)
	i.Cache = override.Nil(i.Cache, other.Cache)
	i.Index = override.Nil(i.Index, other.Index)
	i.Timed = override.If(i.Timed, other.Timed, other.Timed)
	i.Stamps = override.Nil(i.Stamps, other.Stamps)
	return i
}

// Validate implements config.Config.
func (i IteratorConfig) Validate() error {
	v := validate.New()
	v.Positive("auto_chunk_size", i.AutoChunkSize)
	// A read without a reduction keeps every sample.
	if i.Reduction.Variant != nil {
		v.Exec(i.Reduction.Validate)
	}
	return v.Error()
}

var _ config.Config[IteratorConfig] = IteratorConfig{}

var ErrIteratorClosed = resource.NewClosedError("unary.iterator")

type Iterator struct {
	alamos.Instrumentation
	err      error
	internal cursor
	idx      *index.Domain
	resolver *offsetResolver
	// reads is the Reads that opened the iterator, and nil on the old layout.
	reads   *Reads
	Channel channel.Channel
	// track holds the series that the iterator read.
	track
	// time holds the stamps of the series of track when the iterator is timed. It keeps
	// its storage across reads.
	time track
	// segments is scratch space for the index segments of a read.
	segments []index.Segment
	IteratorConfig
	view   telem.TimeRange
	bounds telem.TimeRange
	// seek is the time of the last seek, which cuts a group in every channel.
	seek   telem.TimeStamp
	sought sought
	closed bool
	// stride keeps the samples whose alignment is a multiple of stride. Values below 2
	// keep every sample.
	stride uint32
	// aggregation and pointLimit are the limit reduction of the read. A zero pointLimit
	// means the read has no limit.
	aggregation telem.Aggregation
	pointLimit  uint32
	// groupSize is the number of samples per aggregation group over bounds on the clock
	// of the current range. groups holds the size of each clock that the iterator sized
	// since bounds last changed, and groupArr backs it for one clock.
	groupSize uint32
	groups    []clockGroup
	groupArr  [1]clockGroup
	// timeKeyArr and timeSeriesArr back time for one series.
	timeKeyArr    [1]channel.Key
	timeSeriesArr [1]telem.Series
}

// sought holds the positions that a seek looked up in a domain, so a later read does
// not look them up again: start is the first sample of the domain at or after at.Start,
// and end the first at or after at.End. They hold while the domain is at loc and the
// cuts of the resolver equal cuts. A zero domain holds no positions.
type sought struct {
	domain, at telem.TimeRange
	loc        domain.Location
	start, end int64
	cuts       uint64
}

// track holds the series that a read gives under their keys, with summaries of the cut
// groups at the start and end of the series, so a read of the rest of a group can
// complete it. Each summary is nil when its group is whole. A forward read keeps only
// tail current, and a backward read only head.
type track struct {
	keys       []channel.Key
	series     []telem.Series
	head, tail *telem.Group
}

// frame returns the series of t under their keys, in the storage of t.
func (t *track) frame() channel.Frame { return telem.MultiFrame(t.keys, t.series) }

func (db *DB) OpenIterator(cfgs ...IteratorConfig) (*Iterator, error) {
	cfg, err := config.New(IteratorConfig{
		AutoChunkSize: 1e5,
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	i := newIterator(
		db.cfg.Instrumentation,
		db.cfg.Channel,
		db.domain,
		db.index(),
		db.resolver,
		cfg,
	)
	if db.closed.Load() {
		return nil, errors.Combine(db.wrapError(ErrDBClosed), i.internal.Close())
	}
	return i, nil
}

func newIterator(
	ins alamos.Instrumentation,
	ch channel.Channel,
	src domain.Source,
	idx *index.Domain,
	resolver *offsetResolver,
	cfg IteratorConfig,
) *Iterator {
	i := &Iterator{
		Instrumentation: ins,
		idx:             idx,
		Channel:         ch,
		resolver:        resolver,
		internal: cursor{
			Cursor: src.OpenCursor(cfg.domainIteratorConfig()),
			data:   resolver.data,
			idx:    idx,
		},
		IteratorConfig: cfg,
	}
	switch r := cfg.Reduction.Variant.(type) {
	case telem.StrideReduction:
		i.stride = r.Factor
	case telem.LimitReduction:
		i.aggregation, i.pointLimit = r.Aggregation, r.PointLimit
	}
	i.groups = i.groupArr[:0]
	i.time.keys, i.time.series = i.timeKeyArr[:0], i.timeSeriesArr[:0]
	i.SetBounds(cfg.Bounds)
	return i
}

const AutoSpan telem.TimeSpan = -1

// SetBounds sets the iterator's bounds and empties its frame, so Valid returns false
// until a Next or Prev reads data. Next and Prev read from the view, which SetBounds
// puts at the end of the bounds. Inverted bounds give an empty range at their end.
func (i *Iterator) SetBounds(tr telem.TimeRange) {
	tr.Start = min(tr.Start, tr.End)
	i.bounds, i.seek = tr, tr.End
	i.groupSize, i.groups = 0, i.groups[:0]
	i.internal.SetBounds(tr)
	i.seekReset(i.bounds.End)
}

func (i *Iterator) Bounds() telem.TimeRange { return i.bounds }

// MoveTo empties the frame and moves the view to the empty range at ts without reading,
// so that Continue reads forward from ts. Unlike a seek, MoveTo keeps the error that
// stopped the iterator.
func (i *Iterator) MoveTo(ctx context.Context, ts telem.TimeStamp) {
	i.reset(ts.SpanRange(0))
	i.place(ctx, ts)
}

// place moves the cursor to the domain at or before ts, or else to the first domain
// after ts.
func (i *Iterator) place(ctx context.Context, ts telem.TimeStamp) {
	if !i.internal.SeekLE(ctx, ts) {
		i.internal.SeekGE(ctx, ts)
	}
}

// Continue replaces the frame with the data between the end of the view and end, and
// extends the view to end. It splits one read into consecutive chunks.
func (i *Iterator) Continue(ctx context.Context, end telem.TimeStamp) bool {
	// The end of a chunk can come from a later state than the one the cursor steps in,
	// so the cursor finds its place again in the newest state.
	if i.internal.stale() {
		i.place(ctx, i.view.End)
	}
	start := i.view.Start
	ok := i.Next(ctx, i.view.End.Span(end))
	i.view.Start = start
	return ok
}

// EndAfter returns the end of the time range that starts at the end of the view and
// holds the next n samples of the channel. See index.Domain.EndAfter. A failed lookup
// returns an error of the channel.
func (i *Iterator) EndAfter(ctx context.Context, n int64) (telem.TimeStamp, error) {
	end, err := i.index().EndAfter(ctx, i.view.End, n)
	return end, channel.Wrap(i.Channel.Key, err)
}

// Value returns the series of the last read. Later calls do not change the frame.
func (i *Iterator) Value() channel.Frame { return i.frame() }

// Time returns the stamps of the series of Value when the iterator is timed: for each
// series, a series of the same alignment bounds and multiple under the key of its
// clock, reduced as the series is. A reduced point takes the stamp of the samples of
// the clock in its group within the bounds, cut at the last seek, even when the series
// holds only part of the group. The frame stays valid until the next seek, MoveTo,
// SetBounds, or read.
func (i *Iterator) Time() channel.Frame { return i.time.frame() }

func (i *Iterator) View() telem.TimeRange { return i.view }

// SeekFirst moves the view to the start of the first domain that holds a sample in the
// bounds. With no sample in the bounds, it returns false and moves the view to the
// start of the first domain in the bounds, or to the start of the bounds when they hold
// no domain. A failed lookup of the index stops the iterator with its error.
func (i *Iterator) SeekFirst(ctx context.Context) bool {
	if i.closed {
		i.err = ErrIteratorClosed
		return false
	}
	ok, err := i.seekForward(ctx, i.bounds)
	if !ok {
		i.internal.SeekFirst(ctx)
	}
	i.seekView(i.bounds.Start)
	i.seek, i.err = i.bounds.Start, err
	return ok
}

// SeekLast moves the view to the end of the last domain that holds a sample in the
// bounds. With no sample in the bounds, it returns false and moves the view to the end
// of the last domain in the bounds, or to the end of the bounds when they hold no
// domain. A failed lookup of the index stops the iterator with its error.
func (i *Iterator) SeekLast(ctx context.Context) bool {
	if i.closed {
		i.err = ErrIteratorClosed
		return false
	}
	ok, err := i.seekBackward(ctx, i.bounds)
	if !ok {
		i.internal.SeekLast(ctx)
	}
	i.seekView(i.bounds.End)
	i.seek, i.err = i.bounds.End, err
	return ok
}

// SeekLE moves the view to ts, or to the end of the last domain before ts. With no
// sample in the bounds at or before ts, it returns false and moves the view to ts, or
// to the start of the first domain after ts, from which a Next reads. A failed lookup
// of the index stops the iterator with its error.
func (i *Iterator) SeekLE(ctx context.Context, ts telem.TimeStamp) bool {
	if i.closed {
		i.err = ErrIteratorClosed
		return false
	}
	ok, err := i.seekBackward(ctx, i.bounds.Start.Range(min(ts, i.bounds.End-1)+1))
	if !ok {
		i.internal.SeekGE(ctx, max(ts, i.bounds.Start))
	}
	i.seekView(ts)
	i.seek, i.err = ts, err
	return ok
}

// SeekGE moves the view to ts, or to the start of the first domain after ts. With no
// sample in the bounds at or after ts, it returns false and moves the view to ts, or to
// the end of the last domain before ts, from which a Prev reads. A failed lookup of the
// index stops the iterator with its error.
func (i *Iterator) SeekGE(ctx context.Context, ts telem.TimeStamp) bool {
	if i.closed {
		i.err = ErrIteratorClosed
		return false
	}
	ok, err := i.seekForward(ctx, max(ts, i.bounds.Start).Range(i.bounds.End))
	if !ok {
		i.internal.SeekLE(ctx, min(ts, i.bounds.End-1))
	}
	i.seekView(ts)
	i.seek, i.err = ts, err
	return ok
}

// clearFailure lets a new seek retry after a failed move of the cursor.
func (i *Iterator) clearFailure() {
	if i.internal.Error() != nil {
		i.internal.SetBounds(i.bounds)
	}
}

// seekForward moves the cursor to the first domain that holds a sample in tr, and
// returns false when none does.
func (i *Iterator) seekForward(ctx context.Context, tr telem.TimeRange) (bool, error) {
	i.clearFailure()
	if tr.End <= tr.Start {
		return false, nil
	}
	for ok := i.internal.SeekGE(ctx, tr.Start); ok &&
		i.internal.TimeRange().OverlapsWith(tr); ok = i.internal.Next(ctx) {
		if found, err := i.holdsSample(ctx, tr); found || err != nil {
			return found, err
		}
	}
	return false, nil
}

// seekBackward moves the cursor to the last domain that holds a sample in tr, and
// returns false when none does.
func (i *Iterator) seekBackward(ctx context.Context, tr telem.TimeRange) (bool, error) {
	i.clearFailure()
	if tr.End <= tr.Start {
		return false, nil
	}
	for ok := i.internal.SeekLE(ctx, tr.End-1); ok &&
		i.internal.TimeRange().OverlapsWith(tr); ok = i.internal.Prev(ctx) {
		if found, err := i.holdsSample(ctx, tr); found || err != nil {
			return found, err
		}
	}
	return false, nil
}

// holdsSample returns true if the current domain holds a sample in tr and its
// ReadRange. A domain inside tr that a read takes whole needs no index lookup. When the
// domain holds one, sought keeps the positions that holdsSample looked up.
func (i *Iterator) holdsSample(ctx context.Context, tr telem.TimeRange) (bool, error) {
	domainTR := i.internal.TimeRange()
	if tr.ContainsRange(domainTR) && i.internal.ReadRange() == domainTR {
		n, err := i.sampleCount(ctx)
		return n > 0, err
	}
	cuts := i.resolver.cuts.Load()
	start, end, err := i.samples(ctx, tr)
	if err != nil || start >= end {
		return false, err
	}
	loc, _ := i.internal.Location()
	i.sought = sought{
		domain: domainTR,
		at:     tr.BoundBy(i.internal.ReadRange()),
		loc:    loc,
		start:  start,
		end:    end,
		cuts:   cuts,
	}
	return true, nil
}

// Next moves the iterator forward by span. More specifically, if the current view is
// [start, end), after Next(span) is called, the view becomes [end, end + span). After
// the view changes, the internal iterator moves forward and accumulates data until the
// entire view is contained in the iterator's frame.
func (i *Iterator) Next(ctx context.Context, span telem.TimeSpan) (ok bool) {
	if i.closed {
		i.err = ErrIteratorClosed
		return false
	}
	ctx, spn := i.T.Bench(ctx, "Next")
	defer func() {
		ok = i.Valid()
		spn.End()
	}()
	if i.atEnd() {
		i.reset(i.bounds.End.SpanRange(0))
		// The cursor can lie on a domain before the view, from which a Prev would not
		// reach the domains after it.
		i.place(ctx, i.bounds.End-1)
		return ok
	}
	// A step past either end, a seek that finds no domain, or SetBounds leaves the
	// cursor not valid, so the read places it at the view first, as MoveTo does.
	if !i.internal.Valid() {
		i.place(ctx, i.view.End)
	}

	if span == AutoSpan {
		return i.autoNext(ctx)
	}

	i.reset(i.view.End.SpanRange(span).BoundBy(i.bounds))

	if i.view.Span().IsZero() || i.view.End.BeforeEq(i.internal.ReadRange().Start) {
		return ok
	}

	// A domain that ends after the view can hold samples the next span needs, so the
	// iterator stays on it.
	i.accumulate(ctx)
	for i.err == nil &&
		i.internal.ReadRange().End.Before(i.view.End) &&
		i.internal.Next(ctx) &&
		i.internal.ReadRange().Start.Before(i.view.End) {
		i.accumulate(ctx)
	}
	return ok
}

// autoNext reads chunks forward from the current view end until one holds data. A
// downsampled chunk can keep no samples, so an empty chunk does not end the read.
func (i *Iterator) autoNext(ctx context.Context) bool {
	for {
		if more := i.nextChunk(ctx); !more || i.partiallySatisfied() {
			return i.partiallySatisfied()
		}
	}
}

// nextChunk reads about AutoChunkSize samples, or points under a limit, forward from
// the current view end. Each domain resolves the chunk to a pair of sample positions,
// and both the samples read and the time range reported come from that pair, so the two
// cannot disagree. nextChunk returns true if samples can follow the chunk.
func (i *Iterator) nextChunk(ctx context.Context) bool {
	// The chunk provisionally covers everything left in bounds. The sample that closes
	// it replaces the end once the read reaches it.
	i.reset(i.view.End.Range(i.bounds.End))
	var (
		nRemaining = i.AutoChunkSize
		end        = i.view.Start
		closed     bool
		more       bool
	)
	for {
		readTR := i.internal.ReadRange()
		if readTR.IsZero() || !readTR.OverlapsWith(i.view) {
			if !i.internal.Next(ctx) {
				break
			}
			continue
		}
		// limit is the sample after the last one this domain can give the chunk.
		startSample, limit, err := i.sliceDomain(ctx)
		if err != nil {
			i.err = err
			return false
		}
		endSample, err := i.chunkEnd(ctx, startSample, limit, nRemaining)
		if err != nil {
			i.err = err
			return false
		}
		end = readTR.End
		var edge telem.TimeStamp
		if endSample < limit {
			edge, endSample, err = i.alignEnd(ctx, startSample, endSample, limit)
			if err != nil {
				i.err = err
				return false
			}
		}
		if closed = endSample < limit; closed {
			// On a clock in order, the edge lies inside the view, and past its start
			// unless the chunk is full. On a clock that falls it may not, and the next
			// chunk would read samples twice, skip them, or never move.
			at := i.view.BoundBy(readTR)
			if endSample < startSample || edge < at.Start || edge >= at.End ||
				(edge == at.Start && nRemaining > 0) {
				i.err = i.unordered()
				return false
			}
			end = edge
			i.view.End = end
		}
		used, err := i.read(ctx, startSample, endSample)
		if err != nil && !errors.Is(err, io.EOF) {
			i.err = err
			return false
		}
		nRemaining -= used
		// A full chunk reads on into the next domain only to complete a cut group.
		more = closed || nRemaining <= 0
		if closed || (more && i.tail == nil) || !i.internal.Next(ctx) {
			break
		}
	}
	i.view.End = min(end, i.bounds.End)
	return more && !i.atEnd()
}

// autoPrev mirrors autoNext, reading chunks backward from the current view start.
func (i *Iterator) autoPrev(ctx context.Context) bool {
	for {
		if more := i.prevChunk(ctx); !more || i.partiallySatisfied() {
			return i.partiallySatisfied()
		}
	}
}

// prevChunk reads about AutoChunkSize samples, or points under a limit, backward from
// the current view start. It mirrors nextChunk: the chunk resolves to sample positions
// first, and its time range follows from them.
func (i *Iterator) prevChunk(ctx context.Context) bool {
	i.reset(i.bounds.Start.Range(i.view.Start))
	var (
		nRemaining = i.AutoChunkSize
		start      = i.view.End
		closed     bool
		more       bool
	)
	for {
		readTR := i.internal.ReadRange()
		if readTR.IsZero() || !readTR.OverlapsWith(i.view) {
			if !i.internal.Prev(ctx) {
				break
			}
			continue
		}
		// first is the earliest sample of this domain the chunk can reach.
		first, endSample, err := i.sliceDomain(ctx)
		if err != nil {
			i.err = err
			return false
		}
		startSample, err := i.chunkStart(ctx, first, endSample, nRemaining)
		if err != nil {
			i.err = err
			return false
		}
		start = readTR.Start
		var edge telem.TimeStamp
		if startSample > first {
			edge, startSample, err = i.alignStart(ctx, first, startSample, endSample)
			if err != nil {
				i.err = err
				return false
			}
		}
		if closed = startSample > first; closed {
			// On a clock in order, the edge lies inside the view, and before its end
			// unless the chunk is full. On a clock that falls it may not, and the next
			// chunk would read samples twice, skip them, or never move.
			at := i.view.BoundBy(readTR)
			if startSample > endSample || edge <= at.Start || edge > at.End ||
				(edge == at.End && nRemaining > 0) {
				i.err = i.unordered()
				return false
			}
			start = edge
			i.view.Start = start
		}
		used, err := i.read(ctx, startSample, endSample)
		if err != nil && !errors.Is(err, io.EOF) {
			i.err = err
			return false
		}
		nRemaining -= used
		more = closed || nRemaining <= 0
		if closed || (more && i.head == nil) || !i.internal.Prev(ctx) {
			break
		}
	}
	i.view.Start = max(start, i.bounds.Start)
	return more && !i.atStart()
}

// chunkEnd returns the sample after the last one a forward chunk reads from a domain,
// given the chunk's first sample and the domain's limit.
func (i *Iterator) chunkEnd(
	ctx context.Context,
	start, limit, nRemaining int64,
) (int64, error) {
	if i.groupSize <= 1 {
		return min(start+max(nRemaining, 0), limit), nil
	}
	if nRemaining > 0 {
		return i.groupEnd(ctx, start, limit, nRemaining)
	}
	return i.cutGroupEnd(ctx, start, limit)
}

// chunkStart returns the first sample a backward chunk reads from a domain, given the
// domain's first reachable sample and the chunk's end.
func (i *Iterator) chunkStart(
	ctx context.Context,
	first, end, nRemaining int64,
) (int64, error) {
	if i.groupSize <= 1 {
		return max(end-max(nRemaining, 0), first), nil
	}
	if nRemaining > 0 {
		return i.groupStart(ctx, first, end, nRemaining)
	}
	return i.cutGroupStart(ctx, first, end)
}

// alignEnd returns the exclusive end of a forward chunk of the samples [start, end) of
// the current domain, and the position the chunk closes at. A chunk never splits a run
// of equal timestamps or, under a limit, a group, so it can close past end. It never
// closes past limit.
func (i *Iterator) alignEnd(
	ctx context.Context,
	start, end, limit int64,
) (telem.TimeStamp, int64, error) {
	for {
		stamp, err := i.stampSample(ctx, end)
		if err != nil {
			return 0, 0, err
		}
		if end == start {
			return stamp, end, nil
		}
		runStart, err := i.position(ctx, stamp)
		if err != nil {
			return 0, 0, err
		}
		if runStart == end {
			return stamp, end, nil
		}
		next, err := i.position(ctx, stamp+1)
		if err != nil {
			return 0, 0, err
		}
		if i.groupSize <= 1 {
			return stamp + 1, next, nil
		}
		// On a clock in order, the samples at stamp end past end. On a clock that falls
		// they may not, and the loop would never end.
		if next <= end {
			return 0, 0, i.unordered()
		}
		end = next
		ceil := i.groupCeil(start, end)
		if ceil == end || ceil >= limit {
			return stamp + 1, min(ceil, limit), nil
		}
		end = ceil
	}
}

// alignStart returns the start of a backward chunk that opens at the sample at start of
// the samples [first, end) of the current domain, and the position the chunk opens at.
// A chunk never splits a run of equal timestamps or, under a limit, a group, so it can
// open before start. It never opens before first. When start is end, the chunk reads
// nothing of the domain and opens after its last sample.
func (i *Iterator) alignStart(
	ctx context.Context,
	first, start, end int64,
) (telem.TimeStamp, int64, error) {
	if start == end {
		stamp, err := i.stampSample(ctx, end-1)
		if err != nil {
			return 0, 0, err
		}
		return stamp + 1, end, nil
	}
	for {
		stamp, err := i.stampSample(ctx, start)
		if err != nil {
			return 0, 0, err
		}
		next, err := i.position(ctx, stamp)
		if err != nil {
			return 0, 0, err
		}
		if i.groupSize <= 1 {
			return stamp, next, nil
		}
		// On a clock in order, the samples at stamp start at or before start. On a
		// clock that falls they may not, and the loop would never end.
		if next > start {
			return 0, 0, i.unordered()
		}
		start = next
		floor := i.groupFloor(first, start)
		if floor == start || floor <= first {
			return stamp, max(floor, first), nil
		}
		start = floor
	}
}

// groupCeil returns the first group boundary at or after the sample at end, where the
// loaded segments hold the samples from start. A segment end counts as a boundary.
func (i *Iterator) groupCeil(start, end int64) int64 {
	size := int64(i.groupSize)
	for _, seg := range i.segments {
		if segEnd := start + seg.Len; end < segEnd {
			pos := int64(seg.Alignment.AddSamples(uint32(end - start)).SampleIndex())
			if rem := pos % size; rem != 0 {
				return min(end+size-rem, segEnd)
			}
			return end
		}
		start += seg.Len
	}
	return end
}

// groupFloor returns the start of the group that holds the sample at start, where the
// loaded segments hold the samples from first. A segment start counts as a boundary.
func (i *Iterator) groupFloor(first, start int64) int64 {
	size := int64(i.groupSize)
	for _, seg := range i.segments {
		if start < first+seg.Len {
			pos := int64(seg.Alignment.AddSamples(uint32(start - first)).SampleIndex())
			return max(start-pos%size, first)
		}
		first += seg.Len
	}
	return start
}

// sample returns the sample of the clock at position n of the current domain, or false
// on the old layout, whose domains do not name the samples of their clock.
func (i *Iterator) sample(n int64) (index.Sample, bool) {
	if i.internal.Clock() == 0 {
		return index.Sample{}, false
	}
	first := index.Sample{
		Alignment: i.internal.Alignment(),
		Near:      i.internal.First(),
	}
	return first.Add(n), true
}

// position returns the position in the current domain of the first sample at or after
// ts.
func (i *Iterator) position(ctx context.Context, ts telem.TimeStamp) (int64, error) {
	s, ok := i.sample(0)
	if !ok {
		approx, err := i.distance(
			ctx,
			i.internal.TimeRange().Start.Range(ts),
			index.MustBeContinuous,
		)
		return pickSampleOffset(approx), err
	}
	if ts <= i.internal.First() {
		return 0, nil
	}
	total, err := i.sampleCount(ctx)
	if err != nil {
		return 0, err
	}
	n, err := i.Cache.CountTo(ctx, i.index(), s, ts)
	// The stamps of a converted clock can fall, so the first sample at or after ts can
	// lie past the domain.
	return min(n, total), err
}

// sampleCount returns the number of samples in the current domain.
func (i *Iterator) sampleCount(ctx context.Context) (int64, error) {
	return i.resolver.domainSampleCount(ctx, &i.internal.Cursor, i.internal.loaded)
}

// stampSample returns the timestamp of the sample at position n in the current domain.
func (i *Iterator) stampSample(
	ctx context.Context,
	n int64,
) (telem.TimeStamp, error) {
	if s, ok := i.sample(n); ok {
		return i.Cache.StampOf(ctx, i.index(), s)
	}
	approx, err := i.stamp(
		ctx,
		i.internal.TimeRange().Start,
		n,
		index.AllowDiscontinuous,
	)
	return approx.Upper, err
}

// distance returns the distance of tr in the index of the clock of the current domain,
// as the move that loaded the domain found the index: through the cache while no delete
// changed the index since then, and else from the version of the index that the first
// such delete kept. Only the old layout deletes under a read, and there the index of
// the clock is idx, the index of the snapshot of the move.
func (i *Iterator) distance(
	ctx context.Context,
	tr telem.TimeRange,
	continuous bool,
) (index.DistanceApproximation, error) {
	if i.internal.torn {
		return index.DistanceApproximation{}, i.deleted()
	}
	idx := i.index()
	approx, stale, err := i.Cache.Distance(
		ctx,
		idx,
		i.internal.snap,
		tr,
		continuous,
	)
	if !stale {
		return approx, err
	}
	v, err := idx.Version(i.internal.snap)
	if err != nil {
		return index.DistanceApproximation{}, channel.Wrap(idx.Channel.Key, err)
	}
	approx, err = v.Distance(ctx, tr, continuous)
	return approx, channel.Wrap(idx.Channel.Key, err)
}

// stamp returns the stamp at offset samples from ref in the index as the move that
// loaded the current domain found the index, as distance does.
func (i *Iterator) stamp(
	ctx context.Context,
	ref telem.TimeStamp,
	offset int64,
	continuous bool,
) (index.TimeStampApproximation, error) {
	if i.internal.torn {
		return index.TimeStampApproximation{}, i.deleted()
	}
	idx := i.index()
	approx, stale, err := i.Cache.Stamp(
		ctx,
		idx,
		i.internal.snap,
		ref,
		offset,
		continuous,
	)
	if !stale {
		return approx, err
	}
	v, err := idx.Version(i.internal.snap)
	if err != nil {
		return index.TimeStampApproximation{}, channel.Wrap(idx.Channel.Key, err)
	}
	approx, err = v.Stamp(ctx, ref, offset, continuous)
	return approx, channel.Wrap(idx.Channel.Key, err)
}

// appendSegments appends the index segments of samples [start, end) of the current
// domain to dst, from the index as the move that loaded the domain found it, as
// distance does.
func (i *Iterator) appendSegments(
	ctx context.Context,
	dst []index.Segment,
	start, end int64,
) ([]index.Segment, error) {
	if s, ok := i.sample(start); ok {
		return i.Cache.AppendSegmentsFrom(ctx, i.index(), dst, s, end-start)
	}
	if i.internal.torn {
		return dst, i.deleted()
	}
	idx, ts := i.index(), i.internal.TimeRange().Start
	dst, stale, err := i.Cache.AppendSegments(
		ctx,
		idx,
		i.internal.snap,
		dst,
		ts,
		start,
		end,
	)
	if !stale {
		return dst, err
	}
	v, err := idx.Version(i.internal.snap)
	if err != nil {
		return dst, channel.Wrap(idx.Channel.Key, err)
	}
	dst, err = v.AppendSegments(ctx, dst, ts, start, end)
	return dst, channel.Wrap(idx.Channel.Key, err)
}

// deleted returns the error of a read that deletes raced on each try of a move, or of
// the lookup of its group size.
func (i *Iterator) deleted() error {
	return channel.Wrap(i.idx.Channel.Key, domain.ErrDeletedDuringRead)
}

// Prev moves the iterator backward by span. More specifically, if the current view is
// [start, end), after Next(span) is called, the view becomes [start - span, start).
// After the view changes, the internal iterator moves backward and accumulates data
// until the entire view is contained in the iterator's frame.
func (i *Iterator) Prev(ctx context.Context, span telem.TimeSpan) (ok bool) {
	if i.closed {
		i.err = ErrIteratorClosed
		return false
	}
	ctx, spn := i.T.Bench(ctx, "Prev")
	defer func() { ok = i.Valid(); spn.End() }()

	if i.atStart() {
		i.reset(i.bounds.Start.SpanRange(0))
		// The cursor can lie on a domain after the view, from which a Next would not
		// reach the domains before it.
		i.place(ctx, i.bounds.Start)
		return ok
	}
	// A Prev reads only before view.Start, so it places the cursor just before it.
	if !i.internal.Valid() {
		i.place(ctx, i.view.Start-1)
	}

	if span == AutoSpan {
		return i.autoPrev(ctx)
	}

	i.reset(i.view.Start.SpanRange(-1 * span).BoundBy(i.bounds))

	if i.view.Span().IsZero() || i.view.Start.AfterEq(i.internal.ReadRange().End) {
		return ok
	}

	// A domain that starts before the view can hold samples the next span needs, so the
	// iterator stays on it.
	i.accumulate(ctx)
	for i.err == nil &&
		i.internal.ReadRange().Start.After(i.view.Start) &&
		i.internal.Prev(ctx) &&
		i.internal.ReadRange().End.After(i.view.Start) {
		i.accumulate(ctx)
	}
	return ok
}

// Error returns the error that caused the iterator to stop moving. If the iterator is
// still moving, Error returns nil.
func (i *Iterator) Error() error {
	wrap := channel.NewErrorWrapper(i.Channel)
	return wrap(i.failure())
}

func (i *Iterator) failure() error {
	if i.err != nil || i.closed {
		return i.err
	}
	return i.internal.Error()
}

// Reads returns the Reads that opened the iterator, and nil for an iterator that a DB
// of the old layout opened.
func (i *Iterator) Reads() *Reads { return i.reads }

// Valid checks if an iterator has accumulated no errors and has at least one series in
// its current frame.
func (i *Iterator) Valid() bool { return i.partiallySatisfied() && i.failure() == nil }

// Close closes the iterator and releases any resources it holds. It returns the error
// that stopped the iterator, unless a seek or SetBounds has cleared it since. Closing
// a closed iterator returns nil. As with all other iterator methods, Close is not safe
// to call concurrently with any other database method.
//
// After close is called, the iterator should no longer be used.
func (i *Iterator) Close() error {
	if i.closed {
		return nil
	}
	i.closed = true
	wrap := channel.NewErrorWrapper(i.Channel)
	return wrap(errors.Combine(i.err, i.internal.Close()))
}

// accumulate reads the samples of the current domain that lie in the view into the
// frame.
func (i *Iterator) accumulate(ctx context.Context) {
	if tr := i.internal.ReadRange(); tr.IsZero() || !tr.OverlapsWith(i.view) {
		return
	}
	start, end, err := i.sliceDomain(ctx)
	if err != nil {
		i.err = err
		return
	}
	if _, err = i.read(ctx, start, end); err != nil && !errors.Is(err, io.EOF) {
		i.err = err
	}
}

// loadSegments loads the index segments of samples [start, end) of the current domain
// into i.segments.
func (i *Iterator) loadSegments(ctx context.Context, start, end int64) (err error) {
	if i.Channel.IsIndex {
		// An index channel timestamps itself, so the domain it reads is its segment.
		i.segments = append(i.segments[:0], index.Segment{
			TimeRange: i.internal.TimeRange(),
			Alignment: i.internal.Alignment().AddSamples(uint32(start)),
			Len:       end - start,
		})
		return nil
	}
	i.segments, err = i.appendSegments(ctx, i.segments[:0], start, end)
	return err
}

// read reads samples [start, end) of the current domain into the frame in time order.
// The samples become one series per index domain that holds their timestamps, so each
// series carries the alignment of its own index samples. read returns how much of
// AutoChunkSize the read used: points when the read is reduced, and source samples
// otherwise.
func (i *Iterator) read(
	ctx context.Context,
	start, end int64,
) (used int64, err error) {
	if start == end {
		return 0, nil
	}
	if err = i.loadSegments(ctx, start, end); err != nil {
		return 0, err
	}
	tr := i.internal.ReadRange().BoundBy(i.view)
	r, err := i.internal.OpenReader(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	// The frame holds either earlier domains or later ones, so a read that does not
	// follow the frame goes in front of it, last segment first.
	if len(i.series) == 0 ||
		i.series[len(i.series)-1].TimeRange.End.BeforeEq(tr.Start) {
		for _, seg := range i.segments {
			res, err := i.readSegment(ctx, r, seg, start, tr)
			if err != nil {
				return 0, err
			}
			joined := i.Timed && i.joins(res)
			used += i.consumed(i.append(i.Channel.Key, res), res.srcLen)
			if err = i.addTime(ctx, seg, tr, joined, false); err != nil {
				return 0, err
			}
			start += seg.Len
		}
		return used, nil
	}
	for _, seg := range slices.Backward(i.segments) {
		end -= seg.Len
		res, err := i.readSegment(ctx, r, seg, end, tr)
		if err != nil {
			return 0, err
		}
		joined := i.Timed && i.joinsFront(res)
		used += i.consumed(i.prepend(i.Channel.Key, res), res.srcLen)
		if err = i.addTime(ctx, seg, tr, joined, true); err != nil {
			return 0, err
		}
	}
	return used, nil
}

// addTime adds the stamps of seg within tr to the time track when the iterator is
// timed, in front of it when front is set. When joined is set, the series of seg joined
// a group of the track, so its stamps go in without that group.
func (i *Iterator) addTime(
	ctx context.Context,
	seg index.Segment,
	tr telem.TimeRange,
	joined, front bool,
) error {
	if !i.Timed {
		return nil
	}
	res, err := i.readTime(ctx, seg, tr)
	if err != nil {
		return err
	}
	if joined {
		res.series = i.dropGroup(res.series, front)
	}
	// The stamps of a cut group are whole in each read, so the time track never merges
	// two parts of one. Two series of data that do not join each keep their stamps.
	res.head, res.tail = nil, nil
	if front {
		i.time.prepend(res.series.Clock, res)
	} else {
		i.time.append(res.series.Clock, res)
	}
	return nil
}

// segmentRead is the result of reading one index segment.
type segmentRead struct {
	series telem.Series
	// srcLen is the number of source samples read.
	srcLen int64
	// head and tail summarize the first and last groups of a reduced read when the
	// segment holds only part of them.
	head, tail *telem.Group
}

// joins reports whether append merges the first group of res into the frame's last
// series, because each holds part of it.
func (t *track) joins(res segmentRead) bool {
	return res.series.Len() > 0 && t.tail != nil && res.head != nil &&
		t.tail.Start() == res.head.Start() &&
		sameSource(t.series[len(t.series)-1], res.series.Clock, res.series.DataType)
}

// joinsFront mirrors joins for prepend and the frame's first series.
func (t *track) joinsFront(res segmentRead) bool {
	return res.series.Len() > 0 && t.head != nil && res.tail != nil &&
		res.tail.Start() == t.head.Start() &&
		sameSource(t.series[0], res.series.Clock, res.series.DataType)
}

// sameSource reports whether s can share a reduction group with samples of dataType on
// clock.
func sameSource(s telem.Series, clock uint32, dataType telem.DataType) bool {
	return s.Clock == clock && s.DataType == dataType
}

// append adds res to the end of the frame under key and returns the series it added.
// When the frame's last series and res hold parts of the same group, the last series
// takes the merged group and res drops its part.
func (t *track) append(key channel.Key, res segmentRead) telem.Series {
	s := res.series
	if s.Len() == 0 {
		return s
	}
	if t.joins(res) {
		n := len(t.series) - 1
		last, rest, merged := t.series[n].AbsorbNext(s, *t.tail, *res.head)
		t.series[n] = last
		if s = rest; s.Len() == 0 && res.tail != nil {
			res.tail = &merged
		}
	}
	if s.Len() > 0 {
		if len(t.series) == 0 {
			t.head = res.head
		}
		t.keys, t.series = append(t.keys, key), append(t.series, s)
	}
	t.tail = res.tail
	return s
}

// prepend mirrors append for a read that goes in front of the frame. The frame's first
// series takes the merged group.
func (t *track) prepend(key channel.Key, res segmentRead) telem.Series {
	s := res.series
	if s.Len() == 0 {
		return s
	}
	if t.joinsFront(res) {
		first, rest, merged := t.series[0].AbsorbPrev(s, *res.tail, *t.head)
		t.series[0] = first
		if s = rest; s.Len() == 0 && res.head != nil {
			res.head = &merged
		}
	}
	if s.Len() > 0 {
		t.keys, t.series = slices.Insert(t.keys, 0, key), slices.Insert(t.series, 0, s)
	}
	t.head = res.head
	return s
}

// truncate empties t and keeps its storage.
func (t *track) truncate() {
	clear(t.series)
	*t = track{keys: t.keys[:0], series: t.series[:0]}
}

// readSegment reads the samples of seg, the first of which is sample start of the
// current domain. tr is the time range of the whole read. A strided read keeps the
// samples whose alignment is a multiple of the stride, so every channel that shares an
// index keeps the same samples.
func (i *Iterator) readSegment(
	ctx context.Context,
	r domain.RangeReader,
	seg index.Segment,
	start int64,
	tr telem.TimeRange,
) (segmentRead, error) {
	offset, err := i.resolver.byteOffset(
		ctx,
		&i.internal.Cursor,
		i.internal.loaded,
		start,
	)
	if err != nil {
		return segmentRead{}, err
	}
	endOffset, err := i.resolver.byteOffset(
		ctx,
		&i.internal.Cursor,
		i.internal.loaded,
		start+seg.Len,
	)
	if err != nil {
		return segmentRead{}, err
	}
	return i.readSamples(r, telem.Series{
		DataType:  i.dataType(),
		TimeRange: tr.BoundBy(seg.TimeRange),
		Alignment: seg.Alignment,
		Clock:     i.clock(),
	}, offset, endOffset-offset)
}

// readTime reads the stamps of seg from the clock of the current range by their offset
// in its domain, reduced as readSegment reduces the samples of seg. It reads the clock
// as the move that loaded the current domain found it, as distance does. A reduced read
// takes each group that seg holds in part whole, as far as the domains of the clock and
// the window of tr hold it, so every channel of the clock reads the same stamps for a
// group. A commit can extend the domain after seg loads.
func (i *Iterator) readTime(
	ctx context.Context,
	seg index.Segment,
	tr telem.TimeRange,
) (segmentRead, error) {
	if i.internal.torn {
		return segmentRead{}, i.deleted()
	}
	idx := i.index()
	key := stampsKey{
		clock:     idx.Channel.Key,
		deletes:   i.internal.snap,
		seg:       seg,
		groupSize: i.groupSize,
	}
	if res, ok := i.Stamps.get(key); ok {
		res.series.TimeRange = tr.BoundBy(seg.TimeRange)
		return res, nil
	}
	// A delete can race the live read, so the count is checked after it.
	res, err := i.readStamps(ctx, idx, seg, tr)
	if idx.Deletes() != i.internal.snap {
		v, vErr := idx.Version(i.internal.snap)
		if vErr != nil {
			return segmentRead{}, channel.Wrap(idx.Channel.Key, vErr)
		}
		res, err = i.readStamps(ctx, v, seg, tr)
	}
	if err != nil {
		return segmentRead{}, channel.Wrap(idx.Channel.Key, err)
	}
	i.Stamps.put(key, res)
	return res, nil
}

// readStamps reads the stamps of seg from idx for readTime.
func (i *Iterator) readStamps(
	ctx context.Context,
	idx *index.Domain,
	seg index.Segment,
	tr telem.TimeRange,
) (res segmentRead, err error) {
	series := telem.Series{
		DataType:  telem.TimestampT,
		TimeRange: tr.BoundBy(seg.TimeRange),
		Alignment: seg.Alignment,
		Clock:     idx.Channel.Key,
	}
	cursor := idx.DB.OpenCursor(domain.IterRange(seg.TimeRange))
	defer func() { err = errors.Combine(err, cursor.Close()) }()
	// A delete and a write after the move can cut, remove, or replace the domain of seg
	// in a live idx. readTime then reads the version of idx at the count of the move.
	noStamps := func() error {
		return errors.Newf("has no stamps for the samples in %s", series.TimeRange)
	}
	if !cursor.SeekFirst(ctx) ||
		cursor.TimeRange().Start != seg.TimeRange.Start ||
		!cursor.TimeRange().ContainsRange(seg.TimeRange) {
		// The Close of cursor reports a failed move.
		if cursor.Error() != nil {
			return segmentRead{}, nil
		}
		return segmentRead{}, noStamps()
	}
	offset := int64(seg.Alignment.SampleIndex() - cursor.Alignment().SampleIndex())
	density := series.DataType.Density()
	size := density.SampleCount(cursor.Size())
	if size < offset+seg.Len {
		return segmentRead{}, noStamps()
	}
	r, err := cursor.OpenReader(ctx)
	if err != nil {
		return segmentRead{}, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	start, end := offset, offset+seg.Len
	window := i.window(tr)
	if i.groupSize > 1 {
		if start, end, err = i.wholeGroups(r, seg, offset, size, window); err != nil {
			return segmentRead{}, err
		}
		series.Alignment = cursor.Alignment().AddSamples(uint32(start))
	}
	res, err = i.readSamples(r, series, density.Size(start), density.Size(end-start))
	if err != nil {
		return segmentRead{}, err
	}
	first, last := start == 0, end == size
	return i.joinEdges(ctx, idx, res, cursor.TimeRange(), first, last, window)
}

// joinEdges completes the first group of res from the domains of the clock before
// bounds when res starts at bounds, and the last group from the domains after bounds
// when res ends at bounds.
func (i *Iterator) joinEdges(
	ctx context.Context,
	idx *index.Domain,
	res segmentRead,
	bounds telem.TimeRange,
	first, last bool,
	window telem.TimeRange,
) (_ segmentRead, err error) {
	if first && res.head != nil {
		if res, err = i.joinBefore(ctx, idx, res, bounds.Start, window); err != nil {
			return res, err
		}
	}
	if last && res.tail != nil {
		return i.joinAfter(ctx, idx, res, bounds.End, window)
	}
	return res, nil
}

// window returns the time range of the clock's stamps that a reduced point of a read of
// tr stands for: the bounds, cut at the last seek on the side of tr. A seek cuts a
// group in every channel.
func (i *Iterator) window(tr telem.TimeRange) telem.TimeRange {
	w := i.bounds
	if i.seek <= tr.Start {
		w.Start = max(w.Start, i.seek)
	} else if i.seek >= tr.End {
		w.End = min(w.End, i.seek)
	}
	return w
}

// wholeGroups returns the slice [start, end) of the clock domain that r reads, of size
// stamps, that holds the whole first and last groups of seg, the stamps [offset,
// offset+seg.Len) of the domain. The slice holds only the stamps in window.
func (i *Iterator) wholeGroups(
	r io.ReaderAt,
	seg index.Segment,
	offset, size int64,
	window telem.TimeRange,
) (start, end int64, err error) {
	var (
		groupSize = int64(i.groupSize)
		first     = int64(seg.Alignment.SampleIndex())
		last      = first + seg.Len - 1
	)
	start = max(offset-first%groupSize, 0)
	end = min(offset+seg.Len+groupSize-1-last%groupSize, size)
	if start, err = searchStamps(r, start, offset, window.Start); err != nil {
		return 0, 0, err
	}
	end, err = searchStamps(r, offset+seg.Len, end, window.End)
	return start, end, err
}

// joinBefore adds to the first group of res the stamps of that group in the domains of
// the clock before from, as far as window holds them.
func (i *Iterator) joinBefore(
	ctx context.Context,
	idx *index.Domain,
	res segmentRead,
	from telem.TimeStamp,
	window telem.TimeRange,
) (_ segmentRead, err error) {
	cursor := idx.DB.OpenCursor(domain.IterRange(window.Start.Range(from)))
	defer func() { err = errors.Combine(err, cursor.Close()) }()
	start := res.head.Start()
	var part segmentRead
	for ok := cursor.SeekLast(ctx); ok && res.head != nil; ok = cursor.Prev() {
		at := cursor.Alignment()
		count := telem.TimestampT.Density().SampleCount(cursor.Size())
		if at.DomainIndex() != start.DomainIndex() ||
			at.AddSamples(uint32(count)) <= start {
			break
		}
		lo := max(int64(start.SampleIndex())-int64(at.SampleIndex()), 0)
		part, err = i.readPart(ctx, &cursor, res.series, lo, count, window)
		if err != nil || part.series.Len() == 0 {
			return res, err
		}
		var merged telem.Group
		res.series, _, merged = res.series.AbsorbPrev(
			part.series,
			*part.tail,
			*res.head,
		)
		if res.tail != nil && res.tail.Start() == merged.Start() {
			res.tail = &merged
		}
		res.head = nil
		if part.head != nil {
			res.head = &merged
		}
	}
	return res, nil
}

// joinAfter mirrors joinBefore for the last group of res and the domains after from.
func (i *Iterator) joinAfter(
	ctx context.Context,
	idx *index.Domain,
	res segmentRead,
	from telem.TimeStamp,
	window telem.TimeRange,
) (_ segmentRead, err error) {
	cursor := idx.DB.OpenCursor(domain.IterRange(from.Range(window.End)))
	defer func() { err = errors.Combine(err, cursor.Close()) }()
	end := res.tail.Start().AddSamples(i.groupSize)
	var part segmentRead
	for ok := cursor.SeekFirst(ctx); ok && res.tail != nil; ok = cursor.Next() {
		at := cursor.Alignment()
		if at.DomainIndex() != end.DomainIndex() || at >= end {
			break
		}
		count := telem.TimestampT.Density().SampleCount(cursor.Size())
		hi := min(int64(end.SampleIndex())-int64(at.SampleIndex()), count)
		part, err = i.readPart(ctx, &cursor, res.series, 0, hi, window)
		if err != nil || part.series.Len() == 0 {
			return res, err
		}
		var merged telem.Group
		res.series, _, merged = res.series.AbsorbNext(
			part.series,
			*res.tail,
			*part.head,
		)
		res.tail = nil
		if part.tail != nil {
			res.tail = &merged
		}
	}
	return res, nil
}

// readPart reads the stamps [lo, hi) of the clock domain at cursor that lie in window,
// reduced, as a series of the clock and time range of like.
func (i *Iterator) readPart(
	ctx context.Context,
	cursor *domain.Cursor,
	like telem.Series,
	lo, hi int64,
	window telem.TimeRange,
) (_ segmentRead, err error) {
	r, err := cursor.OpenReader(ctx)
	if err != nil {
		return segmentRead{}, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	if lo, err = searchStamps(r, lo, hi, window.Start); err != nil {
		return segmentRead{}, err
	}
	if hi, err = searchStamps(r, lo, hi, window.End); err != nil {
		return segmentRead{}, err
	}
	density := telem.TimestampT.Density()
	return i.readSamples(r, telem.Series{
		DataType:  telem.TimestampT,
		TimeRange: like.TimeRange,
		Alignment: cursor.Alignment().AddSamples(uint32(lo)),
		Clock:     like.Clock,
	}, density.Size(lo), density.Size(hi-lo))
}

// searchStamps returns the position of the first stamp of r in [lo, hi) at or after ts,
// or hi when every stamp in [lo, hi) comes before ts.
func searchStamps(r io.ReaderAt, lo, hi int64, ts telem.TimeStamp) (int64, error) {
	if lo >= hi {
		return lo, nil
	}
	density := telem.TimestampT.Density()
	b := make([]byte, density)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if n, err := r.ReadAt(b, int64(density.Size(mid))); n < len(b) {
			return 0, err
		}
		if telem.TimeStamp(telem.ByteOrder.Uint64(b)) >= ts {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return lo, nil
}

// readSamples reads the slice [offset, offset+size) of r into series, reduced or
// strided as the read is.
func (i *Iterator) readSamples(
	r io.ReaderAt,
	series telem.Series,
	offset telem.Size,
	size telem.Size,
) (segmentRead, error) {
	if i.groupSize > 1 {
		if i.aggregation == telem.AggregationDecimate {
			return i.readDecimated(r, series, offset, size)
		}
		return i.readReduced(r, series, offset, size)
	}
	if factor := i.stride; factor > 1 {
		skip := (factor - series.Alignment.SampleIndex()%factor) % factor
		series.Alignment = series.Alignment.AddSamples(skip)
		series.AlignmentMultiple = factor
		var (
			srcLen int64
			err    error
		)
		if series.Data, srcLen, err = i.readStrided(
			r,
			series.DataType,
			offset,
			size,
			int64(skip),
		); err != nil {
			return segmentRead{}, err
		}
		return segmentRead{series: series, srcLen: srcLen}, nil
	}
	series.Data = make([]byte, size)
	n, err := r.ReadAt(series.Data, int64(offset))
	if err != nil && !errors.Is(err, io.EOF) {
		return segmentRead{}, err
	}
	series.Data = series.Data[:n]
	return segmentRead{series: series, srcLen: series.Len()}, nil
}

// strideBufferSize bounds the scratch buffer a strided read holds, so the buffer never
// scales with the size of the slice being read.
const strideBufferSize = 64 * telem.Kilobyte

// reduceBufferSize bounds the scratch buffer a reduced read holds, so the buffer never
// scales with the size of a group.
const reduceBufferSize = telem.Megabyte

// clockGroup is the aggregation group size of the ranges of one clock.
type clockGroup struct{ clock, size uint32 }

// resolveGroupSize sets the aggregation group size of the clock of the current range,
// which it computes over the iterator's bounds once per bounds and clock. The count
// comes from the index of the clock, so every channel on it agrees.
func (i *Iterator) resolveGroupSize(ctx context.Context) error {
	if i.pointLimit == 0 || !telem.Reducible(i.dataType()) {
		i.groupSize = 1
		return nil
	}
	clock := i.clock()
	for _, g := range i.groups {
		if g.clock == clock {
			i.groupSize = g.size
			return nil
		}
	}
	// The group size spans the bounds, so it uses the index as it is now. A delete
	// during the lookup can mix two versions, so the lookup runs again.
	idx := i.index()
	var (
		approx index.DistanceApproximation
		stale  = true
		err    error
	)
	for tries := 0; stale && tries <= maxReloads; tries++ {
		approx, stale, err = i.Cache.Distance(
			ctx,
			idx,
			idx.Deletes(),
			i.bounds,
			index.AllowDiscontinuous,
		)
	}
	if stale {
		return i.deleted()
	}
	switch {
	case errors.Is(err, index.ErrDiscontinuous):
		i.groupSize = 1
	case err != nil:
		return err
	default:
		i.groupSize = telem.GroupSize(
			pickSampleOffset(approx),
			i.pointLimit,
			i.aggregation,
		)
	}
	i.groups = append(i.groups, clockGroup{clock: clock, size: i.groupSize})
	return nil
}

// dataType returns the data type of the samples of the current range: the type that its
// segment names, or the type of the channel on a layout that names none.
func (i *Iterator) dataType() telem.DataType {
	if dt := i.internal.DataType(); dt != "" {
		return dt
	}
	return i.Channel.DataType
}

// clock returns the key of the clock of the current range: the clock that its segment
// names, or the home clock of the iterator on a layout that names none.
func (i *Iterator) clock() uint32 {
	if clock := i.internal.Clock(); clock != 0 {
		return clock
	}
	return i.idx.Channel.Key
}

// index returns the index of the clock of the current range.
func (i *Iterator) index() *index.Domain {
	if i.Index == nil {
		return i.idx
	}
	if clock := i.internal.Clock(); clock != 0 {
		return i.Index.Of(clock)
	}
	return i.idx
}

// dropGroup returns stamps, a reduced series of whole groups, without its first group,
// or without its last when last is set, because the frame already holds the stamps of
// that group.
func (i *Iterator) dropGroup(stamps telem.Series, last bool) telem.Series {
	n := int(stamps.DataType.Density().Size(i.aggregation.PointsPerGroup()))
	if last {
		stamps.Data = stamps.Data[:len(stamps.Data)-n]
		return stamps
	}
	stamps.Data = stamps.Data[n:]
	stamps.Alignment = stamps.Alignment.AddSamples(i.groupSize)
	return stamps
}

// consumed returns how much of AutoChunkSize a read used: points when the read is
// reduced, and source samples otherwise.
func (i *Iterator) consumed(series telem.Series, srcLen int64) int64 {
	if i.groupSize > 1 {
		return series.Len()
	}
	return srcLen
}

// groupEnd returns the end of a forward chunk of samples [start, limit) of the current
// domain that holds whole groups giving up to points points. The chunk holds at least
// the group of its first sample.
func (i *Iterator) groupEnd(
	ctx context.Context,
	start, limit, points int64,
) (int64, error) {
	if err := i.loadSegments(ctx, start, limit); err != nil {
		return 0, err
	}
	for _, seg := range i.segments {
		if span := i.forwardGroupSpan(seg.Alignment, points); span < seg.Len {
			return start + span, nil
		}
		start += seg.Len
		if points -= i.points(seg); points <= 0 {
			return start, nil
		}
	}
	return limit, nil
}

// groupStart mirrors groupEnd for a backward chunk of samples [first, end).
func (i *Iterator) groupStart(
	ctx context.Context,
	first, end, points int64,
) (int64, error) {
	if err := i.loadSegments(ctx, first, end); err != nil {
		return 0, err
	}
	for _, seg := range slices.Backward(i.segments) {
		upper := seg.Alignment.AddSamples(uint32(seg.Len))
		if span := i.backwardGroupSpan(upper, points); span < seg.Len {
			return end - span, nil
		}
		end -= seg.Len
		if points -= i.points(seg); points <= 0 {
			return end, nil
		}
	}
	return first, nil
}

// cutGroupEnd returns the end of the samples of the current domain from start that
// complete the frame's cut last group. It returns start when the domain does not
// continue the group.
func (i *Iterator) cutGroupEnd(ctx context.Context, start, limit int64) (int64, error) {
	if err := i.loadSegments(ctx, start, limit); err != nil || len(i.segments) == 0 {
		return start, err
	}
	seg := i.segments[0]
	if !sameSource(i.series[len(i.series)-1], i.clock(), i.dataType()) ||
		telem.GroupStart(seg.Alignment, i.groupSize) != i.tail.Start() {
		return start, nil
	}
	rest := int64(i.groupSize - seg.Alignment.SampleIndex()%i.groupSize)
	return start + min(rest, seg.Len), nil
}

// cutGroupStart mirrors cutGroupEnd for a backward chunk that ends at end, completing
// the frame's cut first group.
func (i *Iterator) cutGroupStart(ctx context.Context, first, end int64) (int64, error) {
	if err := i.loadSegments(ctx, first, end); err != nil || len(i.segments) == 0 {
		return end, err
	}
	seg := i.segments[len(i.segments)-1]
	last := seg.Alignment.AddSamples(uint32(seg.Len - 1))
	if !sameSource(i.series[0], i.clock(), i.dataType()) ||
		telem.GroupStart(last, i.groupSize) != i.head.Start() {
		return end, nil
	}
	held := int64(last.SampleIndex()-i.head.Start().SampleIndex()) + 1
	return end - min(held, seg.Len), nil
}

// points returns the number of points a reduced read of seg yields.
func (i *Iterator) points(seg index.Segment) int64 {
	var (
		size  = int64(i.groupSize)
		first = int64(seg.Alignment.SampleIndex()) % size
	)
	return (first + seg.Len + size - 1) / size * i.aggregation.PointsPerGroup()
}

// forwardGroupSpan returns the number of samples from start that covers enough whole
// groups to give up to points points. The span ends on a group boundary and covers at
// least the group that holds start.
func (i *Iterator) forwardGroupSpan(start telem.Alignment, points int64) int64 {
	var (
		size   = int64(i.groupSize)
		groups = (points + i.aggregation.PointsPerGroup() - 1) /
			i.aggregation.PointsPerGroup()
		pos = int64(start.SampleIndex())
		end = pos + groups*size
	)
	end -= end % size
	if end <= pos {
		end = pos - pos%size + size
	}
	return end - pos
}

// backwardGroupSpan mirrors forwardGroupSpan for a chunk that ends before end.
func (i *Iterator) backwardGroupSpan(end telem.Alignment, points int64) int64 {
	var (
		size   = int64(i.groupSize)
		groups = (points + i.aggregation.PointsPerGroup() - 1) /
			i.aggregation.PointsPerGroup()
		pos   = int64(end.SampleIndex())
		start = max(pos-groups*size, 0)
	)
	if rem := start % size; rem != 0 {
		start += size - rem
	}
	if start >= pos {
		start = max(pos-1, 0)
		start -= start % size
	}
	return pos - start
}

// readReduced reads the slice [offset, offset+size) of r in chunks and reduces each
// chunk into series. A chunk holds whole groups when a group fits in the read buffer,
// so only a larger group spans two chunks.
func (i *Iterator) readReduced(
	r io.ReaderAt,
	series telem.Series,
	offset telem.Size,
	size telem.Size,
) (segmentRead, error) {
	var (
		density   = series.DataType.Density()
		groupSize = int64(i.groupSize)
		src       = density.SampleCount(size)
		chunk     = density.SampleCount(reduceBufferSize)
		// next is the sample count of the next chunk.
		next = chunk
		res  = segmentRead{series: series}
	)
	if groupSize <= chunk {
		chunk -= chunk % groupSize
		// The first chunk stops at the end of the group that holds the first sample.
		next = chunk - int64(series.Alignment.SampleIndex())%groupSize
	}
	buf := make([]byte, density.Size(min(chunk, src)))
	for res.srcLen < src {
		n := min(next, src-res.srcLen)
		b := buf[:density.Size(n)]
		count, err := r.ReadAt(b, int64(offset+density.Size(res.srcLen)))
		if err != nil && !errors.Is(err, io.EOF) {
			return segmentRead{}, err
		}
		avail := density.SampleCount(telem.Size(count))
		if avail == 0 {
			break
		}
		raw := series
		raw.Data = b[:density.Size(avail)]
		raw.Alignment = series.Alignment.AddSamples(uint32(res.srcLen))
		res.extend(raw.ReduceCut(i.aggregation, i.groupSize))
		res.srcLen += avail
		if avail < n {
			break
		}
		next = chunk
	}
	return res, nil
}

// extend appends part, a chunk reduced after the chunks in res, to the series of res.
// head and tail summarize the groups part holds only part of.
func (res *segmentRead) extend(part telem.Series, head, tail *telem.Group) {
	if res.series.Len() == 0 {
		res.series, res.head, res.tail = part, head, tail
		return
	}
	if res.tail != nil && head != nil && res.tail.Start() == head.Start() {
		var merged telem.Group
		res.series, part, merged = res.series.AbsorbNext(part, *res.tail, *head)
		if res.head != nil && res.head.Start() == merged.Start() {
			res.head = &merged
		}
		if part.Len() == 0 && tail != nil {
			tail = &merged
		}
	}
	res.series.Data = append(res.series.Data, part.Data...)
	res.tail = tail
}

// readDecimated keeps the first present sample of each group in the slice [offset,
// offset+size) of r, and reads only the samples it keeps. It returns the series and the
// number of source samples the slice held.
func (i *Iterator) readDecimated(
	r io.ReaderAt,
	series telem.Series,
	offset telem.Size,
	size telem.Size,
) (segmentRead, error) {
	var (
		groupSize = int64(i.groupSize)
		first     = series.Alignment
		lead      = int64(first.SampleIndex()) % groupSize
		// skip is the position in the slice of the first group start.
		skip = (groupSize - lead) % groupSize
		head []byte
		res  segmentRead
	)
	series.Alignment = telem.GroupStart(first, i.groupSize)
	series.AlignmentMultiple = i.groupSize
	if skip > 0 {
		// A partial first group keeps its first sample, which is not a group start.
		head = make([]byte, series.DataType.Density())
		n, err := r.ReadAt(head, int64(offset))
		if err != nil && !errors.Is(err, io.EOF) {
			return segmentRead{}, err
		}
		if n < len(head) {
			return segmentRead{series: series}, nil
		}
		_, res.head, _ = telem.Series{
			DataType:  series.DataType,
			Data:      head,
			Alignment: first,
		}.ReduceCut(i.aggregation, i.groupSize)
	}
	data, srcLen, err := i.readStridedFixed(
		r,
		series.DataType.Density(),
		offset,
		size,
		skip,
		groupSize,
	)
	if err != nil {
		return segmentRead{}, err
	}
	series.Data = slices.Concat(head, data)
	if (lead+srcLen)%groupSize > 0 && series.Len() > 0 {
		// The last sample kept is the first sample of the cut last group.
		at := max(
			telem.GroupStart(first.AddSamples(uint32(srcLen-1)), i.groupSize),
			first,
		)
		density := int(series.DataType.Density())
		_, _, res.tail = telem.Series{
			DataType:  series.DataType,
			Data:      series.Data[len(series.Data)-density:],
			Alignment: at,
		}.ReduceCut(i.aggregation, i.groupSize)
	}
	res.series, res.srcLen = series, srcLen
	return res, nil
}

var errPrefixOverrunsSlice = errors.New("length prefix exceeds domain slice")

// readStrided reads every stride-th sample of the slice [offset, offset+size) in r,
// starting skip samples into the slice, and packs the kept samples into a buffer sized
// to them alone. It returns the packed data and the number of source samples the slice
// held. A slice shorter than size yields the samples that were available.
func (i *Iterator) readStrided(
	r io.ReaderAt,
	dataType telem.DataType,
	offset telem.Size,
	size telem.Size,
	skip int64,
) ([]byte, int64, error) {
	if dataType.IsVariable() {
		return i.readStridedVariable(r, offset, size, skip)
	}
	return i.readStridedFixed(
		r,
		dataType.Density(),
		offset,
		size,
		skip,
		int64(i.stride),
	)
}

// readStridedFixed is readStrided for a fixed-density data type, keeping every
// factor-th sample.
func (i *Iterator) readStridedFixed(
	r io.ReaderAt,
	density telem.Density,
	offset telem.Size,
	size telem.Size,
	skip int64,
	factor int64,
) ([]byte, int64, error) {
	var (
		srcSamples = density.SampleCount(size)
		strided    = max(srcSamples-skip, 0)
		kept       = strided/factor + min(strided%factor, 1)
		stride     = int64(density.Size(factor))
		// batch is how many kept samples a single ReadAt covers. A stride wider than
		// the buffer drops it to one, so the read skips the discarded samples instead
		// of pulling them through the buffer.
		batch = max(int64(strideBufferSize)/stride, 1)
		buf   = make([]byte, stride*(batch-1)+int64(density))
		out   = make([]byte, 0, density.Size(kept))
	)
	for read := int64(0); read < kept; {
		n := min(batch, kept-read)
		b := buf[:stride*(n-1)+int64(density)]
		count, err := r.ReadAt(b, int64(offset+density.Size(skip+read*factor)))
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, 0, err
		}
		avail := density.SampleCount(telem.Size(count))
		for j := int64(0); j < n && j*factor < avail; j++ {
			out = append(out, b[j*stride:j*stride+int64(density)]...)
		}
		if count < len(b) {
			return out, skip + read*factor + avail, nil
		}
		read += n
	}
	return out, srcSamples, nil
}

func (i *Iterator) readStridedVariable(
	r io.ReaderAt,
	offset telem.Size,
	size telem.Size,
	skip int64,
) ([]byte, int64, error) {
	var (
		factor = int64(i.stride)
		br     = bufio.NewReaderSize(
			io.NewSectionReader(r, int64(offset), int64(size)),
			int(min(strideBufferSize, size)),
		)
		lenBuf = make([]byte, 4)
		out    []byte
		src    int64
		next   int64
	)
	for pos := int64(0); pos+4 <= int64(size); pos, src = next, src+1 {
		if _, err := io.ReadFull(br, lenBuf); err != nil {
			if errors.IsAny(err, io.EOF, io.ErrUnexpectedEOF) {
				i.logShortStride(offset, pos, err)
				return out, src, nil
			}
			return nil, 0, err
		}
		length := int64(telem.ByteOrder.Uint32(lenBuf))
		// A length prefix is stored data. Without this bound a corrupt one would drive
		// an allocation of up to 4GiB before the short read caught it.
		if pos+4+length > int64(size) {
			i.logShortStride(offset, pos, errPrefixOverrunsSlice)
			return out, src, nil
		}
		next = pos + 4 + length
		if src < skip || (src-skip)%factor != 0 {
			if _, err := br.Discard(int(length)); err != nil {
				if errors.Is(err, io.EOF) {
					i.logShortStride(offset, pos, err)
					return out, src, nil
				}
				return nil, 0, err
			}
			continue
		}
		out = append(out, lenBuf...)
		payload := len(out)
		out = append(out, make([]byte, length)...)
		if _, err := io.ReadFull(br, out[payload:]); err != nil {
			if errors.IsAny(err, io.EOF, io.ErrUnexpectedEOF) {
				i.logShortStride(offset, pos, err)
				return out[:payload-4], src, nil
			}
			return nil, 0, err
		}
	}
	return out, src, nil
}

// logShortStride reports a strided read that stopped before the end of its slice,
// because the domain file ended early or because a length prefix claimed more bytes
// than the slice holds. The offset cache scans the same prefixes and usually reports
// the domain first, but its table survives a truncation that leaves End untouched.
func (i *Iterator) logShortStride(offset telem.Size, pos int64, cause error) {
	i.L.Error(
		"strided read stopped short of the domain slice",
		zap.Stringer("range", i.internal.TimeRange()),
		zap.Int64("domain_size", int64(i.internal.Size())),
		zap.Int64("stopped_at", int64(offset)+pos),
		zap.Error(cause),
	)
}

// sliceDomain sets the group size of the clock of the current domain, and returns the
// positions of the first sample of the domain in the view and in its ReadRange, and of
// the sample after its last one.
func (i *Iterator) sliceDomain(ctx context.Context) (start, end int64, err error) {
	if err = i.resolveGroupSize(ctx); err != nil {
		return 0, 0, err
	}
	if start, end, err = i.samples(ctx, i.view); err == nil && start > end {
		return 0, 0, i.unordered()
	}
	return start, end, err
}

// unordered returns the error of a read of the current domain, whose clock does not
// hold its stamps in order, so a search by time cannot place the samples.
func (i *Iterator) unordered() error {
	return errors.Wrapf(
		index.ErrDiscontinuous,
		"the stamps of clock %d in %s are not in order",
		i.index().Channel.Key,
		i.internal.TimeRange(),
	)
}

// samples returns the positions of the first sample of the current domain in tr and its
// ReadRange, and of the sample after its last one. A position that a seek looked up
// comes from sought.
func (i *Iterator) samples(
	ctx context.Context,
	tr telem.TimeRange,
) (start, end int64, err error) {
	var (
		domainTR = i.internal.TimeRange()
		at       = tr.BoundBy(i.internal.ReadRange())
	)
	loc, _ := i.internal.Location()
	kept := i.sought.domain == domainTR && i.sought.loc == loc &&
		i.sought.cuts == i.resolver.cuts.Load()
	start, end = i.sought.start, i.sought.end
	if !kept || at.Start != i.sought.at.Start {
		from := max(tr.Start, i.internal.ReadRange().Start)
		if start, err = i.position(ctx, from); err != nil {
			return 0, 0, err
		}
	}
	if !kept || at.End != i.sought.at.End {
		if end, err = i.endPosition(ctx, tr); err != nil {
			return 0, 0, err
		}
	}
	return start, end, nil
}

// pickSampleOffset selects the appropriate sample index from an approximation
// based on which bounds are exact. Matches the case analysis used by both the
// iterator and the delete code path.
//
// See unary/delete.go's calculateStartOffset / calculateEndOffset for the full
// case tree.
func pickSampleOffset(approx index.DistanceApproximation) int64 {
	if approx.Exact() || approx.StartExact {
		return approx.Upper
	}
	if approx.EndExact {
		return approx.Lower
	}
	// Distance widens its bounds by one sample for each end it could not place, so with
	// neither end exact the count sits one below the upper bound.
	return approx.Upper - 1
}

// endPosition returns the position in the current domain of the sample after the last
// one before the end of tr and the end of the ReadRange of the domain. It is the number
// of samples in the domain when both end at or after it.
func (i *Iterator) endPosition(
	ctx context.Context,
	tr telem.TimeRange,
) (int64, error) {
	end := min(tr.End, i.internal.ReadRange().End)
	if i.internal.TimeRange().End.After(end) {
		return i.position(ctx, end)
	}
	return i.sampleCount(ctx)
}

func (i *Iterator) partiallySatisfied() bool { return i.frame().HasData() }

func (i *Iterator) reset(nextView telem.TimeRange) {
	i.track = track{}
	if i.Timed {
		i.time.truncate()
	}
	i.view = nextView
}

func (i *Iterator) seekReset(ts telem.TimeStamp) {
	i.reset(ts.SpanRange(0))
	i.err = nil
}

// seekView moves the view to ts, or to the nearest edge of the seeked domain within the
// bounds. With no domain in the bounds, the view moves to ts within the bounds, since
// the cursor then holds no range, or the range of an earlier move.
func (i *Iterator) seekView(ts telem.TimeStamp) {
	tr := ts.SpanRange(0)
	if i.internal.Valid() {
		tr = i.internal.TimeRange()
	}
	tr = tr.BoundBy(i.bounds)
	i.seekReset(min(max(ts, tr.Start), tr.End))
}

func (i *Iterator) atStart() bool { return i.view.Start == i.bounds.Start }

func (i *Iterator) atEnd() bool { return i.view.End == i.bounds.End }
