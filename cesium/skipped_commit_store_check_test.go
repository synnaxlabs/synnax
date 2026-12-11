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
			// the second first.
			write := func(ctx SpecContext, first int64, values ...int64) {
				GinkgoHelper()
				stamps := make([]telem.TimeStamp, len(values))
				for i := range values {
					stamps[i] = telem.TimeStamp(first + int64(i))
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{idx, held, other},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(stamps...),
						telem.NewSeriesV(values...),
						telem.NewSeriesV(values...),
					},
				), nil))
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
				write(ctx, 10, 1, 2)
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
				write(ctx, 10, 1, 2, 3, 4)
				_, first := MustSucceed2(w.Commit(ctx, skip(other)))
				MustSucceed2(w.Commit(ctx, skip(held)))
				end, last := MustSucceed2(w.Commit(ctx, nil))
				stored(ctx, held, []int64{1, 2, 3, 4}, 13*telem.SecondTS+1)
				stored(ctx, other, []int64{1, 2, 3, 4}, 13*telem.SecondTS+1)
				Expect(first).To(BeTrue())
				Expect(last).To(BeFalse())
				Expect(end).To(Equal(13*telem.SecondTS + 1))
			})
		})
	}
})

var _ = Describe("Check: a commit of a writer after another writer stored its "+
	"samples", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db         *cesium.DB
				i, a, b, c cesium.ChannelKey
			)
			BeforeEach(func(ctx SpecContext) {
				db = mustOpenDBOnFS(ctx, openFS())
				i, a = GenerateChannelKey(), GenerateChannelKey()
				b, c = GenerateChannelKey(), GenerateChannelKey()
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{Key: i, IsIndex: true, DataType: telem.TimestampT},
					cesium.Channel{Key: a, Index: i, DataType: telem.Int64T},
					cesium.Channel{Key: b, Index: i, DataType: telem.Int64T},
					cesium.Channel{Key: c, Index: i, DataType: telem.Int64T},
				)).To(Succeed())
			})
			skipOf := func(keys ...cesium.ChannelKey) func(cesium.ChannelKey) bool {
				if len(keys) == 0 {
					return nil
				}
				return set.New(keys...).Contains
			}
			open := func(
				ctx SpecContext,
				start telem.TimeStamp,
				keys ...cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				return MustOpen(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    i,
					Start:    start * telem.SecondTS,
				}))
			}
			// write writes the values val, val+1, ... at one stamp a second from the
			// second sec to the index and to each data channel of keys, and skips the
			// channels of skipped. It returns whether the write skipped a series.
			write := func(
				ctx SpecContext,
				w *cesium.Writer,
				keys []cesium.ChannelKey,
				sec int64,
				values []int64,
				skipped ...cesium.ChannelKey,
			) bool {
				GinkgoHelper()
				stamps := make([]telem.TimeStamp, len(values))
				for j := range values {
					stamps[j] = telem.TimeStamp(sec + int64(j))
				}
				series := make([]telem.Series, 0, len(keys))
				series = append(series, telem.NewSeriesSecondsTSV(stamps...))
				for range keys[1:] {
					series = append(series, telem.NewSeriesV(values...))
				}
				_, s := MustSucceed2(
					w.Write(ctx, telem.MultiFrame(keys, series), skipOf(skipped...)),
				)
				return s
			}
			type result struct {
				end     telem.TimeStamp
				skipped bool
			}
			commit := func(
				ctx SpecContext,
				w *cesium.Writer,
				skipped ...cesium.ChannelKey,
			) result {
				GinkgoHelper()
				end, s := MustSucceed2(w.Commit(ctx, skipOf(skipped...)))
				return result{end: end, skipped: s}
			}
			// stored returns the samples of the data channel key, and their time range.
			stored := func(
				ctx SpecContext,
				key cesium.ChannelKey,
			) ([]int64, telem.TimeRange) {
				GinkgoHelper()
				ms := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
				out := make([]int64, 0, ms.Len())
				for _, s := range ms.Series {
					out = append(out, s.Unmarshal[int64]()...)
				}
				return out, ms.TimeRange()
			}

			It("Should report no skip, and return the end of its last commit, when "+
				"another writer stored the samples that its skipped commit held",
				func(ctx SpecContext) {
					keys := []cesium.ChannelKey{i, a}
					w := open(ctx, 10, keys...)
					write(ctx, w, keys, 10, []int64{1, 2})
					first := commit(ctx, w, a)
					other := open(ctx, 12, keys...)
					write(ctx, other, keys, 12, []int64{3})
					taken := commit(ctx, other)
					values, _ := stored(ctx, a)
					later := commit(ctx, w, a)
					Expect(first.skipped).To(BeTrue())
					Expect(taken).To(Equal(result{end: 12*telem.SecondTS + 1}))
					Expect(values).To(Equal([]int64{1, 2, 3}))
					Expect(later).To(Equal(result{end: 10 * telem.SecondTS}))
				},
			)

			It(
				"Should report no skip, and return the end of its samples, when another "+
					"writer stored them before its first commit",
				func(ctx SpecContext) {
					keys := []cesium.ChannelKey{i, a, b, c}
					w := open(ctx, 10, keys...)
					write(ctx, w, keys, 10, []int64{1, 2})
					other := open(ctx, 12, keys...)
					write(ctx, other, keys, 12, []int64{3, 4})
					taken := commit(ctx, other)
					got := commit(ctx, w, a)
					Expect(taken).To(Equal(result{end: 13*telem.SecondTS + 1}))
					Expect(got).To(Equal(result{end: 11*telem.SecondTS + 1}))
				},
			)

			It("Should report no skip for a channel that has no samples of the writer "+
				"to commit, after another writer stored its held samples and the "+
				"writer wrote without it", func(ctx SpecContext) {
				keys := []cesium.ChannelKey{i, a, b, c}
				w := open(ctx, 10, keys...)
				write(ctx, w, keys, 10, []int64{1, 2})
				first := commit(ctx, w, a)
				other := open(ctx, 12, keys...)
				write(ctx, other, keys, 12, []int64{3, 4})
				taken := commit(ctx, other)
				skippedWrite := write(ctx, w, keys, 14, []int64{5, 6}, a)
				next := commit(ctx, w, a)
				last := commit(ctx, w, a)
				valuesA, rangeA := stored(ctx, a)
				valuesB, rangeB := stored(ctx, b)
				valuesC, rangeC := stored(ctx, c)
				Expect(first.skipped).To(BeTrue())
				Expect(taken).To(Equal(result{end: 13*telem.SecondTS + 1}))
				Expect(skippedWrite).To(BeTrue())
				Expect(next.skipped).To(BeFalse())
				Expect(last).To(Equal(result{end: 15*telem.SecondTS + 1}))
				Expect(valuesA).To(Equal([]int64{1, 2, 3, 4}))
				Expect(
					rangeA,
				).To(Equal((10 * telem.SecondTS).Range(13*telem.SecondTS + 1)))
				Expect(valuesB).To(Equal([]int64{1, 2, 3, 4, 5, 6}))
				Expect(
					rangeB,
				).To(Equal((10 * telem.SecondTS).Range(15*telem.SecondTS + 1)))
				Expect(valuesC).To(Equal(valuesB))
				Expect(rangeC).To(Equal(rangeB))
			})
		})
	}
})
