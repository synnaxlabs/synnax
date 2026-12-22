// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Alignments", func() {
	// of appends each alignment alone.
	of := func(alignments ...telem.Alignment) (n telem.Alignments) {
		for _, a := range alignments {
			n = n.Append(telem.AlignmentStretch{First: a, Count: 1})
		}
		return n
	}

	DescribeTable("Should hold the alignments with one step in one stretch",
		func(want telem.Alignments, alignments ...telem.Alignment) {
			n := of(alignments...)
			Expect(n).To(Equal(want))
			Expect(n.Len()).To(Equal(len(alignments)))
			Expect(slices.Collect(n.All())).To(Equal(alignments))
		},
		Entry("one", telem.Alignments{{First: 4, Count: 1}}, telem.Alignment(4)),
		Entry("step 1", telem.Alignments{{First: 4, Step: 1, Count: 3}},
			telem.Alignment(4), telem.Alignment(5), telem.Alignment(6)),
		Entry(
			"step 2, then 1",
			telem.Alignments{{First: 4, Step: 2, Count: 3}, {First: 9, Count: 1}},
			telem.Alignment(
				4,
			),
			telem.Alignment(6),
			telem.Alignment(8),
			telem.Alignment(9),
		),
		Entry("a domain that is before the last one",
			telem.Alignments{{
				First: telem.NewAlignment(2, 0),
				Step:  telem.NewAlignment(1, 0) - telem.NewAlignment(2, 0),
				Count: 2,
			}},
			telem.NewAlignment(2, 0), telem.NewAlignment(1, 0)),
	)

	DescribeTable(
		"Should give the samples in pieces of one step",
		func(step telem.Alignment, want []telem.AlignmentStretch, in ...telem.Alignment) {
			Expect(slices.Collect(of(in...).Pieces(step))).To(Equal(want))
		},
		Entry("each alone", telem.Alignment(1),
			[]telem.AlignmentStretch{
				{First: 4, Step: 1, Count: 1},
				{First: 6, Step: 1, Count: 1},
				{First: 8, Step: 1, Count: 1},
			},
			telem.Alignment(4), telem.Alignment(6), telem.Alignment(8)),
		Entry("over the end of a stretch", telem.Alignment(1),
			[]telem.AlignmentStretch{
				{First: 4, Step: 1, Count: 1},
				{First: 6, Step: 1, Count: 1},
				{First: 8, Step: 1, Count: 3},
			},
			telem.Alignment(4), telem.Alignment(6), telem.Alignment(8),
			telem.Alignment(9), telem.Alignment(10)),
		Entry("with a step of 2", telem.Alignment(2),
			[]telem.AlignmentStretch{
				{First: 4, Step: 2, Count: 3},
				{First: 9, Step: 2, Count: 1},
			},
			telem.Alignment(4), telem.Alignment(6), telem.Alignment(8),
			telem.Alignment(9)),
	)

	It("Should take samples from the front", func() {
		all := []telem.Alignment{4, 6, 8, 9, 20}
		for n := 1; n <= len(all); n++ {
			last, rest := of(all...).Take(n)
			Expect(last).To(Equal(all[n-1]))
			Expect(rest.Len()).To(Equal(len(all) - n))
			Expect(append(slices.Clone(all[:n]), slices.Collect(rest.All())...)).
				To(Equal(all))
		}
	})

	DescribeTable(
		"Should extend a stretch only by one with its step",
		func(s, next telem.AlignmentStretch, ok bool) {
			before := slices.Collect(telem.Alignments{s}.All())
			after := slices.Collect(telem.Alignments{next}.All())
			Expect(s.Extend(next)).To(Equal(ok))
			if ok {
				before = append(before, after...)
			}
			Expect(slices.Collect(telem.Alignments{s}.All())).To(Equal(before))
		},
		Entry("one step", telem.AlignmentStretch{First: 1, Step: 2, Count: 2},
			telem.AlignmentStretch{First: 5, Step: 2, Count: 3}, true),
		Entry("a single sample before", telem.AlignmentStretch{First: 3, Count: 1},
			telem.AlignmentStretch{First: 5, Step: 2, Count: 3}, true),
		Entry("another step", telem.AlignmentStretch{First: 1, Step: 2, Count: 2},
			telem.AlignmentStretch{First: 5, Step: 1, Count: 3}, false),
		Entry("a gap", telem.AlignmentStretch{First: 1, Step: 2, Count: 2},
			telem.AlignmentStretch{First: 6, Step: 2, Count: 3}, false),
		Entry("a single sample before one that falls",
			telem.AlignmentStretch{First: 3, Count: 1},
			telem.AlignmentStretch{First: 1, Count: 1}, false),
		Entry("a single sample before the same one",
			telem.AlignmentStretch{First: 3, Count: 1},
			telem.AlignmentStretch{First: 3, Count: 1}, false),
		Entry("a single sample before one of another domain",
			telem.AlignmentStretch{First: telem.NewAlignment(1, 5), Count: 1},
			telem.AlignmentStretch{First: telem.NewAlignment(2, 6), Count: 1}, false),
		Entry(
			"a single sample before another step",
			telem.AlignmentStretch{First: 3, Count: 1},
			telem.AlignmentStretch{First: 5, Step: 1, Count: 3},
			false,
		),
	)
})
