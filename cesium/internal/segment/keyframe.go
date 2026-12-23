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
	"github.com/synnaxlabs/x/telem"
)

// KeyframeBack returns how many samples lie from the last keyframe at or before a
// sample to that sample, and false when no sample from the one at stream offset from up
// to it is a keyframe. s is a segment of video in r, and the sample is the one k
// positions after the sample at from. KeyframeBack finds the sample as SeekFrom does,
// then steps back a block at a time and reads the header of each sample. It reads and
// fails as SeekFrom does.
func (s *Committed) KeyframeBack(
	rd *Reader,
	r io.ReaderAt,
	buf []byte,
	from int64,
	k uint32,
) (uint32, bool, error) {
	to, err := s.SeekFrom(rd, r, buf, from, k)
	if err != nil {
		return 0, false, err
	}
	at := to
	for back := uint32(0); ; {
		x, err := s.startBefore(r, buf, at)
		if err != nil {
			return 0, false, err
		}
		x = max(x, from)
		n, key, err := s.walkKeyframes(rd, r, buf, x, to)
		if err != nil {
			return 0, false, err
		}
		back += n
		if key >= 0 {
			return back - uint32(key), true, nil
		}
		if x == from {
			return 0, false, nil
		}
		to, at = x, x-1
	}
}

// startBefore returns the stream offset of the first sample of the last block where
// that sample starts at or before stream offset at. In a bare segment, it is the first
// sample.
func (s *Committed) startBefore(r io.ReaderAt, buf []byte, at int64) (int64, error) {
	if s.Bare {
		return 0, nil
	}
	for b := min(at/BlockSize, s.Length/BlockSize-1); b > 0; b-- {
		_, off, err := s.trailerAt(r, buf, b)
		if err != nil {
			return 0, err
		}
		if x := b*BlockSize + int64(off); off != noStart && x <= at {
			return x, nil
		}
	}
	return 0, nil
}

// walkKeyframes walks the samples from the one that starts at stream offset x to the
// one that starts at to. It returns the count of the samples between them, and which of
// the samples, counted from x, is the last keyframe, or -1.
func (s *Committed) walkKeyframes(
	rd *Reader,
	r io.ReaderAt,
	buf []byte,
	x, to int64,
) (n uint32, key int64, err error) {
	var lo, hi int64
	for key = -1; ; n++ {
		if x+lengthSize > s.Length {
			return 0, 0, errors.Wrapf(place.ErrCorrupt,
				"sample at stream offset %d starts past the length %d", x, s.Length)
		}
		// Hold the length of the sample and its first byte, unless the sample is empty
		// and ends the stream.
		if min(x+lengthSize+1, s.Length) > hi {
			size := min(int64(len(buf)), s.Length-x)
			if err = s.read(rd, r, buf[:size], x); err != nil {
				return 0, 0, err
			}
			lo, hi = x, x+size
		}
		size := int64(binary.LittleEndian.Uint32(buf[x-lo:]))
		start := x
		x += lengthSize
		if size > 0 && telem.IsVideoKeyframe(buf[x-lo:hi-lo]) {
			key = int64(n)
		}
		if start == to {
			return n, key, nil
		}
		if x += size; x > to {
			return 0, 0, errors.Wrapf(place.ErrCorrupt,
				"no sample starts at stream offset %d", to)
		}
	}
}
