// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package split_test

import (
	"math/rand/v2"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/split"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Contiguous", func() {
	// numbered returns the alignments of domain at the sample indexes.
	numbered := func(domain uint32, indexes ...uint32) telem.Alignments {
		var a telem.Alignments
		for _, i := range indexes {
			a = a.Append(telem.AlignmentStretch{
				First: telem.NewAlignment(domain, i),
				Count: 1,
			})
		}
		return a
	}
	all := func(a telem.Alignments) []telem.Alignment { return slices.Collect(a.All()) }

	It("Should close the gaps of a series from its first alignment on", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2, 3, 4)
		a := numbered(3, 2, 4, 5, 8)
		out := split.Contiguous(fr, []telem.Alignments{a, a})
		Expect(all(out[0])).To(Equal(all(numbered(3, 2, 3, 4, 5))))
		Expect(out[1]).To(Equal(out[0]))
		Expect(all(a)).To(Equal(all(numbered(3, 2, 4, 5, 8))))
		whole := split.Apart(fr, out)
		Expect(whole.Get(value).Series).To(HaveLen(1))
		Expect(whole.Get(clock).Series).To(HaveLen(1))
	})

	It("Should start a count in every series of a clock where one starts", func() {
		// The second calculation on the clock skipped the sample at 6.
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2, 3, 4, 5)
		fr = timed(fr, other, otherClock, 0, 1, 2)
		second := at(telem.NewSeriesV[int64](1, 2), clock, 0)
		third := at(telem.NewSeriesV[int64](4, 5), clock, 3)
		fr = fr.Append(value+100, second).Append(value+100, third)
		a, b := numbered(3, 2, 4, 6, 8, 10), numbered(9, 1, 3)
		out := split.Contiguous(fr, []telem.Alignments{
			a, a, b, b, numbered(3, 2, 4), numbered(3, 8, 10),
		})
		Expect(all(out[0])).To(Equal(all(numbered(3, 2, 3, 4, 8, 9))))
		Expect(all(out[1])).To(Equal(all(out[0])))
		Expect(all(out[2])).To(Equal(all(numbered(9, 1, 2))))
		Expect(all(out[4])).To(Equal(all(numbered(3, 2, 3))))
		Expect(all(out[5])).To(Equal(all(numbered(3, 8, 9))))
	})

	It("Should start a count at a new domain", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2, 3, 4)
		a := append(numbered(3, 5, 7), numbered(4, 1, 3)...)
		out := split.Contiguous(fr, []telem.Alignments{a, a})
		want := append(numbered(3, 5, 6), numbered(4, 1, 2)...)
		Expect(all(out[0])).To(Equal(all(want)))
	})

	It("Should keep a repeated number, whose samples have one stamp", func() {
		// A converted clock can hold a stamp more than once.
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2, 2, 3)
		a := append(numbered(3, 5, 6), numbered(3, 6, 8)...)
		alignments := split.Contiguous(fr, []telem.Alignments{a, a})
		Expect(all(alignments[0])).
			To(Equal(all(append(numbered(3, 5, 6), numbered(3, 6, 7)...))))
		out := split.Apart(fr, alignments)
		Expect(out.Get(value).Series).To(HaveLen(2))
		times := out.Get(clock).Series
		Expect(times).To(HaveLen(2))
		Expect(times[0].ValueAt[telem.TimeStamp](1)).
			To(Equal(times[1].ValueAt[telem.TimeStamp](0)))
	})

	It("Should start a series where the numbers fall", func() {
		// A calculation of a calculation on a converted clock can give such numbers.
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2, 3, 4)
		a := append(numbered(3, 6, 8), numbered(3, 7, 8)...)
		alignments := split.Contiguous(fr, []telem.Alignments{a, a})
		Expect(all(alignments[0])).
			To(Equal(all(append(numbered(3, 6, 7), numbered(3, 7, 8)...))))
		Expect(split.Apart(fr, alignments).Get(value).Series).To(HaveLen(2))
	})

	It("Should keep nil for a series with its own alignments", func() {
		fr := timed(framer.Frame{}, value, clock, 0, 1, 2)
		Expect(split.Contiguous(fr, nil)).To(BeNil())
		Expect(split.Contiguous(fr, make([]telem.Alignments, 2))).
			To(Equal(make([]telem.Alignments, 2)))
	})

	It("Should give no alignment past its own, and share none between frames of one "+
		"clock in order", func() {
		r := rand.New(rand.NewPCG(1, 2))
		for range 500 {
			numbers, next := make([]uint32, 40), uint32(0)
			for i := range numbers {
				next += 1 + r.Uint32N(3)
				numbers[i] = next
			}
			var last telem.Alignment
			for from := 0; from < len(numbers); {
				to := min(len(numbers), from+1+r.IntN(9))
				seconds := make([]telem.TimeStamp, to-from)
				for i := range seconds {
					seconds[i] = telem.TimeStamp(from + i)
				}
				fr := timed(framer.Frame{}, value, clock, 0, seconds...)
				a := numbered(3, numbers[from:to]...)
				got := all(split.Contiguous(fr, []telem.Alignments{a, a})[0])
				Expect(got).To(HaveLen(to - from))
				Expect(got[0]).To(Equal(a[0].First))
				Expect(got[0]).To(BeNumerically(">", last))
				Expect(slices.IsSorted(got)).To(BeTrue())
				for i, own := range all(a) {
					Expect(got[i]).To(BeNumerically("<=", own))
				}
				last, from = got[len(got)-1], to
			}
		}
	})
})
