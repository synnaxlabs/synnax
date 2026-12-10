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
	"github.com/synnaxlabs/x/set"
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

var _ = Describe("Check: a commit of a writer of the clock after a commit that "+
	"skipped a channel", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db               *cesium.DB
				w                *cesium.Writer
				idx, held, other cesium.ChannelKey
			)
			BeforeEach(func(ctx SpecContext) {
				db = mustOpenDBOnFS(ctx, openFS())
				idx = GenerateChannelKey()
				held, other = GenerateChannelKey(), GenerateChannelKey()
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
					cesium.Channel{Key: held, Index: idx, DataType: telem.Int64T},
					cesium.Channel{Key: other, Index: idx, DataType: telem.Int64T},
				)).To(Succeed())
				w = MustOpen(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idx, held, other},
					Clock:    idx,
					Start:    10 * telem.SecondTS,
				}))
			})
			skip := func(keys ...cesium.ChannelKey) func(cesium.ChannelKey) bool {
				if len(keys) == 0 {
					return nil
				}
				return set.New(keys...).Contains
			}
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
				), skip(skipped...)))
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
				Expect(ms.TimeRange()).To(Equal((10 * telem.SecondTS).Range(end)))
			}

			It("Should report no skip, and return the end of the last commit, when "+
				"the skipped channel has no samples to commit", func(ctx SpecContext) {
				write(ctx, 10, nil, 1, 2)
				_, first := MustSucceed2(w.Commit(ctx, skip(held)))
				type result struct {
					end     telem.TimeStamp
					skipped bool
				}
				later := make([]result, 3)
				for i := range later {
					later[i].end, later[i].skipped = MustSucceed2(
						w.Commit(ctx, skip(other)),
					)
				}
				stored(ctx, held, []int64{1, 2}, 11*telem.SecondTS+1)
				stored(ctx, other, []int64{1, 2}, 11*telem.SecondTS+1)
				Expect(first).To(BeTrue())
				Expect(later).To(HaveEach(result{end: 11*telem.SecondTS + 1}))
			})

			It("Should return the end of the samples that it stored, when skipped "+
				"commits left them", func(ctx SpecContext) {
				write(ctx, 10, nil, 1, 2, 3, 4)
				_, first := MustSucceed2(w.Commit(ctx, skip(other)))
				MustSucceed2(w.Commit(ctx, skip(held)))
				end, last := MustSucceed2(w.Commit(ctx, nil))
				stored(ctx, held, []int64{1, 2, 3, 4}, 13*telem.SecondTS+1)
				stored(ctx, other, []int64{1, 2, 3, 4}, 13*telem.SecondTS+1)
				Expect(first).To(BeTrue())
				Expect(last).To(BeFalse())
				Expect(end).To(Equal(13*telem.SecondTS + 1))
			})

			It("Should store the samples that a skipped commit left through their own "+
				"last stamp, when a later write skips the channel", func(
				ctx SpecContext,
			) {
				write(ctx, 10, nil, 1, 2)
				_, first := MustSucceed2(w.Commit(ctx, skip(other)))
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
