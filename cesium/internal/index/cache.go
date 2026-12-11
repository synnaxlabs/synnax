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
// index resolve each lookup once. Each lookup names the count of deletes of the index,
// from Domain.Deletes, at which the caller wants its result, and an entry serves only a
// lookup at the count that it was computed at. A cached result can still be stale after
// a write changes the index, so Reset the Cache before each read. A nil Cache passes
// each lookup to the index. A Cache is not safe for concurrent use.
type Cache struct {
	distances map[distanceKey]DistanceApproximation
	stamps    map[stampKey]TimeStampApproximation
	segments  map[segmentsKey][]Segment
	// counts holds the count of deletes of each index at which the Cache holds its
	// results. It starts on first, so that a read of one index allocates nothing.
	counts []indexCount
	first  [1]indexCount
}

type indexCount struct {
	idx     *Domain
	deletes uint64
}

type distanceKey struct {
	idx        *Domain
	tr         telem.TimeRange
	continuous bool
}

type stampKey struct {
	idx        *Domain
	ref        telem.TimeStamp
	offset     int64
	continuous bool
}

type segmentsKey struct {
	idx        *Domain
	ts         telem.TimeStamp
	start, end int64
}

// NewCache returns an empty Cache.
func NewCache() *Cache {
	c := &Cache{
		distances: make(map[distanceKey]DistanceApproximation),
		stamps:    make(map[stampKey]TimeStampApproximation),
		segments:  make(map[segmentsKey][]Segment),
	}
	c.counts = c.first[:0]
	return c
}

// Reset removes every cached result.
func (c *Cache) Reset() {
	clear(c.distances)
	clear(c.stamps)
	clear(c.segments)
	c.counts = c.counts[:0]
}

// at drops every result of the Cache when idx has changed from the count of deletes at
// which the Cache holds its results. A lookup calls it only at the count that the index
// has now, so the count of an index only grows.
func (c *Cache) at(idx *Domain, deletes uint64) {
	for i := range c.counts {
		if c.counts[i].idx != idx {
			continue
		}
		if c.counts[i].deletes != deletes {
			clear(c.distances)
			clear(c.stamps)
			clear(c.segments)
			c.counts[i].deletes = deletes
		}
		return
	}
	c.counts = append(c.counts, indexCount{idx: idx, deletes: deletes})
}

// Distance returns idx.Distance(ctx, tr, continuous) as the index was at deletes, from
// the Cache when it holds the result. It returns true for stale when a delete changed
// the index from deletes before or during the lookup. The result then holds nothing
// when the change came before the lookup, and else what the lookup found, which the
// Cache does not keep.
func (c *Cache) Distance(
	ctx context.Context,
	idx *Domain,
	deletes uint64,
	tr telem.TimeRange,
	continuous continuousPolicy,
) (approx DistanceApproximation, stale bool, err error) {
	if idx.Deletes() != deletes {
		return approx, true, nil
	}
	key := distanceKey{idx: idx, tr: tr, continuous: continuous}
	if c != nil {
		c.at(idx, deletes)
		if approx, ok := c.distances[key]; ok {
			return approx, false, nil
		}
	}
	approx, err = idx.Distance(ctx, tr, continuous)
	if idx.Deletes() != deletes {
		return approx, true, err
	}
	if c != nil && err == nil {
		c.distances[key] = approx
	}
	return approx, false, err
}

// Stamp returns idx.Stamp(ctx, ref, offset, continuous) as the index was at deletes, as
// Distance does.
func (c *Cache) Stamp(
	ctx context.Context,
	idx *Domain,
	deletes uint64,
	ref telem.TimeStamp,
	offset int64,
	continuous continuousPolicy,
) (approx TimeStampApproximation, stale bool, err error) {
	if idx.Deletes() != deletes {
		return approx, true, nil
	}
	key := stampKey{
		idx:        idx,
		ref:        ref,
		offset:     offset,
		continuous: continuous,
	}
	if c != nil {
		c.at(idx, deletes)
		if approx, ok := c.stamps[key]; ok {
			return approx, false, nil
		}
	}
	approx, err = idx.Stamp(ctx, ref, offset, continuous)
	if idx.Deletes() != deletes {
		return approx, true, err
	}
	if c != nil && err == nil {
		c.stamps[key] = approx
	}
	return approx, false, err
}

// AppendSegments returns idx.AppendSegments(ctx, dst, ts, start, end) as the index was
// at deletes, as Distance does. It returns dst as it was when the result is stale.
func (c *Cache) AppendSegments(
	ctx context.Context,
	idx *Domain,
	deletes uint64,
	dst []Segment,
	ts telem.TimeStamp,
	start, end int64,
) (_ []Segment, stale bool, err error) {
	if idx.Deletes() != deletes {
		return dst, true, nil
	}
	key := segmentsKey{idx: idx, ts: ts, start: start, end: end}
	if c != nil {
		c.at(idx, deletes)
		if segments, ok := c.segments[key]; ok {
			return append(dst, segments...), false, nil
		}
	}
	n := len(dst)
	dst, err = idx.AppendSegments(ctx, dst, ts, start, end)
	if idx.Deletes() != deletes {
		return dst[:n], true, err
	}
	if c != nil && err == nil {
		c.segments[key] = append([]Segment(nil), dst[n:]...)
	}
	return dst, false, err
}
