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
	"context"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a history handler beside the commit of a held channel",
	func() {
		for fsName, openFS := range FileSystems {
			Context("FS: "+fsName, func() {
				DescribeTable(
					"Should call a history handler after the commit releases its locks, so "+
						"that the handler can commit another writer of the index",
					func(ctx SpecContext, heldLater bool) {
						db := mustOpenDBOnFS(ctx, openFS())
						clock, data, held := GenerateChannelKey(), GenerateChannelKey(),
							GenerateChannelKey()
						Expect(db.CreateChannel(
							ctx,
							cesium.Channel{
								Key:      clock,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							cesium.Channel{
								Key:      data,
								Index:    clock,
								DataType: telem.Int64T,
							},
							cesium.Channel{
								Key:      held,
								Index:    clock,
								DataType: telem.Int64T,
							},
						)).To(Succeed())
						By("Storing later samples, so that the commit changes history")
						later := []cesium.ChannelKey{clock, data}
						series := []telem.Series{
							telem.NewSeriesSecondsTSV(10, 11),
							telem.NewSeriesV[int64](8, 9),
						}
						if heldLater {
							later = append(later, held)
							series = append(series, telem.NewSeriesV[int64](8, 9))
						}
						lw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Start:    10 * telem.SecondTS,
							Channels: later,
							Clock:    clock,
						}))
						MustSucceed2(
							lw.Write(ctx, telem.MultiFrame(later, series), nil),
						)
						MustSucceed2(lw.Commit(ctx, nil))
						Expect(lw.Close(ctx)).To(Succeed())
						var (
							fired, fast atomic.Bool
							otherErr    error
							finished    = make(chan struct{})
						)
						DeferCleanup(db.OnHistoryChange(
							func(context.Context, cesium.HistoryChange) {
								if !fired.CompareAndSwap(false, true) {
									return
								}
								go func() {
									defer GinkgoRecover()
									defer close(finished)
									otherErr = func() error {
										other, err := db.OpenWriter(
											ctx,
											cesium.WriterConfig{
												Start:    6 * telem.SecondTS,
												Channels: []cesium.ChannelKey{clock},
												Clock:    clock,
											},
										)
										if err != nil {
											return err
										}
										if _, _, err = other.Write(
											ctx,
											telem.UnaryFrame(
												clock,
												telem.NewSeriesSecondsTSV(6, 7),
											),
											nil,
										); err == nil {
											_, _, err = other.Commit(ctx, nil)
										}
										return xerrors.Join(err, other.Close(ctx))
									}()
								}()
								select {
								case <-finished:
									fast.Store(true)
								case <-time.After(2 * time.Second):
								}
							},
						))
						keys := []cesium.ChannelKey{clock, data, held}
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Start:    2 * telem.SecondTS,
							Channels: keys,
							Clock:    clock,
						}))
						MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
							telem.NewSeriesSecondsTSV(2, 3),
							telem.NewSeriesV[int64](1, 2),
							telem.NewSeriesV[int64](1, 2),
						}), nil))
						By("Holding a channel with a write that skips it")
						MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
							telem.NewSeriesSecondsTSV(4),
							telem.NewSeriesV[int64](3),
							telem.NewSeriesV[int64](3),
						}), func(k cesium.ChannelKey) bool { return k == held }))
						MustSucceed2(w.Commit(ctx, nil))
						Expect(w.Close(ctx)).To(Succeed())
						Expect(fired.Load()).To(BeTrue())
						Eventually(finished).Should(BeClosed())
						Expect(otherErr).ToNot(HaveOccurred())
						Expect(fast.Load()).To(
							BeTrue(),
							"the commit in the history handler waited for the commit of "+
								"the held channel",
						)
						fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock, held))
						stamps := make([]telem.TimeStamp, 0, 6)
						for _, s := range fr.Get(clock).Series {
							stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
						}
						Expect(stamps).To(ContainElements(
							2*telem.SecondTS,
							3*telem.SecondTS,
							4*telem.SecondTS,
							6*telem.SecondTS,
							7*telem.SecondTS,
						))
						values := make([]int64, 0, 4)
						for _, s := range fr.Get(held).Series {
							values = append(values, s.Unmarshal[int64]()...)
						}
						want := []int64{1, 2}
						if heldLater {
							want = append(want, 8, 9)
						}
						Expect(values).To(Equal(want))
					},
					Entry("when the held channel has no later samples", false),
					Entry(
						"when the held channel has later samples, so that its own commit "+
							"changes history",
						true,
					),
				)
			})
		}
	},
)
