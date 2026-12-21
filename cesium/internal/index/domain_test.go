// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package index_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// uncached passes each lookup to the index.
var uncached *index.Cache

// secondsSource returns an index with one domain for each list of stamps in seconds.
func secondsSource(domains ...[]telem.TimeStamp) *Source {
	src := &Source{Lowest: math.MaxInt64}
	for i, secs := range domains {
		src.Ranges = append(src.Ranges, Range{
			TimeRange: (secs[0] * telem.SecondTS).
				Range(secs[len(secs)-1]*telem.SecondTS + 1),
			First:     secs[0] * telem.SecondTS,
			Alignment: telem.NewAlignment(uint32(i), 0),
			Samples:   int64(len(secs)),
			Data:      telem.NewSeriesSecondsTSV(secs...).Data,
		})
	}
	return src
}

var _ = Describe("Domain", func() {
	Describe("Distance", func() {
		var idx *index.Domain
		BeforeEach(func() {
			idx = &index.Domain{DB: secondsSource(
				[]telem.TimeStamp{1, 2, 3, 5, 7, 9, 15, 19, 20},
				[]telem.TimeStamp{25, 26, 28, 30},
				[]telem.TimeStamp{40, 42, 43},
			)}
		})
		DescribeTable("Should count the samples across every gap",
			func(
				ctx SpecContext,
				tr telem.TimeRange,
				expected index.Approximation[int64],
			) {
				approx := MustSucceed(uncached.Distance(ctx, idx, tr))
				Expect(approx.Approximation).To(Equal(expected))
			},
			Entry("Exact, start and end equal",
				(27*telem.SecondTS).SpanRange(0),
				index.Between[int64](0, 0),
			),
			Entry("Exact, start in domain, end not in domain",
				(15*telem.SecondTS).Range(22*telem.SecondTS),
				index.Between[int64](3, 3),
			),
			Entry("Inexact, start in domain, end not in domain",
				(14*telem.SecondTS).Range(22*telem.SecondTS),
				index.Between[int64](3, 4),
			),
			Entry(
				"Exact, start in domain, end not in domain (after a domain)",
				(15*telem.SecondTS).Range(35*telem.SecondTS),
				index.Between[int64](7, 7),
			),
			Entry(
				"Inexact, start in domain end not in domain (after a domain)",
				(14*telem.SecondTS).Range(35*telem.SecondTS),
				index.Between[int64](7, 8),
			),
			Entry("Exact, start in domain, end in domain",
				(15*telem.SecondTS).Range(42*telem.SecondTS),
				index.Between[int64](8, 8),
			),
			Entry(
				"End inexact, start in domain, end in domain",
				(15*telem.SecondTS).Range(
					42*telem.SecondTS+500*telem.MillisecondTS,
				),
				index.Between[int64](8, 9),
			),
			Entry("Start inexact, start in domain, end in domain",
				(14*telem.SecondTS).Range(42*telem.SecondTS),
				index.Between[int64](8, 9),
			),
			Entry(
				"Both inexact, start in domain, end in domain",
				(14*telem.SecondTS).Range(
					42*telem.SecondTS+500*telem.MillisecondTS,
				),
				index.Between[int64](8, 10),
			),
			Entry("End exact, start not in domain, end in first domain",
				(-1*telem.SecondTS).Range(5*telem.SecondTS),
				index.Between[int64](3, 4),
			),
			Entry("End inexact, start not in domain, end in first domain",
				(-1*telem.SecondTS).Range(6*telem.SecondTS),
				index.Between[int64](3, 5),
			),
			Entry("End exact, start not in domain, end not in first domain",
				(-1*telem.SecondTS).Range(26*telem.SecondTS),
				index.Between[int64](10, 11),
			),
			Entry(
				"End inexact, start not in domain, end not in first domain",
				(-1*telem.SecondTS).Range(27*telem.SecondTS),
				index.Between[int64](10, 12),
			),
			Entry(
				"Exact, start in domain, end at the end of a later domain",
				(15*telem.SecondTS).Range(30*telem.SecondTS+1),
				index.Between[int64](6, 7),
			),
		)

		It("Should fail when no domain overlaps the range", func(ctx SpecContext) {
			Expect(uncached.Distance(ctx, idx, telem.TimeRangeZero)).
				Error().To(MatchError(index.ErrDiscontinuous))
		})
	})

	Describe("EndAfter", func() {
		var idx *index.Domain
		BeforeEach(func() {
			idx = &index.Domain{DB: secondsSource(
				[]telem.TimeStamp{1, 2, 3, 5},
				[]telem.TimeStamp{10, 11, 12},
			)}
		})
		DescribeTable(
			"returns the end of the range holding n samples",
			func(
				ctx SpecContext,
				ref telem.TimeStamp,
				n int64,
				expected telem.TimeStamp,
			) {
				Expect(idx.EndAfter(ctx, ref, n)).To(Equal(expected))
			},
			Entry(
				"zero samples, after ref",
				1*telem.SecondTS,
				int64(0),
				1*telem.SecondTS+1,
			),
			Entry(
				"inside the first domain",
				1*telem.SecondTS,
				int64(2),
				3*telem.SecondTS,
			),
			Entry(
				"from a stamp between samples",
				4*telem.SecondTS,
				int64(1),
				10*telem.SecondTS,
			),
			Entry(
				"across the gap between domains",
				2*telem.SecondTS,
				int64(4),
				11*telem.SecondTS,
			),
			Entry(
				"from a stamp inside the gap",
				7*telem.SecondTS,
				int64(2),
				12*telem.SecondTS,
			),
			Entry(
				"before the first domain",
				telem.TimeStamp(0),
				int64(1),
				2*telem.SecondTS,
			),
			Entry(
				"past the last sample",
				1*telem.SecondTS,
				int64(7),
				telem.TimeStampMax,
			),
			Entry(
				"after every domain",
				20*telem.SecondTS,
				int64(1),
				telem.TimeStampMax,
			),
		)
		Context("Equal timestamps", func() {
			BeforeEach(func() {
				idx = &index.Domain{DB: secondsSource(
					[]telem.TimeStamp{19, 20, 20, 20, 21},
				)}
			})
			DescribeTable(
				"ends after the whole run of equal timestamps",
				func(
					ctx SpecContext,
					ref telem.TimeStamp,
					n int64,
					expected telem.TimeStamp,
				) {
					Expect(idx.EndAfter(ctx, ref, n)).To(Equal(expected))
				},
				Entry(
					"inside the run",
					20*telem.SecondTS,
					int64(1),
					20*telem.SecondTS+1,
				),
				Entry(
					"past the run",
					20*telem.SecondTS,
					int64(3),
					21*telem.SecondTS,
				),
			)
		})
	})

	DescribeTable("Should return the error of a failed lookup and no result",
		func(ctx SpecContext, fail func(src *Source)) {
			src := secondsSource(
				[]telem.TimeStamp{1, 2}, []telem.TimeStamp{4, 5}, []telem.TimeStamp{7},
			)
			idx := &index.Domain{DB: src}
			tr := telem.SecondTS.Range(5 * telem.SecondTS)
			MustSucceed(uncached.Distance(ctx, idx, tr))
			src.Reset()
			fail(src)
			Expect(uncached.Distance(ctx, idx, tr)).Error().
				To(MatchError(ErrFault))
			src.Reset()
			fail(src)
			Expect(idx.EndAfter(ctx, telem.SecondTS, 3)).Error().
				To(MatchError(ErrFault))
		},
		Entry("of the first move", func(src *Source) { src.FailMove = 1 }),
		Entry("of the second move", func(src *Source) { src.FailMove = 2 }),
		Entry("of the first reader", func(src *Source) { src.FailReader = 1 }),
		Entry("of the second reader", func(src *Source) { src.FailReader = 2 }),
		Entry("of the first read", func(src *Source) { src.FailRead = 1 }),
	)
})
