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
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a second writer of the data alone from the same start",
	func() {
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				var (
					fsys    xfs.FS
					db      *cesium.DB
					mu      sync.Mutex
					handled []error
				)
				reports := func() []error {
					mu.Lock()
					defer mu.Unlock()
					return slices.Clone(handled)
				}
				report := cesium.WithErrorHandler(func(err error) {
					mu.Lock()
					defer mu.Unlock()
					handled = append(handled, err)
				})
				BeforeEach(func(ctx SpecContext) {
					handled = nil
					fsys = openFS()
					db = openDBOnFS(ctx, fsys, report)
					DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
				})
				DescribeTable(
					"Should store the samples of the first writer at their "+
						"stamps, drop the sample of the second writer that the index does "+
						"not stamp, and report it once",
					func(ctx SpecContext, closeClock bool) {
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
						iw := open(idx)
						MustSucceed2(iw.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{idx},
							[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)},
						), nil))
						Expect(MustSucceed2(iw.Commit(ctx, nil))).To(
							Equal(12*telem.SecondTS + 1),
						)
						if closeClock {
							Expect(iw.Close()).To(Succeed())
						}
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
						MustSucceed2(second.Commit(ctx, nil))
						Expect(second.Close()).To(Succeed())
						Expect(first.Close()).To(Succeed())
						if !closeClock {
							Expect(iw.Close()).To(Succeed())
						}
						stored := func() {
							GinkgoHelper()
							series := MustSucceed(
								db.Read(ctx, telem.TimeRangeMax, data),
							).Get(data).Series
							Expect(series).ToNot(BeEmpty())
							values := make([]int64, 0, 3)
							for _, s := range series {
								values = append(values, s.Unmarshal[int64]()...)
							}
							Expect(values).To(Equal([]int64{1, 2, 3}))
							Expect(
								series[0].TimeRange.Start,
							).To(Equal(10 * telem.SecondTS))
							Expect(series[len(series)-1].TimeRange.End).To(
								Equal(12*telem.SecondTS + 1),
							)
						}
						By("Storing 1, 2, and 3 at 10 s to 12 s, and not 7")
						stored()
						By("Reporting the dropped sample once")
						Eventually(reports).Should(
							ConsistOf(MatchError(index.ErrDiscontinuous)),
						)
						Consistently(reports, 250*time.Millisecond).Should(HaveLen(1))
						By("Keeping the same samples after a reopen")
						Expect(db.Close()).To(Succeed())
						db = openDBOnFS(ctx, fsys, report)
						stored()
					},
					Entry("with the clock writer open", false),
					Entry(
						"with the clock writer closed before the data writers open",
						true,
					),
				)
			})
		}
	},
)
