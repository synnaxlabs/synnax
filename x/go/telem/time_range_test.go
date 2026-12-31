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

var _ = Describe("TimeRange", func() {
	Describe("NewRangeSeconds", func() {
		It(
			"Should instantiate a time range between a particular starting number of seconds and ending number of seconds",
			func() {
				tr := telem.NewRangeSeconds(1, 5)
				Expect(tr.Start).To(Equal(telem.SecondTS * 1))
				Expect(tr.End).To(Equal(telem.SecondTS * 5))
			},
		)
	})

	DescribeTable("MergeTimeRanges", func(ranges, expected []telem.TimeRange) {
		given := slices.Clone(ranges)
		Expect(telem.MergeTimeRanges(ranges)).To(Equal(expected))
		Expect(ranges).To(Equal(given))
	},
		Entry("Should return nothing for no ranges", nil, nil),
		Entry("Should sort ranges with a gap between them",
			[]telem.TimeRange{telem.NewRangeSeconds(5, 6), telem.NewRangeSeconds(1, 2)},
			[]telem.TimeRange{telem.NewRangeSeconds(1, 2), telem.NewRangeSeconds(5, 6)},
		),
		Entry("Should merge ranges that touch",
			[]telem.TimeRange{telem.NewRangeSeconds(2, 3), telem.NewRangeSeconds(1, 2)},
			[]telem.TimeRange{telem.NewRangeSeconds(1, 3)},
		),
		Entry("Should merge ranges that overlap",
			[]telem.TimeRange{telem.NewRangeSeconds(1, 3), telem.NewRangeSeconds(2, 5)},
			[]telem.TimeRange{telem.NewRangeSeconds(1, 5)},
		),
		Entry("Should merge a range inside another and then one that touches the outer",
			[]telem.TimeRange{
				telem.NewRangeSeconds(1, 9),
				telem.NewRangeSeconds(2, 3),
				telem.NewRangeSeconds(9, 10),
			},
			[]telem.TimeRange{telem.NewRangeSeconds(1, 10)},
		),
	)

	DescribeTable("SubtractTimeRanges",
		func(removed, expected []telem.TimeRange) {
			ranges := []telem.TimeRange{telem.NewRangeSeconds(10, 20)}
			Expect(telem.SubtractTimeRanges(ranges, removed)).To(Equal(expected))
		},
		Entry("Should return the whole time range when nothing goes",
			nil, []telem.TimeRange{telem.NewRangeSeconds(10, 20)}),
		Entry("Should return the parts around a range inside",
			[]telem.TimeRange{telem.NewRangeSeconds(12, 14)},
			[]telem.TimeRange{
				telem.NewRangeSeconds(10, 12), telem.NewRangeSeconds(14, 20),
			},
		),
		Entry(
			"Should cut the start and the end",
			[]telem.TimeRange{
				telem.NewRangeSeconds(18, 30),
				telem.NewRangeSeconds(1, 12),
			},
			[]telem.TimeRange{telem.NewRangeSeconds(12, 18)},
		),
		Entry(
			"Should leave no part between ranges that touch",
			[]telem.TimeRange{
				telem.NewRangeSeconds(12, 14),
				telem.NewRangeSeconds(14, 16),
			},
			[]telem.TimeRange{
				telem.NewRangeSeconds(10, 12), telem.NewRangeSeconds(16, 20),
			},
		),
		Entry(
			"Should take nothing for ranges that only touch it",
			[]telem.TimeRange{
				telem.NewRangeSeconds(1, 10),
				telem.NewRangeSeconds(20, 30),
			},
			[]telem.TimeRange{telem.NewRangeSeconds(10, 20)},
		),
		Entry("Should return nothing when a range covers it",
			[]telem.TimeRange{telem.NewRangeSeconds(10, 20)}, nil),
		Entry("Should take nothing for a range with no time",
			[]telem.TimeRange{telem.NewRangeSeconds(15, 15)},
			[]telem.TimeRange{telem.NewRangeSeconds(10, 20)},
		),
		Entry(
			"Should not give back time for a range that ends before it starts",
			[]telem.TimeRange{
				telem.NewRangeSeconds(10, 15),
				telem.NewRangeSeconds(16, 11),
			},
			[]telem.TimeRange{telem.NewRangeSeconds(15, 20)},
		),
	)

	It("Should subtract from each of many ranges, and return each time once", func() {
		Expect(telem.SubtractTimeRanges(
			[]telem.TimeRange{
				telem.NewRangeSeconds(20, 30),
				telem.NewRangeSeconds(0, 10),
				telem.NewRangeSeconds(5, 12),
			},
			[]telem.TimeRange{
				telem.NewRangeSeconds(25, 26),
				telem.NewRangeSeconds(8, 22),
				telem.NewRangeSeconds(2, 3),
			},
		)).To(Equal([]telem.TimeRange{
			telem.NewRangeSeconds(0, 2),
			telem.NewRangeSeconds(3, 8),
			telem.NewRangeSeconds(22, 25),
			telem.NewRangeSeconds(26, 30),
		}))
		Expect(telem.SubtractTimeRanges(nil, nil)).To(BeEmpty())
	})
})
