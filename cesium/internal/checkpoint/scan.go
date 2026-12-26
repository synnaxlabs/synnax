// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint

import (
	"slices"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// scanSegments and scanPointers are the most segment and pointer records that a scan of
// a part holds at a time. A segment with more pointers comes alone.
const (
	scanSegments = 1 << 12
	scanPointers = 1 << 16
)

// scan calls yield with each record of p, in rising order of key and of identity, and
// with its index among the records of the part. It keeps nothing of p in the cache.
func (c *Cache) scan(
	p *namedPart,
	yield func(i int, key uint32, seg state.Segment),
) (err error) {
	if p.packed {
		return c.scanPacked(p, yield)
	}
	l, err := c.loadLayout(p)
	if err != nil {
		return err
	}
	f, err := c.open(p.name, p.ID)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	count, ch := l.secs[sectionSegs].count, 0
	for lo := uint64(0); lo < count; lo += scanSegments {
		segs, starts, err := c.loadSegments(f, l, lo, min(lo+scanSegments, count))
		if err != nil {
			return err
		}
		for a := 0; a < len(segs); {
			b := a + 1
			for b < len(segs) && starts[b+1]-starts[a] <= scanPointers {
				b++
			}
			if err = c.loadPointers(f, l, segs[a:b], starts[a:b+1]); err != nil {
				return err
			}
			for ; a < b; a++ {
				i := lo + uint64(a)
				if ch+1 < len(l.keys) && i == uint64(l.firsts[ch+1]) {
					ch++
				}
				yield(int(i), l.keys[ch], segs[a])
				segs[a].Pointers = state.Pointers{}
			}
		}
	}
	return nil
}

// scanPacked is scan for a packed part, which it reads whole.
func (c *Cache) scanPacked(
	p *namedPart,
	yield func(i int, key uint32, seg state.Segment),
) error {
	channels, err := c.loadPacked(p)
	if err != nil {
		return err
	}
	i := 0
	for _, ch := range channels {
		for _, seg := range ch.segs {
			yield(i, ch.key, seg)
			i++
		}
	}
	return nil
}

// loadSegments reads the segment records lo to end of the part of l from f, without
// their pointers. It returns them with the index of the first pointer record of each,
// and then the index after the pointer records of the last one.
func (c *Cache) loadSegments(
	f xfs.File,
	l *partLayout,
	lo, end uint64,
) ([]state.Segment, []uint64, error) {
	ss, ps := l.secs[sectionSegs], l.secs[sectionPtrs]
	size := uint64(partFormat.sizes[sectionSegs])
	// The record after the last one gives the end of its pointer records.
	next := min(end+1, ss.count)
	b, err := c.read(f, l, ss.off+lo*size, ss.off+next*size)
	if err != nil {
		return nil, nil, err
	}
	segs := make([]state.Segment, next-lo)
	starts := make([]uint64, end-lo+1)
	starts[end-lo] = ps.count
	for i := range segs {
		if segs[i], starts[i], err = partFormat.decodeSegment(
			b[uint64(i)*size:],
		); err != nil {
			return nil, nil, err
		}
		// The pointer records rise in the part, and the identities in each key.
		if i > 0 && (starts[i] < starts[i-1] ||
			segs[i].ID <= segs[i-1].ID && !l.startsKey(lo+uint64(i))) {
			return nil, nil, partFormat.corrupt(
				"segment %d after segment %d is out of order in part %d",
				segs[i].ID,
				segs[i-1].ID,
				l.h.Generation,
			)
		}
	}
	return segs[:end-lo], starts, nil
}

// startsKey reports whether segment record i is the first one of its key.
func (l *partLayout) startsKey(i uint64) bool {
	_, ok := slices.BinarySearch(l.firsts, uint32(i))
	return ok
}

// loadPointers reads the pointers of segs, segment records of the part of l that follow
// each other, from f. starts holds what loadSegments returns for them.
func (c *Cache) loadPointers(
	f xfs.File,
	l *partLayout,
	segs []state.Segment,
	starts []uint64,
) error {
	ps, size := l.secs[sectionPtrs], uint64(partFormat.sizes[sectionPtrs])
	lo, hi := starts[0], starts[len(segs)]
	b, err := c.read(f, l, ps.off+lo*size, ps.off+hi*size)
	if err != nil {
		return err
	}
	ptrs := make([]state.Pointer, hi-lo)
	for i := range ptrs {
		ptrs[i] = decodePointer(b[uint64(i)*size:])
	}
	for i := range segs {
		segs[i].Pointers = state.NewPointers(ptrs[starts[i]-lo : starts[i+1]-lo]...)
	}
	return nil
}
