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
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	xcontrol "github.com/synnaxlabs/x/control"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the end by a writer of a clock that lacks one of its channels",
	func() {
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				DescribeTable(
					"Should refuse the end, and keep the clock in one series, when "+
						"another writer controls one of its channels",
					func(
						ctx SpecContext,
						pending bool,
						want []int64,
					) {
						db := mustOpenLogDBOnFS(ctx, openFS())
						own, taken := db.createStored(
							ctx,
							telem.Int64T,
						), db.createStored(
							ctx,
							telem.Int64T,
						)
						both := channel.Keys{channel.Key(own), channel.Key(taken)}
						open := func(
							subject string,
							keys []cesium.ChannelKey,
							authority xcontrol.Authority,
							mode writer.Mode,
							start telem.TimeStamp,
						) *writer.Writer {
							GinkgoHelper()
							return MustSucceed(db.OpenWriter(ctx, storageConfig{
								ControlSubject: xcontrol.Subject{
									Key:  subject,
									Name: subject,
								},
								Channels:    keys,
								Authorities: []xcontrol.Authority{authority},
								Start:       start,
								Mode:        mode,
							})).w
						}
						w := open(
							"clock",
							[]cesium.ChannelKey{own, taken},
							200,
							writer.ModePersistStream,
							10*telem.SecondTS,
						)
						Expect(w.Write(clockedFrame(w, both, 10, 11))).
							To(BeTrue())
						_, authorized := MustSucceed2(w.Commit())
						Expect(authorized).To(BeTrue())
						if pending {
							Expect(w.Write(clockedFrame(w, both, 12))).
								To(BeTrue())
						}
						holder := open(
							"holder",
							[]cesium.ChannelKey{taken},
							250,
							writer.ModeStreamOnly,
							30*telem.SecondTS,
						)
						Expect(
							holder.Write(clockedFrame(holder, both[1:], 30)),
						).To(BeTrue())
						Expect(w.Write(clockedFrame(w, both, 13))).To(BeFalse())
						By(
							"Refusing the end while the holder controls one channel",
						)
						ended := MustSucceed(
							w.EndDomain(clocksOf(w, both)),
						)
						Expect(holder.Close()).To(Succeed())
						Expect(w.Write(clockedFrame(w, both, 14))).To(BeTrue())
						MustSucceed2(w.Commit())
						Expect(w.Close()).To(Succeed())
						Expect(
							ended,
						).To(BeFalse(), "the end by the writer of the clock")
						series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, own)).
							Get(own).Series
						Expect(series).To(HaveLen(1), "the series of the clock")
						Expect(series[0].Data).
							To(Equal(telem.NewSeriesV(want...).Data))
					},
					Entry(
						"nothing pending",
						false,
						[]int64{10, 11, 13, 14},
					),
					Entry(
						"samples pending",
						true,
						[]int64{10, 11, 12, 13, 14},
					),
				)
			})
		}
	},
)
