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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/resource"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete", func() {
	for fsName, openFS := range FileSystems {
		Context("FS:"+fsName, func() {
			var (
				dataDB  *unary.DB
				indexDB *unary.DB
				index   uint32 = 1
				data    uint32 = 2
				fs      fs.FS
			)
			BeforeEach(func(ctx SpecContext) {
				By("Creating channels")
				fs = openFS()
				indexDB = MustOpen(unary.Open(ctx, unary.Config{
					FS:        MustSucceed(fs.Sub("index")),
					MetaCodec: json.Codec,
					Channel: channel.Channel{
						Name:     "John",
						Key:      index,
						DataType: telem.TimestampT,
						IsIndex:  true,
						Index:    index,
					},
					Instrumentation: PanicLogger(),
				}))
				dataDB = MustOpen(unary.Open(ctx, unary.Config{
					FS:        MustSucceed(fs.Sub("data")),
					MetaCodec: json.Codec,
					Channel: channel.Channel{
						Name:     "Wilkes",
						Key:      data,
						DataType: telem.Int64T,
						Index:    index,
					},
					Instrumentation: PanicLogger(),
				}))
				dataDB.SetIndex(indexDB.Index())
			})

			Describe("Single-domain deletion", func() {
				Context("Index channels", func() {
					It(
						"Should delete chunks of a channel with both exact timestamps",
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
										18,
										19,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									dataDB,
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
								),
							).To(Succeed())

							By("Deleting channel data")
							Expect(deleteRange(ctx, dataDB, telem.TimeRange{
								Start: 12 * telem.SecondTS,
								End:   17 * telem.SecondTS,
							})).To(Succeed())

							frame := MustSucceed(
								ReadUnary(ctx, dataDB, telem.TimeRange{
									Start: 10 * telem.SecondTS,
									End:   20 * telem.SecondTS,
								},
								),
							)

							Expect(frame.Count()).To(Equal(2))
							Expect(
								frame.SeriesAt(0).TimeRange.End,
							).To(Equal(12 * telem.SecondTS))
							series0Data := frame.SeriesAt(0).Unmarshal[int64]()
							Expect(series0Data).To(ConsistOf(int64(0), int64(1)))

							Expect(
								frame.SeriesAt(1).TimeRange.Start,
							).To(Equal(17 * telem.SecondTS))
							series1Data := frame.SeriesAt(1).Unmarshal[int64]()
							Expect(
								series1Data,
							).To(ConsistOf(int64(7), int64(8), int64(9)))
						},
					)
					It(
						"Should delete chunks of a channel without exact timestamps",
						func(ctx SpecContext) {
							Expect(
								unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesSecondsTSV(
										10,
										12,
										15,
										17,
										19,
										20,
										23,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									dataDB,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](10, 12, 15, 17, 19, 20, 23),
								),
							).To(Succeed())

							By("Deleting channel data")
							// 10 12 / 17 19 20 23
							Expect(
								deleteRange(
									ctx,
									dataDB,
									(13 * telem.SecondTS).Range(16*telem.SecondTS),
								),
							).To(Succeed())
							Expect(
								deleteRange(
									ctx,
									dataDB,
									(19 * telem.SecondTS).Range(21*telem.SecondTS),
								),
							).To(Succeed())
							Expect(
								deleteRange(
									ctx,
									dataDB,
									(11 * telem.SecondTS).Range(14*telem.SecondTS),
								),
							).To(Succeed())

							frame := MustSucceed(
								ReadUnary(ctx, dataDB, telem.TimeRange{
									Start: 10 * telem.SecondTS,
									End:   25 * telem.SecondTS,
								},
								),
							)
							Expect(frame.Count()).To(Equal(3))

							Expect(
								frame.SeriesAt(0).TimeRange.End,
							).To(Equal(10*telem.SecondTS + 1))
							Expect(
								frame.SeriesAt(0).Data,
							).To(Equal(telem.NewSeriesV[int64](10).Data))
							Expect(
								frame.SeriesAt(1).TimeRange,
							).To(Equal((17 * telem.SecondTS).Range(19 * telem.SecondTS)))
							Expect(
								frame.SeriesAt(1).Data,
							).To(Equal(telem.NewSeriesV[int64](17).Data))
							Expect(
								frame.SeriesAt(2).TimeRange,
							).To(Equal((23 * telem.SecondTS).Range(23*telem.SecondTS + 1)))
							Expect(
								frame.SeriesAt(2).Data,
							).To(Equal(telem.NewSeriesV[int64](23).Data))
						},
					)
					It(
						"Should delete chunks of a channel if the start is out of the pointer",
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
										18,
										19,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									dataDB,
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
								),
							).To(Succeed())

							By("Deleting channel data")
							Expect(deleteRange(ctx, dataDB, telem.TimeRange{
								Start: 9 * telem.SecondTS,
								End:   17*telem.SecondTS + 1,
							})).To(Succeed())

							frame := MustSucceed(
								ReadUnary(ctx, dataDB, telem.TimeRange{
									Start: 10 * telem.SecondTS,
									End:   20 * telem.SecondTS,
								},
								),
							)
							Expect(frame.Count()).To(Equal(1))

							Expect(
								frame.SeriesAt(0).TimeRange.Start,
							).To(Equal(18 * telem.SecondTS))
							series1Data := frame.SeriesAt(0).Unmarshal[int64]()
							Expect(series1Data).To(ConsistOf(int64(8), int64(9)))
						},
					)
					It(
						"Should delete chunks of a channel if the end is out of the pointer",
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
										18,
										19,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									dataDB,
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
								),
							).To(Succeed())

							By("Deleting channel data")
							Expect(deleteRange(ctx, dataDB, telem.TimeRange{
								Start: 13 * telem.SecondTS,
								End:   20 * telem.SecondTS,
							})).To(Succeed())

							frame := MustSucceed(
								ReadUnary(ctx, dataDB, telem.TimeRange{
									Start: 10 * telem.SecondTS,
									End:   20 * telem.SecondTS,
								},
								),
							)
							Expect(frame.Count()).To(Equal(1))

							Expect(
								frame.SeriesAt(0).TimeRange.End,
							).To(Equal(13 * telem.SecondTS))
							series0Data := frame.SeriesAt(0).Unmarshal[int64]()
							Expect(
								series0Data,
							).To(ConsistOf(int64(0), int64(1), int64(2)))
						},
					)
					It("Should delete the whole channel", func(ctx SpecContext) {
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
									19,
								),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								dataDB,
								10*telem.SecondTS,
								telem.NewSeriesV[int64](0, 1, 2, 3, 4, 5, 6, 7, 8, 9),
							),
						).To(Succeed())

						By("Deleting channel data")
						Expect(deleteRange(ctx, dataDB, telem.TimeRange{
							Start: 10 * telem.SecondTS,
							End:   19*telem.SecondTS + 1,
						})).To(Succeed())

						i := MustSucceed(
							dataDB.OpenIterator(unary.IterRange(telem.TimeRangeMax)),
						)
						Expect(i.SeekFirst(ctx)).To(BeFalse())
						Expect(i.Close()).To(Succeed())
					})
				})

				Context("Indexed channels", func() {
					It(
						"Should delete chunks of a channel with both exact timestamps",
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
										18,
										19,
									),
								),
							).To(Succeed())

							By("Deleting channel data")
							Expect(deleteRange(ctx, indexDB, telem.TimeRange{
								Start: 12 * telem.SecondTS,
								End:   17 * telem.SecondTS,
							})).To(Succeed())

							frame := MustSucceed(
								ReadUnary(ctx, indexDB, telem.TimeRange{
									Start: 10 * telem.SecondTS,
									End:   20 * telem.SecondTS,
								},
								),
							)

							Expect(frame.Count()).To(Equal(2))
							Expect(
								frame.SeriesAt(0).TimeRange.End,
							).To(Equal(12 * telem.SecondTS))
							series0Data := frame.SeriesAt(0).Unmarshal[telem.TimeStamp]()
							Expect(
								series0Data,
							).To(ConsistOf(10*telem.SecondTS, 11*telem.SecondTS))

							Expect(
								frame.SeriesAt(1).TimeRange.Start,
							).To(Equal(17 * telem.SecondTS))
							series1Data := frame.SeriesAt(1).Unmarshal[telem.TimeStamp]()
							Expect(
								series1Data,
							).To(ConsistOf(17*telem.SecondTS, 18*telem.SecondTS, 19*telem.SecondTS))
						},
					)
					It(
						"Should delete chunks of a channel without exact timestamps",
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
										18,
										19,
									),
								),
							).To(Succeed())

							By("Deleting channel data")
							Expect(deleteRange(ctx, indexDB, telem.TimeRange{
								Start: 12*telem.SecondTS + 300*telem.MillisecondTS,
								End:   17*telem.SecondTS + 1,
							})).To(Succeed())

							frame := MustSucceed(
								ReadUnary(ctx, indexDB, telem.TimeRange{
									Start: 10 * telem.SecondTS,
									End:   20 * telem.SecondTS,
								},
								),
							)

							Expect(frame.Count()).To(Equal(2))
							Expect(
								frame.SeriesAt(0).TimeRange.End,
							).To(Equal(12*telem.SecondTS + 1))
							series0Data := frame.SeriesAt(0).Unmarshal[telem.TimeStamp]()
							Expect(
								series0Data,
							).To(ConsistOf(10*telem.SecondTS, 11*telem.SecondTS, 12*telem.SecondTS))

							Expect(
								frame.SeriesAt(1).TimeRange.Start,
							).To(Equal(18 * telem.SecondTS))
							series1Data := frame.SeriesAt(1).Unmarshal[telem.TimeStamp]()
							Expect(
								series1Data,
							).To(ConsistOf(18*telem.SecondTS, 19*telem.SecondTS))
						},
					)
					It(
						"Should delete chunks of a channel if the start is out of the pointer",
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
										18,
										19,
									),
								),
							).To(Succeed())

							By("Deleting channel data")
							Expect(deleteRange(ctx, indexDB, telem.TimeRange{
								Start: 9 * telem.SecondTS,
								End:   17*telem.SecondTS + 1,
							})).To(Succeed())

							frame := MustSucceed(
								ReadUnary(ctx, indexDB, telem.TimeRange{
									Start: 10 * telem.SecondTS,
									End:   20 * telem.SecondTS,
								},
								),
							)

							Expect(frame.Count()).To(Equal(1))

							Expect(
								frame.SeriesAt(0).TimeRange.Start,
							).To(Equal(18 * telem.SecondTS))
							series1Data := frame.SeriesAt(0).Unmarshal[telem.TimeStamp]()
							Expect(
								series1Data,
							).To(ConsistOf(18*telem.SecondTS, 19*telem.SecondTS))
						},
					)
					It(
						"Should delete chunks of a channel if the end is out of the pointer",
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
										18,
										19,
									),
								),
							).To(Succeed())

							By("Deleting channel data")
							Expect(deleteRange(ctx, indexDB, telem.TimeRange{
								Start: 12*telem.SecondTS + 300*telem.MillisecondTS,
								End:   33 * telem.SecondTS,
							})).To(Succeed())

							frame := MustSucceed(
								ReadUnary(ctx, indexDB, telem.TimeRange{
									Start: 10 * telem.SecondTS,
									End:   20 * telem.SecondTS,
								},
								),
							)

							Expect(frame.Count()).To(Equal(1))
							Expect(
								frame.SeriesAt(0).TimeRange.End,
							).To(Equal(12*telem.SecondTS + 1))
							series0Data := frame.SeriesAt(0).Unmarshal[telem.TimeStamp]()
							Expect(
								series0Data,
							).To(ConsistOf(10*telem.SecondTS, 11*telem.SecondTS, 12*telem.SecondTS))
						},
					)
					It("Should delete the whole channel", func(ctx SpecContext) {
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
									19,
								),
							),
						).To(Succeed())

						By("Deleting channel data")
						Expect(deleteRange(ctx, indexDB, telem.TimeRange{
							Start: 10 * telem.SecondTS,
							End:   19*telem.SecondTS + 1,
						})).To(Succeed())

						i := MustSucceed(indexDB.OpenIterator(
							unary.IterRange(telem.TimeRangeMax),
						))
						Expect(i.SeekFirst(ctx)).To(BeFalse())
						Expect(i.Close()).To(Succeed())
					})
				})
			})

			Describe("Cross-domain deletion", func() {
				Context("Indexed channels", func() {
					Context("Two pointers", func() {
						BeforeEach(func(ctx SpecContext) {
							By("Writing data to the channel")
							Expect(
								unary.Write(
									ctx,
									indexDB,
									10*telem.SecondTS,
									telem.NewSeriesV(
										10*telem.SecondTS,
										13*telem.SecondTS,
										13*telem.SecondTS+500*telem.MillisecondTS,
										18*telem.SecondTS,
										19*telem.SecondTS,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									dataDB,
									10*telem.SecondTS,
									telem.NewSeriesV[int64](10, 13, 131, 18, 19),
								),
							).To(Succeed())

							Expect(
								unary.Write(
									ctx,
									indexDB,
									20*telem.SecondTS,
									telem.NewSeriesV(
										20*telem.SecondTS,
										23500*telem.MillisecondTS,
										23600*telem.MillisecondTS,
										23800*telem.MillisecondTS,
										25100*telem.MillisecondTS,
										27800*telem.MillisecondTS,
									),
								),
							).To(Succeed())
							Expect(
								unary.Write(
									ctx,
									dataDB,
									20*telem.SecondTS,
									telem.NewSeriesV[int64](
										200,
										235,
										236,
										238,
										251,
										278,
									),
								),
							).To(Succeed())
						})
						It(
							"Should delete across two such domains",
							func(ctx SpecContext) {
								By("Deleting channel data")
								Expect(deleteRange(ctx, dataDB, telem.TimeRange{
									Start: 13*telem.SecondTS + 400*telem.MillisecondTS,
									End:   24 * telem.SecondTS,
								})).To(Succeed())

								frame := MustSucceed(
									ReadUnary(ctx, dataDB, telem.TimeRange{
										Start: 10 * telem.SecondTS,
										End:   100 * telem.SecondTS,
									},
									),
								)
								Expect(frame.Count()).To(Equal(2))

								Expect(
									frame.SeriesAt(0).TimeRange.End,
								).To(Equal(13*telem.SecondTS + 1))
								series0Data := frame.SeriesAt(0).Unmarshal[int64]()
								Expect(series0Data).To(ConsistOf(int64(10), int64(13)))

								Expect(
									frame.SeriesAt(1).TimeRange.Start,
								).To(Equal(25100 * telem.MillisecondTS))
								series1Data := frame.SeriesAt(1).Unmarshal[int64]()
								Expect(
									series1Data,
								).To(ConsistOf(int64(251), int64(278)))
							},
						)

						It("Should delete full domains", func(ctx SpecContext) {
							Expect(deleteRange(ctx, dataDB, telem.TimeRange{
								Start: 10 * telem.SecondTS,
								End:   20 * telem.SecondTS,
							})).To(Succeed())

							frame := MustSucceed(
								ReadUnary(ctx, dataDB, telem.TimeRange{
									Start: 10 * telem.SecondTS,
									End:   100 * telem.SecondTS,
								},
								),
							)
							Expect(frame.Count()).To(Equal(1))

							Expect(
								frame.SeriesAt(0).TimeRange.Start,
							).To(Equal(20 * telem.SecondTS))
							series0Data := frame.SeriesAt(0).Unmarshal[int64]()
							Expect(series0Data).To(ConsistOf(
								int64(200),
								int64(235),
								int64(236),
								int64(238),
								int64(251),
								int64(278),
							))
						})

						It("Should delete entire dataDB", func(ctx SpecContext) {
							Expect(
								deleteRange(ctx, dataDB, telem.TimeRangeMax),
							).To(Succeed())
							frame := MustSucceed(
								ReadUnary(ctx, dataDB, telem.TimeRangeMax),
							)
							Expect(frame.Count()).To(Equal(0))
						})
					})

					Context("Multiple pointers", func() {
						It(
							"Should complete such deletions with the appropriate pointers and tombstones",
							func(ctx SpecContext) {
								By("Writing data to the channel")
								for i := 1; i <= 9; i++ {
									data := make([]telem.TimeStamp, 10)
									for j := range data {
										data[j] = telem.TimeStamp(i*10 + j)
									}
									Expect(
										unary.Write(
											ctx,
											indexDB,
											telem.TimeStamp(i*10)*telem.SecondTS,
											telem.NewSeriesSecondsTSV(data...),
										),
									).To(Succeed())
								}

								By("Deleting channel data")
								Expect(deleteRange(ctx, indexDB, telem.TimeRange{
									Start: 33 * telem.SecondTS,
									End:   75 * telem.SecondTS,
								})).To(Succeed())

								frame := MustSucceed(
									ReadUnary(ctx, indexDB, telem.TimeRange{
										Start: 10 * telem.SecondTS,
										End:   100 * telem.SecondTS,
									},
									),
								)
								Expect(frame.Count()).To(Equal(6))

								series2 := frame.SeriesAt(2)
								Expect(
									series2.TimeRange.End,
								).To(Equal(33 * telem.SecondTS))
								Expect(
									series2,
								).To(MatchSeriesData(telem.NewSeriesSecondsTSV(30, 31, 32)))

								series3 := frame.SeriesAt(3)
								Expect(
									series3.TimeRange.Start,
								).To(Equal(75 * telem.SecondTS))
								Expect(
									series3,
								).To(MatchSeriesData(telem.NewSeriesSecondsTSV(75, 76, 77, 78, 79)))

								Expect(
									frame.SeriesAt(5).TimeRange.End,
								).To(BeNumerically("<", 100*telem.SecondTS))
							},
						)

						It(
							"Should work for deleting whole pointers",
							func(ctx SpecContext) {
								By("Writing data to the channel")
								for i := 1; i <= 9; i++ {
									data := make([]telem.TimeStamp, 10)
									for j := range data {
										data[j] = telem.TimeStamp(i*10 + j)
									}
									Expect(
										unary.Write(
											ctx,
											indexDB,
											telem.TimeStamp(10*i)*telem.SecondTS,
											telem.NewSeriesSecondsTSV(data...),
										),
									).To(Succeed())
								}

								By("Deleting channel data")
								Expect(deleteRange(ctx, indexDB, telem.TimeRange{
									Start: 20 * telem.SecondTS,
									End:   50 * telem.SecondTS,
								})).To(Succeed())

								frame := MustSucceed(
									ReadUnary(ctx, indexDB, telem.TimeRange{
										Start: 10 * telem.SecondTS,
										End:   100 * telem.SecondTS,
									},
									),
								)
								Expect(frame.Count()).To(Equal(6))

								series0 := frame.SeriesAt(0)
								Expect(
									series0,
								).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15, 16, 17, 18, 19)))

								series1 := frame.SeriesAt(1)
								Expect(
									frame.SeriesAt(1).TimeRange.Start,
								).To(Equal(50 * telem.SecondTS))
								Expect(
									series1,
								).To(MatchSeriesData(telem.NewSeriesSecondsTSV(50, 51, 52, 53, 54, 55, 56, 57, 58, 59)))

								Expect(
									frame.SeriesAt(5).TimeRange.End,
								).To(BeNumerically("<", 100*telem.SecondTS))
							},
						)

						It(
							"Should work for deleting whole pointers in an indexed channel",
							func(ctx SpecContext) {
								By("Writing data to the channel")
								for i := 1; i <= 9; i++ {
									index := make([]telem.TimeStamp, 10)
									content := make([]int64, 10)
									for j := range index {
										index[j] = telem.TimeStamp(i*10 + j)
										content[j] = int64(i*100 + j*10)
									}
									Expect(
										unary.Write(
											ctx,
											indexDB,
											telem.TimeStamp(i*10)*telem.SecondTS,
											telem.NewSeriesSecondsTSV(index...),
										),
									).To(Succeed())
									Expect(
										unary.Write(
											ctx,
											dataDB,
											telem.TimeStamp(i*10)*telem.SecondTS,
											telem.NewSeriesV(content...),
										),
									).To(Succeed())
								}

								By("Deleting channel data")
								Expect(deleteRange(ctx, dataDB, telem.TimeRange{
									Start: 20 * telem.SecondTS,
									End:   50 * telem.SecondTS,
								})).To(Succeed())

								frame := MustSucceed(
									ReadUnary(ctx, dataDB, telem.TimeRange{
										Start: 10 * telem.SecondTS,
										End:   100 * telem.SecondTS,
									},
									),
								)
								Expect(frame.Count()).To(Equal(6))

								series0Data := frame.SeriesAt(0).Unmarshal[int64]()
								Expect(series0Data).ToNot(ContainElement(int64(200)))

								Expect(
									frame.SeriesAt(1).TimeRange.Start,
								).To(Equal(50 * telem.SecondTS))
								series1Data := frame.SeriesAt(1).Unmarshal[int64]()
								Expect(series1Data).ToNot(ContainElement(int64(490)))
								Expect(series1Data).To(ContainElement(int64(500)))

								Expect(
									frame.SeriesAt(5).TimeRange.End,
								).To(BeNumerically("<", 100*telem.SecondTS))
							},
						)

						It(
							"Should add up to delete the whole channel",
							func(ctx SpecContext) {
								By("Writing data to the channel")
								for i := 1; i <= 9; i++ {
									index := make([]telem.TimeStamp, 10)
									content := make([]int64, 10)
									for j := range index {
										index[j] = telem.TimeStamp(i*10 + j)
										content[j] = int64(i*100 + j*10)
									}
									Expect(
										unary.Write(
											ctx,
											indexDB,
											telem.TimeStamp(i*10)*telem.SecondTS,
											telem.NewSeriesSecondsTSV(index...),
										),
									).To(Succeed())
									Expect(
										unary.Write(
											ctx,
											dataDB,
											telem.TimeStamp(i*10)*telem.SecondTS,
											telem.NewSeriesV(content...),
										),
									).To(Succeed())
								}

								timeRanges := []telem.TimeRange{
									{
										Start: 20 * telem.SecondTS,
										End:   50 * telem.SecondTS,
									},
									{
										Start: 10 * telem.SecondTS,
										End:   20 * telem.SecondTS,
									},
									{
										Start: 50 * telem.SecondTS,
										End:   57 * telem.SecondTS,
									},
									{
										Start: 65 * telem.SecondTS,
										End:   79 * telem.SecondTS,
									},
									{
										Start: 79 * telem.SecondTS,
										End:   86 * telem.SecondTS,
									},
									{
										Start: 87 * telem.SecondTS,
										End:   120 * telem.SecondTS,
									},
									{
										Start: 20 * telem.SecondTS,
										End:   50 * telem.SecondTS,
									},
									{
										Start: 12 * telem.SecondTS,
										End:   32 * telem.SecondTS,
									},
									{
										Start: 86 * telem.SecondTS,
										End:   87 * telem.SecondTS,
									},
									{
										Start: 55 * telem.SecondTS,
										End:   66 * telem.SecondTS,
									},
								}

								By("Deleting channel data")
								for _, tr := range timeRanges {
									Expect(deleteRange(ctx, dataDB, tr)).To(Succeed())
								}

								f := MustSucceed(
									ReadUnary(ctx, dataDB, telem.TimeRangeMax),
								)
								Expect(f.Count()).To(Equal(0))
							},
						)
					})
				})
			})

			Context("Index channels", func() {
				BeforeEach(func(ctx SpecContext) {
					By("Writing data to the channel")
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
							20*telem.SecondTS,
							telem.NewSeriesSecondsTSV(20, 24),
						),
					).To(Succeed())
					Expect(
						unary.Write(
							ctx,
							indexDB,
							30*telem.SecondTS,
							telem.NewSeriesSecondsTSV(30, 31, 33, 34, 35, 36, 37),
						),
					).To(Succeed())
				})

				It("Should delete between two domains", func(ctx SpecContext) {
					Expect(
						deleteRange(
							ctx,
							indexDB,
							telem.TimeRange{
								Start: 12*telem.SecondTS + 500*telem.MillisecondTS,
								End:   24 * telem.SecondTS,
							},
						),
					).To(Succeed())
					frame := MustSucceed(
						ReadUnary(ctx, indexDB, telem.TimeRange{
							Start: 10 * telem.SecondTS,
							End:   100 * telem.SecondTS,
						},
						),
					)
					Expect(frame.Count()).To(Equal(3))

					Expect(
						frame.SeriesAt(0).TimeRange.End,
					).To(Equal(12*telem.SecondTS + 1))
					series0Data := frame.SeriesAt(0).Unmarshal[telem.TimeStamp]()
					Expect(
						series0Data,
					).To(ConsistOf(10*telem.SecondTS, 11*telem.SecondTS, 12*telem.SecondTS))

					Expect(
						frame.SeriesAt(1).TimeRange.Start,
					).To(Equal(24 * telem.SecondTS))
					Expect(
						frame.SeriesAt(1).TimeRange.End,
					).To(Equal(24*telem.SecondTS + 1))
					series1Data := frame.SeriesAt(1).Unmarshal[telem.TimeStamp]()
					Expect(series1Data).To(ConsistOf(24 * telem.SecondTS))
				})

				It("Should delete between multiple domains", func(ctx SpecContext) {
					Expect(
						deleteRange(
							ctx,
							indexDB,
							telem.TimeRange{
								Start: 12*telem.SecondTS + 500*telem.MillisecondTS,
								End:   32 * telem.SecondTS,
							},
						),
					).To(Succeed())
					frame := MustSucceed(
						ReadUnary(ctx, indexDB, telem.TimeRange{
							Start: 10 * telem.SecondTS,
							End:   100 * telem.SecondTS,
						},
						),
					)
					Expect(frame.Count()).To(Equal(2))

					Expect(
						frame.SeriesAt(0).TimeRange.End,
					).To(Equal(12*telem.SecondTS + 1))
					series0Data := frame.SeriesAt(0).Unmarshal[telem.TimeStamp]()
					Expect(
						series0Data,
					).To(ConsistOf(10*telem.SecondTS, 11*telem.SecondTS, 12*telem.SecondTS))

					Expect(
						frame.SeriesAt(1).TimeRange.Start,
					).To(Equal(33 * telem.SecondTS))
					Expect(
						frame.SeriesAt(1).TimeRange.End,
					).To(Equal(37*telem.SecondTS + 1))
					series1Data := frame.SeriesAt(1).Unmarshal[telem.TimeStamp]()
					Expect(
						series1Data,
					).To(ConsistOf(33*telem.SecondTS, 34*telem.SecondTS, 35*telem.SecondTS, 36*telem.SecondTS, 37*telem.SecondTS))
				})

				It("Should delete a domain entirely", func(ctx SpecContext) {
					Expect(
						deleteRange(
							ctx,
							indexDB,
							telem.TimeRange{
								Start: 12*telem.SecondTS + 500*telem.MillisecondTS,
								End:   25 * telem.SecondTS,
							},
						),
					).To(Succeed())
					frame := MustSucceed(
						ReadUnary(ctx, indexDB, telem.TimeRange{
							Start: 10 * telem.SecondTS,
							End:   100 * telem.SecondTS,
						},
						),
					)
					Expect(frame.Count()).To(Equal(2))

					Expect(
						frame.SeriesAt(0).TimeRange.End,
					).To(Equal(12*telem.SecondTS + 1))
					series0Data := frame.SeriesAt(0).Unmarshal[telem.TimeStamp]()
					Expect(
						series0Data,
					).To(ConsistOf(10*telem.SecondTS, 11*telem.SecondTS, 12*telem.SecondTS))

					Expect(
						frame.SeriesAt(1).TimeRange.Start,
					).To(Equal(30 * telem.SecondTS))
					series1Data := frame.SeriesAt(1).Unmarshal[telem.TimeStamp]()
					Expect(
						series1Data,
					).To(ConsistOf(30*telem.SecondTS, 31*telem.SecondTS, 33*telem.SecondTS, 34*telem.SecondTS, 35*telem.SecondTS, 36*telem.SecondTS, 37*telem.SecondTS))
				})
			})

			Context("Overshooting time range", func() {
				BeforeEach(func(ctx SpecContext) {
					By("Writing data to the channel")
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
							20*telem.SecondTS,
							telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24),
						),
					).To(Succeed())
					Expect(
						unary.Write(
							ctx,
							indexDB,
							30*telem.SecondTS,
							telem.NewSeriesSecondsTSV(30, 31, 32, 33, 34, 35, 36, 37),
						),
					).To(Succeed())
				})

				It(
					"Should delete even when the start timestamp is not in bounds of a domain",
					func(ctx SpecContext) {
						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(18, 32)),
						).To(Succeed())

						frame := MustSucceed(
							ReadUnary(ctx, indexDB, telem.TimeRangeMax),
						)
						Expect(frame.Count()).To(Equal(2))

						series0 := frame.SeriesAt(0)
						Expect(
							series0.TimeRange.End,
						).To(BeNumerically(">", 13*telem.SecondTS))
						Expect(
							series0.TimeRange.End,
						).To(BeNumerically("<", 14*telem.SecondTS))
						Expect(
							series0,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12, 13)))

						series1 := frame.SeriesAt(1)
						Expect(series1.TimeRange.Start).To(Equal(32 * telem.SecondTS))
						Expect(series1.TimeRange.End).To(Equal(37*telem.SecondTS + 1))
						Expect(
							series1,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(32, 33, 34, 35, 36, 37)))
					},
				)

				It(
					"Should delete even when the start timestamp is not in bounds of the dataDB",
					func(ctx SpecContext) {
						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(8, 32)),
						).To(Succeed())

						frame := MustSucceed(
							ReadUnary(ctx, indexDB, telem.TimeRangeMax),
						)
						Expect(frame.Count()).To(Equal(1))

						series0 := frame.SeriesAt(0)
						Expect(series0.TimeRange.Start).To(Equal(32 * telem.SecondTS))
						Expect(series0.TimeRange.End).To(Equal(37*telem.SecondTS + 1))
						Expect(
							series0,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(32, 33, 34, 35, 36, 37)))
					},
				)

				It(
					"Should delete even when the end timestamp is not in bounds of a pointer",
					func(ctx SpecContext) {
						By("Deleting channel data")
						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(23, 26)),
						).To(Succeed())

						frame := MustSucceed(
							ReadUnary(
								ctx,
								indexDB,
								telem.NewRangeSeconds(20, 100),
							),
						)
						Expect(frame.Count()).To(Equal(2))

						series0 := frame.SeriesAt(0)
						Expect(series0.TimeRange.Start).To(Equal(20 * telem.SecondTS))
						Expect(series0.TimeRange.End).To(Equal(23 * telem.SecondTS))
						Expect(
							series0,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(20, 21, 22)))

						series1 := frame.SeriesAt(1)
						Expect(series1.TimeRange.Start).To(Equal(30 * telem.SecondTS))
						Expect(series1.TimeRange.End).To(Equal(37*telem.SecondTS + 1))
						Expect(
							series1,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(30, 31, 32, 33, 34, 35, 36, 37)))
					},
				)

				It(
					"Should delete even when the end timestamp is not in the bounds of the DB",
					func(ctx SpecContext) {
						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(12, 10123)),
						).To(Succeed())

						frame := MustSucceed(
							ReadUnary(ctx, indexDB, telem.TimeRangeMax),
						)
						Expect(frame.Count()).To(Equal(1))

						series0 := frame.SeriesAt(0)
						Expect(series0.TimeRange.Start).To(Equal(10 * telem.SecondTS))
						Expect(series0.TimeRange.End).To(Equal(12 * telem.SecondTS))
						Expect(
							series0,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11)))
					},
				)

				It(
					"Should delete even when both timestamps are not in bounds of a pointer",
					func(ctx SpecContext) {
						By("Deleting channel data")
						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(16, 29)),
						).To(Succeed())

						frame := MustSucceed(
							ReadUnary(ctx, indexDB, telem.TimeRangeMax),
						)
						Expect(frame.Count()).To(Equal(2))

						series0 := frame.SeriesAt(0)
						Expect(series0.TimeRange.Start).To(Equal(10 * telem.SecondTS))
						Expect(series0.TimeRange.End).To(Equal(13*telem.SecondTS + 1))
						Expect(
							series0,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12, 13)))

						series1 := frame.SeriesAt(1)
						Expect(series1.TimeRange.Start).To(Equal(30 * telem.SecondTS))
						Expect(series1.TimeRange.End).To(Equal(37*telem.SecondTS + 1))
						Expect(
							series1,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(30, 31, 32, 33, 34, 35, 36, 37)))
					},
				)
			})

			Context("Delete Nothing", func() {
				BeforeEach(func(ctx SpecContext) {
					By("Writing data to the channel")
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
							20*telem.SecondTS,
							telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24),
						),
					).To(Succeed())
					Expect(
						unary.Write(
							ctx,
							indexDB,
							30*telem.SecondTS,
							telem.NewSeriesSecondsTSV(30, 31, 32, 33, 34, 35, 36, 37),
						),
					).To(Succeed())
				})

				It(
					"Should only delete one sample when Start = End - 1",
					func(ctx SpecContext) {
						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(20, 21)),
						).To(Succeed())
						frame := MustSucceed(
							ReadUnary(
								ctx,
								indexDB,
								telem.NewRangeSeconds(20, 100),
							),
						)
						Expect(frame.Count()).To(Equal(2))

						series0 := frame.SeriesAt(0)
						Expect(series0.TimeRange.Start).To(Equal(21 * telem.SecondTS))
						Expect(series0.TimeRange.End).To(Equal(24*telem.SecondTS + 1))
						Expect(
							series0,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(21, 22, 23, 24)))
					},
				)

				It(
					"Should delete nothing when there is no data before end",
					func(ctx SpecContext) {
						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(0, 5)),
						).To(Succeed())

						frame := MustSucceed(
							ReadUnary(ctx, indexDB, telem.TimeRangeMax),
						)
						Expect(frame.Count()).To(Equal(3))

						series0 := frame.SeriesAt(0)
						Expect(series0.TimeRange.Start).To(Equal(10 * telem.SecondTS))
						Expect(series0.TimeRange.End).To(Equal(13*telem.SecondTS + 1))
						Expect(
							series0,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12, 13)))
					},
				)

				It(
					"Should delete nothing when there is no data after start",
					func(ctx SpecContext) {
						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(41, 45)),
						).To(Succeed())

						frame := MustSucceed(
							ReadUnary(ctx, indexDB, telem.TimeRangeMax),
						)
						Expect(frame.Count()).To(Equal(3))

						lastSeries := frame.SeriesAt(-1)
						Expect(
							lastSeries.TimeRange.Start,
						).To(Equal(30 * telem.SecondTS))
						Expect(
							lastSeries.TimeRange.End,
						).To(Equal(37*telem.SecondTS + 1))
						Expect(
							lastSeries,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(30, 31, 32, 33, 34, 35, 36, 37)))
					},
				)

				It("Should delete no element when Start = End", func(ctx SpecContext) {
					Expect(
						deleteRange(ctx, indexDB, telem.NewRangeSeconds(20, 20)),
					).To(Succeed())

					frame := MustSucceed(
						ReadUnary(
							ctx,
							indexDB,
							telem.NewRangeSeconds(20, 100),
						),
					)
					Expect(frame.Count()).To(Equal(2))
					Expect(
						frame.SeriesAt(0),
					).To(MatchSeriesData(telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24)))
				})

				It(
					"Should delete no sample when the range is in-between pointers",
					func(ctx SpecContext) {
						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(14, 20)),
						).To(Succeed())

						frame := MustSucceed(
							ReadUnary(ctx, indexDB, telem.TimeRangeMax),
						)
						Expect(frame.Count()).To(Equal(3))
						Expect(frame.Len()).To(Equal(int64(17)))

						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(14, 19)),
						).To(Succeed())
						frame = MustSucceed(
							ReadUnary(ctx, indexDB, telem.TimeRangeMax),
						)
						Expect(frame.Count()).To(Equal(3))
						Expect(frame.Len()).To(Equal(int64(17)))
					},
				)

				It(
					"Should delete no element when given a range that contains no samples",
					func(ctx SpecContext) {
						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(10, 20)),
						).To(Succeed())

						w, _ := MustSucceed2(indexDB.OpenWriter(
							ctx,
							unary.WriterConfig{
								Start: 10 * telem.SecondTS,
								End:   18 * telem.SecondTS,
								Subject: control.Subject{
									Key:  "test_writer",
									Name: "test_writer",
								},
							},
						))
						MustSucceed(w.Write(telem.NewSeriesSecondsTSV(10, 11, 12)))
						MustSucceed(w.Commit(ctx))
						MustSucceed(w.Close())

						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(14, 20)),
						).To(Succeed())

						frame := MustSucceed(
							ReadUnary(ctx, indexDB, telem.TimeRange{
								Start: 20 * telem.SecondTS,
								End:   100 * telem.SecondTS,
							},
							),
						)

						series0 := frame.SeriesAt(0)
						Expect(series0.TimeRange.Start).To(Equal(20 * telem.SecondTS))
						Expect(series0.TimeRange.End).To(Equal(24*telem.SecondTS + 1))
						Expect(
							series0,
						).To(MatchSeriesData(telem.NewSeriesSecondsTSV(20, 21, 22, 23, 24)))
					},
				)
			})

			Context("Error paths", func() {
				It(
					"Should error when the end timestamp is earlier than start timestamp",
					func(ctx SpecContext) {
						Expect(
							deleteRange(ctx, indexDB, telem.NewRangeSeconds(30, 20)),
						).To(MatchError(ContainSubstring("after delete end")))
					},
				)
			})

			Describe("Regression", func() {
				// This test addresses a bug where if an index is split into two domains
				// to describe a data channel, and a call to delete that crosses the two
				// domains would result in a discontinuous error.
				//
				// This was critical since while for smaller sample sizes, a data domain
				// would not cross two indices, file cutoff makes this a very common
				// case: writing float32 data, which has a higher density than
				// TimeStamps, always gets cut off after Timestamp data. This makes it
				// so that after enough samples, the index will almost always be split
				// into two for one data domain.
				It(
					"Should work when the index is split into two domains",
					func(ctx SpecContext) {
						var (
							iKey     = GenerateChannelKey()
							dbKey    = GenerateChannelKey()
							indexDB2 = MustSucceed(unary.Open(ctx, unary.Config{
								FS:        MustSucceed(fs.Sub("index")),
								MetaCodec: json.Codec,
								Channel: channel.Channel{
									Key:      iKey,
									DataType: telem.TimestampT,
									IsIndex:  true,
									Index:    iKey,
								},
								Instrumentation: PanicLogger(),
								FileSize:        40 * telem.Byte,
							}))
							db2 = MustSucceed(unary.Open(ctx, unary.Config{
								FS:        MustSucceed(fs.Sub("data")),
								MetaCodec: json.Codec,
								Channel: channel.Channel{
									Key:      dbKey,
									DataType: telem.Int64T,
									Index:    iKey,
								},
								Instrumentation: PanicLogger(),
								FileSize:        40 * telem.Byte,
							}))
						)
						db2.SetIndex(indexDB2.Index())
						w, _ := MustSucceed2(
							indexDB2.OpenWriter(ctx, unary.WriterConfig{
								Start:   10 * telem.SecondTS,
								Subject: control.Subject{Key: "test", Name: "test"},
							}),
						)
						MustSucceed(
							w.Write(telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(
							w.Write(telem.NewSeriesSecondsTSV(16, 17, 18, 19, 20)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(w.Close())
						Expect(unary.Write(
							ctx,
							db2,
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
						)).To(Succeed())
						Expect(
							deleteRange(
								ctx,
								db2,
								(13 * telem.SecondTS).Range(18*telem.SecondTS),
							),
						).To(Succeed())

						Expect(indexDB2.Close()).To(Succeed())
						Expect(db2.Close()).To(Succeed())
					},
				)

				// This test addresses a bug of the same origin as the previous one: it
				// is important to realize that the start of the domain used to find the
				// offset in delete is NOT necessarily the start of the domain in the
				// index channel as well. Previously in the codebase we checked that the
				// ensuing Stamp operation must be exact since we made that assumption,
				// as a result, the codebase DPanic'ed when it did not need to.
				It(
					"Should work when the index approximation is not exact",
					func(ctx SpecContext) {
						var (
							iKey     = GenerateChannelKey()
							dbKey    = GenerateChannelKey()
							indexDB2 = MustSucceed(unary.Open(ctx, unary.Config{
								FS:        MustSucceed(fs.Sub("index")),
								MetaCodec: json.Codec,
								Channel: channel.Channel{
									Key:      iKey,
									DataType: telem.TimestampT,
									IsIndex:  true,
									Index:    iKey,
								},
								Instrumentation: PanicLogger(),
								FileSize:        40 * telem.Byte,
							}))
							db2 = MustSucceed(unary.Open(ctx, unary.Config{
								FS:        MustSucceed(fs.Sub("data")),
								MetaCodec: json.Codec,
								Channel: channel.Channel{
									Key:      dbKey,
									DataType: telem.Int64T,
									Index:    iKey,
								},
								Instrumentation: PanicLogger(),
								FileSize:        17 * telem.Byte,
							}))
						)
						db2.SetIndex(indexDB2.Index())
						w, _ := MustSucceed2(
							indexDB2.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start:   10 * telem.SecondTS,
									Subject: control.Subject{Key: "test", Name: "test"},
								},
							),
						)
						MustSucceed(
							w.Write(telem.NewSeriesSecondsTSV(10, 12, 14, 16, 18, 20)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(
							w.Write(telem.NewSeriesSecondsTSV(22, 24, 26, 28, 30)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(w.Close())
						w, _ = MustSucceed2(
							db2.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start: 10 * telem.SecondTS,
									Subject: control.Subject{
										Key:  "test2",
										Name: "test2",
									},
								},
							),
						)
						MustSucceed(
							w.Write(telem.NewSeriesV[int64](10, 12, 14, 16, 18)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(
							w.Write(telem.NewSeriesV[int64](20, 22, 24, 26, 28, 30)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(w.Close())
						Expect(
							deleteRange(
								ctx,
								db2,
								(20 * telem.SecondTS).Range(27*telem.SecondTS),
							),
						).To(Succeed())

						f := MustSucceed(
							ReadUnary(ctx, db2, telem.TimeRangeMax),
						)
						Expect(f.Count()).To(Equal(2))
						Expect(
							f.SeriesAt(0),
						).To(MatchSeriesDataV[int64](10, 12, 14, 16, 18))
						Expect(f.SeriesAt(1)).To(MatchSeriesDataV[int64](28, 30))

						Expect(indexDB2.Close()).To(Succeed())
						Expect(db2.Close()).To(Succeed())
					},
				)

				// This test addresses an edge case in the previous test, where we
				// attempt to delete before the first element in a cut-off domain.
				It(
					"Should work when we delete before the first element in a cut-off domain",
					func(ctx SpecContext) {
						var (
							iKey     = GenerateChannelKey()
							dbKey    = GenerateChannelKey()
							indexDB2 = MustSucceed(unary.Open(ctx, unary.Config{
								FS:        MustSucceed(fs.Sub("index")),
								MetaCodec: json.Codec,
								Channel: channel.Channel{
									Key:      iKey,
									DataType: telem.TimestampT,
									IsIndex:  true,
									Index:    iKey,
								},
								Instrumentation: PanicLogger(),
								FileSize:        40 * telem.Byte,
							}))
							db2 = MustSucceed(unary.Open(ctx, unary.Config{
								FS:        MustSucceed(fs.Sub("data")),
								MetaCodec: json.Codec,
								Channel: channel.Channel{
									Key:      dbKey,
									DataType: telem.Int64T,
									Index:    iKey,
								},
								Instrumentation: PanicLogger(),
								FileSize:        17 * telem.Byte,
							}))
						)
						db2.SetIndex(indexDB2.Index())
						w, _ := MustSucceed2(
							indexDB2.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start:   10 * telem.SecondTS,
									Subject: control.Subject{Key: "test", Name: "test"},
								},
							),
						)
						MustSucceed(
							w.Write(telem.NewSeriesSecondsTSV(10, 12, 14, 16, 18, 20)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(
							w.Write(telem.NewSeriesSecondsTSV(22, 24, 26, 28, 30)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(w.Close())
						w, _ = MustSucceed2(
							db2.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start: 10 * telem.SecondTS,
									Subject: control.Subject{
										Key:  "test2",
										Name: "test2",
									},
								},
							),
						)
						MustSucceed(
							w.Write(telem.NewSeriesV[int64](10, 12, 14, 16, 18, 20)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(
							w.Write(telem.NewSeriesV[int64](22, 24, 26, 28, 30)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(w.Close())
						Expect(
							deleteRange(
								ctx,
								db2,
								(21 * telem.SecondTS).Range(27*telem.SecondTS),
							),
						).To(Succeed())

						f := MustSucceed(
							ReadUnary(ctx, db2, telem.TimeRangeMax),
						)
						Expect(f.Count()).To(Equal(2))
						Expect(
							f.SeriesAt(0),
						).To(MatchSeriesDataV[int64](10, 12, 14, 16, 18, 20))
						Expect(f.SeriesAt(1)).To(MatchSeriesDataV[int64](28, 30))

						Expect(indexDB2.Close()).To(Succeed())
						Expect(db2.Close()).To(Succeed())
					},
				)
				It(
					"Should work when we delete at the first element in a cut-off domain",
					func(ctx SpecContext) {
						var (
							iKey     = GenerateChannelKey()
							dbKey    = GenerateChannelKey()
							indexDB2 = MustSucceed(unary.Open(ctx, unary.Config{
								FS:        MustSucceed(fs.Sub("index")),
								MetaCodec: json.Codec,
								Channel: channel.Channel{
									Key:      iKey,
									DataType: telem.TimestampT,
									IsIndex:  true,
									Index:    iKey,
								},
								Instrumentation: PanicLogger(),
								FileSize:        40 * telem.Byte,
							}))
							db2 = MustSucceed(unary.Open(ctx, unary.Config{
								FS:        MustSucceed(fs.Sub("data")),
								MetaCodec: json.Codec,
								Channel: channel.Channel{
									Key:      dbKey,
									DataType: telem.Int64T,
									Index:    iKey,
								},
								Instrumentation: PanicLogger(),
								FileSize:        17 * telem.Byte,
							}))
						)
						db2.SetIndex(indexDB2.Index())
						w, _ := MustSucceed2(
							indexDB2.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start:   10 * telem.SecondTS,
									Subject: control.Subject{Key: "test", Name: "test"},
								},
							),
						)
						MustSucceed(
							w.Write(telem.NewSeriesSecondsTSV(10, 12, 14, 16, 18, 20)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(
							w.Write(telem.NewSeriesSecondsTSV(22, 24, 26, 28, 30)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(w.Close())
						w, _ = MustSucceed2(
							db2.OpenWriter(
								ctx,
								unary.WriterConfig{
									Start: 10 * telem.SecondTS,
									Subject: control.Subject{
										Key:  "test2",
										Name: "test2",
									},
								},
							),
						)
						MustSucceed(
							w.Write(telem.NewSeriesV[int64](10, 12, 14, 16, 18, 20)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(
							w.Write(telem.NewSeriesV[int64](22, 24, 26, 28, 30)),
						)
						MustSucceed(w.Commit(ctx))
						MustSucceed(w.Close())
						Expect(
							deleteRange(
								ctx,
								db2,
								(23 * telem.SecondTS).Range(27*telem.SecondTS),
							),
						).To(Succeed())

						f := MustSucceed(
							ReadUnary(ctx, db2, telem.TimeRangeMax),
						)
						Expect(f.Count()).To(Equal(3))
						Expect(
							f.SeriesAt(0),
						).To(MatchSeriesDataV[int64](10, 12, 14, 16, 18, 20))
						Expect(f.SeriesAt(1)).To(MatchSeriesDataV[int64](22))
						Expect(f.SeriesAt(2)).To(MatchSeriesDataV[int64](28, 30))

						Expect(indexDB2.Close()).To(Succeed())
						Expect(db2.Close()).To(Succeed())
					},
				)
			})

			Describe("OpenDelete", func() {
				It("Should delete the range when del runs", func(ctx SpecContext) {
					Expect(unary.Write(
						ctx, indexDB, 10*telem.SecondTS,
						telem.NewSeriesSecondsTSV(10, 11, 12, 13),
					)).To(Succeed())
					Expect(unary.Write(
						ctx, dataDB, 10*telem.SecondTS,
						telem.NewSeriesV[int64](0, 1, 2, 3),
					)).To(Succeed())
					tr := (10 * telem.SecondTS).Range(12 * telem.SecondTS)
					del, release := MustSucceed2(dataDB.OpenDelete(tr))
					MustSucceed(del(ctx))
					release()
					Expect(MustSucceed(hasDataFor(ctx,
						dataDB, tr))).To(BeFalse())
				})
				It("Should return an error when a writer controls the range",
					func(ctx SpecContext) {
						w, _ := MustSucceed2(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
							Subject: control.Subject{
								Key:  "foo_writer",
								Name: "foo_writer",
							},
						}))
						Expect(dataDB.OpenDelete(
							(10 * telem.SecondTS).Range(12 * telem.SecondTS),
						)).Error().To(MatchError(control.ErrUnauthorized))
						MustSucceed(w.Close())
					})
				It("Should return an error for an invalid range", func() {
					Expect(dataDB.OpenDelete(
						(12 * telem.SecondTS).Range(10 * telem.SecondTS),
					)).Error().To(MatchError(ContainSubstring("cannot be after")))
				})
				It("Should return an error when the DB is closed", func() {
					Expect(dataDB.Close()).To(Succeed())
					Expect(dataDB.OpenDelete(
						(10 * telem.SecondTS).Range(12 * telem.SecondTS),
					)).Error().To(MatchError(unary.ErrDBClosed))
				})
				It("Should make OpenHold wait until release", func(ctx SpecContext) {
					Expect(unary.Write(
						ctx, indexDB, 10*telem.SecondTS,
						telem.NewSeriesSecondsTSV(10, 11, 12, 13),
					)).To(Succeed())
					Expect(unary.Write(
						ctx, dataDB, 10*telem.SecondTS,
						telem.NewSeriesV[int64](0, 1, 2, 3),
					)).To(Succeed())
					tr := (10 * telem.SecondTS).Range(12 * telem.SecondTS)
					del, release := MustSucceed2(dataDB.OpenDelete(tr))
					found := make(chan bool, 1)
					go func() {
						defer GinkgoRecover()
						found <- MustSucceed(hasDataFor(ctx,
							dataDB, tr))
					}()
					Consistently(found, 50*time.Millisecond).ShouldNot(Receive())
					MustSucceed(del(ctx))
					release()
					Eventually(found).Should(Receive(BeFalse()))
				})
				It("Should make WriteCursor wait until release", func(ctx SpecContext) {
					tr := (10 * telem.SecondTS).Range(12 * telem.SecondTS)
					_, release := MustSucceed2(indexDB.OpenDelete(tr))
					cursor := make(chan telem.Alignment, 1)
					go func() {
						defer GinkgoRecover()
						cursor <- MustSucceed(indexDB.WriteCursor(10 * telem.SecondTS))
					}()
					Consistently(cursor, 50*time.Millisecond).ShouldNot(Receive())
					release()
					Eventually(cursor).Should(Receive())
				})
				It("Should make a writer wait until release", func(ctx SpecContext) {
					Expect(unary.Write(
						ctx, indexDB, 10*telem.SecondTS,
						telem.NewSeriesSecondsTSV(10, 11, 12, 13),
					)).To(Succeed())
					tr := (10 * telem.SecondTS).Range(12 * telem.SecondTS)
					_, release := MustSucceed2(dataDB.OpenDelete(tr))
					opened := make(chan *unary.Writer, 1)
					go func() {
						defer GinkgoRecover()
						w, _ := MustSucceed2(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
							Subject: control.Subject{
								Key:  "foo_writer",
								Name: "foo_writer",
							},
						}))
						opened <- w
					}()
					Consistently(opened, 50*time.Millisecond).ShouldNot(Receive())
					release()
					var w *unary.Writer
					Eventually(opened).Should(Receive(&w))
					MustSucceed(w.Write(telem.NewSeriesV[int64](0, 1, 2, 3)))
					MustSucceed(w.Commit(ctx))
					MustSucceed(w.Close())
				})
			})

			Describe("OpenHold", func() {
				It(
					"Should return whether there is data for the given range",
					func(ctx SpecContext) {
						Expect(
							unary.Write(
								ctx,
								indexDB,
								10*telem.SecondTS,
								telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15, 16),
							),
						).To(Succeed())
						Expect(
							unary.Write(
								ctx,
								dataDB,
								10*telem.SecondTS,
								telem.NewSeriesV[int64](0, 1, 2, 3, 4, 5, 6),
							),
						).To(Succeed())
						hasData := MustSucceed(
							hasDataFor(
								ctx,
								dataDB,
								(12 * telem.SecondTS).Range(23*telem.SecondTS),
							),
						)
						Expect(hasData).To(BeTrue())

						hasData = MustSucceed(
							hasDataFor(
								ctx,
								dataDB,
								(16*telem.SecondTS + 1).Range(25*telem.SecondTS),
							),
						)
						Expect(hasData).To(BeFalse())

						hasData = MustSucceed(
							hasDataFor(
								ctx,
								dataDB,
								(5 * telem.SecondTS).Range(10*telem.SecondTS),
							),
						)
						Expect(hasData).To(BeFalse())
					},
				)
				It(
					"Should return true when there is a writer starting before the given time range",
					func(ctx SpecContext) {
						w, _ := MustSucceed2(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 5 * telem.SecondTS,
							Subject: control.Subject{
								Key:  "foo_writer",
								Name: "foo_writer",
							},
						}))

						hasData := MustSucceed(
							hasDataFor(
								ctx,
								dataDB,
								(12 * telem.SecondTS).Range(23*telem.SecondTS),
							),
						)
						Expect(hasData).To(BeTrue())

						MustSucceed(w.Close())

						hasData = MustSucceed(
							hasDataFor(
								ctx,
								dataDB,
								(12 * telem.SecondTS).Range(23*telem.SecondTS),
							),
						)
						Expect(hasData).To(BeFalse())
					},
				)
				It(
					"Should return true when there is a writer starting in the middle of the given time range",
					func(ctx SpecContext) {
						w, _ := MustSucceed2(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 15 * telem.SecondTS,
							Subject: control.Subject{
								Key:  "foo_writer",
								Name: "foo_writer",
							},
						}))

						hasData := MustSucceed(
							hasDataFor(
								ctx,
								dataDB,
								(12 * telem.SecondTS).Range(23*telem.SecondTS),
							),
						)
						Expect(hasData).To(BeTrue())

						MustSucceed(w.Close())

						hasData = MustSucceed(
							hasDataFor(
								ctx,
								dataDB,
								(12 * telem.SecondTS).Range(23*telem.SecondTS),
							),
						)
						Expect(hasData).To(BeFalse())
					},
				)
				It(
					"Should return false when there is a writer starting after the given time range",
					func(ctx SpecContext) {
						w, _ := MustSucceed2(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 25 * telem.SecondTS,
							Subject: control.Subject{
								Key:  "foo_writer",
								Name: "foo_writer",
							},
						}))

						hasData := MustSucceed(
							hasDataFor(
								ctx,
								dataDB,
								(12 * telem.SecondTS).Range(23*telem.SecondTS),
							),
						)
						Expect(hasData).To(BeFalse())

						MustSucceed(w.Close())
					},
				)
				It("Should make a writer wait until release", func(ctx SpecContext) {
					tr := (10 * telem.SecondTS).Range(12 * telem.SecondTS)
					_, release := MustSucceed2(dataDB.OpenHold(ctx, tr))
					opened := make(chan *unary.Writer, 1)
					go func() {
						defer GinkgoRecover()
						w, _ := MustSucceed2(dataDB.OpenWriter(ctx, unary.WriterConfig{
							Start: 10 * telem.SecondTS,
							Subject: control.Subject{
								Key:  "foo_writer",
								Name: "foo_writer",
							},
						}))
						opened <- w
					}()
					Consistently(opened, 50*time.Millisecond).ShouldNot(Receive())
					release()
					var w *unary.Writer
					Eventually(opened).Should(Receive(&w))
					MustSucceed(w.Close())
				})
				It(
					"Should return an error when the DB is closed",
					func(ctx SpecContext) {
						Expect(dataDB.Close()).To(Succeed())
						Expect(dataDB.OpenHold(
							ctx,
							(10 * telem.SecondTS).Range(12*telem.SecondTS),
						)).Error().To(MatchError(unary.ErrDBClosed))
					},
				)
			})

			Describe("MarkClosed", func() {
				tr := (10 * telem.SecondTS).Range(12 * telem.SecondTS)
				It("Should refuse while a delete is open", func() {
					_, release := MustSucceed2(dataDB.OpenDelete(tr))
					Expect(dataDB.MarkClosed()).To(MatchError(resource.ErrOpen))
					release()
					Expect(dataDB.MarkClosed()).To(Succeed())
					dataDB.UnmarkClosed()
				})
				It("Should refuse while a hold is open", func(ctx SpecContext) {
					_, release := MustSucceed2(dataDB.OpenHold(ctx, tr))
					Expect(dataDB.MarkClosed()).To(MatchError(resource.ErrOpen))
					release()
					Expect(dataDB.MarkClosed()).To(Succeed())
					dataDB.UnmarkClosed()
				})
			})
		})
	}
})
