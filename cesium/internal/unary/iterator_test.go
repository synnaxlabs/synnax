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
	"fmt"
	"math"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Iterator Behavior", Ordered, func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			Describe("Channel Indexed", func() {
				var (
					db      *unary.DB
					indexDB *unary.DB
					index   uint32 = 1
					data    uint32 = 2
					fs      fs.FS
				)
				BeforeEach(func(ctx SpecContext) {
					fs = openFS()
					indexDB = MustOpen(unary.Open(ctx, unary.Config{
						FS: MustSucceed(fs.Sub("index")),
						Channel: channel.Channel{
							Key:      index,
							DataType: telem.TimestampT,
							IsIndex:  true,
							Index:    index,
						},
						Instrumentation: PanicLogger(),
					}))
					db = MustOpen(unary.Open(ctx, unary.Config{
						FS: MustSucceed(fs.Sub("data")),
						Channel: channel.Channel{
							Key:      data,
							DataType: telem.Int64T,
							Index:    index,
						},
						Instrumentation: PanicLogger(),
					}))
					db.SetIndex(indexDB.Index())
				})

				Describe("Happy Path", func() {
					Specify("Next", func(ctx SpecContext) {
						Expect(
							unary.Write(
								ctx,
								indexDB,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								db,
								10*telem.SecondTS,
								telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6),
							),
						).To(Succeed())

						Expect(
							unary.Write(
								ctx,
								indexDB,
								16*telem.SecondTS,
								telem.NewSeriesSecondsTSV(16, 17, 18, 19),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								db,
								16*telem.SecondTS,
								telem.NewSeriesV[int64](7, 8, 9, 10),
							),
						).To(Succeed())

						iter := MustSucceed(
							db.OpenIterator(unary.IterRange(telem.TimeRangeMax)),
						)
						Expect(iter.SeekFirst(ctx)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((10 * telem.SecondTS).SpanRange(0)))
						Expect(iter.Next(ctx, 5*telem.Second)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((10 * telem.SecondTS).SpanRange(5 * telem.Second)))
						Expect(iter.Next(ctx, 3*telem.Second)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((15 * telem.SecondTS).SpanRange(3 * telem.Second)))
						Expect(iter.Next(ctx, 5*telem.Second)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((18 * telem.SecondTS).SpanRange(5 * telem.Second)))
						Expect(iter.Value().Len()).To(Equal(int64(2)))
						Expect(iter.Close()).To(Succeed())
					})
					Specify("Prev", func(ctx SpecContext) {
						Expect(
							unary.Write(
								ctx,
								indexDB,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								db,
								10*telem.SecondTS,
								telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6),
							),
						).To(Succeed())

						Expect(
							unary.Write(
								ctx,
								indexDB,
								16*telem.SecondTS,
								telem.NewSeriesSecondsTSV(16, 17, 18, 19),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								db,
								16*telem.SecondTS,
								telem.NewSeriesV[int64](7, 8, 9, 10),
							),
						).To(Succeed())

						iter := MustSucceed(
							db.OpenIterator(unary.IterRange(telem.TimeRangeMax)),
						)
						Expect(iter.SeekLast(ctx)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((19*telem.SecondTS + 1).SpanRange(0)))
						Expect(iter.Prev(ctx, 5*telem.Second)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((14*telem.SecondTS + 1).SpanRange(5 * telem.Second)))
						Expect(iter.Prev(ctx, 5*telem.Second)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((9*telem.SecondTS + 1).SpanRange(5 * telem.Second)))
						Expect(iter.Value().Len()).To(Equal(int64(5)))
						Expect(iter.Prev(ctx, 1*telem.Second)).To(BeFalse())
						Expect(iter.Close()).To(Succeed())
					})
					Specify("Next and Prev", func(ctx SpecContext) {
						Expect(
							unary.Write(
								ctx,
								indexDB,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								db,
								10*telem.SecondTS,
								telem.NewSeriesV[int64](10, 11, 12, 13, 14, 15),
							),
						).To(Succeed())

						Expect(
							unary.Write(
								ctx,
								indexDB,
								16*telem.SecondTS,
								telem.NewSeriesSecondsTSV(16, 17, 18, 19),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								db,
								16*telem.SecondTS,
								telem.NewSeriesV[int64](16, 17, 18, 19),
							),
						).To(Succeed())

						Expect(
							unary.Write(
								ctx,
								indexDB,
								20*telem.SecondTS,
								telem.NewSeriesSecondsTSV(20, 23),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								db,
								20*telem.SecondTS,
								telem.NewSeriesV[int64](20, 23),
							),
						).To(Succeed())

						iter := MustSucceed(
							db.OpenIterator(unary.IterRange(telem.TimeRangeMax)),
						)
						// Iter window: [15*telem.SecondTS, 18*telem.SecondTS)
						Expect(iter.SeekGE(ctx, 15*telem.SecondTS)).To(BeTrue())
						Expect(iter.Next(ctx, 3*telem.Second)).To(BeTrue())
						Expect(iter.Value().Count()).To(Equal(2))
						Expect(
							SeriesAt(iter.Value(), 0),
						).To(MatchSeriesDataV[int64](15))
						Expect(
							SeriesAt(iter.Value(), 1),
						).To(MatchSeriesDataV[int64](16, 17))

						// Iter window: [12*telem.SecondTS, 15*telem.SecondTS)
						Expect(iter.Prev(ctx, 3*telem.Second)).To(BeTrue())
						Expect(iter.Value().Count()).To(Equal(1))
						Expect(
							SeriesAt(iter.Value(), 0),
						).To(MatchSeriesDataV[int64](12, 13, 14))

						// Iter window: [15*telem.SecondTS, 22*telem.SecondTS)
						Expect(iter.Next(ctx, 7*telem.Second)).To(BeTrue())
						Expect(iter.Value().Count()).To(Equal(3))
						Expect(
							SeriesAt(iter.Value(), 0),
						).To(MatchSeriesDataV[int64](15))
						Expect(
							SeriesAt(iter.Value(), 1),
						).To(MatchSeriesDataV[int64](16, 17, 18, 19))
						Expect(
							SeriesAt(iter.Value(), 2),
						).To(MatchSeriesDataV[int64](20))

						Expect(iter.Close()).To(Succeed())
					})
					Specify("Sample", func(ctx SpecContext) {
						// Test case added to fix the bug where immediately contiguous
						// domains get flipped in order by read.
						Expect(
							unary.Write(
								ctx,
								indexDB,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(
									10,
									11,
									12,
									13,
									14,
									15,
									16,
									17,
									18,
								),
							),
						).To(Succeed())
						w := MustSucceed(
							db.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start: 10 * telem.SecondTS,
									End:   17 * telem.SecondTS,
								},
							),
						)
						MustSucceed2(
							w.WriteUnless(
								ctx,
								telem.NewSeriesV[telem.TimeStamp](
									10,
									11,
									12,
									13,
									14,
									15,
									16,
								),
								nil,
							),
						)
						MustSucceed(w.Commit(ctx))
						Expect(w.Close(ctx)).To(Succeed())

						w = MustSucceed(
							db.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start: 17 * telem.SecondTS,
								},
							),
						)
						MustSucceed2(
							w.WriteUnless(ctx, telem.NewSeriesV[int64](17, 18), nil),
						)
						MustSucceed(w.Commit(ctx))
						Expect(w.Close(ctx)).To(Succeed())

						i := MustSucceed(
							db.OpenIterator(unary.IterRange(telem.TimeRangeMax)),
						)
						Expect(i.SeekFirst(ctx)).To(BeTrue())
						Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())

						f := i.Value()
						Expect(f.Count()).To(Equal(2))
						Expect(
							SeriesAt(f, 0).TimeRange,
						).To(Equal((10 * telem.SecondTS).Range(17 * telem.SecondTS)))
						Expect(
							SeriesAt(f, 1).TimeRange,
						).To(Equal((17 * telem.SecondTS).Range(18*telem.SecondTS + 1)))
						Expect(i.Close()).To(Succeed())
					})
				})

				Describe("Exhaustion", func() {
					Specify("Single Time Range", func(ctx SpecContext) {
						Expect(
							unary.Write(
								ctx,
								indexDB,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								db,
								10*telem.SecondTS,
								telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6),
							),
						).To(Succeed())
						iter := MustSucceed(
							db.OpenIterator(
								unary.IterRange(
									(5 * telem.SecondTS).SpanRange(10 * telem.Second),
								),
							),
						)
						Expect(iter.SeekFirst(ctx)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((10 * telem.SecondTS).SpanRange(0)))
						Expect(iter.Next(ctx, 3*telem.Second)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((10 * telem.SecondTS).SpanRange(3 * telem.Second)))
						Expect(iter.Value().Len()).To(Equal(int64(3)))
						Expect(iter.Next(ctx, 4*telem.Second)).To(BeTrue())
						Expect(iter.Value().Len()).To(Equal(int64(2)))
						Expect(iter.Next(ctx, 1*telem.Second)).To(BeFalse())
						Expect(iter.Value().Len()).To(Equal(int64(0)))
						Expect(iter.Close()).To(Succeed())
					})
					Specify("Multi Time Range", func(ctx SpecContext) {
						Expect(
							unary.Write(
								ctx,
								indexDB,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								db,
								10*telem.SecondTS,
								telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								indexDB,
								20*telem.SecondTS,
								telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24, 25),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								db,
								20*telem.SecondTS,
								telem.NewSeriesV[int64](7, 8, 9, 10, 11, 12),
							),
						).To(Succeed())
						iter := MustSucceed(
							db.OpenIterator(
								unary.IterRange(
									(5 * telem.SecondTS).SpanRange(30 * telem.Second),
								),
							),
						)
						Expect(iter.SeekFirst(ctx)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((10 * telem.SecondTS).SpanRange(0)))
						Expect(iter.Next(ctx, 3*telem.Second)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((10 * telem.SecondTS).SpanRange(3 * telem.Second)))
						Expect(iter.Value().Len()).To(Equal(int64(3)))
						Expect(iter.Next(ctx, 10*telem.Second)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((13 * telem.SecondTS).SpanRange(10 * telem.Second)))
						Expect(iter.Value().Len()).To(Equal(int64(6)))
						Expect(iter.Next(ctx, 10*telem.Second)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((23 * telem.SecondTS).SpanRange(10 * telem.Second)))
						Expect(iter.Value().Len()).To(Equal(int64(3)))
						Expect(iter.Close()).To(Succeed())
					})
					Describe("Auto Span", func() {
						Specify(
							"Single Domain - Last chunk view ends at the data",
							func(ctx SpecContext) {
								Expect(unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(10, 11, 12),
								)).To(Succeed())
								Expect(unary.Write(
									ctx,
									db,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](1, 2, 3),
								)).To(Succeed())
								iter := MustSucceed(
									db.OpenIterator(unary.IteratorConfig{
										Bounds: telem.TimeStamp(0).
											Range(telem.TimeStampMax),
										AutoChunkSize: 2,
									}),
								)
								Expect(iter.SeekFirst(ctx)).To(BeTrue())
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.View()).To(Equal(
									(12 * telem.SecondTS).Range(
										12*telem.SecondTS + 1,
									),
								))
								Expect(iter.Close()).To(Succeed())
							},
						)
						Specify(
							"Single Domain - Leftover chunk",
							func(ctx SpecContext) {
								Expect(
									unary.Write(
										ctx,
										indexDB,
										10*telem.SecondTS,
										telem.NewSeriesSecondsTSV(
											10,
											11,
											12,
											13,
											14,
											15,
											16,
										),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										10*telem.SecondTS,
										telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7),
									),
								).To(Succeed())
								iter := MustSucceed(
									db.OpenIterator(unary.IteratorConfig{
										Bounds: (5 * telem.SecondTS).SpanRange(
											30 * telem.Second,
										),
										AutoChunkSize: 2,
									}),
								)
								Expect(iter.SeekFirst(ctx)).To(BeTrue())
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(2)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(2)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(2)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(1)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeFalse())
								Expect(iter.Close()).To(Succeed())
							},
						)
						Specify(
							"Single Domain - Full number chunks in domain",
							func(ctx SpecContext) {
								Expect(
									unary.Write(
										ctx,
										indexDB,
										10*telem.SecondTS,
										telem.NewSeriesSecondsTSV(
											10,
											11,
											12,
											13,
											14,
											15,
											16,
											17,
										),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										10*telem.SecondTS,
										telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7, 8),
									),
								).To(Succeed())
								iter := MustSucceed(
									db.OpenIterator(unary.IteratorConfig{
										Bounds: (5 * telem.SecondTS).SpanRange(
											30 * telem.Second,
										),
										AutoChunkSize: 2,
									}),
								)
								Expect(iter.SeekFirst(ctx)).To(BeTrue())
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(2)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(2)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(2)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(2)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeFalse())
								Expect(iter.Close()).To(Succeed())
							},
						)
						Specify("Partial Domain", func(ctx SpecContext) {
							Expect(
								unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(
										10,
										11,
										12,
										13,
										14,
										15,
										16,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									db,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7),
								),
							).To(Succeed())
							iter := MustSucceed(db.OpenIterator(unary.IteratorConfig{
								Bounds: (10 * telem.SecondTS).SpanRange(
									3 * telem.Second,
								),
								AutoChunkSize: 2,
							}))
							Expect(iter.SeekFirst(ctx)).To(BeTrue())
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(iter.Value().Len()).To(Equal(int64(2)))
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(iter.Value().Len()).To(Equal(int64(1)))
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeFalse())
							Expect(iter.Close()).To(Succeed())
						})
						Specify("Partial Domain 2 - Regression", func(ctx SpecContext) {
							Expect(
								unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(
										10,
										11,
										12,
										13,
										14,
										15,
										16,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									db,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7),
								),
							).To(Succeed())
							iter := MustSucceed(db.OpenIterator(unary.IteratorConfig{
								Bounds: (12 * telem.SecondTS).SpanRange(
									3 * telem.Second,
								),
								AutoChunkSize: 2,
							}))
							Expect(iter.SeekFirst(ctx)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((12 * telem.SecondTS).SpanRange(0)))
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((12 * telem.SecondTS).SpanRange(2 * telem.Second)))
							Expect(iter.Value().Len()).To(Equal(int64(2)))
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((14 * telem.SecondTS).SpanRange(1 * telem.Second)))
							Expect(iter.Value().Len()).To(Equal(int64(1)))
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeFalse())
							Expect(
								iter.View(),
							).To(Equal((15 * telem.SecondTS).SpanRange(0)))

							Expect(iter.SeekLast(ctx)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((15 * telem.SecondTS).SpanRange(0)))
							Expect(iter.Prev(ctx, 2*telem.Second)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((13 * telem.SecondTS).SpanRange(2 * telem.Second)))
							Expect(iter.Value().Len()).To(Equal(int64(2)))
							Expect(iter.Prev(ctx, 3*telem.Second)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((12 * telem.SecondTS).Range(13 * telem.SecondTS)))
							Expect(iter.Value().Len()).To(Equal(int64(1)))
							Expect(
								SeriesAt(iter.Value(), 0).Data,
							).To(Equal([]byte{3, 0, 0, 0, 0, 0, 0, 0}))
							Expect(iter.Prev(ctx, 5*telem.Second)).To(BeFalse())

							Expect(iter.Close()).To(Succeed())
						})
						// This spec was added due to a bug in the SeekFirst and
						// SeekLast methods that would cause the iterator view to
						// immediately go out of bounds, and then cause iter.Sample() to
						// return duplicate data even after calling iter.Next(ctx,
						// unary.AutoSpan)
						//
						// In this case (before the fix), calling iter.SeekFirst(ctx)
						// would return an invalid view of (6 *
						// telem.SecondTS).SpanRange(0), and then advancing the iterator
						// the first time would cause it to go to (10 *
						// telem.SecondTS).SpanRange(0), and then calling iter.Sample()
						// would still return 2 values, and then calling Next(ctx,
						// unary.AutoSpan) would advance the iterator to (10 *
						// telem.SecondTS).SpanRange(2 * telem.Second), returning the
						// same 2 values again.
						//
						// This spec asserts that this behavior is fixed.
						Specify("Partial Domain 3 - Regression", func(ctx SpecContext) {
							Expect(
								unary.Write(
									ctx,
									indexDB,
									6*telem.SecondTS,
									telem.NewSeriesSecondsTSV(
										6,
										7,
										8,
										9,
										10,
										11,
										12,
										13,
										14,
										15,
										16,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									db,
									6*telem.SecondTS,
									telem.NewSeriesV[int64](
										1,
										2,
										3,
										4,
										5,
										6,
										7,
										8,
										9,
										10,
									),
								),
							).To(Succeed())
							iter := MustSucceed(db.OpenIterator(unary.IteratorConfig{
								Bounds: (10 * telem.SecondTS).SpanRange(
									4 * telem.Second,
								),
								AutoChunkSize: 2,
							}))
							Expect(iter.SeekFirst(ctx)).To(BeTrue())
							Expect(iter.Valid()).To(BeFalse())
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((10 * telem.SecondTS).SpanRange(2 * telem.Second)))
							Expect(iter.Value().Len()).To(Equal(int64(2)))
							Expect(
								SeriesAt(iter.Value(), 0),
							).To(MatchSeriesDataV[int64](5, 6))
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((12 * telem.SecondTS).SpanRange(2 * telem.Second)))
							Expect(iter.Value().Len()).To(Equal(int64(2)))
							Expect(
								SeriesAt(iter.Value(), 0),
							).To(MatchSeriesDataV[int64](7, 8))
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeFalse())

							Expect(iter.SeekLast(ctx)).To(BeTrue())
							Expect(iter.Prev(ctx, 3*telem.Second)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((11 * telem.SecondTS).SpanRange(3 * telem.Second)))
							Expect(iter.Value().Len()).To(Equal(int64(3)))
							Expect(iter.Prev(ctx, 10*telem.Second)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((10 * telem.SecondTS).SpanRange(1 * telem.Second)))
							Expect(iter.Value().Len()).To(Equal(int64(1)))

							Expect(iter.Close()).To(Succeed())
						})
						// The problem mentioned in the above spec also arises in the
						// SeekGE and SeekLE methods, for example, iter.SeekGE(ctx,
						// 5*telem.SecondTS) would return true, but result in an invalid
						// view of  (5 * telem.SecondTS).SpanRange(0)
						Specify("Partial Domain 4 - Regression", func(ctx SpecContext) {
							Expect(
								unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(
										10,
										11,
										12,
										13,
										14,
										15,
										16,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									db,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									indexDB,
									20*telem.SecondTS,
									telem.NewSeriesSecondsTSV(
										20,
										21,
										22,
										23,
										24,
										25,
										26,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									db,
									20*telem.SecondTS,
									telem.NewSeriesV[int64](8, 9, 10, 11, 12, 13, 14),
								),
							).To(Succeed())
							iter := MustSucceed(db.OpenIterator(unary.IteratorConfig{
								Bounds: (10 * telem.SecondTS).SpanRange(
									5 * telem.Second,
								),
								AutoChunkSize: 3,
							}))
							Expect(iter.SeekGE(ctx, 5*telem.SecondTS)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((10 * telem.SecondTS).SpanRange(0)))
							Expect(iter.Valid()).To(BeFalse())
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((10 * telem.SecondTS).SpanRange(3 * telem.Second)))
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((13 * telem.SecondTS).SpanRange(2 * telem.Second)))
							Expect(
								SeriesAt(iter.Value(), 0).Data,
							).To(Equal([]byte{4, 0, 0, 0, 0, 0, 0, 0, 5, 0, 0, 0, 0, 0, 0, 0}))
							Expect(iter.Value().Len()).To(Equal(int64(2)))
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeFalse())

							Expect(iter.SeekLE(ctx, 0*telem.SecondTS)).To(BeFalse())
							Expect(iter.SeekLE(ctx, 40*telem.SecondTS)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((15 * telem.SecondTS).SpanRange(0)))
							Expect(iter.Prev(ctx, 4*telem.Second)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((11 * telem.SecondTS).SpanRange(4 * telem.Second)))
							Expect(iter.Prev(ctx, 5*telem.Second)).To(BeTrue())
							Expect(
								iter.View(),
							).To(Equal((10 * telem.SecondTS).SpanRange(1 * telem.Second)))
							Expect(iter.Value().Len()).To(Equal(int64(1)))
							Expect(
								SeriesAt(iter.Value(), 0).Data,
							).To(Equal([]byte{1, 0, 0, 0, 0, 0, 0, 0}))
							Expect(iter.Prev(ctx, 10*telem.Second)).To(BeFalse())

							Expect(iter.Close()).To(Succeed())
						})
						Specify(
							"Multi domain - Uneven Crossing",
							func(ctx SpecContext) {
								Expect(
									unary.Write(
										ctx,
										indexDB,
										10*telem.SecondTS,
										telem.NewSeriesSecondsTSV(
											10,
											11,
											12,
											13,
											14,
											15,
											16,
										),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										10*telem.SecondTS,
										telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										indexDB,
										20*telem.SecondTS,
										telem.NewSeriesSecondsTSV(
											20,
											21,
											22,
											23,
											24,
											25,
											26,
										),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										20*telem.SecondTS,
										telem.NewSeriesV[int64](
											8,
											9,
											10,
											11,
											12,
											13,
											14,
										),
									),
								).To(Succeed())
								iter := MustSucceed(
									db.OpenIterator(unary.IteratorConfig{
										Bounds: (5 * telem.SecondTS).SpanRange(
											30 * telem.Second,
										),
										AutoChunkSize: 3,
									}),
								)
								Expect(iter.SeekFirst(ctx)).To(BeTrue())
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(2)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeFalse())
								Expect(iter.Close()).To(Succeed())
							},
						)
						Specify(
							"Multi TimeRange - Even Crossing",
							func(ctx SpecContext) {
								Expect(
									unary.Write(
										ctx,
										indexDB,
										10*telem.SecondTS,
										telem.NewSeriesSecondsTSV(
											10,
											11,
											12,
											13,
											14,
											15,
										),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										10*telem.SecondTS,
										telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										indexDB,
										20*telem.SecondTS,
										telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										20*telem.SecondTS,
										telem.NewSeriesV[int64](7, 8, 9, 10, 11),
									),
								).To(Succeed())
								iter := MustSucceed(
									db.OpenIterator(unary.IteratorConfig{
										Bounds: (5 * telem.SecondTS).SpanRange(
											30 * telem.Second,
										),
										AutoChunkSize: 3,
									}),
								)
								Expect(iter.SeekFirst(ctx)).To(BeTrue())
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(2)))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeFalse())
								Expect(iter.Close()).To(Succeed())
							},
						)

						Specify("Prev Auto Span - Basic", func(ctx SpecContext) {
							Expect(
								unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(
										10,
										11,
										12,
										13,
										14,
										15,
										16,
										17,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									db,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7, 8),
								),
							).To(Succeed())
							iter := MustSucceed(db.OpenIterator(unary.IteratorConfig{
								Bounds: (5 * telem.SecondTS).SpanRange(
									30 * telem.Second,
								),
								AutoChunkSize: 3,
							}))
							Expect(iter.SeekLast(ctx)).To(BeTrue())
							Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(iter.Value().Len()).To(Equal(int64(3)))
							Expect(
								SeriesAt(iter.Value(), 0),
							).To(MatchSeriesDataV[int64](6, 7, 8))
							Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(iter.Value().Len()).To(Equal(int64(3)))
							Expect(
								SeriesAt(iter.Value(), 0),
							).To(MatchSeriesDataV[int64](3, 4, 5))
							Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(iter.Value().Len()).To(Equal(int64(2)))
							Expect(
								SeriesAt(iter.Value(), 0),
							).To(MatchSeriesDataV[int64](1, 2))
							Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeFalse())
							Expect(iter.Close()).To(Succeed())
						})

						Specify(
							"Prev Auto Span - Domain Crossing",
							func(ctx SpecContext) {
								Expect(
									unary.Write(
										ctx,
										indexDB,
										10*telem.SecondTS,
										telem.NewSeriesSecondsTSV(
											10,
											11,
											12,
											13,
											14,
											15,
										),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										10*telem.SecondTS,
										telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										indexDB,
										20*telem.SecondTS,
										telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										20*telem.SecondTS,
										telem.NewSeriesV[int64](7, 8, 9, 10, 11),
									),
								).To(Succeed())
								iter := MustSucceed(
									db.OpenIterator(unary.IteratorConfig{
										Bounds: (5 * telem.SecondTS).SpanRange(
											30 * telem.Second,
										),
										AutoChunkSize: 3,
									}),
								)
								Expect(iter.SeekLast(ctx)).To(BeTrue())
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](9, 10, 11))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](6))
								Expect(
									SeriesAt(iter.Value(), 1),
								).To(MatchSeriesDataV[int64](7, 8))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](3, 4, 5))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(2)))
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](1, 2))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeFalse())
								Expect(iter.Close()).To(Succeed())
							},
						)

						Specify(
							"Prev Auto Span - Cut-off Domain",
							func(ctx SpecContext) {
								Expect(
									unary.Write(
										ctx,
										indexDB,
										10*telem.SecondTS,
										telem.NewSeriesSecondsTSV(
											10,
											11,
											12,
											13,
											14,
											15,
										),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										10*telem.SecondTS,
										telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										indexDB,
										20*telem.SecondTS,
										telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										20*telem.SecondTS,
										telem.NewSeriesV[int64](7, 8, 9, 10, 11),
									),
								).To(Succeed())
								iter := MustSucceed(
									db.OpenIterator(unary.IteratorConfig{
										Bounds: (12 * telem.SecondTS).SpanRange(
											15 * telem.Second,
										),
										AutoChunkSize: 3,
									}),
								)
								Expect(iter.SeekLast(ctx)).To(BeTrue())
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](9, 10, 11))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](6))
								Expect(
									SeriesAt(iter.Value(), 1),
								).To(MatchSeriesDataV[int64](7, 8))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](3, 4, 5))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeFalse())
								Expect(iter.Close()).To(Succeed())
							},
						)

						Specify(
							"Prev Auto Span - Partial Domain",
							func(ctx SpecContext) {
								Expect(
									unary.Write(
										ctx,
										indexDB,
										10*telem.SecondTS,
										telem.NewSeriesSecondsTSV(
											10,
											11,
											12,
											13,
											14,
											15,
										),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										10*telem.SecondTS,
										telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6),
									),
								).To(Succeed())
								iter := MustSucceed(
									db.OpenIterator(unary.IteratorConfig{
										Bounds: (12 * telem.SecondTS).SpanRange(
											4 * telem.Second,
										),
										AutoChunkSize: 3,
									}),
								)
								Expect(iter.SeekLast(ctx)).To(BeTrue())
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(3)))
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](4, 5, 6))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(iter.Value().Len()).To(Equal(int64(1)))
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](3))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeFalse())
								Expect(iter.Close()).To(Succeed())
							},
						)

						Specify("Multi domain - Regression 1", func(ctx SpecContext) {
							var i telem.TimeStamp
							for i = 1; i < 6; i++ {
								Expect(
									unary.Write(
										ctx,
										indexDB,
										telem.SecondTS*i,
										telem.NewSeriesSecondsTSV(i),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										telem.SecondTS*i,
										telem.NewSeriesV(int64(i)),
									),
								).To(Succeed())
							}
							iter := MustSucceed(db.OpenIterator(unary.IteratorConfig{
								Bounds:        telem.TimeRangeMax,
								AutoChunkSize: 5,
							}))
							Expect(iter.SeekFirst(ctx)).To(BeTrue())
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(iter.Value().Len()).To(Equal(int64(5)))
							Expect(iter.Close()).To(Succeed())
						})
						Describe("Regression tests: discontinuity", func() {
							BeforeEach(func(ctx SpecContext) {
								// 0  1  4  6 / 10  11  12 / 13  15  17
								// 0  1  4  6 / 10  11  12 / 13  15  17
								Expect(
									unary.Write(
										ctx,
										indexDB,
										0,
										telem.NewSeriesSecondsTSV(0, 1, 4, 6),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										0,
										telem.NewSeriesV[int64](0, 1, 4, 6),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										indexDB,
										10*telem.SecondTS,
										telem.NewSeriesSecondsTSV(10, 11, 12),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										10*telem.SecondTS,
										telem.NewSeriesV[int64](10, 11, 12),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										indexDB,
										13*telem.SecondTS,
										telem.NewSeriesSecondsTSV(13, 15, 17),
									),
								).To(Succeed())
								Expect(
									unary.Write(
										ctx,
										db,
										13*telem.SecondTS,
										telem.NewSeriesV[int64](13, 15, 17),
									),
								).To(Succeed())
							})
							Specify(
								"Multiple Domain - Forward - View in discontinuity",
								func(ctx SpecContext) {
									// This test is to address an error where if an
									// iterator first moves to a discontinuity in the
									// index (no data), then moves to a view that
									// overlaps more than one domain, it is unable to
									// parse the first domain in the second view.
									// 0  1  4  6 / 10  11  12 / 13  15  17
									// 0  1  4  6 / 10  11  12 / 13  15  17
									By("Opening an iterator")
									iter := MustSucceed(
										db.OpenIterator(
											unary.IterRange(telem.TimeRangeMax),
										),
									)
									Expect(iter.SeekFirst(ctx)).To(BeTrue())
									Expect(iter.Next(ctx, 7*telem.Second)).To(BeTrue())
									f := iter.Value()
									Expect(f.Count()).To(Equal(1))
									Expect(
										SeriesAt(f, 0),
									).To(MatchSeriesDataV[int64](0, 1, 4, 6))
									Expect(
										SeriesAt(f, 0).TimeRange,
									).To(Equal((0 * telem.SecondTS).Range(6*telem.SecondTS + 1)))

									By("Placing the iterator in the discontinuity")
									// Iterator now has view
									// [7*telem.SecondTS, 9*telem.SecondTS)
									Expect(iter.Next(ctx, 2*telem.Second)).To(BeFalse())

									By("Moving it out")
									// Iterator now has view
									// [9*telem.SecondTS, 15*telem.SecondTS)
									Expect(iter.Next(ctx, 6*telem.Second)).To(BeTrue())
									f = iter.Value()
									Expect(f.Count()).To(Equal(2))
									Expect(
										SeriesAt(f, 0),
									).To(MatchSeriesDataV[int64](10, 11, 12))
									Expect(
										SeriesAt(f, 0).TimeRange,
									).To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
									Expect(
										SeriesAt(f, 1),
									).To(MatchSeriesDataV[int64](13))
									Expect(
										SeriesAt(f, 1).TimeRange,
									).To(Equal((13 * telem.SecondTS).Range(15 * telem.SecondTS)))

									// Iterator now has view
									// [15*telem.SecondTS, 20*telem.SecondTS)
									Expect(iter.Next(ctx, 5*telem.Second)).To(BeTrue())
									f = iter.Value()
									Expect(f.Count()).To(Equal(1))
									Expect(
										SeriesAt(f, 0),
									).To(MatchSeriesDataV[int64](15, 17))
									Expect(
										SeriesAt(f, 0).TimeRange,
									).To(Equal((15 * telem.SecondTS).Range(17*telem.SecondTS + 1)))

									Expect(iter.Next(ctx, 1*telem.Second)).To(BeFalse())
									Expect(iter.Close()).To(Succeed())
								},
							)
							Specify(
								"Multiple Domain - Forward - uneven crossing",
								func(ctx SpecContext) {
									// This test addresses the bug where if an iterator
									// reads a domain but does not read all of it,
									// the internal iterator still moves on to the
									// next domain.
									By("Opening an iterator")
									i := MustSucceed(
										db.OpenIterator(
											unary.IterRange(
												(2 * telem.SecondTS).Range(
													15 * telem.SecondTS,
												),
											),
										),
									)

									// 0  1  || 4  6 / 10  11  12 / 13  || 15  17
									// 0  1  || 4  6 / 10  11  12 / 13  || 15  17

									Expect(i.SeekFirst(ctx)).To(BeTrue())
									Expect(i.Valid()).To(BeFalse())

									// Current iterator view:
									// [2*telem.SecondTS, 11*telem.SecondTS)
									Expect(i.Next(ctx, 9*telem.Second)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(2))
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](4, 6))
									Expect(
										SeriesAt(i.Value(), 0).TimeRange,
									).To(Equal((2 * telem.SecondTS).Range(6*telem.SecondTS + 1)))
									Expect(
										SeriesAt(i.Value(), 1),
									).To(MatchSeriesDataV[int64](10))
									Expect(
										SeriesAt(i.Value(), 1).TimeRange,
									).To(Equal((10 * telem.SecondTS).Range(11 * telem.SecondTS)))

									// Current iterator view:
									// [11*telem.SecondTS, 14*telem.SecondTS)
									Expect(i.Next(ctx, 3*telem.Second)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(2))
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](11, 12))
									Expect(
										SeriesAt(i.Value(), 0).TimeRange,
									).To(Equal((11 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
									Expect(
										SeriesAt(i.Value(), 1),
									).To(MatchSeriesDataV[int64](13))
									Expect(
										SeriesAt(i.Value(), 1).TimeRange,
									).To(Equal((13 * telem.SecondTS).Range(14 * telem.SecondTS)))

									Expect(i.Next(ctx, 5*telem.Second)).To(BeFalse())
									Expect(i.Valid()).To(BeFalse())

									Expect(i.Close()).To(Succeed())
								},
							)
							Specify("View is full domain", func(ctx SpecContext) {
								// This test tests that if a view is an entire domain,
								// the iterator will not move on to the next domain
								// unnecessarily.
								By("Opening an iterator")
								i := MustSucceed(
									db.OpenIterator(
										unary.IterRange(telem.TimeRangeMax),
									),
								)

								// 0  1  4  6 / 10  11  12 / 13  15  17
								// 0  1  4  6 / 10  11  12 / 13  15  17

								Expect(i.SeekFirst(ctx)).To(BeTrue())
								Expect(i.Valid()).To(BeFalse())

								// Current iterator view:
								// [0*telem.SecondTS, 13*telem.SecondTS)
								Expect(i.Next(ctx, 13*telem.Second)).To(BeTrue())
								Expect(i.Value().Count()).To(Equal(2))
								Expect(
									SeriesAt(i.Value(), 0),
								).To(MatchSeriesDataV[int64](0, 1, 4, 6))
								Expect(
									SeriesAt(i.Value(), 0).TimeRange,
								).To(Equal((0 * telem.SecondTS).Range(6*telem.SecondTS + 1)))
								Expect(
									SeriesAt(i.Value(), 1),
								).To(MatchSeriesDataV[int64](10, 11, 12))
								Expect(
									SeriesAt(i.Value(), 1).TimeRange,
								).To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))

								// Current iterator view:
								// [13*telem.SecondTS, 14*telem.SecondTS+1)
								Expect(i.Next(ctx, 1*telem.Second+1)).To(BeTrue())
								Expect(i.Value().Count()).To(Equal(1))
								Expect(
									SeriesAt(i.Value(), 0),
								).To(MatchSeriesDataV[int64](13))
								Expect(
									SeriesAt(i.Value(), 0).TimeRange,
								).To(Equal((13 * telem.SecondTS).Range(14*telem.SecondTS + 1)))

								Expect(i.Next(ctx, 4*telem.Second)).To(BeTrue())
								Expect(i.Value().Count()).To(Equal(1))
								Expect(
									SeriesAt(i.Value(), 0),
								).To(MatchSeriesDataV[int64](15, 17))
								Expect(
									SeriesAt(i.Value(), 0).TimeRange,
								).To(Equal((14*telem.SecondTS + 1).Range(17*telem.SecondTS + 1)))

								Expect(i.Next(ctx, 1*telem.Second)).To(BeFalse())
								Expect(i.Close()).To(Succeed())
							})
							Specify(
								"Multiple Domain - Backward - view in discontinuity",
								func(ctx SpecContext) {
									// This test is to address an error where if an
									// iterator first moves to a discontinuity in the
									// index (no data), then moves to a view that
									// overlaps more than one domain, it is unable to
									// parse the first domain in the second view.
									By("Opening an iterator")
									i := MustSucceed(
										db.OpenIterator(
											unary.IteratorConfig{
												Bounds: telem.TimeRangeMax,
											},
										),
									)
									// 0  1  4  6 / 10  11  12 / 13  15  17
									// 0  1  4  6 / 10  11  12 / 13  15  17

									Expect(i.SeekLast(ctx)).To(BeTrue())
									// Open iterator view:
									// [10*telem.SecondTS+1, 17*telem.SecondTS+1)
									Expect(i.Prev(ctx, 7*telem.Second)).To(BeTrue())
									Expect(i.Valid()).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(2))
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](11, 12))
									Expect(
										SeriesAt(i.Value(), 0).TimeRange,
									).To(Equal((10*telem.SecondTS + 1).Range(12*telem.SecondTS + 1)))
									Expect(
										SeriesAt(i.Value(), 1),
									).To(MatchSeriesDataV[int64](13, 15, 17))
									Expect(
										SeriesAt(i.Value(), 1).TimeRange,
									).To(Equal((13 * telem.SecondTS).Range(17*telem.SecondTS + 1)))
									// Open iterator view:
									// [9*telem.SecondTS+1, 10*telem.SecondTS+1)
									Expect(i.Prev(ctx, 1*telem.Second)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(1))
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](10))
									Expect(
										SeriesAt(i.Value(), 0).TimeRange,
									).To(Equal((10 * telem.SecondTS).Range(10*telem.SecondTS + 1)))
									// Open iterator view:
									// [7*telem.SecondTS, 9*telem.SecondTS + 1)
									Expect(i.Prev(ctx, 2*telem.Second+1)).To(BeFalse())
									// Open iterator view:
									// [-1*telem.SecondTS, 7*telem.SecondTS)
									Expect(i.Prev(ctx, 8*telem.Second)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(1))
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](0, 1, 4, 6))
									Expect(
										SeriesAt(i.Value(), 0).TimeRange,
									).To(Equal((0 * telem.SecondTS).Range(6*telem.SecondTS + 1)))
									Expect(
										i.Prev(ctx, 1*telem.Nanosecond),
									).To(BeFalse())
									Expect(i.Close()).To(Succeed())
								},
							)
							Specify(
								"Multiple Domain - Backward - uneven crossing",
								func(ctx SpecContext) {
									// This test addresses the bug where if an iterator
									// reads a domain but does not read all of it,
									// the internal iterator still moves on to the
									// previous domain.
									By("Opening an iterator")
									i := MustSucceed(
										db.OpenIterator(unary.IteratorConfig{
											Bounds: (2 * telem.SecondTS).Range(
												15 * telem.SecondTS,
											),
										}),
									)

									// 0  1  || 4  6 / 10  11  12 / 13  || 15  17
									// 0  1  || 4  6 / 10  11  12 / 13  || 15  17

									Expect(i.SeekLast(ctx)).To(BeTrue())
									Expect(i.Valid()).To(BeFalse())

									// Current iterator view:
									// [11*telem.SecondTS, 15*telem.SecondTS)
									Expect(i.Prev(ctx, 4*telem.Second)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(2))
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](11, 12))
									Expect(
										SeriesAt(i.Value(), 0).TimeRange,
									).To(Equal((11 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
									Expect(
										SeriesAt(i.Value(), 1),
									).To(MatchSeriesDataV[int64](13))
									Expect(
										SeriesAt(i.Value(), 1).TimeRange,
									).To(Equal((13 * telem.SecondTS).Range(15 * telem.SecondTS)))

									// Current iterator view:
									// [4*telem.SecondTS, 11*telem.SecondTS)
									Expect(i.Prev(ctx, 7*telem.Second)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(2))
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](4, 6))
									Expect(
										SeriesAt(i.Value(), 0).TimeRange,
									).To(Equal((4 * telem.SecondTS).Range(6*telem.SecondTS + 1)))
									Expect(
										SeriesAt(i.Value(), 1),
									).To(MatchSeriesDataV[int64](10))
									Expect(
										SeriesAt(i.Value(), 1).TimeRange,
									).To(Equal((10 * telem.SecondTS).Range(11 * telem.SecondTS)))

									Expect(i.Prev(ctx, 1*telem.Second)).To(BeFalse())
									Expect(i.Valid()).To(BeFalse())

									Expect(i.Close()).To(Succeed())
								},
							)
							Specify("View is full domain", func(ctx SpecContext) {
								// This test tests that if a view is an entire domain,
								// the iterator will not move on to the next domain
								// unnecessarily.
								By("Opening an iterator")
								i := MustSucceed(
									db.OpenIterator(
										unary.IterRange(telem.TimeRangeMax),
									),
								)

								// 0  1  4  6 / 10  11  12 / 13  15  17
								// 0  1  4  6 / 10  11  12 / 13  15  17

								Expect(i.SeekLast(ctx)).To(BeTrue())
								Expect(i.Valid()).To(BeFalse())

								// Current iterator view:
								// [12*telem.SecondTS + 1, 17*telem.SecondTS + 1)
								Expect(i.Prev(ctx, 5*telem.Second)).To(BeTrue())
								Expect(i.Value().Count()).To(Equal(1))
								Expect(
									SeriesAt(i.Value(), 0),
								).To(MatchSeriesDataV[int64](13, 15, 17))
								Expect(
									SeriesAt(i.Value(), 0).TimeRange,
								).To(Equal((13 * telem.SecondTS).Range(17*telem.SecondTS + 1)))

								// Current iterator view:
								// [10*telem.SecondTS, 12*telem.SecondTS+1)
								Expect(i.Prev(ctx, 2*telem.Second+1)).To(BeTrue())
								Expect(i.Value().Count()).To(Equal(1))
								Expect(
									SeriesAt(i.Value(), 0),
								).To(MatchSeriesDataV[int64](10, 11, 12))
								Expect(
									SeriesAt(i.Value(), 0).TimeRange,
								).To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))

								Expect(i.Prev(ctx, 10*telem.Second)).To(BeTrue())
								Expect(i.Value().Count()).To(Equal(1))
								Expect(
									SeriesAt(i.Value(), 0),
								).To(MatchSeriesDataV[int64](0, 1, 4, 6))
								Expect(
									SeriesAt(i.Value(), 0).TimeRange,
								).To(Equal((0 * telem.SecondTS).Range(6*telem.SecondTS + 1)))

								Expect(i.Prev(ctx, 1*telem.Second)).To(BeFalse())
								Expect(i.Close()).To(Succeed())
							})
						})

						// The domain starts before its first sample, so neither end of
						// the chunk resolves to an exact index position. A bounds start
						// between two samples puts every chunk boundary between two
						// samples as well, and a forward chunk must end on the first
						// sample it leaves out, so the next chunk starts there.
						Specify(
							"Chunk ends on the first sample it leaves out",
							func(ctx SpecContext) {
								iw := MustSucceed(indexDB.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: telem.SecondTS,
									},
								))
								align, _ := MustSucceed2(iw.WriteUnless(
									ctx,
									telem.NewSeriesSecondsTSV(4, 6, 8, 10, 12),
									nil,
								))
								MustSucceed(iw.Commit(ctx))
								Expect(iw.Close(ctx)).To(Succeed())
								dw := MustSucceed(db.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: telem.SecondTS,
									},
								))
								MustSucceed2(dw.WriteAtUnless(
									ctx,
									telem.NewSeriesV[int64](0, 1, 2, 3, 4),
									align,
									unary.Stamps{},
									nil,
								))
								left, skipped := MustSucceed2(dw.CommitHeldUnless(
									ctx,
									12*telem.SecondTS+1,
									nil,
									nil,
								))
								Expect(left).To(BeFalse())
								Expect(skipped).To(BeFalse())
								Expect(dw.Close(ctx)).To(Succeed())
								iter := MustSucceed(
									db.OpenIterator(unary.IteratorConfig{
										Bounds: (4*telem.SecondTS + 1).
											Range(telem.TimeStampMax),
										AutoChunkSize: 2,
									}),
								)
								Expect(iter.SeekFirst(ctx)).To(BeTrue())
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](1, 2))
								Expect(iter.View()).To(Equal(
									(4*telem.SecondTS + 1).
										Range(10 * telem.SecondTS),
								))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](3, 4))
								Expect(iter.View()).To(Equal(
									(10 * telem.SecondTS).
										Range(12*telem.SecondTS + 1),
								))
								Expect(iter.Next(ctx, unary.AutoSpan)).To(BeFalse())
								Expect(iter.Close()).To(Succeed())
							},
						)

						// Backward, a chunk closes on the first sample it holds. Its
						// view start is that sample, so it abuts the chunk before it
						// without repeating a sample across the boundary.
						Specify(
							"Chunk starts on the first sample it holds",
							func(ctx SpecContext) {
								Expect(unary.Write(
									ctx,
									indexDB,
									4*telem.SecondTS,
									telem.NewSeriesSecondsTSV(4, 6, 8, 10, 12),
								)).To(Succeed())
								Expect(unary.Write(
									ctx,
									db,
									4*telem.SecondTS,
									telem.NewSeriesV[int64](0, 1, 2, 3, 4),
								)).To(Succeed())
								iter := MustSucceed(
									db.OpenIterator(unary.IteratorConfig{
										Bounds: telem.SecondTS.
											Range(telem.TimeStampMax),
										AutoChunkSize: 2,
									}),
								)
								Expect(iter.SeekLast(ctx)).To(BeTrue())
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](3, 4))
								Expect(iter.View()).To(Equal(
									(10 * telem.SecondTS).
										Range(12*telem.SecondTS + 1),
								))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](1, 2))
								Expect(iter.View()).To(Equal(
									(6 * telem.SecondTS).Range(10 * telem.SecondTS),
								))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](0))
								Expect(iter.View()).To(Equal(
									(4 * telem.SecondTS).Range(6 * telem.SecondTS),
								))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeFalse())
								Expect(iter.Close()).To(Succeed())
							},
						)

						// A chunk that consumes a domain exactly leaves the iterator on
						// a domain starting at the next view's end. Reading backward
						// must step over it instead of reading it twice.
						Specify(
							"Prev steps over a domain the chunk before it consumed",
							func(ctx SpecContext) {
								Expect(unary.Write(
									ctx,
									indexDB,
									1*telem.SecondTS,
									telem.NewSeriesSecondsTSV(1, 2, 3),
								)).To(Succeed())
								Expect(unary.Write(
									ctx,
									db,
									1*telem.SecondTS,
									telem.NewSeriesV[int64](0, 1, 2),
								)).To(Succeed())
								Expect(unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(10, 11, 12),
								)).To(Succeed())
								Expect(unary.Write(
									ctx,
									db,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](3, 4, 5),
								)).To(Succeed())
								iter := MustSucceed(
									db.OpenIterator(unary.IteratorConfig{
										Bounds: telem.SecondTS.
											Range(20 * telem.SecondTS),
										AutoChunkSize: 3,
									}),
								)
								Expect(iter.SeekLast(ctx)).To(BeTrue())
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](3, 4, 5))
								Expect(iter.View()).To(Equal(
									(10 * telem.SecondTS).
										Range(12*telem.SecondTS + 1),
								))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
								Expect(
									SeriesAt(iter.Value(), 0),
								).To(MatchSeriesDataV[int64](0, 1, 2))
								Expect(iter.View()).To(Equal(
									telem.SecondTS.Range(10 * telem.SecondTS),
								))
								Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeFalse())
								Expect(iter.Close()).To(Succeed())
							},
						)

						// openFaulty writes five samples through a fault-injecting file
						// system and opens an iterator over them with a chunk of two.
						openFaulty := func(
							ctx SpecContext,
						) (*FaultyFS, *unary.DB, *unary.Iterator) {
							GinkgoHelper()
							faulty := WrapFaultyFS(openFS())
							faultyIndexDB := MustOpen(unary.Open(ctx, unary.Config{
								FS: MustSucceed(faulty.Sub("index")),
								Channel: channel.Channel{
									Key:      index,
									DataType: telem.TimestampT,
									IsIndex:  true,
									Index:    index,
								},
								Instrumentation: PanicLogger(),
							}))
							faultyDB := MustOpen(unary.Open(ctx, unary.Config{
								FS: MustSucceed(faulty.Sub("data")),
								Channel: channel.Channel{
									Key:      data,
									DataType: telem.Int64T,
									Index:    index,
								},
								Instrumentation: PanicLogger(),
							}))
							faultyDB.SetIndex(faultyIndexDB.Index())
							Expect(unary.Write(
								ctx,
								faultyIndexDB,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
							)).To(Succeed())
							Expect(unary.Write(
								ctx,
								faultyDB,
								10*telem.SecondTS,
								telem.NewSeriesV[int64](0, 1, 2, 3, 4),
							)).To(Succeed())
							return faulty, faultyDB, MustSucceed(
								faultyDB.OpenIterator(unary.IteratorConfig{
									Bounds:        telem.TimeRangeMax,
									AutoChunkSize: 2,
								}),
							)
						}

						// A file system fault mid-chunk must stop the read and surface
						// through Error and Close. Dropping it would leave a short
						// chunk that looks exactly like the end of the data.
						DescribeTable(
							"should report a file system fault during an auto-span read",
							func(ctx SpecContext, forward bool) {
								faulty, _, iter := openFaulty(ctx)
								if forward {
									Expect(iter.SeekFirst(ctx)).To(BeTrue())
								} else {
									Expect(iter.SeekLast(ctx)).To(BeTrue())
								}
								faulty.SetOptions(WithFailReadAt())
								if forward {
									Expect(
										iter.Next(ctx, unary.AutoSpan),
									).To(BeFalse())
								} else {
									Expect(
										iter.Prev(ctx, unary.AutoSpan),
									).To(BeFalse())
								}
								Expect(iter.Error()).To(MatchError(ErrFault))
								Expect(iter.Close()).To(MatchError(ErrFault))
								Expect(iter.Close()).To(Succeed())
							},
							Entry("forward", true),
							Entry("backward", false),
						)

						It("should close cleanly once a seek clears the fault", func(
							ctx SpecContext,
						) {
							faulty, _, iter := openFaulty(ctx)
							Expect(iter.SeekFirst(ctx)).To(BeTrue())
							faulty.SetOptions(WithFailReadAt())
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeFalse())
							faulty.SetOptions()
							Expect(iter.SeekFirst(ctx)).To(BeTrue())
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
							Expect(iter.Close()).To(Succeed())
						})

						It("should keep the fault through MoveTo", func(
							ctx SpecContext,
						) {
							faulty, _, iter := openFaulty(ctx)
							Expect(iter.SeekFirst(ctx)).To(BeTrue())
							faulty.SetOptions(WithFailReadAt())
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeFalse())
							faulty.SetOptions()
							iter.MoveTo(ctx, 10*telem.SecondTS)
							Expect(iter.Error()).To(MatchError(ErrFault))
							Expect(iter.Close()).To(MatchError(ErrFault))
						})

						It("should prefix a Read fault with the channel once", func(
							ctx SpecContext,
						) {
							faulty, db, iter := openFaulty(ctx)
							Expect(iter.Close()).To(Succeed())
							faulty.SetOptions(WithFailReadAt())
							prefix := fmt.Sprintf("channel <%d>:", data)
							Expect(
								ReadUnary(ctx, db, telem.TimeRangeMax),
							).Error().
								To(SatisfyAll(
									MatchError(ErrFault),
									MatchError(HavePrefix(prefix)),
									MatchError(
										Not(ContainSubstring(prefix+" "+prefix)),
									),
								))
						})

						DescribeTable(
							"should report a file system fault during the index "+
								"lookup of a seek",
							func(
								ctx SpecContext,
								seek func(
									*unary.Iterator,
									context.Context,
									telem.TimeStamp,
								) bool,
							) {
								faulty, _, iter := openFaulty(ctx)
								faulty.SetOptions(WithFailReadAt())
								Expect(seek(iter, ctx, 12*telem.SecondTS)).To(BeFalse())
								Expect(iter.Error()).To(MatchError(ErrFault))
								Expect(iter.Close()).To(MatchError(ErrFault))
								Expect(iter.Close()).To(Succeed())
							},
							Entry("SeekLE", (*unary.Iterator).SeekLE),
							Entry("SeekGE", (*unary.Iterator).SeekGE),
						)
					})
				})

				Describe("Regressions", func() {
					DescribeTable(
						"Should read nothing outside the bounds after a seek to a "+
							"stamp outside them, in a domain that holds the stamp",
						func(
							ctx SpecContext,
							seek func(context.Context, *unary.Iterator) bool,
							move func(*unary.Iterator, context.Context, telem.TimeSpan) bool,
							span telem.TimeSpan,
							found bool,
						) {
							stamps := make([]telem.TimeStamp, 100)
							for i := range stamps {
								stamps[i] = telem.TimeStamp(i + 1)
							}
							Expect(unary.Write(
								ctx,
								indexDB,
								telem.SecondTS,
								telem.NewSeriesSecondsTSV(stamps...),
							)).To(Succeed())
							iter := MustOpen(indexDB.OpenIterator(unary.IteratorConfig{
								Bounds: telem.TimeRangeMax,
							}))
							iter.SetBounds(
								(40 * telem.SecondTS).Range(50 * telem.SecondTS),
							)
							Expect(seek(ctx, iter)).To(Equal(found))
							Expect(move(iter, ctx, span)).To(BeFalse())
							Expect(iter.Error()).To(Succeed())
						},
						Entry(
							"SeekLE after the end, then Next, with an auto span",
							func(ctx context.Context, i *unary.Iterator) bool {
								return i.SeekLE(ctx, 80*telem.SecondTS)
							},
							(*unary.Iterator).Next,
							unary.AutoSpan,
							true,
						),
						Entry(
							"SeekLE after the end, then Next, with a fixed span",
							func(ctx context.Context, i *unary.Iterator) bool {
								return i.SeekLE(ctx, 80*telem.SecondTS)
							},
							(*unary.Iterator).Next,
							telem.Second,
							true,
						),
						Entry(
							"SeekGE before the start, then Prev, with an auto span",
							func(ctx context.Context, i *unary.Iterator) bool {
								return i.SeekGE(ctx, 20*telem.SecondTS)
							},
							(*unary.Iterator).Prev,
							unary.AutoSpan,
							true,
						),
						Entry(
							"SeekGE before the start, then Prev, with a fixed span",
							func(ctx context.Context, i *unary.Iterator) bool {
								return i.SeekGE(ctx, 20*telem.SecondTS)
							},
							(*unary.Iterator).Prev,
							telem.Second,
							true,
						),
						Entry(
							"SeekGE after the end, then Next, with an auto span",
							func(ctx context.Context, i *unary.Iterator) bool {
								return i.SeekGE(ctx, 80*telem.SecondTS)
							},
							(*unary.Iterator).Next,
							unary.AutoSpan,
							false,
						),
						Entry(
							"SeekGE after the end, then Next, with a fixed span",
							func(ctx context.Context, i *unary.Iterator) bool {
								return i.SeekGE(ctx, 80*telem.SecondTS)
							},
							(*unary.Iterator).Next,
							telem.Second,
							false,
						),
						Entry(
							"SeekLE before the start, then Prev, with an auto span",
							func(ctx context.Context, i *unary.Iterator) bool {
								return i.SeekLE(ctx, 20*telem.SecondTS)
							},
							(*unary.Iterator).Prev,
							unary.AutoSpan,
							false,
						),
						Entry(
							"SeekLE before the start, then Prev, with a fixed span",
							func(ctx context.Context, i *unary.Iterator) bool {
								return i.SeekLE(ctx, 20*telem.SecondTS)
							},
							(*unary.Iterator).Prev,
							telem.Second,
							false,
						),
						Entry(
							"SeekGE at the end, then Next, with an auto span",
							func(ctx context.Context, i *unary.Iterator) bool {
								return i.SeekGE(ctx, 50*telem.SecondTS)
							},
							(*unary.Iterator).Next,
							unary.AutoSpan,
							false,
						),
						Entry(
							"SeekGE at the end, then Next, with a fixed span",
							func(ctx context.Context, i *unary.Iterator) bool {
								return i.SeekGE(ctx, 50*telem.SecondTS)
							},
							(*unary.Iterator).Next,
							telem.Second,
							false,
						),
					)

					// A data domain must take the alignment of the index domain that it
					// aligns with. Write a domain to an index:
					//
					// idx [1, 2, 3, 4]
					//
					// this domain has alignment (0d0p - 0d3p). Write another domain to
					// the index:
					//
					// idx [1, 2, 3, 4] [5, 6, 7, 8]
					//
					// the new domain has alignment (1d0p - 1d3p). Then write to a data
					// channel aligned at the second domain:
					//
					// idx  [1, 2, 3, 4] [5, 6, 7, 8]
					// data              [8, 9, 10, 11]
					//
					// The data domain is the first domain of its channel, but it must
					// have the alignment of the index domain, (1d0p - 1d3p), not
					// (0d0p - 0d3p).
					It(
						"Should correctly define the alignment of a series when a domain has already been written to the index channel",
						func(ctx SpecContext) {
							Expect(
								unary.Write(
									ctx,
									indexDB,
									6*telem.SecondTS,
									telem.NewSeriesSecondsTSV(
										6,
										7,
										8,
										9,
										10,
										11,
										12,
										13,
										14,
										15,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									indexDB,
									20*telem.SecondTS,
									telem.NewSeriesSecondsTSV(
										20,
										21,
										22,
										23,
										24,
										25,
										26,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									db,
									20*telem.SecondTS,
									telem.NewSeriesV[int64](8, 9, 10, 11, 12, 13, 14),
								),
							).To(Succeed())
							iter := MustSucceed(db.OpenIterator(unary.IteratorConfig{
								Bounds: (20 * telem.SecondTS).SpanRange(
									15 * telem.Second,
								),
								AutoChunkSize: 3,
							}))
							defer func() {
								Expect(iter.Close()).To(Succeed())
							}()
							Expect(iter.SeekFirst(ctx)).To(BeTrue())
							Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
							fr := iter.Value()
							Expect(fr.Len()).To(Equal(int64(3)))
							s := SeriesAt(fr, 0)
							Expect(s.Alignment).To(Equal(telem.NewAlignment(1, 0)))
						},
					)

					// This test case is added due to a behavior change in the iterator.
					// Originally, when SeekGE finds a domain that is greater than the
					// provided timestamp but does not contain it, it leaves the
					// iterator's view at the provided timestamp. For example, if the
					// domains are [0-5] [10-15] [25-30], and we seekGE(20), the
					// iterator's view is set at 20, meaning when we call next(3), we
					// would read from [20, 23), resulting in a false next call. This is
					// confusing for the caller since a next call following a seek call
					// should read data, in this case, from [25, 28).
					//
					// A similar behavior adjustment is put in place for SeekLE as well.
					It(
						"Should bound an iterator's view to a sought domain",
						func(ctx SpecContext) {
							Expect(
								unary.Write(
									ctx,
									indexDB,
									0*telem.SecondTS,
									telem.NewSeriesSecondsTSV(0, 1, 2, 3, 4, 5),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(10, 11, 12, 13),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									indexDB,
									15*telem.SecondTS,
									telem.NewSeriesSecondsTSV(15, 16, 17),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									db,
									0*telem.SecondTS,
									telem.NewSeriesV[int64](0, 1, 2, 3, 4, 5),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									db,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](10, 11, 12, 13),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									db,
									15*telem.SecondTS,
									telem.NewSeriesV[int64](15, 16, 17),
								),
							).To(Succeed())

							i := MustSucceed(
								db.OpenIterator(
									unary.IteratorConfig{Bounds: telem.TimeRangeMax},
								),
							)
							Expect(i.SeekLE(ctx, 9*telem.SecondTS)).To(BeTrue())
							Expect(i.Prev(ctx, 3*telem.Second)).To(BeTrue())
							Expect(
								SeriesAt(i.Value(), 0),
							).To(MatchSeriesDataV[int64](3, 4, 5))

							Expect(i.SeekGE(ctx, 7*telem.SecondTS)).To(BeTrue())
							Expect(i.Next(ctx, 2*telem.Second)).To(BeTrue())
							Expect(
								SeriesAt(i.Value(), 0),
							).To(MatchSeriesDataV[int64](10, 11))

							Expect(i.Close()).To(Succeed())
						},
					)
					It(
						"Should split a data domain at the index boundary it spans",
						func(ctx SpecContext) {
							var (
								iKey     = GenerateChannelKey()
								dbKey    = GenerateChannelKey()
								indexDB2 = MustOpen(unary.Open(ctx, unary.Config{
									FS: MustSucceed(
										fs.Sub(strconv.Itoa(int(iKey))),
									),
									Channel: channel.Channel{
										Key:      iKey,
										DataType: telem.TimestampT,
										IsIndex:  true,
										Index:    iKey,
									},
									Instrumentation: PanicLogger(),
									FileSize:        40 * telem.Byte,
								}))
								dataDB2 = MustSucceed(unary.Open(ctx, unary.Config{
									FS: MustSucceed(
										fs.Sub(strconv.Itoa(int(dbKey))),
									),
									Channel: channel.Channel{
										Key:      dbKey,
										DataType: telem.Int64T,
										Index:    iKey,
									},
									Instrumentation: PanicLogger(),
									FileSize:        40 * telem.Byte,
								}))
							)
							dataDB2.SetIndex(indexDB2.Index())
							w := MustSucceed(
								indexDB2.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: 10 * telem.SecondTS,
									},
								),
							)
							MustSucceed2(
								w.WriteUnless(
									ctx,
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
									nil,
								),
							)
							MustSucceed(w.Commit(ctx))
							MustSucceed2(
								w.WriteUnless(
									ctx,
									telem.NewSeriesSecondsTSV(16, 17, 18, 19, 20),
									nil,
								),
							)
							MustSucceed(w.Commit(ctx))
							Expect(w.Close(ctx)).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									dataDB2,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](
										10,
										11,
										12,
										13,
										14,
										15,
										16,
										17,
										18,
										19,
										20,
									),
								),
							).To(Succeed())
							i := MustSucceed(
								dataDB2.OpenIterator(
									unary.IteratorConfig{
										Bounds:        telem.TimeRangeMax,
										AutoChunkSize: 8,
									},
								),
							)
							Expect(i.SeekFirst(ctx)).To(BeTrue())
							Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
							Expect(i.Value().Count()).To(Equal(2))
							v := i.Value()
							first, second := SeriesAt(v, 0), SeriesAt(v, 1)
							Expect(first).To(MatchSeriesDataV[int64](
								10, 11, 12, 13, 14, 15,
							))
							Expect(first.Alignment).To(Equal(telem.NewAlignment(0, 0)))
							Expect(second).To(MatchSeriesDataV[int64](16, 17))
							Expect(second.Alignment).To(Equal(telem.NewAlignment(1, 0)))
							Expect(
								first.TimeRange.End,
							).To(Equal(second.TimeRange.Start))
							Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
							Expect(
								SeriesAt(i.Value(), 0),
							).To(MatchSeriesDataV[int64](18, 19, 20))
							Expect(
								SeriesAt(i.Value(), 0).Alignment,
							).To(Equal(telem.NewAlignment(1, 2)))
							Expect(i.Close()).To(Succeed())

							Expect(dataDB2.Close()).To(Succeed())
							Expect(indexDB2.Close()).To(Succeed())
						},
					)

					Context("Cut-off domain on index channel", func() {
						var (
							iKey     cesium.ChannelKey
							indexDB2 *unary.DB
						)
						BeforeEach(func(ctx SpecContext) {
							iKey = GenerateChannelKey()
							indexDB2 = MustOpen(unary.Open(ctx, unary.Config{
								FS: MustSucceed(fs.Sub("index3")),
								Channel: channel.Channel{
									Key:      iKey,
									DataType: telem.TimestampT,
									IsIndex:  true,
									Index:    iKey,
								},
								Instrumentation: PanicLogger(),
								FileSize:        40 * telem.Byte,
							}))
							w := MustSucceed(
								indexDB2.OpenWriter(
									ctx,
									unary.WriterConfig{
										Start: 10 * telem.SecondTS,
									},
								),
							)
							MustSucceed2(
								w.WriteUnless(
									ctx,
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
									nil,
								),
							)
							MustSucceed(w.Commit(ctx))
							MustSucceed2(
								w.WriteUnless(
									ctx,
									telem.NewSeriesSecondsTSV(
										16,
										17,
										18,
										19,
										20,
										21,
										22,
										23,
									),
									nil,
								),
							)
							MustSucceed(w.Commit(ctx))
							Expect(w.Close(ctx)).To(Succeed())
						})
						// The following regression test is used to assert that upon
						// reading the second auto-span in a domain that begins with an
						// inexact start (cut off), the iterator behaves properly. The
						// broken behavior was that it was unable to find the correct
						// start/end approximations due to the inexact start.
						It(
							"Should auto-span with a cut-off domain",
							func(ctx SpecContext) {
								i := MustSucceed(
									indexDB2.OpenIterator(
										unary.IteratorConfig{
											Bounds:        telem.TimeRangeMax,
											AutoChunkSize: 7,
										},
									),
								)
								Expect(i.SeekFirst(ctx)).To(BeTrue())
								Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
								Expect(
									SeriesAt(i.Value(), 0).Data,
								).To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15).Data))
								Expect(
									SeriesAt(i.Value(), 1).Data,
								).To(Equal(telem.NewSeriesSecondsTSV(16).Data))
								Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
								Expect(
									SeriesAt(i.Value(), 0).Data,
								).To(Equal(telem.NewSeriesSecondsTSV(17, 18, 19, 20, 21, 22, 23).Data))
								Expect(i.Close()).To(Succeed())
							},
						)

						// The following regression test is used to assert that upon
						// reading the second auto-span in a domain that begins with an
						// inexact start (cut off), the iterator behaves properly. The
						// broken behavior was that it was unable to find the correct
						// start/end approximations due to the inexact start.
						It(
							"Should call next properly with a cut-off domain",
							func(ctx SpecContext) {
								i := MustSucceed(
									indexDB2.OpenIterator(
										unary.IteratorConfig{
											Bounds:        telem.TimeRangeMax,
											AutoChunkSize: 7,
										},
									),
								)
								Expect(i.SeekFirst(ctx)).To(BeTrue())
								Expect(i.Next(ctx, 7*telem.Second)).To(BeTrue())
								Expect(
									SeriesAt(i.Value(), 0).Data,
								).To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15).Data))
								Expect(
									SeriesAt(i.Value(), 1).Data,
								).To(Equal(telem.NewSeriesSecondsTSV(16).Data))
								Expect(i.Next(ctx, 3*telem.Second)).To(BeTrue())
								Expect(
									SeriesAt(i.Value(), 0).Data,
								).To(Equal(telem.NewSeriesSecondsTSV(17, 18, 19).Data))
								Expect(i.Next(ctx, 4*telem.Second)).To(BeTrue())
								Expect(
									SeriesAt(i.Value(), 0).Data,
								).To(Equal(telem.NewSeriesSecondsTSV(20, 21, 22, 23).Data))
								Expect(i.Close()).To(Succeed())

								Expect(indexDB2.Close()).To(Succeed())
							},
						)

						It(
							"Should call prev properly with a cut-off domain",
							func(ctx SpecContext) {
								i := MustSucceed(
									indexDB2.OpenIterator(
										unary.IteratorConfig{
											Bounds:        telem.TimeRangeMax,
											AutoChunkSize: 7,
										},
									),
								)
								Expect(i.SeekLast(ctx)).To(BeTrue())
								Expect(i.Prev(ctx, 9*telem.Second)).To(BeTrue())
								Expect(
									SeriesAt(i.Value(), 0).Data,
								).To(Equal(telem.NewSeriesSecondsTSV(15).Data))
								Expect(
									SeriesAt(i.Value(), 1).Data,
								).To(Equal(telem.NewSeriesSecondsTSV(16, 17, 18, 19, 20, 21, 22, 23).Data))
								Expect(i.Prev(ctx, 2*telem.Second)).To(BeTrue())
								Expect(
									SeriesAt(i.Value(), 0).Data,
								).To(Equal(telem.NewSeriesSecondsTSV(13, 14).Data))
								Expect(i.Prev(ctx, 3*telem.Second)).To(BeTrue())
								Expect(
									SeriesAt(i.Value(), 0).Data,
								).To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12).Data))
								Expect(i.Close()).To(Succeed())

								Expect(indexDB2.Close()).To(Succeed())
							},
						)
					})
				})
				Describe(
					"A read across a delete and a write of the domain it loaded",
					func() {
						const half = 500 * telem.MillisecondTS
						Context("Of a data channel", func() {
							BeforeEach(func(ctx SpecContext) {
								Expect(unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(
										10,
										11,
										12,
										13,
										14,
										15,
										16,
										17,
										18,
										19,
									),
								)).To(Succeed())
							})
							rewrite := func(ctx context.Context, tr telem.TimeRange) {
								GinkgoHelper()
								Expect(deleteRange(ctx, db, tr)).To(Succeed())
								Expect(unary.Write(
									ctx,
									db,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](
										100,
										101,
										102,
										103,
										104,
										105,
										106,
										107,
										108,
										109,
									),
								)).To(Succeed())
							}

							DescribeTable(
								"Should read on a chunk move the new samples past the "+
									"old samples that a chunk move read to the end",
								func(
									ctx SpecContext,
									start telem.TimeStamp,
									prev bool,
									want []int64,
								) {
									Expect(unary.Write(
										ctx,
										db,
										start,
										telem.NewSeriesV[int64](1, 2, 3, 4, 5),
									)).To(Succeed())
									i := MustSucceed(
										db.OpenIterator(
											unary.IterRange(telem.TimeRangeMax),
										),
									)
									seek, move := i.SeekFirst, i.Next
									if prev {
										seek, move = i.SeekLast, i.Prev
									}
									Expect(seek(ctx)).To(BeTrue())
									Expect(move(ctx, unary.AutoSpan)).To(BeTrue())
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](1, 2, 3, 4, 5))
									rewrite(ctx, start.SpanRange(5*telem.Second))
									Expect(move(ctx, unary.AutoSpan)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(1))
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV(want...))
									Expect(move(ctx, unary.AutoSpan)).To(BeFalse())
									Expect(i.Close()).To(Succeed())
								},
								Entry(
									"forward",
									10*telem.SecondTS,
									false,
									[]int64{105, 106, 107, 108, 109},
								),
								Entry(
									"backward",
									15*telem.SecondTS,
									true,
									[]int64{100, 101, 102, 103, 104},
								),
							)

							It(
								"Should read on Next the old samples, then the new samples "+
									"after them",
								func(ctx SpecContext) {
									Expect(unary.Write(
										ctx,
										db,
										10*telem.SecondTS,
										telem.NewSeriesV[int64](1, 2, 3, 4, 5),
									)).To(Succeed())
									i := MustSucceed(
										db.OpenIterator(
											unary.IterRange(telem.TimeRangeMax),
										),
									)
									Expect(i.SeekFirst(ctx)).To(BeTrue())
									Expect(i.Next(ctx, 3*telem.Second)).To(BeTrue())
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](1, 2, 3))
									rewrite(
										ctx,
										(10 * telem.SecondTS).Range(15*telem.SecondTS),
									)
									Expect(i.Next(ctx, 3*telem.Second)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(2))
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](4, 5))
									Expect(
										SeriesAt(i.Value(), 1),
									).To(MatchSeriesDataV[int64](105))
									Expect(i.Next(ctx, 5*telem.Second)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(1))
									Expect(SeriesAt(i.Value(), 0)).To(
										MatchSeriesDataV[int64](106, 107, 108, 109),
									)
									Expect(i.Close()).To(Succeed())
								},
							)

							It(
								"Should read on Prev the old samples, then the new samples "+
									"before them",
								func(ctx SpecContext) {
									Expect(unary.Write(
										ctx,
										db,
										15*telem.SecondTS,
										telem.NewSeriesV[int64](6, 7, 8, 9, 10),
									)).To(Succeed())
									i := MustSucceed(
										db.OpenIterator(
											unary.IterRange(telem.TimeRangeMax),
										),
									)
									Expect(i.SeekLast(ctx)).To(BeTrue())
									Expect(i.Prev(ctx, 3*telem.Second)).To(BeTrue())
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](8, 9, 10))
									rewrite(
										ctx,
										(15 * telem.SecondTS).Range(
											19*telem.SecondTS+1,
										),
									)
									Expect(i.Prev(ctx, 3*telem.Second)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(2))
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](104))
									Expect(
										SeriesAt(i.Value(), 1),
									).To(MatchSeriesDataV[int64](6, 7))
									Expect(i.Prev(ctx, 5*telem.Second)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(1))
									Expect(SeriesAt(i.Value(), 0)).To(
										MatchSeriesDataV[int64](100, 101, 102, 103),
									)
									Expect(i.Close()).To(Succeed())
								},
							)
						})

						Context("Of a data channel and its clock", func() {
							var (
								held *holdFS
								// release ends the hold of held.
								release func()
							)
							BeforeEach(func(ctx SpecContext) {
								held = &holdFS{
									FS:      MustSucceed(fs.Sub("collected")),
									name:    "1.domain",
									reached: make(chan struct{}),
									release: make(chan struct{}),
								}
								release = sync.OnceFunc(func() { close(held.release) })
								DeferCleanup(release)
								// Each write of the clock fills a file of its own, and
								// the clock collects any deleted bytes, so that garbage
								// collection removes the old stamps.
								indexDB = MustOpen(unary.Open(ctx, unary.Config{
									FS: held,
									Channel: channel.Channel{
										Key:      index,
										DataType: telem.TimestampT,
										IsIndex:  true,
										Index:    index,
									},
									FileSize:        80 * telem.Byte,
									GCThreshold:     math.SmallestNonzeroFloat32,
									Instrumentation: PanicLogger(),
								}))
								db.SetIndex(indexDB.Index())
								Expect(unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(
										10, 11, 12, 13, 14, 15, 16, 17, 18, 19,
									),
								)).To(Succeed())
								Expect(unary.Write(
									ctx,
									db,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](
										0,
										1,
										2,
										3,
										4,
										5,
										6,
										7,
										8,
										9,
									),
								)).To(Succeed())
							})
							// rewrite deletes the data and the clock from 10 s to 20 s,
							// then writes ten stamps 2 s apart from start seconds, with
							// the samples 100 to 109 when data is true.
							rewrite := func(ctx context.Context, start int, data bool) {
								GinkgoHelper()
								tr := (10 * telem.SecondTS).Range(20 * telem.SecondTS)
								Expect(deleteRange(ctx, db, tr)).To(Succeed())
								Expect(deleteRange(ctx, indexDB, tr)).To(Succeed())
								stamps := make([]telem.TimeStamp, 10)
								for k := range stamps {
									stamps[k] = telem.TimeStamp(start + 2*k)
								}
								at := telem.TimeStamp(start) * telem.SecondTS
								Expect(unary.Write(
									ctx,
									indexDB,
									at,
									telem.NewSeriesSecondsTSV(stamps...),
								)).To(Succeed())
								if data {
									Expect(unary.Write(
										ctx,
										db,
										at,
										telem.NewSeriesV[int64](
											100, 101, 102, 103, 104,
											105, 106, 107, 108, 109,
										),
									)).To(Succeed())
								}
							}
							// values returns the samples of the frame of i.
							values := func(i *unary.Iterator) []int64 {
								GinkgoHelper()
								var v []int64
								for s := range i.Value().Series() {
									v = append(v, s.Unmarshal[int64]()...)
								}
								return v
							}
							open := func(chunk int64) *unary.Iterator {
								GinkgoHelper()
								cfg := unary.IterRange(telem.TimeRangeMax)
								cfg.AutoChunkSize = chunk
								return MustSucceed(db.OpenIterator(cfg))
							}
							DescribeTable(
								"Should read the loaded domain with its own stamps after "+
									"a rewrite of the data and the clock, then the new "+
									"samples past it",
								func(
									ctx SpecContext,
									prev bool,
									chunk int64,
									span telem.TimeSpan,
									start int,
									data bool,
									want [][]int64,
								) {
									i := open(chunk)
									seek, move := i.SeekFirst, i.Next
									if prev {
										seek, move = i.SeekLast, i.Prev
									}
									Expect(seek(ctx)).To(BeTrue())
									for k, w := range want {
										Expect(move(ctx, span)).To(BeTrue())
										Expect(values(i)).To(Equal(w))
										if k == 0 {
											rewrite(ctx, start, data)
										}
									}
									Expect(move(ctx, span)).To(BeFalse())
									Expect(i.Error()).To(Succeed())
									Expect(i.Close()).To(Succeed())
								},
								Entry(
									"on Next by chunks that stop inside the domain",
									false, int64(5), unary.AutoSpan, 10, true,
									[][]int64{
										{0, 1, 2, 3, 4},
										{5, 6, 7, 8, 9},
										{105, 106, 107, 108, 109},
									},
								),
								Entry(
									"on Next by a chunk that ends on the end of the domain",
									false,
									int64(10),
									unary.AutoSpan,
									10,
									true,
									[][]int64{
										{0, 1, 2, 3, 4, 5, 6, 7, 8, 9},
										{105, 106, 107, 108, 109},
									},
								),
								Entry(
									"on Next by spans",
									false, int64(1e5), 5*telem.Second, 10, true,
									[][]int64{
										{0, 1, 2, 3, 4},
										{5, 6, 7, 8, 9},
										{105, 106, 107},
										{108, 109},
									},
								),
								Entry(
									"on Prev by chunks that stop inside the domain",
									true, int64(5), unary.AutoSpan, 1, true,
									[][]int64{
										{5, 6, 7, 8, 9},
										{0, 1, 2, 3, 4},
										{100, 101, 102, 103, 104},
									},
								),
								Entry(
									"on Prev by a chunk that ends on the start of the domain",
									true,
									int64(10),
									unary.AutoSpan,
									1,
									true,
									[][]int64{
										{0, 1, 2, 3, 4, 5, 6, 7, 8, 9},
										{100, 101, 102, 103, 104},
									},
								),
								Entry(
									"on Prev by spans",
									true, int64(1e5), 5*telem.Second, 1, true,
									[][]int64{
										{5, 6, 7, 8, 9},
										{0, 1, 2, 3, 4},
										{102, 103, 104},
										{100, 101},
									},
								),
								Entry(
									"on Next after a rewrite of the clock alone",
									false, int64(5), unary.AutoSpan, 10, false,
									[][]int64{{0, 1, 2, 3, 4}, {5, 6, 7, 8, 9}},
								),
								Entry(
									"on Prev after a rewrite of the clock alone",
									true, int64(5), unary.AutoSpan, 1, false,
									[][]int64{{5, 6, 7, 8, 9}, {0, 1, 2, 3, 4}},
								),
							)
							It(
								"Should not give a reader that loaded after a rewrite the "+
									"stamps that a shared cache holds from before it",
								func(ctx SpecContext) {
									cfg := unary.IterRange(telem.TimeRangeMax)
									cfg.AutoChunkSize, cfg.Cache = 5, newCache()
									a := MustSucceed(db.OpenIterator(cfg))
									Expect(a.SeekFirst(ctx)).To(BeTrue())
									Expect(a.Next(ctx, unary.AutoSpan)).To(BeTrue())
									Expect(values(a)).To(Equal([]int64{0, 1, 2, 3, 4}))
									rewrite(ctx, 10, true)
									b := MustSucceed(db.OpenIterator(cfg))
									Expect(b.SeekFirst(ctx)).To(BeTrue())
									Expect(b.Next(ctx, unary.AutoSpan)).To(BeTrue())
									Expect(values(b)).To(
										Equal([]int64{100, 101, 102, 103, 104}),
									)
									Expect(b.View()).To(Equal(
										(10 * telem.SecondTS).Range(
											20 * telem.SecondTS,
										),
									))
									Expect(a.Close()).To(Succeed())
									Expect(b.Close()).To(Succeed())
								},
							)
							It(
								"Should read the loaded domain with its own stamps when a "+
									"delete and a write of the data and the clock land "+
									"during a lookup",
								func(ctx SpecContext) {
									i := open(5)
									Expect(i.SeekFirst(ctx)).To(BeTrue())
									Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
									held.armed.Store(true)
									moved := make(chan bool, 1)
									go func() {
										defer GinkgoRecover()
										moved <- i.Next(ctx, unary.AutoSpan)
									}()
									Eventually(held.reached).Should(BeClosed())
									rewrite(ctx, 10, true)
									release()
									Eventually(moved).Should(Receive(BeTrue()))
									loaded := (15 * telem.SecondTS).Range(
										19*telem.SecondTS + 1,
									)
									Expect(i.View()).To(Equal(loaded))
									var stamps []telem.TimeRange
									for s := range i.Value().Series() {
										stamps = append(stamps, s.TimeRange)
									}
									Expect(stamps).To(Equal([]telem.TimeRange{loaded}))
									Expect(values(i)).To(Equal([]int64{5, 6, 7, 8, 9}))
									Expect(i.Close()).To(Succeed())
								},
							)
							It(
								"Should read the rest of a loaded string domain once, "+
									"after a rewrite with the same stamps and shorter "+
									"strings",
								func(ctx SpecContext) {
									strings := MustOpen(unary.Open(ctx, unary.Config{
										FS: MustSucceed(fs.Sub("strings")),
										Channel: channel.Channel{
											Key:      GenerateChannelKey(),
											DataType: telem.StringT,
											Index:    index,
										},
										Instrumentation: PanicLogger(),
									}))
									strings.SetIndex(indexDB.Index())
									// write writes one string to each stamp from 10 s
									// to 19 s, the version and the stamp joined by pad.
									write := func(version, pad string) {
										GinkgoHelper()
										v := make([]string, 10)
										for k := range v {
											v[k] = fmt.Sprintf(
												"%s%s@%d",
												version,
												pad,
												10+k,
											)
										}
										Expect(unary.Write(
											ctx,
											strings,
											10*telem.SecondTS,
											telem.NewSeriesV(v...),
										)).To(Succeed())
									}
									write("v0", "------------")
									cfg := unary.IterRange(telem.TimeRangeMax)
									cfg.AutoChunkSize = 4
									i := MustSucceed(strings.OpenIterator(cfg))
									Expect(i.SeekFirst(ctx)).To(BeTrue())
									Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
									tr := (10 * telem.SecondTS).Range(
										20 * telem.SecondTS,
									)
									Expect(deleteRange(ctx, strings, tr)).To(Succeed())
									Expect(deleteRange(ctx, indexDB, tr)).To(Succeed())
									Expect(unary.Write(
										ctx,
										indexDB,
										10*telem.SecondTS,
										telem.NewSeriesSecondsTSV(
											10, 11, 12, 13, 14, 15, 16, 17, 18, 19,
										),
									)).To(Succeed())
									write("v1", "")
									var v []string
									for i.Next(ctx, unary.AutoSpan) {
										for s := range i.Value().Series() {
											v = append(v, s.Unmarshal[string]()...)
										}
									}
									Expect(i.Error()).To(Succeed())
									Expect(v).To(Equal([]string{
										"v0------------@14",
										"v0------------@15",
										"v0------------@16",
										"v0------------@17",
										"v0------------@18",
										"v0------------@19",
									}))
									Expect(i.Close()).To(Succeed())
								},
							)
							It(
								"Should fail a read of the loaded domain once garbage "+
									"collection removed the old stamps",
								func(ctx SpecContext) {
									i := open(5)
									Expect(i.SeekFirst(ctx)).To(BeTrue())
									Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
									rewrite(ctx, 10, true)
									Expect(indexDB.GarbageCollect(ctx)).To(Succeed())
									Expect(i.Next(ctx, unary.AutoSpan)).To(BeFalse())
									Expect(i.Error()).To(SatisfyAll(
										MatchError(domain.ErrDeletedDuringRead),
										MatchError(ContainSubstring(
											fmt.Sprintf("channel <%d>", index),
										)),
									))
									Expect(i.Close()).
										To(MatchError(domain.ErrDeletedDuringRead))
								},
							)
							It(
								"Should read the loaded domain with its own stamps after "+
									"a rewrite and a garbage collection that moves no file",
								func(ctx SpecContext) {
									i := open(5)
									Expect(i.SeekFirst(ctx)).To(BeTrue())
									Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
									// A read of the old stamps holds the first file of
									// the clock open, so the collection moves no file.
									clock := MustSucceed(indexDB.OpenIterator(
										unary.IterRange(telem.TimeRangeMax),
									))
									Expect(clock.SeekFirst(ctx)).To(BeTrue())
									held.armed.Store(true)
									read := make(chan bool, 1)
									go func() {
										defer GinkgoRecover()
										read <- clock.Next(ctx, unary.AutoSpan)
									}()
									Eventually(held.reached).Should(BeClosed())
									rewrite(ctx, 10, true)
									Expect(indexDB.GarbageCollect(ctx)).To(Succeed())
									Expect(
										MustSucceed(held.Stat("1.domain")).Size(),
									).To(Equal(int64(80)))
									release()
									Eventually(read).Should(Receive(BeTrue()))
									Expect(clock.Close()).To(Succeed())
									Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
									Expect(values(i)).To(Equal([]int64{5, 6, 7, 8, 9}))
									Expect(i.Error()).To(Succeed())
									Expect(i.Close()).To(Succeed())
								},
							)
							It(
								"Should keep no version of the clock once the last "+
									"reader that loaded before a rewrite closes",
								func(ctx SpecContext) {
									a, b := open(5), open(5)
									for _, i := range []*unary.Iterator{a, b} {
										Expect(i.SeekFirst(ctx)).To(BeTrue())
										Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
									}
									rewrite(ctx, 10, true)
									Expect(a.Close()).To(Succeed())
									MustSucceed(indexDB.Index().Version(0))
									Expect(b.Close()).To(Succeed())
									Expect(indexDB.Index().Version(0)).Error().
										To(MatchError(domain.ErrDeletedDuringRead))
								},
							)

							It(
								"Should read the loaded domain with its own stamps when "+
									"the clock grows past it before a delete",
								func(ctx SpecContext) {
									i := open(5)
									Expect(i.SeekFirst(ctx)).To(BeTrue())
									Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
									Expect(values(i)).To(Equal([]int64{0, 1, 2, 3, 4}))
									Expect(unary.Write(
										ctx,
										indexDB,
										20*telem.SecondTS,
										telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24),
									)).To(Succeed())
									tr := (10 * telem.SecondTS).Range(
										20 * telem.SecondTS,
									)
									Expect(deleteRange(ctx, db, tr)).To(Succeed())
									Expect(deleteRange(ctx, indexDB, tr)).To(Succeed())
									Expect(unary.Write(
										ctx,
										indexDB,
										10*telem.SecondTS,
										telem.NewSeriesSecondsTSV(10, 12, 14, 16, 18),
									)).To(Succeed())
									Expect(unary.Write(
										ctx,
										db,
										10*telem.SecondTS,
										telem.NewSeriesV[int64](
											100,
											101,
											102,
											103,
											104,
										),
									)).To(Succeed())
									Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
									Expect(values(i)).To(Equal([]int64{5, 6, 7, 8, 9}))
									Expect(i.Next(ctx, unary.AutoSpan)).To(BeFalse())
									Expect(i.Error()).To(Succeed())
									Expect(i.Close()).To(Succeed())
								},
							)
						})

						Context(
							"Of a data channel whose delete holds its index",
							func() {
								It(
									"Should read the samples that deletes of the data and of "+
										"the clock left, with no error, when the clock delete "+
										"ends while the data delete holds a move",
									func(ctx SpecContext) {
										clock := MustOpen(unary.Open(ctx, unary.Config{
											FS: MustSucceed(fs.Sub("clock")),
											Channel: channel.Channel{
												Key:      index,
												DataType: telem.TimestampT,
												IsIndex:  true,
												Index:    index,
											},
											Instrumentation: PanicLogger(),
										}))
										held := &holdFS{
											FS:      MustSucceed(fs.Sub("held")),
											name:    "index.domain",
											writes:  true,
											reached: make(chan struct{}),
											release: make(chan struct{}),
										}
										d := MustOpen(unary.Open(ctx, unary.Config{
											FS: held,
											Channel: channel.Channel{
												Key:      data,
												DataType: telem.Int64T,
												Index:    index,
											},
											Instrumentation: PanicLogger(),
										}))
										release := sync.OnceFunc(
											func() { close(held.release) },
										)
										DeferCleanup(release)
										d.SetIndex(clock.Index())
										Expect(unary.Write(
											ctx,
											clock,
											10*telem.SecondTS,
											telem.NewSeriesSecondsTSV(
												10, 11, 12, 13, 14, 15, 16, 17, 18, 19,
											),
										)).To(Succeed())
										Expect(unary.Write(
											ctx,
											d,
											10*telem.SecondTS,
											telem.NewSeriesV[int64](
												0,
												1,
												2,
												3,
												4,
												5,
												6,
												7,
												8,
												9,
											),
										)).To(Succeed())
										i := MustSucceed(
											d.OpenIterator(
												unary.IterRange(telem.TimeRangeMax),
											),
										)
										deleted := (15 * telem.SecondTS).Range(
											20 * telem.SecondTS,
										)
										held.armed.Store(true)
										dataDeleted := make(chan error, 1)
										go func() { dataDeleted <- deleteRange(ctx, d, deleted) }()
										Eventually(held.reached).Should(BeClosed())
										sought := make(chan bool, 1)
										go func() { sought <- i.SeekFirst(ctx) }()
										Consistently(sought, 50*time.Millisecond).
											ShouldNot(Receive())
										Expect(
											deleteRange(ctx, clock, deleted),
										).To(Succeed())
										release()
										Eventually(dataDeleted).Should(Receive(BeNil()))
										Eventually(sought).Should(Receive(BeTrue()))
										Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
										Expect(i.Value().Count()).To(Equal(1))
										Expect(
											SeriesAt(i.Value(), 0),
										).To(MatchSeriesDataV[int64](0, 1, 2, 3, 4))
										Expect(
											i.Next(ctx, unary.AutoSpan),
										).To(BeFalse())
										Expect(i.Close()).To(Succeed())
									},
								)
							},
						)

						Context("Of a seek", func() {
							var (
								d       *unary.DB
								i       *unary.Iterator
								held    *holdFS
								release func()
							)
							BeforeEach(func(ctx SpecContext) {
								held = &holdFS{
									FS:      MustSucceed(fs.Sub("clock")),
									name:    "1.domain",
									reached: make(chan struct{}),
									release: make(chan struct{}),
								}
								release = sync.OnceFunc(func() { close(held.release) })
								DeferCleanup(release)
								clock := MustOpen(unary.Open(ctx, unary.Config{
									FS: held,
									Channel: channel.Channel{
										Key:      index,
										DataType: telem.TimestampT,
										IsIndex:  true,
										Index:    index,
									},
									Instrumentation: PanicLogger(),
								}))
								d = MustOpen(unary.Open(ctx, unary.Config{
									FS: MustSucceed(fs.Sub("seek")),
									Channel: channel.Channel{
										Key:      data,
										DataType: telem.Int64T,
										Index:    index,
									},
									Instrumentation: PanicLogger(),
								}))
								d.SetIndex(clock.Index())
								Expect(unary.Write(
									ctx,
									clock,
									20*telem.SecondTS,
									telem.NewSeriesSecondsTSV(20, 21, 23, 30),
								)).To(Succeed())
								w := MustSucceed(d.OpenWriter(ctx, unary.WriterConfig{
									Start: 20 * telem.SecondTS,
									End:   25 * telem.SecondTS,
								}))
								MustSucceed2(
									w.WriteUnless(
										ctx,
										telem.NewSeriesV[int64](20, 21),
										nil,
									),
								)
								MustSucceed(w.Commit(ctx))
								Expect(w.Close(ctx)).To(Succeed())
								i = MustSucceed(
									d.OpenIterator(unary.IterRange(telem.TimeRangeMax)),
								)
							})
							// seek starts a SeekGE to 22 s, and deletes the data of the
							// domain that the seek loaded while it looks up the clock.
							seek := func(ctx context.Context) <-chan bool {
								GinkgoHelper()
								held.armed.Store(true)
								sought := make(chan bool, 1)
								go func() {
									defer GinkgoRecover()
									sought <- i.SeekGE(ctx, 22*telem.SecondTS)
								}()
								Eventually(held.reached).Should(BeClosed())
								Expect(deleteRange(
									ctx,
									d,
									(20 * telem.SecondTS).Range(25*telem.SecondTS),
								)).To(Succeed())
								return sought
							}
							It(
								"Should read on Prev the part of a domain that a "+
									"seek passed, when a delete and a write of the "+
									"data land during the seek",
								func(ctx SpecContext) {
									sought := seek(ctx)
									Expect(unary.Write(
										ctx,
										d,
										20*telem.SecondTS,
										telem.NewSeriesV[int64](100, 101, 102, 103),
									)).To(Succeed())
									release()
									Eventually(sought).Should(Receive(BeTrue()))
									Expect(i.Next(ctx, 3*telem.Second)).To(BeFalse())
									Expect(i.Next(ctx, 3*telem.Second)).To(BeFalse())
									Expect(i.Prev(ctx, 3*telem.Second)).To(BeTrue())
									Expect(i.Value().Count()).To(Equal(1))
									Expect(
										SeriesAt(i.Value(), 0),
									).To(MatchSeriesDataV[int64](102))
									Expect(i.Error()).To(Succeed())
									Expect(i.Close()).To(Succeed())
								},
							)
							It(
								"Should not find a sample in the part of a domain "+
									"that a seek passed, when a delete and a write of "+
									"the data land during the seek",
								func(ctx SpecContext) {
									sought := seek(ctx)
									w := MustSucceed(
										d.OpenWriter(ctx, unary.WriterConfig{
											Start: 23 * telem.SecondTS,
											End:   27 * telem.SecondTS,
										}),
									)
									MustSucceed2(
										w.WriteUnless(
											ctx,
											telem.NewSeriesV[int64](100),
											nil,
										),
									)
									MustSucceed(w.Commit(ctx))
									Expect(w.Close(ctx)).To(Succeed())
									release()
									Eventually(sought).Should(Receive(BeFalse()))
									Expect(i.Error()).To(Succeed())
									Expect(i.Close()).To(Succeed())
								},
							)
						})

						It(
							"Should read on Next the old stamps of an index, then the new "+
								"stamps after them",
							func(ctx SpecContext) {
								Expect(unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
								)).To(Succeed())
								i := MustSucceed(
									indexDB.OpenIterator(
										unary.IterRange(telem.TimeRangeMax),
									),
								)
								Expect(i.SeekFirst(ctx)).To(BeTrue())
								Expect(i.Next(ctx, 3*telem.Second)).To(BeTrue())
								Expect(SeriesAt(i.Value(), 0)).To(
									MatchSeriesData(
										telem.NewSeriesSecondsTSV(10, 11, 12),
									),
								)
								Expect(deleteRange(
									ctx,
									indexDB,
									(10 * telem.SecondTS).Range(15*telem.SecondTS),
								)).To(Succeed())
								Expect(unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesV(
										10*telem.SecondTS,
										11*telem.SecondTS+half,
										12*telem.SecondTS+half,
										13*telem.SecondTS+half,
										14*telem.SecondTS+half,
										15*telem.SecondTS+half,
										16*telem.SecondTS+half,
									),
								)).To(Succeed())
								Expect(i.Next(ctx, 3*telem.Second)).To(BeTrue())
								Expect(i.Value().Count()).To(Equal(2))
								Expect(SeriesAt(i.Value(), 0)).To(
									MatchSeriesData(telem.NewSeriesSecondsTSV(13, 14)),
								)
								Expect(SeriesAt(i.Value(), 1)).To(MatchSeriesDataV(
									14*telem.SecondTS+half,
									15*telem.SecondTS+half,
								))
								Expect(i.Close()).To(Succeed())
							},
						)
					},
				)
			})
			Describe("Close", func() {
				var (
					fs  fs.FS
					db  *unary.DB
					key cesium.ChannelKey
				)
				BeforeEach(func(ctx SpecContext) {
					fs = openFS()
					key = GenerateChannelKey()
					db = MustOpen(unary.Open(ctx, unary.Config{
						FS: fs,
						Channel: channel.Channel{
							Key:      key,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						Instrumentation: PanicLogger(),
					}))
				})
				It(
					"Should not allow operations on a closed iterator",
					func(ctx SpecContext) {
						i := MustSucceed(
							db.OpenIterator(
								unary.IteratorConfig{Bounds: telem.TimeRangeMax},
							),
						)
						Expect(i.Close()).To(Succeed())
						Expect(i.SeekFirst(ctx)).To(BeFalse())
						Expect(i.Error()).To(MatchError(unary.ErrIteratorClosed))
						Expect(
							i.Error(),
						).To(MatchError(ContainSubstring("<%d>", key)))
						Expect(i.Valid()).To(BeFalse())
						Expect(i.Close()).To(Succeed())
						Expect(db.Close()).To(Succeed())
					},
				)

				It(
					"Should not allow an iterator to operate on a closed db",
					func(ctx SpecContext) {
						Expect(
							unary.Write(
								ctx,
								db,
								0,
								telem.NewSeriesV[int64](3, 4, 5, 6),
							),
						).To(Succeed())
						Expect(db.Close()).To(Succeed())
						i, err := db.OpenIterator(
							unary.IteratorConfig{Bounds: telem.TimeRangeMax},
						)
						Expect(i).To(BeNil())
						Expect(err).To(MatchError(unary.ErrDBClosed))
					},
				)
			})
		})
	}
	Describe("Regressions", func() {
		// Tests a scenario where enough data is written to an 8-byte
		// density index channel that it causes a file-rollover, splitting the domain
		// into two effectively contiguous domains. The 4-byte density data channel
		// does _not_ reach the rollover point.
		//
		// At this point, the index channel has two effectively contiguous domains while
		// the data channel has a single domain. When querying data within the second
		// effectively contiguous domain, the iterator would return the correct data,
		// but the alignments of the domains would not match.
		//
		// This test ensures that changes to correct the alignment calculations behave
		// properly.
		Describe(`Correctly aligning effectively contiguous domains across index
						and data channels with different densities`, func() {
			It(
				"Should correctly align effectively contiguous domains with different densities",
				func(ctx SpecContext) {
					var (
						indexKey cesium.ChannelKey = 1
						dataKey  cesium.ChannelKey = 2
					)
					fileSizeLimit := 8 * 4 * telem.Byte
					fs := fs.NewMem()
					indexFS := MustSucceed(fs.Sub("index"))
					unaryFS := MustSucceed(fs.Sub("data"))
					indexDB := MustSucceed(unary.Open(ctx, unary.Config{
						FS: indexFS,
						Channel: channel.Channel{
							Key:      indexKey,
							DataType: telem.TimestampT,
							IsIndex:  true,
							Index:    indexKey,
						},
						Instrumentation: PanicLogger(),
						FileSize:        fileSizeLimit,
					}))
					db := MustSucceed(unary.Open(ctx, unary.Config{
						FS: unaryFS,
						Channel: channel.Channel{
							Key:      dataKey,
							DataType: telem.Float32T,
							Index:    indexKey,
						},
						Instrumentation: PanicLogger(),
						FileSize:        fileSizeLimit,
					}))
					db.SetIndex(indexDB.Index())

					indexW := MustSucceed(indexDB.OpenWriter(
						ctx,
						unary.WriterConfig{
							Start: 1 * telem.SecondTS,
						},
					))
					MustSucceed2(
						indexW.WriteUnless(
							ctx,
							telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
							nil,
						),
					)
					MustSucceed(indexW.Commit(ctx))
					MustSucceed2(
						indexW.WriteUnless(
							ctx,
							telem.NewSeriesSecondsTSV(6, 7, 8),
							nil,
						),
					)
					MustSucceed(indexW.Commit(ctx))
					Expect(indexW.Close(ctx)).To(Succeed())
					Expect(
						indexFS.List("."),
					).To(HaveLen(4 /* index, counter, and 2 data files*/))

					unaryW := MustSucceed(db.OpenWriter(
						ctx,
						unary.WriterConfig{
							Start: 1 * telem.SecondTS,
						},
					))
					MustSucceed2(
						unaryW.WriteUnless(
							ctx,
							telem.NewSeriesV[float32](1, 2, 3, 4, 5),
							nil,
						),
					)
					// Rollover 1
					MustSucceed(unaryW.Commit(ctx))
					MustSucceed2(
						unaryW.WriteUnless(
							ctx,
							telem.NewSeriesV[float32](6, 7, 8),
							nil,
						),
					)
					MustSucceed(unaryW.Commit(ctx))
					Expect(unaryW.Close(ctx)).To(Succeed())
					// Assert that we've rolled over the correct number of files
					Expect(
						unaryFS.List("."),
					).To(HaveLen(3 /* index, counter, and 1 data file*/))

					tr := telem.TimeRange{
						Start: 7 * telem.SecondTS,
						End:   8 * telem.SecondTS,
					}
					iterCfg := unary.IteratorConfig{Bounds: tr}
					i := MustSucceed(indexDB.OpenIterator(iterCfg))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					firstSeries := SeriesAt(i.Value(), 0)
					Expect(firstSeries.Alignment.DomainIndex()).To(Equal(uint32(1)))
					Expect(firstSeries.Alignment.SampleIndex()).To(Equal(uint32(1)))
					Expect(i.Close()).To(Succeed())

					i = MustSucceed(db.OpenIterator(iterCfg))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					firstSeries = SeriesAt(i.Value(), 0)
					Expect(firstSeries.Alignment.DomainIndex()).To(Equal(uint32(1)))
					Expect(firstSeries.Alignment.SampleIndex()).To(Equal(uint32(1)))
					Expect(i.Close()).To(Succeed())
				},
			)

			It(
				"Should correctly align across three different densities",
				func(ctx SpecContext) {
					var (
						indexKey cesium.ChannelKey = 1
						data1Key cesium.ChannelKey = 2
						data2Key cesium.ChannelKey = 3
					)
					// 4 timestamps sample file size
					fileSizeLimit := 8 * 4 * telem.Byte
					fs := fs.NewMem()
					indexFS := MustSucceed(fs.Sub("index"))
					uFS1 := MustSucceed(fs.Sub("data1"))
					uFS2 := MustSucceed(fs.Sub("data2"))
					indexDB := MustSucceed(unary.Open(ctx, unary.Config{
						FS: indexFS,
						Channel: channel.Channel{
							Key:      indexKey,
							DataType: telem.TimestampT,
							IsIndex:  true,
						},
						FileSize: fileSizeLimit,
					}))
					db1 := MustSucceed(unary.Open(ctx, unary.Config{
						FS: uFS1,
						Channel: channel.Channel{
							Key:      data1Key,
							DataType: telem.Float32T,
							Index:    indexKey,
						},
						FileSize: fileSizeLimit,
					}))
					db1.SetIndex(indexDB.Index())
					db2 := MustSucceed(unary.Open(ctx, unary.Config{
						FS: uFS2,
						Channel: channel.Channel{
							Key:      data2Key,
							DataType: telem.Uint8T,
							Index:    indexKey,
						},
						FileSize: fileSizeLimit,
					}))
					db2.SetIndex(indexDB.Index())

					indexW := MustSucceed(indexDB.OpenWriter(
						ctx,
						unary.WriterConfig{
							Start: 1 * telem.SecondTS,
						},
					),
					)
					MustSucceed2(
						indexW.WriteUnless(
							ctx,
							telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
							nil,
						),
					)
					// Rollover 1
					MustSucceed(indexW.Commit(ctx))
					MustSucceed2(
						indexW.WriteUnless(
							ctx,
							telem.NewSeriesSecondsTSV(6, 7, 8, 9, 10),
							nil,
						),
					)
					MustSucceed(indexW.Commit(ctx))
					// Rollover 2
					MustSucceed2(
						indexW.WriteUnless(ctx, telem.NewSeriesSecondsTSV(11), nil),
					)
					MustSucceed(indexW.Commit(ctx))

					Expect(indexW.Close(ctx)).To(Succeed())
					// Assert that we've rolled over the correct number of files
					Expect(
						indexFS.List("."),
					).To(HaveLen(5 /* index, counter, and 3 data files*/))

					// Write to the first data channel
					unaryW := MustSucceed(db1.OpenWriter(
						ctx,
						unary.WriterConfig{
							Start: 1 * telem.SecondTS,
						},
					),
					)

					MustSucceed2(
						unaryW.WriteUnless(
							ctx,
							telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8, 9),
							nil,
						),
					)
					// Rollover 1
					MustSucceed(unaryW.Commit(ctx))
					// Rollover 2
					MustSucceed2(
						unaryW.WriteUnless(ctx, telem.NewSeriesV[float32](10), nil),
					)
					MustSucceed(unaryW.Commit(ctx))

					MustSucceed2(
						unaryW.WriteUnless(ctx, telem.NewSeriesV[float32](11), nil),
					)
					MustSucceed(unaryW.Commit(ctx))

					Expect(unaryW.Close(ctx)).To(Succeed())
					// Assert that we've rolled over the correct number of files
					Expect(
						uFS1.List("."),
					).To(HaveLen(4 /* index, counter, and 2 data files*/))

					// Write to the second data channel
					unaryW = MustSucceed(db2.OpenWriter(
						ctx,
						unary.WriterConfig{
							Start: 1 * telem.SecondTS,
						},
					),
					)

					MustSucceed2(
						unaryW.WriteUnless(
							ctx,
							telem.NewSeriesV[uint8](1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11),
							nil,
						),
					)
					MustSucceed(unaryW.Commit(ctx))
					Expect(unaryW.Close(ctx)).To(Succeed())
					// Assert that we've rolled over the correct number of files
					Expect(
						uFS2.List("."),
					).To(HaveLen(3 /* index, counter, and 1 data file*/))

					tr := telem.TimeRange{
						Start: 11 * telem.SecondTS,
						End:   12 * telem.SecondTS,
					}
					iterCfg := unary.IteratorConfig{Bounds: tr}
					i := MustSucceed(indexDB.OpenIterator(iterCfg))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					firstSeries := SeriesAt(i.Value(), 0)
					Expect(firstSeries.Alignment.DomainIndex()).To(Equal(uint32(2)))
					Expect(firstSeries.Alignment.SampleIndex()).To(Equal(uint32(0)))
					Expect(
						firstSeries.Data,
					).To(Equal(telem.NewSeriesSecondsTSV(11).Data))

					i = MustSucceed(db1.OpenIterator(iterCfg))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					firstSeries = SeriesAt(i.Value(), 0)
					Expect(firstSeries.Alignment.DomainIndex()).To(Equal(uint32(2)))
					Expect(firstSeries.Alignment.SampleIndex()).To(Equal(uint32(0)))
					Expect(
						firstSeries.Data,
					).To(Equal(telem.NewSeriesV[float32](11).Data))

					i = MustSucceed(db2.OpenIterator(iterCfg))
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					firstSeries = SeriesAt(i.Value(), 0)
					Expect(firstSeries.Alignment.DomainIndex()).To(Equal(uint32(2)))
					Expect(firstSeries.Alignment.SampleIndex()).To(Equal(uint32(0)))
					Expect(firstSeries.Data).To(Equal(telem.NewSeriesV[uint8](11).Data))
				},
			)
		})
	})
})

// corruptPrefixLength is the payload size the forged prefix claims. Large enough that
// an unbounded read allocating it is unmistakable against a spec's normal footprint.
const corruptPrefixLength = 1 << 30

var _ = Describe("Downsampled Iteration", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				fs         fs.FS
				indexDB    *unary.DB
				dataDB     *unary.DB
				stringDB   *unary.DB
				stringLogs *observer.ObservedLogs
			)
			BeforeEach(func(ctx SpecContext) {
				fs = openFS()
				indexKey := GenerateChannelKey()
				indexDB = MustOpen(unary.Open(ctx, unary.Config{
					FS: MustSucceed(fs.Sub("index")),
					Channel: channel.Channel{
						Key:      indexKey,
						DataType: telem.TimestampT,
						IsIndex:  true,
						Index:    indexKey,
					},
				}))
				dataDB = MustOpen(unary.Open(ctx, unary.Config{
					FS: MustSucceed(fs.Sub("data")),
					Channel: channel.Channel{
						Key:      GenerateChannelKey(),
						DataType: telem.Int64T,
						Index:    indexKey,
					},
				}))
				dataDB.SetIndex(indexDB.Index())
				var stringIns alamos.Instrumentation
				stringIns, stringLogs = ObservedInstrumentation(zapcore.ErrorLevel)
				stringDB = MustOpen(unary.Open(ctx, unary.Config{
					FS:              MustSucceed(fs.Sub("strings")),
					Instrumentation: stringIns,
					Channel: channel.Channel{
						Key:      GenerateChannelKey(),
						DataType: telem.StringT,
						Index:    indexKey,
					},
				}))
				stringDB.SetIndex(indexDB.Index())
			})
			// writeInt64 writes count samples starting at start seconds, one sample per
			// second, where the value of each sample is its one-based index.
			writeInt64 := func(ctx SpecContext, start telem.TimeStamp, count int) {
				GinkgoHelper()
				stamps := make([]telem.TimeStamp, count)
				values := make([]int64, count)
				for i := range count {
					stamps[i] = start + telem.TimeStamp(i)*telem.SecondTS
					values[i] = int64(i) + 1
				}
				Expect(
					unary.Write(ctx, indexDB, stamps[0], telem.NewSeries(stamps)),
				).To(Succeed())
				Expect(
					unary.Write(ctx, dataDB, stamps[0], telem.NewSeries(values)),
				).To(Succeed())
			}

			readAll := func(
				ctx SpecContext,
				db *unary.DB,
				factor uint32,
			) []telem.Series {
				GinkgoHelper()
				cfg := unary.IterRange(telem.TimeRangeMax)
				cfg.Reduction.Variant = telem.StrideReduction{Factor: factor}
				iter := MustOpen(db.OpenIterator(cfg))
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, telem.TimeSpan(1e6)*telem.Second)).To(BeTrue())
				frame := iter.Value()
				series := make([]telem.Series, frame.Count())
				for i := range series {
					series[i] = SeriesAt(frame, i)
				}
				return series
			}

			DescribeTable("Fixed-density channels",
				func(ctx SpecContext, count int, factor uint32, expected []int64) {
					writeInt64(ctx, telem.SecondTS, count)
					series := readAll(ctx, dataDB, factor)
					Expect(series).To(HaveLen(1))
					Expect(series[0].Unmarshal[int64]()).To(Equal(expected))
					Expect(series[0].Multiple()).To(Equal(max(factor, 1)))
				},
				Entry(
					"Should keep every other sample",
					8,
					uint32(2),
					[]int64{1, 3, 5, 7},
				),
				Entry(
					"Should keep every third sample",
					9,
					uint32(3),
					[]int64{1, 4, 7},
				),
				Entry(
					"Should keep every sample when the factor is one",
					4,
					uint32(1),
					[]int64{1, 2, 3, 4},
				),
				Entry(
					"Should keep every sample when the factor is unset",
					4,
					uint32(0),
					[]int64{1, 2, 3, 4},
				),
				Entry(
					"Should keep the first sample when the factor exceeds the count",
					4,
					uint32(10),
					[]int64{1},
				),
				Entry(
					"Should keep the first sample when the factor is unbounded",
					4,
					uint32(math.MaxUint32),
					[]int64{1},
				),
			)

			It("Should skip ahead when the stride exceeds the read buffer", func(
				ctx SpecContext,
			) {
				writeInt64(ctx, telem.SecondTS, 20000)
				series := readAll(ctx, dataDB, 9000)
				Expect(series).To(HaveLen(1))
				Expect(
					series[0].Unmarshal[int64](),
				).To(Equal([]int64{1, 9001, 18001}))
			})

			It("Should restart the stride at each domain", func(ctx SpecContext) {
				writeInt64(ctx, telem.SecondTS, 4)
				writeInt64(ctx, 100*telem.SecondTS, 4)
				series := readAll(ctx, dataDB, 3)
				Expect(series).To(HaveLen(2))
				Expect(series[0].Unmarshal[int64]()).To(Equal([]int64{1, 4}))
				Expect(series[1].Unmarshal[int64]()).To(Equal([]int64{1, 4}))
			})

			It("Should stop at a corrupt variable-length prefix", func(
				ctx SpecContext,
			) {
				// The write path persists a series' bytes verbatim, so a prefix can
				// claim more payload than the domain holds.
				data := make([]byte, 0, 16)
				for _, v := range []string{"ab", "cd"} {
					data = telem.ByteOrder.AppendUint32(data, uint32(len(v)))
					data = append(data, v...)
				}
				data = telem.ByteOrder.AppendUint32(data, corruptPrefixLength)
				corrupt := telem.Series{DataType: telem.StringT, Data: data}
				Expect(corrupt.Len()).To(Equal(int64(2)))

				Expect(unary.Write(
					ctx,
					indexDB,
					telem.SecondTS,
					telem.NewSeriesSecondsTSV(1, 2, 3),
				)).To(Succeed())
				Expect(
					unary.Write(ctx, stringDB, telem.SecondTS, corrupt),
				).To(Succeed())

				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				series := readAll(ctx, stringDB, 2)
				runtime.ReadMemStats(&after)

				Expect(series).To(HaveLen(1))
				Expect(series[0].Unmarshal[string]()).To(Equal([]string{"ab"}))
				// TotalAlloc is cumulative, so this is the read's own allocation. An
				// unbounded read would take the prefix at its word and claim 1GiB.
				Expect(after.TotalAlloc - before.TotalAlloc).
					To(BeNumerically("<", uint64(corruptPrefixLength)))
				Expect(
					stringLogs.FilterMessageSnippet("stopped short").All(),
				).ToNot(BeEmpty())
			})

			It("Should keep every other variable-length sample", func(
				ctx SpecContext,
			) {
				Expect(unary.Write(
					ctx,
					indexDB,
					telem.SecondTS,
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
				)).To(Succeed())
				Expect(unary.Write(
					ctx,
					stringDB,
					telem.SecondTS,
					telem.NewSeriesV("alpha", "be", "gamma", "d", "epsilon"),
				)).To(Succeed())
				series := readAll(ctx, stringDB, 2)
				Expect(series).To(HaveLen(1))
				Expect(
					series[0].Unmarshal[string](),
				).To(Equal([]string{"alpha", "gamma", "epsilon"}))
				Expect(series[0].AlignmentMultiple).To(Equal(uint32(2)))
			})

			It("Should size auto spans by source samples", func(ctx SpecContext) {
				writeInt64(ctx, telem.SecondTS, 4)
				writeInt64(ctx, 100*telem.SecondTS, 4)
				cfg := unary.IterRange(telem.TimeRangeMax)
				cfg.Reduction.Variant = telem.StrideReduction{Factor: 2}
				cfg.AutoChunkSize = 6
				iter := MustOpen(dataDB.OpenIterator(cfg))
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, unary.AutoSpan)).To(BeTrue())
				Expect(iter.Value().Count()).To(Equal(2))
				Expect(
					SeriesAt(iter.Value(), 0).Unmarshal[int64](),
				).To(Equal([]int64{1, 3}))
				Expect(
					SeriesAt(iter.Value(), 1).Unmarshal[int64](),
				).To(Equal([]int64{1}))
			})
		})
	}
})

var _ = Describe("Chunked Iteration", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var indexDB, dataDB *unary.DB
			BeforeEach(func(ctx SpecContext) {
				fs := openFS()
				indexKey := GenerateChannelKey()
				indexDB = MustOpen(unary.Open(ctx, unary.Config{
					FS: MustSucceed(fs.Sub("index")),
					Channel: channel.Channel{
						Key:      indexKey,
						DataType: telem.TimestampT,
						IsIndex:  true,
						Index:    indexKey,
					},
				}))
				dataDB = MustOpen(unary.Open(ctx, unary.Config{
					FS: MustSucceed(fs.Sub("data")),
					Channel: channel.Channel{
						Key:      GenerateChannelKey(),
						DataType: telem.Int64T,
						Index:    indexKey,
					},
				}))
				dataDB.SetIndex(indexDB.Index())
				Expect(unary.Write(
					ctx,
					indexDB,
					telem.SecondTS,
					telem.NewSeriesSecondsTSV(1, 2, 3, 4),
				)).To(Succeed())
				Expect(unary.Write(
					ctx,
					dataDB,
					telem.SecondTS,
					telem.NewSeriesV[int64](1, 2, 3, 4),
				)).To(Succeed())
			})

			Describe("EndAfter", func() {
				DescribeTable(
					"returns the end of the range holding the next n samples",
					func(ctx SpecContext, n int64, expected telem.TimeStamp) {
						iter := MustOpen(dataDB.OpenIterator(unary.IterRange(
							telem.TimeRangeMax,
						)))
						Expect(iter.SeekFirst(ctx)).To(BeTrue())
						Expect(iter.EndAfter(ctx, n)).To(Equal(expected))
					},
					Entry("inside the data", int64(2), 3*telem.SecondTS),
					Entry("past the data", int64(4), telem.TimeStampMax),
				)
			})

			Describe("MoveTo", func() {
				BeforeEach(func(ctx SpecContext) {
					Expect(unary.Write(
						ctx,
						indexDB,
						10*telem.SecondTS,
						telem.NewSeriesSecondsTSV(10, 11),
					)).To(Succeed())
					Expect(unary.Write(
						ctx,
						dataDB,
						10*telem.SecondTS,
						telem.NewSeriesV[int64](10, 11),
					)).To(Succeed())
				})

				DescribeTable(
					"Should move the view to ts and read forward from it after any read",
					func(
						ctx SpecContext,
						ts telem.TimeStamp,
						end telem.TimeStamp,
						expected []int64,
					) {
						iter := MustOpen(dataDB.OpenIterator(unary.IterRange(
							telem.TimeRangeMax,
						)))
						Expect(iter.SeekFirst(ctx)).To(BeTrue())
						Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
						iter.MoveTo(ctx, ts)
						Expect(iter.View()).To(Equal(ts.SpanRange(0)))
						Expect(iter.Value().Empty()).To(BeTrue())
						Expect(iter.Continue(ctx, end)).To(BeTrue())
						Expect(valuesOf(iter)).To(Equal(expected))
						Expect(iter.View()).To(Equal(ts.Range(end)))
					},
					Entry(
						"inside a domain",
						2*telem.SecondTS,
						11*telem.SecondTS,
						[]int64{2, 3, 4, 10},
					),
					Entry(
						"between domains",
						6*telem.SecondTS,
						12*telem.SecondTS,
						[]int64{10, 11},
					),
					Entry(
						"before the first domain",
						telem.SecondTS/2,
						3*telem.SecondTS,
						[]int64{1, 2},
					),
				)

				It("Should stay on the last domain when ts follows every domain", func(
					ctx SpecContext,
				) {
					iter := MustOpen(dataDB.OpenIterator(unary.IterRange(
						telem.TimeRangeMax,
					)))
					Expect(iter.SeekFirst(ctx)).To(BeTrue())
					iter.MoveTo(ctx, 20*telem.SecondTS)
					Expect(iter.Prev(ctx, unary.AutoSpan)).To(BeTrue())
					Expect(valuesOf(iter)).To(Equal([]int64{1, 2, 3, 4, 10, 11}))
				})
			})

			Describe("Continue", func() {
				It("Should read on from the view end and keep its start", func(
					ctx SpecContext,
				) {
					iter := MustOpen(dataDB.OpenIterator(unary.IterRange(
						telem.TimeRangeMax,
					)))
					Expect(iter.SeekFirst(ctx)).To(BeTrue())
					Expect(iter.Next(ctx, 2*telem.Second)).To(BeTrue())
					Expect(iter.Continue(ctx, 5*telem.SecondTS)).To(BeTrue())
					Expect(iter.Value().Get(iter.Channel.Key).Series[0]).To(
						MatchSeriesDataV[int64](3, 4),
					)
					Expect(iter.View()).To(Equal(
						(1 * telem.SecondTS).Range(5 * telem.SecondTS),
					))
				})
			})
		})
	}
})

var _ = Describe("Seek", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var indexDB, dataDB *unary.DB
			BeforeEach(func(ctx SpecContext) {
				fs := openFS()
				indexKey := GenerateChannelKey()
				indexDB = MustOpen(unary.Open(ctx, unary.Config{
					FS: MustSucceed(fs.Sub("index")),
					Channel: channel.Channel{
						Key:      indexKey,
						DataType: telem.TimestampT,
						IsIndex:  true,
						Index:    indexKey,
					},
				}))
				dataDB = MustOpen(unary.Open(ctx, unary.Config{
					FS: MustSucceed(fs.Sub("data")),
					Channel: channel.Channel{
						Key:      GenerateChannelKey(),
						DataType: telem.Int64T,
						Index:    indexKey,
					},
				}))
				dataDB.SetIndex(indexDB.Index())
				Expect(unary.Write(
					ctx,
					indexDB,
					telem.SecondTS,
					telem.NewSeriesSecondsTSV(1, 2, 3, 4),
				)).To(Succeed())
				Expect(unary.Write(
					ctx,
					dataDB,
					telem.SecondTS,
					telem.NewSeriesV[int64](1, 2, 3, 4),
				)).To(Succeed())
				Expect(unary.Write(
					ctx,
					indexDB,
					10*telem.SecondTS,
					telem.NewSeriesSecondsTSV(10, 11),
				)).To(Succeed())
				Expect(unary.Write(
					ctx,
					dataDB,
					10*telem.SecondTS,
					telem.NewSeriesV[int64](10, 11),
				)).To(Succeed())
			})

			// open opens an iterator over bounds. A reused iterator reads all the data
			// before it takes bounds.
			open := func(
				ctx SpecContext,
				bounds telem.TimeRange,
				reused bool,
			) *unary.Iterator {
				GinkgoHelper()
				if !reused {
					return MustOpen(dataDB.OpenIterator(unary.IterRange(bounds)))
				}
				iter := MustOpen(dataDB.OpenIterator(unary.IterRange(
					telem.TimeRangeMax,
				)))
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
				iter.SetBounds(bounds)
				return iter
			}

			DescribeTable(
				"Should read back from the end of the data after a SeekGE past it",
				func(ctx SpecContext, reused bool) {
					iter := open(ctx, telem.TimeRangeMax, reused)
					Expect(iter.SeekGE(ctx, 20*telem.SecondTS)).To(BeFalse())
					Expect(iter.View()).To(Equal((11*telem.SecondTS + 1).SpanRange(0)))
					Expect(iter.Prev(ctx, 20*telem.Second)).To(BeTrue())
					Expect(valuesOf(iter)).To(Equal([]int64{1, 2, 3, 4, 10, 11}))
				},
				Entry("on a fresh iterator", false),
				Entry("on a reused iterator", true),
			)

			DescribeTable(
				"Should read on from the start of the data after a SeekLE before it",
				func(ctx SpecContext, reused bool) {
					iter := open(ctx, telem.TimeRangeMax, reused)
					Expect(iter.SeekLE(ctx, telem.SecondTS/2)).To(BeFalse())
					Expect(iter.View()).To(Equal(telem.SecondTS.SpanRange(0)))
					Expect(iter.Next(ctx, 20*telem.Second)).To(BeTrue())
					Expect(valuesOf(iter)).To(Equal([]int64{1, 2, 3, 4, 10, 11}))
				},
				Entry("on a fresh iterator", false),
				Entry("on a reused iterator", true),
			)

			DescribeTable(
				"Should read back from the data in the bounds after a seek past them",
				func(
					ctx SpecContext,
					reused bool,
					seek func(*unary.Iterator, context.Context, telem.TimeStamp) bool,
					ts telem.TimeStamp,
					found bool,
				) {
					iter := open(ctx, telem.SecondTS.Range(10*telem.SecondTS), reused)
					Expect(seek(iter, ctx, ts)).To(Equal(found))
					Expect(iter.View()).To(Equal((4*telem.SecondTS + 1).SpanRange(0)))
					Expect(iter.Prev(ctx, 20*telem.Second)).To(BeTrue())
					Expect(valuesOf(iter)).To(Equal([]int64{1, 2, 3, 4}))
				},
				Entry(
					"SeekLE at the end on a fresh iterator",
					false,
					(*unary.Iterator).SeekLE,
					10*telem.SecondTS,
					true,
				),
				Entry(
					"SeekLE at the end on a reused iterator",
					true,
					(*unary.Iterator).SeekLE,
					10*telem.SecondTS,
					true,
				),
				Entry(
					"SeekGE past the end on a fresh iterator",
					false,
					(*unary.Iterator).SeekGE,
					20*telem.SecondTS,
					false,
				),
				Entry(
					"SeekGE past the end on a reused iterator",
					true,
					(*unary.Iterator).SeekGE,
					20*telem.SecondTS,
					false,
				),
			)

			DescribeTable(
				"Should read on from the data in the bounds after a seek before them",
				func(
					ctx SpecContext,
					reused bool,
					seek func(*unary.Iterator, context.Context, telem.TimeStamp) bool,
					found bool,
				) {
					iter := open(
						ctx,
						(5 * telem.SecondTS).Range(20*telem.SecondTS),
						reused,
					)
					Expect(seek(iter, ctx, 2*telem.SecondTS)).To(Equal(found))
					Expect(iter.View()).To(Equal((10 * telem.SecondTS).SpanRange(0)))
					Expect(iter.Next(ctx, 20*telem.Second)).To(BeTrue())
					Expect(valuesOf(iter)).To(Equal([]int64{10, 11}))
				},
				Entry(
					"SeekLE on a fresh iterator",
					false,
					(*unary.Iterator).SeekLE,
					false,
				),
				Entry(
					"SeekLE on a reused iterator",
					true,
					(*unary.Iterator).SeekLE,
					false,
				),
				Entry(
					"SeekGE on a fresh iterator",
					false,
					(*unary.Iterator).SeekGE,
					true,
				),
				Entry(
					"SeekGE on a reused iterator",
					true,
					(*unary.Iterator).SeekGE,
					true,
				),
			)

			var (
				seekFirst = func(ctx context.Context, iter *unary.Iterator) bool {
					return iter.SeekFirst(ctx)
				}
				seekLast = func(ctx context.Context, iter *unary.Iterator) bool {
					return iter.SeekLast(ctx)
				}
				seekLE = func(ctx context.Context, iter *unary.Iterator) bool {
					return iter.SeekLE(ctx, 6*telem.SecondTS)
				}
				seekGE = func(ctx context.Context, iter *unary.Iterator) bool {
					return iter.SeekGE(ctx, 6*telem.SecondTS)
				}
			)

			DescribeTable(
				"Should move the view to the seek within bounds that hold no domain",
				func(
					ctx SpecContext,
					reused bool,
					seek func(context.Context, *unary.Iterator) bool,
					view telem.TimeStamp,
				) {
					iter := open(
						ctx,
						(5 * telem.SecondTS).Range(8*telem.SecondTS),
						reused,
					)
					Expect(seek(ctx, iter)).To(BeFalse())
					Expect(iter.View()).To(Equal(view.SpanRange(0)))
					Expect(iter.Next(ctx, telem.Second)).To(BeFalse())
					Expect(iter.Value().Empty()).To(BeTrue())
				},
				Entry(
					"SeekFirst on a fresh iterator",
					false,
					seekFirst,
					5*telem.SecondTS,
				),
				Entry(
					"SeekFirst on a reused iterator",
					true,
					seekFirst,
					5*telem.SecondTS,
				),
				Entry(
					"SeekLast on a fresh iterator",
					false,
					seekLast,
					8*telem.SecondTS,
				),
				Entry(
					"SeekLast on a reused iterator",
					true,
					seekLast,
					8*telem.SecondTS,
				),
				Entry("SeekLE on a fresh iterator", false, seekLE, 6*telem.SecondTS),
				Entry("SeekLE on a reused iterator", true, seekLE, 6*telem.SecondTS),
				Entry("SeekGE on a fresh iterator", false, seekGE, 6*telem.SecondTS),
				Entry("SeekGE on a reused iterator", true, seekGE, 6*telem.SecondTS),
			)

			DescribeTable(
				"Should return false when the bounds hold no sample on the side of "+
					"the seek",
				func(
					ctx SpecContext,
					reused bool,
					seek func(*unary.Iterator, context.Context, telem.TimeStamp) bool,
					ts telem.TimeStamp,
					bounds telem.TimeRange,
					view telem.TimeStamp,
					read func(*unary.Iterator, context.Context, telem.TimeSpan) bool,
					values []int64,
				) {
					iter := open(ctx, bounds, reused)
					Expect(seek(iter, ctx, ts)).To(BeFalse())
					Expect(iter.View()).To(Equal(view.SpanRange(0)))
					Expect(read(iter, ctx, 20*telem.Second)).To(BeTrue())
					Expect(valuesOf(iter)).To(Equal(values))
				},
				Entry(
					"SeekLE before the bounds on a fresh iterator",
					false,
					(*unary.Iterator).SeekLE,
					2500*telem.MillisecondTS,
					(3*telem.SecondTS).Range(20*telem.SecondTS),
					3*telem.SecondTS,
					(*unary.Iterator).Next,
					[]int64{3, 4, 10, 11},
				),
				Entry(
					"SeekLE before the bounds on a reused iterator",
					true,
					(*unary.Iterator).SeekLE,
					2500*telem.MillisecondTS,
					(3*telem.SecondTS).Range(20*telem.SecondTS),
					3*telem.SecondTS,
					(*unary.Iterator).Next,
					[]int64{3, 4, 10, 11},
				),
				Entry(
					"SeekLE between two samples on a fresh iterator",
					false,
					(*unary.Iterator).SeekLE,
					3500*telem.MillisecondTS,
					(3200*telem.MillisecondTS).Range(20*telem.SecondTS),
					3500*telem.MillisecondTS,
					(*unary.Iterator).Next,
					[]int64{4, 10, 11},
				),
				Entry(
					"SeekLE between two samples on a reused iterator",
					true,
					(*unary.Iterator).SeekLE,
					3500*telem.MillisecondTS,
					(3200*telem.MillisecondTS).Range(20*telem.SecondTS),
					3500*telem.MillisecondTS,
					(*unary.Iterator).Next,
					[]int64{4, 10, 11},
				),
				Entry(
					"SeekGE after the bounds on a fresh iterator",
					false,
					(*unary.Iterator).SeekGE,
					3*telem.SecondTS,
					telem.SecondTS.Range(2500*telem.MillisecondTS),
					2500*telem.MillisecondTS,
					(*unary.Iterator).Prev,
					[]int64{1, 2},
				),
				Entry(
					"SeekGE after the bounds on a reused iterator",
					true,
					(*unary.Iterator).SeekGE,
					3*telem.SecondTS,
					telem.SecondTS.Range(2500*telem.MillisecondTS),
					2500*telem.MillisecondTS,
					(*unary.Iterator).Prev,
					[]int64{1, 2},
				),
				Entry(
					"SeekGE between two samples on a fresh iterator",
					false,
					(*unary.Iterator).SeekGE,
					1500*telem.MillisecondTS,
					telem.SecondTS.Range(1800*telem.MillisecondTS),
					1500*telem.MillisecondTS,
					(*unary.Iterator).Prev,
					[]int64{1},
				),
				Entry(
					"SeekGE between two samples on a reused iterator",
					true,
					(*unary.Iterator).SeekGE,
					1500*telem.MillisecondTS,
					telem.SecondTS.Range(1800*telem.MillisecondTS),
					1500*telem.MillisecondTS,
					(*unary.Iterator).Prev,
					[]int64{1},
				),
			)

			DescribeTable(
				"Should return false from each seek within empty bounds",
				func(
					ctx SpecContext,
					reused bool,
					seek func(context.Context, *unary.Iterator) bool,
				) {
					iter := open(ctx, (3 * telem.SecondTS).SpanRange(0), reused)
					Expect(seek(ctx, iter)).To(BeFalse())
					Expect(iter.View()).To(Equal((3 * telem.SecondTS).SpanRange(0)))
					Expect(iter.Next(ctx, telem.Second)).To(BeFalse())
					Expect(iter.Value().Empty()).To(BeTrue())
				},
				Entry("SeekFirst on a fresh iterator", false, seekFirst),
				Entry("SeekFirst on a reused iterator", true, seekFirst),
				Entry("SeekLast on a fresh iterator", false, seekLast),
				Entry("SeekLast on a reused iterator", true, seekLast),
				Entry(
					"SeekLE after the bounds on a fresh iterator",
					false,
					func(ctx context.Context, iter *unary.Iterator) bool {
						return iter.SeekLE(ctx, 5*telem.SecondTS)
					},
				),
				Entry(
					"SeekLE after the bounds on a reused iterator",
					true,
					func(ctx context.Context, iter *unary.Iterator) bool {
						return iter.SeekLE(ctx, 5*telem.SecondTS)
					},
				),
				Entry(
					"SeekGE before the bounds on a fresh iterator",
					false,
					func(ctx context.Context, iter *unary.Iterator) bool {
						return iter.SeekGE(ctx, telem.SecondTS)
					},
				),
				Entry(
					"SeekGE before the bounds on a reused iterator",
					true,
					func(ctx context.Context, iter *unary.Iterator) bool {
						return iter.SeekGE(ctx, telem.SecondTS)
					},
				),
			)

			DescribeTable(
				"Should return false from SeekFirst and SeekLast within bounds "+
					"between two samples",
				func(
					ctx SpecContext,
					reused bool,
					seek func(context.Context, *unary.Iterator) bool,
					view telem.TimeStamp,
				) {
					iter := open(
						ctx,
						(3200 * telem.MillisecondTS).Range(3800*telem.MillisecondTS),
						reused,
					)
					Expect(seek(ctx, iter)).To(BeFalse())
					Expect(iter.View()).To(Equal(view.SpanRange(0)))
					Expect(iter.Next(ctx, telem.Second)).To(BeFalse())
					Expect(iter.Value().Empty()).To(BeTrue())
				},
				Entry(
					"SeekFirst on a fresh iterator",
					false,
					seekFirst,
					3200*telem.MillisecondTS,
				),
				Entry(
					"SeekFirst on a reused iterator",
					true,
					seekFirst,
					3200*telem.MillisecondTS,
				),
				Entry(
					"SeekLast on a fresh iterator",
					false,
					seekLast,
					3800*telem.MillisecondTS,
				),
				Entry(
					"SeekLast on a reused iterator",
					true,
					seekLast,
					3800*telem.MillisecondTS,
				),
			)

			Describe("A domain that ends after its last sample", func() {
				BeforeEach(func(ctx SpecContext) {
					Expect(unary.Write(
						ctx,
						indexDB,
						20*telem.SecondTS,
						telem.NewSeriesSecondsTSV(20, 21, 30),
					)).To(Succeed())
					w := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
						Start: 20 * telem.SecondTS,
						End:   25 * telem.SecondTS,
					}))
					MustSucceed2(
						w.WriteUnless(ctx, telem.NewSeriesV[int64](20, 21), nil),
					)
					MustSucceed(w.Commit(ctx))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(unary.Write(
						ctx,
						dataDB,
						30*telem.SecondTS,
						telem.NewSeriesV[int64](30),
					)).To(Succeed())
				})

				DescribeTable(
					"Should step past it to the next sample after a SeekGE",
					func(ctx SpecContext, reused bool) {
						iter := open(ctx, telem.TimeRangeMax, reused)
						Expect(iter.SeekGE(ctx, 22*telem.SecondTS)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((30 * telem.SecondTS).SpanRange(0)))
						Expect(iter.Next(ctx, 10*telem.Second)).To(BeTrue())
						Expect(valuesOf(iter)).To(Equal([]int64{30}))
					},
					Entry("on a fresh iterator", false),
					Entry("on a reused iterator", true),
				)

				DescribeTable(
					"Should return false from a SeekLE into it with no sample in the "+
						"bounds",
					func(ctx SpecContext, reused bool) {
						iter := open(
							ctx,
							(22 * telem.SecondTS).Range(telem.TimeStampMax),
							reused,
						)
						Expect(iter.SeekLE(ctx, 23*telem.SecondTS)).To(BeFalse())
						Expect(
							iter.View(),
						).To(Equal((23 * telem.SecondTS).SpanRange(0)))
						Expect(iter.Next(ctx, 10*telem.Second)).To(BeTrue())
						Expect(valuesOf(iter)).To(Equal([]int64{30}))
					},
					Entry("on a fresh iterator", false),
					Entry("on a reused iterator", true),
				)
			})

			Describe("A domain that starts before its first sample", func() {
				BeforeEach(func(ctx SpecContext) {
					iw := MustSucceed(indexDB.OpenWriter(ctx, unary.WriterConfig{
						Start: 15 * telem.SecondTS,
					}))
					align, _ := MustSucceed2(iw.WriteUnless(
						ctx,
						telem.NewSeriesSecondsTSV(18, 19),
						nil,
					))
					MustSucceed(iw.Commit(ctx))
					Expect(iw.Close(ctx)).To(Succeed())
					dw := MustSucceed(dataDB.OpenWriter(ctx, unary.WriterConfig{
						Start: 15 * telem.SecondTS,
					}))
					MustSucceed2(dw.WriteAtUnless(
						ctx,
						telem.NewSeriesV[int64](18, 19),
						align,
						unary.Stamps{},
						nil,
					))
					MustSucceed2(
						dw.CommitHeldUnless(ctx, 19*telem.SecondTS+1, nil, nil),
					)
					Expect(dw.Close(ctx)).To(Succeed())
				})

				DescribeTable(
					"Should step back past it to the last sample before a SeekLE",
					func(ctx SpecContext, reused bool) {
						iter := open(ctx, telem.TimeRangeMax, reused)
						Expect(iter.SeekLE(ctx, 16*telem.SecondTS)).To(BeTrue())
						Expect(
							iter.View(),
						).To(Equal((11*telem.SecondTS + 1).SpanRange(0)))
						Expect(iter.Prev(ctx, 20*telem.Second)).To(BeTrue())
						Expect(valuesOf(iter)).To(Equal([]int64{1, 2, 3, 4, 10, 11}))
					},
					Entry("on a fresh iterator", false),
					Entry("on a reused iterator", true),
				)
			})
		})
	}
})

// valuesOf returns the samples in the frame of iter, in order.
func valuesOf(iter *unary.Iterator) []int64 {
	series := iter.Value().Get(iter.Channel.Key)
	out := make([]int64, 0, series.Len())
	for _, s := range series.Series {
		out = append(out, s.Unmarshal[int64]()...)
	}
	return out
}

var _ = Describe("Iterator cache", func() {
	var (
		rec       *Recorder
		dataDBs   [2]*unary.DB
		indexKey  uint32 = 1
		bounds           = (2 * telem.SecondTS).Range(5 * telem.SecondTS)
		indexRead        = func() int {
			GinkgoHelper()
			n := rec.Count(MatchOp(OpReadAt))
			rec.Reset()
			return n
		}
	)
	BeforeEach(func(ctx SpecContext) {
		mem := fs.NewMem()
		rec = NewRecorder(MustSucceed(mem.Sub("index")))
		indexDB := MustOpen(unary.Open(ctx, unary.Config{
			FS: rec,
			Channel: channel.Channel{
				Key:      indexKey,
				DataType: telem.TimestampT,
				IsIndex:  true,
				Index:    indexKey,
			},
			Instrumentation: PanicLogger(),
		}))
		Expect(unary.Write(
			ctx,
			indexDB,
			1*telem.SecondTS,
			telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6),
		)).To(Succeed())
		for i := range dataDBs {
			key := indexKey + 1 + uint32(i)
			dataDBs[i] = MustOpen(unary.Open(ctx, unary.Config{
				FS: MustSucceed(mem.Sub(fmt.Sprintf("data_%d", key))),
				Channel: channel.Channel{
					Key:      key,
					DataType: telem.Int64T,
					Index:    indexKey,
				},
				Instrumentation: PanicLogger(),
			}))
			dataDBs[i].SetIndex(indexDB.Index())
			Expect(unary.Write(
				ctx,
				dataDBs[i],
				1*telem.SecondTS,
				telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6),
			)).To(Succeed())
		}
		rec.Reset()
	})

	// read reads bounds from the data channel at i, and returns the index reads it
	// made.
	read := func(ctx SpecContext, i int, cache *index.Cache) int {
		GinkgoHelper()
		iter := MustSucceed(dataDBs[i].OpenIterator(unary.IteratorConfig{
			Bounds: bounds,
			Cache:  cache,
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
		Expect(SeriesAt(iter.Value(), 0)).To(MatchSeriesDataV[int64](2, 3, 4))
		Expect(iter.Close()).To(Succeed())
		return indexRead()
	}

	It("Should resolve the lookups of a shared index once", func(ctx SpecContext) {
		cache := index.NewCache()
		Expect(read(ctx, 0, cache)).To(BeNumerically(">", 0))
		Expect(read(ctx, 1, cache)).To(BeZero())
	})

	It(
		"Should read the index for each iterator without a cache",
		func(ctx SpecContext) {
			Expect(read(ctx, 0, nil)).To(BeNumerically(">", 0))
			Expect(read(ctx, 1, nil)).To(BeNumerically(">", 0))
		},
	)
})

// newCache returns an empty index.Cache, for specs in which a channel key hides the
// index package.
func newCache() *index.Cache { return index.NewCache() }

// holdFS holds the first read of the file name after armed turns true, or its first
// write when writes is true: the read or write closes reached, then waits until release
// closes.
type holdFS struct {
	fs.FS
	reached chan struct{}
	release chan struct{}
	name    string
	writes  bool
	armed   atomic.Bool
}

func (h *holdFS) Open(name string, flag int) (fs.File, error) {
	f, err := h.FS.Open(name, flag)
	if err != nil || name != h.name {
		return f, err
	}
	return &holdFile{File: f, fs: h}, nil
}

type holdFile struct {
	fs.File
	fs *holdFS
}

func (f *holdFile) hold(write bool) {
	if f.fs.writes == write && f.fs.armed.CompareAndSwap(true, false) {
		close(f.fs.reached)
		<-f.fs.release
	}
}

func (f *holdFile) ReadAt(p []byte, off int64) (int, error) {
	f.hold(false)
	return f.File.ReadAt(p, off)
}

func (f *holdFile) WriteAt(p []byte, off int64) (int, error) {
	f.hold(true)
	return f.File.WriteAt(p, off)
}
