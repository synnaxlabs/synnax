// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package slot divides time into the slots of copies with at most some samples a
// second.
package slot

import (
	"math"

	"github.com/synnaxlabs/x/telem"
)

// Slot is the length of the slots of time of a copy, of which each gives the copy one
// value, or a minimum and a maximum. Each slot starts at a whole number of lengths from
// the epoch, so the slots are the same for each channel, clock, and Core. A zero Slot
// stands for a copy of every sample, where each time is a slot of its own.
type Slot telem.TimeSpan

// maxRounding is how far a length can lie below a whole number of nanoseconds because
// of the rounding of its rate, as a part of the length.
const maxRounding = 0x1p-51

// New returns the slots of a copy that gets at most rate samples a second, each of
// which holds points of them. It rounds their length down to whole nanoseconds. It
// returns false when there is no such length from 1 ns to telem.TimeSpanMax.
func New(rate telem.Rate, points int) (Slot, bool) {
	length := float64(points) * float64(telem.Second) / float64(rate)
	whole := math.Floor(length)
	// A rate such as one in 99 s has no exact float, and must not lose a nanosecond.
	if whole+1-length <= length*maxRounding {
		whole++
	}
	if !(whole >= 1 && whole < math.MaxInt64) {
		return 0, false
	}
	return Slot(whole), true
}

// Start returns the start of the slot that holds t.
func (s Slot) Start(t telem.TimeStamp) telem.TimeStamp {
	if s == 0 {
		return t
	}
	in := t % telem.TimeStamp(s)
	if in < 0 {
		in += telem.TimeStamp(s)
	}
	return t - in
}

// End returns the start of the slot after the one that holds t, or telem.TimeStampMax
// when that is later.
func (s Slot) End(t telem.TimeStamp) telem.TimeStamp {
	start, length := s.Start(t), max(1, telem.TimeStamp(s))
	if start > telem.TimeStampMax-length {
		return telem.TimeStampMax
	}
	return start + length
}

// RoundUp returns t when a slot starts there, and the start of the next slot otherwise.
func (s Slot) RoundUp(t telem.TimeStamp) telem.TimeStamp {
	if s.Start(t) == t {
		return t
	}
	return s.End(t)
}

// Around returns the whole slots that hold a part of tr, which must not be empty.
func (s Slot) Around(tr telem.TimeRange) telem.TimeRange {
	return s.Start(tr.Start).Range(s.End(tr.End - 1))
}
