// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert

import (
	"sort"

	"github.com/synnaxlabs/x/telem"
)

// stampAt returns the stamp at position pos of pointer k of the index, or zero for a
// lost one.
func (s *splitter) stampAt(k int, pos uint32) (telem.TimeStamp, error) {
	switch {
	case pos >= s.c.count(k):
		return 0, nil
	case pos == s.c.count(k)-1:
		return s.c.last[k], nil
	}
	return s.h.stamp(s.c, k, pos)
}

// balance is how many stamps the time range of a data pointer holds, beside its
// samples.
type balance int8

const (
	// fewer is a range with fewer stamps than samples, or one where a lost block or a
	// missing pointer can hide that.
	fewer balance = iota
	equal
	// more is a range with more stamps than samples, or one where a lost block can hide
	// that.
	more
)

// compare returns the number of samples of d, which starts at from, and compares the
// stamps in its time range with them.
func (s *splitter) compare(d pointer, from spot) (n uint32, _ balance, err error) {
	if n, err = s.samples(d); err != nil {
		return 0, fewer, err
	}
	if n == 0 {
		return 0, more, nil
	}
	if from.lost > 0 && from.first != d.start {
		return n, fewer, nil
	}
	k, pos, ok := s.c.at(from.k, from.pos, n-1)
	if !ok {
		return n, fewer, nil
	}
	last, err := s.stampAt(k, pos)
	switch {
	case err != nil:
		return 0, fewer, err
	case last == 0:
		how, err := s.compareLost(d, k, pos)
		if err != nil {
			return 0, fewer, err
		}
		return n, how, nil
	case last >= d.end:
		return n, fewer, nil
	case last == d.end-1:
		return n, equal, nil
	}
	if k, pos, ok = s.c.at(k, pos, 1); !ok {
		return n, equal, nil
	}
	next, err := s.stampAt(k, pos)
	if err != nil {
		return 0, fewer, err
	}
	if next == 0 || next >= d.end {
		return n, equal, nil
	}
	return n, more, nil
}

// compareLost is compare for a d whose last sample falls on a lost stamp, position pos
// of pointer k. The stamp 1 ns before the end of d is in the same block of lost stamps,
// so only an end of that block tells the count.
func (s *splitter) compareLost(d pointer, k int, pos uint32) (balance, error) {
	c := s.c
	if pos+1 == c.end(k) && c.ptrs[k].end == d.end {
		return equal, nil
	}
	if pos == 0 {
		// A pointer that starts 1 ns before the end of d starts at the last stamp of d.
		if c.ptrs[k].start == d.end-1 {
			return equal, nil
		}
		return fewer, nil
	}
	prev, err := s.stampAt(k, pos-1)
	if err != nil || prev == 0 || prev >= d.end-1 {
		return fewer, err
	}
	nk, npos, ok := c.at(k, pos, 1)
	if !ok {
		return more, nil
	}
	next, err := s.stampAt(nk, npos)
	if err != nil {
		return fewer, err
	}
	if next < d.end {
		return more, nil
	}
	return equal, nil
}

// below returns the position of the last stamp below time t. ok is false when there is
// none, or when nothing tells where it is.
func (s *splitter) below(t telem.TimeStamp) (k int, pos uint32, ok bool, err error) {
	c := s.c
	k = sort.Search(len(c.ptrs), func(i int) bool { return c.ptrs[i].start >= t }) - 1
	for k >= 0 && c.count(k) > 0 && c.first[k] >= t {
		if c.cutTail[k] > 0 {
			// A lost stamp of k can be below t.
			return 0, 0, false, nil
		}
		k--
	}
	switch {
	case k < 0 || c.count(k) == 0:
		return 0, 0, false, nil
	case t > c.last[k]:
		ok = !c.uncounted[k] && (c.tail[k] == 0 || t >= c.ptrs[k].end)
		return k, c.end(k) - 1, ok, nil
	}
	g, err := s.h.search(c, k, c.cut[k], c.first[k], t)
	if err != nil {
		return 0, 0, false, err
	}
	return k, g.before, g.lost() == 0, nil
}

// before returns d with only its samples before time t and before offset end of its old
// file, counted from its start. ok is false when none of them has a stamp, or when
// nothing tells which stamps time them. It stops at a hole in the index.
func (s *splitter) before(
	d pointer,
	t telem.TimeStamp,
	end uint32,
) (_ pointer, ok bool, err error) {
	from, err := s.start(d.start)
	if err != nil || from.k == len(s.c.ptrs) || from.first != d.start &&
		(from.lost > 0 || s.c.stale[from.k] || !s.c.covered(d.start, from)) {
		return pointer{}, false, err
	}
	if t = min(t, d.end); from.first >= t {
		return pointer{}, false, nil
	}
	if k, ok := s.c.hole(from.k, t); ok {
		t = s.c.ptrs[k].end
	}
	k, pos, ok, err := s.below(t)
	// A lost stamp after the last known one can only repeat it when the pointer ends
	// 1 ns after it, so the known ones still limit the count.
	ok = ok || s.c.uncounted[k] && min(t, s.c.ptrs[k].end) == s.c.last[k]+1
	if err != nil || !ok {
		return pointer{}, false, err
	}
	n, ok := s.c.distance(from.k, from.pos, k, pos)
	if !ok {
		return pointer{}, false, nil
	}
	got, size, err := s.span(d.file, d.offset, end, n)
	if err != nil || got == 0 {
		return pointer{}, false, err
	}
	d.end, d.size, d.cut = t, size, got < n
	if got == n {
		return d, true, nil
	}
	// The bytes end first, so d ends at the stamp of its last sample. Lost stamps after
	// it, or good ones past a cut that repeat it, can take that stamp, so d can have
	// fewer samples than stamps.
	k, pos, _ = s.c.at(from.k, from.pos, got-1)
	last, err := s.stampAt(k, pos)
	if err != nil {
		return pointer{}, false, err
	}
	if last != 0 {
		d.end = max(last, d.start) + 1
		if nk, npos, ok := s.c.at(from.k, from.pos, got); ok {
			next, err := s.stampAt(nk, npos)
			if err != nil {
				return pointer{}, false, err
			}
			d.cut = next == 0 || next <= last && npos >= s.c.cut[nk]
		}
		return d, true, nil
	}
	// The stamp of the last sample is lost.
	if d.end, err = s.nextGood(k, pos, d.start, t); err != nil {
		return pointer{}, false, err
	}
	return d, true, nil
}

// nextGood returns the first good stamp after position pos of pointer k that is above
// start and below t, or t when there is none.
func (s *splitter) nextGood(
	k int,
	pos uint32,
	start, t telem.TimeStamp,
) (telem.TimeStamp, error) {
	if pos+1 < s.c.count(k) {
		_, next, ok, err := s.h.firstGood(s.c, k, pos+1, s.c.count(k), start+1, t-1)
		if err != nil {
			return 0, err
		}
		if ok {
			return next, nil
		}
	}
	for j := k + 1; j < len(s.c.ptrs) && s.c.ptrs[j].start < t; j++ {
		if s.c.cut[j] < s.c.count(j) {
			if next := s.c.first[j]; next > start && next < t {
				return next, nil
			}
			break
		}
	}
	return t, nil
}

// after returns d with only its samples from time t and from offset off of its old file
// on, counted from its end: its last sample takes the last stamp before its end. ok is
// false when none of them has a stamp, or when nothing tells which stamps time them. It
// stops at a hole in the index.
func (s *splitter) after(
	d pointer,
	t telem.TimeStamp,
	off uint32,
) (_ pointer, ok bool, err error) {
	end := d.offset + d.size
	if off >= end || d.cut {
		return pointer{}, false, nil
	}
	skip, size, err := s.span(d.file, d.offset, off, off-d.offset)
	if err != nil || d.offset+size != off {
		return pointer{}, false, err
	}
	n, _, err := s.span(d.file, off, end, end-off)
	if err != nil || n == 0 {
		return pointer{}, false, err
	}
	low, err := s.start(t)
	if err != nil || low.k == len(s.c.ptrs) {
		return pointer{}, false, err
	}
	k, pos, ok, err := s.below(d.end)
	if err != nil || !ok {
		return pointer{}, false, err
	}
	if p := s.c.ptrs[k]; p.end < d.end && (k+1 == len(s.c.ptrs) ||
		s.c.ptrs[k+1].start >= d.end || !s.c.joined(k+1)) {
		return pointer{}, false, nil
	}
	m, ok := s.c.distance(low.k, low.pos, k, pos)
	if !ok {
		return pointer{}, false, nil
	}
	first, got, err := s.back(k, pos, min(n, m))
	if err != nil || got == 0 || first >= d.end {
		return pointer{}, false, err
	}
	if _, size, err = s.span(d.file, d.offset, end, skip+n-got); err != nil {
		return pointer{}, false, err
	}
	d.start, d.offset, d.size = first, d.offset+size, d.size-size
	return d, d.size > 0, nil
}

// back returns the first of the n stamps up to position pos of pointer k, that one
// included, and how many it found. It stops at a hole in the index, and finds none when
// the first one is lost.
func (s *splitter) back(
	k int,
	pos, n uint32,
) (first telem.TimeStamp, got uint32, err error) {
	c := s.c
	for n > got {
		step := min(n-got, pos-c.cut[k]+1)
		got, pos = got+step, pos-step+1
		if n == got || pos > 0 || k == 0 || !c.joined(k) {
			break
		}
		k--
		pos = c.end(k) - 1
	}
	if got == 0 {
		return 0, 0, nil
	}
	if first, err = s.stampAt(k, pos); err != nil || first == 0 {
		return 0, 0, err
	}
	return first, got, nil
}

// endsAt reports whether the last stamp before t is 1 ns before it, as the old layout
// ends a pointer.
func (s *splitter) endsAt(t telem.TimeStamp) (bool, error) {
	k, pos, ok, err := s.below(t)
	if err != nil || !ok {
		return false, err
	}
	last, err := s.stampAt(k, pos)
	if err != nil {
		return false, err
	}
	return last == t-1, nil
}

// reaches reports whether t, the end of a data pointer, is 1 ns after a stamp, a stamp,
// or the end of an index pointer that covers it. Only a pointer with a start of zero
// needs that: an old delete can also end a good one where it took the whole index
// pointer, so that the index holds nothing there.
func (s *splitter) reaches(t telem.TimeStamp) (bool, error) {
	c := s.c
	i := sort.Search(len(c.ptrs), func(i int) bool { return c.ptrs[i].end >= t })
	if i == len(c.ptrs) || c.ptrs[i].start >= t {
		return false, nil
	}
	if c.ptrs[i].end == t {
		return true, nil
	}
	if ok, err := s.endsAt(t); err != nil || ok {
		return ok, err
	}
	next, err := s.start(t)
	return err == nil && next.k < len(c.ptrs) && next.lost == 0 && next.first == t, err
}
