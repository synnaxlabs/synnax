// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: the commit of a writer of data alone that lost control",
	func() {
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				var (
					db *cesium.DB
					// mu guards reports, the errors that the DB reported.
					mu      sync.Mutex
					reports []error
				)
				BeforeEach(func(ctx SpecContext) {
					reports = nil
					db = openDBOnFS(ctx, openFS(), cesium.WithErrorHandler(
						func(err error) {
							mu.Lock()
							defer mu.Unlock()
							reports = append(reports, err)
						},
					))
					DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
				})
				reported := func() []error {
					mu.Lock()
					defer mu.Unlock()
					return reports
				}
				// storedAtClose checks that data holds 1, 2, and 3 at 10 s, 11 s, and
				// 12 s, the samples that the held commit asked for, and that the DB
				// reported nothing.
				storedAtClose := func(ctx SpecContext, data cesium.ChannelKey) {
					GinkgoHelper()
					series := MustSucceed(
						db.Read(ctx, telem.TimeRangeMax, data),
					).Get(data).Series
					Expect(series).To(HaveLen(1))
					Expect(
						series[0].Data,
					).To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
					Expect(series[0].TimeRange).To(Equal(telem.TimeRange{
						Start: 10 * telem.SecondTS,
						End:   12*telem.SecondTS + 1,
					}))
					Expect(reported()).To(BeEmpty())
				}
				DescribeTable(
					"Should skip the commit and store none of the samples, whether the "+
						"index commits the stamps before or after the commit",
					func(ctx SpecContext, lagging bool) {
						idx, data := GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      data,
								Index:    idx,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						open := func(key cesium.ChannelKey) *cesium.Writer {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{key},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
						}
						iw, dw := open(idx), open(data)
						MustSucceed2(iw.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{idx},
							[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)},
						), nil))
						commitIndex := func() {
							GinkgoHelper()
							Expect(MustSucceed2(iw.Commit(ctx, nil))).To(
								Equal(12*telem.SecondTS + 1),
							)
						}
						if !lagging {
							commitIndex()
						}
						MustSucceed2(dw.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{data},
							[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
						), nil))
						By("Committing after another writer took control of the data")
						_, skipped := MustSucceed2(dw.Commit(
							ctx,
							func(k cesium.ChannelKey) bool { return k == data },
						))
						if lagging {
							commitIndex()
						}
						Expect(dw.Close()).To(Succeed())
						Expect(iw.Close()).To(Succeed())
						Expect(MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, data),
						).Get(data).Series).To(BeEmpty())
						Expect(skipped).To(BeTrue())
					},
					Entry("when the index commits the stamps first", false),
					Entry("when the index commits the stamps after the commit", true),
				)
				It("Should store the samples that the held commit asked for at Close, "+
					"with no error and no report, when the writer wrote after that "+
					"commit", func(ctx SpecContext) {
					idx, data := GenerateChannelKey(), GenerateChannelKey()
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
					)).To(Succeed())
					open := func(key cesium.ChannelKey) *cesium.Writer {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{key},
							Clock:    idx,
							Start:    10 * telem.SecondTS,
						}))
					}
					iw, dw := open(idx), open(data)
					MustSucceed2(iw.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx},
						[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12, 13)},
					), nil))
					MustSucceed2(dw.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{data},
						[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
					), nil))
					end, skipped := MustSucceed2(dw.Commit(ctx, nil))
					Expect(end).To(Equal(10 * telem.SecondTS))
					Expect(skipped).To(BeFalse())
					MustSucceed2(dw.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{data},
						[]telem.Series{telem.NewSeriesV[int64](4)},
					), nil))
					Expect(MustSucceed2(iw.Commit(ctx, nil))).To(
						Equal(13*telem.SecondTS + 1),
					)
					Expect(dw.Close()).To(Succeed())
					Expect(iw.Close()).To(Succeed())
					storedAtClose(ctx, data)
				})
				DescribeTable(
					"Should store the samples that the held commit asked for at Close, "+
						"with no error and no report, when the writer wrote after that "+
						"commit and then skipped the channel",
					func(ctx SpecContext, skipByCommit bool) {
						idx, data := GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      data,
								Index:    idx,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						open := func(key cesium.ChannelKey) *cesium.Writer {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{key},
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
						}
						iw, dw := open(idx), open(data)
						MustSucceed2(iw.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{idx},
							[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12, 13)},
						), nil))
						write := func(
							skip func(cesium.ChannelKey) bool,
							values ...int64,
						) {
							GinkgoHelper()
							MustSucceed2(dw.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{data},
								[]telem.Series{telem.NewSeriesV(values...)},
							), skip))
						}
						write(nil, 1, 2, 3)
						end, skipped := MustSucceed2(dw.Commit(ctx, nil))
						Expect(end).To(Equal(10 * telem.SecondTS))
						Expect(skipped).To(BeFalse())
						write(nil, 4)
						skipData := func(k cesium.ChannelKey) bool { return k == data }
						if skipByCommit {
							By(
								"Committing after another writer took control of the data",
							)
							MustSucceed2(dw.Commit(ctx, skipData))
						} else {
							By("Writing after another writer took control of the data")
							write(skipData, 5)
						}
						Expect(MustSucceed2(iw.Commit(ctx, nil))).To(
							Equal(13*telem.SecondTS + 1),
						)
						Expect(dw.Close()).To(Succeed())
						Expect(iw.Close()).To(Succeed())
						storedAtClose(ctx, data)
					},
					Entry("with a commit that skips it", true),
					Entry("with a write that skips it", false),
				)
				DescribeTable(
					"Should store the samples of the channel that a commit skipped, and "+
						"the samples of the other channel, when a later commit has "+
						"control, whether the index commits the stamps before or after "+
						"the skipped commit",
					func(ctx SpecContext, lagging bool) {
						idx := GenerateChannelKey()
						lost, kept := GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      lost,
								Index:    idx,
								DataType: telem.Int64T,
							},
							cesium.Channel{
								Key:      kept,
								Index:    idx,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						open := func(keys ...cesium.ChannelKey) *cesium.Writer {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: keys,
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
						}
						iw, dw := open(idx), open(lost, kept)
						MustSucceed2(iw.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{idx},
							[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)},
						), nil))
						commitIndex := func() {
							GinkgoHelper()
							Expect(MustSucceed2(iw.Commit(ctx, nil))).To(
								Equal(12*telem.SecondTS + 1),
							)
						}
						if !lagging {
							commitIndex()
						}
						MustSucceed2(dw.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{lost, kept},
							[]telem.Series{
								telem.NewSeriesV[int64](1, 2, 3),
								telem.NewSeriesV[int64](1, 2, 3),
							},
						), nil))
						By(
							"Committing after another writer took control of one channel",
						)
						_, skipped := MustSucceed2(dw.Commit(
							ctx,
							func(k cesium.ChannelKey) bool { return k == lost },
						))
						Expect(skipped).To(BeTrue())
						if lagging {
							commitIndex()
						}
						By("Committing again with control of both channels")
						MustSucceed2(dw.Commit(ctx, nil))
						Expect(dw.Close()).To(Succeed())
						Expect(iw.Close()).To(Succeed())
						stored := func(key cesium.ChannelKey) {
							GinkgoHelper()
							series := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, key),
							).Get(key).Series
							Expect(series).To(HaveLen(1))
							Expect(
								series[0].Unmarshal[int64](),
							).To(Equal([]int64{1, 2, 3}))
							Expect(series[0].TimeRange).To(Equal(
								(10 * telem.SecondTS).Range(12*telem.SecondTS + 1),
							))
						}
						stored(lost)
						stored(kept)
					},
					Entry("when the index commits the stamps first", false),
					Entry("when the index commits the stamps after the commit", true),
				)
				DescribeTable(
					"Should store the samples of a channel that a commit had control of, "+
						"and the samples that a later commit skipped, when a later commit "+
						"has control, whether the index commits the stamps before or after "+
						"the first commit",
					func(ctx SpecContext, lagging, skipByCommit bool) {
						idx := GenerateChannelKey()
						held, other := GenerateChannelKey(), GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      held,
								Index:    idx,
								DataType: telem.Int64T,
							},
							cesium.Channel{
								Key:      other,
								Index:    idx,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						open := func(keys ...cesium.ChannelKey) *cesium.Writer {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: keys,
								Clock:    idx,
								Start:    10 * telem.SecondTS,
							}))
						}
						iw, dw := open(idx), open(held, other)
						MustSucceed2(iw.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{idx},
							[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12, 13)},
						), nil))
						commitIndex := func() {
							GinkgoHelper()
							Expect(MustSucceed2(iw.Commit(ctx, nil))).To(
								Equal(13*telem.SecondTS + 1),
							)
						}
						if !lagging {
							commitIndex()
						}
						write := func(skip func(cesium.ChannelKey) bool, values ...int64) {
							GinkgoHelper()
							MustSucceed2(dw.Write(ctx, telem.MultiFrame(
								[]cesium.ChannelKey{held, other},
								[]telem.Series{
									telem.NewSeriesV(values...),
									telem.NewSeriesV(values...),
								},
							), skip))
						}
						write(nil, 1, 2)
						By(
							"Committing after another writer took control of the other channel",
						)
						_, skipped := MustSucceed2(dw.Commit(
							ctx,
							func(k cesium.ChannelKey) bool { return k == other },
						))
						Expect(skipped).To(BeTrue())
						skipHeld := func(k cesium.ChannelKey) bool { return k == held }
						if skipByCommit {
							write(nil, 3, 4)
							By(
								"Committing after another writer took control of the held " +
									"channel",
							)
							_, skipped = MustSucceed2(dw.Commit(ctx, skipHeld))
							Expect(skipped).To(BeTrue())
						} else {
							By(
								"Writing after another writer took control of the held " +
									"channel",
							)
							write(skipHeld, 3, 4)
						}
						if lagging {
							commitIndex()
						}
						By("Committing again with control of both channels")
						MustSucceed2(dw.Commit(ctx, nil))
						Expect(dw.Close()).To(Succeed())
						Expect(iw.Close()).To(Succeed())
						read := func(key cesium.ChannelKey) telem.Series {
							GinkgoHelper()
							series := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, key),
							).Get(key).Series
							Expect(series).To(HaveLen(1))
							return series[0]
						}
						heldSeries := read(held)
						if skipByCommit {
							Expect(
								heldSeries.Unmarshal[int64](),
							).To(Equal([]int64{1, 2, 3, 4}))
							Expect(heldSeries.TimeRange).To(Equal(
								(10 * telem.SecondTS).Range(13*telem.SecondTS + 1),
							))
						} else {
							Expect(
								heldSeries.Unmarshal[int64](),
							).To(Equal([]int64{1, 2}))
							Expect(heldSeries.TimeRange).To(Equal(
								(10 * telem.SecondTS).Range(11*telem.SecondTS + 1),
							))
						}
						otherSeries := read(other)
						Expect(
							otherSeries.Unmarshal[int64](),
						).To(Equal([]int64{1, 2, 3, 4}))
						Expect(otherSeries.TimeRange).To(Equal(
							(10 * telem.SecondTS).Range(13*telem.SecondTS + 1),
						))
					},
					Entry(
						"when a write skips it and the index commits the stamps first",
						false,
						false,
					),
					Entry(
						"when a write skips it and the index commits the stamps after the "+
							"first commit",
						true,
						false,
					),
					Entry(
						"when a commit skips it and the index commits the stamps after the "+
							"first commit",
						true,
						true,
					),
				)
			})
		}
	},
)
