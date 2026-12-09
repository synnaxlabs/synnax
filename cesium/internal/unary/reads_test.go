// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary_test

import (
	"context"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// locatedSource opens the ranges of db at one location, as the pointer log layout
// gives a range that grows, and records the readers that their cursors open.
type locatedSource struct {
	db *domain.DB
	// opens counts the readers opened, and lowest is the lowest offset they read.
	opens  int
	lowest int64
}

var _ domain.Source = (*locatedSource)(nil)

func (s *locatedSource) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	return domain.NewCursor(
		&locatedRanges{Iterator: s.db.OpenIterator(cfg), src: s},
		cfg.Bounds,
	)
}

type locatedRanges struct {
	*domain.Iterator
	src *locatedSource
}

func (*locatedRanges) Location() (domain.Location, bool) {
	return domain.Location{Segment: 1}, true
}

func (r *locatedRanges) OpenReader(ctx context.Context) (domain.RangeReader, error) {
	rd, err := r.Iterator.OpenReader(ctx)
	if err != nil {
		return nil, err
	}
	r.src.opens++
	return &locatedReader{RangeReader: rd, src: r.src}, nil
}

type locatedReader struct {
	domain.RangeReader
	src *locatedSource
}

func (r *locatedReader) ReadAt(p []byte, off int64) (int, error) {
	r.src.lowest = min(r.src.lowest, off)
	return r.RangeReader.ReadAt(p, off)
}

var _ = Describe("Reads", func() {
	var (
		idxDB *domain.DB
		idx   = channel.Channel{
			Key:      1,
			DataType: telem.TimestampT,
			IsIndex:  true,
			Index:    1,
		}
		stamps = (10 * telem.SecondTS).Range(12*telem.SecondTS + 1)
	)
	BeforeEach(func(ctx SpecContext) {
		idxDB = MustOpen(domain.Open(domain.Config{
			FS:              fs.NewMem(),
			Instrumentation: PanicLogger(),
		}))
		Expect(WriteDomain(
			ctx,
			idxDB,
			stamps,
			telem.NewSeriesSecondsTSV(10, 11, 12).Data,
		)).To(Succeed())
	})

	Describe("OpenIterator", func() {
		var (
			dataDB *domain.DB
			data   = channel.Channel{Key: 2, DataType: telem.Int64T, Index: 1}
		)
		BeforeEach(func(ctx SpecContext) {
			dataDB = MustOpen(domain.Open(domain.Config{
				FS:              fs.NewMem(),
				Instrumentation: PanicLogger(),
			}))
			Expect(
				WriteDomain(ctx, dataDB, stamps, telem.NewSeriesV[int64](1, 2, 3).Data),
			).To(Succeed())
		})

		It("Should read the samples of a source with the stamps of an index", func(
			ctx SpecContext,
		) {
			reads := unary.NewReads(PanicLogger(), data)
			i := MustSucceed(reads.OpenIterator(
				dataDB,
				&index.Domain{DB: idxDB, Channel: idx},
				unary.IterRange(telem.TimeRangeMax),
			))
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.Next(ctx, 2*telem.Second)).To(BeTrue())
			Expect(i.Value().Count()).To(Equal(1))
			Expect(i.Value().SeriesAt(0)).To(MatchSeriesDataV[int64](1, 2))
			Expect(i.Next(ctx, 2*telem.Second)).To(BeTrue())
			Expect(i.Value().SeriesAt(0)).To(MatchSeriesDataV[int64](3))
			Expect(i.Next(ctx, 2*telem.Second)).To(BeFalse())
			Expect(i.Close()).To(Succeed())
			Expect(dataDB.Holds()).To(BeZero())
		})

		It("Should refuse a config that is not valid", func() {
			reads := unary.NewReads(PanicLogger(), data)
			Expect(reads.OpenIterator(
				dataDB,
				&index.Domain{DB: idxDB, Channel: idx},
				unary.IteratorConfig{AutoChunkSize: -1},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("auto_chunk_size")),
			))
		})
	})

	Describe("Offset tables of located ranges", func() {
		var (
			str             = channel.Channel{Key: 3, DataType: telem.StringT, Index: 1}
			shortDB, longDB *domain.DB
			src             *locatedSource
			reads           *unary.Reads
			readFrom        func(ctx SpecContext, start telem.TimeStamp) telem.Series
			openDB          func(ctx SpecContext, data ...string) *domain.DB
		)
		openDB = func(ctx SpecContext, data ...string) *domain.DB {
			GinkgoHelper()
			db := MustOpen(domain.Open(domain.Config{
				FS:              fs.NewMem(),
				Instrumentation: PanicLogger(),
			}))
			end := 10*telem.SecondTS + telem.TimeStamp(len(data)-1)*telem.SecondTS + 1
			Expect(WriteDomain(
				ctx,
				db,
				(10 * telem.SecondTS).Range(end),
				telem.NewSeriesV(data...).Data,
			)).To(Succeed())
			return db
		}
		readFrom = func(ctx SpecContext, start telem.TimeStamp) telem.Series {
			GinkgoHelper()
			src.opens, src.lowest = 0, math.MaxInt64
			i := MustSucceed(reads.OpenIterator(
				src,
				&index.Domain{DB: idxDB, Channel: idx},
				unary.IterRange(start.Range(telem.TimeStampMax)),
			))
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
			Expect(i.Value().Count()).To(Equal(1))
			series := i.Value().SeriesAt(0)
			Expect(i.Close()).To(Succeed())
			return series
		}
		BeforeEach(func(ctx SpecContext) {
			shortDB = openDB(ctx, "alpha", "be")
			longDB = openDB(ctx, "alpha", "be", "gamma")
			src = &locatedSource{db: shortDB}
			reads = unary.NewReads(PanicLogger(), str)
		})

		It("Should scan the offsets of a range once for every iterator", func(
			ctx SpecContext,
		) {
			Expect(readFrom(ctx, 11*telem.SecondTS)).To(MatchSeriesDataV("be"))
			Expect(src.opens).To(Equal(2))
			Expect(readFrom(ctx, 11*telem.SecondTS)).To(MatchSeriesDataV("be"))
			Expect(src.opens).To(Equal(1))
		})

		It("Should scan only the new bytes of a range that grew, and read a shorter "+
			"view of the range from the grown table", func(ctx SpecContext) {
			Expect(readFrom(ctx, 11*telem.SecondTS)).To(MatchSeriesDataV("be"))
			src.db = longDB
			Expect(readFrom(ctx, 11*telem.SecondTS)).
				To(MatchSeriesDataV("be", "gamma"))
			Expect(src.opens).To(Equal(2))
			Expect(src.lowest).To(Equal(int64(4 + len("alpha"))))
			src.db = shortDB
			Expect(readFrom(ctx, 11*telem.SecondTS)).To(MatchSeriesDataV("be"))
			Expect(src.opens).To(Equal(1))
		})
	})
})
