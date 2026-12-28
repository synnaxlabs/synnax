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
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
)

// reducedPart is a reduced series with the summaries of its cut groups.
type reducedPart struct {
	series     telem.Series
	head, tail *telem.Group
}

// absorb appends next to parts. It joins the group that the last part and next each
// hold a part of, and next itself when the last part ends where next starts.
func absorb(parts []reducedPart, next reducedPart) []reducedPart {
	if len(parts) == 0 {
		return append(parts, next)
	}
	last := &parts[len(parts)-1]
	if last.tail != nil && next.head != nil && last.tail.Start() == next.head.Start() {
		var merged telem.Group
		last.series, next.series, merged = last.series.AbsorbNext(
			next.series,
			*last.tail,
			*next.head,
		)
		if next.series.Len() == 0 {
			if last.tail = next.tail; next.tail != nil {
				last.tail = &merged
			}
			return parts
		}
	}
	if next.series.Alignment == last.series.AlignmentBounds().Upper {
		last.series.Data = append(last.series.Data, next.series.Data...)
		last.tail = next.tail
		return parts
	}
	return append(parts, next)
}

// points returns the alignment and the data of each of parts.
func points(parts []reducedPart) map[telem.Alignment][]byte {
	GinkgoHelper()
	out := make(map[telem.Alignment][]byte, len(parts))
	for _, p := range parts {
		Expect(out).ToNot(HaveKey(p.series.Alignment))
		out[p.series.Alignment] = p.series.Data
	}
	return out
}

var _ = Describe("Series.ReduceCutAt", func() {
	// reduceAt reduces values, which have the alignments of numbers, in chunks.
	reduceAt := func(
		values []int64,
		numbers []telem.Alignment,
		agg telem.Aggregation,
		size, shift uint32,
		chunk int,
	) (parts []reducedPart) {
		for from := 0; from < len(values); from += chunk {
			end := min(from+chunk, len(values))
			var at telem.Alignments
			for _, a := range numbers[from:end] {
				at = at.Append(telem.AlignmentStretch{First: a, Count: 1})
			}
			for rest := values[from:end]; len(rest) > 0; {
				series, count, head, tail := telem.NewSeries(rest).
					ReduceCutAt(agg, size, shift, at)
				parts = absorb(
					parts,
					reducedPart{series: series, head: head, tail: tail},
				)
				_, at = at.Take(count)
				rest = rest[count:]
			}
		}
		return parts
	}

	DescribeTable("Should give the points of a series for each sample",
		func(agg telem.Aggregation) {
			r := rand.New(rand.NewPCG(1, 2))
			for range 500 {
				var (
					size    = uint32(2 * (1 + r.IntN(6)))
					shift   = uint32(r.IntN(int(size)))
					step    = 1 + r.IntN(4)
					domain  = uint32(1)
					number  = shift + uint32(r.IntN(20))
					values  = make([]int64, 1+r.IntN(80))
					numbers = make([]telem.Alignment, len(values))
				)
				for k := range values {
					values[k] = int64(r.IntN(50) - 25)
					numbers[k] = telem.NewAlignment(domain, number)
					switch number += uint32(step); r.IntN(12) {
					case 0:
						step = 1 + r.IntN(4)
					case 1:
						number += uint32(r.IntN(30))
					case 2:
						domain, number = domain+1, shift+uint32(r.IntN(20))
					}
				}
				var want []reducedPart
				for k, v := range values {
					s := telem.NewSeriesV(v)
					s.Alignment = numbers[k] - telem.Alignment(shift)
					series, head, tail := s.ReduceCut(agg, size)
					want = absorb(
						want,
						reducedPart{series: series, head: head, tail: tail},
					)
				}
				for k := range want {
					want[k].series.Alignment += telem.Alignment(shift)
				}
				for _, chunk := range []int{1, 3, 7, 100} {
					got := reduceAt(values, numbers, agg, size, shift, chunk)
					Expect(points(got)).To(Equal(points(want)))
				}
			}
		},
		Entry("the smallest and the largest", telem.AggregationMinMax),
		Entry("the average", telem.AggregationAverage),
		Entry("the first", telem.AggregationDecimate),
	)

	It("Should give the groups of samples with holes as one series", func() {
		s := telem.NewSeriesV[int32](5, 1, 7, 3, 9, 2)
		s.Clock = 4
		reduced, count, head, tail := s.ReduceCutAt(
			telem.AggregationMinMax,
			4,
			1,
			telem.Alignments{{First: 5, Step: 2, Count: 6}},
		)
		Expect(count).To(Equal(6))
		Expect(head).To(BeNil())
		Expect(tail).ToNot(BeNil())
		Expect(tail.Start()).To(Equal(telem.Alignment(13)))
		Expect(tail.Len()).To(BeEquivalentTo(2))
		Expect(reduced.Alignment).To(Equal(telem.Alignment(5)))
		Expect(reduced.AlignmentMultiple).To(Equal(uint32(2)))
		Expect(reduced.Clock).To(Equal(uint32(4)))
		Expect(reduced.Unmarshal[int32]()).To(Equal([]int32{5, 1, 7, 3, 9, 2}))
	})

	DescribeTable("Should stop before",
		func(want int, start telem.Alignment, at telem.Alignments) {
			s := telem.NewSeriesV[int32](1, 2, 3, 4)
			_, count, _, tail := s.ReduceCutAt(telem.AggregationAverage, 4, 0, at)
			Expect(count).To(Equal(want))
			Expect(tail).ToNot(BeNil())
			Expect(tail.Start()).To(Equal(start))
			Expect(tail.Len()).To(BeEquivalentTo(want))
		},
		Entry("a group with no sample", 2, telem.NewAlignment(0, 4), telem.Alignments{
			{First: 4, Step: 1, Count: 2},
			{First: 12, Step: 1, Count: 2},
		}),
		Entry("an alignment that falls", 3, telem.NewAlignment(0, 4), telem.Alignments{
			{First: 4, Step: 1, Count: 3},
			{First: 5, Count: 1},
		}),
		Entry("another domain", 1, telem.NewAlignment(1, 4), telem.Alignments{
			{First: telem.NewAlignment(1, 4), Count: 1},
			{First: telem.NewAlignment(2, 5), Step: 1, Count: 3},
		}),
	)

	DescribeTable("Should panic for",
		func(s telem.Series, size uint32, message string) {
			Expect(func() {
				s.ReduceCutAt(
					telem.AggregationAverage,
					size,
					0,
					telem.Alignments{{Step: 1, Count: 1}},
				)
			}).To(PanicWith(ContainSubstring(message)))
		},
		Entry("no samples", telem.Series{DataType: telem.Int32T}, uint32(4),
			"needs samples"),
		Entry("groups of one sample", telem.NewSeriesV[int32](1), uint32(1),
			"groups of 2 or more"),
		Entry("a reduced series", telem.Series{
			DataType:          telem.Int32T,
			Data:              make([]byte, 4),
			AlignmentMultiple: 2,
		}, uint32(4), "already reduced"),
		Entry("text", telem.NewSeriesV("a"), uint32(4), "no reduction for data type"),
	)
})
