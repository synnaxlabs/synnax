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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// backward numbers four domains from the last one, so their alignments do not rise in
// time order.
func backward(i uint32) uint32 { return 3 - i }

// fallingSource returns an index of four domains, of which number gives the domain
// index of each alignment. The stamps of domain 1 fall to one below its start and to
// one past its end. Domains 0 and 1 continue each other, and so do domains 2 and 3.
func fallingSource(number func(i uint32) uint32) *Source {
	src := &Source{}
	add := func(start, end telem.TimeStamp, secs ...telem.TimeStamp) {
		src.Ranges = append(src.Ranges, Range{
			TimeRange: (start * telem.SecondTS).Range(end * telem.SecondTS),
			First:     secs[0] * telem.SecondTS,
			Alignment: telem.NewAlignment(number(uint32(len(src.Ranges))), 0),
			Samples:   int64(len(secs)),
			Data:      telem.NewSeriesSecondsTSV(secs...).Data,
		})
	}
	add(1, 10, 1, 2, 4, 8)
	add(10, 20, 10, 3, 35, 12, 19)
	add(30, 33, 30, 31, 32)
	add(33, 40, 33, 36, 39)
	return src
}

var _ = Describe("Sample", func() {
	var (
		src *Source
		idx *index.Domain
		// direct is a nil Cache, which passes each lookup to the index.
		direct *index.Cache
		sample = func(domainIndex, n uint32, near telem.TimeStamp) index.Sample {
			return index.Sample{
				Alignment: telem.NewAlignment(domainIndex, n),
				Near:      near * telem.SecondTS,
			}
		}
	)
	BeforeEach(func() {
		src = fallingSource(func(i uint32) uint32 { return i })
		idx = &index.Domain{DB: src}
		src.Reset()
	})
	reads := func() int {
		n := src.Reads
		src.Reset()
		return n
	}

	DescribeTable("StampOf",
		func(ctx SpecContext, s index.Sample, want telem.TimeStamp) {
			Expect(direct.StampOf(ctx, idx, s)).To(Equal(want * telem.SecondTS))
			Expect(reads()).To(Equal(1))
			other := &index.Domain{DB: fallingSource(backward)}
			s.Alignment = telem.NewAlignment(
				3-s.Alignment.DomainIndex(),
				s.Alignment.SampleIndex(),
			)
			Expect(direct.StampOf(ctx, other, s)).To(Equal(want * telem.SecondTS))
		},
		Entry("Should read the first sample of a domain",
			sample(0, 0, 1), telem.TimeStamp(1)),
		Entry("Should read a sample inside a domain",
			sample(0, 2, 4), telem.TimeStamp(4)),
		Entry("Should read a sample that shares no domain with its stamp, after it",
			sample(1, 1, 3), telem.TimeStamp(3)),
		Entry("Should read a sample that shares no domain with its stamp, before it",
			sample(1, 2, 35), telem.TimeStamp(35)),
		Entry("Should look from a stamp before every domain",
			sample(2, 1, 0), telem.TimeStamp(31)),
		Entry("Should look from a stamp after every domain",
			sample(1, 4, 100), telem.TimeStamp(19)),
	)

	DescribeTable("CountTo",
		func(ctx SpecContext, s index.Sample, end telem.TimeStamp, want int64) {
			Expect(direct.CountTo(ctx, idx, s, end*telem.SecondTS)).To(Equal(want))
		},
		Entry("Should count to a sample of the same domain",
			sample(0, 1, 2), telem.TimeStamp(8), int64(2)),
		Entry("Should count to the first sample after a stamp that no sample has",
			sample(0, 0, 1), telem.TimeStamp(5), int64(3)),
		Entry("Should count to a sample of a domain that continues",
			sample(2, 1, 31), telem.TimeStamp(36), int64(3)),
		Entry("Should count no sample to one at or before the start",
			sample(0, 2, 4), telem.TimeStamp(2), int64(0)),
		Entry("Should count to the end of the domains that continue",
			sample(2, 0, 30), telem.TimeStamp(100), int64(6)),
		Entry("Should search the last domain that continues for a later end",
			sample(1, 0, 10), telem.TimeStamp(32), int64(2)),
		Entry("Should count from a sample that shares no domain with its stamp",
			sample(1, 1, 3), telem.TimeStamp(19), int64(1)),
	)

	It("Should search for the end alone", func(ctx SpecContext) {
		// A search of the four samples of domain 0 reads at most three stamps.
		Expect(direct.CountTo(ctx, idx, sample(0, 1, 2), 8*telem.SecondTS)).
			To(Equal(int64(2)))
		Expect(reads()).To(BeNumerically("<=", 3))
	})

	Describe("AppendSegmentsFrom", func() {
		var (
			second = (10 * telem.SecondTS).Range(20 * telem.SecondTS)
			third  = (30 * telem.SecondTS).Range(33 * telem.SecondTS)
			fourth = (33 * telem.SecondTS).Range(40 * telem.SecondTS)
		)
		DescribeTable("Should split the samples at every domain with no read",
			func(
				ctx SpecContext,
				s index.Sample,
				n int64,
				want []index.Segment,
			) {
				Expect(direct.AppendSegmentsFrom(ctx, idx, nil, s, n)).To(Equal(want))
				Expect(reads()).To(BeZero())
			},
			Entry("in one domain", sample(1, 1, 3), int64(3), []index.Segment{
				{TimeRange: second, Alignment: telem.NewAlignment(1, 1), Len: 3},
			}),
			Entry("over two domains", sample(2, 1, 31), int64(4), []index.Segment{
				{TimeRange: third, Alignment: telem.NewAlignment(2, 1), Len: 2},
				{TimeRange: fourth, Alignment: telem.NewAlignment(3, 0), Len: 2},
			}),
			Entry("for no samples", sample(0, 0, 1), int64(0), []index.Segment(nil)),
		)
		It("Should append to the given segments", func(ctx SpecContext) {
			first := index.Segment{Len: 7}
			Expect(direct.AppendSegmentsFrom(
				ctx,
				idx,
				[]index.Segment{first},
				sample(3, 2, 39),
				1,
			)).To(Equal([]index.Segment{
				first,
				{TimeRange: fourth, Alignment: telem.NewAlignment(3, 2), Len: 1},
			}))
		})
		It("Should fail when the samples pass the domains that continue",
			func(ctx SpecContext) {
				Expect(direct.AppendSegmentsFrom(ctx, idx, nil, sample(1, 0, 10), 6)).
					Error().To(SatisfyAll(
					MatchError(index.ErrDiscontinuous),
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"failed to resolve position 6 in continuous index of length 5",
					)),
				))
			},
		)
	})

	DescribeTable("Should fail when no domain holds the sample",
		func(ctx SpecContext, s index.Sample) {
			missing := SatisfyAll(
				MatchError(index.ErrDiscontinuous),
				MatchError(ContainSubstring("no domain of the index holds the sample")),
			)
			Expect(direct.StampOf(ctx, idx, s)).Error().To(missing)
			Expect(direct.CountTo(ctx, idx, s, 8*telem.SecondTS)).Error().To(missing)
			Expect(direct.AppendSegmentsFrom(ctx, idx, nil, s, 1)).Error().To(missing)
		},
		Entry("in an index with no such domain", sample(9, 0, 1)),
		Entry("past the last sample of its domain", sample(0, 4, 8)),
	)

	It("Should fail on an index with no domain", func(ctx SpecContext) {
		empty := &index.Domain{DB: &Source{}}
		Expect(direct.StampOf(ctx, empty, sample(0, 0, 1))).
			Error().To(MatchError(index.ErrDiscontinuous))
	})

	It("Should name the sample after another", func() {
		Expect(sample(1, 2, 12).Add(3)).To(Equal(sample(1, 5, 12)))
	})

	Describe("Cache", func() {
		var (
			source *Source
			cache  *index.Cache
			// near differs from the stamp of the sample, and changes no result.
			near = sample(3, 1, 4)
			s    = sample(3, 1, 2)
		)
		BeforeEach(func() {
			source = fallingSource(backward)
			idx = &index.Domain{DB: source}
			cache = index.NewCache()
		})
		DescribeTable("Should look up each sample once",
			func(
				ctx SpecContext,
				lookup func(
					SpecContext,
					*index.Cache,
					index.Sample,
				) (any, error),
			) {
				want := MustSucceed(lookup(ctx, nil, s))
				Expect(source.Cursors).To(Equal(1))
				Expect(lookup(ctx, nil, s)).To(Equal(want))
				Expect(source.Cursors).To(Equal(2))
				Expect(lookup(ctx, cache, s)).To(Equal(want))
				Expect(source.Cursors).To(Equal(3))
				Expect(lookup(ctx, cache, near)).To(Equal(want))
				Expect(source.Cursors).To(Equal(3))
				Expect(lookup(ctx, cache, s.Add(1))).ToNot(Equal(want))
				Expect(source.Cursors).To(Equal(4))
				cache.Reset()
				Expect(lookup(ctx, cache, s)).To(Equal(want))
				Expect(source.Cursors).To(Equal(5))
				for range 2 {
					Expect(lookup(ctx, cache, sample(9, 0, 1))).
						Error().To(MatchError(index.ErrDiscontinuous))
				}
				Expect(source.Cursors).To(Equal(7))
			},
			Entry("StampOf", func(
				ctx SpecContext,
				c *index.Cache,
				s index.Sample,
			) (any, error) {
				return c.StampOf(ctx, idx, s)
			}),
			Entry("CountTo", func(
				ctx SpecContext,
				c *index.Cache,
				s index.Sample,
			) (any, error) {
				return c.CountTo(ctx, idx, s, 8*telem.SecondTS)
			}),
			Entry("AppendSegmentsFrom", func(
				ctx SpecContext,
				c *index.Cache,
				s index.Sample,
			) (any, error) {
				return c.AppendSegmentsFrom(ctx, idx, nil, s, 2)
			}),
		)
		It("Should count each time range once until a Reset", func(ctx SpecContext) {
			tr := (31 * telem.SecondTS).Range(36 * telem.SecondTS)
			var direct *index.Cache
			want := MustSucceed(direct.Distance(ctx, idx, tr))
			Expect(want.Approximation).To(Equal(index.Between[int64](3, 3)))
			Expect(source.Cursors).To(Equal(1))
			Expect(direct.Distance(ctx, idx, tr)).To(Equal(want))
			Expect(source.Cursors).To(Equal(2))
			for range 2 {
				Expect(cache.Distance(ctx, idx, tr)).To(Equal(want))
				Expect(source.Cursors).To(Equal(3))
			}
			longer := (31 * telem.SecondTS).Range(39 * telem.SecondTS)
			Expect(cache.Distance(ctx, idx, longer)).ToNot(Equal(want))
			Expect(source.Cursors).To(Equal(4))
			cache.Reset()
			Expect(cache.Distance(ctx, idx, tr)).To(Equal(want))
			Expect(source.Cursors).To(Equal(5))
			past := (50 * telem.SecondTS).Range(60 * telem.SecondTS)
			for range 2 {
				Expect(cache.Distance(ctx, idx, past)).
					Error().To(MatchError(index.ErrDiscontinuous))
			}
			Expect(source.Cursors).To(Equal(7))
		})
		It("Should append cached segments after the given ones",
			func(ctx SpecContext) {
				want := MustSucceed(cache.AppendSegmentsFrom(ctx, idx, nil, s, 2))
				first := index.Segment{Len: 7}
				Expect(cache.AppendSegmentsFrom(
					ctx,
					idx,
					[]index.Segment{first},
					s,
					2,
				)).To(Equal(append([]index.Segment{first}, want...)))
			},
		)
	})
})
