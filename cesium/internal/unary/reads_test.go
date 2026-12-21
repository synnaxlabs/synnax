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
	"slices"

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

// locatedSource opens the ranges of db at one location, as the pointer log layout gives
// a range that grows, and records the readers that their cursors open.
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

// clockedSource opens the ranges of db, which start at the first sample of clock 1 when
// they start before 15 s, and at the second of clock 3 otherwise.
type clockedSource struct{ db *domain.DB }

var _ domain.Source = clockedSource{}

func (s clockedSource) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	return domain.NewCursor(clockedRanges{Iterator: s.db.OpenIterator(cfg)}, cfg.Bounds)
}

type clockedRanges struct{ *domain.Iterator }

func (r clockedRanges) Clock() uint32 {
	if r.TimeRange().Start < 15*telem.SecondTS {
		return 1
	}
	return 3
}

func (r clockedRanges) Alignment() telem.Alignment {
	if r.Clock() == 1 {
		return telem.NewAlignment(0, 0)
	}
	return telem.NewAlignment(0, 1)
}

// movedSeries is a series that the nth move of an iterator read.
type movedSeries struct {
	n         int
	data      []byte
	clock     uint32
	alignment telem.Alignment
	multiple  uint32
}

// averageOf returns the data of a float64 series that holds avg.
func averageOf(avg float64) []byte { return telem.NewSeriesV(avg).Data }

// clockIndexes gives the index of each clock of a read.
type clockIndexes map[uint32]*index.Domain

var _ unary.Indexes = clockIndexes{}

func (c clockIndexes) Of(clock uint32) *index.Domain { return c[clock] }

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
				unary.IteratorConfig{Bounds: telem.TimeRangeMax},
			))
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.Next(ctx, 2*telem.Second)).To(BeTrue())
			Expect(i.Value().Count()).To(Equal(1))
			Expect(SeriesAt(i.Value(), 0)).To(MatchSeriesDataV[int64](1, 2))
			Expect(i.Next(ctx, 2*telem.Second)).To(BeTrue())
			Expect(SeriesAt(i.Value(), 0)).To(MatchSeriesDataV[int64](3))
			Expect(i.Next(ctx, 2*telem.Second)).To(BeFalse())
			Expect(i.Close()).To(Succeed())
			Expect(dataDB.Holds()).To(BeZero())
		})

		It("Should give each iterator the Reads that opened it", func() {
			reads := unary.NewReads(PanicLogger(), data)
			i := MustSucceed(reads.OpenIterator(
				dataDB,
				&index.Domain{DB: idxDB, Channel: idx},
			))
			Expect(i.Reads()).To(BeIdenticalTo(reads))
			Expect(i.Reads()).ToNot(BeIdenticalTo(unary.NewReads(PanicLogger(), data)))
			Expect(i.Close()).To(Succeed())
		})

		DescribeTable(
			"Should check a config as an open does",
			func(
				cfg unary.IteratorConfig,
				matcher OmegaMatcher,
			) {
				Expect(unary.CheckIteratorConfig(cfg)).To(matcher)
			},
			Entry(
				"that takes the default chunk size",
				unary.IteratorConfig{},
				Succeed(),
			),
			Entry(
				"with a negative chunk size",
				unary.IteratorConfig{AutoChunkSize: -1},
				SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("auto_chunk_size")),
				),
			),
		)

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

	Describe("Ranges that name two clocks", func() {
		var (
			data    = channel.Channel{Key: 2, DataType: telem.Float64T, Index: 1}
			dataDB  *domain.DB
			indexes clockIndexes
			openDB  = func(ctx SpecContext, tr telem.TimeRange, data []byte) *domain.DB {
				GinkgoHelper()
				db := MustOpen(domain.Open(domain.Config{
					FS:              fs.NewMem(),
					Instrumentation: PanicLogger(),
				}))
				Expect(WriteDomain(ctx, db, tr, data)).To(Succeed())
				return db
			}
			open = func(reduction telem.Reduction) *unary.Iterator {
				GinkgoHelper()
				return MustSucceed(unary.NewReads(PanicLogger(), data).OpenIterator(
					clockedSource{db: dataDB},
					indexes[1],
					unary.IteratorConfig{
						Bounds:        (10 * telem.SecondTS).Range(30 * telem.SecondTS),
						AutoChunkSize: 1,
						Reduction:     reduction,
						Index:         indexes,
					},
				))
			}
		)
		BeforeEach(func(ctx SpecContext) {
			indexes = clockIndexes{
				1: {
					DB: openDB(
						ctx,
						(10 * telem.SecondTS).Range(17*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15, 16, 17).Data,
					),
					Channel: channel.Channel{
						Key:      1,
						DataType: telem.TimestampT,
						IsIndex:  true,
						Index:    1,
					},
				},
				3: {
					DB: openDB(
						ctx,
						(20 * telem.SecondTS).Range(29*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(
							20, 21, 22, 23, 24, 25, 26, 27, 28, 29,
						).Data,
					),
					Channel: channel.Channel{
						Key:      3,
						DataType: telem.TimestampT,
						IsIndex:  true,
						Index:    3,
					},
				},
			}
			dataDB = openDB(
				ctx,
				(10 * telem.SecondTS).Range(12*telem.SecondTS+1),
				telem.NewSeriesV[float64](1, 2, 3).Data,
			)
			Expect(WriteDomain(
				ctx,
				dataDB,
				(21 * telem.SecondTS).Range(23*telem.SecondTS+1),
				telem.NewSeriesV[float64](4, 5, 6).Data,
			)).To(Succeed())
		})

		It("Should take the stamps of each range from the index of its clock", func(
			ctx SpecContext,
		) {
			i := open(telem.Reduction{})
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.Next(ctx, 20*telem.Second)).To(BeTrue())
			series := slices.Collect(i.Value().Series())
			Expect(i.Close()).To(Succeed())
			Expect(series).To(HaveLen(2))
			Expect(series[0]).To(MatchSeriesDataV[float64](1, 2, 3))
			Expect(series[0].Clock).To(Equal(uint32(1)))
			Expect(series[0].TimeRange).
				To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
			Expect(series[1]).To(MatchSeriesDataV[float64](4, 5, 6))
			Expect(series[1].Clock).To(Equal(uint32(3)))
			Expect(series[1].TimeRange).
				To(Equal((21 * telem.SecondTS).Range(23*telem.SecondTS + 1)))
		})

		DescribeTable(
			"Should not merge a cut group of one clock with a cut group of "+
				"another that starts at the same alignment",
			func(ctx SpecContext, prev bool, span telem.TimeSpan, want []movedSeries) {
				i := open(telem.Reduction{Variant: telem.LimitReduction{
					PointLimit:  2,
					Aggregation: telem.AggregationAverage,
				}})
				seek, move := i.SeekFirst, i.Next
				if prev {
					seek, move = i.SeekLast, i.Prev
				}
				Expect(seek(ctx)).To(BeTrue())
				var got []movedSeries
				for n := 0; move(ctx, span); n++ {
					for s := range i.Value().Series() {
						got = append(got, movedSeries{
							n, s.Data, s.Clock, s.Alignment, s.AlignmentMultiple,
						})
					}
				}
				Expect(i.Close()).To(Succeed())
				Expect(got).To(Equal(want))
			},
			Entry("forward, in one span", false, 20*telem.Second, []movedSeries{
				{0, averageOf(2), 1, 0, 4}, {0, averageOf(5), 3, 0, 5},
			}),
			Entry("backward, in one span", true, 20*telem.Second, []movedSeries{
				{0, averageOf(2), 1, 0, 4}, {0, averageOf(5), 3, 0, 5},
			}),
			Entry(
				"forward, in chunks of one point",
				false,
				unary.AutoSpan,
				[]movedSeries{
					{0, averageOf(2), 1, 0, 4}, {1, averageOf(5), 3, 0, 5},
				},
			),
			Entry(
				"backward, in chunks of one point",
				true,
				unary.AutoSpan,
				[]movedSeries{
					{0, averageOf(5), 3, 0, 5}, {1, averageOf(2), 1, 0, 4},
				},
			),
		)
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
				unary.IteratorConfig{Bounds: start.Range(telem.TimeStampMax)},
			))
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
			Expect(i.Value().Count()).To(Equal(1))
			series := SeriesAt(i.Value(), 0)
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
