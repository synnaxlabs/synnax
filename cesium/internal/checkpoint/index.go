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
)

// defaultPartSize is the size of the sealed segment records in a head at which a switch
// moves them to a part.
const defaultPartSize = 8 << 20

// Index holds the parts that a head names, with the segment records of each. A switch
// finds the dead and cut records of each part against it.
type Index struct {
	parts []indexed
	// ranges are the part ranges of the head whose parts x holds, once its switch sets
	// them.
	ranges []state.PartRange
	// limit is the part identity limit.
	limit uint64
}

// indexed is a part with its segment records, in record order.
type indexed struct {
	part
	keys []uint32
	segs []state.Segment
}

// LoadParts reads each part that h names in the root fs, adds the segments of the parts
// that are not dead to s, the state that Read returns for h, and returns the index of
// the parts. It returns an error that wraps place.ErrCorrupt when a part is missing or
// fails its checks.
func LoadParts(fs xfs.FS, h Header, s *state.Snapshot) (*Index, error) {
	x := &Index{limit: s.Limits.Parts}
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
		x.parts = append(x.parts, index(p, channels))
	}
	x.merge(s)
	return x, nil
}

func index(p part, channels []channel) indexed {
	ip := indexed{part: p}
	for _, c := range channels {
		for _, seg := range c.segs {
			ip.keys = append(ip.keys, c.key)
			ip.segs = append(ip.segs, seg)
		}
	}
	return ip
}

// merge adds the segments of the parts of x that are not dead to s, each with the
// identity of its part.
func (x *Index) merge(s *state.Snapshot) {
	added := make(map[uint32][]state.Segment)
	for _, p := range x.parts {
		for i, seg := range p.segs {
			if !p.dead(i) {
				seg.Part = p.ID
				added[p.keys[i]] = append(added[p.keys[i]], seg)
			}
		}
	}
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

// Tags returns a tag for each segment of the parts of x that is not dead.
func (x *Index) Tags() []state.Tag {
	var tags []state.Tag
	for _, p := range x.parts {
		for i, seg := range p.segs {
			if !p.dead(i) {
				tags = append(tags, state.Tag{Part: p.ID, Segment: seg})
			}
		}
	}
	return tags
}

// rangesAfter returns the part range of each key that live records of the parts of x
// hold, in rising order of key. It returns the ranges of last when x holds the parts of
// last with the same dead marks, since the ranges depend on those alone.
func (x *Index) rangesAfter(last *Index) []state.PartRange {
	if last.ranges != nil && slices.EqualFunc(
		x.parts,
		last.parts,
		func(a, b indexed) bool { return a.ID == b.ID && bytes.Equal(a.Dead, b.Dead) },
	) {
		return last.ranges
	}
	return x.liveRanges()
}

// liveRanges returns the part range of each key that live records of the parts of x
// hold, in rising order of key.
func (x *Index) liveRanges() []state.PartRange {
	// held holds one range per key of each part with a live record of the key, as a
	// range of that part alone. Each part holds its keys in rising order.
	var n int
	for _, p := range x.parts {
		for i, key := range p.keys {
			if i == 0 || key != p.keys[i-1] {
				n++
			}
		}
	}
	held := make([]state.PartRange, 0, n)
	for _, p := range x.parts {
		for i, key := range p.keys {
			if p.dead(i) || (len(held) > 0 && held[len(held)-1].Key == key &&
				held[len(held)-1].Oldest == p.ID) {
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

func (p *indexed) fold(kills map[killTarget]state.Kill) {
	if len(kills) == 0 {
		return
	}
	for i, key := range p.keys {
		if killed(kills, p.Generation, key, p.segs[i].ID) {
			p.kill(i)
		}
	}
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
		p.Dead = make([]byte, (len(p.segs)+7)/8)
	}
	p.Dead[i/8] |= 1 << (i % 8)
}

// deadCount returns the number of dead segment records of p.
func (p *indexed) deadCount() int {
	n := 0
	for i := range p.segs {
		if p.dead(i) {
			n++
		}
	}
	return n
}
