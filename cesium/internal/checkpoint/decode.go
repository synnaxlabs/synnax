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
	"encoding/binary"
	"slices"

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

var (
	// ErrIncomplete is the error of a head whose header sector is zero: its switch
	// never reached its commit point.
	ErrIncomplete = errors.New("head is not complete")
	// ErrUnknown is the error of a head format that this binary does not know. A newer
	// binary wrote it, so the head is not corrupt.
	ErrUnknown = errors.New("unknown head format")
)

// Header is the header sector of a head or a part.
type Header struct {
	// DB is the identity of the database.
	DB uint64
	// Generation is the generation of a head, or the identity of a part.
	Generation uint64
	// sequence is the sequence of the last log entry that a head covers, or the
	// generation of the switch that wrote a part.
	sequence uint64
	length   uint64
	table    uint64
	chunks   uint64
	crc      uint32
	// parts are the parts that a head names, from its body.
	parts []part
}

func (f *format) corrupt(format string, args ...any) error {
	return errors.Wrapf(place.ErrCorrupt, f.name+": "+format, args...)
}

// decodeSector decodes the header sector of b, the file of a head of generation file or
// of the part of identity file.
func (f *format) decodeSector(b []byte, file uint64) (Header, error) {
	return f.decodeSectorOf(b[:min(len(b), sectorSize)], uint64(len(b)), file)
}

// decodeSectorOf decodes s, the first bytes up to a header sector of a file of size
// bytes, as decodeSector does.
func (f *format) decodeSectorOf(s []byte, size, file uint64) (Header, error) {
	if f.kind == kindHead && allZero(s) {
		return Header{}, ErrIncomplete
	}
	if len(s) < sectorSize {
		return Header{}, f.corrupt("file of %d bytes has no header sector", size)
	}
	h := Header{
		DB:         binary.LittleEndian.Uint64(s[16:]),
		Generation: binary.LittleEndian.Uint64(s[24:]),
		sequence:   binary.LittleEndian.Uint64(s[32:]),
		length:     binary.LittleEndian.Uint64(s[64:]),
		table:      binary.LittleEndian.Uint64(s[72:]),
		chunks:     binary.LittleEndian.Uint64(s[88:]),
		crc:        binary.LittleEndian.Uint32(s[sectorCRC:]),
	}
	if err := f.checkSector(s, file); err != nil {
		return Header{}, err
	}
	if version := binary.LittleEndian.Uint16(s[8:]); version != formatVersion {
		return Header{}, errors.Wrapf(
			ErrUnknown,
			"%s format version %d",
			f.name,
			version,
		)
	}
	if h.length != size {
		return Header{}, f.corrupt(
			"file is %d bytes, but its header says %d",
			size,
			h.length,
		)
	}
	if h.table < bodyStart || h.table > h.length || h.chunks > h.length ||
		h.chunks != h.table+uint64(len(f.sections))*tableEntry ||
		h.length-h.chunks != 4*chunkCount(h) {
		return Header{}, f.corrupt(
			"section table at %d and chunk table at %d do not fit a file of %d bytes",
			h.table,
			h.chunks,
			h.length,
		)
	}
	return h, nil
}

// checkSector checks the magic and the checksum of s, the header sector of the head of
// generation file or of the part of identity file.
func (f *format) checkSector(s []byte, file uint64) error {
	db, version := binary.LittleEndian.Uint64(s[16:]), binary.LittleEndian.Uint16(s[8:])
	want := f.place(db, file, 0, version).Sum(s[:sectorCRC])
	if !bytes.Equal(s[:8], magic) || binary.LittleEndian.Uint32(s[sectorCRC:]) != want {
		return f.corrupt("header sector fails its check")
	}
	return nil
}

// chunkCount returns the number of chunks of the body of h. It is bounded by the length
// that decodeSector checked.
func chunkCount(h Header) uint64 {
	return (h.chunks - bodyStart + chunkSize - 1) / chunkSize
}

func (f *format) checkChunkTable(b []byte, h Header) error {
	want := binary.LittleEndian.Uint32(b[96:])
	table := f.place(h.DB, h.Generation, h.chunks, formatVersion)
	if table.Sum(b[h.chunks:h.length]) != want {
		return f.corrupt("chunk table fails its check")
	}
	return nil
}

// chunkRange returns the file range of chunk i of h.
func chunkRange(h Header, i uint64) (lo, hi uint64) {
	lo = bodyStart + i*chunkSize
	return lo, min(lo+chunkSize, h.chunks)
}

func (f *format) checkChunk(b []byte, h Header, i uint64) error {
	lo, hi := chunkRange(h, i)
	want := binary.LittleEndian.Uint32(b[h.chunks+4*i:])
	if f.place(h.DB, h.Generation, lo, formatVersion).Sum(b[lo:hi]) != want {
		return f.corrupt("chunk at %d fails its check", lo)
	}
	return nil
}

type section struct {
	off   uint64
	count uint64
}

// sectionsOf returns the sections of h from table, its section table.
func (f *format) sectionsOf(table []byte, h Header) ([sectionCount + 1]section, error) {
	var out [sectionCount + 1]section
	end := uint64(bodyStart)
	for i, kind := range f.sections {
		e := table[uint64(i)*tableEntry:]
		if k := binary.LittleEndian.Uint16(e); k != uint16(kind) {
			return [sectionCount + 1]section{}, f.corrupt(
				"section %d of the table has kind %d",
				kind,
				k,
			)
		}
		if v := binary.LittleEndian.Uint16(e[2:]); v != recordVersion {
			return [sectionCount + 1]section{}, errors.Wrapf(
				ErrUnknown,
				"%s section %d version %d",
				f.name,
				kind,
				v,
			)
		}
		size := binary.LittleEndian.Uint32(e[4:])
		s := section{
			off:   binary.LittleEndian.Uint64(e[8:]),
			count: binary.LittleEndian.Uint64(e[16:]),
		}
		if size != f.sizes[kind] {
			return [sectionCount + 1]section{}, f.corrupt(
				"section %d has records of %d bytes, not %d",
				kind,
				size,
				f.sizes[kind],
			)
		}
		if s.off != (end+7)&^7 || s.count > (h.table-s.off)/uint64(size) {
			return [sectionCount + 1]section{}, f.corrupt(
				"section %d at %d with %d records is out of place",
				kind,
				s.off,
				s.count,
			)
		}
		end = s.off + s.count*uint64(size)
		out[kind] = s
	}
	if (end+7)&^7 != h.table {
		return [sectionCount + 1]section{}, f.corrupt(
			"section table at %d does not follow the last section",
			h.table,
		)
	}
	return out, nil
}

func (f *format) parse(b []byte, h Header) (body, error) {
	bd := body{
		file:     h.Generation,
		sequence: h.sequence,
		limits: state.Limits{
			Segments:   binary.LittleEndian.Uint64(b[40:]),
			Alignments: binary.LittleEndian.Uint64(b[48:]),
			Parts:      binary.LittleEndian.Uint64(b[56:]),
		},
	}
	secs, err := f.sectionsOf(b[h.table:h.chunks], h)
	if err != nil {
		return body{}, err
	}
	if bd.parts, err = f.parseParts(b, secs); err != nil {
		return body{}, err
	}
	if bd.kills, err = f.parseKills(b, secs[sectionKills]); err != nil {
		return body{}, err
	}
	if bd.channels, err = f.parseChannels(
		b,
		h,
		secs,
		bd.parts,
		make([]state.Pointer, secs[sectionPtrs].count),
	); err != nil {
		return body{}, err
	}
	if err = f.checkClocks(b, secs[sectionClocks], bd.channels); err != nil {
		return body{}, err
	}
	if bd.intents, err = f.parseIntents(b, secs[sectionIntent]); err != nil {
		return body{}, err
	}
	return bd, nil
}

// checkClocks returns an error when the clocks of cs are not those that the segments
// of channels name.
func (f *format) checkClocks(b []byte, cs section, channels []channel) error {
	clocks := clocksOf(channels)
	if cs.count != uint64(len(clocks)) {
		return f.corrupt(
			"%d clocks, but the segments name %d",
			cs.count,
			len(clocks),
		)
	}
	for i, c := range clocks {
		if got := binary.LittleEndian.Uint32(b[cs.off+4*uint64(i):]); got != c {
			return f.corrupt(
				"clock %d is %d, but the segments name %d",
				i,
				got,
				c,
			)
		}
	}
	return nil
}

func (f *format) parseIntents(b []byte, is section) ([]uint32, error) {
	if is.count == 0 {
		return nil, nil
	}
	intents := make([]uint32, is.count)
	for i := range intents {
		intents[i] = binary.LittleEndian.Uint32(b[is.off+4*uint64(i):])
		if i > 0 && intents[i] <= intents[i-1] {
			return nil, f.corrupt(
				"intent of key %d is not above key %d",
				intents[i],
				intents[i-1],
			)
		}
	}
	return intents, nil
}

func (f *format) parseKills(b []byte, ks section) ([]state.Kill, error) {
	if ks.count == 0 {
		return nil, nil
	}
	kills := make([]state.Kill, ks.count)
	for i := range kills {
		r := b[ks.off+uint64(i)*uint64(f.sizes[sectionKills]):]
		flags := binary.LittleEndian.Uint32(r[4:])
		if flags&^flagAll != 0 {
			return nil, f.corrupt("kill %d has unknown flags %#x", i, flags)
		}
		kills[i] = state.Kill{
			Key:        binary.LittleEndian.Uint32(r),
			All:        flags == flagAll,
			Segment:    binary.LittleEndian.Uint64(r[8:]),
			Generation: binary.LittleEndian.Uint64(r[16:]),
		}
	}
	return kills, nil
}

// parseParts parses the part records of a head and their dead bitmaps. A bitmap runs to
// the next one, or to the end of the dead section.
func (f *format) parseParts(b []byte, secs [sectionCount + 1]section) ([]part, error) {
	ps, ds := secs[sectionParts], secs[sectionDead]
	if ps.count == 0 {
		if ds.count != 0 {
			return nil, f.corrupt("%d dead bitmap bytes, but no part", ds.count)
		}
		return nil, nil
	}
	parts := make([]part, ps.count)
	offsets := make([]uint32, ps.count)
	for i := range parts {
		r := b[ps.off+uint64(i)*uint64(f.sizes[sectionParts]):]
		parts[i] = part{
			ID:         binary.LittleEndian.Uint64(r),
			Generation: binary.LittleEndian.Uint64(r[8:]),
			Length:     binary.LittleEndian.Uint64(r[16:]),
			First:      telem.TimeStamp(binary.LittleEndian.Uint64(r[24:])),
			Last:       telem.TimeStamp(binary.LittleEndian.Uint64(r[32:])),
			CRC:        binary.LittleEndian.Uint32(r[44:]),
		}
		offsets[i] = binary.LittleEndian.Uint32(r[40:])
		if i > 0 && parts[i].ID <= parts[i-1].ID {
			return nil, f.corrupt(
				"part %d is not above part %d",
				parts[i].ID,
				parts[i-1].ID,
			)
		}
	}
	return parts, f.parseBitmaps(b, ds, parts, offsets)
}

// parseBitmaps gives each part with a bitmap offset the bytes from that offset to the
// next one, or to the end of the dead section. The offsets must start at 0 and rise.
func (f *format) parseBitmaps(
	b []byte,
	ds section,
	parts []part,
	offsets []uint32,
) error {
	var at []int
	for i, o := range offsets {
		if o != noPart {
			at = append(at, i)
		}
	}
	if len(at) == 0 && ds.count != 0 {
		return f.corrupt("%d dead bitmap bytes, but no part names one", ds.count)
	}
	for k, i := range at {
		lo, hi := uint64(offsets[i]), ds.count
		if k+1 < len(at) {
			hi = uint64(offsets[at[k+1]])
		}
		if (k == 0 && lo != 0) || hi <= lo || hi > ds.count {
			return f.corrupt("part %d has its dead bitmap at %d", parts[i].ID, lo)
		}
		parts[i].Dead = slices.Clone(b[ds.off+lo : ds.off+hi])
	}
	return nil
}

// parseChannels decodes the channels of b, the file of h. It uses ptrs, one for each
// pointer record of the file, only until it returns.
func (f *format) parseChannels(
	b []byte,
	h Header,
	secs [sectionCount + 1]section,
	parts []part,
	ptrs []state.Pointer,
) ([]channel, error) {
	cs, ss, ps := secs[sectionChans], secs[sectionSegs], secs[sectionPtrs]
	t, err := f.decodeKeys(b[cs.off:], h.Generation, cs.count, ss.count)
	if err != nil {
		return nil, err
	}
	var channels []channel
	if cs.count > 0 {
		channels = make([]channel, cs.count)
	}
	segs := make([]state.Segment, ss.count)
	for i, key := range t.keys {
		r := b[cs.off+uint64(i)*uint64(f.sizes[sectionChans]):]
		lo, hi := t.bounds(i)
		if channels[i], err = f.parseChannel(key, r, parts, hi > lo); err != nil {
			return nil, err
		}
		channels[i].first, channels[i].segs = t.firsts[i], segs[lo:hi:hi]
	}
	if ss.count == 0 && ps.count > 0 {
		return nil, f.corrupt("%d pointer records, but no segment record", ps.count)
	}
	starts, err := f.decodeSegments(b[ss.off:], h.Generation, &t, 0, ps.count, segs)
	if err != nil {
		return nil, err
	}
	f.decodePointers(b[ps.off:], segs, starts, ptrs)
	return channels, nil
}

// keyTable holds the key of each channel record of a file, in rising order, and the
// index of the first segment record of each.
type keyTable struct {
	keys, firsts []uint32
	// count is the number of segment records of the file.
	count int
}

// bounds returns the indices of the first segment record of channel j and of the record
// after its last.
func (t *keyTable) bounds(j int) (lo, hi int) {
	hi = t.count
	if j+1 < len(t.keys) {
		hi = int(t.firsts[j+1])
	}
	return int(t.firsts[j]), hi
}

// channel returns the index of the channel of key.
func (t *keyTable) channel(key uint32) (int, bool) {
	return slices.BinarySearch(t.keys, key)
}

// startsKey reports whether segment record i is the first one of its key.
func (t *keyTable) startsKey(i uint64) bool {
	_, ok := slices.BinarySearch(t.firsts, uint32(i))
	return ok
}

// decodeKeys decodes the channel records at the start of b, count of them, of the head
// of generation file or of the part of identity file, which holds segments segment
// records. A key of a head can have none, when a part holds its records.
func (f *format) decodeKeys(
	b []byte,
	file, count, segments uint64,
) (keyTable, error) {
	if count == 0 && segments > 0 {
		return keyTable{}, f.corrupt(
			"%s %d has %d segment records, but no channel record",
			f.name,
			file,
			segments,
		)
	}
	t := keyTable{
		keys:   make([]uint32, count),
		firsts: make([]uint32, count),
		count:  int(segments),
	}
	size := int(f.sizes[sectionChans])
	for i := range t.keys {
		key := binary.LittleEndian.Uint32(b[i*size:])
		first := binary.LittleEndian.Uint32(b[i*size+4:])
		ordered := first == 0
		if i > 0 {
			ordered = key > t.keys[i-1] && first >= t.firsts[i-1] &&
				(f.kind == kindHead || first > t.firsts[i-1])
		}
		if !ordered || uint64(first) > segments ||
			(f.kind == kindPart && uint64(first) == segments) {
			return keyTable{}, f.corrupt(
				"channel record %d of %s %d is out of order",
				i,
				f.name,
				file,
			)
		}
		t.keys[i], t.firsts[i] = key, first
	}
	return t, nil
}

// decodeSegments decodes segment records of file, from record lo of t, into segs,
// without their pointers. b starts at record lo, and also holds the record after the
// last of segs when t has one. The file holds pointers pointer records. It returns the
// index of the first pointer record of each of segs, and then the index after the
// pointer records of the last one.
func (f *format) decodeSegments(
	b []byte,
	file uint64,
	t *keyTable,
	lo, pointers uint64,
	segs []state.Segment,
) ([]uint64, error) {
	size, n := uint64(f.sizes[sectionSegs]), uint64(len(segs))
	starts := make([]uint64, n+1)
	starts[n] = pointers
	var last uint64
	for i := range min(n+1, uint64(t.count)-lo) {
		seg, start, err := f.decodeSegment(b[i*size:])
		if err != nil {
			return nil, err
		}
		// The pointer records rise from 0 in the file, and the identities in each key.
		if start > pointers || (lo+i == 0 && start != 0) ||
			(i > 0 && (start < starts[i-1] || seg.ID <= last && !t.startsKey(lo+i))) {
			return nil, f.corrupt(
				"segment %d of %s %d is out of order",
				seg.ID,
				f.name,
				file,
			)
		}
		if i < n {
			segs[i] = seg
		}
		starts[i], last = start, seg.ID
	}
	return starts, nil
}

// decodePointers decodes the pointer records at the start of b into ptrs, and gives a
// copy of its own ones to each of segs. starts holds what decodeSegments returns for
// segs.
func (f *format) decodePointers(
	b []byte,
	segs []state.Segment,
	starts []uint64,
	ptrs []state.Pointer,
) {
	size := int(f.sizes[sectionPtrs])
	for i := range ptrs {
		ptrs[i] = decodePointer(b[i*size:])
	}
	for i := range segs {
		segs[i].Pointers = state.NewPointers(
			ptrs[starts[i]-starts[0] : starts[i+1]-starts[0]]...,
		)
	}
}

// parseChannel returns the channel of the channel record r of key, without its
// segments, and with the part range, the parted size, and the last stamp in parts that
// a head record holds. hasSegs reports whether the key has segment records. It returns
// an error when a head record names tombstones or parts that the head lacks, or holds
// a parted size or a last stamp in parts but names no part, or when the key has
// neither segment records nor parts.
func (f *format) parseChannel(
	key uint32,
	r []byte,
	parts []part,
	hasSegs bool,
) (channel, error) {
	c := channel{key: key}
	if f.kind == kindHead {
		var err error
		if c.oldest, c.newest, err = f.partRange(key, r, parts); err != nil {
			return channel{}, err
		}
		c.partedSize = telem.Size(binary.LittleEndian.Uint64(r[16:]))
		c.partedLast = telem.TimeStamp(binary.LittleEndian.Uint64(r[24:]))
		if c.oldest == 0 && (c.partedSize != 0 || c.partedLast != 0) {
			return channel{}, f.corrupt(
				"key %d has %d parted bytes up to stamp %d and no part",
				key,
				c.partedSize,
				c.partedLast,
			)
		}
	}
	if !hasSegs && c.oldest == 0 {
		return channel{}, f.corrupt("key %d has no segment record and no part", key)
	}
	return c, nil
}

// partRange returns the identities of the oldest and newest part that the head channel
// record r of key names, or 0 and 0 when it names none.
func (f *format) partRange(
	key uint32,
	r []byte,
	parts []part,
) (oldest, newest uint64, err error) {
	lo, hi := binary.LittleEndian.Uint32(r[8:]), binary.LittleEndian.Uint32(r[12:])
	switch {
	case lo == noPart && hi == noPart:
		return 0, 0, nil
	case lo > hi || uint64(hi) >= uint64(len(parts)):
		return 0, 0, f.corrupt(
			"key %d names parts %d to %d of %d",
			key,
			lo,
			hi,
			len(parts),
		)
	}
	return parts[lo].ID, parts[hi].ID, nil
}

// decodeSegment decodes the segment record at the start of r, and returns it with the
// index of its first pointer record.
func (f *format) decodeSegment(r []byte) (state.Segment, uint64, error) {
	seg := state.Segment{
		ID:       binary.LittleEndian.Uint64(r),
		Clock:    binary.LittleEndian.Uint32(r[8:]),
		Length:   binary.LittleEndian.Uint32(r[12:]),
		TailCRC:  binary.LittleEndian.Uint32(r[16:]),
		Version:  binary.LittleEndian.Uint16(r[24:]),
		DataType: r[26],
		Sealed:   r[27]&flagSealed != 0,
		Checked:  r[27]&flagChecked != 0,
		File:     binary.LittleEndian.Uint16(r[28:]),
		Kept:     r[27]&flagKept != 0,
	}
	if r[27]&^(flagSealed|flagChecked|flagKept) != 0 || !allZero(r[30:32]) {
		return state.Segment{}, 0, f.corrupt(
			"segment %d has unknown flags or a set reserved byte",
			seg.ID,
		)
	}
	return seg, uint64(binary.LittleEndian.Uint32(r[20:])), nil
}

func decodePointer(r []byte) state.Pointer {
	return state.Pointer{
		First:     telem.TimeStamp(binary.LittleEndian.Uint64(r)),
		Last:      telem.TimeStamp(binary.LittleEndian.Uint64(r[8:])),
		Alignment: telem.Alignment(binary.LittleEndian.Uint64(r[16:])),
		Offset:    binary.LittleEndian.Uint32(r[24:]),
		Length:    binary.LittleEndian.Uint32(r[28:]),
		Samples:   binary.LittleEndian.Uint32(r[32:]),
	}
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}
