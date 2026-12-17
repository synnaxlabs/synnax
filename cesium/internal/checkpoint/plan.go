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
	"maps"
	"math"
	"slices"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// plan is what a switch writes: the parts that it keeps, the parts that it writes, the
// channels of the head, and the kills that it keeps for the parts it cannot read.
type plan struct {
	index   *Index
	writes  []partWrite
	head    []channel
	carried []state.Kill
	// faults are the faults that the switch goes on from: a PartError for each part
	// whose records it could not read, and an error that names the first segment with a
	// stale tag.
	faults []error
	// grown is the change in the parted size of each key that the plan changes.
	grown map[uint32]telem.Size
}

type partWrite struct {
	id       uint64
	channels []channel
}

// switchWrites is the parts that the switch of generation wrote.
type switchWrites struct {
	generation uint64
	writes     []partWrite
}

// plan folds the kills of s, the state at a switch, into the dead marks of the parts of
// the last head. A part with half its records dead is written again under a new
// identity. A part whose records the fold or that write cannot read stays as it is, and
// the head keeps the kills of its keys that it could not fold. A sealed segment of s
// that a part holds live stays there: s tags it with the part, or a part that a switch
// wrote after the last Parted of s holds its record. Sealed segments that no part holds
// go to a new part once their records pass the part size, or when s tags one with a
// part that the last head does not name, so that the new part replaces the stale tag.
// The head holds the rest, with the part range of each key.
func (o *Owner) plan(s *state.Snapshot) (plan, error) {
	pl := plan{
		index: &Index{limit: max(o.index.limit, s.Limits.Parts, 1)},
		grown: make(map[uint32]telem.Size),
	}
	o.written = slices.DeleteFunc(o.written, func(w switchWrites) bool {
		return w.generation <= s.Parted
	})
	kills := killsByKey(s.Kills)
	killed := slices.Sorted(maps.Keys(kills))
	unfolded := set.New[state.Kill]()
	held := make(map[uint64]*indexed, len(o.index.parts))
	for _, p := range o.index.parts {
		p.Dead = slices.Clone(p.Dead)
		carried, err := o.fold(&pl, &p, killed, kills)
		dead := p.deadCount()
		if dead == p.count {
			continue
		}
		if err == nil && 2*dead >= p.count {
			var channels []channel
			if channels, err = o.liveRecords(&p); err == nil {
				pl.writes = append(pl.writes, partWrite{channels: channels})
				held[p.ID] = &p
				continue
			}
		}
		if err != nil {
			pl.faults = append(pl.faults, PartError{ID: p.ID, Err: err})
			unfolded.Add(carried...)
		}
		pl.index.parts = append(pl.index.parts, p)
		held[p.ID] = &p
	}
	for _, k := range s.Kills {
		if unfolded.Contains(k) {
			pl.carried = append(pl.carried, k)
		}
	}
	f := flatten(s)
	stale := f.markParted(held, o.writtenRecords(), latestKills(pl.carried))
	if stale != nil {
		pl.faults = append(pl.faults, stale)
	}
	if stale != nil || f.sealedSize() > o.cfg.PartSize {
		channels := f.keep(true)
		pl.writes = append(pl.writes, partWrite{channels: channels})
		for _, c := range channels {
			for _, seg := range c.segs {
				pl.grown[c.key] += seg.Pointers.Size()
			}
		}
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

// fold marks dead each record of p that a kill of kills names, of the generation of p
// or later, and takes its samples off the parted size of its key in pl. kills holds the
// kills of each key, and killed its keys in order. It reads the records of a key
// through the cache for a kill of one segment, and returns the kills of the keys whose
// records it could not read, with the error of the first such read.
func (o *Owner) fold(
	pl *plan,
	p *indexed,
	killed []uint32,
	kills map[uint32][]state.Kill,
) ([]state.Kill, error) {
	var (
		carried []state.Kill
		readErr error
	)
	for _, key := range killed {
		j, ok := p.channel(key)
		if !ok {
			continue
		}
		lo, hi := p.bounds(j)
		if !p.anyLive(lo, hi) {
			continue
		}
		ks := slices.DeleteFunc(slices.Clone(kills[key]), func(k state.Kill) bool {
			return k.Generation < p.Generation
		})
		if len(ks) == 0 {
			continue
		}
		if slices.ContainsFunc(ks, func(k state.Kill) bool { return k.All }) {
			for i := lo; i < hi; i++ {
				p.kill(i)
			}
			// The last head folded each older Drop, so a live record means that this
			// one came after its snapshot, and ended each record of key in its parts.
			pl.grown[key] = -o.index.size(key)
			continue
		}
		e, _, err := o.cache.records(p.ID, key, false)
		if err != nil {
			carried = append(carried, ks...)
			if readErr == nil {
				readErr = err
			}
			continue
		}
		for _, k := range ks {
			i, ok := slices.BinarySearchFunc(e.segs, k.Segment, compareID)
			if ok && !p.dead(lo+i) {
				p.kill(lo + i)
				pl.grown[key] -= e.segs[i].Pointers.Size()
			}
		}
	}
	return carried, readErr
}

// liveRecords reads the live records of p through the cache, as the channels of a new
// part.
func (o *Owner) liveRecords(p *indexed) ([]channel, error) {
	var channels []channel
	for j, key := range p.keys {
		lo, hi := p.bounds(j)
		if !p.anyLive(lo, hi) {
			continue
		}
		e, _, err := o.cache.records(p.ID, key, false)
		if err != nil {
			return nil, err
		}
		c := channel{key: key}
		for i, seg := range e.segs {
			if !p.dead(lo + i) {
				c.segs = append(c.segs, seg)
			}
		}
		channels = append(channels, c)
	}
	return channels, nil
}

// writtenRecords returns where the parts that the switches after the last Parted of the
// state wrote hold each segment: the identity of the part and the index of its record,
// newest switch first.
func (o *Owner) writtenRecords() map[uint64]record {
	if len(o.written) == 0 {
		return nil
	}
	at := make(map[uint64]record)
	for _, w := range slices.Backward(o.written) {
		for _, pw := range w.writes {
			i := 0
			for _, c := range pw.channels {
				for _, seg := range c.segs {
					if _, ok := at[seg.ID]; !ok {
						at[seg.ID] = record{part: pw.id, index: i, seg: seg}
					}
					i++
				}
			}
		}
	}
	return at
}

// record is the record of a segment in a part, at index.
type record struct {
	part  uint64
	index int
	seg   state.Segment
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
// A partSize of zero means 8 MiB, and a nil parts holds no part. It returns an error
// when s lacks the segment of a live record of parts.
func Oversized(s *state.Snapshot, parts *Index, partSize int) (int, bool, error) {
	if partSize == 0 {
		partSize = defaultPartSize
	}
	f := flatten(s)
	if parts != nil {
		at := make(map[uint64]int, len(f.parted))
		for i, ch := range f.channels {
			for k, seg := range ch.segs {
				at[seg.ID] = f.first[i] + k
			}
		}
		for _, t := range parts.tags {
			j, ok := at[t.Segment.ID]
			if !ok {
				return 0, false, errors.Newf(
					"part %d holds a live record of segment %d that the state does "+
						"not hold",
					t.Part,
					t.Segment.ID,
				)
			}
			f.parted[j] = true
		}
	}
	size := f.sealedSize()
	return size, size > partSize, nil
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

// markParted marks the sealed segments of f that a part holds live: held holds the
// parts of the plan after the fold, by identity, written where the parts that the
// switches after the last Parted of the state wrote hold each segment, and carried the
// kills that the head keeps. It returns an error that names the first segment
// that the state tags with a part that held does not hold, which it leaves unmarked.
func (f *flat) markParted(
	held map[uint64]*indexed,
	written map[uint64]record,
	carried map[killTarget]state.Kill,
) error {
	var stale error
	for i, ch := range f.channels {
		for k, seg := range ch.segs {
			if !seg.Sealed {
				continue
			}
			if r, ok := written[seg.ID]; ok {
				p, kept := held[r.part]
				if kept &&
					live(p.Dead, r.index, p.Generation, ch.key, seg.ID, carried) {
					if invariants.Enabled && !sameSegment(seg, r.seg) {
						panic(errors.Newf(
							"checkpoint: part %d holds a live record of segment %d "+
								"of key %d that the state does not hold as it is",
							r.part,
							seg.ID,
							ch.key,
						))
					}
					f.parted[f.first[i]+k] = true
				}
				continue
			}
			if seg.Part == 0 {
				continue
			}
			if _, ok := held[seg.Part]; !ok {
				if stale == nil {
					stale = errors.Newf(
						"the state tagged segment %d of key %d with part %d, which "+
							"the last head does not name, so the switch wrote it to "+
							"a new part",
						seg.ID,
						ch.key,
						seg.Part,
					)
				}
				continue
			}
			f.parted[f.first[i]+k] = true
		}
	}
	return stale
}

func compareID(s state.Segment, id uint64) int { return cmp.Compare(s.ID, id) }

// part marks the segments at as held by a part.
func (f *flat) part(at []int) {
	for _, j := range at {
		f.parted[j] = true
	}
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
		c := channel{key: r.Key, oldest: r.Oldest, newest: r.Newest, partedSize: r.Size}
		if i < len(head) && head[i].key == r.Key {
			c.segs = head[i].segs
			i++
		}
		out = append(out, c)
	}
	return append(out, head[i:]...)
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
