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
	end, err := s.SeekFrom(rd, r, buf, from, k)
	if err != nil {
		return 0, false, err
	}
	// An empty sample at the end of the stream has no byte after its length.
	head := buf[:min(lengthSize+1, s.Length-end)]
	if err = s.read(rd, r, head, end); err != nil {
		return 0, false, err
	}
	if startsKeyframe(head) {
		return 0, true, nil
	}
	b := min(end/BlockSize, s.Length/BlockSize-1)
	if s.Bare {
		b = 0
	}
	for back := uint32(0); end > from; b-- {
		x := from
		if b > from/BlockSize {
			_, off, err := s.trailerAt(r, buf, b)
			if err != nil {
				return 0, false, err
			}
			if x = b*BlockSize + int64(off); off == noStart || x >= end {
				continue
			}
		}
		n, key, err := s.walkKeyframes(rd, r, buf, x, end)
		if err != nil {
			return 0, false, err
		}
		back += n
		if key >= 0 {
			return back - uint32(key), true, nil
		}
		end = x
	}
	return 0, false, nil
}

// walkKeyframes walks the samples from the one that starts at stream offset x up to the
// one that starts at end. It returns the count of the samples before end, and which of
// them, counted from x, is the last keyframe, or -1.
func (s *Committed) walkKeyframes(
	rd *Reader,
	r io.ReaderAt,
	buf []byte,
	x, end int64,
) (n uint32, key int64, err error) {
	var lo, hi int64
	for key = -1; x < end; n++ {
		if x+lengthSize+1 > hi {
			size := min(int64(len(buf)), s.Length-x)
			if err = s.read(rd, r, buf[:size], x); err != nil {
				return 0, 0, err
			}
			lo, hi = x, x+size
		}
		head := buf[x-lo : hi-lo]
		if startsKeyframe(head) {
			key = int64(n)
		}
		x += lengthSize + int64(binary.LittleEndian.Uint32(head))
	}
	if x != end {
		return 0, 0, errors.Wrapf(place.ErrCorrupt,
			"no sample starts at stream offset %d", end)
	}
	return n, key, nil
}

// startsKeyframe reports whether b, which starts with the length of a sample of video
// and its first byte, starts with a keyframe.
func startsKeyframe(b []byte) bool {
	return binary.LittleEndian.Uint32(b) > 0 && telem.IsVideoKeyframe(b[lengthSize:])
}
