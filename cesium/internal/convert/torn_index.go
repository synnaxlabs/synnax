// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert

import (
	"slices"
	"sort"

	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// stretch is a pointer of an index with its first and last stamps, or zero for a lost
// one. loose, stale, and guessed are as in clock.
type stretch struct {
	pointer
	first, last           telem.TimeStamp
	loose, stale, guessed bool
}

// settle puts right the pointers of c that an old delete or a torn rewrite left wrong,
// and puts all in rising order of start. It needs the first and last stamp of each.
// Whole records come first: a torn one keeps only the time that they, and the torn ones
// before it, leave. A record from before a delete comes last.
func (h *handle) settle(c *clock) error {
	var (
		whole, torn []stretch
		err         error
	)
	for k, p := range c.ptrs {
		x := stretch{pointer: p, first: c.first[k], last: c.last[k]}
		if c.count(k) > 0 && p.start > 0 && p.start == x.first && p.end == x.last+1 {
			// The stamps at its place prove its time range.
			x.tear = 0
		}
		if x.tear > 0 {
			torn = append(torn, x)
			continue
		}
		if x, err = h.mend(c.key, c.ptrs, x); err != nil {
			return err
		}
		if x.start >= x.end {
			h.tornWarn(c.key, dropped, p)
			continue
		}
		whole = append(whole, x)
	}
	byStart := func(a, b stretch) int { return compareStart(a.pointer, b.pointer) }
	slices.SortStableFunc(whole, byStart)
	whole, old, err := h.retire(c.key, whole, torn)
	if err != nil {
		return err
	}
	if whole, err = h.unclash(c.key, whole); err != nil {
		return err
	}
	// One can keep a part on each side of another.
	slices.SortStableFunc(whole, byStart)
	all, err := h.keepRemains(c.key, whole, append(torn, old...), old)
	if err != nil {
		return err
	}
	slices.SortStableFunc(all, byStart)
	c.ptrs, c.first, c.last = c.ptrs[:0], c.first[:0], c.last[:0]
	for _, x := range all {
		c.ptrs = append(c.ptrs, x.pointer)
		c.loose, c.stale = append(c.loose, x.loose), append(c.stale, x.stale)
		c.guessed = append(c.guessed, x.guessed)
		c.first, c.last = append(c.first, x.first), append(c.last, x.last)
	}
	return nil
}

// keepRemains returns whole with the parts of each pointer of rest, in order, that
// whole and the pointers before it in rest leave. old are the pointers from before a
// delete.
func (h *handle) keepRemains(
	key uint32,
	whole, rest, old []stretch,
) ([]stretch, error) {
	held := make([]telem.TimeRange, len(whole))
	for i, x := range whole {
		held[i] = x.timeRange()
	}
	all := whole
	for _, x := range rest {
		parts, err := h.remains(key, held, old, x)
		if err != nil {
			return nil, err
		}
		switch {
		case len(parts) == 0:
			h.tornWarn(key, dropped, x.pointer)
		case len(parts) > 1 || parts[0].size != x.size:
			h.tornWarn(key, trimmed, x.pointer)
		}
		for _, part := range parts {
			held = claim(held, []telem.TimeRange{part.timeRange()})
		}
		all = append(all, parts...)
	}
	return all, nil
}

// mend returns x, a whole pointer of index key, with the start of 0 or the end of 1 ns
// that an old delete can store for the part that it keeps put right. ptrs are all the
// pointers of key.
func (h *handle) mend(key uint32, ptrs []pointer, x stretch) (stretch, error) {
	p := x.pointer
	switch {
	case p.start == 0 && p.size > 0 && x.last < x.end:
		x.guessed = true
		if x.first == 0 && noneBefore(ptrs, p) {
			return x, nil
		}
		return h.fromFirst(key, x)
	case p.start == 0 && p.size > 0:
		// Its last stamp lies past its end, so nothing proves a start.
		x.start = x.end
	case p.end == 1 && p.size == stampSize && x.first > 0:
		x.end = x.first + 1
	}
	return x, nil
}

// noneBefore reports whether no other pointer of ptrs starts before the end of p.
func noneBefore(ptrs []pointer, p pointer) bool {
	return !slices.ContainsFunc(ptrs, func(q pointer) bool {
		return q != p && q.size > 0 && q.start < p.end
	})
}

// retire splits whole, pointers of index key in rising order of start, into the ones to
// keep and the old ones from before a delete. A torn record can also be the piece that
// the delete left. One cut in its end has the place and the size of one write, so the
// stamps there give its time range.
func (h *handle) retire(
	key uint32,
	whole, torn []stretch,
) (kept, old []stretch, err error) {
	// at is the position in whole, or -1 for a torn record.
	type item struct {
		pointer
		at int
	}
	items := make([]item, 0, len(whole)+len(torn))
	for i, x := range whole {
		items = append(items, item{pointer: x.pointer, at: i})
	}
	for _, x := range torn {
		switch {
		case x.size == 0:
			continue
		case x.startTorn():
			if x, err = h.fromFirst(key, x); err != nil {
				return nil, nil, err
			}
		case x.tear <= fileAt:
			if x.first == 0 {
				continue
			}
			x.start, x.end = x.first, x.last+1
		case x.sizeTorn():
			// Only its first stamp surely lies in its bytes.
			x.size = stampSize
		default:
			continue
		}
		if x.start < x.end {
			items = append(items, item{pointer: x.pointer, at: -1})
		}
	}
	slices.SortStableFunc(items, func(a, b item) int {
		return compareStart(a.pointer, b.pointer)
	})
	ptrs := make([]pointer, len(items))
	for i, x := range items {
		ptrs[i] = x.pointer
	}
	before := set.New[int]()
	for i := range older(ptrs, clashes(ptrs)) {
		before.Add(items[i].at)
	}
	if len(before) == 0 {
		return whole, nil, nil
	}
	for i, x := range whole {
		if before.Contains(i) {
			x.stale = true
			old = append(old, x)
			continue
		}
		kept = append(kept, x)
	}
	return kept, old, nil
}

// fromFirst returns x, a pointer of index key, with its first good stamp as its start,
// or with its end as its start when it has none.
func (h *handle) fromFirst(key uint32, x stretch) (stretch, error) {
	if x.start = x.first; x.first != 0 {
		return x, nil
	}
	c := &clock{key: key, ptrs: []pointer{x.pointer}}
	_, s, ok, err := h.firstGood(c, 0, 1, c.count(0), 1, x.end-1)
	if err != nil {
		return stretch{}, err
	}
	if !ok {
		s = x.end
	}
	x.start, x.loose = s, true
	return x, nil
}

// unclash returns whole, pointers of index key in rising order of start, with the ones
// that share time or bytes cut to the stamps that each keeps.
func (h *handle) unclash(key uint32, whole []stretch) ([]stretch, error) {
	ptrs := make([]pointer, len(whole))
	for i, x := range whole {
		ptrs[i] = x.pointer
	}
	clash := clashes(ptrs)
	if len(clash) == 0 {
		return whole, nil
	}
	kept := shares(ptrs, clash)
	var out []stretch
	for i, x := range whole {
		trs, ok := kept[i]
		if !ok || len(trs) == 1 && trs[0] == x.timeRange() {
			out = append(out, x)
			continue
		}
		var bytes uint32
		for _, tr := range trs {
			part, ok, err := h.clip(key, x, tr)
			if err != nil {
				return nil, err
			}
			if ok {
				part.stale = true
				out, bytes = append(out, part), bytes+part.size
			}
		}
		switch bytes {
		case x.size:
		case 0:
			h.tornWarn(key, dropped, x.pointer)
		default:
			h.tornWarn(key, trimmed, x.pointer)
		}
	}
	return out, nil
}

// remains returns the parts of x, a torn or stale pointer of index key, that keep
// stamps in the time that held leaves. One cut in its start keeps each stamp at its
// place before its end, and claims no time before its first stamp that a pointer of old
// holds. Any other keeps the stamps in its time range.
func (h *handle) remains(
	key uint32,
	held []telem.TimeRange,
	old []stretch,
	x stretch,
) ([]stretch, error) {
	if x.startTorn() && x.size > 0 {
		y, err := h.fromFirst(key, x)
		if err != nil || y.start >= y.end {
			return nil, err
		}
		i := sort.Search(len(held), func(i int) bool { return held[i].Start > y.start })
		if x.start <= y.start && (i == 0 || x.start >= held[i-1].End) &&
			!slices.ContainsFunc(old, func(o stretch) bool {
				return o.start < y.start && o.end > x.start
			}) {
			y.start = x.start
		}
		x = y
	}
	var parts []stretch
	for _, tr := range outside(held, x.timeRange()) {
		if tr == x.timeRange() && x.first >= tr.Start &&
			(x.tear <= endAt || x.last < tr.End) {
			return []stretch{x}, nil
		}
		part, ok, err := h.clip(key, x, tr)
		if err != nil {
			return nil, err
		}
		if ok {
			parts = append(parts, part)
		}
	}
	return parts, nil
}

// clip returns x, a pointer of index key, with only its stamps in tr, and with the lost
// ones that can be in tr. ok is false when it has none. A pointer with no stamps stays
// as a mark over tr.
func (h *handle) clip(
	key uint32,
	x stretch,
	tr telem.TimeRange,
) (_ stretch, ok bool, err error) {
	if x.size > 0 {
		if x, ok, err = h.clipStamps(key, x, tr); err != nil || !ok {
			return stretch{}, false, err
		}
	}
	if x.start, x.end = tr.Start, tr.End; x.size == 0 {
		// The bounds of a mark are its range.
		x.first, x.last = x.start, x.end-1
	}
	return x, true, nil
}

// clipStamps is clip for an x with stamps. It leaves the time range of x as it is.
func (h *handle) clipStamps(
	key uint32,
	x stretch,
	tr telem.TimeRange,
) (_ stretch, ok bool, err error) {
	if x.first >= tr.End || x.first < tr.Start && x.last < tr.Start {
		return stretch{}, false, nil
	}
	if x.first < tr.Start && (x.first != 0 || x.start < tr.Start) {
		g, err := h.searchIn(key, x, tr.Start)
		if err != nil || g.next >= tr.End {
			return stretch{}, false, err
		}
		n := g.lost()
		if g.last == 0 {
			// The first stamp is lost too.
			n++
		}
		if x.first = g.next; n > 0 {
			x.first, x.loose = 0, true
		}
		x.offset += (g.after - n) * stampSize
		x.size -= (g.after - n) * stampSize
	}
	if x.last >= tr.End {
		g, err := h.searchIn(key, x, tr.End)
		if err != nil || g.last == 0 {
			return stretch{}, false, err
		}
		x.size, x.last = (g.before+1)*stampSize, g.last
		// Nothing tells how many of the lost stamps are in tr.
		x.cut = x.cut || g.lost() > 0
	}
	return x, true, nil
}

// searchIn returns the bracket of t in x, a pointer of index key whose first stamp is
// below t, and whose last one is not.
func (h *handle) searchIn(key uint32, x stretch, t telem.TimeStamp) (bracket, error) {
	c := &clock{
		key:  key,
		ptrs: []pointer{x.pointer},
		last: []telem.TimeStamp{x.last},
	}
	return h.search(c, 0, 0, x.first, t)
}
