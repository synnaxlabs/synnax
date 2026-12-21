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
	"os"
	"slices"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// Lost counts the live records of a salvaged part that do not read. A record whose
// segment record reads is live when neither a dead mark nor a kill marks it. A record
// whose segment record does not read has no identity, so only a dead mark or a drop of
// its key marks it.
type Lost struct {
	// Keys holds the count of such records of each key that kills accepts, for the
	// records whose key Salvage knows.
	Keys map[uint32]int
	// Unnamed reports whether such a record has no key that Salvage knows.
	Unnamed bool
}

// Salvage calls yield with the key and each live record of the part hp that reads, in
// the order of Scan, for a part that fails its checks, and returns the live records
// that do not read. It reads the file name, which is PartName of the part unless a
// repair renamed it. A record reads when its bytes, the bytes of the record after it,
// and the bytes of its pointers lie in chunks that match the chunk table or its copy.
// keyOf returns the key of a segment whose channel record does not read, and false
// when it knows none. kills is as in Scan. A missing or damaged part only yields fewer
// records, so Salvage returns an error only when the cache does not name hp, or when
// it cannot close the file of the part.
func (c *Cache) Salvage(
	hp state.Part,
	name string,
	kills func(key uint32) ([]state.Kill, bool),
	keyOf func(segment uint64) (uint32, bool),
	yield func(key uint32, record state.Segment),
) (lost Lost, err error) {
	p, ok := c.named(hp.ID)
	if !ok {
		return Lost{}, errUnnamed(hp.ID)
	}
	lost.Keys = make(map[uint32]int)
	var f xfs.File
	open := func() (err error) {
		f, err = c.fs.Open(name, os.O_RDONLY)
		return err
	}
	if again(open(), open) != nil {
		lost.Unnamed = true
		return lost, nil
	}
	defer func() {
		if err = errors.Join(err, f.Close()); err != nil {
			lost = Lost{}
		}
	}()
	info, err := f.Stat()
	if err != nil {
		lost.Unnamed = true
		return lost, nil
	}
	s := salvage{
		f:    f,
		p:    &p.part,
		db:   c.db,
		size: uint64(info.Size()),
		b:    make([]byte, p.Length),
	}
	records, missed, ok := s.records(keyOf)
	lost.Unnamed = !ok
	lost.count(missed, hp.Dead, p.Generation, kills)
	yieldLive(records, hp.Dead, p.Generation, kills, yield)
	return lost, nil
}

// count adds to l each live record of missed, a part that the switch of generation
// wrote: to Keys when kills accepts its key, and to Unnamed when it has no key.
func (l *Lost) count(
	missed []missed,
	dead []byte,
	generation uint64,
	kills func(key uint32) ([]state.Kill, bool),
) {
	marks := make(map[uint32]map[killTarget]state.Kill)
	for _, m := range missed {
		if marked(dead, m.index) {
			continue
		}
		if !m.named {
			l.Unnamed = true
			continue
		}
		km, ok := marks[m.key]
		if !ok {
			ks, accepted := kills(m.key)
			if !accepted {
				continue
			}
			km = latestKills(ks)
			marks[m.key] = km
		}
		if dropped(km, generation, m.key) ||
			(m.decoded && killed(km, generation, m.key, m.id)) {
			continue
		}
		l.Keys[m.key]++
	}
}

// yieldLive calls yield with each live record of records, a part that the switch of
// generation wrote, in rising order of key and of identity.
func yieldLive(
	records []salvaged,
	dead []byte,
	generation uint64,
	kills func(key uint32) ([]state.Kill, bool),
	yield func(key uint32, record state.Segment),
) {
	slices.SortFunc(records, func(a, b salvaged) int {
		return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.seg.ID, b.seg.ID))
	})
	for i := 0; i < len(records); {
		key, j := records[i].key, i+1
		for j < len(records) && records[j].key == key {
			j++
		}
		if ks, ok := kills(key); ok {
			marked := latestKills(ks)
			for _, r := range records[i:j] {
				if live(dead, r.index, generation, key, r.seg.ID, marked) {
					yield(key, r.seg)
				}
			}
		}
		i = j
	}
}

// salvage reads the records of one part that fails its checks.
type salvage struct {
	f xfs.File
	p *part
	// db is the identity of the database, and size the size of the file of p.
	db, size uint64
	// b holds the bytes of the file at their offsets, p.Length of them.
	b []byte
	h Header
	// good reports for each chunk whether its bytes match its checksum.
	good []bool
}

// salvaged is a record of a part that reads, with its index in the segment records.
type salvaged struct {
	key   uint32
	index int
	seg   state.Segment
}

// missed is a record of a part that does not read, with its index in the segment
// records, its key when named, and its segment when its segment record decoded.
type missed struct {
	key     uint32
	index   int
	named   bool
	id      uint64
	decoded bool
}

// load reads the bytes lo to hi of the file into b, and reads them a second time when
// the read or check fails. It reports whether the bytes read and whether they passed
// check. Bytes past the end of the file do not read.
func (s *salvage) load(lo, hi uint64, check func() error) (read, passed bool) {
	if hi > s.size || lo > hi {
		return false, false
	}
	for range 2 {
		if readFullAt(s.f, s.b[lo:hi], lo) != nil {
			continue
		}
		read = true
		if check() == nil {
			return true, true
		}
	}
	return read, false
}

// records returns each record of the part that reads and each that does not, in no
// order, before the dead marks and kills apply. It returns false when it cannot list
// the records.
func (s *salvage) records(
	keyOf func(segment uint64) (uint32, bool),
) ([]salvaged, []missed, bool) {
	table, ok := s.table()
	if !ok {
		return nil, nil, false
	}
	secs, err := partFormat.sectionsOf(table, s.h)
	if err != nil {
		return nil, nil, false
	}
	spans, ok := s.spans(secs)
	if !ok {
		return nil, nil, false
	}
	var (
		out  []salvaged
		miss []missed
	)
	for j := range secs[sectionSegs].count {
		key, named := keyIn(spans, j)
		seg, decoded, ok := s.segment(secs, j)
		if decoded && !named && seg.Version != 0 {
			key, named = keyOf(seg.ID)
		}
		if !ok || !named {
			miss = append(miss, missed{
				key:     key,
				index:   int(j),
				named:   named,
				id:      seg.ID,
				decoded: decoded,
			})
			continue
		}
		out = append(out, salvaged{key: key, index: int(j), seg: seg})
	}
	return out, miss, true
}

// segment returns segment record j with its pointers. decoded reports whether the
// record itself decoded, and read whether the bytes of the record, of the record after
// it, and of its pointers read. A record that decoded but does not read has no
// pointers.
func (s *salvage) segment(
	secs [sectionCount + 1]section,
	j uint64,
) (seg state.Segment, decoded, read bool) {
	ss, ps := secs[sectionSegs], secs[sectionPtrs]
	sSize := uint64(partFormat.sizes[sectionSegs])
	pSize := uint64(partFormat.sizes[sectionPtrs])
	at := ss.off + j*sSize
	if !s.readable(at, at+sSize) {
		return state.Segment{}, false, false
	}
	seg, first, err := partFormat.decodeSegment(s.b[at:])
	if err != nil {
		return state.Segment{}, false, false
	}
	end := ps.count
	if j+1 < ss.count {
		if !s.readable(at+sSize, at+2*sSize) {
			return seg, true, false
		}
		end = uint64(binary.LittleEndian.Uint32(s.b[at+sSize+20:]))
	}
	if first > end || end > ps.count ||
		(end > first && !s.readable(ps.off+first*pSize, ps.off+end*pSize)) {
		return seg, true, false
	}
	if end > first {
		ptrs := make([]state.Pointer, end-first)
		for i := range ptrs {
			ptrs[i] = decodePointer(s.b[ps.off+(first+uint64(i))*pSize:])
		}
		seg.Pointers = state.NewPointers(ptrs...)
	}
	return seg, true, true
}

// table reads the header and the chunks of the part, and returns its section table:
// the one at the end of the file when each chunk that holds it matches, with the copy
// in place of the table in each chunk that matches only so. Else it returns the copy
// in the header sector when the sector passes. It returns false when neither table is
// proven, or the header names another file.
func (s *salvage) table() ([]byte, bool) {
	sector := s.b[:sectorSize]
	sectorRead, sectorOK, ok := s.header()
	if !ok {
		return nil, false
	}
	_, primary := s.load(s.h.chunks, s.h.length, func() error { return nil })
	_, copied := s.load(sectorSize, bodyStart, func() error { return nil })
	matches := func(i uint64, b []byte) bool {
		lo, _ := chunkRange(s.h, i)
		sum := partFormat.place(s.db, s.p.ID, lo, formatVersion).Sum(b)
		return (primary && sum == binary.LittleEndian.Uint32(s.b[s.h.chunks+4*i:])) ||
			(copied && i < chunkCopies &&
				sum == binary.LittleEndian.Uint32(s.b[sectorSize+4*i:]))
	}
	n := chunkCount(s.h)
	s.good = make([]bool, n)
	read := make([]bool, n)
	for i := range n {
		lo, hi := chunkRange(s.h, i)
		read[i], s.good[i] = s.load(lo, hi, func() error {
			if !matches(i, s.b[lo:hi]) {
				return errChunk
			}
			return nil
		})
	}
	tableSize := uint64(len(partFormat.sections)) * tableEntry
	lo, hi := s.h.table, s.h.chunks
	copyOf := sector[tableCopy : tableCopy+tableSize]
	// Zeros over the table alone fail the chunks that hold it. Each such chunk that
	// matches with the copy in place of the table proves its own bytes and that part of
	// the copy.
	for i := (lo - bodyStart) / chunkSize; i <= (hi-1-bodyStart)/chunkSize; i++ {
		clo, chi := chunkRange(s.h, i)
		if !sectorRead || s.good[i] || !read[i] {
			continue
		}
		b := slices.Clone(s.b[clo:chi])
		olo, ohi := max(lo, clo), min(hi, chi)
		copy(b[olo-clo:ohi-clo], copyOf[olo-lo:ohi-lo])
		if matches(i, b) {
			s.good[i] = true
			copy(s.b[olo:ohi], copyOf[olo-lo:ohi-lo])
		}
	}
	if s.readable(lo, hi) {
		return s.b[lo:hi], true
	}
	if sectorOK {
		return copyOf, true
	}
	return nil, false
}

// header sets the header of the part from its header sector when the sector passes, and
// else from the record of the part in its head. It reports whether the sector read and
// whether it passed, and false when the sector passes its checksum but names another
// file, or no layout fits the length of the part.
func (s *salvage) header() (sectorRead, sectorOK, ok bool) {
	sector := s.b[:sectorSize]
	sectorRead, sectorOK = s.load(0, sectorSize, func() (err error) {
		s.h, err = partFormat.decodeSectorOf(sector, s.p.Length, s.p.ID)
		if err == nil {
			err = s.p.check(s.h, s.db)
		}
		return err
	})
	if sectorOK {
		return true, true, true
	}
	if sectorRead && partFormat.checkSector(sector, s.p.ID) == nil {
		return true, false, false
	}
	s.h, ok = layoutOf(s.p, s.db)
	return sectorRead, false, ok
}

var errChunk = partFormat.corrupt("chunk fails its check")

// layoutOf returns the header of the part p of database db, from its length that the
// head holds, for a part whose header sector does not pass: the length gives the
// places of both tables. It returns false when no layout fits the length.
func layoutOf(p *part, db uint64) (Header, bool) {
	tableSize := uint64(len(partFormat.sections)) * tableEntry
	for n := uint64(1); 4*n <= p.Length; n++ {
		h := Header{
			DB:         db,
			Generation: p.ID,
			sequence:   p.Generation,
			length:     p.Length,
			chunks:     p.Length - 4*n,
			crc:        p.CRC,
		}
		if h.chunks < bodyStart+tableSize {
			return Header{}, false
		}
		if chunkCount(h) == n {
			h.table = h.chunks - tableSize
			return h, true
		}
	}
	return Header{}, false
}

// readable reports whether each chunk that holds the bytes lo to hi of the file
// matches its checksum.
func (s *salvage) readable(lo, hi uint64) bool {
	if lo < bodyStart || hi > s.h.chunks || lo >= hi {
		return false
	}
	for i := (lo - bodyStart) / chunkSize; i <= (hi-1-bodyStart)/chunkSize; i++ {
		if !s.good[i] {
			return false
		}
	}
	return true
}

// span is a key and the segment records first to end that its channel record names.
type span struct {
	key        uint32
	first, end uint64
}

// spans returns a span for each channel record that reads, with the record after it.
// It returns false when the spans that read do not rise.
func (s *salvage) spans(secs [sectionCount + 1]section) ([]span, bool) {
	cs, ss := secs[sectionChans], secs[sectionSegs]
	size := uint64(partFormat.sizes[sectionChans])
	var out []span
	for i := range cs.count {
		at := cs.off + i*size
		if !s.readable(at, at+size) {
			continue
		}
		sp := span{
			key:   binary.LittleEndian.Uint32(s.b[at:]),
			first: uint64(binary.LittleEndian.Uint32(s.b[at+4:])),
			end:   ss.count,
		}
		if i+1 < cs.count {
			if !s.readable(at+size, at+2*size) {
				continue
			}
			sp.end = uint64(binary.LittleEndian.Uint32(s.b[at+size+4:]))
		}
		if sp.first > sp.end || sp.end > ss.count ||
			(len(out) > 0 && (sp.key <= out[len(out)-1].key ||
				sp.first < out[len(out)-1].end)) {
			return nil, false
		}
		out = append(out, sp)
	}
	return out, true
}

// keyIn returns the key of the span of spans that holds segment record j.
func keyIn(spans []span, j uint64) (uint32, bool) {
	i, _ := slices.BinarySearchFunc(spans, j, func(sp span, j uint64) int {
		if sp.end <= j {
			return -1
		}
		if sp.first > j {
			return 1
		}
		return 0
	})
	if i < len(spans) && spans[i].first <= j && j < spans[i].end {
		return spans[i].key, true
	}
	return 0, false
}
