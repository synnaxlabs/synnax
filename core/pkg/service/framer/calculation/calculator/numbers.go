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
	"iter"
	"sort"

	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

// numbers holds the alignments of the outputs of a calculation on a clock of its own in
// a history read. The calculators of the read see other alignments, which follow each
// other, so a calculation of the outputs takes them as one series.
type numbers struct {
	// next is the alignment that the calculators see at the next output.
	next telem.Alignment
	// stretches holds the outputs in order.
	stretches []stretch
}

// stretch is a stretch of outputs that the calculators see from seen on.
type stretch struct {
	seen telem.Alignment
	join.Stretch
}

// give adds outputs and returns what the calculators see at the first.
func (n *numbers) give(outputs join.Numbers) telem.Alignment {
	// The outputs of a pass stay in one domain, as those of a series do.
	if left := 1<<32 - int64(n.next.SampleIndex()); n.next == 0 ||
		left < int64(outputs.Len()) {
		n.next = telem.NewAlignment(n.next.DomainIndex()+1, 0)
	}
	seen := n.next
	for _, s := range outputs {
		if last := len(n.stretches) - 1; last < 0 || !n.stretches[last].Extend(s) {
			n.stretches = append(n.stretches, stretch{seen: n.next, Stretch: s})
		}
		n.next += telem.Alignment(s.Count)
	}
	return seen
}

// given returns the alignments of the samples of s. The calculators must have seen
// every sample of s.
func (n *numbers) given(s telem.Series) join.Numbers {
	var (
		out   join.Numbers
		step  = telem.Alignment(s.Multiple())
		count = int(s.Len())
		seen  = s.Alignment
		at    = sort.Search(len(n.stretches), func(k int) bool {
			return n.stretches[k].seen > seen
		}) - 1
	)
	for ; count > 0; at++ {
		in := n.stretches[at]
		// The samples of s that in holds.
		held := int((in.seen + telem.Alignment(in.Count) - seen + step - 1) / step)
		if held <= 0 {
			continue
		}
		held = min(held, count)
		out = out.Append(join.Stretch{
			First: in.First + (seen-in.seen)*in.Step,
			Step:  step * in.Step,
			Count: held,
		})
		seen += telem.Alignment(held) * step
		count -= held
	}
	return out
}

// give is the Give of the join of a calculation with the clock own.
func (k *TimeKeys) give(own uint32, outputs join.Numbers) telem.Alignment {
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
	return n.give(outputs)
}

// given is the Given of the joins of a history read.
func (k *TimeKeys) given(s telem.Series) join.Numbers {
	k.mu.Lock()
	defer k.mu.Unlock()
	n, ok := k.mu.numbers[s.Clock]
	if !ok {
		return nil
	}
	return n.given(s)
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
		given = make([]join.Numbers, len(times))
		count int
	)
	for i, s := range fr.RawSeries() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		if n, ok := k.mu.numbers[s.Clock]; ok && len(s.Data) > 0 {
			given[i] = n.given(s)
			for range pieces(given[i], telem.Alignment(s.Multiple())) {
				count++
			}
		} else {
			count++
		}
	}
	out := frame.Alloc(count)
	for i, s := range fr.RawSeries() {
		switch {
		case fr.ShouldExcludeRaw(i):
		case given[i] == nil:
			out = out.Append(fr.RawKeyAt(i), s)
		default:
			out = appendPieces(out, fr.RawKeyAt(i), s, times[i], given[i])
		}
	}
	return out
}

// pieces iterates over the stretches of n with step, each as long as it can be.
func pieces(n join.Numbers, step telem.Alignment) iter.Seq[join.Stretch] {
	return func(yield func(join.Stretch) bool) {
		piece := join.Stretch{Step: step}
		for _, s := range n {
			// The samples of s follow each other, or none does.
			size, count := 1, s.Count
			if s.Step == step {
				size, count = s.Count, 1
			}
			for k := range count {
				first := s.First + telem.Alignment(k)*s.Step
				if piece.Count > 0 &&
					first == piece.First+telem.Alignment(piece.Count)*step {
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

// appendPieces appends the samples of s, whose stamps are t and which have the
// alignments of n, to fr under key, as a series for each piece.
func appendPieces(
	fr framer.Frame,
	key channel.Key,
	s, t telem.Series,
	n join.Numbers,
) framer.Frame {
	var (
		stamps   = unsafe.CastSlice[byte, telem.TimeStamp](t.Data)
		density  = int(s.DataType.Density())
		variable = s.DataType.IsVariable()
		data     = s.Data
		length   = n.Len()
		at       int
	)
	for piece := range pieces(n, telem.Alignment(s.Multiple())) {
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
		if at += piece.Count; at < length {
			part.TimeRange.End = stamps[at-1] + 1
		}
		fr = fr.Append(key, part)
	}
	return fr
}
