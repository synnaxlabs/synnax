// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculator

import (
	"sort"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/split"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

// numbers holds the alignments of the outputs of a calculation on a clock of its own in
// a history read. The calculators of the read see other alignments, which follow each
// other, so a calculation of the outputs takes them as one series.
type numbers struct {
	// next is the alignment that the calculators see at the next output.
	next telem.Alignment
	// stretches holds a stretch for each output whose alignment does not follow that of
	// the output before it, in order.
	stretches []stretch
}

// stretch is a stretch of outputs that starts at seen, and whose first alignment is
// first.
type stretch struct{ seen, first telem.Alignment }

// give adds outputs with alignments and returns what the calculators see at the first.
func (n *numbers) give(alignments []telem.Alignment) telem.Alignment {
	// The outputs of a pass stay in one domain, as those of a series do.
	if left := 1<<32 - int64(n.next.SampleIndex()); n.next == 0 ||
		left < int64(len(alignments)) {
		n.next = telem.NewAlignment(n.next.DomainIndex()+1, 0)
	}
	seen := n.next
	for k, a := range alignments {
		at := seen + telem.Alignment(k)
		if last := len(n.stretches) - 1; last >= 0 &&
			a == n.stretches[last].first+(at-n.stretches[last].seen) {
			continue
		}
		n.stretches = append(n.stretches, stretch{seen: at, first: a})
	}
	n.next += telem.Alignment(len(alignments))
	return seen
}

// given appends to out the alignments of the samples of s, and returns out. The
// calculators must have seen every sample of s.
func (n *numbers) given(out []telem.Alignment, s telem.Series) []telem.Alignment {
	step := telem.Alignment(s.Multiple())
	at := sort.Search(len(n.stretches), func(k int) bool {
		return n.stretches[k].seen > s.Alignment
	}) - 1
	for k := range telem.Alignment(s.Len()) {
		seen := s.Alignment + k*step
		for at+1 < len(n.stretches) && n.stretches[at+1].seen <= seen {
			at++
		}
		out = append(out, n.stretches[at].first+(seen-n.stretches[at].seen))
	}
	return out
}

// give is the Give of the join of a calculation with the clock own.
func (k *TimeKeys) give(own uint32, alignments []telem.Alignment) telem.Alignment {
	k.mu.Lock()
	defer k.mu.Unlock()
	n, ok := k.mu.numbers[own]
	if !ok {
		if k.mu.numbers == nil {
			k.mu.numbers = make(map[uint32]*numbers)
		}
		n = &numbers{}
		k.mu.numbers[own] = n
	}
	return n.give(alignments)
}

// given is the Given of the joins of a history read.
func (k *TimeKeys) given(s telem.Series) []telem.Alignment {
	k.mu.Lock()
	defer k.mu.Unlock()
	n, ok := k.mu.numbers[s.Clock]
	if !ok {
		return nil
	}
	return n.given(make([]telem.Alignment, 0, s.Len()), s)
}

// Restore returns fr, the output of calculators of a history read that share k, with
// the alignments of each output in place of those that the calculators saw. It starts a
// series at each alignment that does not follow the one before it.
func (k *TimeKeys) Restore(fr framer.Frame) framer.Frame {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.mu.numbers) == 0 {
		return fr
	}
	var (
		times = fr.Times()
		seen  = make([][]telem.Alignment, len(times))
		count int
	)
	for i, s := range fr.RawSeries() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		n, ok := k.mu.numbers[s.Clock]
		if !ok {
			count++
			continue
		}
		seen[i] = n.given(make([]telem.Alignment, 0, s.Len()), s)
		count += pieces(seen[i], s.Multiple())
	}
	out := frame.Alloc(count)
	for i, s := range fr.RawSeries() {
		switch {
		case fr.ShouldExcludeRaw(i):
		case seen[i] == nil:
			out = out.Append(fr.RawKeyAt(i), s)
		default:
			out = appendPieces(out, fr.RawKeyAt(i), s, times[i], seen[i])
		}
	}
	return out
}

// follows returns how many of alignments, from the first, each lie step after the one
// before it.
func follows(alignments []telem.Alignment, step uint32) int {
	n := 1
	for n < len(alignments) && alignments[n] == alignments[n-1]+telem.Alignment(step) {
		n++
	}
	return n
}

// pieces returns how many series the samples with alignments make.
func pieces(alignments []telem.Alignment, step uint32) int {
	count := 0
	for ; len(alignments) > 0; count++ {
		alignments = alignments[follows(alignments, step):]
	}
	return count
}

// appendPieces appends the samples of s, whose stamps are t and which have alignments,
// to fr under key, as a series for each piece.
func appendPieces(
	fr framer.Frame,
	key channel.Key,
	s, t telem.Series,
	alignments []telem.Alignment,
) framer.Frame {
	stamps := unsafe.CastSlice[byte, telem.TimeStamp](t.Data)
	for len(alignments) > 0 {
		s.Alignment = alignments[0]
		n := follows(alignments, s.Multiple())
		if n == len(alignments) {
			return fr.Append(key, s)
		}
		var head telem.Series
		head, s = split.Cut(s, n, stamps[n])
		head.TimeRange.End = stamps[n-1] + 1
		fr = fr.Append(key, head)
		alignments, stamps = alignments[n:], stamps[n:]
	}
	return fr
}
