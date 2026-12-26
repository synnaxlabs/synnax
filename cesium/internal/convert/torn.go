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
	"sort"

	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// This file, torn_index.go, and settle.go put right the records of an index.domain
// that a power loss or an old delete left wrong. What nothing proves goes, with a
// log line.
//
// Three kinds of record come in:
//   - A whole one lies inside one sector, so one write gave all of it.
//   - A torn one lies across a sector edge, so the fields on each side of the edge can
//     come from two writes.
//   - An old delete can have stored a start of 0 or an end of 1 ns.
//
// The index goes first, since its stamps prove what its records do not (handle.settle):
//  1. A torn record that fits its first and last stamps counts as whole.
//  2. A lost start or end comes from the stamps of the record.
//  3. No two records share time. Whole ones take theirs first (shares), then torn ones,
//     then the ones from before a delete (older).
//  4. What stays in doubt is marked in clock: loose, stale, and guessed. A count goes
//     from one pointer to the next only where they join (clock.joined).
//
// Then each data record takes the stamps that the index proves:
//  1. The whole ones settle (splitter.settle). The index gives a lost start or end. A
//     gap cuts a record. One from before a delete gives way to the pieces that the
//     delete left. No two keep the same time or bytes.
//  2. A whole one counts its samples from its start up to the first hole in the index,
//     or else from its end (splitter.repairWhole).
//  3. A torn one keeps only what no whole one holds, counted from the side that one
//     write gave. One cut between its start and its size has no such side, so it needs
//     as many samples as stamps, or a bound that an old delete stored one sample off,
//     and no sign of two records (splitter.repairTorn).

// sectorSize is the least that a disk writes whole. The old layout rewrites an
// index.domain in place and never syncs it, so after a power loss each sector of the
// file can hold its bytes from before a rewrite, its bytes from after it, or zeros.
const sectorSize = 512

// Offsets of three fields of an index.domain record.
const (
	endAt  = 8
	fileAt = 16
	sizeAt = 22
)

// startTorn reports whether p is cut in its start: that can come from another write
// than its end, place, and size, which come from one.
func (p pointer) startTorn() bool { return p.tear > 0 && p.tear <= endAt }

// sizeTorn reports whether p is cut in its size: that can come from another write than
// its time range and place, which come from one.
func (p pointer) sizeTorn() bool { return p.tear >= sizeAt }

// tearAt returns how many bytes of the record at byte i of an index.domain lie before
// the sector edge that splits it, or zero for a record inside one sector.
func tearAt(i int) uint8 {
	if n := sectorSize - i%sectorSize; n < pointerSize {
		return uint8(n)
	}
	return 0
}

// tornWarn logs that the conversion changed or dropped p, a pointer of key.
func (h *handle) tornWarn(key uint32, what string, p pointer) {
	h.w.warn(
		key,
		what,
		zap.String("file", fileName(key, p.file)),
		zap.Uint32("offset", p.offset),
		zap.Uint32("bytes", p.size),
		zap.Stringer("start", p.start),
		zap.Stringer("end", p.end),
	)
}

const (
	dropped = "dropped a pointer that a torn index.domain or an old delete left wrong"
	trimmed = "cut a pointer that a torn index.domain or an old delete left wrong"
	moved   = "moved a bound of a data pointer that an old delete stored one sample off"
)

// logCut logs that parts are all that stays of d, unless they hold at least its bytes.
func (s *splitter) logCut(d pointer, parts ...pointer) {
	var size uint32
	for _, p := range parts {
		size += p.size
	}
	switch {
	case len(parts) == 0:
		s.h.tornWarn(s.key, dropped, d)
	case size < d.size:
		s.h.tornWarn(s.key, trimmed, d)
	}
}

// repair returns the part of d whose samples have stamps, with its first sample at the
// first stamp of its range. ok is false when d has none.
func (s *splitter) repair(d pointer) (p pointer, ok bool, err error) {
	if d.tear > 0 {
		p, ok, err = s.repairTorn(d)
	} else {
		p, ok, err = s.repairWhole(d)
	}
	switch {
	case err != nil:
		return pointer{}, false, err
	case !ok:
		s.logCut(d)
	case d.sizeTorn() && p.end != d.end:
		s.h.tornWarn(s.key, trimmed, d)
	default:
		s.logCut(d, p)
	}
	return p, ok, nil
}

// repairWhole returns the part of d, a record inside one sector, that the index times.
// A d with no hole in the index from its start to its end stays, with a bound that an
// old delete stored one sample off put right (shifted). So does one with as
// many samples as stamps, and one with more stamps that no covered start places, as the
// old layout reads it. Any other keeps its samples up to the first hole, counted from
// its start, when that is covered. Else it counts from its end, when its last stamp is
// 1 ns before it.
//
// Two things make an equal count chance. A gap is one. The other is a stale index
// pointer, whose stamps can be those of other samples: there the start of d also needs
// a proof, by a stamp or by a pointer that is not stale, and a hole always stops d.
func (s *splitter) repairWhole(d pointer) (_ pointer, ok bool, err error) {
	from, err := s.start(d.start)
	if err != nil {
		return pointer{}, false, err
	}
	if from.k == len(s.c.ptrs) {
		return d, true, nil
	}
	covered := from.first == d.start || s.c.covered(d.start, from)
	stop, holed := s.c.hole(from.k, d.end)
	stale := s.c.staleIn(d.timeRange())
	if covered && !holed && !stale {
		if d, err = s.shifted(d, from); err != nil {
			return pointer{}, false, err
		}
		return d, true, nil
	}
	lead, ok, err := s.lead(d, from)
	if err != nil {
		return pointer{}, false, err
	}
	if !ok {
		// split drops a pointer that nothing places.
		return d, true, nil
	}
	from.pos, from.lost = from.pos-lead, 0
	_, how, err := s.compare(d, from)
	if err != nil {
		return pointer{}, false, err
	}
	_, gap := s.c.gap(d.timeRange())
	counted := !gap && how == equal
	proven := from.first == d.start || covered && !s.c.stale[from.k]
	switch {
	case stale && !proven:
		return d, false, nil
	case stale && !holed:
		return d, counted, nil
	case !stale && (counted || !gap && how == more && !covered):
		return d, true, nil
	case covered:
		// split counts the samples of d, and logs the ones past the hole.
		d.end, d.cut = min(d.end, s.c.ptrs[stop].end), true
		return d, true, nil
	}
	if ok, err = s.endsAt(d.end); err != nil {
		return pointer{}, false, err
	}
	if !ok {
		return d, false, nil
	}
	return s.after(d, d.start, d.offset)
}

// shifted returns d, a whole record with a covered start and no hole or stale pointer
// in its range, with a bound that an old delete stored one sample off put right. Each
// write brings as many samples as stamps, so a d that starts where a write starts, with
// a count that differs by one, shows it. With one stamp more and its last stamp 1 ns
// before its end, d starts one stamp later. With one sample more, d ends after the next
// stamp, when no hole comes before that stamp, no other record holds it, and the stamp
// after it rises. A d cut at the end of its file, or with a lost first stamp, has no
// count to trust, and neither has a d in stamps that fall. A d of a variable type stays
// as stored, since its count takes a walk of every sample.
func (s *splitter) shifted(d pointer, from spot) (pointer, error) {
	p, err := s.shiftedBound(d, from)
	if err != nil {
		return pointer{}, err
	}
	if p.start != d.start || p.end != d.end {
		s.h.tornWarn(s.key, moved, p)
	}
	return p, nil
}

// shiftedBound is shifted with no log line.
func (s *splitter) shiftedBound(d pointer, from spot) (pointer, error) {
	if s.density == 0 || d.cut || from.lost > 0 || !s.writeStart(d.start, from) {
		return d, nil
	}
	n, how, err := s.compare(d, from)
	if err != nil {
		return pointer{}, err
	}
	if n == 0 || how == equal {
		return d, nil
	}
	// A write that goes on in a new file inside a group of equal stamps puts its first
	// samples on that stamp, below the start, so the count proves nothing there.
	if d.start != from.first {
		repeated, err := s.repeated(d.start - 1)
		if err != nil {
			return pointer{}, err
		}
		if repeated {
			return d, nil
		}
	}
	p := d
	var ok bool
	if how == more {
		p.start, ok, err = s.laterStart(d, from, n)
	} else {
		p.end, ok, err = s.laterEnd(d, from, n)
	}
	if err != nil {
		return pointer{}, err
	}
	if !ok {
		return d, nil
	}
	// In stamps that fall, a count that differs by one can be chance.
	fell, err := s.h.falls(s.c)
	if err != nil {
		return pointer{}, err
	}
	for _, tr := range fell {
		if tr.Start < p.end && tr.End > d.start {
			return d, nil
		}
	}
	return p, nil
}

// writeStart reports whether t, the start of a data pointer at from with no lost stamps
// before it, is where a write starts one: at its first stamp, or 1 ns after the stamp
// before it, as a write that goes on in a new file or a delete up to that stamp leaves.
// A record from another write, which a torn index can give, starts elsewhere.
func (s *splitter) writeStart(t telem.TimeStamp, from spot) bool {
	if t == from.first {
		return true
	}
	before := from.last
	if from.pos == 0 && from.k > 0 && s.c.tail[from.k-1] == 0 {
		before = s.c.last[from.k-1]
	}
	return before != 0 && t == before+1
}

// repeated reports whether the index holds stamp t at two positions or more.
func (s *splitter) repeated(t telem.TimeStamp) (bool, error) {
	at, err := s.start(t)
	if err != nil || at.k == len(s.c.ptrs) || at.first != t {
		return false, err
	}
	k, pos, ok := s.c.at(at.k, at.pos, 1)
	if !ok {
		return false, nil
	}
	next, err := s.stampAt(k, pos)
	if err != nil {
		return false, err
	}
	return next == t, nil
}

// laterStart returns the second stamp of d, which starts at from and has n samples and
// one stamp more. ok is false unless that stamp is in d and the last one is 1 ns before
// its end.
func (s *splitter) laterStart(
	d pointer,
	from spot,
	n uint32,
) (_ telem.TimeStamp, ok bool, err error) {
	second, err := s.stampAfter(from, 1)
	if err != nil || second <= d.start || second >= d.end {
		return 0, false, err
	}
	last, err := s.stampAfter(from, n)
	if err != nil || last != d.end-1 {
		return 0, false, err
	}
	return second, true, nil
}

// laterEnd returns the end 1 ns after the next stamp of d, which starts at from and has
// n samples and one stamp fewer. ok is false when a hole comes before that stamp,
// another record holds it, or the stamp after it does not rise.
func (s *splitter) laterEnd(
	d pointer,
	from spot,
	n uint32,
) (_ telem.TimeStamp, ok bool, err error) {
	if n > 1 {
		last, err := s.stampAfter(from, n-2)
		if err != nil || last == 0 || last >= d.end {
			return 0, false, err
		}
	}
	next, err := s.stampAfter(from, n-1)
	if err != nil || next < d.end {
		return 0, false, err
	}
	if k, pos, found := s.c.at(from.k, from.pos, n); found {
		if after, err := s.stampAt(k, pos); err != nil || after <= next {
			return 0, false, err
		}
	}
	if _, holed := s.c.hole(from.k, next+1); holed {
		return 0, false, nil
	}
	i := sort.Search(len(s.held), func(i int) bool { return s.held[i].End > next })
	if i < len(s.held) && s.held[i].Start <= next || s.tornHolds(next) {
		return 0, false, nil
	}
	return next + 1, true, nil
}

// stampAfter returns the stamp i positions after from, or zero for none or a lost one.
func (s *splitter) stampAfter(from spot, i uint32) (telem.TimeStamp, error) {
	k, pos, ok := s.c.at(from.k, from.pos, i)
	if !ok {
		return 0, nil
	}
	return s.stampAt(k, pos)
}

// repairTorn returns d, a torn record, placed by the fields that come from one write.
// It keeps no time and no byte that a whole record holds, and an overlap with one stops
// its count. One cut between its start and its size has no fields that join its times
// to its samples. It stays with as many samples as stamps, or with a bound that an old
// delete stored one sample off put right (shiftedTorn), unless joinsTwo finds two
// records in it. With another count it stays only as the last record, which a writer
// was making longer, and counts from its start.
func (s *splitter) repairTorn(d pointer) (_ pointer, ok bool, err error) {
	if d.start == 0 {
		if ok, err = s.reaches(d.end); err != nil || !ok {
			return pointer{}, false, err
		}
	}
	from, n, ok, err := s.matches(d)
	if err != nil {
		return pointer{}, false, err
	}
	if ok && !d.startTorn() && !d.sizeTorn() {
		if _, gap := s.c.gap(d.timeRange()); gap {
			return d, false, nil
		}
		joins, err := s.joinsTwo(d, from, n)
		if err != nil {
			return pointer{}, false, err
		}
		return d, !joins, nil
	}
	if ok {
		if _, holed := s.c.hole(from.k, d.end); !holed {
			return d, true, nil
		}
	}
	if !d.startTorn() && !d.sizeTorn() {
		p, moved, err := s.shiftedTorn(d)
		if err != nil {
			return pointer{}, false, err
		}
		if moved {
			return p, true, nil
		}
	}
	switch {
	case d.startTorn():
		return s.tornStart(d)
	case d.sizeTorn():
		return s.tornSize(d)
	case !d.final:
		return d, false, nil
	}
	// Samples that no record holds right before d show a place from another write.
	_, off, _ := s.previous(d)
	if unused, _, err := s.span(d.file, off, d.offset, 1); err != nil || unused > 0 {
		return pointer{}, false, err
	}
	// The end can come from another write too, so the stamps can lie before it.
	if misplaced, err := s.misplaced(d, 0); err != nil || misplaced {
		return pointer{}, false, err
	}
	return s.ahead(d, d.offset+d.size)
}

// shiftedTorn returns d, a torn record cut between its times and its size, with a bound
// that an old delete stored one sample off put right, as shifted does for a whole
// record. ok is false unless d has a covered start, no hole and no stale pointer in
// its range, a later start has the first sample that the delete took right before d
// (tookFirst), and the moved record then matches with no gap in its range and no sign
// of two records.
func (s *splitter) shiftedTorn(d pointer) (_ pointer, ok bool, err error) {
	from, err := s.start(d.start)
	if err != nil {
		return pointer{}, false, err
	}
	if from.k == len(s.c.ptrs) || s.c.staleIn(d.timeRange()) ||
		from.first != d.start && !s.c.covered(d.start, from) {
		return pointer{}, false, nil
	}
	if _, holed := s.c.hole(from.k, d.end); holed {
		return pointer{}, false, nil
	}
	p, err := s.shiftedBound(d, from)
	if err != nil || p.start == d.start && p.end == d.end {
		return pointer{}, false, err
	}
	// A last record that a writer was making longer has no taken first sample, and
	// counts from its start.
	if p.start != d.start {
		if took, err := s.tookFirst(d, from); err != nil || !took {
			return pointer{}, false, err
		}
	}
	at, n, ok, err := s.matches(p)
	if err != nil || !ok {
		return pointer{}, false, err
	}
	if _, gap := s.c.gap(p.timeRange()); gap {
		return pointer{}, false, nil
	}
	joins, err := s.joinsTwo(p, at, n)
	if err != nil || joins {
		return pointer{}, false, err
	}
	s.h.tornWarn(s.key, moved, p)
	return p, true, nil
}

// matches reports whether d shares no time and no byte with a whole record, and holds
// as many samples as its range has stamps. from is where d starts in the index, and n
// is its number of samples.
func (s *splitter) matches(d pointer) (from spot, n uint32, ok bool, err error) {
	end := d.offset + d.size
	high, free := s.room(d, end)
	if d.size == 0 || d.start >= d.end || high < d.end || free < end {
		return spot{}, 0, false, nil
	}
	if from, err = s.start(d.start); err != nil || from.k == len(s.c.ptrs) ||
		from.first != d.start && s.c.staleIn(d.timeRange()) {
		return spot{}, 0, false, err
	}
	n, how, err := s.compare(d, from)
	if err != nil {
		return spot{}, 0, false, err
	}
	return from, n, how == equal, nil
}

// room returns the time and the offset up to which no whole record holds the time of d
// from its start on, nor the bytes of its file from its offset up to end.
func (s *splitter) room(d pointer, end uint32) (telem.TimeStamp, uint32) {
	high := d.end
	i := sort.Search(len(s.held), func(i int) bool { return s.held[i].End > d.start })
	if i < len(s.held) {
		high = min(high, s.held[i].Start)
	}
	return high, s.free(d.file, d.offset, end)
}

// roomBack returns the time from which on no whole record holds the time of d up to its
// end, and the offset, at least that of d, from which on none holds its bytes.
func (s *splitter) roomBack(d pointer) (low telem.TimeStamp, off uint32) {
	i := sort.Search(len(s.held), func(i int) bool { return s.held[i].Start >= d.end })
	if i > 0 {
		low = s.held[i-1].End
	}
	off = d.offset
	i = sort.Search(len(s.bytes), func(i int) bool {
		q := s.bytes[i]
		return q.file > d.file || q.file == d.file && q.offset >= d.offset+d.size
	})
	if i > 0 && s.bytes[i-1].file == d.file {
		off = max(off, s.bytes[i-1].offset+s.bytes[i-1].size)
	}
	return low, off
}

// free returns the offset, at most end, up to which no whole record holds a byte of old
// data file file from offset off on.
func (s *splitter) free(file uint16, off, end uint32) uint32 {
	i := sort.Search(len(s.bytes), func(i int) bool {
		q := s.bytes[i]
		return q.file > file || q.file == file && q.offset+q.size > off
	})
	if i < len(s.bytes) && s.bytes[i].file == file {
		end = min(end, s.bytes[i].offset)
	}
	return end
}

// ahead returns d with only its samples before offset end of its old file and before
// the first time and byte that a whole record holds, counted from its start.
func (s *splitter) ahead(d pointer, end uint32) (pointer, bool, error) {
	high, end := s.room(d, end)
	if high <= d.start || end <= d.offset {
		return d, false, nil
	}
	return s.before(d, high, end)
}

// tornStart returns d, whose end, offset, and size come from one write, so its last
// sample takes the last stamp before its end. An old delete can end it on a stamp: with
// no stamp 1 ns before its end and one at its start, it counts from its start.
func (s *splitter) tornStart(d pointer) (_ pointer, ok bool, err error) {
	if d.size == 0 || d.end <= 0 {
		return d, false, nil
	}
	ends, err := s.endsAt(d.end)
	if err != nil {
		return pointer{}, false, err
	}
	if !ends && d.start < d.end {
		from, err := s.start(d.start)
		if err != nil {
			return pointer{}, false, err
		}
		if from.k < len(s.c.ptrs) && from.first == d.start {
			return s.ahead(d, d.offset+d.size)
		}
	}
	low, off := s.roomBack(d)
	if low >= d.end || off >= d.offset+d.size {
		return d, false, nil
	}
	p, ok, err := s.after(d, 0, d.offset)
	if err != nil {
		return pointer{}, false, err
	}
	if ok && p.start >= low && off == d.offset {
		return p, true, nil
	}
	// Only an end that no overlap moved tells which stamps the part after it takes.
	if !ends {
		return d, false, nil
	}
	return s.after(d, low, off)
}

// tornSize returns d, whose time range and offset come from one write, so its first
// sample takes the first stamp of its range, and it holds as many samples as that range
// has stamps.
func (s *splitter) tornSize(d pointer) (pointer, bool, error) {
	size, err := s.h.size(s.key, d.file)
	if err != nil || size <= int64(d.offset) {
		return pointer{}, false, err
	}
	return s.ahead(d, uint32(size))
}

// previous returns the whole record before d in its old data file, and the offset after
// its bytes, at most that of d. With none, ok is false and the offset is zero.
func (s *splitter) previous(d pointer) (prev pointer, off uint32, ok bool) {
	i := sort.Search(len(s.bytes), func(i int) bool {
		return compareBytes(s.bytes[i], d) >= 0
	}) - 1
	if i < 0 || s.bytes[i].file != d.file {
		return pointer{}, 0, false
	}
	prev = s.bytes[i]
	return prev, min(prev.offset+prev.size, d.offset), true
}

// skipped returns how many samples that no whole record holds lie in the old data files
// before that of d: in each one those up to its next whole record, from the end of the
// whole record that ends where d starts. It is zero with no such record.
func (s *splitter) skipped(d pointer) (m uint32, err error) {
	i := sort.Search(len(s.whole), func(i int) bool {
		return s.whole[i].end >= d.start
	})
	if i == len(s.whole) || s.whole[i].end != d.start {
		return 0, nil
	}
	off := s.whole[i].offset + s.whole[i].size
	for file := s.whole[i].file; file < d.file; file++ {
		size, err := s.h.size(s.key, file)
		if err != nil {
			return 0, err
		}
		if end := s.free(file, off, uint32(size)); off < end {
			n, _, err := s.span(file, off, end, end-off)
			if err != nil {
				return 0, err
			}
			m += n
		}
		off = 0
	}
	return m, nil
}

// misplaced reports whether the samples that skipped counts show that the place of d
// is from another write than its start. With m of them, the samples of d take the
// stamps from the m-th one after its start on. Those must exist at or after time end. A
// write of a time that a delete took skips samples too, but it has no such stamps.
func (s *splitter) misplaced(d pointer, end telem.TimeStamp) (bool, error) {
	m, err := s.skipped(d)
	if err != nil || m == 0 {
		return false, err
	}
	from, err := s.start(d.start)
	if err != nil {
		return false, err
	}
	k, pos, ok := s.c.at(from.k, from.pos, m)
	if !ok {
		return false, nil
	}
	n, err := s.samples(d)
	if err != nil || n == 0 {
		return false, err
	}
	return s.unusedFrom(k, pos, end, n)
}

// unusedFrom reports whether the n stamps from position pos of pointer k on exist, lie
// at or after time end, and no whole record holds one of them.
func (s *splitter) unusedFrom(
	k int,
	pos uint32,
	end telem.TimeStamp,
	n uint32,
) (bool, error) {
	first, err := s.stampAt(k, pos)
	if err != nil || first == 0 || first < end {
		return false, err
	}
	return s.unusedStamps(first, n)
}

// joinsTwo reports whether d, whose time range and bytes can come from two writes,
// shows that they do. It starts at from in the index, and holds n samples, as many as
// its range has stamps. The index file holds the stamp of each sample in the order of
// the writes, so the record before d in its file tells which stamps the samples of d
// take. The sign is that those come after d and no record holds them, while n samples
// that no record holds lie where the stamps of d place them: right before d, or where
// swapped looks. With no record before d, misplaced looks in the files before it.
func (s *splitter) joinsTwo(d pointer, from spot, n uint32) (bool, error) {
	prev, off, ok := s.previous(d)
	if !ok {
		return s.misplaced(d, d.end)
	}
	if free, err := s.unusedStamps(d.end, n); err != nil || !free {
		return false, err
	}
	o, ok, err := s.writeOrder(d, prev, off, from)
	if err != nil || !ok {
		return false, err
	}
	last, own, between := o.last, o.own, o.between
	// taken is the position in the index file of the stamp the first sample of d takes.
	taken := last + between + 1
	k, pos, ok := s.inFile(o.file, taken)
	if !ok {
		return false, nil
	}
	if free, err := s.unusedFrom(k, pos, d.end, n); err != nil || !free {
		return false, err
	}
	// More samples than stamps lie between prev and d, and n of them or more.
	if between >= max(n, max(last, own)-min(last, own)) {
		return true, nil
	}
	return s.swapped(d, own, taken, n)
}

// written is where the samples of d and of prev, the whole record before it in its old
// data file, lie in the order of the writes. last is the position in index file file of
// the last stamp of prev, and own that of the first stamp of d. between is the number
// of samples from the end of prev to d.
type written struct {
	file               uint16
	last, own, between uint32
}

// writeOrder returns where d, which starts at from in the index, and prev, the whole
// record before it whose bytes end at off, lie in the order of the writes. The index
// file holds the stamp of each sample in that order. ok is false unless the stamps of
// both lie in one index file and prev has a stamp for each sample.
func (s *splitter) writeOrder(
	d, prev pointer,
	off uint32,
	from spot,
) (_ written, ok bool, err error) {
	at, err := s.start(prev.start)
	if err != nil || at.k == len(s.c.ptrs) {
		return written{}, false, err
	}
	m, how, err := s.compare(prev, at)
	if err != nil || m == 0 || how == fewer {
		return written{}, false, err
	}
	k, pos, ok := s.c.at(at.k, at.pos, m-1)
	if !ok {
		return written{}, false, nil
	}
	p, q := s.c.ptrs[k], s.c.ptrs[from.k]
	if p.file != q.file {
		return written{}, false, nil
	}
	between, _, err := s.span(d.file, off, d.offset, d.offset-off)
	if err != nil {
		return written{}, false, err
	}
	return written{
		file:    p.file,
		last:    p.offset/stampSize + pos,
		own:     q.offset/stampSize + from.pos,
		between: between,
	}, true, nil
}

// tookFirst reports whether the sample right before d, which starts at from in the
// index, is one that no record holds and that took the first stamp of d: the first
// sample of d that an old delete took when it stored the start one stamp early. By the
// order of the writes, samples that a delete took from the record before d take the
// stamps before that one. With a record before d whose order is out of reach, nothing
// tells them apart, so d keeps its start. With no record before d in its file, any
// unused sample right before d counts.
func (s *splitter) tookFirst(d pointer, from spot) (bool, error) {
	prev, off, ok := s.previous(d)
	if off == d.offset {
		return false, nil
	}
	if ok {
		o, known, err := s.writeOrder(d, prev, off, from)
		if err != nil || !known {
			return false, err
		}
		return o.last+o.between == o.own, nil
	}
	unused, _, err := s.span(d.file, off, d.offset, 1)
	if err != nil {
		return false, err
	}
	return unused > 0, nil
}

// swapped reports whether n samples that no whole record holds lie in the file of d
// where its stamps lie in the index file, as after a write out of time order. own and
// taken are as in joinsTwo.
func (s *splitter) swapped(d pointer, own, taken, n uint32) (bool, error) {
	if own < taken+n {
		return false, nil
	}
	length, err := s.h.size(s.key, d.file)
	if err != nil {
		return false, err
	}
	// skip is how many samples lie between d and those n.
	off, end, skip := d.offset+d.size, uint32(length), own-taken-n
	if off >= end {
		return false, nil
	}
	got, size, err := s.span(d.file, off, end, skip)
	if err != nil || got < skip {
		return false, err
	}
	off += size
	if got, size, err = s.span(d.file, off, end, n); err != nil || got < n {
		return false, err
	}
	return s.free(d.file, off, off+size) == off+size, nil
}

// inFile returns the pointer of the index, and the position in it, of the stamp at
// position e of index file file. ok is false when no pointer holds it.
func (s *splitter) inFile(file uint16, e uint32) (k int, pos uint32, ok bool) {
	ptrs := s.c.ptrs
	if s.order == nil {
		s.order = byBytes(ptrs)
	}
	i := sort.Search(len(s.order), func(i int) bool {
		p := ptrs[s.order[i]]
		return p.file > file || p.file == file && p.offset/stampSize > e
	}) - 1
	if i < 0 || ptrs[s.order[i]].file != file {
		return 0, 0, false
	}
	k = s.order[i]
	pos = e - ptrs[k].offset/stampSize
	return k, pos, pos < s.c.count(k)
}

// unusedStamps reports whether no whole record holds any of the n first stamps from
// time t on, and the index has that many.
func (s *splitter) unusedStamps(t telem.TimeStamp, n uint32) (bool, error) {
	to, err := s.start(t)
	if err != nil || to.k == len(s.c.ptrs) {
		return false, err
	}
	i := sort.Search(len(s.held), func(i int) bool { return s.held[i].End > t })
	if i < len(s.held) && s.held[i].Start <= to.first {
		return false, nil
	}
	k, pos, ok := s.c.at(to.k, to.pos, n-1)
	if !ok {
		return false, nil
	}
	last, err := s.stampAt(k, pos)
	if err != nil {
		return false, err
	}
	return i == len(s.held) || last < s.held[i].Start, nil
}
