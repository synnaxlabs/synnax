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

// plan diffs s, the whole state at a switch, against the index of the last head. A part
// record that s no longer holds is dead. A part with half its records dead, or with a
// record whose segment s holds cut, is written again under a new identity. Sealed
// segments that no part holds go to a new part once their records pass the part size.
// The head holds the rest. Both s and each part keep their records in rising order of
// key, then identity, so plan walks them side by side.
func (o *Owner) plan(s *state.Snapshot) (plan, error) {
	pl := plan{index: &Index{limit: max(o.index.limit, s.Limits.Parts, 1)}}
	f := flatten(s)
	for _, p := range o.index.parts {
		p.Dead = slices.Clone(p.Dead)
		at := f.match(&p)
		dead, cut := p.deadCount(), false
		for i, j := range at {
			if j >= 0 && !sameSegment(f.segment(j), p.segs[i]) {
				cut = true
			}
		}
		switch {
		case dead == len(p.segs):
		case cut || 2*dead >= len(p.segs):
			pl.writes = append(pl.writes, partWrite{channels: f.channelsAt(at, p.keys)})
			f.part(at)
		default:
			pl.index.parts = append(pl.index.parts, p)
			f.part(at)
		}
	}
	if f.sealedSize() > o.cfg.PartSize {
		pl.writes = append(pl.writes, partWrite{channels: f.keep(true)})
		f.part(f.sealedAt())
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

// Oversized returns the size of the records of s of sealed segments that no part
// of parts holds, and reports whether it passes partSize, so that a switch moves them.
// A partSize of zero means 8 MiB, and a nil parts holds no part.
func Oversized(s *state.Snapshot, parts *Index, partSize int) (int, bool) {
	if partSize == 0 {
		partSize = defaultPartSize
	}
	f := flatten(s)
	if parts != nil {
		for _, p := range parts.parts {
			p.Dead = slices.Clone(p.Dead)
			f.part(f.match(&p))
		}
	}
	size := f.sealedSize()
	return size, size > partSize
}

// flat numbers the segments of a state in record order, and marks the ones that a part
// holds.
type flat struct {
	channels []channel
	// first holds the number of the first segment of each channel.
	first  []int
	parted []bool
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
	return f
}

// segment returns segment number j.
func (f *flat) segment(j int) state.Segment {
	i := sort.SearchInts(f.first, j+1) - 1
	return f.channels[i].segs[j-f.first[i]]
}

// match returns the number of the segment of each record of p, or -1 for a dead record,
// and kills each live record whose segment the state no longer holds.
func (f *flat) match(p *indexed) []int {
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
		if ci == len(f.channels) || f.channels[ci].key != p.keys[i] {
			p.kill(i)
			continue
		}
		segs := f.channels[ci].segs
		k, ok := slices.BinarySearchFunc(segs, seg.ID, compareID)
		if !ok {
			p.kill(i)
			continue
		}
		at[i] = f.first[ci] + k
	}
	return at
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

// keep returns the segments that no part holds, the sealed ones alone when sealed is
// true, as channels. A channel that keeps every segment shares the segments of the flat
// state, and the rest come from one slab of segments.
func (f *flat) keep(sealed bool) []channel {
	want := func(j int, seg state.Segment) bool {
		return !f.parted[j] && (seg.Sealed || !sealed)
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

// sealedAt returns the numbers of the sealed segments that no part holds.
func (f *flat) sealedAt() []int {
	var at []int
	for i, ch := range f.channels {
		for k, seg := range ch.segs {
			if j := f.first[i] + k; seg.Sealed && !f.parted[j] {
				at = append(at, j)
			}
		}
	}
	return at
}

// sealedSize returns the size in a head of the records of the sealed segments that no
// part holds.
func (f *flat) sealedSize() int {
	size := 0
	for i, ch := range f.channels {
		held := false
		for k, seg := range ch.segs {
			if seg.Sealed && !f.parted[f.first[i]+k] {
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
		a.Pointers.Len() != b.Pointers.Len() {
		return false
	}
	for i, p := range a.Pointers.All() {
		if p != b.Pointers.At(i) {
			return false
		}
	}
	return true
}
