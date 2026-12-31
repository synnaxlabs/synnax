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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer groups", func() {
	var (
		db          *cesium.DB
		index, data cesium.ChannelKey
		dataTypes   map[cesium.ChannelKey]telem.DataType
	)
	BeforeEach(func() {
		DeferCleanup(func() { db = nil })
	})
	open := func(ctx SpecContext, opts ...cesium.Option) {
		GinkgoHelper()
		db = mustOpenDBOnFS(ctx, fs.NewMem(), append(
			[]cesium.Option{cesium.WithClockKeys((&clockLease{}).take)},
			opts...,
		)...)
		index, data = GenerateChannelKey(), GenerateChannelKey()
		db.SetRecordedClocks([]cesium.ChannelKey{index})
		dataTypes = testutil.Types(withIndex(index, data, telem.Int64T)...)
	}
	BeforeEach(func(ctx SpecContext) {
		DeferCleanup(func() { db = nil })
		open(ctx)
	})
	group := func(keys ...cesium.ChannelKey) cesium.WriterConfig {
		return cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: keys}},
			Types:  dataTypes,
			Start:  10 * telem.SecondTS,
		}
	}
	// onIndex configures a writer of keys on index.
	onIndex := func(keys ...cesium.ChannelKey) cesium.WriterConfig {
		return cesium.WriterConfig{
			Clock:    index,
			Channels: keys,
			Types:    dataTypes,
			Start:    10 * telem.SecondTS,
		}
	}
	read := func(ctx SpecContext, key cesium.ChannelKey) telem.Series {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series
		Expect(series).ToNot(BeEmpty())
		merged := series[0].DeepCopy()
		for _, s := range series[1:] {
			merged.Data = append(merged.Data, s.Data...)
		}
		return merged
	}

	It("Should write the keys of a group on the clock that it picks", func(
		ctx SpecContext,
	) {
		cfg := group(data, data)
		other := cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{index}}},
		}
		w := MustSucceed(db.OpenWriter(ctx, other, cfg))
		clock := w.Clocks()[0]
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{data, clock},
			[]telem.Series{
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesSecondsTSV(10, 11),
			},
		))
		end, _ := MustSucceed2(w.Commit(ctx, nil))
		Expect(end).To(Equal(11*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(read(ctx, clock).Data).To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
		Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
		Expect(cfg).To(Equal(group(data, data)))
	})

	DescribeTable(
		"Should name the channel of a group whose stored data a commit overlaps",
		func(ctx SpecContext, first bool, start telem.TimeStamp, continues bool) {
			stored := MustSucceed(db.OpenWriter(ctx, group(data)))
			mustWrite(ctx, stored, telem.MultiFrame(
				[]cesium.ChannelKey{stored.Clocks()[0], data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 12),
					telem.NewSeriesV[int64](1, 2),
				},
			))
			mustCommit(ctx, stored)
			Expect(stored.Close(ctx)).To(Succeed())
			other := GenerateChannelKey()
			dataTypes[other] = telem.Int64T
			keys := []cesium.ChannelKey{other, data}
			if first {
				slices.Reverse(keys)
			}
			cfg := group(keys...)
			cfg.Start = start
			w := MustSucceed(db.OpenWriter(ctx, cfg))
			Expect(slices.Equal(w.Clocks(), stored.Clocks())).To(Equal(continues))
			mustWrite(ctx, w, telem.MultiFrame(
				append([]cesium.ChannelKey{w.Clocks()[0]}, keys...),
				[]telem.Series{
					telem.NewSeriesSecondsTSV(9, 11),
					telem.NewSeriesV[int64](3, 4),
					telem.NewSeriesV[int64](5, 6),
				},
			))
			refused := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(HavePrefix("channel <%d>: commit from ", data)),
				MatchError(ContainSubstring("overlaps its stored data")),
			)
			Expect(w.Commit(ctx, nil)).Error().To(refused)
			Expect(w.Close(ctx)).To(refused)
			Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
		},
		Entry("as the first channel, on a new clock", true, 5*telem.SecondTS, false),
		Entry("as the last channel, on a new clock", false, 5*telem.SecondTS, false),
		Entry(
			"as the first channel, on the clock of the data",
			true,
			20*telem.SecondTS,
			true,
		),
		Entry(
			"as the last channel, on the clock of the data",
			false,
			20*telem.SecondTS,
			true,
		),
	)

	DescribeTable("Should say that a commit overlaps stored times when a delete took "+
		"the data there and left the times", func(ctx SpecContext, skips bool) {
		other := GenerateChannelKey()
		dataTypes[other] = telem.Int64T
		keys := []cesium.ChannelKey{data}
		if skips {
			keys = []cesium.ChannelKey{other, data}
		}
		// fill returns a frame on the clock of w with values for each of keys.
		fill := func(w *cesium.Writer, times, values telem.Series) cesium.Frame {
			series := append(
				[]telem.Series{times},
				slices.Repeat([]telem.Series{values}, len(keys))...,
			)
			return telem.MultiFrame(
				append([]cesium.ChannelKey{w.Clocks()[0]}, keys...),
				series,
			)
		}
		stored := MustSucceed(db.OpenWriter(ctx, group(keys...)))
		mustWrite(ctx, stored, fill(
			stored,
			telem.NewSeriesSecondsTSV(10, 12, 20),
			telem.NewSeriesV[int64](1, 2, 3),
		))
		mustCommit(ctx, stored)
		Expect(stored.Close(ctx)).To(Succeed())
		Expect(db.DeleteTimeRange(
			ctx, keys, nil, (9 * telem.SecondTS).Range(13*telem.SecondTS),
		)).To(Succeed())
		cfg := group(keys...)
		cfg.Start = 30 * telem.SecondTS
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		Expect(w.Clocks()).To(Equal(stored.Clocks()))
		mustWrite(ctx, w, fill(
			w, telem.NewSeriesSecondsTSV(11), telem.NewSeriesV[int64](4),
		))
		refused := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(HavePrefix("channel <%d>: commit from ", data)),
			MatchError(ContainSubstring("overlaps its stored times")),
		)
		Expect(w.Commit(ctx, skipping(other))).Error().To(refused)
		Expect(w.Close(ctx)).To(refused)
		Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](3).Data))
	},
		Entry("of a writer of one channel", false),
		Entry("of a writer of two channels whose commit skips the first", true),
	)

	It("Should store the other channels of a frame that excludes the series of a "+
		"channel that another writer holds, and leave that channel to its holder", func(
		ctx SpecContext,
	) {
		other := GenerateChannelKey()
		dataTypes[other] = telem.Int64T
		holder := MustSucceed(db.OpenWriter(ctx, group(data)))
		hold := func(second telem.TimeStamp, v int64) {
			GinkgoHelper()
			mustWrite(ctx, holder, telem.MultiFrame(
				[]cesium.ChannelKey{holder.Clocks()[0], data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(second),
					telem.NewSeriesV(v),
				},
			))
			mustCommit(ctx, holder)
		}
		hold(10, 1)
		cfg := group(data, other)
		cfg.Inheriting, cfg.Groups[0].Adaptive = true, true
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{w.Clocks()[0], data, other},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(11),
				telem.NewSeriesV[int64](7),
				telem.NewSeriesV[int64](8),
			},
		).ExcludeKeys([]cesium.ChannelKey{data}))
		mustCommit(ctx, w)
		hold(12, 2)
		Expect(w.Close(ctx)).To(Succeed())
		Expect(holder.Close(ctx)).To(Succeed())
		Expect(read(ctx, other).Data).To(Equal(telem.NewSeriesV[int64](8).Data))
		Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
	})

	It("Should use the stored stamps of an index that is not in the keys", func(
		ctx SpecContext,
	) {
		clock := MustSucceed(db.OpenWriter(ctx, onIndex(index)))
		mustWrite(ctx, clock, telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10)))
		MustSucceed2(clock.Commit(ctx, nil))
		syncs := 0
		cfg := onIndex(data)
		cfg.SyncClock = func(ctx context.Context) error {
			syncs++
			return clock.Sync(ctx)
		}
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		mustWrite(ctx, w, telem.UnaryFrame(data, telem.NewSeriesV[int64](1)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(syncs).To(Equal(1))
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		Expect(read(ctx, index).Data).To(Equal(telem.NewSeriesSecondsTSV(10).Data))
		Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1).Data))
	})

	It(
		"Should refuse a writer with neither its clock in the channels nor a start",
		func(
			ctx SpecContext,
		) {
			cfg := onIndex(data)
			cfg.Start = 0
			Expect(db.OpenWriter(ctx, cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("index not written")),
			))
		},
	)

	DescribeTable("Should refuse an invalid group",
		func(
			ctx SpecContext,
			change func(cfg *cesium.WriterConfig),
			message string,
		) {
			cfg := group(data)
			change(&cfg)
			Expect(db.OpenWriter(ctx, cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(message),
			))
		},
		Entry("beside a clock",
			func(cfg *cesium.WriterConfig) { cfg.Clock = index },
			"groups: cannot set clock, channels, or sync_clock with groups",
		),
		Entry("beside channels",
			func(cfg *cesium.WriterConfig) {
				cfg.Channels = []cesium.ChannelKey{data}
			},
			"groups: cannot set clock, channels, or sync_clock with groups",
		),
		Entry("beside a sync_clock",
			func(cfg *cesium.WriterConfig) {
				cfg.SyncClock = func(context.Context) error { return nil }
			},
			"groups: cannot set clock, channels, or sync_clock with groups",
		),
		Entry("with no keys",
			func(cfg *cesium.WriterConfig) { cfg.Groups[0].Keys = nil },
			"groups.0.keys: must be non-empty",
		),
		Entry("with a zero key",
			func(cfg *cesium.WriterConfig) {
				cfg.Groups[0].Keys = []cesium.ChannelKey{data, 0}
			},
			"groups.0.keys: keys must be nonzero",
		),
		Entry("with no keys beside a valid group",
			func(cfg *cesium.WriterConfig) {
				cfg.Groups = append(cfg.Groups, cesium.Group{})
			},
			"groups.1.keys: must be non-empty",
		),
	)

	It("Should refuse a key in two groups", func(ctx SpecContext) {
		cfg := group(data)
		cfg.Groups = append(
			cfg.Groups,
			cesium.Group{Keys: []cesium.ChannelKey{data}},
		)
		Expect(db.OpenWriter(ctx, cfg)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("groups.1.keys")),
			MatchError(ContainSubstring("is also in group 0")),
		))
	})

	Describe("Several groups", func() {
		var data2 cesium.ChannelKey
		BeforeEach(func(ctx SpecContext) {
			data2 = GenerateChannelKey()
			dataTypes[data2] = telem.Int64T
		})
		both := func() cesium.WriterConfig {
			cfg := group(data)
			cfg.Groups = append(cfg.Groups, group(data2).Groups...)
			return cfg
		}
		// frame holds one sample of each group of w, stamped at and at2 seconds.
		frame := func(w *cesium.Writer, at, at2 telem.TimeStamp) cesium.Frame {
			clocks := w.Clocks()
			return telem.MultiFrame(
				[]cesium.ChannelKey{data2, clocks[0], clocks[1], data},
				[]telem.Series{
					telem.NewSeriesV[int64](-1),
					telem.NewSeriesSecondsTSV(at),
					telem.NewSeriesSecondsTSV(at2),
					telem.NewSeriesV[int64](1),
				},
			)
		}
		// heldFrom10 matches the refusal of the key of the second group, which another
		// writer claims from 10 seconds.
		heldFrom10 := func() types.GomegaMatcher {
			return matchHeld(data2, (10 * telem.SecondTS).Range(telem.TimeStampMax))
		}
		empty := func(ctx SpecContext, keys ...cesium.ChannelKey) {
			GinkgoHelper()
			for _, key := range keys {
				Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
					Get(key).Len()).To(BeZero())
			}
		}

		It("Should name a channel of the group whose time goes back", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			MustSucceed2(w.Write(ctx, frame(w, 10, 30), nil))
			Expect(w.Write(ctx, frame(w, 11, 29), nil)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("channel <%d>: time out of order", data2)),
				Not(MatchError(ContainSubstring("channel <%d>", data))),
			))
			Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
		})

		It("Should name a channel of the first group that refuses a frame", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			mustWrite(ctx, w, frame(w, 10, 30))
			Expect(w.Write(ctx, frame(w, 9, 29), nil)).Error().To(And(
				MatchError(ContainSubstring("channel <%d>: time out of order", data)),
				Not(MatchError(ContainSubstring("channel <%d>", data2))),
			))
			Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
		})

		It("Should return the series of a channel of no group unwritten", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			other := telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10))
			written, skipped := MustSucceed2(w.Write(ctx, other, nil))
			Expect(skipped).To(BeFalse())
			Expect(written).To(Equal(other))
			written, skipped = MustSucceed2(w.Write(
				ctx,
				frame(w, 10, 30).Append(index, telem.NewSeriesSecondsTSV(10)),
				nil,
			))
			Expect(skipped).To(BeFalse())
			Expect(written.KeysSlice()).
				To(ConsistOf(data, data2, w.Clocks()[0], w.Clocks()[1], index))
			Expect(written.Get(index).Series[0].Alignment).To(BeZero())
			Expect(w.Close(ctx)).To(Succeed())
			empty(ctx, index)
		})

		It("Should refuse a frame with only the stamps of a group", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			Expect(w.Write(ctx, telem.UnaryFrame(
				w.Clocks()[1],
				telem.NewSeriesSecondsTSV(10),
			), nil)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("%d", data2)),
			))
			Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
		})

		It("Should auto commit held samples at a frame of another group", func(
			ctx SpecContext,
		) {
			cfg := both()
			cfg.EnableAutoCommit = new(true)
			w := MustSucceed(db.OpenWriter(ctx, cfg))
			// The write asks for the key first, and the commit after it.
			asked := 0
			written, skipped := MustSucceed2(w.Write(
				ctx,
				frame(w, 10, 30),
				func(k cesium.ChannelKey) bool {
					if k == data {
						asked++
					}
					return k == data && asked > 1
				},
			))
			Expect(written.KeysSlice()).To(ContainElement(data))
			Expect(skipped).To(BeTrue())
			second := func(at telem.TimeStamp) cesium.Frame {
				return telem.MultiFrame(
					[]cesium.ChannelKey{w.Clocks()[1], data2},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(at),
						telem.NewSeriesV[int64](-2),
					},
				)
			}
			_, skipped = MustSucceed2(w.Write(ctx, second(31), skipping(data)))
			Expect(skipped).To(BeTrue())
			empty(ctx, data)
			_, skipped = MustSucceed2(w.Write(ctx, second(32), nil))
			Expect(skipped).To(BeFalse())
			Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1).Data))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should write each group on its own clock", func(ctx SpecContext) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			clock, clock2 := w.Clocks()[0], w.Clocks()[1]
			written, skipped := MustSucceed2(w.Write(ctx, frame(w, 10, 30), nil))
			Expect(skipped).To(BeFalse())
			Expect(written.Get(data).Series[0].Alignment).
				To(Equal(written.Get(clock).Series[0].Alignment))
			Expect(written.Get(data2).Series[0].Alignment).
				To(Equal(written.Get(clock2).Series[0].Alignment))
			end, skipped := MustSucceed2(w.Commit(ctx, nil))
			Expect(skipped).To(BeFalse())
			Expect(end).To(Equal(30*telem.SecondTS + 1))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{clock, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(11),
					telem.NewSeriesV[int64](2),
				},
			))
			end, _ = MustSucceed2(w.Commit(ctx, nil))
			Expect(end).To(Equal(30*telem.SecondTS + 1))
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(read(ctx, clock).Data).
				To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
			Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
			Expect(read(ctx, clock2).Data).To(Equal(telem.NewSeriesSecondsTSV(30).Data))
			Expect(read(ctx, data2).Data).To(Equal(telem.NewSeriesV[int64](-1).Data))
		})

		It("Should leave out only the group whose clock is skipped", func(
			ctx SpecContext,
		) {
			cfg := both()
			cfg.EnableAutoCommit = new(true)
			w := MustSucceed(db.OpenWriter(ctx, cfg))
			clock, clock2 := w.Clocks()[0], w.Clocks()[1]
			written, skipped := MustSucceed2(w.Write(
				ctx,
				frame(w, 10, 30),
				func(k cesium.ChannelKey) bool { return k == clock },
			))
			Expect(skipped).To(BeTrue())
			Expect(written.KeysSlice()).To(ConsistOf(clock2, data2))
			Expect(w.Close(ctx)).To(Succeed())
			empty(ctx, clock, data)
			Expect(read(ctx, data2).Data).To(Equal(telem.NewSeriesV[int64](-1).Data))
		})

		It("Should write no group when one of them refuses the frame", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			Expect(w.Write(
				ctx,
				frame(w, 10, 30).ExcludeKeys([]cesium.ChannelKey{data2}),
				nil,
			)).Error().To(MatchError(validate.ErrValidation))
			Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
			empty(ctx, data, data2)
		})

		It("Should write no group and stay open when another writer claims a key", func(
			ctx SpecContext,
		) {
			holder := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: both().Groups[1:],
				Types:  dataTypes,
				Start:  10 * telem.SecondTS,
			}))
			cfg := both()
			cfg.Inheriting = true
			w := MustSucceed(db.OpenWriter(ctx, cfg))
			clock, clock2 := w.Clocks()[0], w.Clocks()[1]
			Expect(w.Write(ctx, frame(w, 10, 30), nil)).Error().To(heldFrom10())
			MustSucceed2(w.Commit(ctx, nil))
			empty(ctx, data)
			written, skipped := MustSucceed2(w.Write(
				ctx,
				frame(w, 10, 30),
				func(k cesium.ChannelKey) bool { return k == clock2 || k == data2 },
			))
			Expect(skipped).To(BeTrue())
			Expect(written.KeysSlice()).To(ConsistOf(clock, data))
			Expect(holder.Close(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should keep no claim when a later group fails to open", func(
			ctx SpecContext,
		) {
			holder := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: both().Groups[1:],
				Types:  dataTypes,
				Start:  10 * telem.SecondTS,
			}))
			Expect(db.OpenWriter(ctx, both())).Error().To(heldFrom10())
			w := MustSucceed(db.OpenWriter(ctx, group(data)))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(holder.Close(ctx)).To(Succeed())
		})

		It("Should sync the clock of the source of each group whose stamps are not "+
			"durable", func(ctx SpecContext) {
			source, source2 := GenerateChannelKey(), GenerateChannelKey()
			dataTypes[source], dataTypes[source2] = telem.Int64T, telem.Int64T
			store := func(w *cesium.Writer, key cesium.ChannelKey, at telem.TimeStamp) {
				GinkgoHelper()
				mustWrite(ctx, w, telem.MultiFrame(
					[]cesium.ChannelKey{w.Clocks()[0], key},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(at),
						telem.NewSeriesV(int64(at)),
					},
				))
				MustSucceed2(w.Commit(ctx, nil))
			}
			writer := MustSucceed(db.OpenWriter(ctx, group(source)))
			writer2 := MustSucceed(db.OpenWriter(ctx, group(source2)))
			store(writer, source, 10)
			store(writer2, source2, 10)
			Expect(writer.Sync(ctx)).To(Succeed())
			// A sync of the log covers every record before it, so only stamps that
			// writer2 commits after it need a sync.
			store(writer2, source2, 11)
			var synced []cesium.ChannelKey
			groupOf := func(w *cesium.Writer, source, key cesium.ChannelKey) cesium.Group {
				return cesium.Group{
					TimeOf: source,
					Keys:   []cesium.ChannelKey{key},
					SyncClock: func(ctx context.Context) error {
						synced = append(synced, source)
						return w.Sync(ctx)
					},
				}
			}
			cfg := group()
			cfg.Groups = []cesium.Group{
				groupOf(writer, source, data),
				groupOf(writer2, source2, data2),
			}
			w := MustSucceed(db.OpenWriter(ctx, cfg))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{w.Clocks()[0], data, w.Clocks()[1], data2},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[int64](1),
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](-1, -2),
				},
			))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(synced).To(Equal([]cesium.ChannelKey{source2}))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(writer.Close(ctx)).To(Succeed())
			Expect(writer2.Close(ctx)).To(Succeed())
			Expect(read(ctx, data2).Data).
				To(Equal(telem.NewSeriesV[int64](-1, -2).Data))
		})

		It("Should move the key of one group in a Takeover, and keep the uncommitted "+
			"samples of the other", func(ctx SpecContext) {
			from := MustSucceed(db.OpenWriter(ctx, both()))
			mustWrite(ctx, from, telem.MultiFrame(
				[]cesium.ChannelKey{from.Clocks()[0], data, from.Clocks()[1], data2},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[int64](1),
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](-1, -2),
				},
			))
			cfg := both()
			cfg.Inheriting = true
			to := MustSucceed(db.OpenWriter(ctx, cfg))
			Expect(db.Takeover(ctx, from, to, data)).To(Succeed())
			Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1).Data))
			empty(ctx, data2)
			mustWrite(ctx, to, telem.MultiFrame(
				[]cesium.ChannelKey{to.Clocks()[0], data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(12),
					telem.NewSeriesV[int64](2),
				},
			))
			MustSucceed2(to.Commit(ctx, nil))
			MustSucceed2(from.Commit(ctx, nil))
			Expect(from.Close(ctx)).To(Succeed())
			Expect(to.Close(ctx)).To(Succeed())
			Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
			Expect(read(ctx, data2).Data).
				To(Equal(telem.NewSeriesV[int64](-1, -2).Data))
		})

		It("Should keep the commit of a group before one whose commit fails", func(
			ctx SpecContext,
		) {
			holder := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: both().Groups[1:],
				Types:  dataTypes,
				Start:  20 * telem.SecondTS,
			}))
			cfg := both()
			cfg.Bounded = true
			w := MustSucceed(db.OpenWriter(ctx, cfg))
			mustWrite(ctx, w, frame(w, 10, 30))
			held := MatchError(func(err error) bool {
				_, ok := errors.AsType[cesium.HeldError](err)
				return ok
			}, "a held refusal")
			Expect(w.Commit(ctx, nil)).Error().To(held)
			Expect(w.Close(ctx)).To(held)
			Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1).Data))
			empty(ctx, data2)
			Expect(holder.Close(ctx)).To(Succeed())
		})

		// domains writes a frame at at to w, a writer of both groups, and returns the
		// alignment domain of each group.
		domains := func(
			ctx context.Context,
			w *cesium.Writer,
			at telem.TimeStamp,
		) (uint32, uint32) {
			GinkgoHelper()
			written := mustWrite(ctx, w, frame(w, at, at))
			return written.Get(w.Clocks()[0]).Series[0].Alignment.DomainIndex(),
				written.Get(w.Clocks()[1]).Series[0].Alignment.DomainIndex()
		}

		It("Should end the domain of each group whose clock is not skipped", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			clock := w.Clocks()[0]
			first, second := domains(ctx, w, 10)
			Expect(w.EndDomain(ctx, skipping(clock))).To(BeTrue())
			kept, ended := domains(ctx, w, 11)
			Expect(kept).To(Equal(first))
			Expect(ended).ToNot(Equal(second))
			Expect(w.EndDomain(ctx, nil)).To(BeFalse())
			last, _ := domains(ctx, w, 12)
			Expect(last).ToNot(Equal(first))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should end the domain of only the groups of the clocks named", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			clock2 := w.Clocks()[1]
			first, second := domains(ctx, w, 10)
			Expect(w.EndDomain(ctx, nil, clock2)).To(BeFalse())
			kept, ended := domains(ctx, w, 11)
			Expect(kept).To(Equal(first))
			Expect(ended).ToNot(Equal(second))
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).
				Get(data).Len()).To(BeZero())
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data2)).
				Get(data2).Len()).To(Equal(int64(1)))
			Expect(w.Close(ctx)).To(Succeed())
		})
	})
})
