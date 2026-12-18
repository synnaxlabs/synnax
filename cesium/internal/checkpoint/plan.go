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
	"cmp"
	"math"
	"slices"
	"sort"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
)

// plan is what a switch writes: the parts that it keeps, the parts that it writes, and
// the channels of the head.
type plan struct {
	index  *Index
	writes []partWrite
	head   []channel
}

type partWrite struct {
	id       uint64
	channels []channel
}

// plan folds the kills of s, the state at a switch, into the dead marks of the parts of
// the last head, and kills each record whose segment is a candidate of a rewrite. A
// part with half its records dead is written again under a new identity. A segment of
// s whose record a part holds live stays there. Sealed segments that no part holds and
// that are no candidates go to a new part once their records pass the part size. The
// head holds the rest, with the part range of each key. Both s and each part keep their
// records in rising order of key, then identity, so plan walks them side by side. It
// returns the error of match.
func (o *Owner) plan(s *state.Snapshot) (plan, error) {
	pl := plan{index: &Index{limit: max(o.index.limit, s.Limits.Parts, 1)}}
	f := flatten(s)
	kills := latestKills(s.Kills)
	for _, p := range o.index.parts {
		p.Dead = slices.Clone(p.Dead)
		p.fold(kills)
		at, err := f.match(&p)
		if err != nil {
			return plan{}, err
		}
		dead := p.deadCount()
		switch {
		case dead == len(p.segs):
		case 2*dead >= len(p.segs):
			pl.writes = append(pl.writes, partWrite{channels: f.channelsAt(at, p.keys)})
			f.part(at)
		default:
			pl.index.parts = append(pl.index.parts, p)
			f.part(at)
		}
	}
	if f.partableSize() > o.cfg.PartSize {
		pl.writes = append(pl.writes, partWrite{channels: f.keep(true)})
		f.part(f.partableAt())
	}
	pl.head = f.keep(false)
	if uint64(len(pl.writes)) > math.MaxUint64-pl.index.limit {
		return plan{}, errors.New("out of part identities")
	}
	for i := range pl.writes {
		pl.writes[i].id = pl.index.limit
		pl.index.limit++
	}
	return pl, nil
}

// tags returns a tag of each record of the parts that pl writes.
func (pl *plan) tags() []state.Tag {
	var tags []state.Tag
	for _, w := range pl.writes {
		for _, c := range w.channels {
			for _, seg := range c.segs {
				tags = append(tags, state.Tag{Part: w.id, Segment: seg})
			}
		}
	}
	return tags
}

// Oversized returns the size of the records of s that a part can hold, the sealed
// segments that no part of parts holds and that no rewrite has as a candidate, and
// reports whether it passes partSize, so that a switch moves them.
// A partSize of zero means 8 MiB, and a nil parts holds no part. It returns an error
// when s lacks the segment of a live record of parts.
func Oversized(s *state.Snapshot, parts *Index, partSize int) (int, bool, error) {
	if partSize == 0 {
		partSize = defaultPartSize
	}
	f := flatten(s)
	if parts != nil {
		for _, p := range parts.parts {
			p.Dead = slices.Clone(p.Dead)
			at, err := f.match(&p)
			if err != nil {
				return 0, false, err
			}
			f.part(at)
		}
	}
	size := f.partableSize()
	return size, size > partSize, nil
}

// flat numbers the segments of a state in record order, and marks the ones that a part
// holds and the candidates of a rewrite, which the head holds.
type flat struct {
	channels []channel
	// first holds the number of the first segment of each channel.
	first     []int
	parted    []bool
	candidate []bool
}

func flatten(s *state.Snapshot) *flat {
	f := &flat{
		channels: fileChannels(s.Channels),
		first:    make([]int, len(s.Channels)+1),
	}
	for i, ch := range f.channels {
		f.first[i+1] = f.first[i] + len(ch.segs)
	}
	f.parted = make([]bool, f.first[len(f.channels)])
	if len(s.Candidates) == 0 {
		return f
	}
	f.candidate = make([]bool, len(f.parted))
	for i, ch := range f.channels {
		for k, seg := range ch.segs {
			_, f.candidate[f.first[i]+k] = slices.BinarySearch(s.Candidates, seg.ID)
		}
	}
	return f
}

// isCandidate reports whether segment number j is a candidate of a rewrite.
func (f *flat) isCandidate(j int) bool { return f.candidate != nil && f.candidate[j] }

// partable reports whether segment number j, seg, may go to a new part: sealed, held by
// no part, and no candidate of a rewrite.
func (f *flat) partable(j int, seg state.Segment) bool {
	return seg.Sealed && !f.parted[j] && !f.isCandidate(j)
}

// segment returns segment number j.
func (f *flat) segment(j int) state.Segment {
	i := sort.SearchInts(f.first, j+1) - 1
	return f.channels[i].segs[j-f.first[i]]
}

// match returns the number of the segment of each live record of p, or -1 for a dead
// record, and kills each live record whose segment is a candidate of a rewrite. A kill
// marks dead the record of each change to a sealed segment that a part may hold, so the
// state holds each live record as it is. It returns an error when the state lacks the
// segment of a live record.
func (f *flat) match(p *indexed) ([]int, error) {
	at := make([]int, len(p.segs))
	ci := 0
	for i, seg := range p.segs {
		at[i] = -1
		if p.dead(i) {
			continue
		}
		for ci < len(f.channels) && f.channels[ci].key < p.keys[i] {
			ci++
		}
		var k int
		ok := ci < len(f.channels) && f.channels[ci].key == p.keys[i]
		if ok {
			k, ok = slices.BinarySearchFunc(f.channels[ci].segs, seg.ID, compareID)
		}
		if !ok {
			return nil, errors.Newf(
				"part %d holds a live record of segment %d of key %d that the state "+
					"does not hold",
				p.ID,
				seg.ID,
				p.keys[i],
			)
		}
		if invariants.Enabled && !sameSegment(f.channels[ci].segs[k], seg) {
			panic(errors.Newf(
				"checkpoint: part %d holds a live record of segment %d of key %d that "+
					"the state does not hold as it is",
				p.ID,
				seg.ID,
				p.keys[i],
			))
		}
		if j := f.first[ci] + k; f.isCandidate(j) {
			p.kill(i)
		} else {
			at[i] = j
		}
	}
	return at, nil
}

func compareID(s state.Segment, id uint64) int { return cmp.Compare(s.ID, id) }

// part marks the segments at as held by a part.
func (f *flat) part(at []int) {
	for _, j := range at {
		if j >= 0 {
			f.parted[j] = true
		}
	}
}

// channelsAt returns the segments at, with the key of each in keys, as channels.
func (f *flat) channelsAt(at []int, keys []uint32) []channel {
	var out []channel
	for i, j := range at {
		if j < 0 {
			continue
		}
		if len(out) == 0 || out[len(out)-1].key != keys[i] {
			out = append(out, channel{key: keys[i]})
		}
		c := &out[len(out)-1]
		c.segs = append(c.segs, f.segment(j))
	}
	return out
}

// withRanges returns head with the part range of each key of ranges. A key that only
// parts hold gets a channel with no segment. Both are in rising order of key.
func withRanges(head []channel, ranges []state.PartRange) []channel {
	if len(ranges) == 0 {
		return head
	}
	out := make([]channel, 0, len(head)+len(ranges))
	i := 0
	for _, r := range ranges {
		for ; i < len(head) && head[i].key < r.Key; i++ {
			out = append(out, head[i])
		}
		c := channel{key: r.Key, oldest: r.Oldest, newest: r.Newest}
		if i < len(head) && head[i].key == r.Key {
			c.segs = head[i].segs
			i++
		}
		out = append(out, c)
	}
	return append(out, head[i:]...)
}

// keep returns the segments that no part holds, the partable ones alone when partable
// is true, as channels. A channel that keeps every segment shares the segments of the
// flat state, and the rest come from one slab of segments.
func (f *flat) keep(partable bool) []channel {
	want := func(j int, seg state.Segment) bool {
		if partable {
			return f.partable(j, seg)
		}
		return !f.parted[j]
	}
	counts := make([]int, len(f.channels))
	var emitted, cutSegs int
	for i, ch := range f.channels {
		for k, seg := range ch.segs {
			if want(f.first[i]+k, seg) {
				counts[i]++
			}
		}
		if counts[i] > 0 {
			emitted++
		}
		if counts[i] > 0 && counts[i] < len(ch.segs) {
			cutSegs += counts[i]
		}
	}
	out := make([]channel, 0, emitted)
	segs := make([]state.Segment, 0, cutSegs)
	for i, ch := range f.channels {
		switch counts[i] {
		case 0:
			continue
		case len(ch.segs):
			out = append(out, ch)
			continue
		}
		start := len(segs)
		for k, seg := range ch.segs {
			if want(f.first[i]+k, seg) {
				segs = append(segs, seg)
			}
		}
		out = append(out, channel{key: ch.key, segs: segs[start:len(segs):len(segs)]})
	}
	return out
}

// partableAt returns the numbers of the partable segments.
func (f *flat) partableAt() []int {
	var at []int
	for i, ch := range f.channels {
		for k, seg := range ch.segs {
			if j := f.first[i] + k; f.partable(j, seg) {
				at = append(at, j)
			}
		}
	}
	return at
}

// partableSize returns the size in a head of the records of the partable segments.
func (f *flat) partableSize() int {
	size := 0
	for i, ch := range f.channels {
		held := false
		for k, seg := range ch.segs {
			if f.partable(f.first[i]+k, seg) {
				held = true
				size += int(headFormat.sizes[sectionSegs]) +
					seg.Pointers.Len()*int(headFormat.sizes[sectionPtrs])
			}
		}
		if held {
			size += int(headFormat.sizes[sectionChans])
		}
	}
	return size
}

func sameSegment(a, b state.Segment) bool {
	if a.Length != b.Length || a.TailCRC != b.TailCRC || a.Sealed != b.Sealed ||
		a.Kept != b.Kept || a.Pointers.Len() != b.Pointers.Len() {
		return false
	}
	for i, p := range a.Pointers.All() {
		if p != b.Pointers.At(i) {
			return false
		}
	}
	return true
}
