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
	"io"
	"math"

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
)

// SeekFrom returns the stream offset where the sample k positions after the sample at
// stream offset from starts, in s, a variable-density segment in r. buf is scratch
// space of at least 20 bytes. SeekFrom walks the sample lengths to the end of the block
// of from, reads the trailers of a logarithmic number of blocks, then walks the sample
// lengths of at most one block and the tail. It reads the lengths through rd as Read
// does, or as ReadStored does when rd is nil. It checks each trailer that it reads
// against the trailer's own checksum, also when rd is nil, since a wrong count would
// give another sample. It reads a trailer that fails once more before it decides. A
// bare segment has no trailers, so SeekFrom walks every length from from. It returns an
// error that wraps place.ErrCorrupt when a trailer or a length does not fit the
// segment, or fails its check twice.
func (s *Committed) SeekFrom(
	rd *Reader,
	r io.ReaderAt,
	buf []byte,
	from int64,
	k uint32,
) (int64, error) {
	if s.Bare {
		return s.walk(rd, r, buf, from, 0, k)
	}
	end := min((from/BlockSize+1)*BlockSize, s.Length)
	x, n, err := s.walkTo(rd, r, buf, from, 0, k, end)
	if err != nil || n == k {
		return x, err
	}
	full := s.Length / BlockSize
	b := x / BlockSize
	if b >= full {
		return s.walk(rd, r, buf, x, n, k)
	}
	// x is the first start of block b, so the trailer of b holds its position.
	fp, off, err := s.trailerAt(r, buf, b)
	if err != nil {
		return 0, err
	}
	if int64(off) != x%BlockSize {
		return 0, errors.Wrapf(place.ErrCorrupt, "segment block %d starts its first "+
			"sample at %d, not at %d", b, off, x%BlockSize)
	}
	pos := fp + k - n
	bx, bp, err := s.seekBlock(r, buf, pos, full)
	if err != nil {
		return 0, err
	}
	return s.walk(rd, r, buf, bx, bp, pos)
}

// CountWithin returns how many samples in a row from the sample at stream offset from
// end at or before stream offset to, in s, a variable-density segment in r. to must lie
// in s, at or after from. CountWithin reads as SeekFrom does, and returns the same
// errors.
func (s *Committed) CountWithin(
	rd *Reader,
	r io.ReaderAt,
	buf []byte,
	from, to int64,
) (uint32, error) {
	if s.Bare {
		_, n, err := s.fit(rd, r, buf, from, to, to)
		return n, err
	}
	end := (from/BlockSize + 1) * BlockSize
	x, n, err := s.fit(rd, r, buf, from, to, end)
	if err != nil || x < end {
		return n, err
	}
	x, skipped, err := s.skipTo(r, buf, x, to)
	if err != nil {
		return 0, err
	}
	_, rest, err := s.fit(rd, r, buf, x, to, to)
	return n + skipped + rest, err
}

// skipTo returns the stream offset of a sample near stream offset to that starts at or
// before it: x, a sample start at or before to, or the first start of a block from that
// of x on. When x is the first start of its block, skipTo also returns the count of the
// samples from x to that sample.
func (s *Committed) skipTo(
	r io.ReaderAt,
	buf []byte,
	x, to int64,
) (int64, uint32, error) {
	full := s.Length / BlockSize
	b, last := x/BlockSize, min(to/BlockSize, full-1)
	if b >= last {
		return x, 0, nil
	}
	base, _, err := s.trailerAt(r, buf, b)
	if err != nil {
		return 0, 0, err
	}
	pos, off, err := s.trailerAt(r, buf, last)
	if err != nil {
		return 0, 0, err
	}
	if pos <= base {
		return 0, 0, errors.Wrapf(place.ErrCorrupt, "segment block %d counts %d "+
			"samples before it, and block %d counts %d", last, pos, b, base)
	}
	x = last*BlockSize + int64(off)
	if off == noStart || x > to {
		// The last sample before the block starts at or before to.
		x, pos, err = s.seekBlock(r, buf, pos-1, full)
	}
	return x, pos - base, err
}

// fit walks the sample lengths from the sample that starts at stream offset x, to the
// first start at or past end, or to the first sample that ends past to. It returns the
// stream offset of that start and the count of the samples before it.
func (s *Committed) fit(
	rd *Reader,
	r io.ReaderAt,
	buf []byte,
	x, to, end int64,
) (int64, uint32, error) {
	var (
		lo, hi int64
		n      uint32
	)
	for x < end && x+lengthSize <= to {
		if x+lengthSize > hi {
			size := min(int64(len(buf)), to-x)
			if err := s.read(rd, r, buf[:size], x); err != nil {
				return 0, 0, err
			}
			lo, hi = x, x+size
		}
		next := x + lengthSize + int64(binary.LittleEndian.Uint32(buf[x-lo:]))
		if next > to {
			break
		}
		x, n = next, n+1
	}
	return x, n, nil
}

// seekBlock returns the stream offset and position of a sample that starts at or before
// the sample at pos, in the last block of the n full blocks where such a sample starts.
func (s *Committed) seekBlock(
	r io.ReaderAt,
	buf []byte,
	pos uint32,
	n int64,
) (int64, uint32, error) {
	after, err := s.firstPast(r, buf, pos, n)
	if err != nil {
		return 0, 0, err
	}
	if after == 0 {
		return 0, 0, errors.Wrap(place.ErrCorrupt, "segment block 0 counts samples "+
			"before it")
	}
	fp, off, err := s.trailerAt(r, buf, after-1)
	if err != nil {
		return 0, 0, err
	}
	if off != noStart {
		return (after-1)*BlockSize + int64(off), fp, nil
	}
	// A sample spans the block, so start at the last start of the block before the run
	// of blocks with no start.
	var run int64
	if fp > 0 {
		if run, err = s.firstPast(r, buf, fp-1, after); err != nil {
			return 0, 0, err
		}
	}
	if run == 0 {
		return 0, 0, errors.Wrap(place.ErrCorrupt, "segment block 0 starts no sample")
	}
	if fp, off, err = s.trailerAt(r, buf, run-1); err != nil {
		return 0, 0, err
	}
	if off == noStart {
		return 0, 0, errors.Wrapf(place.ErrCorrupt, "segment block %d starts no "+
			"sample, but the block after it counts more", run-1)
	}
	return (run-1)*BlockSize + int64(off), fp, nil
}

// maxGuesses is the most trailers that firstPast picks by a guess. It bounds the reads
// that guesses can waste in a segment of uneven sample sizes.
const maxGuesses = 3

// firstPast returns the first of the n full blocks whose first_pos is past pos, or n.
// n is at least 1. firstPast guesses the block from the counts of the trailers that it
// read, as if the samples between them had one size. It halves the blocks that are left
// after a guess that did not, and once it made maxGuesses.
func (s *Committed) firstPast(
	r io.ReaderAt,
	buf []byte,
	pos uint32,
	n int64,
) (int64, error) {
	hi := n - 1
	hiPos, _, err := s.trailerAt(r, buf, hi)
	if err != nil {
		return 0, err
	}
	if hiPos <= pos {
		return n, nil
	}
	// Block below has first_pos belowPos, at most pos. Block hi has hiPos, past pos. No
	// sample comes before block 0, so below starts there with no read.
	var (
		lo, below int64
		belowPos  uint32
	)
	guesses, halved := 0, true
	for lo < hi {
		left := hi - lo
		at := lo + left/2
		if halved && guesses < maxGuesses {
			ahead := int64(pos-belowPos) * (hi - below) / int64(hiPos-belowPos)
			at = min(below+ahead+1, hi-1)
			guesses++
		}
		firstPos, _, err := s.trailerAt(r, buf, at)
		if err != nil {
			return 0, err
		}
		if firstPos > pos {
			hi, hiPos = at, firstPos
		} else {
			lo, below, belowPos = at+1, at, firstPos
		}
		halved = 2*(hi-lo) <= left
	}
	return hi, nil
}

// trailerAt reads and checks the trailer of full block b into buf, and returns its
// first_pos and first_off. It reads the trailer once more when the first read fails.
func (s *Committed) trailerAt(
	r io.ReaderAt,
	buf []byte,
	b int64,
) (firstPos, firstOff uint32, err error) {
	at := s.FileOffset((b+1)*BlockSize) - s.trailer()
	t := buf[:s.trailer()]
	if err = s.readTrailer(r, t, at); err != nil {
		if err = s.readTrailer(r, t, at); errors.Is(err, place.ErrCorrupt) {
			err = errors.Wrapf(err, "trailer of segment block %d of segment %d of key "+
				"%d fails two reads", b, s.ID, s.Key)
		}
	}
	if err != nil {
		return 0, 0, errors.Wrapf(err, "read of the trailer of segment block %d", b)
	}
	firstPos = binary.LittleEndian.Uint32(buf)
	firstOff = binary.LittleEndian.Uint32(buf[4:])
	if firstOff >= BlockSize && firstOff != noStart {
		return 0, 0, errors.Wrapf(place.ErrCorrupt, "trailer of segment block %d has "+
			"first_pos %d and first_off %d", b, firstPos, firstOff)
	}
	return firstPos, firstOff, nil
}

// lastKey returns the last_key of t, a trailer that trailerAt read, or noKeyframe when
// s is not of KeyframeVersion.
func (s *Committed) lastKey(t []byte) uint32 {
	if s.Version != KeyframeVersion {
		return noKeyframe
	}
	return binary.LittleEndian.Uint32(t[8:])
}

// readTrailer reads the trailer at file offset at into t, and checks it.
func (s *Committed) readTrailer(r io.ReaderAt, t []byte, at int64) error {
	if _, err := r.ReadAt(t, at); err != nil {
		return corruptIfShort(err)
	}
	body := len(t) - 4
	if s.place(at).Sum(t[:body]) != binary.LittleEndian.Uint32(t[body:]) {
		return errors.Wrapf(
			place.ErrCorrupt,
			"trailer at file offset %d fails its check",
			at,
		)
	}
	return nil
}

// walk returns the stream offset of the sample at pos, from the sample at position p
// that starts at stream offset x.
func (s *Committed) walk(
	rd *Reader,
	r io.ReaderAt,
	buf []byte,
	x int64,
	p, pos uint32,
) (int64, error) {
	x, _, err := s.walkTo(rd, r, buf, x, p, pos, math.MaxInt64)
	return x, err
}

// walkTo walks the sample lengths from the sample at position p that starts at stream
// offset x, to the sample at pos or to the first start at or past end, whichever comes
// first. It returns the stream offset and the position of that start.
func (s *Committed) walkTo(
	rd *Reader,
	r io.ReaderAt,
	buf []byte,
	x int64,
	p, pos uint32,
	end int64,
) (int64, uint32, error) {
	var lo, hi int64
	for ; ; p++ {
		if x+lengthSize > s.Length {
			return 0, 0, errors.Wrapf(
				place.ErrCorrupt,
				"sample %d at stream offset %d "+
					"starts past the length %d",
				p,
				x,
				s.Length,
			)
		}
		if p == pos || x >= end {
			return x, p, nil
		}
		if x+lengthSize > hi {
			n := min(int64(len(buf)), s.Length-x)
			if err := s.read(rd, r, buf[:n], x); err != nil {
				return 0, 0, err
			}
			lo, hi = x, x+n
		}
		x += lengthSize + int64(binary.LittleEndian.Uint32(buf[x-lo:]))
	}
}
