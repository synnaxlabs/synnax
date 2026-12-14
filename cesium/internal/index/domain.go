// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package index

import (
	"context"
	"io"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
	"go.uber.org/zap"
)

// Domain finds sample counts and timestamps in an index channel through a domain-based
// database that stores the underlying timestamp values.
type Domain struct {
	alamos.Instrumentation
	// DB is the database to query for timestamp values.
	DB domain.Source
	// Channel is the channel definition for the index.
	Channel channel.Channel
	// Unread is true when the open failed to place a domain of the index, so the next
	// open can find timestamps that this one does not have.
	Unread bool
}

const sampleDensity = telem.Bit64

func sampleCount(size telem.Size) int64 {
	return sampleDensity.SampleCount(size)
}

func byteSize(sampleCount int64) telem.Size {
	return sampleDensity.Size(sampleCount)
}

// Distance calculates an approximate distance (arithmetic difference in offset)
// between the start and end timestamps of the given time range. If continuous is
// true, the index will return an error if the underlying telemetry has
// discontinuities across the time range.
//
// The distance is approximated using a lower and upper bound. The underlying time
// series can be viewed as a contiguous slice of timestamps, where each timestamp
// exists at a specific index (i.e. slice[x]). The lower bound of the distance is
// the index of the timestamp less than or equal to the end timestamp and
// the index of the timestamp greater than or equal to the start timestamp. The upper
// bound is calculated using the opposite approach (i.e. finding the index of the
// timestamp greater than or equal to the end timestamp and the index of the
// timestamp less than or equal to the start timestamp). Naturally, a time range
// whose start timestamp and end timestamps are both known will have an equal lower
// and upper bound.
func (i *Domain) Distance(
	ctx context.Context,
	tr telem.TimeRange,
	continuous continuousPolicy,
) (approx DistanceApproximation, err error) {
	ctx, span := i.T.Bench(ctx, "distance")
	defer func() {
		if err != nil {
			approx = DistanceApproximation{}
		}
		err = span.EndWith(err, ErrDiscontinuous)
	}()

	iter := i.DB.OpenCursor(domain.IteratorConfig{Bounds: tr})
	defer func() { err = errors.Combine(err, iter.Close()) }()

	effectiveDomainTR, ok, err := i.seekDistanceStart(ctx, &iter, tr, continuous)
	if err != nil || !ok {
		return approx, err
	}

	// Open a new reader on the domain at the start of the range.
	r, err := iter.OpenReader(ctx)
	if err != nil {
		return approx, err
	}
	defer func() {
		if r != nil {
			err = errors.Combine(err, r.Close())
		}
	}()

	startApprox, err := i.search(tr.Start, r)
	if err != nil {
		return approx, err
	}
	approx.StartExact = startApprox.Exact()

	if iter.TimeRange().ContainsStamp(tr.End) || tr.End == iter.TimeRange().End {
		// If the current domain contains the end of the time range, then everything
		// is continuous and within the current domain.
		approx.Approximation, approx.EndExact, err = i.searchEnd(
			tr.End,
			r,
			Between(-startApprox.Upper, -startApprox.Lower),
		)
		return approx, err
	}

	startToDomain, found, err := seekEnd(
		&iter,
		tr,
		startApprox,
		sampleCount(r.Size()),
		effectiveDomainTR,
		continuous,
	)
	if err != nil || !found {
		approx.Approximation = startToDomain
		return approx, err
	}
	if r, err = reopenReader(ctx, &iter, r); err != nil {
		return approx, err
	}
	approx.Approximation, approx.EndExact, err = i.searchEnd(tr.End, r, startToDomain)
	return approx, err
}

// searchEnd searches r for end and returns the distance to it from a start that lies
// startToDomain samples before the start of r's domain. It also returns whether end is
// in the index.
func (i *Domain) searchEnd(
	end telem.TimeStamp,
	r domain.RangeReader,
	startToDomain Approximation[int64],
) (Approximation[int64], bool, error) {
	endApprox, err := i.search(end, r)
	if err != nil {
		return Approximation[int64]{}, false, err
	}
	return Between(
		startToDomain.Lower+endApprox.Lower,
		startToDomain.Upper+endApprox.Upper,
	), endApprox.Exact(), nil
}

// seekDistanceStart moves iter to the first domain in tr and returns the effective
// domain that holds it. It returns false if tr is empty, or if a move of iter failed,
// which the Close of iter reports.
func (i *Domain) seekDistanceStart(
	ctx context.Context,
	iter *domain.Cursor,
	tr telem.TimeRange,
	continuous continuousPolicy,
) (telem.TimeRange, bool, error) {
	if !iter.SeekFirst(ctx) {
		if iter.Error() == nil {
			return telem.TimeRange{}, false, newDiscontinuousTRError(tr)
		}
		// The Close of iter reports a failed move.
		return telem.TimeRange{}, false, nil
	}

	effectiveDomainTR, _ := resolveForwardEffectiveDomainTR(iter)
	if ok, err := rewind(ctx, iter, iter.SeekFirst); !ok {
		return telem.TimeRange{}, false, err
	}

	// If the time range is not contained within the effective domain, then it's
	// discontinuous, and we return early if the user doesn't want discontinuous
	// results.
	if !effectiveDomainTR.ContainsRange(tr) && continuous {
		return telem.TimeRange{}, false, newDiscontinuousTRError(tr)
	}
	// If the time range is zero, then the distance is zero.
	return effectiveDomainTR, !tr.Span().IsZero(), nil
}

// rewind moves iter back to the start of a walk with seek. It returns false and no
// error after a failed move, which the Close of iter reports. On the old layout, a
// delete can take the start between the two seeks, which is an error.
func rewind(
	ctx context.Context,
	iter *domain.Cursor,
	seek func(context.Context) bool,
) (bool, error) {
	if iter.Error() == nil && seek(ctx) {
		return true, nil
	}
	if iter.Error() == nil {
		return false, errors.New("index cursor lost the start of its walk")
	}
	return false, nil
}

// seekEnd moves iter forward onto the domain that holds tr.End, where startApprox is
// the position of tr.Start in the current domain of domainLen samples. It returns the
// distance from tr.Start to the start of the domain it stops on, and false if no
// domain holds tr.End.
func seekEnd(
	iter *domain.Cursor,
	tr telem.TimeRange,
	startApprox Approximation[int64],
	domainLen int64,
	effectiveDomainTR telem.TimeRange,
	continuous continuousPolicy,
) (Approximation[int64], bool, error) {
	// Unless the effective domain contains the end of the time range, the distance is
	// discontinuous.
	if continuous &&
		!effectiveDomainTR.ContainsStamp(tr.End) &&
		effectiveDomainTR.End != tr.End {
		return Approximation[int64]{}, false, newDiscontinuousTRError(tr)
	}
	traversed := Between(domainLen-startApprox.Upper, domainLen-startApprox.Lower)
	for {
		if !nextWhole(iter) ||
			(continuous && !effectiveDomainTR.ContainsRange(iter.TimeRange())) {
			if continuous && iter.Error() == nil {
				return Approximation[int64]{}, false, newDiscontinuousTRError(tr)
			}
			return traversed, false, nil
		}
		if iter.TimeRange().ContainsStamp(tr.End) || iter.TimeRange().End == tr.End {
			return traversed, true, nil
		}
		size := sampleCount(iter.Size())
		traversed.Lower += size
		traversed.Upper += size
	}
}

// nextWhole moves iter to the next domain. It returns false when no domain follows, or
// when iter reads only part of the next domain, as a walk does not know the sample
// count of a part.
func nextWhole(iter *domain.Cursor) bool {
	return iter.Next() && iter.ReadRange() == iter.TimeRange()
}

// prevWhole mirrors nextWhole for the previous domain.
func prevWhole(iter *domain.Cursor) bool {
	return iter.Prev() && iter.ReadRange() == iter.TimeRange()
}

// reopenReader closes r and opens a reader on the domain at iter. It returns a nil
// reader on failure, as r is closed either way.
func reopenReader(
	ctx context.Context,
	iter *domain.Cursor,
	r domain.RangeReader,
) (domain.RangeReader, error) {
	if err := r.Close(); err != nil {
		return nil, err
	}
	return iter.OpenReader(ctx)
}

// Segment is a run of consecutive samples that lie in one domain of an index.
type Segment struct {
	// TimeRange is the time range of the domain that holds the segment.
	TimeRange telem.TimeRange
	// Alignment is the alignment of the segment's first sample.
	Alignment telem.Alignment
	// Len is the number of samples in the segment.
	Len int64
}

// AppendSegments splits samples [start, end) of a run of consecutive index samples into
// one segment per domain that holds them, and appends the segments to dst in time
// order. The first sample of the run is the first sample at or after ts. It returns
// ErrDiscontinuous if no domain holds a sample at or after ts, or if the run extends
// past the effective domain that holds its first sample.
func (i *Domain) AppendSegments(
	ctx context.Context,
	dst []Segment,
	ts telem.TimeStamp,
	start, end int64,
) (segments []Segment, err error) {
	if start >= end {
		return dst, nil
	}
	defer func() {
		if err != nil {
			segments = nil
		}
	}()
	iter := i.DB.OpenCursor(domain.IterRange(ts.SpanRange(telem.TimeSpanMax)))
	defer func() { err = errors.Combine(err, iter.Close()) }()
	if !iter.SeekFirst(ctx) {
		// The Close of iter reports a failed move.
		if iter.Error() != nil {
			return nil, nil
		}
		return nil, NewDiscontinuousStampError(ts)
	}
	// base is the position in the run of the first sample of the current domain.
	var base int64
	if ts > iter.TimeRange().Start {
		if base, err = i.position(ctx, &iter, ts); err != nil {
			return nil, err
		}
		base = -base
	}
	return appendSegments(dst, &iter, base, start, end)
}

// appendSegments appends to dst a segment for each domain that holds samples [start,
// end) of a run, from the current domain of iter, whose first sample is at position
// base of the run. It returns ErrDiscontinuous if the run extends past the domains that
// continue that domain.
func appendSegments(
	dst []Segment,
	iter *domain.Cursor,
	base, start, end int64,
) ([]Segment, error) {
	for {
		n := sampleCount(iter.Size())
		if lo, hi := max(start, base), min(end, base+n); lo < hi {
			dst = append(dst, Segment{
				TimeRange: iter.TimeRange(),
				Alignment: iter.Alignment().AddSamples(uint32(lo - base)),
				Len:       hi - lo,
			})
		}
		if base += n; base >= end {
			return dst, nil
		}
		prevEnd := iter.TimeRange().End
		if !iter.Next() || iter.TimeRange().Start != prevEnd {
			// The Close of iter reports a failed move.
			if iter.Error() != nil {
				return nil, nil
			}
			return nil, NewDiscontinuousOffsetError(end, base)
		}
	}
}

// Coverage walks the run of continuous domains that holds tr.Start. When the run
// reaches tr.End, Coverage stops there. It returns the end of the domain that reaches
// tr.End and a count of zero, and it does not read the index from disk. Otherwise, it
// returns the end of the run and the number of samples in the run at or after tr.Start.
// It returns zero values when no domain holds tr.Start.
func (i *Domain) Coverage(
	ctx context.Context,
	tr telem.TimeRange,
) (end telem.TimeStamp, count int64, err error) {
	iter := i.DB.OpenCursor(domain.IterRange(tr.Start.SpanRange(telem.TimeSpanMax)))
	defer func() {
		if err = errors.Combine(err, iter.Close()); err != nil {
			end, count = 0, 0
		}
	}()
	if !iter.SeekFirst(ctx) || !iter.TimeRange().ContainsStamp(tr.Start) {
		return 0, 0, nil
	}
	first := iter.TimeRange().Start
	for {
		if end = iter.TimeRange().End; tr.End <= end {
			return end, 0, nil
		}
		count += sampleCount(iter.Size())
		if !iter.Next() || iter.TimeRange().Start != end {
			break
		}
	}
	if tr.Start > first && iter.SeekFirst(ctx) {
		var pos int64
		if pos, err = i.position(ctx, &iter, tr.Start); err != nil {
			return 0, 0, err
		}
		count -= pos
	}
	return end, count, nil
}

// NextStart returns the start of the first domain after ref that does not continue the
// domains that hold ref, or telem.TimeStampMax when there is none.
func (i *Domain) NextStart(
	ctx context.Context,
	ref telem.TimeStamp,
) (start telem.TimeStamp, err error) {
	iter := i.DB.OpenCursor(domain.IterRange(ref.SpanRange(telem.TimeSpanMax)))
	defer func() {
		if err = errors.Combine(err, iter.Close()); err != nil {
			start = 0
		}
	}()
	if !iter.SeekFirst(ctx) {
		return telem.TimeStampMax, nil
	}
	if !iter.TimeRange().ContainsStamp(ref) {
		return iter.TimeRange().Start, nil
	}
	// A domain that grew since the last move comes back with a read from its old end,
	// which continues it.
	for end := iter.TimeRange().End; iter.Next(); end = iter.TimeRange().End {
		if start = iter.ReadRange().Start; start != end {
			return start, nil
		}
	}
	return telem.TimeStampMax, nil
}

// position returns the position in the current domain of iter of the first sample at or
// after ts.
func (i *Domain) position(
	ctx context.Context,
	iter *domain.Cursor,
	ts telem.TimeStamp,
) (pos int64, err error) {
	r, err := iter.OpenReader(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	approx, err := i.search(ts, r)
	return approx.Upper, err
}

// FirstStamp returns the first timestamp at or after ts in the run of continuous
// domains that holds ts. It returns false when there is none.
func (i *Domain) FirstStamp(
	ctx context.Context,
	ts telem.TimeStamp,
) (stamp telem.TimeStamp, ok bool, err error) {
	iter := i.DB.OpenCursor(domain.IterRange(ts.SpanRange(telem.TimeSpanMax)))
	defer func() { err = errors.Combine(err, iter.Close()) }()
	if !iter.SeekFirst(ctx) || !iter.TimeRange().ContainsStamp(ts) {
		return 0, false, nil
	}
	pos, err := i.position(ctx, &iter, ts)
	if err != nil {
		return 0, false, err
	}
	if pos == sampleCount(iter.Size()) {
		end := iter.TimeRange().End
		if !iter.Next() || iter.TimeRange().Start != end {
			return 0, false, nil
		}
		pos = 0
	}
	stamp, err = readPosition(ctx, &iter, pos)
	return stamp, err == nil, err
}

// StampBefore returns the timestamp of the first of the last n samples before end, n
// being at least 1. It returns false when the run of continuous domains that reaches
// end holds fewer than n samples before it. It also returns false when end is none of
// the ends that a domain of samples on this index can have: a timestamp, 1 ns after a
// timestamp, or the end of a domain of the index.
func (i *Domain) StampBefore(
	ctx context.Context,
	end telem.TimeStamp,
	n int64,
) (stamp telem.TimeStamp, ok bool, err error) {
	iter := i.DB.OpenCursor(domain.IterRange(telem.TimeRangeMax))
	defer func() { err = errors.Combine(err, iter.Close()) }()
	if !iter.SeekLE(ctx, end-1) || iter.TimeRange().End < end {
		return 0, false, nil
	}
	count, ok, err := i.countBefore(ctx, &iter, end)
	if err != nil || !ok {
		return 0, false, err
	}
	for count < n {
		n -= count
		start := iter.TimeRange().Start
		if !iter.Prev() || iter.TimeRange().End != start {
			return 0, false, nil
		}
		count = sampleCount(iter.Size())
	}
	stamp, err = readPosition(ctx, &iter, count-n)
	return stamp, err == nil, err
}

// countBefore returns the number of samples before end in the current domain of iter,
// and false when end is neither a timestamp of the domain, nor 1 ns after one, nor the
// end of the domain.
func (i *Domain) countBefore(
	ctx context.Context,
	iter *domain.Cursor,
	end telem.TimeStamp,
) (count int64, ok bool, err error) {
	if iter.TimeRange().End == end {
		return sampleCount(iter.Size()), true, nil
	}
	r, err := iter.OpenReader(ctx)
	if err != nil {
		return 0, false, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	at, err := i.search(end, r)
	if err != nil {
		return 0, false, err
	}
	if at.Exact() {
		return at.Upper, true, nil
	}
	last, err := i.search(end-1, r)
	if err != nil || !last.Exact() {
		return 0, false, err
	}
	return at.Upper, true, nil
}

// readPosition returns the timestamp at position pos of the current domain of iter.
func readPosition(
	ctx context.Context,
	iter *domain.Cursor,
	pos int64,
) (stamp telem.TimeStamp, err error) {
	r, err := iter.OpenReader(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	return newStampReader()(r, byteSize(pos))
}

// Stamp calculates an approximate ending timestamp for a range given a known distance
// in the number of samples. This operation may be understood as the
// opposite of Distance. When continuous is true, Stamp returns ErrDiscontinuous if the
// result crosses a discontinuity. A negative offset finds a starting timestamp before
// ref.
func (i *Domain) Stamp(
	ctx context.Context,
	ref telem.TimeStamp,
	offset int64,
	continuous bool,
) (TimeStampApproximation, error) {
	approx, m, err := i.lookupStamp(ctx, ref, offset, continuous)
	if err == nil {
		err = m.err()
	}
	if err != nil {
		return TimeStampApproximation{}, err
	}
	return approx, nil
}

// LookupStamp returns the stamp that Stamp returns. Where Stamp returns an error
// because the index does not stamp the sample, LookupStamp returns false and no error.
// It returns an error only when it fails to read the index.
func (i *Domain) LookupStamp(
	ctx context.Context,
	ref telem.TimeStamp,
	offset int64,
	continuous bool,
) (TimeStampApproximation, bool, error) {
	approx, m, err := i.lookupStamp(ctx, ref, offset, continuous)
	if err != nil || m.reason != missNone {
		return TimeStampApproximation{}, false, err
	}
	return approx, true, nil
}

func (i *Domain) lookupStamp(
	ctx context.Context,
	ref telem.TimeStamp,
	offset int64,
	continuous bool,
) (approx TimeStampApproximation, m miss, err error) {
	ctx, span := i.T.Bench(ctx, "stamp")
	defer func() { err = span.EndWith(err) }()
	switch {
	case offset == 0:
		return i.zeroStamp(ctx, ref)
	case offset < 0:
		return i.backwardStamp(ctx, ref, offset, continuous)
	default:
		return i.forwardStamp(ctx, ref, offset, continuous)
	}
}

// miss records why a stamp lookup found no stamp, so that Stamp builds its error only
// when it returns one.
type miss struct {
	reason missReason
	stamp  telem.TimeStamp
	offset int64
	length int64
}

// missReason selects the error that Stamp returns for a miss.
type missReason uint8

const (
	missNone missReason = iota
	missRange
	missStamp
	missOffset
)

func (m miss) err() error {
	switch m.reason {
	case missRange:
		return errors.Wrapf(
			domain.ErrRangeNotFound,
			"cannot find stamp start timestamp %s",
			m.stamp,
		)
	case missStamp:
		return NewDiscontinuousStampError(m.stamp)
	case missOffset:
		return NewDiscontinuousOffsetError(m.offset, m.length)
	case missNone:
		return nil
	default:
		panic(errors.Newf("index miss of unknown reason %d", m.reason))
	}
}

// EndAfter returns the exclusive end of the time range that starts at ref and holds the
// next n samples of the index, which is the timestamp of sample n at or after ref,
// counting from zero. The end is always after ref. A run of equal timestamps can make
// the range hold more or fewer than n samples. It returns telem.TimeStampMax when n or
// fewer samples follow ref. Gaps between domains do not count.
func (i *Domain) EndAfter(
	ctx context.Context,
	ref telem.TimeStamp,
	n int64,
) (end telem.TimeStamp, err error) {
	iter := i.DB.OpenCursor(domain.IterRange(ref.SpanRange(telem.TimeSpanMax)))
	defer func() {
		if err = errors.Combine(err, iter.Close()); err != nil {
			end = 0
		}
	}()
	for ok := iter.SeekFirst(ctx); ok; ok = nextWhole(&iter) {
		var found bool
		if end, found, n, err = i.endInDomain(ctx, &iter, ref, n); err != nil || found {
			return end, err
		}
	}
	return telem.TimeStampMax, nil
}

// endInDomain looks for sample n at or after ref in the domain at iter. When the domain
// holds it, endInDomain returns the end that EndAfter returns. Otherwise it returns the
// count still owed after the domain's samples.
func (i *Domain) endInDomain(
	ctx context.Context,
	iter *domain.Cursor,
	ref telem.TimeStamp,
	n int64,
) (end telem.TimeStamp, found bool, remaining int64, err error) {
	r, err := iter.OpenReader(ctx)
	if err != nil {
		return 0, false, n, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	var start int64
	if iter.TimeRange().Start < ref {
		approx, err := i.search(ref, r)
		if err != nil {
			return 0, false, n, err
		}
		start = approx.Upper
	}
	count := sampleCount(r.Size())
	if start+n < count {
		end, err = newStampReader()(r, byteSize(start+n))
		return max(end, ref+1), true, 0, err
	}
	return 0, false, n - (count - start), nil
}

func (i *Domain) zeroStamp(
	ctx context.Context,
	ref telem.TimeStamp,
) (approx TimeStampApproximation, m miss, err error) {
	iter := i.DB.OpenCursor(domain.IterRange(ref.Range(ref + 1)))
	defer func() { err = errors.Combine(err, iter.Close()) }()
	if !iter.SeekFirst(ctx) {
		return approx, miss{reason: missRange, stamp: ref}, nil
	}
	var r domain.RangeReader
	r, err = iter.OpenReader(ctx)
	if err != nil {
		return approx, m, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	startApprox, err := i.search(ref, r)
	if err != nil {
		return approx, m, err
	}
	readStamp := newStampReader()
	if !startApprox.Exact() {
		approx.Upper, err = readStamp(r, byteSize(startApprox.Upper))
		return approx, m, err
	}
	s, err := readStamp(r, byteSize(startApprox.Upper))
	approx = Exactly(s)
	return approx, m, err
}

func (i *Domain) forwardStamp(
	ctx context.Context,
	ref telem.TimeStamp,
	offset int64,
	continuous bool,
) (approx TimeStampApproximation, m miss, err error) {
	iter := i.DB.OpenCursor(domain.IterRange(ref.SpanRange(telem.TimeSpanMax)))
	defer func() { err = errors.Combine(err, iter.Close()) }()

	effectiveDomainLen, m := i.seekFirstDomain(ctx, &iter, ref, offset, continuous)
	if m.reason != missNone {
		return approx, m, nil
	}

	if ok, err := rewind(ctx, &iter, iter.SeekFirst); !ok {
		return approx, m, err
	}
	r, err := iter.OpenReader(ctx)
	if err != nil {
		return approx, m, err
	}
	defer func() {
		if r != nil {
			err = errors.Combine(err, r.Close())
		}
	}()

	startApprox, err := i.search(ref, r)
	if err != nil {
		return approx, m, err
	}

	// endOffset is the upper-bound distance of the desired sample from the start of the
	// domain.
	domainLen := sampleCount(iter.Size())
	endOffset := startApprox.Upper + offset

	// If the upper and lower bounds are exact of the startOffset are exact, then if the
	// lower is out of the file, the stamp is discontinuous.
	// If they are not exact, and the lower bound is the last sample, then the upper
	// bound must be discontinuous as well.
	if continuous &&
		((startApprox.Exact() && startApprox.Lower+offset >= effectiveDomainLen) ||
			(!startApprox.Exact() && startApprox.Lower+offset >= effectiveDomainLen-1)) {
		m = miss{reason: missOffset, offset: endOffset, length: effectiveDomainLen}
		return approx, m, nil
	}

	if endOffset >= domainLen {
		var (
			end   telem.TimeStamp
			found bool
		)
		if endOffset, end, found = seekForward(&iter, endOffset, domainLen); !found {
			if continuous {
				m = miss{
					reason: missOffset,
					offset: endOffset,
					length: effectiveDomainLen,
				}
				return approx, m, nil
			}
			approx = Between(end, telem.TimeStampMax)
			return approx, m, err
		}
		if r, err = reopenReader(ctx, &iter, r); err != nil {
			return approx, m, err
		}
	}

	upperTSByteOffset := byteSize(endOffset)
	lowerTSOffset := endOffset - startApprox.Span()
	lowerTSByteOffset := byteSize(lowerTSOffset)
	approx, err = i.approximateStamp(
		ctx,
		r,
		&iter,
		upperTSByteOffset,
		lowerTSByteOffset,
	)
	return approx, m, err
}

// seekFirstDomain measures the effective domain from the first domain at or after ref.
// It returns a miss when the effective domain lacks ref or, with continuous, the sample
// at offset.
func (i *Domain) seekFirstDomain(
	ctx context.Context,
	iter *domain.Cursor,
	ref telem.TimeStamp,
	offset int64,
	continuous bool,
) (int64, miss) {
	if !iter.SeekFirst(ctx) {
		return 0, miss{reason: missStamp, stamp: ref}
	}

	effectiveDomainBounds, effectiveDomainLen := resolveForwardEffectiveDomainTR(iter)

	if !effectiveDomainBounds.ContainsStamp(ref) ||
		(continuous && offset >= effectiveDomainLen) {
		return 0, miss{reason: missOffset, offset: offset, length: effectiveDomainLen}
	}

	return effectiveDomainLen, miss{}
}

// seekForward moves iter forward from a domain of domainLen samples until a domain
// holds the sample offset samples after the start of that first domain. It returns the
// offset of the sample within the domain it stops on, and false when no domain holds
// it. It also returns the end of the domains it counted before its last step.
func seekForward(
	iter *domain.Cursor,
	offset, domainLen int64,
) (int64, telem.TimeStamp, bool) {
	totalTraversed := domainLen
	for {
		end := iter.TimeRange().End
		if !nextWhole(iter) {
			return offset, end, false
		}
		domainLen = sampleCount(iter.Size())
		totalTraversed += domainLen
		if offset < totalTraversed {
			return offset - (totalTraversed - domainLen), end, true
		}
	}
}

// approximateStamp brackets the stamp between the timestamps at upperTSByteOffset and
// lowerTSByteOffset within the current domain. A negative lowerTSByteOffset places the
// lower timestamp that many bytes before the domain, i.e. at the tail of the previous
// one. approximateStamp leaves iter on that previous domain.
func (i *Domain) approximateStamp(
	ctx context.Context,
	r domain.RangeReader,
	iter *domain.Cursor,
	upperTSByteOffset,
	lowerTSByteOffset telem.Size,
) (TimeStampApproximation, error) {
	readStamp := newStampReader()
	upperTS, err := readStamp(r, upperTSByteOffset)
	if err != nil {
		return TimeStampApproximation{}, err
	}
	if lowerTSByteOffset >= 0 {
		lowerTS, err := readStamp(r, lowerTSByteOffset)
		return Between(lowerTS, upperTS), err
	}
	lowerTS, ok, err := i.previousDomainStamp(ctx, iter, -lowerTSByteOffset)
	if err != nil {
		return TimeStampApproximation{}, err
	}
	// No whole domain precedes this one, so no sample bounds the stamp from below.
	if !ok {
		return Between(telem.TimeStampMin, upperTS), nil
	}
	return Between(lowerTS, upperTS), nil
}

// previousDomainStamp reads the timestamp sitting offset bytes before the end of the
// domain preceding iter's current position, moving iter onto that domain. ok is false
// when no domain precedes it, or when iter reads only part of that domain.
func (i *Domain) previousDomainStamp(
	ctx context.Context,
	iter *domain.Cursor,
	offset telem.Size,
) (ts telem.TimeStamp, ok bool, err error) {
	if !prevWhole(iter) {
		return 0, false, nil
	}
	r, err := iter.OpenReader(ctx)
	if err != nil {
		return 0, false, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	ts, err = newStampReader()(r, iter.Size()-offset)
	return ts, true, err
}

// backwardStamp calculates an approximate starting timestamp for a range given a known
// distance in the number of samples, working backwards from the reference timestamp.
// This operation is similar to Stamp but works in the reverse direction.
func (i *Domain) backwardStamp(
	ctx context.Context,
	ref telem.TimeStamp,
	offset int64,
	continuous bool,
) (approx TimeStampApproximation, m miss, err error) {
	ctx, span := i.T.Bench(ctx, "backward_stamp")
	defer func() { err = span.EndWith(err) }()

	iter := i.DB.OpenCursor(domain.IterRange(telem.TimeStamp(0).Range(ref + 1)))
	defer func() { err = errors.Combine(err, iter.Close()) }()

	ref, effectiveDomainLen, m := i.seekLastDomain(
		ctx,
		&iter,
		ref,
		offset,
		continuous,
	)
	if m.reason != missNone {
		return approx, m, nil
	}

	if ok, err := rewind(ctx, &iter, iter.SeekLast); !ok {
		return approx, m, err
	}
	r, err := iter.OpenReader(ctx)
	if err != nil {
		return approx, m, err
	}
	defer func() {
		if r != nil {
			err = errors.Combine(err, r.Close())
		}
	}()

	startApprox, err := i.search(ref, r)
	if err != nil {
		return approx, m, err
	}

	// endOffset is the lower-bound distance of the desired sample from the end of the
	// domain.
	domainLen := sampleCount(iter.Size())
	endOffset := domainLen - startApprox.Upper - offset

	// If the upper and lower bounds are exact of the startOffset are exact, then if the
	// lower is out of the file, the stamp is discontinuous.
	// If they are not exact, and the lower bound is the first sample, then the upper
	// bound must be discontinuous as well.
	if continuous && endOffset+startApprox.Span() > effectiveDomainLen {
		return approx, miss{reason: missOffset, offset: endOffset}, nil
	}

	// endOffset counts backwards from the end of the domain, so an offset of exactly
	// domainLen still lands on the domain's first sample.
	if endOffset > domainLen {
		var (
			start telem.TimeStamp
			found bool
		)
		if endOffset, domainLen, start, found = seekBackward(
			&iter,
			endOffset,
			domainLen,
		); !found {
			if continuous {
				m = miss{reason: missOffset, offset: endOffset, length: domainLen}
				return approx, m, nil
			}
			approx = Between(telem.TimeStampMin, start)
			return approx, m, err
		}
		if r, err = reopenReader(ctx, &iter, r); err != nil {
			return approx, m, err
		}
	}

	upperTSByteOffset := iter.Size() - byteSize(endOffset)
	lowerTSByteOffset := iter.Size() - byteSize(endOffset+startApprox.Span())
	approx, err = i.approximateStamp(
		ctx,
		r,
		&iter,
		upperTSByteOffset,
		lowerTSByteOffset,
	)
	return approx, m, err
}

// seekLastDomain measures the effective domain back from the last domain at or before
// ref. It moves ref from the end of that domain onto its last possible sample. It
// returns a miss when the domain lacks ref or, with continuous, holds no more than
// -offset samples.
func (i *Domain) seekLastDomain(
	ctx context.Context,
	iter *domain.Cursor,
	ref telem.TimeStamp,
	offset int64,
	continuous bool,
) (telem.TimeStamp, int64, miss) {
	absOffset := -offset
	if !iter.SeekLast(ctx) {
		return 0, 0, miss{reason: missStamp, stamp: ref}
	}

	effectiveDomainBounds, effectiveDomainLen := resolveBackwardEffectiveDomainTR(iter)

	if ref == effectiveDomainBounds.End {
		ref -= 1
	}

	if (!effectiveDomainBounds.ContainsStamp(ref)) ||
		(continuous && absOffset >= effectiveDomainLen) {
		m := miss{reason: missOffset, offset: offset, length: effectiveDomainLen}
		return 0, 0, m
	}

	return ref, effectiveDomainLen, miss{}
}

// seekBackward moves iter backward from a domain of domainLen samples until a domain
// holds the sample offset samples before the end of that first domain. It returns the
// offset of the sample from the end of the domain it stops on, the length of that
// domain, and false when no domain holds it. It also returns the start of the domains
// it counted before its last step.
func seekBackward(
	iter *domain.Cursor,
	offset, domainLen int64,
) (int64, int64, telem.TimeStamp, bool) {
	totalTraversed := domainLen
	for {
		start := iter.TimeRange().Start
		if !prevWhole(iter) {
			return offset, domainLen, start, false
		}
		domainLen = sampleCount(iter.Size())
		totalTraversed += domainLen
		if offset <= totalTraversed {
			return offset - (totalTraversed - domainLen), domainLen, start, true
		}
	}
}

// resolveForwardEffectiveDomainTR returns the TimeRange and length of the underlying
// domain(s). The effective domain can be many continuous domains as long as they're
// immediately continuous, i.e., the end of one domain is the start of the other.
func resolveForwardEffectiveDomainTR(
	i *domain.Cursor,
) (effectiveDomainBounds telem.TimeRange, effectiveDomainLen int64) {
	effectiveDomainBounds = i.TimeRange()
	effectiveDomainLen = sampleCount(i.Size())
	for {
		currentDomainEnd := i.TimeRange().End
		if !i.Next() {
			return effectiveDomainBounds, effectiveDomainLen
		}
		nextDomainStart := i.TimeRange().Start

		if currentDomainEnd != nextDomainStart {
			return effectiveDomainBounds, effectiveDomainLen
		}
		effectiveDomainBounds.End = i.TimeRange().End
		effectiveDomainLen += sampleCount(i.Size())
	}
}

// resolveBackwardEffectiveDomainTR returns the TimeRange and length of the underlying
// domain(s). The effective domain can be many continuous domains as long as they're
// immediately continuous, i.e., the end of one domain is the start of the other.
func resolveBackwardEffectiveDomainTR(
	i *domain.Cursor,
) (effectiveDomainBounds telem.TimeRange, effectiveDomainLen int64) {
	effectiveDomainBounds = i.TimeRange()
	effectiveDomainLen = sampleCount(i.Size())

	for {
		currentDomainStart := i.TimeRange().Start
		if !i.Prev() {
			return effectiveDomainBounds, effectiveDomainLen
		}
		previousDomainEnd := i.TimeRange().End

		if currentDomainStart != previousDomainEnd {
			return effectiveDomainBounds, effectiveDomainLen
		}
		effectiveDomainBounds.Start = i.TimeRange().Start
		effectiveDomainLen += sampleCount(i.Size())
	}
}

// search returns an approximation for the number of samples before a given timestamp.
// If the timestamp exists in the underlying index, the approximation will be exact and
// point at the first sample with that timestamp.
func (i *Domain) search(
	ts telem.TimeStamp,
	r domain.RangeReader,
) (Approximation[int64], error) {
	lower, upper, err := r.Search(ts)
	if err != nil {
		return Exactly[int64](0), err
	}
	return Between(lower, upper), nil
}

func newStampReader() func(r io.ReaderAt, offset telem.Size) (telem.TimeStamp, error) {
	buf := make([]byte, sampleDensity)
	return func(r io.ReaderAt, offset telem.Size) (telem.TimeStamp, error) {
		n, err := r.ReadAt(buf, int64(offset))
		if err != nil {
			return 0, err
		}
		if len(buf) != n {
			err := errors.Newf(
				"[domain.index] unexpected failure to read %d bytes for timestamp lookup, only received %d",
				n,
				len(buf),
			)
			zap.S().DPanic(err)
			return 0, err
		}
		return unsafe.CastBytes[telem.TimeStamp](buf)
	}
}
