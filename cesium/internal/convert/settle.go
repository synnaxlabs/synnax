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
	"cmp"
	"slices"
	"sort"

	"github.com/synnaxlabs/x/telem"
)

// settle places the data pointers ptrs that an old delete left with no start or no end,
// cuts the whole records that cross a gap in the index or share time or bytes, and
// returns all of ptrs in rising order of time. It leaves the torn records as they are,
// for repair.
func (s *splitter) settle(ptrs []pointer) ([]pointer, error) {
	var zero, single []pointer
	s.whole = make([]pointer, 0, len(ptrs))
	for _, p := range ptrs {
		switch {
		case p.tear > 0:
			s.torn = append(s.torn, p)
		case p.end == 1 && p.start > 1:
			single = append(single, p)
		case p.start >= p.end:
			s.h.tornWarn(s.key, dropped, p)
		case p.start == 0:
			zero = append(zero, p)
		default:
			s.whole = append(s.whole, p)
		}
	}
	slices.SortStableFunc(s.whole, compareStart)
	if err := s.placeOpen(zero, single); err != nil {
		return nil, err
	}
	s.bytes = outerBytes(s.whole)
	if err := s.cutGaps(); err != nil {
		return nil, err
	}
	if err := s.unclash(); err != nil {
		return nil, err
	}
	s.held = make([]telem.TimeRange, len(s.whole))
	for i, p := range s.whole {
		s.held[i] = p.timeRange()
	}
	if len(s.torn) == 0 {
		return s.whole, nil
	}
	all := append(slices.Clone(s.whole), s.torn...)
	slices.SortStableFunc(all, func(a, b pointer) int {
		return cmp.Compare(a.timeKey(), b.timeKey())
	})
	return all, nil
}

// placeOpen adds to whole, in order, each pointer of zero, with a start of zero, and of
// single, with an end of 1 ns, that the index places. It logs the others.
func (s *splitter) placeOpen(zero, single []pointer) error {
	add := func(p, q pointer, ok bool) {
		if !ok {
			s.h.tornWarn(s.key, dropped, p)
			return
		}
		at, _ := slices.BinarySearchFunc(s.whole, q, compareStart)
		s.whole = slices.Insert(s.whole, at, q)
	}
	for _, p := range zero {
		q, ok, err := s.fromZero(p)
		if err != nil {
			return err
		}
		add(p, q, ok)
	}
	for _, p := range single {
		q, ok, err := s.single(p)
		if err != nil {
			return err
		}
		add(p, q, ok)
	}
	return nil
}

// timeKey is the time that orders p among pointers that share no time. A start from
// another write does not.
func (p pointer) timeKey() telem.TimeStamp {
	if p.startTorn() {
		return p.end - 1
	}
	return p.start
}

// fromZero returns d, a whole record with a start of zero, with its true start. Where
// no stamp is at zero, an old delete stored that start for the part that it kept after
// the deleted range, so the samples of d take the last stamps before its end. ok is
// false when the index does not hold a stamp for each of them.
func (s *splitter) fromZero(d pointer) (_ pointer, ok bool, err error) {
	from, err := s.start(d.start)
	if err != nil || from.k == len(s.c.ptrs) {
		return pointer{}, false, err
	}
	if from.first == 0 && from.lost == 0 {
		return d, true, nil
	}
	if ok, err = s.reaches(d.end); err != nil || !ok {
		return pointer{}, false, err
	}
	p, ok, err := s.after(d, d.start, d.offset)
	if err != nil {
		return pointer{}, false, err
	}
	return p, ok && p.offset == d.offset, nil
}

// single returns d, a whole record with an end of 1 ns, which an old delete can store
// for a part of one sample. That sample takes the first stamp at or after the start. ok
// is false when d holds more samples, when the index can lack a stamp before that one,
// or when another record holds it.
func (s *splitter) single(d pointer) (_ pointer, ok bool, err error) {
	from, err := s.start(d.start)
	if err != nil || from.k == len(s.c.ptrs) || from.lost > 0 ||
		!s.c.covered(d.start, from) {
		return pointer{}, false, err
	}
	i := sort.Search(len(s.whole), func(i int) bool {
		return s.whole[i].start > from.first
	})
	if i > 0 && s.whole[i-1].end > from.first || s.tornHolds(from.first) {
		return pointer{}, false, nil
	}
	_, size, err := s.span(d.file, d.offset, d.offset+d.size, 1)
	if err != nil || size == 0 || size != d.size {
		return pointer{}, false, err
	}
	d.start, d.end = from.first, from.first+1
	return d, true, nil
}

// tornHolds reports whether a torn record holds t in the time range that it stores,
// which can come from two writes.
func (s *splitter) tornHolds(t telem.TimeStamp) bool {
	return slices.ContainsFunc(s.torn, func(p pointer) bool {
		return p.timeRange().ContainsStamp(t)
	})
}

// cutGaps cuts each pointer of whole that crosses a gap in the index to its samples
// before that gap, where those have a place.
func (s *splitter) cutGaps() error {
	parts := make(map[int][]pointer)
	for i, p := range s.whole {
		t, ok := s.c.gap(p.timeRange())
		if !ok {
			continue
		}
		q, ok, err := s.before(p, t, p.offset+p.size)
		if err != nil {
			return err
		}
		if ok {
			parts[i] = []pointer{q}
		}
	}
	s.replace(parts)
	return nil
}

// cutOlder cuts each pointer of clash from before a delete, whose samples its stamps do
// not count, to its samples on each side of the pieces that the delete left and that
// their stamps count.
func (s *splitter) cutOlder(clash []int) error {
	parts := make(map[int][]pointer)
	for i, pieces := range older(s.whole, clash) {
		p := s.whole[i]
		if ok, err := s.fits(p); err != nil {
			return err
		} else if ok {
			continue
		}
		high, low := p.end, p.start
		end, off := p.offset+p.size, p.offset
		for _, j := range pieces {
			q := s.whole[j]
			ok, err := s.fits(q)
			if err != nil {
				return err
			}
			if ok {
				high, low = min(high, q.start), max(low, q.end)
				end, off = min(end, q.offset), max(off, q.offset+q.size)
			}
		}
		if high == p.end {
			continue
		}
		var err error
		if parts[i], err = s.sides(p, high, end, low, off); err != nil {
			return err
		}
	}
	s.replace(parts)
	return nil
}

// fits reports whether p starts at a stamp and holds as many samples as its range has
// stamps, with no hole in the index there.
func (s *splitter) fits(p pointer) (bool, error) {
	from, err := s.start(p.start)
	if err != nil || from.k == len(s.c.ptrs) || from.first != p.start {
		return false, err
	}
	if _, holed := s.c.hole(from.k, p.end); holed {
		return false, nil
	}
	_, how, err := s.compare(p, from)
	return how == equal, err
}

// unclash cuts the pointers of whole that share time or bytes to the samples that each
// keeps. An overlap stops the count of the samples on each side of it.
func (s *splitter) unclash() error {
	for _, cut := range []func(clash []int) error{s.cutOlder, s.cutBytes, s.cutTimes} {
		clash := clashes(s.whole)
		if len(clash) == 0 {
			return nil
		}
		if err := cut(clash); err != nil {
			return err
		}
	}
	return nil
}

// cutBytes cuts each pointer of clash to its samples on each side of the bytes that two
// of them claim for other times.
func (s *splitter) cutBytes(clash []int) error {
	bytes, err := s.contested(clash)
	if err != nil || len(bytes) == 0 {
		return err
	}
	parts := make(map[int][]pointer, len(clash))
	for _, i := range clash {
		p := s.whole[i]
		end, off := p.offset+p.size, p.offset
		for _, q := range bytes {
			if sharesBytes(p, q) {
				end, off = min(end, q.offset), max(off, q.offset+q.size)
			}
		}
		if off == p.offset {
			continue
		}
		if parts[i], err = s.sides(p, p.end, end, p.start, off); err != nil {
			return err
		}
	}
	s.replace(parts)
	return nil
}

// cutTimes cuts each pointer of clash to its samples on each side of the time that it
// loses to another one, as shares gives it.
func (s *splitter) cutTimes(clash []int) (err error) {
	parts := make(map[int][]pointer, len(clash))
	for i, trs := range shares(s.whole, clash) {
		p := s.whole[i]
		if len(trs) == 1 && trs[0] == p.timeRange() {
			continue
		}
		// No part stays where the first or the last one does not.
		high, low := p.start, p.end
		if len(trs) > 0 && trs[0].Start == p.start {
			high = trs[0].End
		}
		if len(trs) > 0 && trs[len(trs)-1].End == p.end {
			low = trs[len(trs)-1].Start
		}
		if parts[i], err = s.sides(
			p,
			high,
			p.offset+p.size,
			low,
			p.offset,
		); err != nil {
			return err
		}
	}
	s.replace(parts)
	return nil
}

// sides returns the samples of p before time high and before offset end of its old
// file, counted from its start, and those from time low and from offset off on, counted
// from its end.
func (s *splitter) sides(
	p pointer,
	high telem.TimeStamp,
	end uint32,
	low telem.TimeStamp,
	off uint32,
) ([]pointer, error) {
	var parts []pointer
	if high > p.start && end > p.offset {
		a, ok, err := s.before(p, high, end)
		if err != nil {
			return nil, err
		}
		if ok {
			parts = append(parts, a)
		}
	}
	if low >= p.end || off >= p.offset+p.size {
		return parts, nil
	}
	ok, err := s.endsAt(p.end)
	if err != nil {
		return nil, err
	}
	if !ok {
		return parts, nil
	}
	b, ok, err := s.after(p, low, off)
	if err != nil {
		return nil, err
	}
	if ok {
		parts = append(parts, b)
	}
	return parts, nil
}

// replace puts the pointers of parts in the place of the ones at their positions in
// whole, in rising order of start, and logs each cut.
func (s *splitter) replace(parts map[int][]pointer) {
	if len(parts) == 0 {
		return
	}
	out := make([]pointer, 0, len(s.whole)+len(parts))
	for i, p := range s.whole {
		ps, ok := parts[i]
		if !ok {
			out = append(out, p)
			continue
		}
		s.logCut(p, ps...)
		out = append(out, ps...)
	}
	slices.SortStableFunc(out, compareStart)
	s.whole = out
}

// contested returns the bytes that two pointers of clash claim for other times, in
// rising order, as after a compaction of the old layout, which moved the bytes.
func (s *splitter) contested(clash []int) ([]pointer, error) {
	order := slices.Clone(clash)
	slices.SortFunc(order, func(i, j int) int {
		return compareBytes(s.whole[i], s.whole[j])
	})
	var bytes []pointer
	last := s.whole[order[0]]
	for _, i := range order[1:] {
		b := s.whole[i]
		end := min(last.offset+last.size, b.offset+b.size)
		if sharesBytes(last, b) {
			same, err := s.agree(last, b)
			if err != nil {
				return nil, err
			}
			if !same {
				bytes = append(
					bytes,
					pointer{file: b.file, offset: b.offset, size: end - b.offset},
				)
			}
		}
		if last.file != b.file || b.offset+b.size > end {
			last = b
		}
	}
	return bytes, nil
}

// agree reports whether a and b, which share bytes, give them the same stamps. b does
// not start before a in their file.
func (s *splitter) agree(a, b pointer) (bool, error) {
	if a.start == b.start {
		return a.offset == b.offset, nil
	}
	n, size, err := s.span(a.file, a.offset, b.offset, b.offset-a.offset)
	if err != nil || a.offset+size != b.offset {
		return false, err
	}
	from, err := s.start(a.start)
	if err != nil || from.k == len(s.c.ptrs) {
		return false, err
	}
	to, err := s.start(b.start)
	if err != nil {
		return false, err
	}
	k, pos, ok := s.c.at(from.k, from.pos, n)
	return ok && from.lost == 0 && to.lost == 0 && k == to.k && pos == to.pos, nil
}
