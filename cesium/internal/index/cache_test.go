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
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Cache", func() {
	var (
		rec   *Recorder
		db    *domain.DB
		idx   *index.Domain
		cache *index.Cache
		tr    = (2 * telem.SecondTS).Range(7 * telem.SecondTS)
	)
	BeforeEach(func(ctx SpecContext) {
		rec = NewRecorder(MustSucceed(xfs.NewMem().Sub("index")))
		db = MustOpen(domain.Open(domain.Config{
			FS:              rec,
			Instrumentation: PanicLogger(),
		}))
		Expect(testutil.WriteDomain(
			ctx,
			db,
			(1 * telem.SecondTS).Range(9*telem.SecondTS+1),
			telem.NewSeriesSecondsTSV(1, 2, 3, 5, 7, 9).Data,
		)).To(Succeed())
		idx = &index.Domain{DB: db}
		cache = index.NewCache()
		rec.Reset()
	})
	reads := func() int {
		GinkgoHelper()
		n := rec.Count(MatchOp(OpReadAt))
		rec.Reset()
		return n
	}

	Describe("Distance", func() {
		It(
			"Should resolve a repeated lookup without reading the index",
			func(ctx SpecContext) {
				expected := MustSucceed(idx.Distance(ctx, tr, index.MustBeContinuous))
				Expect(reads()).To(BeNumerically(">", 0))
				Expect(
					cache.Distance(ctx, idx, idx.Deletes(), tr, index.MustBeContinuous),
				).
					To(Equal(expected))
				Expect(reads()).To(BeNumerically(">", 0))
				Expect(
					cache.Distance(ctx, idx, idx.Deletes(), tr, index.MustBeContinuous),
				).
					To(Equal(expected))
				Expect(reads()).To(BeZero())
			},
		)
	})

	Describe("Stamp", func() {
		It(
			"Should resolve a repeated lookup without reading the index",
			func(ctx SpecContext) {
				expected := MustSucceed(
					idx.Stamp(ctx, 1*telem.SecondTS, 3, index.AllowDiscontinuous),
				)
				reads()
				Expect(
					cache.Stamp(
						ctx,
						idx,
						idx.Deletes(),
						1*telem.SecondTS,
						3,
						index.AllowDiscontinuous,
					),
				).
					To(Equal(expected))
				Expect(reads()).To(BeNumerically(">", 0))
				Expect(
					cache.Stamp(
						ctx,
						idx,
						idx.Deletes(),
						1*telem.SecondTS,
						3,
						index.AllowDiscontinuous,
					),
				).
					To(Equal(expected))
				Expect(reads()).To(BeZero())
			},
		)
	})

	Describe("AppendSegments", func() {
		It("Should append cached segments after the given ones", func(ctx SpecContext) {
			expected := MustSucceed(
				idx.AppendSegments(ctx, nil, 2*telem.SecondTS, 0, 3),
			)
			reads()
			first := index.Segment{Len: 7}
			Expect(
				cache.AppendSegments(
					ctx,
					idx,
					idx.Deletes(),
					nil,
					2*telem.SecondTS,
					0,
					3,
				),
			).
				To(Equal(expected))
			Expect(reads()).To(BeNumerically(">", 0))
			Expect(cache.AppendSegments(
				ctx,
				idx,
				idx.Deletes(),
				[]index.Segment{first},
				2*telem.SecondTS,
				0,
				3,
			)).To(Equal(append([]index.Segment{first}, expected...)))
			Expect(reads()).To(BeZero())
		})
	})

	// rewrite deletes the stamps of idx and writes the stamps from 1 s to 8 s, 1 s
	// apart, in their place.
	rewrite := func(ctx SpecContext) {
		GinkgoHelper()
		MustSucceed(db.Delete(
			ctx,
			(1 * telem.SecondTS).Range(9*telem.SecondTS+1),
			fixedOffset(0),
			fixedOffset(48),
		))
		Expect(testutil.WriteDomain(
			ctx,
			db,
			(1 * telem.SecondTS).Range(8*telem.SecondTS+1),
			telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8).Data,
		)).To(Succeed())
		rec.Reset()
	}

	DescribeTable(
		"Should return stale with no result, and read nothing, for a lookup at a "+
			"count of deletes that a delete passed",
		func(ctx SpecContext, lookup func(SpecContext, uint64) (any, bool, error)) {
			deletes := idx.Deletes()
			rewrite(ctx)
			result, stale := MustSucceed2(lookup(ctx, deletes))
			Expect(result).To(BeZero())
			Expect(stale).To(BeTrue())
			Expect(reads()).To(BeZero())
		},
		Entry(
			"Distance",
			func(ctx SpecContext, deletes uint64) (any, bool, error) {
				return cache.Distance(ctx, idx, deletes, tr, index.MustBeContinuous)
			},
		),
		Entry(
			"Stamp",
			func(ctx SpecContext, deletes uint64) (any, bool, error) {
				return cache.Stamp(
					ctx,
					idx,
					deletes,
					1*telem.SecondTS,
					3,
					index.AllowDiscontinuous,
				)
			},
		),
		Entry(
			"AppendSegments",
			func(ctx SpecContext, deletes uint64) (any, bool, error) {
				segments, stale, err := cache.AppendSegments(
					ctx,
					idx,
					deletes,
					nil,
					2*telem.SecondTS,
					0,
					3,
				)
				return segments, stale, err
			},
		),
	)

	DescribeTable(
		"Should not serve a result that it holds from an earlier count of deletes",
		func(
			ctx SpecContext,
			lookup func(SpecContext, *index.Cache) (any, bool, error),
		) {
			before, stale := MustSucceed2(lookup(ctx, cache))
			Expect(stale).To(BeFalse())
			rewrite(ctx)
			after, stale := MustSucceed2(lookup(ctx, cache))
			Expect(stale).To(BeFalse())
			Expect(reads()).To(BeNumerically(">", 0))
			Expect(after).ToNot(Equal(before))
			Expect(lookup(ctx, nil)).To(Equal(after))
		},
		Entry(
			"Distance",
			func(ctx SpecContext, c *index.Cache) (any, bool, error) {
				return c.Distance(ctx, idx, idx.Deletes(), tr, index.MustBeContinuous)
			},
		),
		Entry(
			"Stamp",
			func(ctx SpecContext, c *index.Cache) (any, bool, error) {
				return c.Stamp(
					ctx,
					idx,
					idx.Deletes(),
					1*telem.SecondTS,
					3,
					index.AllowDiscontinuous,
				)
			},
		),
		Entry(
			"AppendSegments",
			func(ctx SpecContext, c *index.Cache) (any, bool, error) {
				segments, stale, err := c.AppendSegments(
					ctx,
					idx,
					idx.Deletes(),
					nil,
					2*telem.SecondTS,
					0,
					3,
				)
				return segments, stale, err
			},
		),
	)

	Describe("Reset", func() {
		It("Should read the index again after a reset", func(ctx SpecContext) {
			MustSucceed2(
				cache.Distance(ctx, idx, idx.Deletes(), tr, index.MustBeContinuous),
			)
			reads()
			cache.Reset()
			MustSucceed2(
				cache.Distance(ctx, idx, idx.Deletes(), tr, index.MustBeContinuous),
			)
			Expect(reads()).To(BeNumerically(">", 0))
		})
	})

	// A lookup asserts on all results of one Cache lookup: missing expects it to fail
	// past the data of idx, and found expects a result inside it.
	type lookup struct {
		missing, found func(SpecContext, *index.Cache)
	}
	var (
		missing  = 20 * telem.SecondTS
		found    = 2 * telem.SecondTS
		distance = lookup{
			missing: func(ctx SpecContext, c *index.Cache) {
				GinkgoHelper()
				Expect(c.Distance(
					ctx,
					idx,
					idx.Deletes(),
					missing.Range(missing+telem.SecondTS),
					index.MustBeContinuous,
				)).Error().To(MatchError(index.ErrDiscontinuous))
			},
			found: func(ctx SpecContext, c *index.Cache) {
				GinkgoHelper()
				Expect(c.Distance(
					ctx,
					idx,
					idx.Deletes(),
					found.Range(found+telem.SecondTS),
					index.MustBeContinuous,
				)).To(Equal(index.DistanceApproximation{
					Approximation: index.Exactly[int64](1),
					StartExact:    true,
					EndExact:      true,
				}))
			},
		}
		stamp = lookup{
			missing: func(ctx SpecContext, c *index.Cache) {
				GinkgoHelper()
				Expect(
					c.Stamp(
						ctx,
						idx,
						idx.Deletes(),
						missing,
						1,
						index.MustBeContinuous,
					),
				).
					Error().
					To(MatchError(index.ErrDiscontinuous))
			},
			found: func(ctx SpecContext, c *index.Cache) {
				GinkgoHelper()
				Expect(
					c.Stamp(ctx, idx, idx.Deletes(), found, 1, index.MustBeContinuous),
				).
					To(Equal(index.Exactly(3 * telem.SecondTS)))
			},
		}
		segments = lookup{
			missing: func(ctx SpecContext, c *index.Cache) {
				GinkgoHelper()
				Expect(c.AppendSegments(ctx, idx, idx.Deletes(), nil, missing, 0, 1)).
					Error().To(MatchError(index.ErrDiscontinuous))
			},
			found: func(ctx SpecContext, c *index.Cache) {
				GinkgoHelper()
				Expect(c.AppendSegments(ctx, idx, idx.Deletes(), nil, found, 0, 1)).
					To(Equal([]index.Segment{{
						TimeRange: telem.TimeRange{
							Start: telem.SecondTS,
							End:   9*telem.SecondTS + 1,
						},
						Alignment: 1,
						Len:       1,
					}}))
			},
		}
	)

	DescribeTable(
		"Should not cache an error",
		func(ctx SpecContext, run lookup) {
			for range 2 {
				run.missing(ctx, cache)
			}
		},
		Entry("Distance", distance),
		Entry("Stamp", stamp),
		Entry("AppendSegments", segments),
	)

	DescribeTable(
		"Should read the index on each lookup of a nil Cache",
		func(ctx SpecContext, run lookup) {
			var nilCache *index.Cache
			for range 2 {
				run.found(ctx, nilCache)
				Expect(reads()).To(BeNumerically(">", 0))
			}
		},
		Entry("Distance", distance),
		Entry("Stamp", stamp),
		Entry("AppendSegments", segments),
	)
})
