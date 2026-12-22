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

	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/x/telem"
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
	telem.AlignmentStretch
}

// give adds outputs and returns what the calculators see at the first.
func (n *numbers) give(outputs telem.Alignments) telem.Alignment {
	// The outputs of a pass stay in one domain, as those of a series do.
	if left := 1<<32 - int64(n.next.SampleIndex()); n.next == 0 ||
		left < int64(outputs.Len()) {
		n.next = telem.NewAlignment(n.next.DomainIndex()+1, 0)
	}
	seen := n.next
	for _, s := range outputs {
		if last := len(n.stretches) - 1; last < 0 || !n.stretches[last].Extend(s) {
			n.stretches = append(
				n.stretches,
				stretch{seen: n.next, AlignmentStretch: s},
			)
		}
		n.next += telem.Alignment(s.Count)
	}
	return seen
}

// given returns the alignments of the samples of s. The calculators must have seen
// every sample of s.
func (n *numbers) given(s telem.Series) telem.Alignments {
	var (
		out   telem.Alignments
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
		out = out.Append(telem.AlignmentStretch{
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
func (k *TimeKeys) give(
	own uint32,
	outputs telem.Alignments,
	domains []join.Domain,
) telem.Alignment {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.mu.sources == nil {
		k.mu.sources = make(map[join.Source][]join.Source)
	}
	for _, d := range domains {
		k.mu.sources[join.Source{Clock: own, Domain: d.Index}] = d.Sources
	}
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
func (k *TimeKeys) given(s telem.Series) telem.Alignments {
	k.mu.Lock()
	defer k.mu.Unlock()
	n, ok := k.mu.numbers[s.Clock]
	if !ok {
		return nil
	}
	return n.given(s)
}

// Alignments returns the alignments of the samples of each raw series of fr, which
// calculators of a history read that share k wrote. A series whose own alignments hold
// has nil.
func (k *TimeKeys) Alignments(fr framer.Frame) []telem.Alignments {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.mu.numbers) == 0 {
		return nil
	}
	out := make([]telem.Alignments, len(fr.RawKeys()))
	for i, s := range fr.RawSeries() {
		if fr.ShouldExcludeRaw(i) || len(s.Data) == 0 {
			continue
		}
		if n, ok := k.mu.numbers[s.Clock]; ok {
			out[i] = n.given(s)
		}
	}
	return out
}

// Sum returns the sum of the values that of gives for the clocks of the stored samples
// that the alignments of outputs in domain on clock count. It takes a clock as often as
// an output counts its samples. The outputs are those of calculators of a history read
// that share k, also of ones from before a Forget.
func (k *TimeKeys) Sum(clock, domain uint32, of func(clock uint32) uint64) uint64 {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.sum(join.Source{Clock: clock, Domain: domain}, of)
}

func (k *TimeKeys) sum(s join.Source, of func(clock uint32) uint64) uint64 {
	sources, ok := k.mu.sources[s]
	if !ok {
		return of(s.Clock)
	}
	var total uint64
	for _, source := range sources {
		total += k.sum(source, of)
	}
	return total
}

// Forget drops the alignments of every output so far. No calculator may read one of
// them after it.
func (k *TimeKeys) Forget() {
	k.mu.Lock()
	defer k.mu.Unlock()
	clear(k.mu.numbers)
}
