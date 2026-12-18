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
	"encoding/binary"
	"slices"
	"sort"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// stampSize is the size of a stamp.
const stampSize = 8

// prefixSize is the size of the length prefix of a variable-type sample.
const prefixSize = 4

// clock is an old index: its pointers in time order, and the stamps of each. A pointer
// with no stamps stays as a mark over its time range, so that data samples never take
// the stamps of a later pointer.
type clock struct {
	key  uint32
	ptrs []pointer
	// nums holds the alignment number of each pointer.
	nums []uint32
	// first holds the first stamp of each pointer past its cut, and last its last one.
	first, last []telem.TimeStamp
	// tail is the number of lost stamps after the last one of each pointer. uncounted
	// is true where a pointer lost stamps there and nothing tells how many.
	tail      []uint32
	uncounted []bool
	// cut is the number of first stamps of each pointer below the start of the first
	// pointer, or at or below the last stamp of a pointer before it. cutFirst is the
	// first of them. cutLast is the last good one, or zero with none, and cutTail is
	// the number of lost ones after it.
	cut, cutTail      []uint32
	cutFirst, cutLast []telem.TimeStamp
}

// count returns the number of stamps of pointer k.
func (c *clock) count(k int) uint32 { return c.ptrs[k].size / stampSize }

// end returns the number of stamps that pointer k held with its lost tail.
func (c *clock) end(k int) uint32 { return c.count(k) + c.tail[k] }

// joined reports whether pointer k starts at the end of the one before it, whose stamps
// are counted, so no stamp is missing between the two.
func (c *clock) joined(k int) bool {
	return !c.uncounted[k-1] && c.ptrs[k-1].end == c.ptrs[k].start
}

// mark empties pointer k, which keeps its time range as a mark with no stamps. Its last
// stamp is never below the last stamp before it, so the last stamps stay in order.
func (c *clock) mark(k int, prev telem.TimeStamp) {
	p := c.ptrs[k]
	c.ptrs[k].size, c.first[k], c.last[k] = 0, p.start, max(p.end-1, prev)
	c.uncounted[k], c.tail[k] = true, 0
}

// indexes reads the first and last stamp of each pointer of each index, readWidth
// indexes at a time. Then it gives each pointer the next alignment number, in rising
// order of key and then of time, and adds it.
func (r *reader) indexes() error {
	var clocks []*clock
	for _, ch := range r.channels {
		if ch.IsIndex {
			key := ch.Key
			ptrs := r.ptrs[key]
			c := &clock{
				key:   key,
				ptrs:  ptrs,
				first: make([]telem.TimeStamp, len(ptrs)),
				last:  make([]telem.TimeStamp, len(ptrs)),
			}
			r.clocks[key], clocks = c, append(clocks, c)
		}
	}
	if err := each(len(clocks), func(i int) error {
		h := &handle{fs: r.FS, w: r.w}
		err := h.bounds(clocks[i])
		if err == nil {
			err = h.cuts(clocks[i])
		}
		return errors.Join(err, h.close())
	}); err != nil {
		return err
	}
	for _, c := range clocks {
		for k, p := range c.ptrs {
			if p.size == 0 {
				c.nums = append(c.nums, 0)
				continue
			}
			c.nums = append(c.nums, uint32(r.next))
			n := c.cut[k]
			if n > 0 {
				r.warnCut(c, k)
			}
			if n < c.count(k) {
				r.add(c.key, p.file, state.Pointer{
					First:     c.first[k],
					Last:      c.last[k],
					Alignment: telem.NewAlignment(uint32(r.next), n),
					Offset:    p.offset + n*stampSize,
					Length:    p.size - n*stampSize,
					Samples:   c.count(k) - n,
				})
			}
			r.next++
		}
	}
	return nil
}

// bounds reads the first and last stamp of each pointer of c, in file-offset order
// within each old file, then checks them. A mark takes the bounds of its time range.
func (h *handle) bounds(c *clock) error {
	order := make([]int, len(c.ptrs))
	for k := range order {
		order[k] = k
	}
	slices.SortFunc(order, func(a, b int) int {
		return cmp.Or(
			cmp.Compare(c.ptrs[a].file, c.ptrs[b].file),
			cmp.Compare(c.ptrs[a].offset, c.ptrs[b].offset),
		)
	})
	var err error
	for _, k := range order {
		if c.count(k) == 0 {
			c.first[k], c.last[k] = c.ptrs[k].start, c.ptrs[k].end-1
			continue
		}
		if c.first[k], err = h.stamp(c, k, 0); err != nil {
			return err
		}
		if c.last[k], err = h.stamp(c, k, c.count(k)-1); err != nil {
			return err
		}
	}
	return h.check(c)
}

// empty empties pointer k of c into a mark over its time range, and warns why.
func (h *handle) empty(c *clock, k int, why string) {
	p := c.ptrs[k]
	h.w.warn(
		c.key,
		why,
		zap.String("file", fileName(c.key, p.file)),
		zap.Uint32("offset", p.offset),
		zap.Uint32("stamps", c.count(k)),
		zap.Stringer("start", p.start),
		zap.Stringer("end", p.end),
	)
	c.mark(k, 0)
}

// trim cuts pointer k of c after its last good stamp from low up to its end, and warns
// of the cut. low is the first stamp of k when that one is good. Otherwise, a pointer
// with no good stamp after its first loses every stamp.
func (h *handle) trim(c *clock, k int, low telem.TimeStamp) error {
	p, n := c.ptrs[k], c.count(k)
	at, last, err := h.lastGood(c, k, 0, n-1, low, p.end-1)
	if err != nil {
		return err
	}
	// The old file holds a tail that reads as zeros, so the record has the right size.
	// A record with any other bad last stamp can have any size.
	uncounted, kept := p.cut || c.last[k] != 0, at+1
	if at == 0 && low != c.first[k] {
		kept = 0
		h.empty(
			c,
			k,
			"emptied a pointer of an index whose first stamp is below its time range, "+
				"which a crash left unwritten, with the data that it times",
		)
	} else {
		h.w.warn(
			c.key,
			"cut a pointer of an index after its last stamp that rises inside its "+
				"time range",
			zap.String("file", fileName(c.key, p.file)),
			zap.Uint32("offset", p.offset),
			zap.Uint32("stamps", n),
			zap.Uint32("kept", kept),
		)
		c.ptrs[k].size, c.last[k] = kept*stampSize, last
	}
	if c.uncounted[k] = uncounted; !uncounted {
		c.tail[k] = n - kept
	}
	return nil
}

// check checks the first and last stamp of each pointer of c against its time range.
// The old layout checks the first commit after a roll only against the start of the
// new file, so a clock that jumps back after a roll writes stamps below that start,
// and cuts removes those that do not rise. A pointer loses every stamp when its first
// one is at or past its end, or when a crash left its first one below the start of the
// first pointer and no later one inside its range. A pointer whose last stamp is at or
// past its end, or does not rise, is cut after its last stamp that rises below its end.
func (h *handle) check(c *clock) error {
	c.uncounted = make([]bool, len(c.ptrs))
	c.tail = make([]uint32, len(c.ptrs))
	for k, p := range c.ptrs {
		if c.uncounted[k] = p.cut || c.count(k) == 0; c.count(k) == 0 {
			continue
		}
		crashed := c.first[k] < c.ptrs[0].start &&
			(c.last[k] < p.start || c.last[k] >= p.end)
		var err error
		switch {
		case c.first[k] >= p.end:
			h.empty(
				c,
				k,
				"emptied a pointer of an index whose first stamp is at or past the "+
					"end of its time range, with the data that it times",
			)
		case crashed:
			err = h.trim(c, k, p.start)
		case c.last[k] < c.first[k] || c.last[k] >= p.end:
			err = h.trim(c, k, c.first[k])
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// cuts sets the cut of each pointer of c: its first stamps below the start of the first
// pointer, or at or below the last stamp of the pointers before it, which a writer
// wrote again in a new file after a roll. A pointer whose own range starts at or below
// that last stamp loses every stamp, since no cut can place it. Marks hold no stamps
// and take no part.
func (h *handle) cuts(c *clock) error {
	c.cut = make([]uint32, len(c.ptrs))
	c.cutTail = make([]uint32, len(c.ptrs))
	c.cutFirst = make([]telem.TimeStamp, len(c.ptrs))
	c.cutLast = make([]telem.TimeStamp, len(c.ptrs))
	if len(c.ptrs) == 0 {
		return nil
	}
	var (
		prev  telem.TimeStamp
		found bool
		// next is the lowest stamp that stays.
		next = c.ptrs[0].start
	)
	for k, p := range c.ptrs {
		if c.count(k) == 0 {
			if found {
				c.last[k] = max(c.last[k], prev)
			}
			continue
		}
		switch {
		case c.first[k] >= next:
		case p.start < next:
			h.emptyLate(c, k, prev)
			continue
		case c.last[k] < next:
			c.cutFirst[k], c.cutLast[k] = c.first[k], c.last[k]
			c.cut[k], c.last[k] = c.count(k), prev
		default:
			g, err := h.search(c, k, 0, c.first[k], next)
			if err != nil {
				return err
			}
			c.cutFirst[k], c.cutLast[k], c.cutTail[k] = c.first[k], g.last, g.lost()
			if g.last == 0 {
				// The first stamp is lost too.
				c.cutTail[k]++
			}
			c.cut[k], c.first[k] = g.after, g.next
		}
		prev, found = max(prev, c.last[k]), true
		next = max(next, prev+1)
	}
	return nil
}

// emptyLate empties pointer k of c, whose time range starts at or below prev, the last
// stamp before it, into a mark, and warns why.
func (h *handle) emptyLate(c *clock, k int, prev telem.TimeStamp) {
	p := c.ptrs[k]
	h.w.warn(
		c.key,
		"emptied a pointer of an index whose time range starts at or below the last "+
			"stamp before it, with the data that it times",
		zap.String("file", fileName(c.key, p.file)),
		zap.Uint32("offset", p.offset),
		zap.Uint32("stamps", c.count(k)),
		zap.Stringer("start", p.start),
		zap.Stringer("end", p.end),
		zap.Stringer("last", prev),
	)
	c.mark(k, prev)
}

// warnCut logs the cut of pointer k of c, with the keys that c times and the time range
// of the stamps cut.
func (r *reader) warnCut(c *clock, k int) {
	var keys []uint32
	for _, ch := range r.channels {
		if !ch.IsIndex && ch.Index == c.key {
			keys = append(keys, ch.Key)
		}
	}
	r.w.warn(
		c.key,
		"cut the samples of an old file whose stamps are below the start of the index "+
			"or at or below a stamp before them",
		zap.Stringer("start", c.cutFirst[k]),
		zap.Stringer("end", c.cutLast[k]),
		zap.Uint32s("keys", keys),
		zap.String("file", fileName(c.key, c.ptrs[k].file)),
		zap.Uint32("samples", c.cut[k]),
	)
}

// stamp reads the stamp at position pos of pointer k of c.
func (h *handle) stamp(c *clock, k int, pos uint32) (telem.TimeStamp, error) {
	ts, err := h.stamps(c, k, pos, 1)
	if err != nil {
		return 0, err
	}
	return ts[0], nil
}

// stamps reads n stamps from position pos of pointer k of c.
func (h *handle) stamps(c *clock, k int, pos, n uint32) ([]telem.TimeStamp, error) {
	p := c.ptrs[k]
	b, err := h.read(
		c.key,
		p.file,
		int64(p.offset)+int64(pos)*stampSize,
		int(n)*stampSize,
	)
	if err != nil {
		return nil, err
	}
	ts := make([]telem.TimeStamp, n)
	for i := range ts {
		ts[i] = telem.TimeStamp(binary.LittleEndian.Uint64(b[i*stampSize:]))
	}
	return ts, nil
}

// gap is where a search for a time ends in a pointer of an index. before is the
// position of the last good stamp before the time, and last is that stamp. after is the
// position of the first good stamp at or after the time, and next is that stamp. The
// stamps between the two positions are lost.
type gap struct {
	before, after uint32
	last, next    telem.TimeStamp
}

// lost returns the number of lost stamps in g.
func (g gap) lost() uint32 { return g.after - g.before - 1 }

// search returns the gap of t in pointer k of c after position lo, whose stamp is low.
// low must be below t, and the last stamp of k at or above t.
func (h *handle) search(
	c *clock,
	k int,
	lo uint32,
	low, t telem.TimeStamp,
) (gap, error) {
	g := gap{before: lo, last: low, after: c.count(k) - 1, next: c.last[k]}
	// Every stamp from end up to g.after is lost.
	for end := g.after; g.before+1 < end; {
		mid := (g.before + 1 + end) / 2
		pos, s, ok, err := h.firstGood(c, k, mid, end, g.last, g.next)
		switch {
		case err != nil:
			return gap{}, err
		case !ok:
			end = mid
		case s >= t:
			g.after, g.next, end = pos, s, mid
		default:
			g.before, g.last = pos, s
		}
	}
	return g, nil
}

// lost reports whether s is not the stamp that the old layout wrote at its position: a
// lost block reads as zeros, and the stamps of a pointer rise, here from low to high.
func lost(s, low, high telem.TimeStamp) bool { return s == 0 || s < low || s > high }

// scanStamps is the most stamps that one read of a scan for a good stamp takes.
const scanStamps = 1 << 13

// firstGood returns the first position from lo up to hi in pointer k of c whose stamp
// is not lost between low and high, and that stamp. ok is false when each is lost.
func (h *handle) firstGood(
	c *clock,
	k int,
	lo, hi uint32,
	low, high telem.TimeStamp,
) (pos uint32, s telem.TimeStamp, ok bool, err error) {
	for n := uint32(1); lo < hi; n = scanStamps {
		ts, err := h.stamps(c, k, lo, min(n, hi-lo))
		if err != nil {
			return 0, 0, false, err
		}
		for i, s := range ts {
			if !lost(s, low, high) {
				return lo + uint32(i), s, true, nil
			}
		}
		lo += uint32(len(ts))
	}
	return 0, 0, false, nil
}

// lastGood returns the last position after lo, up to and with hi, in pointer k of c
// whose stamp is not lost between low and high, and that stamp. It returns lo and low
// when each is lost.
func (h *handle) lastGood(
	c *clock,
	k int,
	lo, hi uint32,
	low, high telem.TimeStamp,
) (uint32, telem.TimeStamp, error) {
	for n := uint32(1); hi > lo; n = scanStamps {
		n = min(n, hi-lo)
		ts, err := h.stamps(c, k, hi-n+1, n)
		if err != nil {
			return 0, 0, err
		}
		for i, s := range slices.Backward(ts) {
			if !lost(s, low, high) {
				return hi - n + 1 + uint32(i), s, nil
			}
		}
		hi -= n
	}
	return lo, low, nil
}

// splitData splits the pointers of each data key, readWidth keys at a time, and adds
// the pieces.
func (r *reader) splitData() error {
	var chs []channel.Channel
	for _, ch := range r.channels {
		if !ch.IsIndex {
			chs = append(chs, ch)
		}
	}
	pieces := make([]map[uint16][]state.Pointer, len(chs))
	if err := each(len(chs), func(i int) (err error) {
		h := &handle{fs: r.FS, w: r.w}
		key := chs[i].Key
		pieces[i], err = h.data(chs[i], r.clocks[chs[i].Index], r.ptrs[key])
		return errors.Join(err, h.close())
	}); err != nil {
		return err
	}
	for i, ch := range chs {
		if len(pieces[i]) > 0 {
			r.segs[ch.Key] = pieces[i]
		}
	}
	return nil
}

// data returns the pieces of ptrs, the pointers of data key ch, by old file number:
// each pointer split at the start of each pointer of c, the index of ch, that it
// crosses.
func (h *handle) data(
	ch channel.Channel,
	c *clock,
	ptrs []pointer,
) (map[uint16][]state.Pointer, error) {
	s := &splitter{h: h, key: ch.Key, c: c, pieces: make(map[uint16][]state.Pointer)}
	if !ch.DataType.IsVariable() {
		s.density = ch.DataType.Density()
	}
	for i, d := range ptrs {
		if s.next = 0; i+1 < len(ptrs) {
			s.next = ptrs[i+1].start
		}
		if err := s.split(d); err != nil {
			return nil, err
		}
	}
	return s.pieces, nil
}

// splitter splits the pointers of data key key at the pointers of c, its index. A
// density of zero is a variable type.
type splitter struct {
	h       *handle
	key     uint32
	density telem.Density
	c       *clock
	// pieces holds the pieces by old file number.
	pieces map[uint16][]state.Pointer
	// last is the last stamp that a piece took, when some piece took one. taken is
	// the position after that piece in index pointer takenK.
	last   telem.TimeStamp
	some   bool
	takenK int
	taken  uint32
	// prev is the last pointer that split took. next is the start of the pointer after
	// the one that split takes, or zero with none.
	prev placed
	next telem.TimeStamp
}

// placed is data pointer d, whose first sample is at position pos of pointer k of its
// index. ok is false when no stamp places it. joined is true when d starts at the end
// of the pointer before it.
type placed struct {
	d          pointer
	k          int
	pos        uint32
	ok, joined bool
}

// split adds the pieces of data pointer d, one for each index pointer whose stamps time
// its samples. Sample i of d takes stamp i of the index from the first stamp at or
// after the start of d, and every stamp it takes is before the end of d. A sample whose
// stamp repeats an earlier stamp goes. A piece starts and ends at a good stamp, and
// keeps the samples of the lost stamps inside it for the check pass. It takes no stamp
// at or below the last one that an earlier piece took, and no position that an earlier
// piece took: a corrupt index.domain can hold data pointers that overlap, and a search
// of stamps that do not rise can find a taken position.
func (s *splitter) split(d pointer) error {
	from, off, err := s.place(d)
	if err != nil {
		return err
	}
	c, k, pos, first, end := s.c, from.k, from.pos, from.first, d.offset+d.size
	for off < end && k < len(c.ptrs) {
		if pos < c.cut[k] {
			_, size, err := s.span(d.file, off, end, c.cut[k]-pos)
			if err != nil {
				return err
			}
			off, pos = off+size, c.cut[k]
			continue
		}
		if pos < c.count(k) {
			if s.retaken(d.file, off, end, first, k, pos) {
				return nil
			}
			p := piece{k: k, pos: pos, first: first, d: d}
			if err = s.fill(&p, off, end); err != nil {
				return err
			}
			if p.n > 0 {
				s.pieces[d.file] = append(s.pieces[d.file], p.pointer(c.nums[k], off))
				off, pos = off+p.length, pos+p.n
				s.last, s.some, s.takenK, s.taken = p.last, true, k, pos
			}
		}
		if pos < c.count(k) || c.uncounted[k] {
			break
		}
		if off, err = s.cutLost(d, off, c.end(k)-pos); err != nil {
			return err
		}
		if k, pos = k+1, 0; k < len(c.ptrs) {
			first = c.first[k]
		}
	}
	if off < end {
		s.cut(d.file, off, end)
	}
	return nil
}

// place returns where d starts in the index, and the offset of its first sample with a
// stamp that is not lost. It cuts the samples before that one, or all of d when nothing
// tells how many there are. It sets prev to d.
func (s *splitter) place(d pointer) (spot, uint32, error) {
	from, err := s.start(d.start)
	if err != nil {
		return spot{}, 0, err
	}
	n, ok, err := s.lead(d, from)
	if err != nil {
		return spot{}, 0, err
	}
	s.prev = placed{
		d:      d,
		k:      from.k,
		pos:    from.pos - n,
		ok:     ok && from.k < len(s.c.ptrs),
		joined: s.prev.d.end == d.start && d.start != 0,
	}
	if !ok {
		s.h.w.warn(
			s.key,
			"cut a data pointer whose first stamp is lost, since nothing tells which "+
				"stamps time its samples",
			zap.String("file", fileName(s.key, d.file)),
			zap.Uint32("offset", d.offset),
			zap.Uint32("bytes", d.size),
			zap.Uint32("index", s.c.key),
		)
		return spot{}, d.offset + d.size, nil
	}
	off, err := s.cutLost(d, d.offset, n)
	return from, off, err
}

// cutLost cuts up to n samples of d from stream offset off, since the index lost their
// stamps. It returns the offset after them.
func (s *splitter) cutLost(d pointer, off, n uint32) (uint32, error) {
	_, size, err := s.span(d.file, off, d.offset+d.size, n)
	if err == nil && size > 0 {
		s.cut(d.file, off, off+size)
	}
	return off + size, err
}

// lead returns how many of the first samples of d, which starts at from, have a lost
// stamp. ok is false when nothing tells, so no stamp can time a sample of d.
func (s *splitter) lead(d pointer, from spot) (n uint32, ok bool, err error) {
	switch {
	// No lost stamp is at or after the start.
	case from.lost == 0 || from.first == d.start:
		return 0, true, nil
	// No stamp fits between the last good one and the start, so each lost one is at or
	// after the start.
	case from.last != 0 && from.last == d.start-1:
		return from.lost, true, nil
	}
	pos, ok, err := s.afterPrev(d, from)
	if err == nil && !ok {
		pos, ok, err = s.beforeNext(d, from)
	}
	ok = ok && pos <= from.pos && from.pos <= pos+from.lost
	return from.pos - pos, ok, err
}

// afterPrev returns the position in pointer from.k of the first sample of d, counted
// from the start of prev, the pointer before d, when prev ends where d starts, as after
// a roll. An old delete can store a start one stamp below the first sample that it
// kept, or a start of zero. So the count proves a place only when prev joins the
// pointer before it, or when the count ends at from: with a start one stamp low, d
// would start after from, where it cannot. A start of zero proves nothing, nor does a
// count across a place where a delete can have taken stamps.
func (s *splitter) afterPrev(d pointer, from spot) (pos uint32, ok bool, err error) {
	prev := s.prev
	if !prev.ok || prev.d.cut || prev.d.end != d.start ||
		s.c.ptrs[prev.k].start > prev.d.start {
		return 0, false, nil
	}
	n, err := s.samples(prev.d)
	if err != nil {
		return 0, false, err
	}
	k, pos := prev.k, prev.pos+n
	for k < from.k && pos >= s.c.end(k) && s.c.joined(k+1) {
		k, pos = k+1, pos-s.c.end(k)
	}
	proven := prev.joined || pos == from.pos && prev.d.start != 0
	return pos, k == from.k && proven, nil
}

// beforeNext returns the position in pointer from.k of the first sample of d, counted
// back from the end of d. An old delete can store an end one stamp below the last
// sample that it kept, so the end proves a place only where the next pointer starts, as
// after a roll.
func (s *splitter) beforeNext(d pointer, from spot) (pos uint32, ok bool, err error) {
	if d.cut || d.end != s.next {
		return 0, false, nil
	}
	last, err := s.start(d.end - 1)
	if err != nil || last.k == len(s.c.ptrs) || last.first != d.end-1 {
		return 0, false, err
	}
	n, err := s.samples(d)
	if err != nil {
		return 0, false, err
	}
	// start gives position 0 for the first stamp of a pointer, also after a cut.
	k, end := last.k, max(last.pos, s.c.cut[last.k])+1
	for ; k > from.k && n > end; k, end = k-1, s.c.end(k-1) {
		if !s.c.joined(k) {
			return 0, false, nil
		}
		n -= end
	}
	return end - n, k == from.k && n <= end, nil
}

// samples returns how many samples the bytes of d hold whole.
func (s *splitter) samples(d pointer) (uint32, error) {
	n, _, err := s.span(d.file, d.offset, d.offset+d.size, d.size)
	return n, err
}

// piece is the piece of data pointer d that the stamps of index pointer k from position
// pos time, whose first stamp is first. n, length, and last are its samples, bytes, and
// last stamp.
type piece struct {
	k         int
	pos       uint32
	first     telem.TimeStamp
	d         pointer
	n, length uint32
	last      telem.TimeStamp
}

// pointer returns the state pointer of p, whose samples start at offset off of its file
// and take the stamps of alignment number num.
func (p piece) pointer(num, off uint32) state.Pointer {
	return state.Pointer{
		First:     p.first,
		Last:      p.last,
		Alignment: telem.NewAlignment(num, p.pos),
		Offset:    off,
		Length:    p.length,
		Samples:   p.n,
	}
}

// retaken reports whether stamp first, at position pos of index pointer k, is at or
// below the last stamp that a piece took, or at a position that a piece took, and then
// warns of the cut of bytes off to end of old data file file.
func (s *splitter) retaken(
	file uint16,
	off, end uint32,
	first telem.TimeStamp,
	k int,
	pos uint32,
) bool {
	if !s.some || first > s.last && (k > s.takenK || k == s.takenK && pos >= s.taken) {
		return false
	}
	s.h.w.warn(
		s.key,
		"cut the samples of a data pointer whose stamps an earlier data pointer took",
		zap.String("file", fileName(s.key, file)),
		zap.Uint32("offset", off),
		zap.Uint32("bytes", end-off),
		zap.Stringer("stamp", first),
	)
	return true
}

// fill sets n, length, and last of p for the samples from stream offset off to end. It
// leaves n zero when no stamp times the sample at off.
func (s *splitter) fill(p *piece, off, end uint32) error {
	n, final, err := s.take(p, off, end)
	if err != nil || n == 0 {
		return err
	}
	// A whole pointer of a variable type that ends by 1 ns after its last stamp has a
	// stamp for each sample, so its samples take every byte, with no walk. A damaged
	// file can hold more stamps than the bytes have room for prefixes.
	whole := final && s.density == 0 && !p.d.cut && s.c.last[p.k] >= p.d.end-1
	for {
		if whole && n <= (end-off)/prefixSize {
			p.n, p.length = n, end-off
		} else if p.n, p.length, err = s.span(p.d.file, off, end, n); err != nil ||
			p.n == 0 {
			return err
		}
		if p.last, n, err = s.lastOf(p); err != nil || n == p.n {
			return err
		}
		whole = false
	}
}

// span returns how many of up to n samples of old data file file lie whole from off to
// end, and their bytes.
func (s *splitter) span(file uint16, off, end, n uint32) (uint32, uint32, error) {
	if s.density != 0 {
		n = min(n, (end-off)/uint32(s.density))
		return n, n * uint32(s.density), nil
	}
	return s.h.walk(s.key, file, off, end, n)
}

// lastOf returns the stamp of the last sample of p, and how many of its p.n samples are
// timed. p ends at its last good stamp before the end of its data pointer.
func (s *splitter) lastOf(p *piece) (telem.TimeStamp, uint32, error) {
	c, k := s.c, p.k
	if p.pos+p.n == c.count(k) {
		return c.last[k], p.n, nil
	}
	high := min(c.last[k], p.d.end-1)
	at, last, err := s.h.lastGood(c, k, p.pos, p.pos+p.n-1, p.first, high)
	return last, at - p.pos + 1, err
}

// take returns how many stamps of the index pointer of p time the samples of its data
// pointer from stream offset off to end, lost ones included. final is true when the
// samples of a variable type end in that index pointer, at a stamp that is not lost.
func (s *splitter) take(p *piece, off, end uint32) (n uint32, final bool, err error) {
	c, k, d := s.c, p.k, p.d
	n = c.count(k) - p.pos
	if s.density != 0 {
		n = min(n, (end-off)/uint32(s.density))
	}
	switch {
	case c.last[k] < d.end:
		return n, k+1 == len(c.ptrs) || c.first[k+1] >= d.end, nil
	case p.first >= d.end:
		return 0, false, nil
	case s.density != 0:
		last, err := s.h.stamp(c, k, p.pos+n-1)
		if err != nil || last < d.end {
			return n, false, err
		}
	}
	// Stamps that do not rise, which only a damaged file holds, can lead the search
	// past the samples of d.
	g, err := s.h.search(c, k, p.pos, p.first, d.end)
	return min(g.after-p.pos, n), g.lost() == 0, err
}

// spot is where a data pointer starts in its index: position pos of pointer k, whose
// stamp first is the first good one at or after the start. lost is the number of lost
// stamps right before it, and last is the last good stamp before those, or zero with
// none.
type spot struct {
	k           int
	pos, lost   uint32
	last, first telem.TimeStamp
}

// start returns where a data pointer that starts at t starts in the index. k is the
// number of index pointers when none holds a stamp at or after t, or when nothing tells
// how many stamps come before it. A data pointer that starts where index pointer k
// starts takes the samples of k from its first position, those that repeat earlier
// stamps included.
func (s *splitter) start(t telem.TimeStamp) (spot, error) {
	c := s.c
	// A data pointer that starts in the range of a pointer, past its last stamp, goes
	// with the stamps that pointer lost, also where a corrupt index.domain lets that
	// range overlap the stamps of an earlier pointer.
	j := sort.Search(len(c.ptrs), func(i int) bool { return c.ptrs[i].start > t })
	if j--; j >= 0 && t < c.ptrs[j].end && (c.count(j) == 0 || t > c.last[j]) {
		switch p := c.ptrs[j]; {
		case c.uncounted[j]:
			return spot{k: len(c.ptrs)}, nil
		case c.tail[j] > 0 && t == p.start:
			return spot{k: j, first: c.first[j]}, nil
		case c.tail[j] > 0:
			at := spot{k: j, pos: c.end(j), lost: c.tail[j]}
			if c.count(j) > 0 {
				at.last = c.last[j]
			}
			return at, nil
		}
	}
	// The stamps of a pointer can all be below its start, or all cut, so a search of
	// the last stamps can pass the pointer that starts at t.
	k, ok := slices.BinarySearchFunc(
		c.ptrs,
		t,
		func(p pointer, t telem.TimeStamp) int {
			return cmp.Compare(p.start, t)
		},
	)
	if ok && c.count(k) > 0 {
		return spot{k: k, first: c.first[k]}, nil
	}
	k, _ = slices.BinarySearch(c.last, t)
	switch {
	case k == len(c.ptrs):
		return spot{k: k}, nil
	case c.first[k] >= t:
		return spot{
			k:     k,
			pos:   c.cut[k],
			lost:  c.cutTail[k],
			last:  c.cutLast[k],
			first: c.first[k],
		}, nil
	case c.count(k) == 0:
		// The range of a mark overlaps that of a later pointer, which only a corrupt
		// index.domain holds.
		return spot{k: len(c.ptrs)}, nil
	}
	g, err := s.h.search(c, k, c.cut[k], c.first[k], t)
	return spot{k: k, pos: g.after, lost: g.lost(), last: g.last, first: g.next}, err
}

// cut logs the cut of bytes off to end of old data file file, whose samples have no
// stamps in the index.
func (s *splitter) cut(file uint16, off, end uint32) {
	s.h.w.warn(
		s.key,
		"cut the samples of a data pointer that its index has no stamps for",
		zap.String("file", fileName(s.key, file)),
		zap.Uint32("offset", off),
		zap.Uint32("bytes", end-off),
		zap.Uint32("index", s.c.key),
	)
}

// walkChunk is the most bytes that one read of a walk takes.
const walkChunk = 1 << 20

// walk returns how many of the n variable-type samples at off of old data file file of
// key end by end, from their length prefixes, and their bytes.
func (h *handle) walk(
	key uint32,
	file uint16,
	off, end, n uint32,
) (uint32, uint32, error) {
	at, left := int64(off), n
	for left > 0 && int64(end)-at >= prefixSize {
		b, err := h.read(key, file, at, int(min(walkChunk, int64(end)-at)))
		if err != nil {
			return 0, 0, err
		}
		i := int64(0)
		for left > 0 && i+prefixSize <= int64(len(b)) {
			next := i + prefixSize + int64(binary.LittleEndian.Uint32(b[i:]))
			if next > int64(len(b)) {
				break
			}
			i, left = next, left-1
		}
		if i == 0 {
			// The sample at at is longer than a read, or passes end.
			i = prefixSize + int64(binary.LittleEndian.Uint32(b))
			if at+i > int64(end) {
				break
			}
			left--
		}
		at += i
	}
	return n - left, uint32(at - int64(off)), nil
}
