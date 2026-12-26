// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator

import (
	"slices"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/split"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// ReadNewest seeks to the end of the bounds and returns, in time order, the frames of
// the newest n samples of each channel of stored, or fewer when fewer exist. Samples
// with one stamp stay together. keys are the channels of the iterator, whose ChunkSize
// must be at most n. A channel of keys that is not in stored, such as a calculated one,
// gives what one Prev of AutoSpan reads of it. Error returns the error that cut the
// read short.
func (i *Iterator) ReadNewest(n int64, keys, stored channel.Keys) []framer.Frame {
	if !i.SeekLast() {
		return nil
	}
	frames := i.readCount(n, keys, stored, true)
	slices.Reverse(frames)
	return frames
}

// ReadOldest seeks to the start of the bounds and returns the frames of the oldest n
// samples of each channel of stored, as ReadNewest does for the newest.
func (i *Iterator) ReadOldest(n int64, keys, stored channel.Keys) []framer.Frame {
	if !i.SeekFirst() {
		return nil
	}
	return i.readCount(n, keys, stored, false)
}

// readCount steps with AutoSpan until each channel of stored has given n samples or has
// no more. One step can give fewer, since storage limits the bytes of a step.
func (i *Iterator) readCount(
	n int64,
	keys, stored channel.Keys,
	back bool,
) []framer.Frame {
	var (
		frames []framer.Frame
		all    = set.New(keys...)
		left   = make(map[channel.Key]int64, len(stored))
		move   = i.Next
	)
	if back {
		move = i.Prev
	}
	for _, key := range stored {
		left[key] = n
	}
	if i.calcs != nil {
		defer i.calcs.storedOnly.Store(false)
	}
	for move(AutoSpan) {
		if i.calcs != nil {
			// The calculations give what the first step reads, so no later one runs
			// them.
			i.calcs.storedOnly.Store(true)
		}
		fr := i.Value()
		if len(frames) > 0 {
			fr = keepCount(fr, all, left, back)
		}
		frames = append(frames, fr)
		for key, most := range left {
			if got := fr.Get(key).Len(); got == 0 || got >= most {
				delete(left, key)
			} else {
				left[key] = most - got
			}
		}
		if len(left) == 0 {
			break
		}
	}
	return frames
}

// keepCount returns the first samples of each channel of fr, or the last when back is
// set, as many as left holds for it, with the series of stamps that they need. It drops
// each other channel of keys. A run of equal stamps stays whole.
func keepCount(
	fr framer.Frame,
	keys set.Set[channel.Key],
	left map[channel.Key]int64,
	back bool,
) framer.Frame {
	var (
		raw    = fr.RawKeys()
		times  = fr.Times()
		kept   = make([]telem.Series, len(raw))
		counts = make(map[channel.Key]int64, len(left))
		clocks = make(set.Set[channel.Key])
	)
	for j := range raw {
		if back {
			j = len(raw) - 1 - j
		}
		most := left[raw[j]] - counts[raw[j]]
		if fr.ShouldExcludeRaw(j) || most <= 0 {
			continue
		}
		s := fr.RawSeriesAt(j)
		if s.Len() > most {
			s = cutCount(s, times[j], most, back)
		}
		kept[j] = s
		counts[raw[j]] += s.Len()
		clocks.Add(channel.Key(s.Clock))
	}
	var out framer.Frame
	for j, key := range raw {
		switch {
		case kept[j].Len() > 0:
			out = out.Append(key, kept[j])
		case !fr.ShouldExcludeRaw(j) && !keys.Contains(key) && clocks.Contains(key):
			out = out.Append(key, fr.RawSeriesAt(j))
		}
	}
	return out
}

// cutCount returns the first n samples of s, whose stamps are times, or the last when
// back is set, and the rest of a run of equal stamps that n splits.
func cutCount(s, times telem.Series, n int64, back bool) telem.Series {
	pos := int(n)
	if back {
		pos = int(s.Len() - n)
	}
	if times.DataType != telem.TimestampT || times.Len() < s.Len() {
		head, tail := s.SplitAt(int64(pos))
		if back {
			return tail
		}
		return head
	}
	at := times.ValueAt[telem.TimeStamp]
	step := 1
	if back {
		step = -1
	}
	for 0 < pos && pos < int(s.Len()) && at(pos-1) == at(pos) {
		pos += step
	}
	if pos == 0 || pos == int(s.Len()) {
		return s
	}
	head, tail := split.Cut(s, pos, at(pos))
	if back {
		return tail
	}
	return head
}
