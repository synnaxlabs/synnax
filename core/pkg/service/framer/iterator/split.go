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
	"sort"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
)

// split returns the samples of fr whose stamps are before at, and the samples at or
// after it. A series takes its stamps from the series of fr that its Clock names and
// that holds its alignments, or from its own values when it is that clock. A series
// with no such clock in fr goes whole to before.
func split(fr framer.Frame, at telem.TimeStamp) (before, after framer.Frame) {
	for i, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		s := fr.RawSeriesAt(i)
		stamps, ok := stampsOf(fr, key, s)
		if !ok {
			before = before.Append(key, s)
			continue
		}
		n := int(s.Len())
		pos := sort.Search(n, func(j int) bool { return stamps(j) >= at })
		switch pos {
		case 0:
			after = after.Append(key, s)
		case n:
			before = before.Append(key, s)
		default:
			head, tail := cut(s, pos, at)
			before, after = before.Append(key, head), after.Append(key, tail)
		}
	}
	return before, after
}

// stampsOf returns the stamp of each sample of s, the series of key in fr, or false
// when fr holds no clock series for s.
func stampsOf(
	fr framer.Frame,
	key channel.Key,
	s telem.Series,
) (func(int) telem.TimeStamp, bool) {
	if s.Clock == 0 || channel.Key(s.Clock) == key {
		if s.DataType != telem.TimestampT {
			return nil, false
		}
		return func(j int) telem.TimeStamp { return s.ValueAt[telem.TimeStamp](j) }, true
	}
	bounds := s.AlignmentBounds()
	for i, k := range fr.RawKeys() {
		if k != channel.Key(s.Clock) || fr.ShouldExcludeRaw(i) {
			continue
		}
		c := fr.RawSeriesAt(i)
		cb := c.AlignmentBounds()
		if cb.Lower <= bounds.Lower && bounds.Upper <= cb.Upper {
			offset := int(bounds.Lower - cb.Lower)
			return func(j int) telem.TimeStamp {
				return c.ValueAt[telem.TimeStamp](offset + j)
			}, true
		}
	}
	return nil, false
}

// cut returns the first pos samples of s, which end before at, and the rest.
func cut(s telem.Series, pos int, at telem.TimeStamp) (head, tail telem.Series) {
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
