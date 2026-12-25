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
	"encoding/binary"
	"iter"
	"os"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/lru"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// defaultCacheSize is the budget of the part cache of an owner whose Config sets none.
const defaultCacheSize = 64 << 20

// Cache holds verified records up to a byte budget. Each shard drops its least recently
// used entries first. A Cache is safe for concurrent use.
type Cache struct {
	fs     xfs.FS
	db     uint64
	shards []shard
	slots  []atomic.Pointer[packedPart]
	mu     struct {
		sync.Mutex
		spare decodeBuffer
	}
}

type shard struct {
	budget int
	mu     struct {
		sync.Mutex
		order   *partOrder
		parts   map[uint64]*namedPart
		entries *lru.Cache[cacheKey, cacheEntry]
	}
}

type namedPart struct {
	part
	name   string
	packed bool
}

// decodeBuffer backs one load. No record in the cache may refer to it.
type decodeBuffer struct {
	data []byte
	ptrs []state.Pointer
}

// A layout entry holds all channels when they fit in one chunk and the budget.
// Otherwise each key has a separate entry. A window entry has part 0 and the stamps of
// its range.
type cacheKey struct {
	part        uint64
	key         uint32
	layout      bool
	first, last telem.TimeStamp
}

type packedPart struct {
	id, generation uint64
	channels       []channel
}

func (p *packedPart) size() int {
	size := 192 + 48*cap(p.channels)
	for _, ch := range p.channels {
		size += recordsSize(ch.segs)
	}
	return size
}

// recordsSize estimates the bytes that segs hold in memory.
func recordsSize(segs []state.Segment) int {
	size := 112 * cap(segs)
	for _, seg := range segs {
		size += 48 * max(0, seg.Pointers.Len()-1)
	}
	return size
}

func (p *packedPart) records(key uint32) batch {
	i := sort.Search(len(p.channels), func(i int) bool {
		return p.channels[i].key >= key
	})
	if i == len(p.channels) || p.channels[i].key != key {
		return batch{}
	}
	ch := p.channels[i]
	return batch{segs: ch.segs, first: int(ch.first), generation: p.generation}
}

// users returns the keys other than clock that hold a record on clock, in rising order.
func (p *packedPart) users(clock uint32) []uint32 {
	var keys []uint32
	for _, ch := range p.channels {
		if ch.key != clock && slices.ContainsFunc(
			ch.segs,
			func(seg state.Segment) bool { return seg.Clock == clock },
		) {
			keys = append(keys, ch.key)
		}
	}
	return keys
}

type cacheEntry struct {
	window  *Window
	first   int
	packed  *packedPart
	layout  *partLayout
	records []state.Segment
	index   []reachEntry
}

// reachEntry is a place in the time index of the records of a key, which orders the
// records with pointers by their lowest stamp. low is the lowest First of the record at
// the place, and reach the highest Last of the records up to the place.
type reachEntry struct {
	low, reach telem.TimeStamp
	record     int
}

// indexOf returns the time index of records.
func indexOf(records []state.Segment) []reachEntry {
	index := make([]reachEntry, 0, len(records))
	for i, seg := range records {
		if seg.Pointers.Len() == 0 {
			continue
		}
		e := reachEntry{low: telem.TimeStampMax, reach: telem.TimeStampMin, record: i}
		for j := range seg.Pointers.Len() {
			p := seg.Pointers.At(j)
			e.low, e.reach = min(e.low, p.First), max(e.reach, p.Last)
		}
		index = append(index, e)
	}
	slices.SortFunc(
		index,
		func(a, b reachEntry) int { return cmp.Compare(a.low, b.low) },
	)
	for i := 1; i < len(index); i++ {
		index[i].reach = max(index[i].reach, index[i-1].reach)
	}
	return index
}

// stamps is the time range from first to last that the pointers of a record reach.
type stamps struct{ first, last telem.TimeStamp }

// reach reports whether the stamps of p share one with s.
func (s stamps) reach(p *namedPart) bool {
	return s.first <= p.Last && p.First <= s.last
}

// search is a search for the records of a key whose pointers reach stamps.
type search struct {
	stamps
	// pre is the preload that the search fills, or nil for a search for users.
	pre *state.Preload
}

// skip reports whether the search needs no record of p. It marks on the preload each
// side of the range on which it leaves a part unsearched.
func (s *search) skip(p *namedPart) bool {
	near := s.pre != nil && s.pre.Neighbors
	if s.pre != nil && !near {
		s.pre.Earlier = s.pre.Earlier || p.First <= s.last
		s.pre.Later = s.pre.Later || p.Last >= s.first
	}
	if s.reach(p) {
		return false
	}
	switch {
	case !near || s.beyond(p):
	case s.pre.Upper > s.last && p.First >= s.pre.Upper:
		s.pre.Later = true
	case s.pre.Lower < s.first && p.Last <= s.pre.Lower ||
		p.Last < s.first && s.pre.AfterOnly:
		s.pre.Earlier = true
	default:
		return false
	}
	return true
}

// beyond reports whether neither neighbor can be closer in p.
func (s *search) beyond(p *namedPart) bool {
	left, right := s.pre.Before, s.pre.After
	return left.Samples != 0 && p.Last <= left.Last ||
		right.Samples != 0 && p.First >= right.First
}

// neighbors sets the nearest live pointers of b on each side of the range in the
// preload. dead holds the dead marks of the part of b, and kills the latest kills of
// key.
func (s *search) neighbors(
	b batch,
	dead []byte,
	key uint32,
	kills map[killTarget]state.Kill,
) {
	left, right := &s.pre.Before, &s.pre.After
	// A record can hold pointers on both sides, in any order.
	visit := func(i int) {
		seg := b.segs[i]
		if !live(dead, b.first+i, b.generation, key, seg.ID, kills) {
			return
		}
		if _, included := seg.Pointers.Reaching(s.first, s.last); included {
			return
		}
		for _, p := range seg.Pointers.All() {
			if p.Last < s.first && (left.Samples == 0 || p.Last > left.Last) {
				*left = p
			}
			if p.First > s.last && (right.Samples == 0 || p.First < right.First) {
				*right = p
			}
		}
	}
	if b.index == nil {
		for i := range b.segs {
			visit(i)
		}
		return
	}
	k := b.after(s.last)
	for i := k - 1; i >= 0; i-- {
		if left.Samples != 0 && b.index[i].reach <= left.Last {
			break
		}
		visit(b.index[i].record)
	}
	for ; k < len(b.index); k++ {
		if right.Samples != 0 && b.index[k].low >= right.First {
			break
		}
		visit(b.index[k].record)
	}
}

// partLayout is what a load of the records of a part needs: its header, its sections,
// the checksum of each chunk, and its channel records.
type partLayout struct {
	h    Header
	secs [sectionCount + 1]section
	sums []uint32
	// keys holds the key of each channel record, and firsts the index of its first
	// segment record.
	keys, firsts []uint32
	// clocks holds the clocks that the data segments of the part name, in rising order.
	clocks []uint32
}

func newCache(fs xfs.FS, db uint64, budget int) *Cache {
	c := &Cache{fs: fs, db: db}
	// One spare holds a file with one chunk and its decoded pointers.
	if budget >= 8*chunkSize {
		// An even slot count puts colliding parts under the same shard lock.
		n := min(budget, defaultCacheSize) / chunkSize &^ 1
		c.slots = make([]atomic.Pointer[packedPart], n)
		budget -= 3*chunkSize + 8*n
		c.mu.spare.data = make([]byte, bodyStart+sectorSize)
	}
	n := 1
	if budget >= 10*chunkSize {
		n = 2
	}
	c.shards = make([]shard, n)
	for i := range c.shards {
		s := &c.shards[i]
		s.budget = budget / n
		s.mu.entries = lru.New[cacheKey, cacheEntry](s.budget)
		s.mu.parts = make(map[uint64]*namedPart)
	}
	return c
}

func (c *Cache) shardOf(id uint64) *shard {
	return &c.shards[id&uint64(len(c.shards)-1)]
}

// Each slot points into the LRU. The shard lock serializes changes to a slot.
func (c *Cache) slot(id uint64) *atomic.Pointer[packedPart] {
	return &c.slots[id%uint64(len(c.slots))]
}

func (c *Cache) invalidate(id uint64) {
	slot := c.slot(id)
	if p := slot.Load(); p != nil && p.id == id {
		slot.Store(nil)
	}
}

// A part identity never repeats. Dead marks differ between heads.
func (c *Cache) name(refs []part, parts []state.Part) {
	for _, p := range refs {
		s := c.shardOf(p.ID)
		s.mu.Lock()
		if s.mu.parts[p.ID] == nil {
			p.Dead = nil
			packed := len(c.slots) > 0 && p.Length > bodyStart &&
				p.Length <= bodyStart+chunkSize+4
			s.mu.parts[p.ID] = &namedPart{part: p, name: PartName(p.ID), packed: packed}
		}
		s.mu.Unlock()
	}
	s := c.shardOf(0)
	var order *partOrder
	budget := s.budget
	if len(parts) > 0 {
		o := newOrder(parts, refs)
		size := o.size + 72*cap(refs) + 8*(cap(o.byFirst)+cap(o.byLast))
		if size <= budget {
			order, budget = o, budget-size
			o.available = budget
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mu.order = order
	for _, old := range s.mu.entries.SetBudget(budget, c.required) {
		if old.packed != nil {
			c.invalidate(old.packed.id)
		}
	}
	c.evict(s)
}

// Forget drops the part id, which no read may use. The entries of a part that the cache
// does not name stay until the budget drops them, since no read gets them.
func (c *Cache) Forget(id uint64) {
	s := c.shardOf(id)
	s.mu.Lock()
	if len(c.slots) > 0 {
		c.invalidate(id)
	}
	delete(s.mu.parts, id)
	s.mu.Unlock()
	s = c.shardOf(0)
	s.mu.Lock()
	defer s.mu.Unlock()
	if o := s.mu.order; o != nil {
		if _, ok := slices.BinarySearchFunc(o.parts, id, byID); ok {
			s.mu.order = nil
			s.mu.entries.SetBudget(s.budget, c.required)
		}
	}
}

// named returns the part id, which no caller may change.
func (c *Cache) named(id uint64) (*namedPart, bool) {
	s := c.shardOf(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.mu.parts[id]
	return p, p != nil
}

// Before reports whether a range ending at end precedes every part of ch. It reads
// only the bounds that the head names, even if a part is missing on disk.
func (c *Cache) Before(ch *state.Channel, end telem.TimeStamp) (bool, error) {
	lo, hi, err := rangeOf(ch.Key, ch.Parts, ch.Oldest, ch.Newest)
	if err != nil {
		return false, err
	}
	for _, hp := range ch.Parts[lo:hi] {
		p, ok := c.named(hp.ID)
		if !ok {
			return false, errUnnamed(hp.ID)
		}
		if p.First < end {
			return false, nil
		}
	}
	return true, nil
}

// Clocks returns the clocks that the records of ch in its parts can name, in rising
// order. It reads no records of a part that is not packed, and gives every clock that
// the data segments of that part name. It returns the errors of Reaching.
func (c *Cache) Clocks(ch *state.Channel) ([]uint32, error) {
	lo, hi, err := rangeOf(ch.Key, ch.Parts, ch.Oldest, ch.Newest)
	if err != nil {
		return nil, err
	}
	var out []uint32
	add := func(clock uint32) {
		if i, ok := slices.BinarySearch(out, clock); !ok {
			out = slices.Insert(out, i, clock)
		}
	}
	for _, hp := range ch.Parts[lo:hi] {
		p, ok := c.named(hp.ID)
		if !ok {
			return nil, errUnnamed(hp.ID)
		}
		if p.packed {
			packed, _, err := c.packed(p, false)
			if err != nil {
				return nil, err
			}
			for _, seg := range packed.records(ch.Key).segs {
				add(seg.Clock)
			}
			continue
		}
		l, _, err := c.layout(p, false)
		if err != nil {
			return nil, partError(p.part, err)
		}
		if _, ok := slices.BinarySearch(l.keys, ch.Key); ok {
			for _, clock := range l.clocks {
				add(clock)
			}
		}
	}
	return out, nil
}

// Reaching appends to the Segments of p the live records of ch, a Channel with a part
// range, whose pointers reach the stamps from first to last, in rising order of
// identity. A record is live when its dead mark is clear and no kill of ch marks it.
// Only a search for Neighbors reads records outside the range. With cachedOnly, it
// reads no part, and returns false when the cache lacks a part or records that it
// needs. It reads only the chunks that hold the records, and reads a range of the part
// a second time when its read or its check fails. It returns a PartError for a part
// that it cannot read. The error wraps place.ErrCorrupt when a chunk fails twice, and
// when a file is missing or not the part that the head names.
func (c *Cache) Reaching(
	p *state.Preload,
	ch *state.Channel,
	first, last telem.TimeStamp,
	cachedOnly bool,
) (bool, error) {
	lo, hi, err := rangeOf(ch.Key, ch.Parts, ch.Oldest, ch.Newest)
	if err != nil {
		return false, err
	}
	var (
		n      = len(p.Segments)
		segs   = p.Segments
		s      = search{first: first, last: last, pre: p}
		marked = latestKills(ch.Kills)
		ok     bool
	)
	if p.Neighbors {
		p.Lower, p.Upper = first, last
		if r, ok := ch.At(ch.SearchGE(first) - 1); ok {
			p.Lower = r.Pointer.Last
		}
		if r, ok := ch.At(ch.SearchGE(last)); ok && r.Pointer.First > last {
			p.Upper = r.Pointer.First
		}
	}
	for _, hp := range ch.Parts[lo:hi] {
		if segs, ok, err = c.reachingPart(
			hp,
			ch.Key,
			marked,
			&s,
			segs,
			cachedOnly,
		); err != nil || !ok {
			return false, err
		}
	}
	slices.SortFunc(
		segs[n:],
		func(a, b state.Segment) int { return cmp.Compare(a.ID, b.ID) },
	)
	p.Segments = segs
	return true, nil
}

// Next returns the earliest pointer that ends at or after from among the live records
// in the parts of ch and next, a retained candidate or the zero Ref. It skips parts
// that cannot improve next. It returns the errors of Reaching.
func (c *Cache) Next(
	ch *state.Channel,
	from telem.TimeStamp,
	next state.Ref,
) (state.Ref, bool, error) {
	lo, hi, err := rangeOf(ch.Key, ch.Parts, ch.Oldest, ch.Newest)
	if err != nil {
		return state.Ref{}, false, err
	}
	found := next.Pointer.Samples != 0
	marked := latestKills(ch.Kills)
	for _, hp := range ch.Parts[lo:hi] {
		p, ok := c.named(hp.ID)
		if !ok {
			return state.Ref{}, false, errUnnamed(hp.ID)
		}
		if p.Last < from || (found && next.Pointer.First <= p.First) {
			continue
		}
		b, _, err := c.records(hp.ID, ch.Key, false)
		if err != nil {
			return state.Ref{}, false, err
		}
		for low, i := range b.from(from) {
			if found && next.Pointer.First <= low {
				break
			}
			seg := b.segs[i]
			ptr, ok := seg.Pointers.Next(from)
			if !ok || (found && next.Pointer.First <= ptr.First) ||
				!live(hp.Dead, b.first+i, b.generation, ch.Key, seg.ID, marked) {
				continue
			}
			seg.Part = hp.ID
			next, found = state.Ref{Segment: seg, Pointer: ptr}, true
		}
	}
	return next, found, nil
}

// Newest returns the pointer that ends last among the live records in the parts of ch,
// with its record. It skips parts that cannot improve the pointer that it found. It
// returns the errors of Reaching.
func (c *Cache) Newest(ch *state.Channel) (state.Ref, bool, error) {
	lo, hi, err := rangeOf(ch.Key, ch.Parts, ch.Oldest, ch.Newest)
	if err != nil {
		return state.Ref{}, false, err
	}
	var (
		newest state.Ref
		found  bool
	)
	marked := latestKills(ch.Kills)
	for _, hp := range slices.Backward(ch.Parts[lo:hi]) {
		p, ok := c.named(hp.ID)
		if !ok {
			return state.Ref{}, false, errUnnamed(hp.ID)
		}
		if found && p.Last <= newest.Pointer.Last {
			continue
		}
		b, _, err := c.records(hp.ID, ch.Key, false)
		if err != nil {
			return state.Ref{}, false, err
		}
		for i, seg := range b.segs {
			if !live(hp.Dead, b.first+i, b.generation, ch.Key, seg.ID, marked) {
				continue
			}
			for _, ptr := range seg.Pointers.All() {
				if !found || newest.Pointer.Last < ptr.Last {
					seg.Part = hp.ID
					newest, found = state.Ref{Segment: seg, Pointer: ptr}, true
				}
			}
		}
	}
	return newest, found, nil
}

// Scan calls yield with the key and each live record of the part hp, in rising order of
// key and of identity. kills returns the kills of a key, and false for a key of which
// hp holds no live record. Scan reads the whole part once, and keeps nothing of it in
// the cache. It returns the errors of Reaching, before any call of yield.
func (c *Cache) Scan(
	hp state.Part,
	kills func(key uint32) ([]state.Kill, bool),
	yield func(key uint32, record state.Segment),
) error {
	p, ok := c.named(hp.ID)
	if !ok {
		return errUnnamed(hp.ID)
	}
	channels, err := p.readChannels(c.fs, c.db)
	if err != nil {
		return partError(p.part, err)
	}
	i := 0
	for _, ch := range channels {
		ks, ok := kills(ch.key)
		marked := latestKills(ks)
		for _, seg := range ch.segs {
			if ok && live(hp.Dead, i, p.Generation, ch.key, seg.ID, marked) {
				yield(ch.key, seg)
			}
			i++
		}
	}
	return nil
}

// reachingPart appends to out the live records of key in hp whose pointers reach s, in
// no order, and returns out and true. Each record names hp. With cachedOnly, it reads
// no part, and returns false when the cache lacks the part or its records. It returns
// no records with an error.
func (c *Cache) reachingPart(
	hp state.Part,
	key uint32,
	kills map[killTarget]state.Kill,
	s *search,
	out []state.Segment,
	cachedOnly bool,
) ([]state.Segment, bool, error) {
	if p, ok := c.named(hp.ID); ok && s.skip(p) {
		return out, true, nil
	}
	e, ok, err := c.records(hp.ID, key, cachedOnly)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return out, false, nil
	}
	if s.pre != nil && s.pre.Neighbors {
		s.neighbors(e, hp.Dead, key, kills)
	}
	for i := range e.reaching(s.first, s.last) {
		seg := e.segs[i]
		if live(hp.Dead, e.first+i, e.generation, key, seg.ID, kills) {
			seg.Part = hp.ID
			out = append(out, seg)
		}
	}
	return out, true, nil
}

// Users appends to out each record in parts of a key other than clock that names clock
// as its clock and whose pointers reach the stamps from first to last, and returns out
// and true. It leaves out the records that the dead marks of parts mark, but it knows
// no kills. Each record names its part. It reads no records of a part that names no
// data segment of clock or whose stamps miss the range. With cachedOnly, it reads no
// part, and returns out unchanged and false when the cache lacks a part or records that
// it needs.
func (c *Cache) Users(
	clock uint32,
	parts []state.Part,
	first, last telem.TimeStamp,
	out []state.User,
	cachedOnly bool,
) ([]state.User, bool, error) {
	var (
		n    = len(out)
		s    = stamps{first: first, last: last}
		segs []state.Segment
	)
	for _, hp := range parts {
		keys, ok, err := c.usersOf(hp, clock, s, cachedOnly)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			return out[:n], false, nil
		}
		for _, key := range keys {
			segs, ok, err = c.reachingPart(
				hp,
				key,
				nil,
				&search{stamps: s},
				segs[:0],
				cachedOnly,
			)
			if err != nil {
				return nil, false, err
			}
			if !ok {
				return out[:n], false, nil
			}
			for _, seg := range segs {
				if seg.Clock == clock {
					out = append(out, state.User{Key: key, Segment: seg})
				}
			}
		}
	}
	return out, true, nil
}

// Used reports whether parts hold a live record of a key other than clock that names
// clock as its clock. kills returns the kills of a key, and false for a key that no
// record of parts belongs to. Used stops at the first such record, and reads no records
// of a key that kills refuses or of a part that names no data segment of clock.
func (c *Cache) Used(
	clock uint32,
	parts []state.Part,
	kills func(key uint32) ([]state.Kill, bool),
) (bool, error) {
	all := stamps{first: telem.TimeStampMin, last: telem.TimeStampMax}
	for _, hp := range parts {
		keys, _, err := c.usersOf(hp, clock, all, false)
		if err != nil {
			return false, err
		}
		for _, key := range keys {
			of, held := kills(key)
			if !held {
				continue
			}
			e, _, err := c.records(hp.ID, key, false)
			if err != nil {
				return false, err
			}
			marked := latestKills(of)
			for i, seg := range e.segs {
				if seg.Clock == clock &&
					live(hp.Dead, e.first+i, e.generation, key, seg.ID, marked) {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

// usersOf returns the keys other than clock of hp that can hold a record on clock, in
// rising order, and true. It returns none when the stamps of hp miss s or no data
// segment of hp names clock. With cachedOnly, it reads no part, and returns false when
// the cache lacks what it needs.
func (c *Cache) usersOf(
	hp state.Part,
	clock uint32,
	s stamps,
	cachedOnly bool,
) ([]uint32, bool, error) {
	p, ok := c.named(hp.ID)
	if !ok && cachedOnly {
		return nil, false, nil
	}
	if !ok {
		return nil, false, errUnnamed(hp.ID)
	}
	if !s.reach(p) {
		return nil, true, nil
	}
	if p.packed {
		packed, ok, err := c.packed(p, cachedOnly)
		if err != nil || !ok {
			return nil, false, err
		}
		return packed.users(clock), true, nil
	}
	l, ok, err := c.layout(p, cachedOnly)
	if err != nil {
		return nil, false, partError(p.part, err)
	}
	if !ok {
		return nil, false, nil
	}
	if _, used := slices.BinarySearch(l.clocks, clock); !used {
		return nil, true, nil
	}
	return lo.Without(l.keys, clock), true, nil
}

// errUnnamed returns the error for a read of the part id, which the cache does not
// name.
func errUnnamed(id uint64) error {
	return errors.Newf("part %d is not one that the cache names", id)
}

// rangeOf returns the positions in parts from that of part oldest to the one after part
// newest, the part range of key.
func rangeOf(
	key uint32,
	parts []state.Part,
	oldest, newest uint64,
) (lo, hi int, err error) {
	lo, foundOldest := slices.BinarySearchFunc(parts, oldest, byID)
	hi, foundNewest := slices.BinarySearchFunc(parts, newest, byID)
	if !foundOldest || !foundNewest || hi < lo {
		return 0, 0, errors.Newf(
			"key %d names parts %d to %d, which its head does not name",
			key,
			oldest,
			newest,
		)
	}
	return lo, hi + 1, nil
}

func byID(p state.Part, id uint64) int { return cmp.Compare(p.ID, id) }

// batch is the records of one key in one part. first is the position of segs[0] in the
// part, before dead marks and kills. index is the time index of segs, or nil for a
// packed part, which holds too few records to need one.
type batch struct {
	segs       []state.Segment
	first      int
	generation uint64
	index      []reachEntry
}

// after returns the place in the time index of b of the first record that starts after
// last.
func (b batch) after(last telem.TimeStamp) int {
	return sort.Search(
		len(b.index),
		func(k int) bool { return b.index[k].low > last },
	)
}

// from returns the positions in b of the records that can reach from or a later stamp,
// each with a stamp that none of its pointers starts before, in rising order of that
// stamp.
func (b batch) from(from telem.TimeStamp) iter.Seq2[telem.TimeStamp, int] {
	return func(yield func(telem.TimeStamp, int) bool) {
		if b.index == nil {
			for i := range b.segs {
				if !yield(telem.TimeStampMin, i) {
					return
				}
			}
			return
		}
		k := sort.Search(
			len(b.index),
			func(k int) bool { return b.index[k].reach >= from },
		)
		for ; k < len(b.index) && yield(b.index[k].low, b.index[k].record); k++ {
		}
	}
}

// reaching returns the positions in b of the records whose pointers reach the stamps
// from first to last, in no order.
func (b batch) reaching(first, last telem.TimeStamp) iter.Seq[int] {
	return func(yield func(int) bool) {
		reaches := func(i int) bool {
			_, ok := b.segs[i].Pointers.Reaching(first, last)
			return ok
		}
		if b.index == nil {
			for i := range b.segs {
				if reaches(i) && !yield(i) {
					return
				}
			}
			return
		}
		k := b.after(last)
		for k--; k >= 0 && b.index[k].reach >= first; k-- {
			if i := b.index[k].record; reaches(i) && !yield(i) {
				return
			}
		}
	}
}

// records returns the records of key in the part id and true. With cachedOnly, it reads
// no part, and returns false when the cache lacks the part or its records.
func (c *Cache) records(id uint64, key uint32, cachedOnly bool) (batch, bool, error) {
	if len(c.slots) > 0 {
		if p := c.slot(id).Load(); p != nil && p.id == id {
			return p.records(key), true, nil
		}
	}
	s := c.shardOf(id)
	s.mu.Lock()
	p := s.mu.parts[id]
	if p == nil {
		s.mu.Unlock()
		if cachedOnly {
			return batch{}, false, nil
		}
		return batch{}, false, errUnnamed(id)
	}
	k := cacheKey{part: id, key: key}
	if p.packed {
		k = cacheKey{part: id, layout: true}
	}
	e, hit := s.mu.entries.Get(k)
	if hit && p.packed {
		c.slot(id).Store(e.packed)
	}
	s.mu.Unlock()
	if !hit && cachedOnly {
		return batch{}, false, nil
	}
	if p.packed {
		packed := e.packed
		if !hit {
			var err error
			if packed, err = c.fill(p); err != nil {
				return batch{}, false, err
			}
		}
		return packed.records(key), true, nil
	}
	if !hit {
		var err error
		if e, err = c.loadKey(p, key); err != nil {
			return batch{}, false, err
		}
		c.put(k, e, 64+recordsSize(e.records)+24*cap(e.index))
	}
	return batch{e.records, e.first, p.Generation, e.index}, true, nil
}

// packed returns the records of p, a packed part, and true. With cachedOnly, it reads
// no part, and returns false when the cache lacks them.
func (c *Cache) packed(p *namedPart, cachedOnly bool) (*packedPart, bool, error) {
	if e, ok := c.get(cacheKey{part: p.ID, layout: true}); ok || cachedOnly {
		return e.packed, ok, nil
	}
	packed, err := c.fill(p)
	return packed, err == nil, err
}

// fill reads the records of p, a packed part, and puts them in the cache.
func (c *Cache) fill(p *namedPart) (*packedPart, error) {
	channels, err := c.loadPacked(p)
	if err != nil {
		return nil, partError(p.part, err)
	}
	packed := &packedPart{id: p.ID, generation: p.Generation, channels: channels}
	c.put(
		cacheKey{part: p.ID, layout: true},
		cacheEntry{packed: packed},
		packed.size(),
	)
	return packed, nil
}

// loadKey reads the entry of the records of key in p, a part that is not packed.
func (c *Cache) loadKey(p *namedPart, key uint32) (cacheEntry, error) {
	l, _, err := c.layout(p, false)
	if err != nil {
		return cacheEntry{}, partError(p.part, err)
	}
	segs, first, err := c.loadRecords(l, key)
	if err != nil {
		return cacheEntry{}, partError(p.part, err)
	}
	return cacheEntry{records: segs, first: first, index: indexOf(segs)}, nil
}

// keyTable returns the key of each channel of the part id, in rising order, the index
// of the first segment record of each, and the number of its records. It returns the
// errors of Reaching.
func (c *Cache) keyTable(id uint64) (keys, firsts []uint32, count int, err error) {
	p, ok := c.named(id)
	if !ok {
		return nil, nil, 0, errUnnamed(id)
	}
	if !p.packed {
		l, _, err := c.layout(p, false)
		if err != nil {
			return nil, nil, 0, partError(p.part, err)
		}
		return l.keys, l.firsts, int(l.secs[sectionSegs].count), nil
	}
	packed, _, err := c.packed(p, false)
	if err != nil {
		return nil, nil, 0, err
	}
	ip := index(p.part, packed.channels)
	return ip.keys, ip.firsts, ip.count, nil
}

// channelSize counts the segments, their pointers, the time order and the clocks.
func channelSize(ch *state.Channel) int {
	size := 256 + 4*cap(ch.Clocks())
	for _, seg := range ch.Sealed() {
		size += 120 + 72*seg.Pointers.Len()
	}
	return size
}

func (c *Cache) get(k cacheKey) (cacheEntry, bool) {
	s := c.shardOf(k.part)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mu.entries.Get(k)
}

// required reports whether a shard keeps e even when e alone exceeds the budget. A
// single shard keeps its newest entry, but never a window.
func (c *Cache) required(e cacheEntry) bool {
	return len(c.shards) == 1 && e.window == nil
}

func (c *Cache) put(k cacheKey, e cacheEntry, size int) {
	s := c.shardOf(k.part)
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.mu.order
	available := s.budget
	if o != nil {
		available = o.available
	}
	if size > available && !c.required(e) {
		return
	}
	if e.window != nil {
		if o == nil || !sameParts(o.parts, e.window.parts) {
			return
		}
		s.mu.entries.Delete(k)
	}
	if k.part != 0 && s.mu.parts[k.part] == nil {
		return
	}
	if s.mu.entries.Put(k, e, size) && e.packed != nil {
		c.slot(k.part).Store(e.packed)
	}
	c.evict(s)
}

func (c *Cache) evict(s *shard) {
	for {
		old, ok := s.mu.entries.Evict(nil)
		if !ok {
			return
		}
		if old.packed != nil {
			c.invalidate(old.packed.id)
		}
	}
}

// layout returns the layout of p and true. With cachedOnly, it reads no part, and
// returns false when the cache lacks the layout.
func (c *Cache) layout(p *namedPart, cachedOnly bool) (*partLayout, bool, error) {
	k := cacheKey{part: p.ID, layout: true}
	if e, ok := c.get(k); ok || cachedOnly {
		return e.layout, ok, nil
	}
	l, err := c.loadLayout(p)
	if err != nil {
		return nil, false, err
	}
	c.put(k, cacheEntry{layout: l}, 256+4*len(l.sums)+8*len(l.keys)+
		4*len(l.clocks))
	return l, true, nil
}

// open opens the part id, whose file is name, for reads.
func (c *Cache) open(name string, id uint64) (xfs.File, error) {
	f, err := c.fs.Open(name, os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil, missingPart(id)
	}
	return f, err
}

func (c *Cache) header(f xfs.File, p *namedPart, sector []byte) (Header, error) {
	info, err := f.Stat()
	if err != nil {
		return Header{}, err
	}
	size := uint64(info.Size())
	sector = sector[:min(size, sectorSize)]
	var h Header
	if err = twice(f, sector, 0, func() (err error) {
		h, err = partFormat.decodeSectorOf(sector, size, p.ID)
		return err
	}); err != nil {
		return Header{}, err
	}
	if err = p.check(h, c.db); err != nil {
		return Header{}, err
	}
	return h, nil
}

func (c *Cache) loadPacked(p *namedPart) (channels []channel, err error) {
	f, err := c.open(p.name, p.ID)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err = errors.Join(err, f.Close()); err != nil {
			channels = nil
		}
	}()
	c.mu.Lock()
	buf := c.mu.spare
	c.mu.spare = decodeBuffer{}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.mu.spare = buf
		c.mu.Unlock()
	}()
	// One extra byte distinguishes an exact file from a longer one without a Stat.
	size := int(p.Length) + 1
	if cap(buf.data) < size {
		buf.data = make([]byte, size)
	}
	got, err := p.read(f, buf.data[:size])
	if err != nil {
		return nil, err
	}
	b := buf.data[:got]
	h, err := partFormat.checkFile(f, b, p.ID)
	if err == nil && got != size-1 {
		err = p.mismatch()
	}
	if err != nil {
		return nil, err
	}
	if err = p.check(h, c.db); err != nil {
		return nil, err
	}
	secs, err := partFormat.sectionsOf(b[h.table:h.chunks], h)
	if err != nil {
		return nil, err
	}
	n := int(secs[sectionPtrs].count)
	if cap(buf.ptrs) < n {
		buf.ptrs = make([]state.Pointer, n)
	}
	return partFormat.parseChannels(b, secs, nil, buf.ptrs[:n])
}

// read reads the file f of the part into b, which is longer than the part, and returns
// the count of bytes. It returns an error when the file fills b.
func (p *namedPart) read(f xfs.File, b []byte) (got int, err error) {
	read := func() (err error) {
		got, err = f.ReadAt(b, 0)
		if err == nil {
			return p.mismatch()
		}
		if bareEOF(err) {
			return nil
		}
		return err
	}
	err = again(read(), read)
	return got, err
}

func (c *Cache) loadLayout(p *namedPart) (l *partLayout, err error) {
	f, err := c.open(p.name, p.ID)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err = errors.Join(err, f.Close()); err != nil {
			l = nil
		}
	}()
	sector := make([]byte, sectorSize)
	l = &partLayout{}
	if l.h, err = c.header(f, p, sector); err != nil {
		return nil, err
	}
	if err = c.loadSums(f, l, sector); err != nil {
		return nil, err
	}
	table, err := c.read(f, l, l.h.table, l.h.chunks)
	if err != nil {
		return nil, err
	}
	if l.secs, err = partFormat.sectionsOf(table, l.h); err != nil {
		return nil, err
	}
	if err = c.loadChannels(f, l); err != nil {
		return nil, err
	}
	return l, c.loadClocks(f, l)
}

// loadSums reads and checks the chunk table of l, whose header sector is sector.
func (c *Cache) loadSums(f xfs.File, l *partLayout, sector []byte) error {
	b := make([]byte, l.h.length-l.h.chunks)
	want := binary.LittleEndian.Uint32(sector[96:])
	table := partFormat.place(c.db, l.h.Generation, l.h.chunks, formatVersion)
	if err := twice(f, b, l.h.chunks, func() error {
		if table.Sum(b) != want {
			return partFormat.corrupt("chunk table fails its check")
		}
		return nil
	}); err != nil {
		return err
	}
	l.sums = make([]uint32, len(b)/4)
	for i := range l.sums {
		l.sums[i] = binary.LittleEndian.Uint32(b[4*i:])
	}
	return nil
}

// loadClocks reads the clocks that the data segments of l name.
func (c *Cache) loadClocks(f xfs.File, l *partLayout) error {
	cs := l.secs[sectionClocks]
	b, err := c.read(f, l, cs.off, cs.off+4*cs.count)
	if err != nil {
		return err
	}
	l.clocks = make([]uint32, cs.count)
	for i := range l.clocks {
		l.clocks[i] = binary.LittleEndian.Uint32(b[4*i:])
		if i > 0 && l.clocks[i] <= l.clocks[i-1] {
			return partFormat.corrupt(
				"clock %d of part %d is out of order",
				i,
				l.h.Generation,
			)
		}
	}
	return nil
}

func (c *Cache) loadChannels(f xfs.File, l *partLayout) error {
	cs, ss := l.secs[sectionChans], l.secs[sectionSegs]
	size := uint64(partFormat.sizes[sectionChans])
	b, err := c.read(f, l, cs.off, cs.off+cs.count*size)
	if err != nil {
		return err
	}
	l.keys, l.firsts = make([]uint32, cs.count), make([]uint32, cs.count)
	for i := range l.keys {
		l.keys[i] = binary.LittleEndian.Uint32(b[uint64(i)*size:])
		l.firsts[i] = binary.LittleEndian.Uint32(b[uint64(i)*size+4:])
		if uint64(l.firsts[i]) >= ss.count || (i == 0 && l.firsts[i] != 0) ||
			(i > 0 && (l.keys[i] <= l.keys[i-1] || l.firsts[i] <= l.firsts[i-1])) {
			return partFormat.corrupt(
				"channel record %d of part %d is out of order",
				i,
				l.h.Generation,
			)
		}
	}
	return nil
}

// loadRecords reads the segment records of key in the part of l, with their pointers,
// and returns them with the index of the first one among the records of the part.
func (c *Cache) loadRecords(
	l *partLayout,
	key uint32,
) (segs []state.Segment, first int, err error) {
	i, ok := slices.BinarySearch(l.keys, key)
	if !ok {
		return nil, 0, nil
	}
	ss, ps := l.secs[sectionSegs], l.secs[sectionPtrs]
	segSize, ptrSize := uint64(partFormat.sizes[sectionSegs]),
		uint64(partFormat.sizes[sectionPtrs])
	lo, end := uint64(l.firsts[i]), ss.count
	if i+1 < len(l.keys) {
		end = uint64(l.firsts[i+1])
	}
	f, err := c.open(PartName(l.h.Generation), l.h.Generation)
	if err != nil {
		return nil, 0, err
	}
	defer func() {
		if err = errors.Join(err, f.Close()); err != nil {
			segs = nil
		}
	}()
	// The record after the last one of key gives the end of its pointer records.
	next := min(end+1, ss.count)
	sb, err := c.read(f, l, ss.off+lo*segSize, ss.off+next*segSize)
	if err != nil {
		return nil, 0, err
	}
	segs, starts, err := decodeRecords(sb, key, end-lo, ps.count)
	if err != nil {
		return nil, 0, err
	}
	if !slices.IsSorted(starts) {
		return nil, 0, partFormat.corrupt(
			"pointer records of key %d in part %d are out of order",
			key,
			l.h.Generation,
		)
	}
	plo, phi := starts[0], starts[end-lo]
	pb, err := c.read(f, l, ps.off+plo*ptrSize, ps.off+phi*ptrSize)
	if err != nil {
		return nil, 0, err
	}
	ptrs := make([]state.Pointer, phi-plo)
	for j := range ptrs {
		ptrs[j] = decodePointer(pb[uint64(j)*ptrSize:])
	}
	for j := range segs {
		a, b := starts[j]-plo, starts[j+1]-plo
		segs[j].Pointers = state.NewPointers(ptrs[a:b]...)
	}
	return segs, int(lo), nil
}

// decodeRecords decodes the segment records in b, of which the first owned belong to
// key. It returns those segments, and the index of the first pointer of each record in
// b followed by pointers, the count of pointer records in the part.
func decodeRecords(
	b []byte,
	key uint32,
	owned, pointers uint64,
) ([]state.Segment, []uint64, error) {
	size := uint64(partFormat.sizes[sectionSegs])
	n := uint64(len(b)) / size
	segs := make([]state.Segment, owned)
	starts := make([]uint64, n+1)
	starts[n] = pointers
	for j := range n {
		seg, start, err := partFormat.decodeSegment(b[j*size:])
		if err != nil {
			return nil, nil, err
		}
		if j < owned {
			if j > 0 && seg.ID <= segs[j-1].ID {
				return nil, nil, partFormat.corrupt(
					"segment %d of key %d is not above segment %d",
					seg.ID,
					key,
					segs[j-1].ID,
				)
			}
			segs[j] = seg
		}
		starts[j] = start
	}
	return segs, starts, nil
}

// read returns bytes lo to hi of the body of the part of l. It reads the whole chunks
// that hold them and checks each, and reads a chunk a second time when its read or its
// check fails.
func (c *Cache) read(f xfs.File, l *partLayout, lo, hi uint64) ([]byte, error) {
	if lo >= hi {
		return nil, nil
	}
	if lo < bodyStart || hi > l.h.chunks {
		return nil, partFormat.corrupt(
			"records at %d to %d are outside the body of part %d",
			lo,
			hi,
			l.h.Generation,
		)
	}
	first, last := (lo-bodyStart)/chunkSize, (hi-1-bodyStart)/chunkSize
	if last >= uint64(len(l.sums)) {
		return nil, partFormat.corrupt("part %d has no checksum of chunk %d",
			l.h.Generation, last)
	}
	start, _ := chunkRange(l.h, first)
	_, stop := chunkRange(l.h, last)
	b := make([]byte, stop-start)
	for i := first; i <= last; i++ {
		clo, chi := chunkRange(l.h, i)
		chunk := b[clo-start : chi-start]
		sum := partFormat.place(c.db, l.h.Generation, clo, formatVersion)
		if err := twice(f, chunk, clo, func() error {
			if sum.Sum(chunk) != l.sums[i] {
				return partFormat.corrupt("chunk at %d fails its check", clo)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return b[lo-start : hi-start], nil
}

// twice reads b at off of f and checks it, and reads and checks it a second time when
// the read or the check fails. Only the second failure decides.
func twice(f xfs.File, b []byte, off uint64, check func() error) error {
	return again(readAt(f, b, off, check), func() error {
		return readAt(f, b, off, check)
	})
}

// readAt fills b from off of f, then runs check.
func readAt(f xfs.File, b []byte, off uint64, check func() error) error {
	if len(b) == 0 {
		return check()
	}
	if err := readFullAt(f, b, off); err != nil {
		return err
	}
	return check()
}
