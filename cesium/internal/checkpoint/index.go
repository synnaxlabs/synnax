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
	"bytes"
	"cmp"
	"os"
	"slices"

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// defaultPartSize is the size of the sealed segment records in a head at which a switch
// moves them to a part.
const defaultPartSize = 8 << 20

// Index holds the parts that a head names, with the key table of each. A switch folds
// kills into their dead marks, and reads through the cache the records that a fold or a
// rewrite needs.
type Index struct {
	parts []indexed
	// ranges are the part ranges of the head whose parts x holds, in rising order of
	// key. LoadParts or the switch of that head sets them.
	ranges []state.PartRange
	// limit is the part identity limit.
	limit uint64
	// tags holds a tag of each segment that LoadParts added.
	tags []state.Tag
}

// indexed is a part with its key table: the key of each of its channels, in rising
// order, the index of the first segment record of each, and the number of its records.
type indexed struct {
	part
	keys, firsts []uint32
	count        int
}

// LoadParts reads each part that h names in the root fs, adds to s, the state that Read
// returns for h, the segments of the parts that are live in it, and returns the index
// of the parts. It returns an error that wraps place.ErrCorrupt when a part is missing
// or fails its checks.
func LoadParts(fs xfs.FS, h Header, s *state.Snapshot) (*Index, error) {
	x := &Index{limit: s.Limits.Parts}
	kills := latestKills(s.Kills)
	added := make(map[uint32][]state.Segment)
	for _, c := range s.Channels {
		if c.Oldest != 0 {
			x.ranges = append(x.ranges, state.PartRange{
				Key:    c.Key,
				Oldest: c.Oldest,
				Newest: c.Newest,
				Size:   c.PartedSize,
			})
		}
	}
	for _, p := range h.parts {
		channels, err := readPart(fs, h.DB, p)
		if errors.Is(err, os.ErrNotExist) {
			err = errors.Wrapf(
				place.ErrCorrupt,
				"part %d that head %d names is missing",
				p.ID,
				h.Generation,
			)
		}
		if err != nil {
			return nil, err
		}
		ip := index(p, channels)
		i := 0
		for _, c := range channels {
			for _, seg := range c.segs {
				if live(p.Dead, i, p.Generation, c.key, seg.ID, kills) {
					added[c.key] = append(added[c.key], seg)
					x.tags = append(x.tags, state.Tag{Part: p.ID, Segment: seg})
				}
				i++
			}
		}
		x.parts = append(x.parts, ip)
	}
	merge(s, added)
	return x, nil
}

// index returns p with the key table of channels, the channels of p.
func index(p part, channels []channel) indexed {
	ip := indexed{
		part:   p,
		keys:   make([]uint32, len(channels)),
		firsts: make([]uint32, len(channels)),
	}
	for i, c := range channels {
		ip.keys[i], ip.firsts[i] = c.key, uint32(ip.count)
		ip.count += len(c.segs)
	}
	return ip
}

// killsByKey returns the kills of each key of kills, or nil for none.
func killsByKey(kills []state.Kill) map[uint32][]state.Kill {
	if len(kills) == 0 {
		return nil
	}
	byKey := make(map[uint32][]state.Kill)
	for _, k := range kills {
		byKey[k.Key] = append(byKey[k.Key], k)
	}
	return byKey
}

// merge adds the segments of added, the segments of each key, to s.
func merge(s *state.Snapshot, added map[uint32][]state.Segment) {
	if len(added) == 0 {
		return
	}
	for i, c := range s.Channels {
		segs, ok := added[c.Key]
		if !ok {
			continue
		}
		delete(added, c.Key)
		for seg := range c.All() {
			segs = append(segs, *seg)
		}
		s.Channels[i] = newChannel(c.Key, segs)
		s.Channels[i].Oldest, s.Channels[i].Newest = c.Oldest, c.Newest
	}
	for key, segs := range added {
		s.Channels = append(s.Channels, newChannel(key, segs))
	}
	slices.SortFunc(s.Channels, func(a, b *state.Channel) int {
		return cmp.Compare(a.Key, b.Key)
	})
}

// newChannel returns the state channel of key with segs, in any order.
func newChannel(key uint32, segs []state.Segment) *state.Channel {
	slices.SortFunc(
		segs,
		func(a, b state.Segment) int { return cmp.Compare(a.ID, b.ID) },
	)
	return state.NewChannel(key, segs...)
}

// Tags returns a tag for each segment that LoadParts added to its state.
func (x *Index) Tags() []state.Tag { return x.tags }

// bounds returns the indices of the first segment record of channel j of p and of the
// record after its last.
func (p *indexed) bounds(j int) (lo, hi int) {
	hi = p.count
	if j+1 < len(p.keys) {
		hi = int(p.firsts[j+1])
	}
	return int(p.firsts[j]), hi
}

// channel returns the index of the channel of key in the key table of p.
func (p *indexed) channel(key uint32) (int, bool) {
	return slices.BinarySearch(p.keys, key)
}

// rangesAfter returns the part range of each key that live records of the parts of x
// hold, in rising order of key, where grown is the change in the parted size of each
// key since last. It returns the ranges of last when x holds the parts of last with the
// same dead marks, since the ranges depend on those alone.
func (x *Index) rangesAfter(
	last *Index,
	grown map[uint32]telem.Size,
) []state.PartRange {
	if last.ranges != nil && slices.EqualFunc(
		x.parts,
		last.parts,
		func(a, b indexed) bool { return a.ID == b.ID && bytes.Equal(a.Dead, b.Dead) },
	) {
		return last.ranges
	}
	ranges := x.liveRanges()
	for i, r := range ranges {
		ranges[i].Size = last.size(r.Key) + grown[r.Key]
	}
	return ranges
}

// size returns the parted size of key in the head whose parts x holds.
func (x *Index) size(key uint32) telem.Size {
	i, ok := slices.BinarySearchFunc(
		x.ranges,
		key,
		func(r state.PartRange, key uint32) int { return cmp.Compare(r.Key, key) },
	)
	if !ok {
		return 0
	}
	return x.ranges[i].Size
}

// liveRanges returns the part range of each key that live records of the parts of x
// hold, in rising order of key, without its size.
func (x *Index) liveRanges() []state.PartRange {
	// held holds one range per key of each part with a live record of the key, as a
	// range of that part alone.
	var n int
	for _, p := range x.parts {
		n += len(p.keys)
	}
	held := make([]state.PartRange, 0, n)
	for _, p := range x.parts {
		for j, key := range p.keys {
			if lo, hi := p.bounds(j); !p.anyLive(lo, hi) {
				continue
			}
			held = append(held, state.PartRange{Key: key, Oldest: p.ID, Newest: p.ID})
		}
	}
	slices.SortFunc(held, func(a, b state.PartRange) int {
		return cmp.Or(cmp.Compare(a.Key, b.Key), cmp.Compare(a.Oldest, b.Oldest))
	})
	ranges := held[:0]
	for _, r := range held {
		if len(ranges) > 0 && ranges[len(ranges)-1].Key == r.Key {
			ranges[len(ranges)-1].Newest = r.Oldest
			continue
		}
		ranges = append(ranges, r)
	}
	return ranges
}

type killTarget struct {
	key     uint32
	all     bool
	segment uint64
}

// A newer kill covers every generation that an older kill of the same target covers.
func latestKills(kills []state.Kill) map[killTarget]state.Kill {
	if len(kills) == 0 {
		return nil
	}
	latest := make(map[killTarget]state.Kill, len(kills))
	for _, k := range kills {
		t := killTarget{key: k.Key, all: k.All}
		if !k.All {
			t.segment = k.Segment
		}
		if prev, ok := latest[t]; !ok || prev.Generation < k.Generation {
			latest[t] = k
		}
	}
	return latest
}

// killed reports whether kills marks dead the record of segment of key in a part that
// the switch of generation wrote.
func killed(
	kills map[killTarget]state.Kill,
	generation uint64,
	key uint32,
	segment uint64,
) bool {
	all, dropped := kills[killTarget{key: key, all: true}]
	if dropped && all.Generation >= generation {
		return true
	}
	seg, cut := kills[killTarget{key: key, segment: segment}]
	return cut && seg.Generation >= generation
}

// live reports whether record i of a part that the switch of generation wrote, the
// record of segment of key, is live in a head whose dead marks of the part are dead:
// neither a dead mark nor a kill of kills marks it.
func live(
	dead []byte,
	i int,
	generation uint64,
	key uint32,
	segment uint64,
	kills map[killTarget]state.Kill,
) bool {
	return !marked(dead, i) && !killed(kills, generation, key, segment)
}

// marked reports whether the bitmap dead marks record i.
func marked(dead []byte, i int) bool {
	return i/8 < len(dead) && dead[i/8]&(1<<(i%8)) != 0
}

// Parts returns the parts of x as a head names them, in rising order of identity, with
// their dead marks. A switch marks a copy of the dead marks, so they never change.
func (x *Index) Parts() []state.Part {
	parts := make([]state.Part, len(x.parts))
	for i, p := range x.parts {
		parts[i] = state.Part{ID: p.ID, Dead: p.Dead}
	}
	return parts
}

// refs returns the records of the parts of x that a head holds.
func (x *Index) refs() []part {
	refs := make([]part, len(x.parts))
	for i, p := range x.parts {
		refs[i] = p.part
	}
	return refs
}

// ids returns the identities of the parts of x.
func (x *Index) ids() set.Set[uint64] {
	ids := set.New[uint64]()
	for _, p := range x.parts {
		ids.Add(p.ID)
	}
	return ids
}

// dead reports whether the record at index i of p is dead.
func (p *part) dead(i int) bool { return marked(p.Dead, i) }

func (p *indexed) kill(i int) {
	if len(p.Dead) == 0 {
		p.Dead = make([]byte, (p.count+7)/8)
	}
	p.Dead[i/8] |= 1 << (i % 8)
}

// anyLive reports whether a record of p from lo to below hi is not dead.
func (p *indexed) anyLive(lo, hi int) bool {
	for i := lo; i < hi; i++ {
		if !p.dead(i) {
			return true
		}
	}
	return false
}

// deadCount returns the number of dead segment records of p.
func (p *indexed) deadCount() int {
	n := 0
	for i := range p.count {
		if p.dead(i) {
			n++
		}
	}
	return n
}
