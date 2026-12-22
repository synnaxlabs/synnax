// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package join

import (
	"iter"

	"github.com/synnaxlabs/x/telem"
)

// Numbers holds the alignments of samples in order, in stretches.
type Numbers []Stretch

// Stretch is Count samples whose alignments start at First and rise by Step.
type Stretch struct {
	First, Step telem.Alignment
	Count       int
}

// Append returns n with the samples of s after its own.
func (n Numbers) Append(s Stretch) Numbers {
	if len(n) > 0 && n[len(n)-1].Extend(s) {
		return n
	}
	return append(n, s)
}

// Len returns the number of samples in n.
func (n Numbers) Len() int {
	count := 0
	for _, s := range n {
		count += s.Count
	}
	return count
}

// Extend adds the samples of next to s and returns true when one step gives them all.
// Otherwise it leaves s as it is.
func (s *Stretch) Extend(next Stretch) bool {
	step := s.Step
	if s.Count == 1 {
		step = next.First - s.First
	}
	if next.First != s.First+telem.Alignment(s.Count)*step ||
		next.Count > 1 && next.Step != step {
		return false
	}
	s.Step = step
	s.Count += next.Count
	return true
}

// All iterates over the alignment of each sample of n.
func (n Numbers) All() iter.Seq[telem.Alignment] {
	return func(yield func(telem.Alignment) bool) {
		for _, s := range n {
			for k := range telem.Alignment(s.Count) {
				if !yield(s.First + k*s.Step) {
					return
				}
			}
		}
	}
}
