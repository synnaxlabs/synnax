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
	"iter"
	"slices"
	"sort"

	"github.com/synnaxlabs/x/telem"
)

// reached yields each of times that holds a stamp from first to last, with its index.
// The times rise and do not touch, and an empty one holds no stamp.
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

// reaches reports whether a pointer of ptrs shares a stamp with one of times.
func reaches(ptrs Pointers, times []telem.TimeRange) bool {
	for _, p := range ptrs.All() {
		for range reached(times, p.First, p.Last) {
			return true
		}
	}
	return false
}

// Times returns the times that d takes of key, which need not be one of its keys: those
// of the begin, at their indexes, each up to its end for key. An empty time takes
// nothing.
func (d *Delete) Times(key uint32) []telem.TimeRange {
	if cut, ok := d.cut[key]; ok {
		return cut
	}
	return d.times
}

// endAt ends time i of d for key at end, or at its start when end lies before it. It
// returns false when the time ends there or earlier.
func (d *Delete) endAt(key uint32, i int, end telem.TimeStamp) bool {
	times := d.Times(key)
	end = max(end, times[i].Start)
	if end >= times[i].End {
		return false
	}
	if _, ok := d.cut[key]; !ok {
		times = slices.Clone(times)
		d.cut[key] = times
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

// span returns the span from the start of the first time of d to the end of the last.
func (d *Delete) span() span {
	return span{first: d.times[0].Start, last: d.times[len(d.times)-1].End - 1}
}

// recording is what the live writers of a key need of its samples.
type recording struct {
	ch *keyEntry
	// The records of pre stand for the segments of ch that a part holds.
	pre *Preload
	// tips holds each live claim of ch that is no pin, with its tip.
	tips []claimTip
	// unsaved holds the spans of the samples of ch that are not durable.
	unsaved []span
	// saved is the last stamp of the durable pointers of ch that end before first.
	first, saved telem.TimeStamp
}

type claimTip struct {
	*claim
	tip telem.TimeStamp
}

// recordingIn returns the recording of c for the times of a delete that lie in sp.
func (c *keyEntry) recordingIn(sp span, pre *Preload) recording {
	r := recording{ch: c, pre: pre, first: telem.TimeStampMax}
	for _, cl := range c.claims {
		if cl.live() && !cl.pinned && cl.reaches(sp.first, sp.last) {
			r.tips = append(r.tips, claimTip{claim: cl, tip: c.tip(cl, pre)})
		}
	}
	for _, sp := range c.unsaved(sp.first) {
		r.unsaved = append(r.unsaved, sp)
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
		for _, ptrs := range r.ch.stored(r.pre) {
			_ = ptrs
		}
	}
	return kept, newer
}
