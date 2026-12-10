// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	xcontrol "github.com/synnaxlabs/x/control"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: an end of the domain of a clock that another writer holds",
	func() {
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				DescribeTable(
					"Should refuse the end as a write or a commit is refused, and keep the "+
						"domain of the holder",
					func(
						ctx SpecContext,
						dataAlone, openedFirst, errOnUnauthorized, joined bool,
					) {
						db := mustOpenLogDBOnFS(ctx, openFS())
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
						open := func(
							subject string,
							keys []cesium.ChannelKey,
							authority xcontrol.Authority,
							errOnUnauthorized bool,
						) *writer.Writer {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, storageConfig{
								ControlSubject: xcontrol.Subject{
									Key:  subject,
									Name: subject,
								},
								Channels:          keys,
								Authorities:       []xcontrol.Authority{authority},
								Start:             10 * telem.SecondTS,
								ErrOnUnauthorized: new(errOnUnauthorized),
							})).w
						}
						clock := func(seconds ...telem.TimeStamp) frame.Frame {
							return frame.NewUnary(
								channel.Key(idx),
								telem.NewSeriesSecondsTSV(seconds...),
							)
						}
						var w *writer.Writer
						lower := []cesium.ChannelKey{idx, data}
						if dataAlone {
							lower = []cesium.ChannelKey{data}
						}
						if openedFirst {
							w = open("lower", lower, 200, errOnUnauthorized)
						}
						holder := open("holder", []cesium.ChannelKey{idx}, 250, false)
						if !openedFirst {
							w = open("lower", lower, 200, errOnUnauthorized)
						}
						Expect(holder.Write(clock(10, 11))).To(BeTrue())
						_, authorized := MustSucceed2(holder.Commit())
						Expect(authorized).To(BeTrue())
						if dataAlone {
							Expect(w.Write(frame.NewUnary(
								channel.Key(data),
								telem.NewSeriesV[int64](1, 2),
							))).To(BeTrue())
						}
						if joined {
							By(
								"Writing the clock and the data, which the holder refuses",
							)
							Expect(w.Write(frame.NewMulti(
								[]channel.Key{channel.Key(idx), channel.Key(data)},
								[]telem.Series{
									telem.NewSeriesSecondsTSV(20),
									telem.NewSeriesV[int64](4),
								},
							))).To(BeFalse())
						}
						By("Refusing the end by the writer below the holder")
						end := channel.KeysFromUint32([]cesium.ChannelKey{idx})
						ended := MustSucceed(w.EndDomain(end))
						By("Keeping one domain for the samples of the holder")
						Expect(holder.Write(clock(12))).To(BeTrue())
						_, authorized = MustSucceed2(holder.Commit())
						Expect(authorized).To(BeTrue())
						Expect(holder.Close()).To(Succeed())
						Expect(w.Close()).To(Succeed())
						Expect(
							ended,
						).To(BeFalse(), "the end by the writer below the holder")
						series := MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, idx),
						).Get(idx).Series
						Expect(series).To(HaveLen(1))
						Expect(series[0].Data).
							To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12).Data))
					},
					Entry(
						"when the writer opened after the holder",
						false,
						false,
						false,
						false,
					),
					Entry(
						"when the writer opened before the holder",
						false,
						true,
						false,
						false,
					),
					Entry(
						"when the writer opened before the holder, with errors on "+
							"unauthorized calls",
						false,
						true,
						true,
						false,
					),
					Entry(
						"when a writer of the data alone opened after the holder and "+
							"wrote",
						true,
						false,
						false,
						false,
					),
					Entry(
						"when a writer of the data alone opened after the holder, wrote, "+
							"and then wrote the clock with its data",
						true,
						false,
						false,
						true,
					),
				)

				It("Should refuse the end, and change nothing that is stored, when no "+
					"writer holds the clock and another writer controls the data "+
					"channel", func(ctx SpecContext) {
					db := mustOpenLogDBOnFS(ctx, openFS())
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
					open := func(
						subject string,
						keys []cesium.ChannelKey,
						authority xcontrol.Authority,
						mode writer.Mode,
					) *writer.Writer {
						GinkgoHelper()
						return MustSucceed(db.OpenWriter(ctx, storageConfig{
							ControlSubject: xcontrol.Subject{
								Key:  subject,
								Name: subject,
							},
							Channels:    keys,
							Authorities: []xcontrol.Authority{authority},
							Start:       10 * telem.SecondTS,
							Mode:        mode,
						})).w
					}
					values := func(v ...int64) frame.Frame {
						return frame.NewUnary(channel.Key(data), telem.NewSeriesV(v...))
					}
					clock := open(
						"clock",
						[]cesium.ChannelKey{idx},
						250,
						writer.ModePersistStream,
					)
					Expect(clock.Write(frame.NewUnary(
						channel.Key(idx),
						telem.NewSeriesSecondsTSV(10, 11, 12),
					))).To(BeTrue())
					_, authorized := MustSucceed2(clock.Commit())
					Expect(authorized).To(BeTrue())
					Expect(clock.Close()).To(Succeed())
					w := open(
						"lower",
						[]cesium.ChannelKey{data},
						200,
						writer.ModePersistStream,
					)
					holder := open(
						"holder",
						[]cesium.ChannelKey{data},
						250,
						writer.ModeStreamOnly,
					)
					Expect(holder.Write(values(1, 2))).To(BeTrue())
					Expect(w.Write(values(7))).To(BeFalse())
					By("Refusing the end by the writer that lacks its data channel")
					ended := MustSucceed(
						w.EndDomain(channel.KeysFromUint32([]cesium.ChannelKey{idx})),
					)
					_, committed := MustSucceed2(w.Commit())
					Expect(holder.Close()).To(Succeed())
					Expect(w.Close()).To(Succeed())
					Expect(
						ended,
					).To(BeFalse(), "the end by the writer that lacks its data")
					Expect(committed).To(BeFalse())
					fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, data))
					Expect(fr.Get(data).Series).To(BeEmpty())
					series := fr.Get(idx).Series
					Expect(series).To(HaveLen(1))
					Expect(series[0].Data).
						To(Equal(telem.NewSeriesSecondsTSV(10, 11, 12).Data))
				})
			})
		}
	},
)
