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
}

const sampleDensity = telem.Bit64

func sampleCount(size telem.Size) int64 {
	return sampleDensity.SampleCount(size)
}

func byteSize(sampleCount int64) telem.Size {
	return sampleDensity.Size(sampleCount)
}

// distance calculates an approximate distance (arithmetic difference in offset)
// between the start and end timestamps of the given time range. Gaps between domains do
// not count. It returns ErrDiscontinuous when no domain overlaps the time range.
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
func (i *Domain) distance(
	ctx context.Context,
	tr telem.TimeRange,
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

	if !iter.SeekFirst(ctx) {
		// The Close of iter reports a failed move.
		if iter.Error() == nil {
			err = newDiscontinuousTRError(tr)
		}
		return approx, err
	}
	if tr.Span().IsZero() {
		return approx, nil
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

	startToDomain, found := seekEnd(&iter, tr.End, startApprox, sampleCount(r.Size()))
	if !found {
		approx.Approximation = startToDomain
		return approx, nil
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

// seekEnd moves iter forward onto the domain that holds end, from a domain of domainLen
// samples that holds the start of a distance at startApprox. It returns the distance
// from that start to the start of the domain it stops on, and false if no domain holds
// end or if a move failed, which the Close of iter reports.
func seekEnd(
	iter *domain.Cursor,
	end telem.TimeStamp,
	startApprox Approximation[int64],
	domainLen int64,
) (Approximation[int64], bool) {
	traversed := Between(domainLen-startApprox.Upper, domainLen-startApprox.Lower)
	for iter.Next() {
		if iter.TimeRange().ContainsStamp(end) || iter.TimeRange().End == end {
			return traversed, true
		}
		size := sampleCount(iter.Size())
		traversed.Lower += size
		traversed.Upper += size
	}
	return traversed, false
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
			if err := iter.Error(); err != nil {
				return nil, err
			}
			return nil, NewDiscontinuousOffsetError(end, base)
		}
	}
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
	for ok := iter.SeekFirst(ctx); ok; ok = iter.Next() {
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

// search returns an approximation for the number of samples before a given timestamp.
// If the timestamp exists in the underlying index, the approximation will be exact and
// point at the first sample with that timestamp.
func (i *Domain) search(
	ts telem.TimeStamp,
	r domain.RangeReader,
) (Approximation[int64], error) {
	lower, upper, err := r.Search(ts)
	if err != nil {
		return exactly[int64](0), err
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
