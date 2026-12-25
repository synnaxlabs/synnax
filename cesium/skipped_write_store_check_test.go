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
	"github.com/synnaxlabs/cesium/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a later commit after a write that skipped a channel", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			DescribeTable(
				"Should store the samples of the channel up to its own last stamp, and "+
					"store its later samples when the writer has control again",
				func(ctx SpecContext, again bool, clock, data []int64) {
					db := mustOpenDBOnFS(ctx, openFS())
					idx, ch := GenerateChannelKey(), GenerateChannelKey()
					keys := []cesium.ChannelKey{idx, ch}
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: keys,
						Clock:    idx,
						Start:    10 * telem.SecondTS,
						Types: testutil.Types(
							testutil.Channel{
								Key:      idx,
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							testutil.Channel{
								Key:      ch,
								Index:    idx,
								DataType: telem.Int64T,
							},
						),
					}))
					at := func(s int64) cesium.Frame {
						return telem.MultiFrame(keys, []telem.Series{
							telem.NewSeriesSecondsTSV(telem.TimeStamp(s)),
							telem.NewSeriesV(s),
						})
					}
					MustSucceed2(w.Write(ctx, at(10), nil))
					MustSucceed2(w.Commit(ctx, nil))
					MustSucceed2(w.Write(ctx, at(11), nil))
					By("Writing after another writer took control of the data channel")
					_, skipped := MustSucceed2(w.Write(
						ctx,
						at(12),
						func(k cesium.ChannelKey) bool { return k == ch },
					))
					By("Committing twice with control of both channels")
					_, first := MustSucceed2(w.Commit(ctx, nil))
					_, second := MustSucceed2(w.Commit(ctx, nil))
					if again {
						By("Writing and committing again with control of both channels")
						MustSucceed2(w.Write(ctx, at(13), nil))
						MustSucceed2(w.Commit(ctx, nil))
					}
					Expect(w.Close(ctx)).To(Succeed())
					Expect(skipped).To(BeTrue())
					Expect(first).To(BeFalse())
					Expect(second).To(BeFalse())
					stored := func(key cesium.ChannelKey, want []int64) {
						GinkgoHelper()
						series := MustSucceed(
							db.Read(ctx, telem.TimeRangeMax, key),
						).Get(key).Series
						Expect(series).ToNot(BeEmpty())
						got := make([]int64, 0, len(want))
						for _, s := range series {
							if key == idx {
								for _, ts := range s.Unmarshal[telem.TimeStamp]() {
									got = append(got, int64(ts/telem.SecondTS))
								}
								continue
							}
							got = append(got, s.Unmarshal[int64]()...)
						}
						Expect(got).To(Equal(want))
						Expect(series[0].TimeRange.Start).To(Equal(10 * telem.SecondTS))
						Expect(series[len(series)-1].TimeRange.End).To(Equal(
							telem.TimeStamp(want[len(want)-1])*telem.SecondTS + 1,
						))
					}
					stored(idx, clock)
					stored(ch, data)
				},
				Entry(
					"when the writer closes after the commits",
					false,
					[]int64{10, 11, 12},
					[]int64{10, 11},
				),
				Entry(
					"when the writer writes again with control of both channels",
					true,
					[]int64{10, 11, 12, 13},
					[]int64{10, 11, 13},
				),
			)
		})
	}
})

var _ = Describe("Check: a later commit after a commit and a write that skipped a "+
	"channel", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db               *cesium.DB
				w                *cesium.Writer
				idx, held, other cesium.ChannelKey
			)
			BeforeEach(func() {
				DeferCleanup(func() { db, w = nil, nil })
			})
			BeforeEach(func(ctx SpecContext) {
				db = mustOpenDBOnFS(ctx, openFS())
				idx = GenerateChannelKey()
				held, other = GenerateChannelKey(), GenerateChannelKey()
				w = MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idx, held, other},
					Clock:    idx,
					Start:    10 * telem.SecondTS,
					Types: testutil.Types(
						testutil.Channel{
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						testutil.Channel{Key: held, Index: idx, DataType: telem.Int64T},
						testutil.Channel{
							Key:      other,
							Index:    idx,
							DataType: telem.Int64T,
						},
					),
				}))
			})
			// write writes values to both data channels, at one stamp a second from
			// the second first, and skips the channels in skipped.
			write := func(
				ctx SpecContext,
				first int64,
				skipped []cesium.ChannelKey,
				values ...int64,
			) bool {
				GinkgoHelper()
				stamps := make([]telem.TimeStamp, len(values))
				for i := range values {
					stamps[i] = telem.TimeStamp(first + int64(i))
				}
				_, out := MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{idx, held, other},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(stamps...),
						telem.NewSeriesV(values...),
						telem.NewSeriesV(values...),
					},
				), skipping(skipped...)))
				return out
			}
			stored := func(
				ctx SpecContext,
				key cesium.ChannelKey,
				values []int64,
				end telem.TimeStamp,
			) {
				GinkgoHelper()
				ms := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
				got := make([]int64, 0, len(values))
				for _, s := range ms.Series {
					got = append(got, s.Unmarshal[int64]()...)
				}
				Expect(got).To(Equal(values))
				Expect(ms.Series[0].TimeRange.Start).To(Equal(10 * telem.SecondTS))
				Expect(ms.Series[len(ms.Series)-1].TimeRange.End).To(Equal(end))
			}

			It("Should store the samples that a skipped commit left through their own "+
				"last stamp, when a later write skips the channel", func(
				ctx SpecContext,
			) {
				write(ctx, 10, nil, 1, 2)
				_, first := MustSucceed2(w.Commit(ctx, skipping(other)))
				written := write(ctx, 12, []cesium.ChannelKey{other}, 3, 4)
				MustSucceed2(w.Commit(ctx, nil))
				MustSucceed2(w.Commit(ctx, nil))
				stored(ctx, held, []int64{1, 2, 3, 4}, 13*telem.SecondTS+1)
				stored(ctx, other, []int64{1, 2}, 11*telem.SecondTS+1)
				Expect(first).To(BeTrue())
				Expect(written).To(BeTrue())
			})
		})
	}
})
