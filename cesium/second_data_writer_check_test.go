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
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a second writer of the data alone from the same start",
	func() {
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				var db *cesium.DB
				BeforeEach(func(ctx SpecContext) {
					db = openDBOnFS(ctx, openFS())
					DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
				})
				It("Should keep the data channel readable when it commits after the "+
					"first writer lost control", func(ctx SpecContext) {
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
					iw := open(idx)
					MustSucceed2(iw.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx},
						[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)},
					), nil))
					Expect(MustSucceed2(iw.Commit(ctx, nil))).To(
						Equal(12*telem.SecondTS + 1),
					)
					first := open(data)
					MustSucceed2(first.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{data},
						[]telem.Series{telem.NewSeriesV[int64](1, 2, 3)},
					), nil))
					By("Committing the first writer after the second took control")
					_, skipped := MustSucceed2(first.Commit(
						ctx,
						func(k cesium.ChannelKey) bool { return k == data },
					))
					Expect(skipped).To(BeTrue())
					second := open(data)
					MustSucceed2(second.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{data},
						[]telem.Series{telem.NewSeriesV[int64](7)},
					), nil))
					_, _, commitErr := second.Commit(ctx, nil)
					closeErr := second.Close()
					Expect(first.Close()).To(Succeed())
					Expect(iw.Close()).To(Succeed())
					series := MustSucceed(
						db.Read(ctx, telem.TimeRangeMax, data),
					).Get(data).Series
					By(
						"Storing the sample of the second writer at 10 s, or refusing it",
					)
					if commitErr != nil {
						Expect(commitErr).To(MatchError(index.ErrDiscontinuous))
						Expect(closeErr).To(MatchError(index.ErrDiscontinuous))
						Expect(series).To(BeEmpty())
						return
					}
					Expect(closeErr).ToNot(HaveOccurred())
					Expect(series).To(HaveLen(1))
					Expect(series[0].TimeRange).To(Equal(
						(10 * telem.SecondTS).Range(10*telem.SecondTS + 1),
					))
					Expect(series[0].Unmarshal[int64]()).To(Equal([]int64{7}))
				})
			})
		}
	},
)
