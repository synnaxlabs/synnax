// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package checkpoint writes and reads the heads and parts of a Cesium database. A head
// holds the state after a log sequence, so recovery replays only the logs from its
// generation. A part holds sealed segments that a head names.
package checkpoint

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"slices"

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
)

const (
	// sectorSize is the size of the header sector, which is zero until a head is
	// complete.
	sectorSize = 512
	// bodyStart is the offset of the first section.
	bodyStart = 4096
	// chunkSize is the number of bytes that each checksum of the chunk table covers.
	chunkSize = 65_536

	formatVersion uint16 = 1
	kindHead      uint8  = 4
	kindPart      uint8  = 5
	recordVersion uint16 = 1
	tableEntry           = 24
	sectorCRC            = 508
	// tableCopy is the offset in the header sector of the copy of the section table.
	// The copy of the first chunkCopies checksums of the chunk table fills the bytes
	// from sectorSize to bodyStart. Only a salvage reads the copies, so that one bad
	// sector at the end of a file does not take both tables.
	tableCopy   = 100
	chunkCopies = (bodyStart - sectorSize) / 4
	// noPart is the part index of a channel that no part holds, and the bitmap offset
	// of a part with no dead segment.
	noPart        uint32 = 0xFFFFFFFF
	flagSealed    uint8  = 1
	flagAll       uint32 = 1
	flagChecked   uint8  = 2
	flagKept      uint8  = 4
	sectionParts         = 1
	sectionDead          = 2
	sectionKills         = 3
	sectionChans         = 4
	sectionSegs          = 5
	sectionPtrs          = 6
	sectionClocks        = 8
	sectionIntent        = 9
	sectionCount         = 9
)

var magic = []byte("CSCHKPT\x00")

// format is the layout of one kind of checkpoint file.
type format struct {
	name string
	kind uint8
	// sections are the section kinds of the file, in file order.
	sections []int
	// sizes holds the record size of each section kind, from 1.
	sizes [sectionCount + 1]uint32
	place func(db, file, offset uint64, version uint16) place.Place
}

var (
	headFormat = format{
		name:     "head",
		kind:     kindHead,
		sections: []int{1, 2, 3, 4, 5, 6, 7, 8, 9},
		sizes:    [sectionCount + 1]uint32{0, 48, 1, 24, 32, 32, 36, 96, 4, 4},
		place:    place.Head,
	}
	partFormat = format{
		name:     "part",
		kind:     kindPart,
		sections: []int{sectionChans, sectionSegs, sectionPtrs, sectionClocks},
		sizes:    [sectionCount + 1]uint32{0, 0, 0, 0, 8, 32, 36, 0, 4, 0},
		place:    place.Part,
	}
)

// part is a part that a head names.
type part struct {
	// ID is the identity of the part, and Generation the generation of the switch that
	// wrote it.
	ID, Generation uint64
	// Length is the length of the part file.
	Length uint64
	// First and Last are the lowest and highest pointer stamps in the part.
	First, Last telem.TimeStamp
	// CRC is the header CRC of the part.
	CRC uint32
	// Dead is the bitmap of the dead segment records of the part, or nil when none is.
	Dead []byte
}

// Name returns the filename of the head of generation.
func Name(generation uint64) string { return fmt.Sprintf("%016x.head", generation) }

// encodeHead returns the bytes of the head of generation in database db that holds the
// sequence, limits, and intents of s, channels, parts, and kills. The bytes depend on
// its arguments alone.
func encodeHead(
	db, generation uint64,
	s *state.Snapshot,
	channels []channel,
	parts []part,
	kills []state.Kill,
) []byte {
	return headFormat.encode(db, body{
		file:     generation,
		sequence: s.Sequence,
		limits:   s.Limits,
		channels: channels,
		intents:  s.Intents,
		parts:    parts,
		kills:    kills,
	})
}

// channel is the key and the segment records of one channel of a checkpoint file, in
// rising order of identity. first is the index of its first segment record in the file.
// In a head, oldest and newest are the identities of the oldest and newest part that
// hold live records of the key, or 0 when no part does, and partedSize is the size of
// the samples of those records. No sample of them comes after partedLast, which is 0
// when no part holds one. A part that the switch could not read can widen the range,
// and partedSize also counts each record of it that a kill in the head ends.
type channel struct {
	key            uint32
	first          uint32
	segs           []state.Segment
	oldest, newest uint64
	partedSize     telem.Size
	partedLast     telem.TimeStamp
}

// fileChannels returns channels as the channels of a checkpoint file. Their segments
// share one slab, and their pointers are the pointers of channels.
func fileChannels(channels []*state.Channel) []channel {
	n := 0
	for _, c := range channels {
		n += c.Len()
	}
	out, segs := make([]channel, len(channels)), make([]state.Segment, 0, n)
	for i, c := range channels {
		start := len(segs)
		for seg := range c.All() {
			segs = append(segs, *seg)
		}
		out[i] = channel{key: c.Key, segs: segs[start:len(segs):len(segs)]}
	}
	return out
}

// stateChannels returns the channels of a checkpoint file as state channels.
func stateChannels(channels []channel) []*state.Channel {
	if len(channels) == 0 {
		return nil
	}
	out := make([]*state.Channel, len(channels))
	for i, c := range channels {
		out[i] = state.NewChannel(c.key, c.segs...)
		out[i].Oldest, out[i].Newest = c.oldest, c.newest
		out[i].PartedSize, out[i].PartedLast = c.partedSize, c.partedLast
	}
	return out
}

// body is what a checkpoint file holds.
type body struct {
	// file is the generation of a head or the identity of a part, and sequence the log
	// sequence of a head or the generation of the switch that wrote a part.
	file, sequence uint64
	limits         state.Limits
	channels       []channel
	intents        []uint32
	parts          []part
	// kills are the kills of a head that no dead mark holds, in the order the state
	// logged them.
	kills []state.Kill
}

func (f *format) encode(db uint64, bd body) []byte {
	b := f.encodeBody(db, bd)
	if invariants.Enabled {
		f.checkRoundTrip(b, bd.file)
	}
	return b
}

func (f *format) encodeBody(db uint64, bd body) []byte {
	clocks := clocksOf(bd.channels)
	l := layout{f: f}
	l.counts[sectionParts] = uint64(len(bd.parts))
	for _, p := range bd.parts {
		l.counts[sectionDead] += uint64(len(p.Dead))
	}
	l.counts[sectionKills] = uint64(len(bd.kills))
	l.counts[sectionChans] = uint64(len(bd.channels))
	for _, c := range bd.channels {
		l.counts[sectionSegs] += uint64(len(c.segs))
		for _, seg := range c.segs {
			l.counts[sectionPtrs] += uint64(seg.Pointers.Len())
		}
	}
	l.counts[sectionClocks] = uint64(len(clocks))
	l.counts[sectionIntent] = uint64(len(bd.intents))
	l.place()
	b := make([]byte, l.length)
	putParts(b, &l, bd.parts)
	putKills(b[l.offsets[sectionKills]:], bd.kills)
	putChannels(b, &l, bd.channels, bd.parts)
	putUint32s(b[l.offsets[sectionClocks]:], clocks)
	putUint32s(b[l.offsets[sectionIntent]:], bd.intents)
	for i, kind := range f.sections {
		e := b[l.table+uint64(i)*tableEntry:]
		binary.LittleEndian.PutUint16(e, uint16(kind))
		binary.LittleEndian.PutUint16(e[2:], recordVersion)
		binary.LittleEndian.PutUint32(e[4:], f.sizes[kind])
		putLE64(e[8:], l.offsets[kind], l.counts[kind])
	}
	for i, off := 0, uint64(bodyStart); off < l.chunks; i, off = i+1, off+chunkSize {
		end := min(off+chunkSize, l.chunks)
		sum := f.place(db, bd.file, off, formatVersion).Sum(b[off:end])
		binary.LittleEndian.PutUint32(b[l.chunks+4*uint64(i):], sum)
	}
	f.putSector(b, &l, db, bd)
	return b
}

// layout holds where each part of a checkpoint file goes.
type layout struct {
	f                     *format
	offsets, counts       [sectionCount + 1]uint64
	table, chunks, length uint64
}

// place sets the offsets of l from its counts.
func (l *layout) place() {
	end := uint64(bodyStart)
	for _, kind := range l.f.sections {
		l.offsets[kind] = (end + 7) &^ 7
		end = l.offsets[kind] + l.counts[kind]*uint64(l.f.sizes[kind])
	}
	l.table = (end + 7) &^ 7
	l.chunks = l.table + uint64(len(l.f.sections))*tableEntry
	l.length = l.chunks + 4*((l.chunks-bodyStart+chunkSize-1)/chunkSize)
}

func putKills(b []byte, kills []state.Kill) {
	for i, k := range kills {
		var flags uint32
		if k.All {
			flags = flagAll
		}
		r := b[i*int(headFormat.sizes[sectionKills]):]
		putLE32(r, k.Key, flags)
		putLE64(r[8:], k.Segment, k.Generation)
	}
}

// putParts puts the part records of a head and their dead bitmaps.
func putParts(b []byte, l *layout, parts []part) {
	at, dead := l.offsets[sectionParts], l.offsets[sectionDead]
	var bitmaps uint32
	for _, p := range parts {
		putLE64(b[at:], p.ID, p.Generation, p.Length, uint64(p.First), uint64(p.Last))
		offset := noPart
		if len(p.Dead) > 0 {
			offset = bitmaps
			copy(b[dead+uint64(bitmaps):], p.Dead)
			bitmaps += uint32(len(p.Dead))
		}
		putLE32(b[at+40:], offset, p.CRC)
		at += uint64(l.f.sizes[sectionParts])
	}
}

func putChannels(b []byte, l *layout, channels []channel, parts []part) {
	cAt, sAt := l.offsets[sectionChans], l.offsets[sectionSegs]
	pAt := l.offsets[sectionPtrs]
	var segs, ptrs uint32
	for _, c := range channels {
		if l.f.kind == kindHead {
			putLE32(
				b[cAt:],
				c.key,
				segs,
				partIndex(parts, c.oldest),
				partIndex(parts, c.newest),
			)
			putLE64(b[cAt+16:], uint64(c.partedSize), uint64(c.partedLast))
		} else {
			putLE32(b[cAt:], c.key, segs)
		}
		cAt += uint64(l.f.sizes[sectionChans])
		for _, seg := range c.segs {
			binary.LittleEndian.PutUint64(b[sAt:], seg.ID)
			putLE32(b[sAt+8:], seg.Clock, seg.Length, seg.TailCRC, ptrs)
			binary.LittleEndian.PutUint16(b[sAt+24:], seg.Version)
			b[sAt+26] = seg.DataType
			if seg.Sealed {
				b[sAt+27] |= flagSealed
			}
			if seg.Checked {
				b[sAt+27] |= flagChecked
			}
			binary.LittleEndian.PutUint16(b[sAt+28:], seg.File)
			if seg.Kept {
				b[sAt+27] |= flagKept
			}
			sAt += uint64(l.f.sizes[sectionSegs])
			for _, p := range seg.Pointers.All() {
				putLE64(b[pAt:], uint64(p.First), uint64(p.Last), uint64(p.Alignment))
				putLE32(b[pAt+24:], p.Offset, p.Length, p.Samples)
				pAt += uint64(l.f.sizes[sectionPtrs])
			}
			ptrs += uint32(seg.Pointers.Len())
			segs++
		}
	}
}

// partIndex returns the index in parts of the part of identity id, or noPart for 0.
// parts are in rising order of identity, and must hold id.
func partIndex(parts []part, id uint64) uint32 {
	if id == 0 {
		return noPart
	}
	i, found := slices.BinarySearchFunc(parts, id, compareParts)
	if !found {
		panic(errors.Newf("checkpoint: a channel names part %d, which the head does "+
			"not", id))
	}
	return uint32(i)
}

func compareParts(p part, id uint64) int { return cmp.Compare(p.ID, id) }

func (f *format) putSector(b []byte, l *layout, db uint64, bd body) {
	h := b[:sectorSize]
	copy(h, magic)
	binary.LittleEndian.PutUint16(h[8:], formatVersion)
	h[10] = f.kind
	putLE64(h[16:], db, bd.file, bd.sequence)
	putLE64(h[40:], bd.limits.Segments, bd.limits.Alignments, bd.limits.Parts)
	putLE64(h[64:], l.length, l.table)
	binary.LittleEndian.PutUint32(h[80:], uint32(len(f.sections)))
	binary.LittleEndian.PutUint64(h[88:], l.chunks)
	tableCRC := f.place(db, bd.file, l.chunks, formatVersion).Sum(b[l.chunks:])
	binary.LittleEndian.PutUint32(h[96:], tableCRC)
	copy(h[tableCopy:sectorCRC], b[l.table:l.chunks])
	copy(b[sectorSize:bodyStart], b[l.chunks:])
	sum := f.place(db, bd.file, 0, formatVersion).Sum(h[:sectorCRC])
	binary.LittleEndian.PutUint32(h[sectorCRC:], sum)
}

// clocksOf returns the distinct clock keys that the data segments of channels name, in
// rising order.
func clocksOf(channels []channel) []uint32 {
	var clocks []uint32
	for _, c := range channels {
		for _, seg := range c.segs {
			if seg.Clock != c.key {
				clocks = append(clocks, seg.Clock)
			}
		}
	}
	slices.Sort(clocks)
	return slices.Compact(clocks)
}

func putUint32s(b []byte, vs []uint32) {
	for i, v := range vs {
		binary.LittleEndian.PutUint32(b[4*i:], v)
	}
}

func putLE32(b []byte, vs ...uint32) { putUint32s(b, vs) }

func putLE64(b []byte, vs ...uint64) {
	for i, v := range vs {
		binary.LittleEndian.PutUint64(b[8*i:], v)
	}
}

// checkRoundTrip panics when the file b of the head of generation file, or of the part
// of identity file, does not decode, or decodes to a body that encodes to other bytes.
func (f *format) checkRoundTrip(b []byte, file uint64) {
	h, err := f.decodeSector(b, file)
	if err == nil {
		err = f.checkChunkTable(b, h)
	}
	for i := uint64(0); err == nil && i < chunkCount(h); i++ {
		err = f.checkChunk(b, h, i)
	}
	var bd body
	if err == nil {
		bd, err = f.parse(b, h)
	}
	if err != nil {
		panic(errors.Wrapf(err, "checkpoint: an encoded %s does not decode", f.name))
	}
	if !bytes.Equal(f.encodeBody(h.DB, bd), b) {
		panic(errors.Newf("checkpoint: a decoded %s encodes to other bytes", f.name))
	}
}
