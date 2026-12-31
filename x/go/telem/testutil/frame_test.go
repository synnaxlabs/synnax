// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
)

var _ = Describe("SeriesAt", func() {
	fr := telem.MultiFrame(
		[]int32{1, 2, 3},
		[]telem.Series{
			telem.NewSeriesV[int32](1, 2, 3),
			telem.NewSeriesV[int32](4, 5, 6),
			telem.NewSeriesV[int32](7, 8, 9),
		},
	)
	filtered := fr.KeepKeys(set.New[int32](1, 3))
	DescribeTable(
		"Should return the series at an index",
		func(
			fr telem.Frame[int32],
			i int,
			expected telem.Series,
		) {
			Expect(SeriesAt(fr, i)).To(Equal(expected))
		},
		Entry("at the first index", fr, 0, telem.NewSeriesV[int32](1, 2, 3)),
		Entry("at the last index", fr, 2, telem.NewSeriesV[int32](7, 8, 9)),
		Entry("back from the end", fr, -1, telem.NewSeriesV[int32](7, 8, 9)),
		Entry(
			"at the start back from the end",
			fr,
			-3,
			telem.NewSeriesV[int32](1, 2, 3),
		),
		Entry("past an excluded series", filtered, 1, telem.NewSeriesV[int32](7, 8, 9)),
		Entry(
			"back from the end of a filtered frame",
			filtered,
			-2,
			telem.NewSeriesV[int32](1, 2, 3),
		),
	)

	It("Should return the series of a type that embeds a frame", func() {
		type wrapped struct{ telem.Frame[int32] }
		Expect(SeriesAt(wrapped{fr}, 1)).To(Equal(telem.NewSeriesV[int32](4, 5, 6)))
	})

	DescribeTable("Should panic at an index out of range", func(
		fr telem.Frame[int32],
		i int,
	) {
		Expect(func() { SeriesAt(fr, i) }).To(PanicWith("index out of range"))
	},
		Entry("past the end", fr, 3),
		Entry("before the start", fr, -4),
		Entry("past the end of a filtered frame", filtered, 2),
		Entry("before the start of a filtered frame", filtered, -3),
	)
})

var _ = Describe("TimeRangeOf", func() {
	It("Should return the range from the first series to the last", func() {
		first, last := telem.NewSeriesV[uint8](1), telem.NewSeriesV[uint8](2)
		first.TimeRange = (1 * telem.SecondTS).Range(2 * telem.SecondTS)
		last.TimeRange = (5 * telem.SecondTS).Range(6 * telem.SecondTS)
		Expect(TimeRangeOf(telem.NewMultiSeriesV(first, last))).
			To(Equal((1 * telem.SecondTS).Range(6 * telem.SecondTS)))
	})

	It("Should return a zero range for no series", func() {
		Expect(TimeRangeOf(telem.MultiSeries{})).To(BeZero())
	})
})

var _ = Describe("DataOf", func() {
	It("Should return the data of each series in order", func() {
		Expect(DataOf(telem.NewMultiSeriesV(
			telem.NewSeriesV[uint8](1, 2, 3),
			telem.NewSeriesV[uint8](4, 5),
		))).To(Equal([]byte{1, 2, 3, 4, 5}))
	})

	It("Should return no data for no series", func() {
		Expect(DataOf(telem.MultiSeries{})).To(BeEmpty())
	})
})
