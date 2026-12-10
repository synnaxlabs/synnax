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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a later commit after a commit that skipped a channel", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			It("Should store the samples that each skipped commit left, for every "+
				"channel, when a later commit has control of both channels", func(
				ctx SpecContext,
			) {
				db := mustOpenDBOnFS(ctx, openFS())
				idx := GenerateChannelKey()
				held, other := GenerateChannelKey(), GenerateChannelKey()
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
					cesium.Channel{Key: held, Index: idx, DataType: telem.Int64T},
					cesium.Channel{Key: other, Index: idx, DataType: telem.Int64T},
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
				Expect(MustSucceed2(iw.Commit(ctx, nil))).
					To(Equal(13*telem.SecondTS + 1))
				write := func(values ...int64) {
					GinkgoHelper()
					MustSucceed2(dw.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{held, other},
						[]telem.Series{
							telem.NewSeriesV(values...),
							telem.NewSeriesV(values...),
						},
					), nil))
				}
				skip := func(key cesium.ChannelKey) {
					GinkgoHelper()
					_, skipped := MustSucceed2(dw.Commit(
						ctx,
						func(k cesium.ChannelKey) bool { return k == key },
					))
					Expect(skipped).To(BeTrue())
				}
				write(1, 2)
				By("Committing after another writer took control of the other channel")
				skip(other)
				write(3, 4)
				By("Committing after another writer took control of the held channel")
				skip(held)
				By("Committing again with control of both channels")
				end, skipped := MustSucceed2(dw.Commit(ctx, nil))
				Expect(dw.Close()).To(Succeed())
				Expect(iw.Close()).To(Succeed())
				stored := func(key cesium.ChannelKey) {
					GinkgoHelper()
					series := MustSucceed(
						db.Read(ctx, telem.TimeRangeMax, key),
					).Get(key).Series
					Expect(series).To(HaveLen(1))
					Expect(series[0].Unmarshal[int64]()).To(Equal([]int64{1, 2, 3, 4}))
					Expect(series[0].TimeRange).To(Equal(
						(10 * telem.SecondTS).Range(13*telem.SecondTS + 1),
					))
				}
				stored(held)
				stored(other)
				Expect(skipped).To(BeFalse())
				Expect(end).To(Equal(13*telem.SecondTS + 1))
			})
		})
	}
})
