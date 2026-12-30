// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment

import (
	"encoding/binary"

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
)

// Checks are the checksums of the blocks of a version 0 segment, from block From to its
// last block, which its check file holds.
type Checks struct {
	// From is the number of the first block that the checks cover: the block of the
	// first pointer of the segment when its check file was made. A segment shares its
	// old file with the segments before it, so the blocks before From hold none of its
	// samples.
	From int64
	// Sums holds the checksum of each block from From, in file order.
	Sums []uint32
}

// barePlace returns the place of the version 0 block at file offset offset.
func (c Config) barePlace(offset int64) place.Place {
	return place.Segment(c.DB, c.ID, uint64(offset), 0, c.DataType, c.Clock)
}

// BlockSum returns the checksum of p, the bytes of block b of the version 0 segment of
// c.
func (c Config) BlockSum(b int64, p []byte) uint32 {
	return c.barePlace(b * BlockSize).Sum(p)
}

// EncodeChecks returns the bytes of the check file of the version 0 segment of c: the
// sum of each block from block from in sums, then the checksum of those sums, which
// binds from.
func (c Config) EncodeChecks(from int64, sums []uint32) []byte {
	n := 4 * len(sums)
	b := make([]byte, n+4)
	for i, s := range sums {
		binary.LittleEndian.PutUint32(b[4*i:], s)
	}
	binary.LittleEndian.PutUint32(b[n:], c.checksPlace(from).Sum(b[:n]))
	return b
}

// DecodeChecks returns the checks of the version 0 segment of c, of length stream
// bytes, from b, the bytes of its check file. The sums end at the last block of the
// segment, so their count gives the first block that they cover. It returns an error
// that wraps place.ErrCorrupt when b does not hold such sums and the checksum of those
// sums.
func (c Config) DecodeChecks(b []byte, length int64) (*Checks, error) {
	n := int64(len(b)) - 4
	blocks := (length + BlockSize - 1) / BlockSize
	from := blocks - n/4
	if n < 0 || n%4 != 0 || from < 0 {
		return nil, errors.Wrapf(place.ErrCorrupt,
			"check file of segment %d holds %d bytes, which do not fit its %d blocks",
			c.ID, len(b), blocks)
	}
	if c.checksPlace(from).Sum(b[:n]) != binary.LittleEndian.Uint32(b[n:]) {
		return nil, errors.Wrapf(place.ErrCorrupt,
			"check file of segment %d fails its checksum", c.ID)
	}
	sums := make([]uint32, n/4)
	for i := range sums {
		sums[i] = binary.LittleEndian.Uint32(b[4*i:])
	}
	return &Checks{From: from, Sums: sums}, nil
}

// checksPlace returns the place of the sums from block from in the check file of the
// segment of c.
func (c Config) checksPlace(from int64) place.Place {
	return place.Check(c.DB, c.ID, uint64(from*BlockSize), 1)
}
