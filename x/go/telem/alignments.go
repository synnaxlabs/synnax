// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem

import "iter"

// Alignments holds the alignments of samples in order, in stretches.
type Alignments []AlignmentStretch

// AlignmentStretch is Count samples of one domain whose alignments start at First and
// rise by Step.
type AlignmentStretch struct {
	First, Step Alignment
	Count       int
}

// Extend adds the samples of next to s and returns true when they rise from those of s
// by one step in one domain. Otherwise it leaves s as it is.
func (s *AlignmentStretch) Extend(next AlignmentStretch) bool {
	if next.First <= s.First || next.First.DomainIndex() != s.First.DomainIndex() {
		return false
	}
	step := s.Step
	if s.Count == 1 {
		step = next.First - s.First
	}
	if next.First != s.First+Alignment(s.Count)*step ||
		next.Count > 1 && next.Step != step {
		return false
	}
	s.Step = step
	s.Count += next.Count
	return true
}

// Append returns a with the samples of s after its own.
func (a Alignments) Append(s AlignmentStretch) Alignments {
	if len(a) > 0 && a[len(a)-1].Extend(s) {
		return a
	}
	return append(a, s)
}

// Len returns the number of samples in a.
func (a Alignments) Len() int {
	count := 0
	for _, s := range a {
		count += s.Count
	}
	return count
}

// Take returns the alignment of the nth sample of a, and the samples after it. It
// reuses the memory of a.
func (a Alignments) Take(n int) (last Alignment, rest Alignments) {
	for ; n >= a[0].Count; a = a[1:] {
		if n -= a[0].Count; n == 0 {
			return a[0].First + Alignment(a[0].Count-1)*a[0].Step, a[1:]
		}
	}
	a[0].First += Alignment(n) * a[0].Step
	a[0].Count -= n
	return a[0].First - a[0].Step, a
}

// All iterates over the alignment of each sample of a.
func (a Alignments) All() iter.Seq[Alignment] {
	return func(yield func(Alignment) bool) {
		for _, s := range a {
			for k := range Alignment(s.Count) {
				if !yield(s.First + k*s.Step) {
					return
				}
			}
		}
	}
}

// Pieces iterates over the samples of a in stretches with step, each as long as it can
// be. A Series holds the samples of one piece.
func (a Alignments) Pieces(step Alignment) iter.Seq[AlignmentStretch] {
	return func(yield func(AlignmentStretch) bool) {
		piece := AlignmentStretch{Step: step}
		for _, s := range a {
			// The samples of s follow each other, or none does.
			size, count := 1, s.Count
			if s.Step == step {
				size, count = s.Count, 1
			}
			for k := range count {
				first := s.First + Alignment(k)*s.Step
				if piece.Count > 0 &&
					first == piece.First+Alignment(piece.Count)*step {
					piece.Count += size
					continue
				}
				if piece.Count > 0 && !yield(piece) {
					return
				}
				piece.First, piece.Count = first, size
			}
		}
		if piece.Count > 0 {
			yield(piece)
		}
	}
}
