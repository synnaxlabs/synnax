// Copyright 2027 Synnax Labs, Inc.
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
	"slices"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// defaultPartSize is the size of the sealed segment records in a head at which a switch
// moves them to a part.
const defaultPartSize = 8 << 20

// Index holds the parts that a head names, with the key table of each that a switch
// read. A switch folds kills into their dead marks, and reads through the cache the
// records that a fold or a rewrite needs.
type Index struct {
	parts []indexed
	// ranges are the part ranges of the head whose parts x holds, in rising order of
	// key.
	ranges []state.PartRange
	// generation is the generation of the log of that head.
	generation uint64
	// limit is the part identity limit.
	limit uint64
}

// indexed is a part with its key table.
type indexed struct {
	part
	keyTable
	// unread is true until a switch reads the key table. Until then, keys are the keys
	// of which the part can hold a live record.
	unread bool
}

// NewIndex returns the index of the parts that h names, where s is the state that Read
// returns with h. It reads no part: the first switch that needs a key table reads it.
func NewIndex(h Header, s *state.Snapshot) *Index {
	x := &Index{
		parts:      make([]indexed, len(h.parts)),
		generation: h.Generation,
		limit:      s.Limits.Parts,
	}
	for i, p := range h.parts {
		x.parts[i] = indexed{part: p, unread: true}
	}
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
	return x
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

// KillsIn returns the kills lookup of Scan and Salvage for the part p. keys rise, and
// chs holds the channel of each, or nil for none. The lookup returns false for a key
// whose channel cannot hold a live record of p.
func KillsIn(
	p state.Part,
	keys []uint32,
	chs []*state.Channel,
) func(key uint32) ([]state.Kill, bool) {
	return func(key uint32) ([]state.Kill, bool) {
		i, ok := slices.BinarySearch(keys, key)
		if !ok || !chs[i].MayHold(p.ID) {
			return nil, false
		}
		return chs[i].Kills, true
	}
}

// read reads the key table of p through c, unless p has it. It returns a PartError.
func (p *indexed) read(c *Cache) error {
	if !p.unread {
		return nil
	}
	t, err := c.keyTable(p.ID)
	if err != nil {
		return err
	}
	p.keyTable, p.unread = t, false
	return nil
}

// rangesAfter returns the part range of each key that live records of the parts of x
// hold, in rising order of key, where grown has each key that a Drop ended since last
// and the change in the parted size of each key. It returns the ranges of last when
// grown is empty and x holds the parts of last, each as unread as it was and with the
// same dead marks.
func (x *Index) rangesAfter(
	last *Index,
	grown map[uint32]telem.Size,
) []state.PartRange {
	if len(grown) == 0 && slices.EqualFunc(
		x.parts,
		last.parts,
		func(a, b indexed) bool {
			return a.ID == b.ID && a.unread == b.unread && bytes.Equal(a.Dead, b.Dead)
		},
	) {
		return last.ranges
	}
	ranges := x.liveRanges()
	for i, r := range ranges {
		ranges[i].Size = last.size(r.Key) + grown[r.Key]
	}
	return ranges
}

// rangeOf returns the part range of key in the head whose parts x holds, and false when
// no part holds a live record of key.
func (x *Index) rangeOf(key uint32) (state.PartRange, bool) {
	i, ok := slices.BinarySearchFunc(
		x.ranges,
		key,
		func(r state.PartRange, key uint32) int { return cmp.Compare(r.Key, key) },
	)
	if !ok {
		return state.PartRange{}, false
	}
	return x.ranges[i], true
}

// size returns the parted size of key in the head whose parts x holds.
func (x *Index) size(key uint32) telem.Size {
	r, _ := x.rangeOf(key)
	return r.Size
}

// liveRanges returns the part range of each key that live records of the parts of x
// hold, or can hold in a part whose key table no switch read, in rising order of key,
// without its size.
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
			if !p.unread && !p.anyLive(p.bounds(j)) {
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

// latestKills returns the newest kill of each target. It covers every generation that
// an older kill of the same target covers.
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
	if dropped(kills, generation, key) {
		return true
	}
	seg, cut := kills[killTarget{key: key, segment: segment}]
	return cut && seg.Generation >= generation
}

// dropped reports whether kills drops key, and so each record of key, in a part that
// the switch of generation wrote.
func dropped(kills map[killTarget]state.Kill, generation uint64, key uint32) bool {
	all, ok := kills[killTarget{key: key, all: true}]
	return ok && all.Generation >= generation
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

// liveOnly returns a function that takes the records of a part and calls yield with
// each live one. The switch of generation wrote the part, and dead holds its dead
// marks. The records of a key must come one after the other, each with its index in the
// part. kills returns the kills of a key, and false for a key whose records liveOnly
// leaves out.
func liveOnly(
	dead []byte,
	generation uint64,
	kills func(key uint32) ([]state.Kill, bool),
	yield func(key uint32, record state.Segment),
) func(i int, key uint32, seg state.Segment) {
	var (
		last        uint32
		asked, want bool
		marked      map[killTarget]state.Kill
	)
	return func(i int, key uint32, seg state.Segment) {
		if !asked || key != last {
			var ks []state.Kill
			ks, want = kills(key)
			marked, last, asked = latestKills(ks), key, true
		}
		if want && live(dead, i, generation, key, seg.ID, marked) {
			yield(key, seg)
		}
	}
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

func (x *Index) ids() set.Set[uint64] {
	ids := set.New[uint64]()
	for _, p := range x.parts {
		ids.Add(p.ID)
	}
	return ids
}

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

func (p *indexed) deadCount() int {
	n := 0
	for i := range p.count {
		if p.dead(i) {
			n++
		}
	}
	return n
}
