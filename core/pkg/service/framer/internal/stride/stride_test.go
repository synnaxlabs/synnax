// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package stride_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/stride"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

const (
	// own is the clock of a calculation's own, and other a clock of a channel.
	own   = 7
	other = 1<<20 | 1
	// k and doubled are channels on own.
	k       channel.Key = 1<<20 | 2
	doubled channel.Key = 1<<20 | 3
)

// stretch is samples whose alignments step by 1 from at, each with its value.
type stretch struct {
	at     telem.Alignment
	values []int64
}

// series returns the samples of s on clock.
func (s stretch) series(clock uint32) telem.Series {
	out := telem.NewSeries(s.values)
	out.Alignment, out.Clock = s.at, clock
	return out
}

// steps returns n stretches of one sample each, valued from first on, whose alignments
// step by 2.
func steps(first, n int64) []stretch {
	all := make([]stretch, n)
	for i := range all {
		v := first + int64(i)
		all[i] = stretch{at: telem.NewAlignment(5, uint32(2*v)), values: []int64{v}}
	}
	return all
}

// add appends the samples of all to fr under key, on clock.
func add(
	fr framer.Frame,
	key channel.Key,
	clock uint32,
	all []stretch,
) framer.Frame {
	for _, s := range all {
		fr = fr.Append(key, s.series(clock))
	}
	return fr
}

// kept returns the values of key in fr.
func kept(fr framer.Frame, key channel.Key) []int64 {
	series := fr.Get(key).Series
	all := make([]int64, 0, len(series))
	for _, s := range series {
		all = append(all, unsafe.CastSlice[byte, int64](s.Data)...)
	}
	return all
}

// every returns each second value from first to last.
func every(first, last int64) []int64 {
	var all []int64
	for v := first; v <= last; v += 2 {
		all = append(all, v)
	}
	return all
}

var _ = Describe("Sampler", func() {
	var s *stride.Sampler
	BeforeEach(func() { s = stride.New(2) })

	It("Should keep each second output of a calculation whose alignments skip", func() {
		out := steps(0, 41)
		fr := add(framer.Frame{}, k, own, out)
		fr = add(fr, doubled, own, out)
		fr = s.Sample(add(fr, own, 0, out))
		Expect(kept(fr, k)).To(Equal(every(0, 40)))
		Expect(kept(fr, doubled)).To(Equal(every(0, 40)))
		Expect(kept(fr, own)).To(Equal(every(0, 40)))
	})

	It("Should keep the same samples of two channels in two frames", func() {
		first, second := make([]int64, 0, 5), make([]int64, 0, 5)
		for i := range int64(10) {
			out := steps(i, 1)
			first = append(
				first,
				kept(s.Sample(add(framer.Frame{}, k, own, out)), k)...,
			)
			second = append(
				second,
				kept(s.Sample(add(framer.Frame{}, doubled, own, out)), doubled)...,
			)
		}
		Expect(first).To(Equal(every(0, 8)))
		Expect(second).To(Equal(every(0, 8)))
	})

	It("Should keep the same samples of a time that the frame holds twice", func() {
		out := steps(0, 9)
		fr := add(framer.Frame{}, own, 0, out)
		fr = add(fr, k, own, out)
		fr = s.Sample(add(fr, own, 0, out))
		Expect(kept(fr, k)).To(Equal(every(0, 8)))
		Expect(kept(fr, own)).To(Equal(append(every(0, 8), every(0, 8)...)))
	})

	It("Should keep the same samples of a channel that starts later", func() {
		out := steps(0, 10)
		fr := add(framer.Frame{}, k, own, out)
		fr = s.Sample(add(fr, doubled, own, out[1:]))
		Expect(kept(fr, k)).To(Equal(every(0, 8)))
		Expect(kept(fr, doubled)).To(Equal(every(2, 8)))
	})

	DescribeTable(
		"Should keep the same samples of two channels that cover one run in part",
		func(first, second stretch) {
			fr := add(framer.Frame{}, k, own, []stretch{first})
			fr = s.Sample(add(fr, doubled, own, []stretch{second}))
			a, b := kept(fr, k), kept(fr, doubled)
			Expect(a).ToNot(BeEmpty())
			Expect(b).ToNot(BeEmpty())
			Expect((a[0] - b[0]) % 2).To(BeZero())
		},
		Entry("the second starts later",
			stretch{at: 3, values: []int64{3, 4, 5, 6}},
			stretch{at: 4, values: []int64{4, 5, 6}},
		),
		Entry("the second starts earlier",
			stretch{at: 4, values: []int64{4, 5, 6}},
			stretch{at: 3, values: []int64{3, 4, 5, 6}},
		),
		Entry("the second goes on where the first ends",
			stretch{at: 3, values: []int64{3, 4, 5}},
			stretch{at: 6, values: []int64{6, 7}},
		),
		Entry("the second ends where the first starts",
			stretch{at: 6, values: []int64{6, 7}},
			stretch{at: 3, values: []int64{3, 4, 5}},
		),
	)

	DescribeTable(
		"Should count on when a stretch goes on after samples of another one",
		func(perFrame int) {
			// The input that times a calculation stops, another one times three
			// outputs, and the first one comes back at its next alignment.
			out := []stretch{
				{at: telem.NewAlignment(5, 10), values: []int64{0, 1, 2}},
				{at: telem.NewAlignment(9, 40), values: []int64{3, 4, 5}},
				{at: telem.NewAlignment(5, 13), values: []int64{6, 7, 8}},
				{at: telem.NewAlignment(5, 16), values: []int64{9, 10}},
			}
			var values, times []int64
			for part := range slices.Chunk(out, perFrame) {
				fr := add(framer.Frame{}, k, own, part)
				fr = s.Sample(add(fr, own, 0, part))
				values = append(values, kept(fr, k)...)
				times = append(times, kept(fr, own)...)
			}
			Expect(values).To(Equal(every(0, 10)))
			Expect(times).To(Equal(every(0, 10)))
		},
		Entry("in one frame", 4),
		Entry("in a frame for each stretch", 1),
	)

	It("Should keep the same samples of a channel that is behind a stretch that goes "+
		"on after another one", func() {
		first := stretch{at: telem.NewAlignment(5, 10), values: []int64{0, 1, 2}}
		between := stretch{at: telem.NewAlignment(9, 40), values: []int64{3, 4}}
		back := stretch{at: telem.NewAlignment(5, 13), values: []int64{5, 6, 7}}
		s.Sample(add(framer.Frame{}, k, own, []stretch{first, between, back}))
		fr := s.Sample(add(framer.Frame{}, doubled, own, []stretch{
			first,
			between,
			{at: back.at, values: back.values[:1]},
			{at: back.at + 1, values: back.values[1:]},
		}))
		Expect(kept(fr, doubled)).To(Equal([]int64{0, 2, 4, 6}))
	})

	It("Should keep the same samples of a channel whose series spans two runs", func() {
		first := stretch{at: telem.NewAlignment(5, 10), values: []int64{0, 1, 2}}
		between := stretch{at: telem.NewAlignment(9, 40), values: []int64{3, 4, 5}}
		back := stretch{at: telem.NewAlignment(5, 13), values: []int64{6, 7, 8}}
		fr := s.Sample(add(framer.Frame{}, k, own, []stretch{first, between, back}))
		Expect(kept(fr, k)).To(Equal(every(0, 8)))
		// The second channel has no sample in the other domain, so one series spans
		// the end of the first stretch and the start of the one that goes on.
		fr = s.Sample(add(framer.Frame{}, doubled, own, []stretch{
			{at: first.at + 1, values: []int64{1, 2, 6, 7}},
		}))
		Expect(kept(fr, doubled)).To(Equal([]int64{2, 6}))
	})

	It("Should keep the same samples of a run that a series goes on into", func() {
		// The first channel skips the samples from 13 to 19, and the second has them.
		first := stretch{at: telem.NewAlignment(5, 10), values: []int64{10, 11, 12}}
		later := stretch{at: telem.NewAlignment(5, 20), values: []int64{20, 21, 22}}
		fr := s.Sample(add(framer.Frame{}, k, own, []stretch{first, later}))
		Expect(kept(fr, k)).To(Equal([]int64{10, 12, 21}))
		all := make([]int64, 15)
		for i := range all {
			all[i] = int64(10 + i)
		}
		fr = s.Sample(add(framer.Frame{}, doubled, own, []stretch{
			{at: first.at, values: all},
		}))
		Expect(kept(fr, doubled)).To(Equal([]int64{10, 12, 14, 16, 18, 21, 23}))
		fr = s.Sample(add(framer.Frame{}, k, own, []stretch{later}))
		Expect(kept(fr, k)).To(Equal([]int64{21}))
	})

	It("Should count on past a frame that keeps no sample", func() {
		out := steps(0, 3)
		Expect(kept(s.Sample(add(framer.Frame{}, k, own, out[:1])), k)).
			To(Equal([]int64{0}))
		Expect(s.Sample(add(framer.Frame{}, k, own, out[1:2])).HasData()).To(BeFalse())
		Expect(kept(s.Sample(add(framer.Frame{}, k, own, out[2:])), k)).
			To(Equal([]int64{2}))
	})

	It("Should count on over the end of a domain", func() {
		last := stretch{at: telem.NewAlignment(5, 1<<32-3), values: []int64{0, 1, 2}}
		next := stretch{at: telem.NewAlignment(3, 0), values: []int64{3, 4, 5}}
		fr := s.Sample(add(framer.Frame{}, k, own, []stretch{last, next}))
		Expect(kept(fr, k)).To(Equal([]int64{0, 2, 4}))
	})

	It("Should give a kept sample its own alignment", func() {
		fr := s.Sample(add(framer.Frame{}, k, own, []stretch{
			{at: 3, values: []int64{0}},
			{at: 10, values: []int64{1, 2, 3}},
		}))
		second := fr.Get(k).Series[1]
		Expect(second.Alignment).To(Equal(telem.Alignment(11)))
		Expect(second.Multiple()).To(Equal(uint32(2)))
	})

	It("Should keep the same samples of a channel that is 1,000 runs behind", func() {
		out := steps(0, 1001)
		for i := range out {
			s.Sample(add(framer.Frame{}, k, own, out[i:i+1]))
		}
		fr := s.Sample(add(framer.Frame{}, doubled, own, out[1:3]))
		Expect(kept(fr, doubled)).To(Equal([]int64{2}))
	})

	It("Should start the count again after a reset", func() {
		out := steps(0, 4)
		s.Sample(add(framer.Frame{}, k, own, out[:1]))
		s.Reset()
		fr := s.Sample(add(framer.Frame{}, k, own, out[1:]))
		Expect(kept(fr, k)).To(Equal([]int64{1, 3}))
	})

	It("Should go by alignment on every other clock", func() {
		out := steps(0, 4)
		fr := s.Sample(add(framer.Frame{}, k, other, out))
		Expect(kept(fr, k)).To(Equal([]int64{0, 1, 2, 3}))
	})

	It("Should not change the frame it takes", func() {
		fr := add(framer.Frame{}, k, own, steps(0, 4))
		s.Sample(fr)
		Expect(kept(fr, k)).To(Equal([]int64{0, 1, 2, 3}))
	})
})
