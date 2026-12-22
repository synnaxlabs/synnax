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
	"context"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// CapAuto caps the chunks of AutoSpan at n samples, below AutoChunkSize, until the next
// CapAuto. A chunk grows past n as it grows past AutoChunkSize. Zero removes the cap.
func (i *Iterator) CapAuto(n int64) { i.autoCap = n }

// autoSize returns the target size of the next chunk of AutoSpan.
func (i *Iterator) autoSize() int64 {
	if i.autoCap > 0 {
		return min(i.autoCap, i.AutoChunkSize)
	}
	return i.AutoChunkSize
}

// FitAuto returns the most samples that the next chunk of AutoSpan, a Prev when prev is
// set, can read so that its samples of variable types take at most size bytes. It
// returns at least 1, and AutoChunkSize when the bytes do not cut the chunk. A failed
// lookup stops the iterator with its error.
func (i *Iterator) FitAuto(ctx context.Context, size telem.Size, prev bool) int64 {
	tr, at, step := i.view.End.Range(i.bounds.End), i.view.End, i.internal.Next
	if prev {
		tr, at = i.bounds.Start.Range(i.view.Start), i.view.Start-1
		step = i.internal.Prev
	}
	if tr.Span().IsZero() {
		return i.AutoChunkSize
	}
	i.place(ctx, at)
	defer i.place(ctx, at)
	left := i.AutoChunkSize
	for ok := i.internal.Valid(); ok; ok = step() {
		if !i.internal.TimeRange().OverlapsWith(tr) {
			continue
		}
		start, end, err := i.samples(ctx, tr)
		if err != nil {
			i.err = err
			break
		}
		// On a clock that falls, end can lie before start. The read reports it.
		if start >= end {
			continue
		}
		if prev {
			start = max(start, end-left)
		} else {
			end = min(end, start+left)
		}
		n, used, err := i.fitDomain(ctx, start, end, size, prev)
		if err != nil {
			i.err = err
			break
		}
		if n < end-start {
			return max(i.AutoChunkSize-left+n, 1)
		}
		size -= used
		if left -= n; left <= 0 {
			break
		}
	}
	return i.AutoChunkSize
}

// EndWithin returns end, or the earlier end at which the range from the end of the view
// holds at most size bytes of samples of variable types. The earlier end is the stamp
// of the next sample, or the end of a run of equal stamps when nothing before the run
// fits, so the range holds at least one sample. A failed lookup returns an error of the
// channel.
func (i *Iterator) EndWithin(
	ctx context.Context,
	end telem.TimeStamp,
	size telem.Size,
) (telem.TimeStamp, error) {
	i.place(ctx, i.view.End)
	cut, err := i.endWithin(ctx, i.view.End.Range(end), size)
	i.place(ctx, i.view.End)
	return cut, channel.Wrap(i.Channel.Key, err)
}

func (i *Iterator) endWithin(
	ctx context.Context,
	tr telem.TimeRange,
	size telem.Size,
) (telem.TimeStamp, error) {
	empty := true
	for ok := i.internal.Valid(); ok; ok = i.internal.TimeRange().End < tr.End &&
		i.internal.Next() {
		if !i.internal.TimeRange().OverlapsWith(tr) {
			continue
		}
		start, limit, err := i.samples(ctx, tr)
		if err != nil {
			return 0, err
		}
		// On a clock that falls, limit can lie before start. The read reports it.
		if start >= limit {
			continue
		}
		n, used, err := i.fitDomain(ctx, start, limit, size, false)
		if err != nil {
			return 0, err
		}
		if n < limit-start {
			return i.cutAt(ctx, tr, start, n, empty)
		}
		size -= used
		empty = false
	}
	return tr.End, nil
}

// cutAt returns the end of a range of tr that holds the first n samples of the current
// domain from start, and none of a run of equal stamps that n splits. When empty is
// set, nothing comes before start, so the range holds at least the run at start.
func (i *Iterator) cutAt(
	ctx context.Context,
	tr telem.TimeRange,
	start, n int64,
	empty bool,
) (telem.TimeStamp, error) {
	cut, err := i.stampSample(ctx, start+n)
	if err != nil {
		return 0, err
	}
	if empty {
		first, err := i.stampSample(ctx, start)
		if err != nil {
			return 0, err
		}
		cut = max(cut, first+1)
	}
	// On a clock that falls, the cut can lie outside tr.
	return min(max(cut, tr.Start+1), tr.End), nil
}

// fitDomain returns how many of the samples [start, end) of the current domain fit in
// size bytes, from start, or back from end when back is set, and the bytes that they
// take when all fit. Samples of a fixed type take none. A backward count can leave out
// one sample that fits.
func (i *Iterator) fitDomain(
	ctx context.Context,
	start, end int64,
	size telem.Size,
	back bool,
) (n int64, used telem.Size, err error) {
	if !i.dataType().IsVariable() {
		return end - start, 0, nil
	}
	// Most domains fit whole, which their size tells with no search.
	if domain := i.internal.Size(); domain <= size {
		return end - start, domain, nil
	}
	if size <= 0 {
		return 0, 0, nil
	}
	r, err := i.internal.OpenReader(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	from, err := i.resolver.byteOffset(ctx, &i.internal, r, start)
	if err != nil {
		return 0, 0, err
	}
	to, err := i.resolver.byteOffset(ctx, &i.internal, r, end)
	if err != nil {
		return 0, 0, err
	}
	if to-from <= size {
		return end - start, to - from, nil
	}
	if !back {
		n, err = i.resolver.countWithin(ctx, &i.internal, r, from, size)
		return min(n, end-start), 0, err
	}
	// The sample after those that end before the last size bytes can start before them.
	n, err = i.resolver.countWithin(ctx, &i.internal, r, from, to-from-size)
	return max(end-start-n-1, 0), 0, err
}
