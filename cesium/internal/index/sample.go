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

	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// Sample names a sample of an index by its alignment, on a layout whose data ranges
// hold the alignment of their index samples. A lookup from a Sample never searches for
// its stamp, since the stamps of a converted index can fall, and a search in them can
// find another sample.
type Sample struct {
	// Alignment is the alignment of the sample.
	Alignment telem.Alignment
	// Near is a stamp near the sample. A lookup starts there to look for the domain of
	// the sample, and its result does not depend on it.
	Near telem.TimeStamp
}

// Add returns the sample n samples after s.
func (s Sample) Add(n int64) Sample {
	s.Alignment = s.Alignment.AddSamples(uint32(n))
	return s
}

// countTo returns the number of samples from s to the first sample at or after end, and
// zero when that sample is not after s. It searches for end in the first domain from
// the domain of s that reaches end, or in the last that continues it. It returns
// ErrDiscontinuous when no domain holds s.
func (i *Domain) countTo(
	ctx context.Context,
	s Sample,
	end telem.TimeStamp,
) (count int64, err error) {
	iter := i.DB.OpenCursor(domain.IterRange(telem.TimeRangeMax))
	defer func() {
		if err = errors.Combine(err, iter.Close()); err != nil {
			count = 0
		}
	}()
	pos, err := seekSample(ctx, &iter, s)
	if err != nil {
		return 0, err
	}
	// base is the distance from s to the first sample of the current domain.
	base := -pos
	for iter.TimeRange().End < end {
		n, last := sampleCount(iter.Size()), iter.TimeRange().End
		if !iter.Next() {
			break
		}
		if iter.TimeRange().Start != last {
			iter.Prev()
			break
		}
		base += n
	}
	if pos, err = i.position(ctx, &iter, end); err != nil {
		return 0, err
	}
	return max(base+pos, 0), nil
}

// stampOf returns the stamp of s. It returns ErrDiscontinuous when no domain holds s.
func (i *Domain) stampOf(
	ctx context.Context,
	s Sample,
) (stamp telem.TimeStamp, err error) {
	iter := i.DB.OpenCursor(domain.IterRange(telem.TimeRangeMax))
	defer func() {
		if err = errors.Combine(err, iter.Close()); err != nil {
			stamp = 0
		}
	}()
	pos, err := seekSample(ctx, &iter, s)
	if err != nil {
		return 0, err
	}
	r, err := iter.OpenReader(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	return newStampReader()(r, byteSize(pos))
}

// appendSegmentsFrom splits the n samples from s into one segment per domain that holds
// them, and appends the segments to dst in time order, as AppendSegments does. It reads
// no stamp. It returns ErrDiscontinuous when no domain holds s, or when the samples
// extend past the domains that continue the domain of s.
func (i *Domain) appendSegmentsFrom(
	ctx context.Context,
	dst []Segment,
	s Sample,
	n int64,
) (segments []Segment, err error) {
	if n <= 0 {
		return dst, nil
	}
	iter := i.DB.OpenCursor(domain.IterRange(telem.TimeRangeMax))
	defer func() {
		if err = errors.Combine(err, iter.Close()); err != nil {
			segments = nil
		}
	}()
	pos, err := seekSample(ctx, &iter, s)
	if err != nil {
		return nil, err
	}
	return appendSegments(dst, &iter, -pos, 0, n)
}

// seekSample moves iter, whose bounds hold every domain, to the domain that holds s,
// and returns the position of s in that domain. It returns ErrDiscontinuous when no
// domain holds s, and the error of iter when a move of iter failed.
func seekSample(ctx context.Context, iter *domain.Cursor, s Sample) (int64, error) {
	if !iter.SeekGE(ctx, s.Near) && !iter.SeekLast(ctx) {
		return 0, missingSample(iter, s)
	}
	if pos, ok := positionOf(iter, s); ok {
		return pos, nil
	}
	// The stamps around s fall, so a domain further away holds it. A conversion numbers
	// the domains of an index in time order, so the alignments tell which way to look
	// first.
	forward := iter.Alignment() < s.Alignment
	if pos, ok := walkTo(iter, s, forward); ok {
		return pos, nil
	}
	if iter.SeekGE(ctx, s.Near) || iter.SeekLast(ctx) {
		if pos, ok := walkTo(iter, s, !forward); ok {
			return pos, nil
		}
	}
	return 0, missingSample(iter, s)
}

// walkTo moves iter one way until a domain holds s, and returns the position of s in
// that domain, or false when none does.
func walkTo(iter *domain.Cursor, s Sample, forward bool) (int64, bool) {
	step := iter.Prev
	if forward {
		step = iter.Next
	}
	for step() {
		if pos, ok := positionOf(iter, s); ok {
			return pos, true
		}
	}
	return 0, false
}

// positionOf returns the position of s in the current domain of iter, or false when
// that domain does not hold s.
func positionOf(iter *domain.Cursor, s Sample) (int64, bool) {
	first := iter.Alignment()
	pos := int64(s.Alignment.SampleIndex()) - int64(first.SampleIndex())
	return pos, first.DomainIndex() == s.Alignment.DomainIndex() &&
		pos >= 0 && pos < sampleCount(iter.Size())
}

// missingSample returns the error of iter when a move of iter failed, and else the
// error that no domain holds s.
func missingSample(iter *domain.Cursor, s Sample) error {
	if err := iter.Error(); err != nil {
		return err
	}
	return newMissingSampleError(s)
}

func newMissingSampleError(s Sample) error {
	return errors.Wrapf(
		ErrDiscontinuous,
		"no domain of the index holds the sample at alignment %v",
		s.Alignment,
	)
}
