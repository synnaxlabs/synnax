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
	"encoding/binary"
	"os"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/lru"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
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
// Otherwise each key has a separate entry.
type cacheKey struct {
	part   uint64
	key    uint32
	layout bool
}

type packedPart struct {
	id       uint64
	channels []channel
}

func (p *packedPart) size() int {
	size := 128 + 32*cap(p.channels)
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

func (p *packedPart) records(key uint32) []state.Segment {
	i := sort.Search(len(p.channels), func(i int) bool {
		return p.channels[i].key >= key
	})
	if i == len(p.channels) || p.channels[i].key != key {
		return nil
	}
	return p.channels[i].segs
}

type cacheEntry struct {
	packed  *packedPart
	layout  *partLayout
	records []state.Segment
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
func (c *Cache) name(parts []part) {
	for _, p := range parts {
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
}

// Forget drops the part id, which no read may use. The entries of a part that the cache
// does not name stay until the budget drops them, since no read gets them.
func (c *Cache) Forget(id uint64) {
	s := c.shardOf(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(c.slots) > 0 {
		c.invalidate(id)
	}
	delete(s.mu.parts, id)
}

// Records returns the segment records of key in the part id, in rising order of
// identity, or none when the part holds no record of key. The part must be one that the
// cache names. The caller must not change the records.
// Records reads only the chunks that hold them, and reads a chunk that fails its check
// a second time. It returns an error that wraps place.ErrCorrupt when a chunk fails
// twice, or when the file is not the part that the head names.
func (c *Cache) Records(id uint64, key uint32) ([]state.Segment, error) {
	if len(c.slots) > 0 {
		if p := c.slot(id).Load(); p != nil && p.id == id {
			return p.records(key), nil
		}
	}
	s := c.shardOf(id)
	s.mu.Lock()
	p := s.mu.parts[id]
	if p == nil {
		s.mu.Unlock()
		return nil, errors.Newf("part %d is not one that the cache names", id)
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
	if p.packed {
		if !hit {
			channels, err := c.loadPacked(p)
			if err != nil {
				return nil, err
			}
			e.packed = &packedPart{id: id, channels: channels}
			c.put(k, e, e.packed.size())
		}
		return e.packed.records(key), nil
	}
	if hit {
		return e.records, nil
	}
	l, err := c.layout(p)
	if err != nil {
		return nil, err
	}
	segs, err := c.loadRecords(l, key)
	if err != nil {
		return nil, err
	}
	c.put(k, cacheEntry{records: segs}, 64+recordsSize(segs))
	return segs, nil
}

func (c *Cache) get(k cacheKey) (cacheEntry, bool) {
	s := c.shardOf(k.part)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mu.entries.Get(k)
}

// A single shard keeps its newest entry even if it alone exceeds the budget. With
// multiple shards, return a larger entry to the reader without retaining it.
func (c *Cache) put(k cacheKey, e cacheEntry, size int) {
	s := c.shardOf(k.part)
	if len(c.shards) > 1 && size > s.budget {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mu.parts[k.part] == nil || !s.mu.entries.Put(k, e, size) {
		return
	}
	if e.packed != nil {
		c.slot(k.part).Store(e.packed)
	}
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

func (c *Cache) layout(p *namedPart) (*partLayout, error) {
	k := cacheKey{part: p.ID, layout: true}
	if e, ok := c.get(k); ok {
		return e.layout, nil
	}
	l, err := c.loadLayout(p)
	if err != nil {
		return nil, err
	}
	c.put(k, cacheEntry{layout: l}, 256+4*len(l.sums)+8*len(l.keys))
	return l, nil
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
		if errors.Is(err, ErrIncomplete) {
			err = partFormat.corrupt("%s", err.Error())
		}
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
	f, err := c.fs.Open(p.name, os.O_RDONLY)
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
	got, err := f.ReadAt(buf.data[:size], 0)
	if err != nil && !bareEOF(err) {
		return nil, err
	}
	if err == nil || got != size-1 {
		return nil, p.mismatch()
	}
	b := buf.data[:got]
	h, err := partFormat.checkFile(f, b, p.ID)
	if errors.Is(err, ErrIncomplete) {
		return nil, partFormat.corrupt("%s", err.Error())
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
	return partFormat.parseChannels(b, secs, buf.ptrs[:n])
}

func (c *Cache) loadLayout(p *namedPart) (l *partLayout, err error) {
	f, err := c.fs.Open(p.name, os.O_RDONLY)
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
	return l, c.loadChannels(f, l)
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

// loadChannels reads the channel records of l.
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

// loadRecords reads the segment records of key in the part of l, with their pointers.
func (c *Cache) loadRecords(
	l *partLayout,
	key uint32,
) (segs []state.Segment, err error) {
	i, ok := slices.BinarySearch(l.keys, key)
	if !ok {
		return nil, nil
	}
	ss, ps := l.secs[sectionSegs], l.secs[sectionPtrs]
	segSize, ptrSize := uint64(partFormat.sizes[sectionSegs]),
		uint64(partFormat.sizes[sectionPtrs])
	first, end := uint64(l.firsts[i]), ss.count
	if i+1 < len(l.keys) {
		end = uint64(l.firsts[i+1])
	}
	f, err := c.fs.Open(PartName(l.h.Generation), os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err = errors.Join(err, f.Close()); err != nil {
			segs = nil
		}
	}()
	// The record after the last one of key gives the end of its pointer records.
	next := min(end+1, ss.count)
	sb, err := c.read(f, l, ss.off+first*segSize, ss.off+next*segSize)
	if err != nil {
		return nil, err
	}
	segs, starts, err := decodeRecords(sb, key, end-first, ps.count)
	if err != nil {
		return nil, err
	}
	if !slices.IsSorted(starts) {
		return nil, partFormat.corrupt(
			"pointer records of key %d in part %d are out of order",
			key,
			l.h.Generation,
		)
	}
	lo, hi := starts[0], starts[end-first]
	pb, err := c.read(f, l, ps.off+lo*ptrSize, ps.off+hi*ptrSize)
	if err != nil {
		return nil, err
	}
	ptrs := make([]state.Pointer, hi-lo)
	for j := range ptrs {
		ptrs[j] = decodePointer(pb[uint64(j)*ptrSize:])
	}
	for j := range segs {
		a, b := starts[j]-lo, starts[j+1]-lo
		segs[j].Pointers = state.NewPointers(ptrs[a:b]...)
	}
	return segs, nil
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
// that hold them and checks each, and reads a chunk that fails its check a second time.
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
// the check fails. Only the second failure decides.
func twice(f xfs.File, b []byte, off uint64, check func() error) error {
	return again(readAt(f, b, off, check), func() error {
		return readAt(f, b, off, check)
	})
}

// readAt fills b from off of f, then runs check.
func readAt(f xfs.File, b []byte, off uint64, check func() error) error {
	if err := readFullAt(f, b, off); err != nil {
		return err
	}
	return check()
}
