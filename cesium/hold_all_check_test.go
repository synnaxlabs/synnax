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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Hold-all checks", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				fsys      xfs.FS
				db        *cesium.DB
				stop      func()
				idx, a, b cesium.ChannelKey
				all, data []cesium.ChannelKey
			)
			BeforeEach(func() {
				DeferCleanup(func() { fsys, db, stop = nil, nil, nil })
			})
			skipAll := func(cesium.ChannelKey) bool { return true }
			skipOf := func(keys ...cesium.ChannelKey) func(cesium.ChannelKey) bool {
				return set.New(keys...).Contains
			}
			sec := func(v int64) telem.TimeStamp {
				return telem.TimeStamp(v) * telem.SecondTS
			}
			span := func(first, last int64) telem.TimeRange {
				return sec(first).Range(sec(last) + 1)
			}
			BeforeEach(func(ctx SpecContext) {
				fsys = openFS()
				db = openDBOnFS(ctx, fsys)
				DeferCleanup(
					func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) },
				)
				stop = StartRun(db.Run)
				idx = GenerateChannelKey()
				a, b = GenerateChannelKey(), GenerateChannelKey()
				all = []cesium.ChannelKey{idx, a, b}
				data = []cesium.ChannelKey{a, b}
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
					cesium.Channel{Key: a, Index: idx, DataType: telem.Int64T},
					cesium.Channel{Key: b, Index: idx, DataType: telem.Int64T},
				)).To(Succeed())
			})
			open := func(
				ctx context.Context,
				start int64,
				keys ...cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				return MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    sec(start),
				}))
			}
			// write writes the stamps to the clock and the same values, in seconds, to
			// each data channel, and returns whether skip skipped a series.
			write := func(
				ctx context.Context,
				w *cesium.Writer,
				keys []cesium.ChannelKey,
				skip func(cesium.ChannelKey) bool,
				stamps ...int64,
			) bool {
				GinkgoHelper()
				series := make([]telem.Series, 0, len(keys))
				for _, key := range keys {
					if key != idx {
						series = append(series, telem.NewSeriesV(stamps...))
						continue
					}
					ts := make([]telem.TimeStamp, 0, len(stamps))
					for _, s := range stamps {
						ts = append(ts, telem.TimeStamp(s))
					}
					series = append(series, telem.NewSeriesSecondsTSV(ts...))
				}
				_, skipped := MustSucceed2(
					w.Write(ctx, telem.MultiFrame(keys, series), skip),
				)
				if skip == nil {
					Expect(skipped).To(BeFalse())
				}
				return skipped
			}
			commit := func(
				ctx context.Context,
				w *cesium.Writer,
				skip func(cesium.ChannelKey) bool,
			) telem.TimeStamp {
				GinkgoHelper()
				end, skipped := MustSucceed2(w.Commit(ctx, skip))
				Expect(skipped).To(BeFalse())
				return end
			}
			refused := func(
				ctx context.Context,
				w *cesium.Writer,
				skip func(cesium.ChannelKey) bool,
			) {
				GinkgoHelper()
				end, skipped := MustSucceed2(w.Commit(ctx, skip))
				Expect(skipped).To(BeTrue())
				Expect(end).To(BeZero())
			}
			// stamps commits the clock stamps 10 s to 15 s with a writer of the clock
			// alone.
			stamps := func(ctx context.Context) {
				GinkgoHelper()
				w := open(ctx, 10, idx)
				write(ctx, w, []cesium.ChannelKey{idx}, nil, 10, 11, 12, 13, 14, 15)
				Expect(commit(ctx, w, nil)).To(Equal(sec(15) + 1))
				Expect(w.Close(ctx)).To(Succeed())
			}
			seconds := func(key cesium.ChannelKey, s telem.Series) []int64 {
				if key != idx {
					return s.Unmarshal[int64]()
				}
				ts := s.Unmarshal[telem.TimeStamp]()
				out := make([]int64, 0, len(ts))
				for _, t := range ts {
					out = append(out, int64(t/telem.SecondTS))
				}
				return out
			}
			read := func(
				ctx context.Context,
				key cesium.ChannelKey,
				tr telem.TimeRange,
			) []int64 {
				GinkgoHelper()
				series := MustSucceed(db.Read(ctx, tr, key)).Get(key)
				out := make([]int64, 0, series.Len())
				for _, s := range series.Series {
					out = append(out, seconds(key, s)...)
				}
				return out
			}
			// expectStored expects key to hold want, each value at its own stamp, and
			// each stored series to end at the stamp of its own last sample.
			expectStored := func(
				ctx context.Context,
				key cesium.ChannelKey,
				want ...int64,
			) {
				GinkgoHelper()
				var got []int64
				for _, s := range MustSucceed(
					db.Read(ctx, telem.TimeRangeMax, key),
				).Get(key).Series {
					values := seconds(key, s)
					got = append(got, values...)
					if len(values) > 0 {
						Expect(s.TimeRange).To(Equal(
							span(values[0], values[len(values)-1]),
						), "the range of a series of channel %d", key)
					}
				}
				Expect(got).To(Equal(want), "channel %d", key)
				for _, v := range want {
					var at []int64
					for _, w := range want {
						if w == v {
							at = append(at, w)
						}
					}
					Expect(read(ctx, key, span(v, v))).
						To(Equal(at), "channel %d at %d s", key, v)
				}
			}
			// settle closes the writers, expects the channels to hold want, and expects
			// the same after the DB closes and opens again.
			settle := func(
				ctx SpecContext,
				want map[cesium.ChannelKey][]int64,
				writers ...*cesium.Writer,
			) {
				GinkgoHelper()
				for _, w := range writers {
					Expect(w.Close(ctx)).To(Succeed())
				}
				for key, values := range want {
					expectStored(ctx, key, values...)
				}
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				db = openDBOnFS(ctx, fsys)
				stop = StartRun(db.Run)
				for key, values := range want {
					expectStored(ctx, key, values...)
				}
			}

			It("Should store each write once after a handoff around a write that "+
				"lands nowhere", func(ctx SpecContext) {
				first := open(ctx, 10, all...)
				second := open(ctx, 12, all...)
				write(ctx, first, all, nil, 10, 11)
				Expect(write(ctx, first, all, skipAll, 12)).To(BeTrue())
				write(ctx, second, all, nil, 12, 13)
				Expect(commit(ctx, second, nil)).To(Equal(sec(13) + 1))
				Expect(commit(ctx, first, nil)).To(Equal(sec(10)))
				Expect(commit(ctx, first, nil)).To(Equal(sec(10)))
				write(ctx, first, all, nil, 14)
				Expect(commit(ctx, first, nil)).To(Equal(sec(14) + 1))
				stored := []int64{10, 11, 12, 13, 14}
				settle(ctx, map[cesium.ChannelKey][]int64{
					idx: stored, a: stored, b: stored,
				}, first, second)
			})

			It("Should commit each channel through its own last stamp at once after a "+
				"partial write", func(ctx SpecContext) {
				w := open(ctx, 10, all...)
				write(ctx, w, all, nil, 10, 11)
				Expect(write(ctx, w, all, skipAll, 12)).To(BeTrue())
				Expect(write(ctx, w, all, skipOf(b), 13)).To(BeTrue())
				Expect(commit(ctx, w, nil)).To(Equal(sec(13) + 1))
				expectStored(ctx, idx, 10, 11, 13)
				expectStored(ctx, a, 10, 11, 13)
				expectStored(ctx, b, 10, 11)
				Expect(commit(ctx, w, nil)).To(Equal(sec(13) + 1))
				write(ctx, w, all, nil, 14)
				Expect(commit(ctx, w, nil)).To(Equal(sec(14) + 1))
				settle(ctx, map[cesium.ChannelKey][]int64{
					idx: {10, 11, 13, 14},
					a:   {10, 11, 13, 14},
					b:   {10, 11, 14},
				}, w)
			})

			It("Should store a channel that a commit skipped after a write that "+
				"lands nowhere", func(ctx SpecContext) {
				w := open(ctx, 10, all...)
				write(ctx, w, all, nil, 10, 11)
				refused(ctx, w, skipOf(a))
				Expect(write(ctx, w, all, skipAll, 12)).To(BeTrue())
				Expect(commit(ctx, w, nil)).To(Equal(sec(10)))
				Expect(commit(ctx, w, nil)).To(Equal(sec(11) + 1))
				write(ctx, w, all, nil, 13)
				Expect(commit(ctx, w, nil)).To(Equal(sec(13) + 1))
				stored := []int64{10, 11, 13}
				settle(ctx, map[cesium.ChannelKey][]int64{
					idx: stored, a: stored, b: stored,
				}, w)
			})

			DescribeTable("Should store a write that repeats the last stamp after a "+
				"commit of the samples before it", func(ctx SpecContext, early bool) {
				w := open(ctx, 10, all...)
				write(ctx, w, all, nil, 10)
				if early {
					Expect(commit(ctx, w, nil)).To(Equal(sec(10) + 1))
				}
				Expect(write(ctx, w, all, skipOf(b), 11)).To(BeTrue())
				write(ctx, w, all, nil, 11)
				Expect(commit(ctx, w, nil)).To(Equal(sec(11) + 1))
				settle(ctx, map[cesium.ChannelKey][]int64{
					idx: {10, 11, 11},
					a:   {10, 11, 11},
					b:   {10, 11},
				}, w)
			},
				Entry("with no earlier commit", false),
				Entry("after a commit of the first write", true),
			)

			It("Should store a write that repeats the last stamp after a write that "+
				"lands nowhere", func(ctx SpecContext) {
				w := open(ctx, 10, all...)
				write(ctx, w, all, nil, 10, 11)
				Expect(write(ctx, w, all, skipAll, 11)).To(BeTrue())
				Expect(commit(ctx, w, nil)).To(Equal(sec(10)))
				Expect(commit(ctx, w, nil)).To(Equal(sec(11) + 1))
				write(ctx, w, all, nil, 11)
				Expect(commit(ctx, w, nil)).To(Equal(sec(11) + 1))
				stored := []int64{10, 11, 11}
				settle(ctx, map[cesium.ChannelKey][]int64{
					idx: stored, a: stored, b: stored,
				}, w)
			})

			It("Should store every channel at the commit after one that skips the "+
				"clock", func(ctx SpecContext) {
				w := open(ctx, 10, all...)
				write(ctx, w, all, nil, 10, 11)
				Expect(write(ctx, w, all, skipAll, 12)).To(BeTrue())
				Expect(commit(ctx, w, nil)).To(Equal(sec(10)))
				refused(ctx, w, skipOf(idx))
				expectStored(ctx, a)
				Expect(commit(ctx, w, nil)).To(Equal(sec(11) + 1))
				stored := []int64{10, 11}
				settle(ctx, map[cesium.ChannelKey][]int64{
					idx: stored, a: stored, b: stored,
				}, w)
			})

			It("Should store every channel after a write that skips only the clock",
				func(ctx SpecContext) {
					w := open(ctx, 10, all...)
					write(ctx, w, all, nil, 10, 11)
					Expect(write(ctx, w, all, skipOf(idx), 12)).To(BeTrue())
					Expect(commit(ctx, w, nil)).To(Equal(sec(10)))
					Expect(commit(ctx, w, nil)).To(Equal(sec(11) + 1))
					write(ctx, w, all, nil, 13)
					Expect(commit(ctx, w, nil)).To(Equal(sec(13) + 1))
					stored := []int64{10, 11, 13}
					settle(ctx, map[cesium.ChannelKey][]int64{
						idx: stored, a: stored, b: stored,
					}, w)
				})

			It("Should refuse each commit that skips a channel with samples left "+
				"after its own commit", func(ctx SpecContext) {
				w := open(ctx, 10, all...)
				write(ctx, w, all, nil, 10, 11)
				Expect(commit(ctx, w, nil)).To(Equal(sec(11) + 1))
				write(ctx, w, all, nil, 12)
				refused(ctx, w, skipOf(b))
				refused(ctx, w, skipOf(b))
				expectStored(ctx, b, 10, 11)
				Expect(commit(ctx, w, nil)).To(Equal(sec(12) + 1))
				stored := []int64{10, 11, 12}
				settle(ctx, map[cesium.ChannelKey][]int64{
					idx: stored, a: stored, b: stored,
				}, w)
			})

			It("Should store nothing when no commit with control follows a write "+
				"that lands nowhere", func(ctx SpecContext) {
				w := open(ctx, 10, all...)
				write(ctx, w, all, nil, 10, 11)
				Expect(write(ctx, w, all, skipAll, 12)).To(BeTrue())
				Expect(commit(ctx, w, skipAll)).To(Equal(sec(10)))
				refused(ctx, w, skipAll)
				settle(ctx, map[cesium.ChannelKey][]int64{
					idx: nil, a: nil, b: nil,
				}, w)
			})

			It("Should store every write when a clock writer commits around a write "+
				"that lands nowhere", func(ctx SpecContext) {
				w := open(ctx, 10, all...)
				clock := open(ctx, 12, idx)
				write(ctx, w, all, nil, 10, 11)
				Expect(write(ctx, w, all, skipAll, 12)).To(BeTrue())
				write(ctx, clock, []cesium.ChannelKey{idx}, nil, 12, 13)
				Expect(commit(ctx, clock, nil)).To(Equal(sec(13) + 1))
				Expect(commit(ctx, w, nil)).To(Equal(sec(10)))
				Expect(commit(ctx, w, nil)).To(Equal(sec(11) + 1))
				write(ctx, w, all, nil, 14)
				Expect(commit(ctx, w, nil)).To(Equal(sec(14) + 1))
				settle(ctx, map[cesium.ChannelKey][]int64{
					idx: {10, 11, 12, 13, 14},
					a:   {10, 11, 14},
					b:   {10, 11, 14},
				}, w, clock)
			})

			It("Should store each data channel after a write that lands nowhere and "+
				"a skip of one",
				func(ctx SpecContext) {
					stamps(ctx)
					w := open(ctx, 10, data...)
					write(ctx, w, data, nil, 10, 11)
					Expect(write(ctx, w, data, skipAll, 12)).To(BeTrue())
					Expect(commit(ctx, w, nil)).To(Equal(sec(10)))
					refused(ctx, w, skipOf(b))
					Expect(commit(ctx, w, nil)).To(Equal(sec(11) + 1))
					settle(ctx, map[cesium.ChannelKey][]int64{
						a: {10, 11}, b: {10, 11},
					}, w)
				})

			It("Should end a skipped data channel at its own last stamp after a "+
				"write that lands nowhere", func(ctx SpecContext) {
				stamps(ctx)
				w := open(ctx, 10, data...)
				write(ctx, w, data, nil, 10, 11)
				refused(ctx, w, skipOf(b))
				Expect(write(ctx, w, data, skipAll, 12)).To(BeTrue())
				Expect(commit(ctx, w, nil)).To(Equal(sec(10)))
				Expect(commit(ctx, w, nil)).To(Equal(sec(11) + 1))
				settle(ctx, map[cesium.ChannelKey][]int64{
					a: {10, 11}, b: {10, 11},
				}, w)
			})

			It("Should store every channel when the domain ends after a write that "+
				"lands nowhere", func(ctx SpecContext) {
				w := open(ctx, 10, all...)
				write(ctx, w, all, nil, 10, 11)
				Expect(write(ctx, w, all, skipAll, 12)).To(BeTrue())
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
				write(ctx, w, all, nil, 14)
				Expect(commit(ctx, w, nil)).To(Equal(sec(14) + 1))
				stored := []int64{10, 11, 14}
				settle(ctx, map[cesium.ChannelKey][]int64{
					idx: stored, a: stored, b: stored,
				}, w)
			})

			DescribeTable("Should store every landed write of a writer that commits "+
				"as it writes", func(ctx SpecContext, partial bool) {
				w := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels:         all,
					Clock:            idx,
					Start:            sec(10),
					EnableAutoCommit: new(true),
				}))
				write(ctx, w, all, nil, 10, 11)
				want := map[cesium.ChannelKey][]int64{
					idx: {10, 11, 13, 14}, a: {10, 11, 13, 14}, b: {10, 11, 14},
				}
				if partial {
					Expect(write(ctx, w, all, skipOf(b), 12)).To(BeTrue())
					want[idx] = []int64{10, 11, 12, 13, 14}
					want[a] = []int64{10, 11, 12, 13, 14}
				}
				Expect(write(ctx, w, all, skipAll, 12)).To(BeTrue())
				Expect(write(ctx, w, all, skipOf(b), 13)).To(BeTrue())
				write(ctx, w, all, nil, 14)
				settle(ctx, want, w)
			},
				Entry("after a write that lands nowhere", false),
				Entry("after a write that skips one channel", true),
			)

			It("Should end each data channel at its own last stamp at once after a "+
				"write that skips one", func(ctx SpecContext) {
				stamps(ctx)
				w := open(ctx, 10, data...)
				write(ctx, w, data, nil, 10, 11)
				refused(ctx, w, skipOf(a))
				Expect(write(ctx, w, data, skipOf(b), 12)).To(BeTrue())
				Expect(commit(ctx, w, nil)).To(Equal(sec(12) + 1))
				expectStored(ctx, a, 10, 11, 12)
				expectStored(ctx, b, 10, 11)
				Expect(commit(ctx, w, nil)).To(Equal(sec(12) + 1))
				settle(ctx, map[cesium.ChannelKey][]int64{
					a: {10, 11, 12}, b: {10, 11},
				}, w)
			})

			// group opens a writer of the clock and the data channels, or of the data
			// channels alone after a clock writer commits the stamps.
			group := func(ctx context.Context, clock bool) []cesium.ChannelKey {
				GinkgoHelper()
				if clock {
					return all
				}
				stamps(ctx)
				return data
			}
			want := func(clock bool, av, bv []int64) map[cesium.ChannelKey][]int64 {
				out := map[cesium.ChannelKey][]int64{a: av, b: bv}
				if clock {
					out[idx] = av
				}
				return out
			}

			DescribeTable("Should commit a held channel at its own last stamp after "+
				"commits that skip it", func(ctx SpecContext, clock bool) {
				keys := group(ctx, clock)
				w := open(ctx, 10, keys...)
				write(ctx, w, keys, nil, 10, 11)
				Expect(write(ctx, w, keys, skipOf(b), 12)).To(BeTrue())
				refused(ctx, w, skipOf(b))
				expectStored(ctx, a, 10, 11, 12)
				expectStored(ctx, b)
				refused(ctx, w, skipOf(b))
				Expect(commit(ctx, w, nil)).To(Equal(sec(12) + 1))
				expectStored(ctx, b, 10, 11)
				Expect(commit(ctx, w, nil)).To(Equal(sec(12) + 1))
				settle(ctx, want(clock, []int64{10, 11, 12}, []int64{10, 11}), w)
			},
				Entry("with the clock", true),
				Entry("without the clock", false),
			)

			It("Should end a held channel at its own last stamp after an end that "+
				"skips it", func(ctx SpecContext) {
				w := open(ctx, 10, all...)
				write(ctx, w, all, nil, 10, 11)
				Expect(write(ctx, w, all, skipOf(b), 12)).To(BeTrue())
				Expect(w.EndDomain(ctx, skipOf(b))).To(BeTrue())
				expectStored(ctx, b)
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
				expectStored(ctx, a, 10, 11, 12)
				expectStored(ctx, b, 10, 11)
				Expect(commit(ctx, w, nil)).To(Equal(sec(12) + 1))
				settle(ctx, want(true, []int64{10, 11, 12}, []int64{10, 11}), w)
			})

			It("Should leave with no refusal a held data channel that another writer "+
				"stored", func(ctx SpecContext) {
				stamps(ctx)
				w := open(ctx, 10, data...)
				other := open(ctx, 12, b)
				write(ctx, w, data, nil, 10, 11)
				Expect(write(ctx, w, data, skipOf(b), 12)).To(BeTrue())
				write(ctx, other, []cesium.ChannelKey{b}, nil, 12)
				Expect(commit(ctx, other, nil)).To(Equal(sec(12) + 1))
				expectStored(ctx, b, 10, 11, 12)
				Expect(commit(ctx, w, skipOf(b))).To(Equal(sec(12) + 1))
				expectStored(ctx, a, 10, 11, 12)
				settle(ctx, want(false, []int64{10, 11, 12}, []int64{10, 11, 12}),
					w, other)
			})

			It("Should store a held channel only at clock stamps after a write that "+
				"skips the clock", func(ctx SpecContext) {
				w := open(ctx, 10, all...)
				write(ctx, w, all, nil, 10, 11)
				Expect(write(ctx, w, all, skipOf(idx), 12)).To(BeTrue())
				Expect(write(ctx, w, all, skipOf(b), 13)).To(BeTrue())
				commit(ctx, w, nil)
				commit(ctx, w, nil)
				settle(ctx, map[cesium.ChannelKey][]int64{
					idx: {10, 11, 13}, a: {10, 11, 13}, b: {10, 11},
				}, w)
			})
		})
	}
})
