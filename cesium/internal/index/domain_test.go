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
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"unsafe"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Domain", func() {
	It("Should keep a Segment at 32 bytes", func() {
		Expect(unsafe.Sizeof(index.Segment{})).To(Equal(uintptr(32)))
	})

	for fsName, openFS := range FileSystems {
		Describe("FS:"+fsName, Ordered, func() {
			var (
				db  *domain.DB
				idx *index.Domain
				fs  xfs.FS
			)
			BeforeEach(func() {
				fs = openFS()
				db = MustOpen(
					domain.Open(domain.Config{FS: fs, Instrumentation: PanicLogger()}),
				)
				idx = &index.Domain{DB: db}
			})
			// openRolledOver opens a domain DB whose file size holds 3 timestamps, so a
			// commit past it rolls over into an effectively contiguous domain. It holds
			// [10 11 16 17], [18 19 20 22], and [25 26], then [30 32 33] after a gap.
			openRolledOver := func(ctx SpecContext) *domain.DB {
				GinkgoHelper()
				db := MustOpen(domain.Open(domain.Config{
					FS:              MustSucceed(fs.Sub("rolled_over")),
					Instrumentation: PanicLogger(),
					FileSize:        telem.TimestampT.Density().Size(3),
				}))
				w := MustSucceed(
					db.OpenWriter(ctx, domain.WriterConfig{Start: 10 * telem.SecondTS}),
				)
				MustSucceed(w.Write(telem.NewSeriesSecondsTSV(10, 11, 16, 17).Data))
				Expect(
					w.CommitPrefix(ctx, 17*telem.SecondTS+1, w.Len(), nil),
				).To(Succeed())
				MustSucceed(w.Write(telem.NewSeriesSecondsTSV(18, 19, 20, 22).Data))
				Expect(
					w.CommitPrefix(ctx, 22*telem.SecondTS+1, w.Len(), nil),
				).To(Succeed())
				MustSucceed(w.Write(telem.NewSeriesSecondsTSV(25, 26).Data))
				Expect(
					w.CommitPrefix(ctx, 26*telem.SecondTS+1, w.Len(), nil),
				).To(Succeed())
				Expect(w.Close()).To(Succeed())
				Expect(testutil.WriteDomain(
					ctx,
					db,
					(30 * telem.SecondTS).Range(33*telem.SecondTS+1),
					telem.NewSeriesSecondsTSV(30, 32, 33).Data,
				)).To(Succeed())
				return db
			}

			Describe("Distance", func() {
				Context("Continuous", func() {
					BeforeEach(func(ctx SpecContext) {
						Expect(testutil.WriteDomain(
							ctx,
							db,
							(1 * telem.SecondTS).Range(20*telem.SecondTS+1),
							telem.NewSeriesSecondsTSV(
								1,
								2,
								3,
								5,
								7,
								9,
								15,
								19,
								20,
							).Data,
						)).To(Succeed())
					})
					DescribeTable(
						"Continuous",
						func(ctx SpecContext,
							tr telem.TimeRange,
							expected index.Approximation[int64],
							expectedErr error,
						) {
							actual, err := idx.Distance(ctx, tr /*continuous*/, true)
							if expectedErr != nil {
								Expect(err).To(MatchError(expectedErr))
							} else {
								Expect(err).ToNot(HaveOccurred())
							}
							Expect(actual.Approximation).To(Equal(expected))
						},
						Entry("Zero zero",
							telem.TimeRangeZero,
							index.Exactly[int64](0),
							index.ErrDiscontinuous,
						),
						Entry("Empty range - exact stamp",
							(1*telem.SecondTS).SpanRange(0),
							index.Exactly[int64](0),
							nil,
						),
						Entry("Empty range - inexact stamp",
							(4*telem.SecondTS).SpanRange(0),
							index.Exactly[int64](0),
							nil,
						),
						Entry("Both in range - exact start, exact end",
							(2*telem.SecondTS).SpanRange(3*telem.Second),
							index.Exactly[int64](2),
							nil,
						),
						Entry("Both in range - exact start, inexact end",
							(2*telem.SecondTS).SpanRange(4*telem.Second),
							index.Between[int64](2, 3),
							nil,
						),
						Entry("Both in range - inexact start, exact end",
							(4*telem.SecondTS).SpanRange(3*telem.Second),
							index.Between[int64](1, 2),
							nil,
						),
						Entry("Both in range - inexact start, inexact end",
							(4*telem.SecondTS).SpanRange(4*telem.Second),
							index.Between[int64](1, 3),
							nil,
						),
						Entry("Start at range start - exact end",
							(1*telem.SecondTS).SpanRange(1*telem.Second),
							index.Exactly[int64](1),
							nil,
						),
						Entry("Start exactly range end - end after range end",
							(20*telem.SecondTS).SpanRange(1*telem.Second),
							index.Exactly[int64](0),
							index.ErrDiscontinuous,
						),
						Entry("Start just beyond range end - end after range end",
							(20*telem.SecondTS+1).SpanRange(1*telem.Second),
							index.Exactly[int64](0),
							index.ErrDiscontinuous,
						),
						Entry("Start just before range end - end after range end",
							(20*telem.SecondTS-1).SpanRange(1*telem.Second),
							index.Exactly[int64](0),
							index.ErrDiscontinuous,
						),
						Entry("Start just before range end - end at range end",
							(20*telem.SecondTS-1).SpanRange(1),
							index.Between[int64](0, 1),
							nil,
						),
						Entry("Start exactly at range start - end exactly at range end",
							(1*telem.SecondTS).SpanRange(19*telem.Second),
							index.Exactly[int64](8),
							nil,
						),
						Entry(
							"Start just before range start - end just after range end",
							(1*telem.SecondTS-1).Range(20*telem.SecondTS+1),
							index.Exactly[int64](0),
							index.ErrDiscontinuous,
						),
					)
				})

				Context("Discontinuous", func() {
					BeforeEach(func(ctx SpecContext) {
						Expect(testutil.WriteDomain(
							ctx,
							db,
							(1 * telem.SecondTS).Range(20*telem.SecondTS+1),
							telem.NewSeriesSecondsTSV(
								1,
								2,
								3,
								5,
								7,
								9,
								15,
								19,
								20,
							).Data,
						)).To(Succeed())
						Expect(testutil.WriteDomain(
							ctx,
							db,
							(25 * telem.SecondTS).Range(30*telem.SecondTS+1),
							telem.NewSeriesSecondsTSV(25, 26, 28, 30).Data,
						)).To(Succeed())
						Expect(testutil.WriteDomain(
							ctx,
							db,
							(40 * telem.SecondTS).Range(43*telem.SecondTS+1),
							telem.NewSeriesSecondsTSV(40, 42, 43).Data,
						)).To(Succeed())
					})
					DescribeTable(
						"Discontinuous",
						func(ctx SpecContext,
							tr telem.TimeRange,
							expected index.Approximation[int64],
							err error,
						) {
							actual, e := idx.Distance(ctx, tr, false)
							if err == nil {
								Expect(actual.Approximation).To(Equal(expected))
							} else {
								Expect(e).To(MatchError(err))
							}
						},
						Entry("Zero zero",
							telem.TimeRangeZero,
							index.Exactly[int64](0),
							index.ErrDiscontinuous,
						),
						Entry("Exact, start and end equal",
							(27*telem.SecondTS).SpanRange(0),
							index.Exactly[int64](0),
							nil,
						),
						Entry("Exact, start in domain, end not in domain",
							(15*telem.SecondTS).Range(22*telem.SecondTS),
							index.Exactly[int64](3),
							nil,
						),
						Entry("Inexact, start in domain, end not in domain",
							(14*telem.SecondTS).Range(22*telem.SecondTS),
							index.Between[int64](3, 4),
							nil,
						),
						Entry(
							"Exact, start in domain, end not in domain (after a domain)",
							(15*telem.SecondTS).Range(35*telem.SecondTS),
							index.Exactly[int64](7),
							nil,
						),
						Entry(
							"Inexact, start in domain end not in domain (after a domain)",
							(14*telem.SecondTS).Range(35*telem.SecondTS),
							index.Between[int64](7, 8),
							nil,
						),
						Entry("Exact, start in domain, end in domain",
							(15*telem.SecondTS).Range(42*telem.SecondTS),
							index.Exactly[int64](8),
							nil,
						),
						Entry(
							"End inexact, start in domain, end in domain",
							(15*telem.SecondTS).Range(
								42*telem.SecondTS+500*telem.MillisecondTS,
							),
							index.Between[int64](8, 9),
							nil,
						),
						Entry("Start inexact, start in domain, end in domain",
							(14*telem.SecondTS).Range(42*telem.SecondTS),
							index.Between[int64](8, 9),
							nil,
						),
						Entry(
							"Both inexact, start in domain, end in domain",
							(14*telem.SecondTS).Range(
								42*telem.SecondTS+500*telem.MillisecondTS,
							),
							index.Between[int64](8, 10),
							nil,
						),
						Entry("End exact, start not in domain, end in first domain",
							(-1*telem.SecondTS).Range(5*telem.SecondTS),
							index.Between[int64](3, 4),
							nil,
						),
						Entry("End inexact, start not in domain, end in first domain",
							(-1*telem.SecondTS).Range(6*telem.SecondTS),
							index.Between[int64](3, 5),
							nil,
						),
						Entry("End exact, start not in domain, end not in first domain",
							(-1*telem.SecondTS).Range(26*telem.SecondTS),
							index.Between[int64](10, 11),
							nil,
						),
						Entry(
							"End inexact, start not in domain, end not in first domain",
							(-1*telem.SecondTS).Range(27*telem.SecondTS),
							index.Between[int64](10, 12),
							nil,
						),
						Entry(
							"Exact, start in domain, end at the end of a later domain",
							(15*telem.SecondTS).Range(30*telem.SecondTS+1),
							index.Between[int64](6, 7),
							nil,
						),
					)
				})

				Context("Quasi Continuous (Many Continuous Domains)", func() {
					var idx2 *index.Domain
					BeforeEach(func(ctx SpecContext) {
						idx2 = &index.Domain{DB: openRolledOver(ctx)}
					})
					DescribeTable("effectively continuous", func(ctx SpecContext,
						tr telem.TimeRange,
						expected index.Approximation[int64],
						err error,
					) {
						actual, e := idx2.Distance(ctx, tr, true)
						if err == nil {
							Expect(e).ToNot(HaveOccurred())
							Expect(actual.Approximation).To(Equal(expected))
						} else {
							Expect(e).To(MatchError(err))
						}
					},
						Entry("exact exact",
							(19*telem.SecondTS).Range(22*telem.SecondTS),
							index.Exactly[int64](2),
							nil,
						),
						Entry("exact exact - between effectively continuous domains",
							(16*telem.SecondTS).Range(26*telem.SecondTS),
							index.Exactly[int64](7),
							nil,
						),
						Entry("exact exact - out of domain",
							(16*telem.SecondTS).Range(32*telem.SecondTS),
							index.Exactly[int64](0),
							index.ErrDiscontinuous,
						),
						Entry("end at the end of a later domain",
							(16*telem.SecondTS).Range(22*telem.SecondTS+1),
							index.Between[int64](5, 6),
							nil,
						),
						Entry("end at the end of the effective domain",
							(16*telem.SecondTS).Range(26*telem.SecondTS+1),
							index.Between[int64](7, 8),
							nil,
						),
						Entry(
							"inexact",
							(12*telem.SecondTS).Range(
								25*telem.SecondTS+500*telem.MillisecondTS,
							),
							index.Between[int64](6, 8),
							nil,
						),
					)
				})
			})

			Describe("EndAfter", func() {
				BeforeEach(func(ctx SpecContext) {
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(1 * telem.SecondTS).Range(5*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(1, 2, 3, 5).Data,
					)).To(Succeed())
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(10 * telem.SecondTS).Range(12*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(10, 11, 12).Data,
					)).To(Succeed())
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
					BeforeEach(func(ctx SpecContext) {
						Expect(testutil.WriteDomain(
							ctx,
							db,
							(19 * telem.SecondTS).Range(21*telem.SecondTS+1),
							telem.NewSeriesSecondsTSV(19, 20, 20, 20, 21).Data,
						)).To(Succeed())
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

			Describe("AppendSegments", func() {
				var rolledOver *index.Domain
				BeforeEach(func(ctx SpecContext) {
					rolledOver = &index.Domain{DB: openRolledOver(ctx)}
				})
				var (
					first  = (10 * telem.SecondTS).Range(17*telem.SecondTS + 1)
					second = (17*telem.SecondTS + 1).Range(22*telem.SecondTS + 1)
					third  = (22*telem.SecondTS + 1).Range(26*telem.SecondTS + 1)
				)
				DescribeTable(
					"Splitting a run",
					func(
						ctx SpecContext,
						ts telem.TimeStamp,
						start, end int64,
						expected []index.Segment,
					) {
						Expect(
							rolledOver.AppendSegments(ctx, nil, ts, start, end),
						).To(Equal(expected))
					},
					Entry("Should return one segment for samples inside a domain",
						10*telem.SecondTS, int64(0), int64(4),
						[]index.Segment{
							{
								TimeRange: first,
								Alignment: telem.NewAlignment(0, 0),
								Len:       4,
							},
						},
					),
					Entry("Should split samples at every domain boundary",
						10*telem.SecondTS, int64(0), int64(10),
						[]index.Segment{
							{
								TimeRange: first,
								Alignment: telem.NewAlignment(0, 0),
								Len:       4,
							},
							{
								TimeRange: second,
								Alignment: telem.NewAlignment(1, 0),
								Len:       4,
							},
							{
								TimeRange: third,
								Alignment: telem.NewAlignment(2, 0),
								Len:       2,
							},
						},
					),
					Entry("Should start a run partway through a domain",
						16*telem.SecondTS, int64(0), int64(3),
						[]index.Segment{
							{
								TimeRange: first,
								Alignment: telem.NewAlignment(0, 2),
								Len:       2,
							},
							{
								TimeRange: second,
								Alignment: telem.NewAlignment(1, 0),
								Len:       1,
							},
						},
					),
					Entry(
						"Should start a run at the first sample after an inexact stamp",
						12*telem.SecondTS,
						int64(0),
						int64(1),
						[]index.Segment{
							{
								TimeRange: first,
								Alignment: telem.NewAlignment(0, 2),
								Len:       1,
							},
						},
					),
					Entry("Should start a run at a domain that begins at the stamp",
						17*telem.SecondTS+1, int64(0), int64(2),
						[]index.Segment{
							{
								TimeRange: second,
								Alignment: telem.NewAlignment(1, 0),
								Len:       2,
							},
						},
					),
					Entry("Should skip to the samples of a later domain",
						10*telem.SecondTS, int64(5), int64(7),
						[]index.Segment{
							{
								TimeRange: second,
								Alignment: telem.NewAlignment(1, 1),
								Len:       2,
							},
						},
					),
					Entry("Should split samples that straddle a boundary",
						10*telem.SecondTS, int64(3), int64(5),
						[]index.Segment{
							{
								TimeRange: first,
								Alignment: telem.NewAlignment(0, 3),
								Len:       1,
							},
							{
								TimeRange: second,
								Alignment: telem.NewAlignment(1, 0),
								Len:       1,
							},
						},
					),
					Entry("Should return no segments for an empty range",
						10*telem.SecondTS, int64(3), int64(3),
						[]index.Segment(nil),
					),
				)
				It("Should append to the given segments", func(ctx SpecContext) {
					dst := []index.Segment{{Len: 7}}
					Expect(
						rolledOver.AppendSegments(ctx, dst, 26*telem.SecondTS, 0, 1),
					).To(Equal(
						[]index.Segment{
							{Len: 7},
							{
								TimeRange: third,
								Alignment: telem.NewAlignment(2, 1),
								Len:       1,
							},
						},
					))
				})
				DescribeTable(
					"Discontinuous runs",
					func(ctx SpecContext, ts telem.TimeStamp, end int64, msg string) {
						Expect(
							rolledOver.AppendSegments(ctx, nil, ts, 0, end),
						).Error().To(SatisfyAll(
							MatchError(index.ErrDiscontinuous),
							MatchError(ContainSubstring(msg)),
						))
					},
					Entry(
						"Should fail when the run passes the effective domain",
						10*telem.SecondTS,
						int64(11),
						"position 11 in continuous index of length 10",
					),
					Entry(
						"Should fail when no domain holds the stamp",
						40*telem.SecondTS,
						int64(1),
						"does not exist in the index",
					),
				)
			})

			Describe("Coverage", func() {
				var rolledOver *index.Domain
				BeforeEach(func(ctx SpecContext) {
					rolledOver = &index.Domain{DB: openRolledOver(ctx)}
				})
				DescribeTable(
					"Counting the samples of a run",
					func(
						ctx SpecContext,
						tr telem.TimeRange,
						expectedEnd telem.TimeStamp,
						expectedCount int64,
					) {
						end, count := MustSucceed2(rolledOver.Coverage(ctx, tr))
						Expect(end).To(Equal(expectedEnd))
						Expect(count).To(Equal(expectedCount))
					},
					Entry("Should count a run from the start of a domain",
						(10*telem.SecondTS).Range(40*telem.SecondTS),
						26*telem.SecondTS+1, int64(10),
					),
					Entry("Should count a run from partway through a domain",
						(16*telem.SecondTS).Range(40*telem.SecondTS),
						26*telem.SecondTS+1, int64(8),
					),
					Entry("Should count from the first sample after an inexact stamp",
						(12*telem.SecondTS).Range(40*telem.SecondTS),
						26*telem.SecondTS+1, int64(8),
					),
					Entry("Should count a run from a domain that begins at the stamp",
						(17*telem.SecondTS+1).Range(40*telem.SecondTS),
						26*telem.SecondTS+1, int64(6),
					),
					Entry("Should stop counting at a gap between domains",
						(30*telem.SecondTS).Range(40*telem.SecondTS),
						33*telem.SecondTS+1, int64(3),
					),
					Entry(
						"Should stop at the first domain when it reaches the range end",
						(12*telem.SecondTS).Range(14*telem.SecondTS),
						17*telem.SecondTS+1,
						int64(0),
					),
					Entry("Should stop at a later domain that reaches the range end",
						(12*telem.SecondTS).Range(20*telem.SecondTS),
						22*telem.SecondTS+1, int64(0),
					),
					Entry("Should stop at a domain that ends with the range",
						(12*telem.SecondTS).Range(26*telem.SecondTS+1),
						26*telem.SecondTS+1, int64(0),
					),
					Entry("Should return zero values for a range that starts in a gap",
						(28*telem.SecondTS).Range(40*telem.SecondTS),
						telem.TimeStamp(0), int64(0),
					),
					Entry(
						"Should return zero values for a range that starts at a run end",
						(26*telem.SecondTS+1).Range(40*telem.SecondTS),
						telem.TimeStamp(0),
						int64(0),
					),
					Entry("Should return zero values for a range after every domain",
						(40*telem.SecondTS).Range(50*telem.SecondTS),
						telem.TimeStamp(0), int64(0),
					),
				)
			})

			Describe("NextStart", func() {
				var rolledOver *index.Domain
				BeforeEach(func(ctx SpecContext) {
					rolledOver = &index.Domain{DB: openRolledOver(ctx)}
				})
				DescribeTable(
					"Finding the start of the next domain that is not continuous",
					func(ctx SpecContext, ref, expected telem.TimeStamp) {
						Expect(
							MustSucceed(rolledOver.NextStart(ctx, ref)),
						).To(Equal(expected))
					},
					Entry("Should skip the continuous domains that hold the stamp",
						12*telem.SecondTS, 30*telem.SecondTS,
					),
					Entry("Should skip from a domain that begins at the stamp",
						17*telem.SecondTS+1, 30*telem.SecondTS,
					),
					Entry("Should skip from the last of the continuous domains",
						25*telem.SecondTS, 30*telem.SecondTS,
					),
					Entry("Should give the next domain for a stamp in a gap",
						28*telem.SecondTS, 30*telem.SecondTS,
					),
					Entry("Should give the next domain for a stamp at a domain end",
						26*telem.SecondTS+1, 30*telem.SecondTS,
					),
					Entry("Should give the first domain for a stamp before all domains",
						5*telem.SecondTS, 10*telem.SecondTS,
					),
					Entry("Should give the maximum for a stamp in the last domain",
						31*telem.SecondTS, telem.TimeStampMax,
					),
					Entry("Should give the maximum for a stamp after every domain",
						40*telem.SecondTS, telem.TimeStampMax,
					),
				)
			})

			// openCut opens a domain DB like the one of openRolledOver, with three more
			// domains whose ends lie past 1 ns after their last sample, as a delete
			// from a later timestamp leaves them: [40 41] to 44, the continuous [44 45]
			// to 48, and [50] to 54.
			openCut := func(ctx SpecContext) *domain.DB {
				GinkgoHelper()
				db := openRolledOver(ctx)
				for _, d := range []struct {
					end    telem.TimeStamp
					stamps []telem.TimeStamp
				}{
					{end: 44, stamps: []telem.TimeStamp{40, 41}},
					{end: 48, stamps: []telem.TimeStamp{44, 45}},
					{end: 54, stamps: []telem.TimeStamp{50}},
				} {
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(d.stamps[0] * telem.SecondTS).Range(d.end*telem.SecondTS),
						telem.NewSeriesSecondsTSV(d.stamps...).Data,
					)).To(Succeed())
				}
				return db
			}

			Describe("FirstStamp", func() {
				var cut *index.Domain
				BeforeEach(func(ctx SpecContext) {
					cut = &index.Domain{DB: openCut(ctx)}
				})
				DescribeTable(
					"Finding the first timestamp at or after a stamp",
					func(ctx SpecContext, ts, expected telem.TimeStamp) {
						stamp, ok := MustSucceed2(cut.FirstStamp(ctx, ts))
						Expect(ok).To(BeTrue())
						Expect(stamp).To(Equal(expected))
					},
					Entry("Should return the stamp when the index holds it",
						11*telem.SecondTS, 11*telem.SecondTS,
					),
					Entry("Should return the next timestamp of the domain",
						11*telem.SecondTS+1, 16*telem.SecondTS,
					),
					Entry(
						"Should return the first timestamp of a domain from its start",
						17*telem.SecondTS+1,
						18*telem.SecondTS,
					),
					Entry("Should go on into the next continuous domain",
						42*telem.SecondTS, 44*telem.SecondTS,
					),
				)
				DescribeTable(
					"Finding no timestamp",
					func(ctx SpecContext, ts telem.TimeStamp) {
						stamp, ok := MustSucceed2(cut.FirstStamp(ctx, ts))
						Expect(ok).To(BeFalse())
						Expect(stamp).To(BeZero())
					},
					Entry("Should return false in a gap", 28*telem.SecondTS),
					Entry("Should return false past the last timestamp of a run",
						46*telem.SecondTS,
					),
					Entry("Should return false past the last timestamp of the index",
						51*telem.SecondTS,
					),
					Entry("Should return false after every domain", 60*telem.SecondTS),
				)
			})

			Describe("StampBefore", func() {
				var cut *index.Domain
				BeforeEach(func(ctx SpecContext) {
					cut = &index.Domain{DB: openCut(ctx)}
				})
				DescribeTable(
					"Finding the first of the last samples before an end",
					func(ctx SpecContext, end telem.TimeStamp, n, expected int64) {
						stamp, ok := MustSucceed2(cut.StampBefore(ctx, end, n))
						Expect(ok).To(BeTrue())
						Expect(
							stamp,
						).To(Equal(telem.TimeStamp(expected) * telem.SecondTS))
					},
					Entry("Should count from the end of a domain",
						17*telem.SecondTS+1, int64(1), int64(17),
					),
					Entry("Should count all samples of a run",
						26*telem.SecondTS+1, int64(10), int64(10),
					),
					Entry("Should count through continuous domains",
						22*telem.SecondTS+1, int64(6), int64(16),
					),
					Entry("Should count from 1 ns after a timestamp",
						11*telem.SecondTS+1, int64(2), int64(10),
					),
					Entry("Should not count the sample at an end that is a timestamp",
						26*telem.SecondTS, int64(2), int64(22),
					),
					Entry("Should count from the first timestamp of a domain",
						18*telem.SecondTS, int64(2), int64(16),
					),
					Entry("Should count from a domain end that is no timestamp",
						54*telem.SecondTS, int64(1), int64(50),
					),
					Entry(
						"Should count from a domain end with a continuous domain after",
						44*telem.SecondTS,
						int64(2),
						int64(40),
					),
				)
				DescribeTable(
					"Finding no place for the samples",
					func(ctx SpecContext, end telem.TimeStamp, n int64) {
						stamp, ok := MustSucceed2(cut.StampBefore(ctx, end, n))
						Expect(ok).To(BeFalse())
						Expect(stamp).To(BeZero())
					},
					Entry(
						"Should return false for one sample more than the index holds",
						26*telem.SecondTS+1,
						int64(11),
					),
					Entry("Should return false for samples that cross a gap",
						33*telem.SecondTS+1, int64(4),
					),
					Entry("Should return false for an end between two timestamps",
						14*telem.SecondTS, int64(1),
					),
					Entry(
						"Should return false for an end before the first timestamp",
						17*telem.SecondTS+2,
						int64(1),
					),
					Entry("Should return false for an end in a gap",
						28*telem.SecondTS, int64(1),
					),
					Entry("Should return false for an end after every domain",
						60*telem.SecondTS, int64(1),
					),
					Entry("Should return false for an end before every domain",
						5*telem.SecondTS, int64(1),
					),
				)
			})

			Describe("Stamp", func() {
				// writeAdjacent writes three domains that touch end to end.
				writeAdjacent := func(ctx SpecContext) {
					GinkgoHelper()
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(1 * telem.SecondTS).Range(19*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(1, 2, 3, 5, 7, 9, 15, 19).Data,
					)).To(Succeed())

					Expect(testutil.WriteDomain(
						ctx,
						db,
						(19*telem.SecondTS + 1).Range(26*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(20, 21, 22, 23, 25, 26).Data,
					)).To(Succeed())

					Expect(testutil.WriteDomain(
						ctx,
						db,
						(26*telem.SecondTS + 1).Range(35*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(27, 29, 30, 31, 32, 34, 35).Data,
					)).To(Succeed())
				}
				// writeQuasiContinuous writes the adjacent domains and one after a gap.
				writeQuasiContinuous := func(ctx SpecContext) {
					writeAdjacent(ctx)
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(40 * telem.SecondTS).Range(45*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(40, 41, 45).Data,
					)).To(Succeed())
				}
				// writeDiscontinuous writes three domains with gaps between them.
				writeDiscontinuous := func(ctx SpecContext) {
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(1 * telem.SecondTS).Range(20*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(1, 2, 3, 5, 7, 9, 15, 19, 20).Data,
					)).To(Succeed())
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(30 * telem.SecondTS).Range(40*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(
							30,
							31,
							32,
							33,
							34,
							35,
							36,
							37,
							38,
							39,
							40,
						).Data,
					)).To(Succeed())
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(55 * telem.SecondTS).Range(65*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(
							55,
							56,
							57,
							58,
							59,
							60,
							61,
							62,
							63,
							64,
							65,
						).Data,
					)).To(Succeed())
				}
				// expectStamp returns a table body that checks idx.Stamp against the
				// expected approximation and error.
				expectStamp := func(continuous bool) func(
					SpecContext,
					telem.TimeStamp,
					int,
					index.TimeStampApproximation,
					error,
				) {
					return func(
						ctx SpecContext,
						start telem.TimeStamp,
						distance int,
						expected index.TimeStampApproximation,
						expectedErr error,
					) {
						actual, err := idx.Stamp(
							ctx,
							start,
							int64(distance),
							continuous,
						)
						if expectedErr != nil {
							Expect(err).To(MatchError(expectedErr))
						} else {
							Expect(err).ToNot(HaveOccurred())
						}
						Expect(actual).To(Equal(expected))
					}
				}
				Context("Forward", func() {
					Context("Continuous", func() {
						BeforeEach(func(ctx SpecContext) {
							Expect(testutil.WriteDomain(
								ctx,
								db,
								(1 * telem.SecondTS).SpanRange(19*telem.Second+1),
								telem.NewSeriesSecondsTSV(
									1,
									2,
									3,
									5,
									7,
									9,
									15,
									19,
								).Data,
							)).To(Succeed())
						})
						DescribeTable("Continuous", expectStamp(true),
							Entry("Zero zero",
								0*telem.SecondTS,
								0,
								index.Exactly[telem.TimeStamp](0),
								domain.ErrRangeNotFound,
							),
							Entry("Empty range, exact",
								19*telem.SecondTS,
								0,
								index.Exactly(19*telem.SecondTS),
								nil,
							),
							Entry("Empty range, inexact",
								4*telem.SecondTS,
								0,
								index.Between(0*telem.SecondTS, 5*telem.SecondTS),
								nil,
							),
							Entry("Empty range, end",
								21*telem.SecondTS,
								0,
								index.Approximation[telem.TimeStamp]{},
								domain.ErrRangeNotFound,
							),
							Entry("Ref in range and exact, distance in range",
								2*telem.SecondTS,
								3,
								index.Exactly(7*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and exact, distance out of range",
								19*telem.SecondTS,
								4,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
							Entry("Ref in range and inexact",
								4*telem.SecondTS,
								3,
								index.Between(9*telem.SecondTS, 15*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and inexact, distance on the edge",
								4*telem.SecondTS,
								6,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
						)
					})

					Context("Quasi-Continuous (Many Continuous domains)", func() {
						BeforeEach(writeQuasiContinuous)
						DescribeTable(
							"Quasi-continuous",
							expectStamp(true),
							Entry("Empty range",
								19*telem.SecondTS+1,
								0,
								index.Between(0, 20*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and exact, distance in range",
								2*telem.SecondTS,
								13,
								index.Exactly(27*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and exact, distance out of range",
								2*telem.SecondTS,
								20,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
							Entry("Ref in range and exact, distance out of range",
								2*telem.SecondTS,
								40,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
							Entry(
								"Ref in range an exact, distance at the end of domain",
								2*telem.SecondTS,
								12,
								index.Exactly(26*telem.SecondTS),
								nil,
							),
							Entry(
								"Ref in range and exact, distance at the start of domain",
								2*telem.SecondTS,
								13,
								index.Exactly(27*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and inexact",
								4*telem.SecondTS,
								12,
								index.Between(27*telem.SecondTS, 29*telem.SecondTS),
								nil,
							),
							Entry(
								"Ref in range and inexact, and end is between two domains",
								4*telem.SecondTS,
								11,
								index.Between(26*telem.SecondTS, 27*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and inexact, distance out of range",
								4*telem.SecondTS,
								17,
								index.Between(34*telem.SecondTS, 35*telem.SecondTS),
								nil,
							),
							Entry(
								"Ref in range and exact, distance partially out of range",
								4*telem.SecondTS,
								18,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
							Entry(
								"Ref in range and exact, distance totally out of range",
								10*telem.SecondTS,
								50,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
							Entry("Ref between two domains, distance in range",
								19*telem.SecondTS+500*telem.MillisecondTS,
								1,
								index.Between(20*telem.SecondTS, 21*telem.SecondTS),
								nil,
							),
							Entry("Ref between two domains, distance 0",
								19*telem.SecondTS+500*telem.MillisecondTS,
								0,
								index.Between(0*telem.SecondTS, 20*telem.SecondTS),
								nil,
							),
							Entry(
								"Ref between two domains, distance between two domains",
								19*telem.SecondTS+500*telem.MillisecondTS,
								6,
								index.Between(26*telem.SecondTS, 27*telem.SecondTS),
								nil,
							),
							Entry(
								"Ref between two domains, distance partially out of range",
								19*telem.SecondTS+500*telem.MillisecondTS,
								13,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
						)
					})

					Specify(
						"Quasi-Continuous Without Ending Domain",
						func(ctx SpecContext) {
							writeAdjacent(ctx)

							Expect(
								MustSucceed(idx.Stamp(ctx, 25*telem.SecondTS, 8, true)),
							).To(Equal(index.Exactly(35 * telem.SecondTS)))
							Expect(
								idx.Stamp(ctx, 25*telem.SecondTS, 9, true),
							).Error().
								To(MatchError(index.ErrDiscontinuous))
							approx := MustSucceed(
								idx.Stamp(ctx, 24*telem.SecondTS, 8, true),
							)
							Expect(
								approx,
							).To(Equal(index.Between(34*telem.SecondTS, 35*telem.SecondTS)))
							Expect(
								idx.Stamp(ctx, 24*telem.SecondTS, 9, true),
							).Error().
								To(MatchError(index.ErrDiscontinuous))
						},
					)

					Context("Discontinuous", func() {
						BeforeEach(writeDiscontinuous)
						DescribeTable("Discontinuous", expectStamp(false),
							Entry("Crossing TimeRange",
								2*telem.SecondTS,
								15,
								index.Exactly(37*telem.SecondTS),
								nil,
							),
							Entry("Crossing Multiple Ranges",
								2*telem.SecondTS,
								27,
								index.Exactly(63*telem.SecondTS),
								nil,
							),
							Entry("End of last TimeRange",
								2*telem.SecondTS,
								30,
								index.Between(65*telem.SecondTS+1, telem.TimeStampMax),
								nil,
							),
							Entry("After All Ranges",
								2*telem.SecondTS,
								500,
								index.Between(65*telem.SecondTS+1, telem.TimeStampMax),
								nil,
							),
							Entry("Exactly at End of First TimeRange",
								5*telem.SecondTS,
								6,
								index.Exactly(30*telem.SecondTS),
								nil,
							),
						)
					})
				})

				Context("Backward", func() {
					Context("Continuous", func() {
						BeforeEach(func(ctx SpecContext) {
							Expect(testutil.WriteDomain(
								ctx,
								db,
								(1 * telem.SecondTS).Range(19*telem.SecondTS+1),
								telem.NewSeriesSecondsTSV(
									1,
									2,
									3,
									5,
									7,
									9,
									15,
									19,
								).Data,
							)).To(Succeed())
						})
						DescribeTable("Continuous", expectStamp(true),
							Entry("Ref in range and exact, distance in range",
								7*telem.SecondTS,
								-3,
								index.Exactly(2*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and exact, distance out of range",
								1*telem.SecondTS,
								-4,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
							Entry("Ref in range and inexact",
								4*telem.SecondTS,
								-2,
								index.Between(1*telem.SecondTS, 2*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and inexact, distance on the edge",
								4*telem.SecondTS,
								-6,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
							Entry("Ref at end, distance in range",
								19*telem.SecondTS+1,
								-3,
								index.Exactly(7*telem.SecondTS),
								nil,
							),
						)
					})

					Context("Quasi-Continuous (Many Continuous domains)", func() {
						BeforeEach(writeQuasiContinuous)
						DescribeTable(
							"Quasi-continuous",
							expectStamp(true),
							Entry("Empty range",
								19*telem.SecondTS+1,
								0,
								index.Between(0, 20*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and exact, distance in range",
								27*telem.SecondTS,
								-13,
								index.Exactly(2*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and exact, distance out of range",
								2*telem.SecondTS,
								-20,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
							Entry("Ref in range and exact, distance out of range",
								2*telem.SecondTS,
								-40,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
							Entry(
								"Ref in range an exact, distance at the end of domain",
								27*telem.SecondTS,
								-12,
								index.Exactly(3*telem.SecondTS),
								nil,
							),
							Entry(
								"Ref in range and exact, distance at the start of domain",
								27*telem.SecondTS,
								-14,
								index.Exactly(1*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and inexact",
								28*telem.SecondTS,
								-12,
								index.Between(3*telem.SecondTS, 5*telem.SecondTS),
								nil,
							),
							Entry(
								"Ref in range and inexact, and end is between two domains",
								28*telem.SecondTS,
								-7,
								index.Between(19*telem.SecondTS, 20*telem.SecondTS),
								nil,
							),
							Entry("Ref in range and inexact, distance out of range",
								33*telem.SecondTS,
								-17,
								index.Between(2*telem.SecondTS, 3*telem.SecondTS),
								nil,
							),
							Entry(
								"Ref in range and exact, distance partially out of range",
								33*telem.SecondTS,
								-19,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
							Entry(
								"Ref in range and exact, distance totally out of range",
								35*telem.SecondTS,
								-50,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
							Entry("Ref between two domains, distance in range",
								19*telem.SecondTS+500*telem.MillisecondTS,
								-1,
								index.Between(15*telem.SecondTS, 19*telem.SecondTS),
								nil,
							),
							Entry("Ref between two domains, distance 0",
								19*telem.SecondTS+500*telem.MillisecondTS,
								0,
								index.Between(0*telem.SecondTS, 20*telem.SecondTS),
								nil,
							),
							Entry(
								"Ref between two domains, distance between two domains",
								26*telem.SecondTS+500*telem.MillisecondTS,
								-6,
								index.Between(19*telem.SecondTS, 20*telem.SecondTS),
								nil,
							),
							Entry(
								"Ref between two domains, distance partially out of range",
								26*telem.SecondTS+500*telem.MillisecondTS,
								-14,
								index.Exactly[telem.TimeStamp](0),
								index.ErrDiscontinuous,
							),
						)
					})

					Context("Discontinuous", func() {
						BeforeEach(writeDiscontinuous)
						DescribeTable("Discontinuous", expectStamp(false),
							Entry("Crossing TimeRange",
								37*telem.SecondTS,
								-15,
								index.Exactly(2*telem.SecondTS),
								nil,
							),
							Entry("Crossing Multiple Ranges",
								63*telem.SecondTS,
								-27,
								index.Exactly(2*telem.SecondTS),
								nil,
							),
							Entry("Start of first TimeRange",
								1*telem.SecondTS,
								-1,
								index.Between(telem.TimeStampMin, 1*telem.SecondTS),
								nil,
							),
							Entry("Before All Ranges",
								1*telem.SecondTS,
								-500,
								index.Between(telem.TimeStampMin, 1*telem.SecondTS),
								nil,
							),
							Entry("Exactly at Start of Second TimeRange",
								30*telem.SecondTS,
								-6,
								index.Exactly(5*telem.SecondTS),
								nil,
							),
							Entry("Landing on the first sample of a previous TimeRange",
								31*telem.SecondTS+500*telem.MillisecondTS,
								-2,
								index.Between(20*telem.SecondTS, 30*telem.SecondTS),
								nil,
							),
							Entry("Lower bound before the first sample",
								31*telem.SecondTS+500*telem.MillisecondTS,
								-11,
								index.Between(telem.TimeStampMin, 1*telem.SecondTS),
								nil,
							),
						)
					})
				})
			})

			Describe("LookupStamp", func() {
				// The index holds [1 2 3 5 7 9 15 19], then [30 31 32] after a gap.
				BeforeEach(func(ctx SpecContext) {
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(1 * telem.SecondTS).Range(19*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(1, 2, 3, 5, 7, 9, 15, 19).Data,
					)).To(Succeed())
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(30 * telem.SecondTS).Range(32*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(30, 31, 32).Data,
					)).To(Succeed())
				})
				DescribeTable(
					"Finding the stamp that Stamp returns",
					func(
						ctx SpecContext,
						ref telem.TimeStamp,
						offset int,
						continuous bool,
						expected index.TimeStampApproximation,
					) {
						approx, ok := MustSucceed2(
							idx.LookupStamp(ctx, ref, int64(offset), continuous),
						)
						Expect(ok).To(BeTrue())
						Expect(approx).To(Equal(expected))
						Expect(idx.Stamp(ctx, ref, int64(offset), continuous)).
							To(Equal(expected))
					},
					Entry("Should find the stamp of a sample after a stamp",
						2*telem.SecondTS, 3, index.MustBeContinuous,
						index.Exactly(7*telem.SecondTS),
					),
					Entry("Should find the stamp of a sample before a stamp",
						7*telem.SecondTS, -2, index.MustBeContinuous,
						index.Exactly(3*telem.SecondTS),
					),
					Entry("Should find the stamp at offset zero",
						19*telem.SecondTS, 0, index.MustBeContinuous,
						index.Exactly(19*telem.SecondTS),
					),
					Entry("Should bound the stamp after a reference between samples",
						4*telem.SecondTS, 3, index.MustBeContinuous,
						index.Between(9*telem.SecondTS, 15*telem.SecondTS),
					),
					Entry("Should find a stamp past a gap when gaps are allowed",
						15*telem.SecondTS, 4, index.AllowDiscontinuous,
						index.Exactly(32*telem.SecondTS),
					),
					Entry("Should bound a stamp past all domains when gaps are allowed",
						30*telem.SecondTS, 5, index.AllowDiscontinuous,
						index.Between(32*telem.SecondTS+1, telem.TimeStampMax),
					),
				)
				DescribeTable(
					"Returning false where Stamp returns an error",
					func(
						ctx SpecContext,
						ref telem.TimeStamp,
						offset int,
						expected error,
						message string,
					) {
						approx, ok := MustSucceed2(idx.LookupStamp(
							ctx,
							ref,
							int64(offset),
							index.MustBeContinuous,
						))
						Expect(ok).To(BeFalse())
						Expect(approx).To(BeZero())
						Expect(idx.Stamp(
							ctx,
							ref,
							int64(offset),
							index.MustBeContinuous,
						)).Error().To(SatisfyAll(
							MatchError(expected),
							MatchError(ContainSubstring(message)),
						))
					},
					Entry("Should not find a stamp at offset zero that no domain holds",
						25*telem.SecondTS, 0, domain.ErrRangeNotFound,
						"cannot find stamp start timestamp",
					),
					Entry("Should not find a stamp after the last domain",
						40*telem.SecondTS, 1, index.ErrDiscontinuous,
						"does not exist in the index",
					),
					Entry("Should not find a stamp before the first domain",
						0*telem.SecondTS, -1, index.ErrDiscontinuous,
						"does not exist in the index",
					),
					Entry("Should not find a stamp after a reference in a gap",
						25*telem.SecondTS, 1, index.ErrDiscontinuous,
						"position 1 in continuous index of length 3",
					),
					Entry("Should not find a stamp before a reference in a gap",
						25*telem.SecondTS, -1, index.ErrDiscontinuous,
						"position -1 in continuous index of length 8",
					),
					Entry("Should not find a stamp past the domains of the reference",
						19*telem.SecondTS, 4, index.ErrDiscontinuous,
						"position 11 in continuous index of length 8",
					),
					Entry("Should not find a stamp before the domains of the reference",
						2*telem.SecondTS, -3, index.ErrDiscontinuous,
						"position 10 in continuous index of length 0",
					),
				)
				It("Should return the error of a failed read of the index",
					func(ctx SpecContext) {
						faulty := WrapFaultyFS(MustSucceed(fs.Sub("faulty")))
						faultyDB := MustOpen(domain.Open(domain.Config{
							FS:              faulty,
							Instrumentation: PanicLogger(),
						}))
						Expect(testutil.WriteDomain(
							ctx,
							faultyDB,
							(1 * telem.SecondTS).Range(3*telem.SecondTS+1),
							telem.NewSeriesSecondsTSV(1, 2, 3).Data,
						)).To(Succeed())
						faulty.SetOptions(WithFailReadAt())
						faultyIdx := &index.Domain{DB: faultyDB}
						Expect(faultyIdx.LookupStamp(
							ctx,
							1*telem.SecondTS,
							1,
							index.MustBeContinuous,
						)).Error().To(MatchError(ErrFault))
					},
				)
			})
		})
	}
})

// failReadFS fails only the ReadAt of a data file whose number is failAt, counting from
// one.
type failReadFS struct {
	xfs.FS
	reads  atomic.Int64
	failAt int64
}

func (fs *failReadFS) Open(name string, flag int) (xfs.File, error) {
	f, err := fs.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if name == "index.domain" {
		return f, nil
	}
	return &failReadFile{File: f, fs: fs}, nil
}

type failReadFile struct {
	xfs.File
	fs *failReadFS
}

func (f *failReadFile) ReadAt(p []byte, off int64) (int, error) {
	if f.fs.reads.Add(1) == f.fs.failAt {
		return 0, ErrFault
	}
	return f.File.ReadAt(p, off)
}

var _ = Describe("Domain lookup errors", func() {
	var (
		fs  *failReadFS
		idx *index.Domain
	)
	BeforeEach(func(ctx SpecContext) {
		fs = &failReadFS{FS: MustSucceed(xfs.NewMem().Sub("index"))}
		db := MustOpen(domain.Open(domain.Config{
			FS:              fs,
			Instrumentation: PanicLogger(),
		}))
		Expect(testutil.WriteDomain(
			ctx,
			db,
			(1 * telem.SecondTS).Range(2*telem.SecondTS+1),
			telem.NewSeriesSecondsTSV(1, 2).Data,
		)).To(Succeed())
		idx = &index.Domain{DB: db}
		fs.reads.Store(0)
	})

	It("Should return a zero distance when a read fails", func(ctx SpecContext) {
		fs.failAt = 2
		Expect(idx.Distance(
			ctx,
			(1 * telem.SecondTS).Range(2*telem.SecondTS+1),
			index.MustBeContinuous,
		)).Error().To(MatchError(ErrFault))
	})

	It("Should return a zero stamp when a read fails", func(ctx SpecContext) {
		fs.failAt = 3
		Expect(idx.Stamp(ctx, 1*telem.SecondTS, 1, index.MustBeContinuous)).
			Error().To(MatchError(ErrFault))
	})

	DescribeTable("Should return no stamp when its first or its last read fails",
		func(
			ctx SpecContext,
			find func(ctx SpecContext) (telem.TimeStamp, bool, error),
		) {
			_, ok := MustSucceed2(find(ctx))
			Expect(ok).To(BeTrue())
			last := fs.reads.Load()
			Expect(last).To(BeNumerically(">", 1))
			fs.failAt = last + 1
			Expect(find(ctx)).Error().To(MatchError(ErrFault))
			fs.reads.Store(0)
			fs.failAt = last
			Expect(find(ctx)).Error().To(MatchError(ErrFault))
		},
		Entry("for FirstStamp",
			func(ctx SpecContext) (telem.TimeStamp, bool, error) {
				return idx.FirstStamp(ctx, 1*telem.SecondTS+1)
			},
		),
		Entry("for StampBefore",
			func(ctx SpecContext) (telem.TimeStamp, bool, error) {
				return idx.StampBefore(ctx, 2*telem.SecondTS, 1)
			},
		),
	)

	It(
		"Should return the error of a failed search for a zero offset",
		func(ctx SpecContext) {
			fs.failAt = 1
			Expect(idx.Stamp(ctx, 1*telem.SecondTS, 0, index.MustBeContinuous)).
				Error().To(MatchError(ErrFault))
		},
	)
})

// failMoveSource opens cursors whose move number failAt, counted from 1 over all of
// them, returns false. With err, that cursor then holds err as a failed part read does.
type failMoveSource struct {
	*domain.DB
	err           error
	moves, failAt int
}

func (s *failMoveSource) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	return domain.NewCursor(
		&failMoveRanges{Iterator: s.OpenIterator(cfg), src: s},
		cfg.Bounds,
	)
}

type failMoveRanges struct {
	*domain.Iterator
	src *failMoveSource
	err error
}

func (r *failMoveRanges) move(ok func() bool) bool {
	if r.err != nil {
		return false
	}
	if r.src.moves++; r.src.moves == r.src.failAt {
		r.err = r.src.err
		return false
	}
	return ok()
}

func (r *failMoveRanges) SeekLE(ctx context.Context, ts telem.TimeStamp) bool {
	return r.move(func() bool { return r.Iterator.SeekLE(ctx, ts) })
}

func (r *failMoveRanges) SeekGE(ctx context.Context, ts telem.TimeStamp) bool {
	return r.move(func() bool { return r.Iterator.SeekGE(ctx, ts) })
}

func (r *failMoveRanges) Next() bool { return r.move(r.Iterator.Next) }

func (r *failMoveRanges) Prev() bool { return r.move(r.Iterator.Prev) }

func (r *failMoveRanges) Error() error { return r.err }

func (r *failMoveRanges) Close() error {
	return errors.Combine(r.err, r.Iterator.Close())
}

var _ = Describe("Domain lookups over a failed move", func() {
	var (
		src *failMoveSource
		idx *index.Domain
	)
	// The index holds [1 2] and [3 4], which touch, so a walk crosses both domains.
	BeforeEach(func(ctx SpecContext) {
		db := MustOpen(domain.Open(domain.Config{
			FS:              MustSucceed(xfs.NewMem().Sub("index")),
			Instrumentation: PanicLogger(),
		}))
		for _, start := range []telem.TimeStamp{1, 3} {
			Expect(testutil.WriteDomain(
				ctx,
				db,
				(start * telem.SecondTS).SpanRange(2*telem.Second),
				telem.NewSeriesSecondsTSV(start, start+1).Data,
			)).To(Succeed())
		}
		src = &failMoveSource{DB: db}
		idx = &index.Domain{DB: src}
	})
	lookups := map[string]func(SpecContext) error{
		"Distance": func(ctx SpecContext) error {
			_, err := idx.Distance(
				ctx,
				(1 * telem.SecondTS).Range(4*telem.SecondTS),
				index.MustBeContinuous,
			)
			return err
		},
		"a forward Stamp": func(ctx SpecContext) error {
			_, err := idx.Stamp(ctx, 1*telem.SecondTS, 3, index.MustBeContinuous)
			return err
		},
		"a backward Stamp": func(ctx SpecContext) error {
			_, err := idx.Stamp(ctx, 4*telem.SecondTS, -3, index.MustBeContinuous)
			return err
		},
		"a Stamp at no offset": func(ctx SpecContext) error {
			_, err := idx.Stamp(ctx, 1*telem.SecondTS, 0, index.MustBeContinuous)
			return err
		},
		"LookupStamp": func(ctx SpecContext) error {
			_, _, err := idx.LookupStamp(
				ctx,
				1*telem.SecondTS,
				3,
				index.MustBeContinuous,
			)
			return err
		},
		"AppendSegments": func(ctx SpecContext) error {
			_, err := idx.AppendSegments(ctx, nil, 1*telem.SecondTS, 0, 4)
			return err
		},
	}
	name := func(lookup string, move int) string {
		return fmt.Sprintf("move %d of %s", move, lookup)
	}

	DescribeTable("Should return the error of the move and not a discontinuity",
		func(ctx SpecContext, lookup string, move int) {
			Expect(lookups[lookup](ctx)).To(Succeed())
			Expect(src.moves).To(BeNumerically(">=", move))
			src.moves, src.failAt, src.err = 0, move, ErrFault
			Expect(lookups[lookup](ctx)).To(MatchError(ErrFault))
		},
		name,
		Entry(nil, "Distance", 1),
		Entry(nil, "Distance", 2),
		Entry(nil, "Distance", 4),
		Entry(nil, "Distance", 5),
		Entry(nil, "a forward Stamp", 1),
		Entry(nil, "a forward Stamp", 2),
		Entry(nil, "a forward Stamp", 4),
		Entry(nil, "a forward Stamp", 5),
		Entry(nil, "a backward Stamp", 1),
		Entry(nil, "a backward Stamp", 2),
		Entry(nil, "a backward Stamp", 4),
		Entry(nil, "a backward Stamp", 5),
		Entry(nil, "a Stamp at no offset", 1),
		Entry(nil, "LookupStamp", 1),
		Entry(nil, "LookupStamp", 5),
		Entry(nil, "AppendSegments", 1),
		Entry(nil, "AppendSegments", 2),
	)

	DescribeTable("Should fail when the start of a walk is gone after the walk",
		func(ctx SpecContext, lookup string) {
			src.failAt = 4
			Expect(lookups[lookup](ctx)).To(
				MatchError("index cursor lost the start of its walk"),
			)
		},
		func(lookup string) string { return lookup },
		Entry(nil, "Distance"),
		Entry(nil, "a forward Stamp"),
		Entry(nil, "a backward Stamp"),
	)
})

// failOpenFS fails every Open of the file named failName once armed.
type failOpenFS struct {
	xfs.FS
	armed    atomic.Bool
	failName string
}

func (fs *failOpenFS) Open(name string, flag int) (xfs.File, error) {
	if fs.armed.Load() && name == fs.failName {
		return nil, ErrFault
	}
	return fs.FS.Open(name, flag)
}

var _ = Describe("Domain reader reopen errors", func() {
	var (
		fs  *failOpenFS
		idx *index.Domain
	)
	BeforeEach(func(ctx SpecContext) {
		fs = &failOpenFS{FS: MustSucceed(xfs.NewMem().Sub("index"))}
		db := MustOpen(domain.Open(domain.Config{
			FS:              fs,
			FileSize:        1 * telem.Byte,
			Instrumentation: PanicLogger(),
		}))
		Expect(testutil.WriteDomain(
			ctx,
			db,
			(1 * telem.SecondTS).Range(2*telem.SecondTS+1),
			telem.NewSeriesSecondsTSV(1, 2).Data,
		)).To(Succeed())
		Expect(testutil.WriteDomain(
			ctx,
			db,
			(3 * telem.SecondTS).Range(4*telem.SecondTS+1),
			telem.NewSeriesSecondsTSV(3, 4).Data,
		)).To(Succeed())
		idx = &index.Domain{DB: db}
	})

	It("Should return the error of a failed reopen in Distance", func(ctx SpecContext) {
		fs.failName = "2.domain"
		fs.armed.Store(true)
		Expect(idx.Distance(
			ctx,
			(1 * telem.SecondTS).Range(4*telem.SecondTS),
			!index.MustBeContinuous,
		)).Error().To(MatchError(ErrFault))
	})

	It("Should return the error of a failed reopen in a forward Stamp", func(
		ctx SpecContext,
	) {
		fs.failName = "2.domain"
		fs.armed.Store(true)
		Expect(idx.Stamp(ctx, 1*telem.SecondTS, 3, !index.MustBeContinuous)).
			Error().To(MatchError(ErrFault))
	})

	It("Should return the error of a failed reopen in a backward Stamp", func(
		ctx SpecContext,
	) {
		fs.failName = "1.domain"
		fs.armed.Store(true)
		Expect(idx.Stamp(ctx, 4*telem.SecondTS, -3, !index.MustBeContinuous)).
			Error().To(MatchError(ErrFault))
	})
})

// holdReadFS holds the first eight-byte read at off of the file named name once armed,
// until release closes. It closes reached when the read starts to wait.
type holdReadFS struct {
	xfs.FS
	reached chan struct{}
	release chan struct{}
	name    string
	off     int64
	armed   atomic.Bool
}

func (fs *holdReadFS) Open(name string, flag int) (xfs.File, error) {
	f, err := fs.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if name != fs.name {
		return f, nil
	}
	return &holdReadFile{File: f, fs: fs}, nil
}

type holdReadFile struct {
	xfs.File
	fs *holdReadFS
}

func (f *holdReadFile) ReadAt(p []byte, off int64) (int, error) {
	if f.fs.armed.Load() && off == f.fs.off && len(p) == 8 &&
		f.fs.armed.CompareAndSwap(true, false) {
		close(f.fs.reached)
		<-f.fs.release
	}
	return f.File.ReadAt(p, off)
}

// fixedOffset returns a resolver of domain.DB.Delete that places each stamp at offset.
func fixedOffset(offset telem.Size) func(
	context.Context,
	telem.TimeStamp,
	telem.TimeStamp,
) (telem.Size, telem.TimeStamp, error) {
	return func(
		_ context.Context,
		_ telem.TimeStamp,
		ts telem.TimeStamp,
	) (telem.Size, telem.TimeStamp, error) {
		return offset, ts, nil
	}
}

var _ = Describe("Domain lookups across a change of the index", func() {
	for fsName, openFS := range FileSystems {
		Describe("FS:"+fsName, func() {
			var (
				fs  *holdReadFS
				db  *domain.DB
				idx *index.Domain
			)
			BeforeEach(func() {
				fs = &holdReadFS{
					FS:      openFS(),
					name:    "1.domain",
					reached: make(chan struct{}),
					release: make(chan struct{}),
				}
				db = MustOpen(domain.Open(domain.Config{
					FS:              fs,
					Instrumentation: PanicLogger(),
				}))
				idx = &index.Domain{DB: db}
			})
			// during runs lookup, and runs change while lookup waits on its read of the
			// eight bytes at off in the first file.
			during := func(off int64, lookup, change func()) {
				GinkgoHelper()
				release := sync.OnceFunc(func() { close(fs.release) })
				DeferCleanup(release)
				fs.off = off
				fs.armed.Store(true)
				done := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					defer close(done)
					lookup()
				}()
				Eventually(fs.reached).Should(BeClosed())
				change()
				release()
				Eventually(done).Should(BeClosed())
			}

			Context("When a commit grows the domain that a lookup searches", func() {
				var w *domain.Writer
				BeforeEach(func(ctx SpecContext) {
					w = MustOpen(db.OpenWriter(
						ctx,
						domain.WriterConfig{Start: 10 * telem.SecondTS},
					))
					MustSucceed(w.Write(telem.NewSeriesSecondsTSV(10, 11, 12).Data))
					Expect(
						w.CommitPrefix(ctx, 12*telem.SecondTS+1, w.Len(), nil),
					).To(Succeed())
				})
				// grow commits two samples to the domain while lookup waits on its
				// first read of the domain, which is of the stamp 11 s.
				grow := func(ctx SpecContext, lookup func()) {
					GinkgoHelper()
					during(8, lookup, func() {
						MustSucceed(w.Write(telem.NewSeriesSecondsTSV(13, 14).Data))
						Expect(
							w.CommitPrefix(ctx, 14*telem.SecondTS+1, w.Len(), nil),
						).To(Succeed())
					})
				}

				It("Should count in Distance only the samples it searched", func(
					ctx SpecContext,
				) {
					var approx index.DistanceApproximation
					grow(ctx, func() {
						approx = MustSucceed(idx.Distance(
							ctx,
							(11 * telem.SecondTS).Range(20*telem.SecondTS),
							index.AllowDiscontinuous,
						))
					})
					Expect(approx.Approximation).To(Equal(index.Exactly[int64](2)))
				})

				It(
					"Should place a forward Stamp past the end of the domain it searched",
					func(ctx SpecContext) {
						var approx index.TimeStampApproximation
						grow(ctx, func() {
							approx = MustSucceed(idx.Stamp(
								ctx,
								11*telem.SecondTS,
								3,
								index.AllowDiscontinuous,
							))
						})
						Expect(approx).To(Equal(
							index.Between(12*telem.SecondTS+1, telem.TimeStampMax),
						))
					},
				)

				It("Should find no end in EndAfter past the samples it searched", func(
					ctx SpecContext,
				) {
					var end telem.TimeStamp
					grow(ctx, func() {
						end = MustSucceed(idx.EndAfter(ctx, 11*telem.SecondTS, 3))
					})
					Expect(end).To(Equal(telem.TimeStampMax))
				})
			})

			Context("When a delete and a write replace the start of the domain that a "+
				"lookup searches", func() {
				BeforeEach(func(ctx SpecContext) {
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(1 * telem.SecondTS).Range(3*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(1, 2, 3).Data,
					)).To(Succeed())
					Expect(testutil.WriteDomain(
						ctx,
						db,
						(10 * telem.SecondTS).Range(12*telem.SecondTS+1),
						telem.NewSeriesSecondsTSV(10, 11, 12).Data,
					)).To(Succeed())
				})
				// rewrite deletes the stamp 10 s and writes stamps from 5 s to 10 s
				// while lookup waits on its first read of the second domain, which is
				// of the stamp 11 s.
				rewrite := func(ctx SpecContext, lookup func()) {
					GinkgoHelper()
					during(32, lookup, func() {
						MustSucceed(db.Delete(
							ctx,
							(10 * telem.SecondTS).Range(11*telem.SecondTS),
							fixedOffset(0),
							fixedOffset(8),
						))
						Expect(testutil.WriteDomain(
							ctx,
							db,
							(5 * telem.SecondTS).Range(11*telem.SecondTS),
							telem.NewSeriesSecondsTSV(5, 6, 7, 8, 9, 10).Data,
						)).To(Succeed())
					})
				}

				It(
					"Should return a Cache lookup that the delete changed as stale",
					func(
						ctx SpecContext,
					) {
						deletes := idx.Deletes()
						cache := index.NewCache()
						var stale bool
						rewrite(ctx, func() {
							_, stale = MustSucceed2(cache.Stamp(
								ctx,
								idx,
								deletes,
								12*telem.SecondTS,
								-5,
								index.AllowDiscontinuous,
							))
						})
						Expect(stale).To(BeTrue())
					},
				)

				It("Should place a backward Stamp before the start of the domain it "+
					"searched", func(ctx SpecContext) {
					var approx index.TimeStampApproximation
					rewrite(ctx, func() {
						approx = MustSucceed(idx.Stamp(
							ctx,
							12*telem.SecondTS,
							-5,
							index.AllowDiscontinuous,
						))
					})
					Expect(approx).To(Equal(
						index.Between(telem.TimeStampMin, 10*telem.SecondTS),
					))
				})

				It("Should not bound a backward Stamp by the end of the write", func(
					ctx SpecContext,
				) {
					var approx index.TimeStampApproximation
					rewrite(ctx, func() {
						approx = MustSucceed(idx.Stamp(
							ctx,
							10*telem.SecondTS+500*telem.MillisecondTS,
							-1,
							index.AllowDiscontinuous,
						))
					})
					Expect(approx).To(Equal(
						index.Between(telem.TimeStampMin, 10*telem.SecondTS),
					))
				})
			})
		})
	}
})
