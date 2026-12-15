// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package place computes every checksum of Cesium's files. A checksum is a CRC32C over
// a 32-byte place and then the bytes it covers, so bytes of another database, file,
// offset, kind, version, data type, or clock fail the check. A place is never stored.
package place

import (
	"hash/crc32"

	"github.com/synnaxlabs/x/errors"
)

// ErrCorrupt is the error of bytes that fail their checksum, or that pass it and break
// the format of their file, and of a file that the database names but cannot find.
var ErrCorrupt = errors.New("corrupt")

const (
	kindSegment uint8 = 1
	kindCheck   uint8 = 2
	kindLog     uint8 = 3
	kindHead    uint8 = 4
	kindPart    uint8 = 5
	kindChannel uint8 = 6
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Place is where covered bytes live. The zero value is not a valid place.
type Place struct {
	db       uint64
	file     uint64
	offset   uint64
	kind     uint8
	dataType uint8
	version  uint16
	clock    uint32
}

// Segment returns the place of bytes at offset in segment file of database db, with the
// segment's format version, data type code, and clock key.
func Segment(
	db, file, offset uint64,
	version uint16,
	dataType uint8,
	clock uint32,
) Place {
	return Place{
		db:       db,
		file:     file,
		offset:   offset,
		kind:     kindSegment,
		dataType: dataType,
		version:  version,
		clock:    clock,
	}
}

// Check returns the place of bytes at offset in the check file of segment file.
func Check(db, file, offset uint64, version uint16) Place {
	return Place{db: db, file: file, offset: offset, kind: kindCheck, version: version}
}

// Log returns the place of bytes at offset in the log of generation, whose format is
// version.
func Log(db, generation, offset uint64, version uint16) Place {
	return Place{
		db:      db,
		file:    generation,
		offset:  offset,
		kind:    kindLog,
		version: version,
	}
}

// Head returns the place of bytes at offset in the head of generation, whose format is
// version.
func Head(db, generation, offset uint64, version uint16) Place {
	return Place{
		db:      db,
		file:    generation,
		offset:  offset,
		kind:    kindHead,
		version: version,
	}
}

// Part returns the place of bytes at offset in part file, whose format is version.
func Part(db, file, offset uint64, version uint16) Place {
	return Place{db: db, file: file, offset: offset, kind: kindPart, version: version}
}

// Channel returns the place of the channel file of key.
func Channel(db uint64, key uint32) Place {
	return Place{db: db, file: uint64(key), kind: kindChannel, version: 1}
}

// Start returns the CRC state after p, from which Update continues over the covered
// bytes. It allocates nothing.
func (p Place) Start() uint32 {
	crc := ^uint32(0)
	crc = fold(crc, p.db, 8)
	crc = fold(crc, p.file, 8)
	crc = fold(crc, p.offset, 8)
	crc = fold(crc, uint64(p.kind)|uint64(p.dataType)<<8|uint64(p.version)<<16, 4)
	crc = fold(crc, uint64(p.clock), 4)
	return ^crc
}

// fold continues the inverted CRC state crc over the n low bytes of v, little-endian.
// It avoids crc32.Update, whose argument escapes to the heap.
func fold(crc uint32, v uint64, n int) uint32 {
	for range n {
		crc = castagnoli[(crc^uint32(v&0xff))&0xff] ^ crc>>8
		v >>= 8
	}
	return crc
}

// Sum returns the checksum of b at p.
func (p Place) Sum(b []byte) uint32 { return Update(p.Start(), b) }

// Update returns the CRC state crc after b. A state from Start, updated over the
// covered bytes in any number of calls, is their checksum.
func Update(crc uint32, b []byte) uint32 { return crc32.Update(crc, castagnoli, b) }
