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

	"github.com/synnaxlabs/x/telem"
)

// Cache memoizes lookups on Domain indexes, so iterators that read channels on one
// index resolve each lookup once. A cached result can be stale after a write changes
// the index, so Reset the Cache before each read. A nil Cache passes each lookup to the
// index. A Cache is not safe for concurrent use.
type Cache struct {
	distances map[distanceKey]DistanceApproximation
	counts    map[countKey]int64
	stamps    map[stampKey]telem.TimeStamp
	segments  map[segmentsKey][]Segment
}

type distanceKey struct {
	idx *Domain
	tr  telem.TimeRange
}

// The from of each key below is the alignment of the Sample that the lookup starts at.

type countKey struct {
	idx  *Domain
	from telem.Alignment
	end  telem.TimeStamp
}

type stampKey struct {
	idx  *Domain
	from telem.Alignment
}

type segmentsKey struct {
	idx  *Domain
	from telem.Alignment
	n    int64
}

// NewCache returns an empty Cache.
func NewCache() *Cache {
	return &Cache{
		distances: make(map[distanceKey]DistanceApproximation),
		counts:    make(map[countKey]int64),
		stamps:    make(map[stampKey]telem.TimeStamp),
		segments:  make(map[segmentsKey][]Segment),
	}
}

// Reset removes every cached result.
func (c *Cache) Reset() {
	clear(c.distances)
	clear(c.counts)
	clear(c.stamps)
	clear(c.segments)
}

// Distance returns idx.distance(ctx, tr), from the Cache when it holds the result.
func (c *Cache) Distance(
	ctx context.Context,
	idx *Domain,
	tr telem.TimeRange,
) (DistanceApproximation, error) {
	key := distanceKey{idx: idx, tr: tr}
	if c != nil {
		if approx, ok := c.distances[key]; ok {
			return approx, nil
		}
	}
	approx, err := idx.distance(ctx, tr)
	if c != nil && err == nil {
		c.distances[key] = approx
	}
	return approx, err
}

// CountTo returns idx.countTo(ctx, s, end), as Distance does.
func (c *Cache) CountTo(
	ctx context.Context,
	idx *Domain,
	s Sample,
	end telem.TimeStamp,
) (int64, error) {
	key := countKey{idx: idx, from: s.Alignment, end: end}
	if c != nil {
		if count, ok := c.counts[key]; ok {
			return count, nil
		}
	}
	count, err := idx.countTo(ctx, s, end)
	if c != nil && err == nil {
		c.counts[key] = count
	}
	return count, err
}

// StampOf returns idx.stampOf(ctx, s), as Distance does.
func (c *Cache) StampOf(
	ctx context.Context,
	idx *Domain,
	s Sample,
) (telem.TimeStamp, error) {
	key := stampKey{idx: idx, from: s.Alignment}
	if c != nil {
		if stamp, ok := c.stamps[key]; ok {
			return stamp, nil
		}
	}
	stamp, err := idx.stampOf(ctx, s)
	if c != nil && err == nil {
		c.stamps[key] = stamp
	}
	return stamp, err
}

// AppendSegmentsFrom returns idx.appendSegmentsFrom(ctx, dst, s, n), as Distance does.
func (c *Cache) AppendSegmentsFrom(
	ctx context.Context,
	idx *Domain,
	dst []Segment,
	s Sample,
	n int64,
) ([]Segment, error) {
	key := segmentsKey{idx: idx, from: s.Alignment, n: n}
	if c != nil {
		if segments, ok := c.segments[key]; ok {
			return append(dst, segments...), nil
		}
	}
	at := len(dst)
	dst, err := idx.appendSegmentsFrom(ctx, dst, s, n)
	if c != nil && err == nil {
		c.segments[key] = append([]Segment(nil), dst[at:]...)
	}
	return dst, err
}
