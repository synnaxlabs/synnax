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
	"slices"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/x/telem"
)

// Contiguous returns alignments, which are as in Apart, with the gaps between the
// samples of each series closed, so that Apart leaves a series whole. The first sample
// of each series keeps its alignment, and each later one has the next. A new count
// starts in every series of a clock where one of them starts, so a sample has one
// alignment in all of them, and at a new domain.
//
// No sample gets an alignment past its own, so two frames of which one holds only later
// samples of a clock share no alignment of it.
func Contiguous(fr framer.Frame, alignments []telem.Alignments) []telem.Alignments {
	if alignments == nil {
		return nil
	}
	starts := make(map[uint32][]telem.Alignment)
	for i, s := range fr.RawSeries() {
		if len(alignments[i]) > 0 && !fr.ShouldExcludeRaw(i) {
			starts[s.Clock] = append(starts[s.Clock], alignments[i][0].First)
		}
	}
	for _, s := range starts {
		slices.Sort(s)
	}
	out := make([]telem.Alignments, len(alignments))
	for i, s := range fr.RawSeries() {
		if len(alignments[i]) > 0 && !fr.ShouldExcludeRaw(i) {
			out[i] = closeGaps(alignments[i], starts[s.Clock])
		}
	}
	return out
}

// closeGaps returns a with the gaps between its samples closed, and a new count at each
// of starts, which are in order.
func closeGaps(a telem.Alignments, starts []telem.Alignment) telem.Alignments {
	var (
		out  telem.Alignments
		prev telem.Alignment
	)
	for _, s := range a {
		for s.Count > 0 {
			// The first start after s.First.
			next, _ := slices.BinarySearch(starts, s.First+1)
			n := s.Count
			if n > 1 && next < len(starts) {
				before := int((starts[next] - s.First + s.Step - 1) / s.Step)
				n = min(n, before)
			}
			started := next > 0 && starts[next-1] == s.First
			if len(out) == 0 || started || s.First <= prev ||
				s.First.DomainIndex() != prev.DomainIndex() {
				out = append(out, telem.AlignmentStretch{First: s.First, Step: 1})
			}
			out[len(out)-1].Count += n
			prev = s.First + telem.Alignment(n-1)*s.Step
			s.First, s.Count = prev+s.Step, s.Count-n
		}
	}
	return out
}
