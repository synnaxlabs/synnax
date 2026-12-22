// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package split

import (
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

// Apart returns fr with alignments in place of those of its series: alignments holds
// the ones of each raw series, or nil for a series that keeps its own. It starts a
// series at each alignment that does not follow the one before it.
func Apart(fr framer.Frame, alignments []telem.Alignments) framer.Frame {
	if alignments == nil {
		return fr
	}
	var (
		times = fr.Times()
		count int
	)
	for i, s := range fr.RawSeries() {
		if alignments[i] == nil {
			count++
			continue
		}
		for range alignments[i].Pieces(telem.Alignment(s.Multiple())) {
			count++
		}
	}
	out := frame.Alloc(count)
	for i, s := range fr.RawSeries() {
		switch {
		case fr.ShouldExcludeRaw(i):
		case alignments[i] == nil:
			out = out.Append(fr.RawKeyAt(i), s)
		default:
			out = AppendPieces(out, fr.RawKeyAt(i), s, times[i], alignments[i])
		}
	}
	return out
}

// AppendPieces appends the samples of s, whose stamps are t and whose alignments are
// those of a, to fr under key, as a series for each piece.
func AppendPieces(
	fr framer.Frame,
	key channel.Key,
	s, t telem.Series,
	a telem.Alignments,
) framer.Frame {
	var (
		stamps   = unsafe.CastSlice[byte, telem.TimeStamp](t.Data)
		density  = int(s.DataType.Density())
		variable = s.DataType.IsVariable()
		data     = s.Data
		at       int
	)
	for piece := range a.Pieces(telem.Alignment(s.Multiple())) {
		size := piece.Count * density
		if variable {
			size = 0
			for range piece.Count {
				_, sample := telem.UnmarshalVariableSample(data[size:])
				size += sample
			}
		}
		part := s
		part.Alignment = piece.First
		part.Data, data = data[:size:size], data[size:]
		if at > 0 {
			part.TimeRange.Start = stamps[at]
		}
		if at += piece.Count; len(data) > 0 {
			part.TimeRange.End = stamps[at-1] + 1
		}
		fr = fr.Append(key, part)
	}
	return fr
}
