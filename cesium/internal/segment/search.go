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
	"fmt"
	"io"
	"math/bits"

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
)

// Tail is the end of a segment that a commit or a seal of it holds.
type Tail struct {
	// Length is the stream length, and CRC the checksum that Config.TailCRC returns at
	// it.
	Length int64
	CRC    uint32
}

// Search finds which of candidates is the config of the raw segment file in r of size
// bytes, of RawVersion or KeyframeVersion. It checks the full blocks in order until one
// passes for a candidate, which must be the only one to pass that block. When none
// passes one, it checks the unfinished last block at tail the same way, if tail is not
// nil. It returns that config. When it finds no config, it returns why instead: the
// file holds no block to check, no candidate passes, or two pass one block.
func Search(
	r io.ReaderAt,
	size int64,
	candidates []Config,
	tail *Tail,
) (cfg Config, reason string, err error) {
	buf := make([]byte, BlockSize+maxTrailer)
	for k := int64(0); ; k++ {
		passing, full, err := passingAt(r, size, buf, k, candidates)
		switch {
		case err != nil:
			return Config{}, "", err
		case !full && tail != nil:
			passing, err = passingTail(r, size, buf, candidates, *tail)
			if err != nil {
				return Config{}, "", err
			}
			if len(passing) == 0 {
				return Config{}, "no candidate passes a block", nil
			}
			return only(passing, tail.Length/BlockSize)
		case !full && k == 0:
			return Config{}, "it holds no full block", nil
		case !full:
			return Config{}, "no candidate passes a full block", nil
		case len(passing) > 0:
			return only(passing, k)
		}
	}
}

// only returns the one config of passing, the candidates that pass block k, or why
// there is more than one.
func only(passing []Config, k int64) (Config, string, error) {
	if len(passing) == 1 {
		return passing[0], "", nil
	}
	return Config{}, fmt.Sprintf(
		"type %d with clock %d and type %d with clock %d both pass block %d",
		passing[0].DataType,
		passing[0].Clock,
		passing[1].DataType,
		passing[1].Clock,
		k,
	), nil
}

// passingTail returns the candidates for which the unfinished last block at tail of the
// file in r of size bytes passes its checksum. buf holds a block.
func passingTail(
	r io.ReaderAt,
	size int64,
	buf []byte,
	candidates []Config,
	tail Tail,
) (passing []Config, err error) {
	start := tail.Length - tail.Length%BlockSize
	b := buf[:tail.Length-start]
	for _, trailer := range [...]int64{fixedTrailer, variableTrailer, keyframeTrailer} {
		var sum func(uint32) uint32
		for _, c := range candidates {
			if c.trailer() != trailer {
				continue
			}
			if c.StreamLength(size) < tail.Length {
				break
			}
			if sum == nil {
				// A read of no byte at the end of a file can return io.EOF.
				if len(b) > 0 {
					if _, err = r.ReadAt(b, c.FileOffset(start)); err != nil {
						return nil, errors.Wrap(err, "read of the last block")
					}
				}
				sum = summer(b, len(candidates))
			}
			if sum(c.place(c.FileOffset(start)).Start()) == tail.CRC {
				passing = append(passing, c)
			}
		}
	}
	return passing, nil
}

// passingAt returns the candidates for which full block k of the file in r of size
// bytes passes its trailer, and whether block k is full for any of them. buf holds a
// block and the longest trailer.
func passingAt(
	r io.ReaderAt,
	size int64,
	buf []byte,
	k int64,
	candidates []Config,
) (passing []Config, full bool, err error) {
	for _, trailer := range [...]int64{fixedTrailer, variableTrailer, keyframeTrailer} {
		var sum func(uint32) uint32
		for _, c := range candidates {
			if c.trailer() != trailer {
				continue
			}
			n := BlockSize + trailer
			start := k * n
			if start+n > size {
				break
			}
			if sum == nil {
				if _, err = r.ReadAt(buf[:n], start); err != nil {
					return nil, false, errors.Wrapf(err, "read of block %d", k)
				}
				sum, full = summer(buf[:BlockSize], len(candidates)), true
			}
			if c.trailerPasses(buf[BlockSize:n], start, sum) {
				passing = append(passing, c)
			}
		}
	}
	return passing, full, nil
}

// trailerPasses reports whether t, the trailer of a full block of c at file offset off,
// holds its own checksum and that of the bytes of the block. sum returns the checksum
// of those bytes after a start value.
func (c Config) trailerPasses(t []byte, off int64, sum func(uint32) uint32) bool {
	crc := sum(c.place(off).Start())
	if !c.Variable {
		return binary.LittleEndian.Uint32(t) == crc
	}
	body := len(t) - 4
	return binary.LittleEndian.Uint32(t[c.crcOffset():]) == crc &&
		binary.LittleEndian.Uint32(t[body:]) == c.place(off+BlockSize).Sum(t[:body])
}

// summer returns a function that returns the checksum of b after a start value, for n
// calls. A checksum, xor the one after 0, is linear in its start value. So for many
// calls the function adds up the parts that each set bit of the start value gives, and
// reads b no more.
func summer(b []byte, n int) func(start uint32) uint32 {
	var parts [32]uint32
	if n <= len(parts)+1 {
		return func(start uint32) uint32 { return place.Update(start, b) }
	}
	zero := place.Update(0, b)
	for i := range parts {
		parts[i] = place.Update(1<<i, b) ^ zero
	}
	return func(start uint32) uint32 {
		crc := zero
		for ; start != 0; start &= start - 1 {
			crc ^= parts[bits.TrailingZeros32(start)]
		}
		return crc
	}
}
