// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package split cuts frames by the time of their samples.
package split

import (
	"sort"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/x/telem"
)

// At returns the samples of fr whose stamps are before at, and the samples at or after
// it. A series takes its stamps from the time of fr. A series without a stamp for each
// sample goes whole to before.
func At(fr framer.Frame, at telem.TimeStamp) (before, after framer.Frame) {
	times := fr.Times()
	for i, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		s := fr.RawSeriesAt(i)
		if !timed(s, times[i]) {
			before = before.Append(key, s)
			continue
		}
		switch pos := firstAt(times[i], 0, at); pos {
		case 0:
			after = after.Append(key, s)
		case int(s.Len()):
			before = before.Append(key, s)
		default:
			head, tail := Cut(s, pos, at)
			before, after = before.Append(key, head), after.Append(key, tail)
		}
	}
	return before, after
}

// timed reports whether times holds a stamp for each sample of s.
func timed(s, times telem.Series) bool {
	return times.DataType != "" && times.Len() >= s.Len()
}

// firstAt returns the position of the first of times, from position from on, that is
// not before at.
func firstAt(times telem.Series, from int, at telem.TimeStamp) int {
	return from + sort.Search(int(times.Len())-from, func(i int) bool {
		return times.ValueAt[telem.TimeStamp](from+i) >= at
	})
}

// Cut returns the first pos samples of s, which end before at, and the rest.
func Cut(s telem.Series, pos int, at telem.TimeStamp) (head, tail telem.Series) {
	offset := pos * int(s.DataType.Density())
	if s.DataType.IsVariable() {
		offset = 0
		for range pos {
			_, n := telem.UnmarshalVariableSample(s.Data[offset:])
			offset += n
		}
	}
	head, tail = s, s
	head.Data, tail.Data = s.Data[:offset:offset], s.Data[offset:]
	head.TimeRange.End = min(s.TimeRange.End, at)
	tail.TimeRange.Start = max(s.TimeRange.Start, at)
	tail.Alignment = s.Alignment.AddSamples(uint32(pos))
	return head, tail
}
