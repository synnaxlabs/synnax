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

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// LastKeyframe returns the stream offset of the last keyframe that starts at or after
// stream offset from and at or before at, and false when none does. s is a segment of
// KeyframeVersion in r, and a sample starts at from and at at. LastKeyframe walks the
// samples up to at from the first one of its block, then takes the keyframe that the
// trailer of the block before holds. It reads no sample before from. It reads and fails
// as SeekFrom does, and returns an error that wraps validate.ErrValidation for a
// segment of another version.
func (s *Committed) LastKeyframe(
	rd *Reader,
	r io.ReaderAt,
	buf []byte,
	from, at int64,
) (int64, bool, error) {
	if s.Version != KeyframeVersion {
		return 0, false, errors.Wrapf(
			validate.ErrValidation,
			"segment %d of key %d has format version %d, which holds no keyframes",
			s.ID,
			s.Key,
			s.Version,
		)
	}
	x, err := s.startBefore(r, buf, from, at)
	if err != nil {
		return 0, false, err
	}
	key, ok, err := s.walkKeyframes(rd, r, buf, x, at)
	if err != nil || ok || x == from {
		return key, ok, err
	}
	// x is the first start of its block.
	b := x/BlockSize - 1
	if _, _, err = s.trailerAt(r, buf, b); err != nil {
		return 0, false, err
	}
	last := s.lastKey(buf)
	if last == noKeyframe || int64(last) < from {
		return 0, false, nil
	}
	if int64(last) >= (b+1)*BlockSize {
		return 0, false, errors.Wrapf(place.ErrCorrupt, "trailer of segment block %d "+
			"has its last keyframe at %d, after the block", b, last)
	}
	return int64(last), true, nil
}

// startBefore returns from, or the stream offset of the first sample of a block after
// that of from, at or before at: that of the block of at, or of the last full block
// when
// at lies past it, unless a sample before at spans that start.
func (s *Committed) startBefore(
	r io.ReaderAt,
	buf []byte,
	from, at int64,
) (int64, error) {
	full := s.Length / BlockSize
	b := min(at/BlockSize, full-1)
	if b <= from/BlockSize {
		return from, nil
	}
	pos, off, err := s.trailerAt(r, buf, b)
	if err != nil {
		return 0, err
	}
	if x := b*BlockSize + int64(off); off != noStart && x <= at {
		return x, nil
	}
	if pos == 0 {
		return 0, errors.Wrapf(place.ErrCorrupt, "segment block %d starts no sample "+
			"at or before %d, and counts none before it", b, at)
	}
	x, _, err := s.seekBlock(r, buf, pos-1, full)
	return max(x, from), err
}

// walkKeyframes walks the samples from the one that starts at stream offset x to the
// one that starts at at, and returns the stream offset of the last keyframe among them,
// or false when none is one.
func (s *Committed) walkKeyframes(
	rd *Reader,
	r io.ReaderAt,
	buf []byte,
	x, at int64,
) (key int64, ok bool, err error) {
	var lo, hi int64
	for {
		if x+lengthSize > s.Length {
			return 0, false, errors.Wrapf(place.ErrCorrupt,
				"sample at stream offset %d starts past the length %d", x, s.Length)
		}
		// Hold the length of the sample and its first byte, if it has one.
		if min(x+lengthSize+1, s.Length) > hi {
			size := min(int64(len(buf)), s.Length-x)
			if err = s.read(rd, r, buf[:size], x); err != nil {
				return 0, false, err
			}
			lo, hi = x, x+size
		}
		if s.keyframeAt(buf[x-lo : hi-lo]) {
			key, ok = x, true
		}
		if x == at {
			return key, ok, nil
		}
		x += lengthSize + int64(binary.LittleEndian.Uint32(buf[x-lo:]))
		if x > at {
			return 0, false, errors.Wrapf(place.ErrCorrupt,
				"no sample starts at stream offset %d", at)
		}
	}
}
