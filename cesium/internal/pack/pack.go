// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package pack stores a block of fixed-density samples in fewer bytes and gives each
// sample back bit for bit. It picks one of four methods for each block.
package pack

import (
	"encoding/binary"
	"math/bits"

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
)

// Method is how a block holds its samples. Files store it, so a value never changes.
type Method uint8

const (
	// Raw holds the samples as they are.
	Raw Method = iota
	// Runs holds the value of each run of equal samples, then the position of the last
	// sample of each run as a uint16.
	Runs
	// List holds the distinct values, then the index of the value of each sample.
	List
	// Steps holds, for each group of 1,024 samples, the first sample and the smallest
	// step to a next one, then how much larger each step is.
	Steps
)

const (
	// MaxBytes is the most sample bytes of a block.
	MaxBytes = 65_536
	// Spare is the number of bytes that follow a packed block in memory. A decode loads
	// them with the end of the block and ignores their values.
	Spare = 32

	// maxListWidth is the most bits of an index, and maxList the most values of a list.
	maxListWidth = 13
	maxList      = 1 << maxListWidth
	// groupLen is the number of samples of a group of steps, and groupSize the bytes of
	// its entry: the first sample, the smallest step, the offset of its bits in the
	// block (uint32), their width (uint8), and 3 zero bytes.
	groupLen  = 1024
	groupSize = 24
	// maxStepWidth is the most bits of a step. One load of 8 bytes covers that many
	// from any bit of its first byte.
	maxStepWidth = 56
)

// Header is what a reader must know of a packed block beside its bytes.
type Header struct {
	// Method is how the block holds its samples.
	Method Method
	// Width is the number of bits of an index of a List, and 0 for the other methods.
	Width uint8
	// Count is the number of values of a List or of Runs, and 0 for the other methods.
	Count uint16
}

// Block is a packed block in memory.
type Block struct {
	Header
	// Density is the number of bytes of a sample: 1, 2, 4, or 8.
	Density int
	// Samples is the number of samples of the block.
	Samples int
	// Bytes is the packed block and then Spare bytes of any value.
	Bytes []byte
}

// size returns the length of the packed block.
func (b Block) size() int { return len(b.Bytes) - Spare }

// check returns an error if the header of b does not fit its size.
func (b Block) check() error {
	if b.Density != 1 && b.Density != 2 && b.Density != 4 && b.Density != 8 {
		return b.damaged()
	}
	if b.size() < 0 || b.Samples < 0 || b.Samples > MaxBytes/b.Density {
		return b.damaged()
	}
	ok := false
	switch b.Method {
	case Raw:
		ok = b.size() == b.Samples*b.Density
	case Runs:
		ok = b.size() == runsSize(int(b.Count), b.Density)
	case List:
		w := int(b.Width)
		ok = w > 0 && w <= maxListWidth && int(b.Count) <= 1<<w &&
			b.size() == listSize(int(b.Count), w, b.Samples, b.Density)
	case Steps:
		ok = b.Density >= 4 && b.size() >= groups(b.Samples)*groupSize
	default:
	}
	if !ok {
		return b.damaged()
	}
	return nil
}

func (b Block) damaged() error {
	return errors.Wrapf(
		place.ErrCorrupt,
		"packed block of %d bytes for %d samples, method %d, width %d, count %d",
		b.size(), b.Samples, b.Method, b.Width, b.Count,
	)
}

func runsSize(count, density int) int { return count * (density + 2) }

func listSize(count, width, n, density int) int {
	return count*density + (n*width+7)/8
}

// groups returns the number of groups of steps of n samples.
func groups(n int) int { return (n + groupLen - 1) / groupLen }

// group is an entry of a block of steps.
type group struct {
	// first is the first sample, and low the smallest step.
	first, low uint64
	// bits holds the rest of each step, in width bits each, and then Spare bytes.
	bits  []byte
	width uint
}

// group returns group i of a block of steps that passed its check and has that group.
func (b Block) group(i int) (group, error) {
	n := groups(b.Samples)
	entry := b.Bytes[i*groupSize:][:groupSize]
	at, width := int(binary.LittleEndian.Uint32(entry[16:])), int(entry[20])
	end := at + (width*min(groupLen, b.Samples-i*groupLen)+7)/8
	if at < n*groupSize || end > b.size() || width > min(maxStepWidth, 8*b.Density) {
		return group{}, b.damaged()
	}
	return group{
		first: binary.LittleEndian.Uint64(entry),
		low:   binary.LittleEndian.Uint64(entry[8:]),
		bits:  b.Bytes[at:],
		width: uint(width),
	}, nil
}

// sample is the bits of a sample of each density.
type sample interface {
	uint8 | uint16 | uint32 | uint64
}

func density[T sample]() int { return bits.Len64(uint64(^T(0))) / 8 }

func load[T sample](b []byte) T {
	switch density[T]() {
	case 1:
		return T(b[0])
	case 2:
		return T(binary.LittleEndian.Uint16(b))
	case 4:
		return T(binary.LittleEndian.Uint32(b))
	}
	return T(binary.LittleEndian.Uint64(b))
}

func appendSample[T sample](b []byte, v T) []byte {
	switch density[T]() {
	case 1:
		return append(b, byte(v))
	case 2:
		return binary.LittleEndian.AppendUint16(b, uint16(v))
	case 4:
		return binary.LittleEndian.AppendUint32(b, uint32(v))
	}
	return binary.LittleEndian.AppendUint64(b, uint64(v))
}
