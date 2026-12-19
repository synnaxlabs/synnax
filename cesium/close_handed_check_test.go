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
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a history handler beside the close of the last holder of a "+
	"region", func() {
	for fsName, makeFS := range FileSystems {
		Context("FS: "+fsName, func() {
			It("Should call the handler after the close releases the region, so that "+
				"the handler can write in the region", func(ctx SpecContext) {
				db := mustOpenDBOnFS(ctx, makeFS())
				index, data := GenerateChannelKey(), GenerateChannelKey()
				createWithIndex(ctx, db, index, data, telem.Int64T)
				By("Storing a later domain, so that a commit at 10 s changes history")
				later := []cesium.ChannelKey{index, data}
				lw := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: later,
					Clock:    index,
					Start:    30 * telem.SecondTS,
				}))
				MustSucceed2(lw.Write(ctx, telem.MultiFrame(later, []telem.Series{
					telem.NewSeriesSecondsTSV(30, 31),
					telem.NewSeriesV[int64](8, 9),
				}), nil))
				MustSucceed2(lw.Commit(ctx, nil))
				Expect(lw.Close(ctx)).To(Succeed())
				clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{index},
					Clock:    index,
					Start:    10 * telem.SecondTS,
				}))
				stampClock := func(stamps ...telem.TimeStamp) {
					GinkgoHelper()
					MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
						index,
						telem.NewSeriesV(stamps...),
					), nil))
					MustSucceed2(clock.Commit(ctx, nil))
				}
				open := func(start telem.TimeStamp) *cesium.Writer {
					GinkgoHelper()
					return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{data},
						Clock:    index,
						Start:    start,
					}))
				}
				stampClock(10 * telem.SecondTS)
				By("Committing the stamped prefix of three samples")
				w := open(10 * telem.SecondTS)
				v := open(10 * telem.SecondTS)
				MustSucceed2(w.Write(ctx, telem.UnaryFrame(
					data,
					telem.NewSeriesV[int64](1, 2, 3),
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
				By("Handing the unstamped samples to the last holder of the region")
				Expect(w.Close(ctx)).To(Succeed())
				stamps := make([]telem.TimeStamp, 0, 9)
				for s := 11; s < 20; s++ {
					stamps = append(stamps, telem.TimeStamp(s)*telem.SecondTS)
				}
				stampClock(stamps...)
				var (
					fired    atomic.Bool
					otherErr error
					caller   any
					finished = make(chan struct{})
				)
				disconnect := db.OnHistoryChange(
					func(changeCtx context.Context, _ cesium.HistoryChange) {
						if !fired.CompareAndSwap(false, true) {
							return
						}
						caller = changeCtx.Value(closeCaller{})
						go func() {
							defer GinkgoRecover()
							defer close(finished)
							otherErr = func() error {
								o, err := db.OpenWriter(ctx, cesium.WriterConfig{
									Channels: []cesium.ChannelKey{data},
									Clock:    index,
									Start:    15 * telem.SecondTS,
								})
								if err != nil {
									return err
								}
								if _, _, err = o.Write(ctx, telem.UnaryFrame(
									data,
									telem.NewSeriesV[int64](5),
								), nil); err == nil {
									_, _, err = o.Commit(ctx, nil)
								}
								return xerrors.Join(err, o.Close(ctx))
							}()
						}()
						// A commit that waits for the close never finishes, so the spec
						// fails at its timeout.
						select {
						case <-finished:
						case <-changeCtx.Done():
						}
					},
				)
				By("Closing the last holder, which stores the handed samples")
				Expect(v.Close(context.WithValue(ctx, closeCaller{}, "close"))).
					To(Succeed())
				disconnect()
				Expect(clock.Close(ctx)).To(Succeed())
				Expect(fired.Load()).To(BeTrue())
				Expect(caller).To(Equal("close"))
				Expect(finished).To(
					BeClosed(),
					"the commit in the history handler waited for the close of the "+
						"last holder",
				)
				Expect(otherErr).ToNot(HaveOccurred())
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
				values := make([]int64, 0, 6)
				for _, s := range fr.Get(data).Series {
					values = append(values, s.Unmarshal[int64]()...)
				}
				Expect(values).To(Equal([]int64{1, 2, 3, 5, 8, 9}))
			}, SpecTimeout(time.Minute))
		})
	}
})

var _ = DescribeTable("Check: the history change of the samples that a close stores",
	func(ctx SpecContext, opts ...cesium.Option) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), opts...)
		index, data := GenerateChannelKey(), GenerateChannelKey()
		createWithIndex(ctx, db, index, data, telem.Int64T)
		open := func(start telem.TimeStamp, keys ...cesium.ChannelKey) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    index,
				Start:    start,
			}))
		}
		later := []cesium.ChannelKey{index, data}
		lw := open(30*telem.SecondTS, later...)
		MustSucceed2(lw.Write(ctx, telem.MultiFrame(later, []telem.Series{
			telem.NewSeriesSecondsTSV(30, 31),
			telem.NewSeriesV[int64](8, 9),
		}), nil))
		MustSucceed2(lw.Commit(ctx, nil))
		Expect(lw.Close(ctx)).To(Succeed())
		clock := open(10*telem.SecondTS, index)
		stamp := func(seconds ...telem.TimeStamp) {
			GinkgoHelper()
			MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
				index,
				telem.NewSeriesSecondsTSV(seconds...),
			), nil))
			MustSucceed2(clock.Commit(ctx, nil))
			Expect(clock.Sync(ctx)).To(Succeed())
		}
		stamp(10)
		w := open(10*telem.SecondTS, data)
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(
			data,
			telem.NewSeriesV[int64](1, 2, 3),
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		stamp(11, 12)
		var (
			keys    []cesium.ChannelKey
			callers []any
		)
		DeferCleanup(db.OnHistoryChange(
			func(changeCtx context.Context, c cesium.HistoryChange) {
				keys = append(keys, c.Key)
				callers = append(callers, changeCtx.Value(closeCaller{}))
			},
		))
		Expect(w.Close(context.WithValue(ctx, closeCaller{}, "close"))).To(Succeed())
		Expect(keys).To(Equal([]cesium.ChannelKey{data}))
		Expect(callers).To(Equal([]any{"close"}))
		Expect(clock.Close(ctx)).To(Succeed())
	},
	Entry("should arrive on the ctx of the close on the old layout"),
	Entry(
		"should arrive on the ctx of the close on the pointer log layout",
		cesium.WithPointerLog(),
	),
)

// closeCaller is the ctx key that marks the ctx of the close under test.
type closeCaller struct{}
