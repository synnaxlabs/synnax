// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state

import (
	"cmp"
	"iter"
	"slices"
	"sort"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/telem"
)

// reached yields each of times that shares a stamp with the span from first to last,
// with its index. The times rise and do not overlap. An empty one holds no stamp.
func reached(
	times []telem.TimeRange,
	first, last telem.TimeStamp,
) iter.Seq2[int, telem.TimeRange] {
	return func(yield func(int, telem.TimeRange) bool) {
		i := sort.Search(len(times), func(i int) bool { return times[i].End > first })
		for ; i < len(times) && times[i].Start <= last; i++ {
			if times[i].Start < times[i].End && !yield(i, times[i]) {
				return
			}
		}
	}
}

// reaches reports whether a pointer of l shares a stamp with one of times.
func (l Pointers) reaches(times []telem.TimeRange) bool {
	for _, p := range l.All() {
		for range reached(times, p.First, p.Last) {
			return true
		}
	}
	return false
}

// nexts returns, for each of times, the pointer that Next returns for its end, or one
// with no samples when there is none.
func (l Pointers) nexts(times []telem.TimeRange) []Pointer {
	next := make([]Pointer, len(times))
	keep := func(i int, p Pointer) {
		if next[i].Samples == 0 || p.First < next[i].First {
			next[i] = p
		}
	}
	// A pointer ends at or after the ends of the first n times, so it goes to the last
	// of them, and from there to each one before it.
	for _, p := range l.All() {
		n := sort.Search(len(times), func(i int) bool { return times[i].End > p.Last })
		if n > 0 {
			keep(n-1, p)
		}
	}
	for i := len(next) - 1; i > 0; i-- {
		if next[i].Samples > 0 {
			keep(i-1, next[i])
		}
	}
	return next
}

// Times returns the times that d takes of key, which need not be one of its keys: those
// of the begin, at the same indexes, with the end that d keeps for key. An empty time
// takes nothing.
func (d *Delete) Times(key uint32) []telem.TimeRange {
	if cut, ok := d.early[key]; ok {
		return cut
	}
	return d.times
}

// endAt ends time i of d for key at end, or at its start when end lies before it. It
// returns false when the time ends there or earlier.
func (d *Delete) endAt(key uint32, i int, end telem.TimeStamp) bool {
	times := d.Times(key)
	if end = max(end, times[i].Start); end >= times[i].End {
		return false
	}
	if _, ok := d.early[key]; !ok {
		times = slices.Clone(times)
		d.early[key] = times
	}
	times[i].End = end
	return true
}

// takes reports whether d has a time left to take of key.
func (d *Delete) takes(key uint32) bool {
	return slices.ContainsFunc(d.Times(key), func(tr telem.TimeRange) bool {
		return tr.Start < tr.End
	})
}

// reached returns the segments of records with a pointer that reaches a time of d.
func (d *Delete) reached(records []Segment) []Segment {
	return lo.Filter(records, func(seg Segment, _ int) bool {
		return seg.Pointers.reaches(d.times)
	})
}

// span returns the span from the start of the first time of d to the end of the last.
func (d *Delete) span() span {
	return span{first: d.times[0].Start, last: d.times[len(d.times)-1].End - 1}
}

// left yields each span of the samples of ptrs, pointers of key, that d leaves in one
// of
// its times, with the index of that time.
func (d *Delete) left(key uint32, ptrs Pointers) iter.Seq2[int, span] {
	return func(yield func(int, span) bool) {
		cut, early := d.early[key]
		if d.keys.Contains(key) && !early {
			return
		}
		for _, p := range ptrs.All() {
			for i, tr := range reached(d.times, p.First, p.Last) {
				sp := span{first: max(p.First, tr.Start), last: min(p.Last, tr.End-1)}
				if early {
					sp.first = max(sp.first, cut[i].End)
				}
				if sp.first <= sp.last && !yield(i, sp) {
					return
				}
			}
		}
	}
}

// recording holds what the live writers of a key need of its samples.
type recording struct {
	ch *keyEntry
	// The records of pre stand for the segments of ch that a part holds.
	pre *Preload
	// tips holds each claim of a live writer of ch that is no pin.
	tips []claimTip
	// unsaved holds the spans of the samples of ch that are not durable.
	unsaved []span
	// saved is the last stamp of the durable pointers of ch that end before first, when
	// some is true.
	first, saved telem.TimeStamp
	some         bool
}

// claimTip is a claim with the tip of its key.
type claimTip struct {
	*claim
	tip telem.TimeStamp
}

// recordingIn returns the recording of c for the times of a delete in sp.
func (c *keyEntry) recordingIn(sp span, pre *Preload) recording {
	r := recording{ch: c, pre: pre}
	for _, cl := range c.claims {
		if cl.live() && !cl.pinned && cl.reaches(sp.first, sp.last) {
			r.tips = append(r.tips, claimTip{claim: cl, tip: c.tip(cl, pre)})
		}
	}
	for _, u := range c.unsaved(sp.first) {
		r.unsaved = append(r.unsaved, u)
	}
	return r
}

// keep returns the end of the part of tr that a delete of the key can take while live
// writers record it: at most the newest durable sample that one of them can go on with,
// and before every sample that is not durable. It returns the start of tr when the
// delete can take nothing. newer is the first stamp in tr after the samples of a live
// writer that lie in it, or telem.TimeStampMax when there is none.
func (r *recording) keep(tr telem.TimeRange) (kept, newer telem.TimeStamp) {
	kept, newer = tr.End, telem.TimeStampMax
	records := false
	for _, cl := range r.tips {
		if cl.tip < tr.Start || !cl.reaches(tr.Start, tr.End-1) {
			continue
		}
		records = true
		if cl.tip >= tr.End {
			continue
		}
		kept = min(kept, cl.tip)
		for seg := range r.ch.stored(r.pre) {
			for _, p := range seg.Pointers.All() {
				if p.First > cl.tip && p.First < tr.End {
					newer = min(newer, p.First)
				}
			}
		}
	}
	first := telem.TimeStampMax
	for _, sp := range r.unsaved {
		if sp.last >= tr.Start && (records || sp.first < tr.End) {
			first = min(first, sp.first)
		}
	}
	if first == telem.TimeStampMax {
		return kept, newer
	}
	return max(tr.Start, min(kept, r.savedBefore(first))), newer
}

// savedBefore returns the last stamp of the durable pointers of the key that end before
// first, or telem.TimeStampMin when there is none. The times of a delete mostly ask for
// the same first, so r keeps the last answer.
func (r *recording) savedBefore(first telem.TimeStamp) telem.TimeStamp {
	if r.some && r.first == first {
		return r.saved
	}
	r.some, r.first, r.saved = true, first, telem.TimeStampMin
	for _, ptrs := range r.ch.stored(r.pre) {
		for _, p := range ptrs.All() {
			if p.Last < first {
				r.saved = max(r.saved, p.Last)
			}
		}
	}
	return r.saved
}

// clockStamps holds the durable pointers of a clock in rising order of alignment. No
// two
// of them hold the same sample.
type clockStamps struct {
	// pre is the preload whose records the pointers hold, or nil.
	pre  *Preload
	refs []Ref
}

func newClockStamps(clock *keyEntry, pre *Preload) *clockStamps {
	c := &clockStamps{pre: pre}
	for seg, ptrs := range clock.stored(pre) {
		for _, p := range ptrs.All() {
			c.refs = append(c.refs, Ref{Segment: seg, Pointer: p})
		}
	}
	slices.SortFunc(c.refs, func(a, b Ref) int {
		return cmp.Compare(a.Pointer.Alignment, b.Pointer.Alignment)
	})
	return c
}

// of returns the pointers of c whose samples overlap those of p.
func (c *clockStamps) of(p Pointer) []Ref {
	from := sort.Search(len(c.refs), func(i int) bool {
		return c.refs[i].Pointer.next() > p.Alignment
	})
	to := from
	for to < len(c.refs) && c.refs[to].Pointer.Alignment < p.next() {
		to++
	}
	return slices.Clone(c.refs[from:to])
}
