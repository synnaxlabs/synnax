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
	"maps"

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
		db = mustOpenDBOnFS(ctx, fs.NewMem(), opts...)
		index, data = GenerateChannelKey(), GenerateChannelKey()
		dataTypes = testutil.Types(withIndex(index, data, telem.Int64T)...)
	}
	BeforeEach(func(ctx SpecContext) {
		DeferCleanup(func() { db = nil })
		open(ctx, cesium.WithPointerLog())
	})
	group := func(keys ...cesium.ChannelKey) cesium.WriterConfig {
		return cesium.WriterConfig{
			Groups: []cesium.Group{{Index: index, Keys: keys}},
			Types:  dataTypes,
			Start:  10 * telem.SecondTS,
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

	It("Should write the keys of a group on its index", func(ctx SpecContext) {
		cfg := group(data, index, data)
		other := cesium.WriterConfig{
			Groups: []cesium.Group{{Index: data, Keys: []cesium.ChannelKey{data}}},
		}
		w := MustSucceed(db.OpenWriter(ctx, other, cfg))
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{data, index},
			[]telem.Series{
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesSecondsTSV(10, 11),
			},
		))
		end, _ := MustSucceed2(w.Commit(ctx, nil))
		Expect(end).To(Equal(11*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(read(ctx, index).Data).To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
		Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
		Expect(cfg).To(Equal(group(data, index, data)))
	})

	It("Should use the stored stamps of an index that is not in the keys, until a "+
		"write includes the index", func(ctx SpecContext) {
		clock := MustSucceed(db.OpenWriter(ctx, group(index)))
		mustWrite(ctx, clock, telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10)))
		MustSucceed2(clock.Commit(ctx, nil))
		syncs := 0
		cfg := group(data)
		cfg.Groups[0].SyncClock = func(ctx context.Context) error {
			syncs++
			return clock.Sync(ctx)
		}
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		mustWrite(ctx, w, telem.UnaryFrame(data, telem.NewSeriesV[int64](1)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(syncs).To(Equal(1))
		Expect(clock.Close(ctx)).To(Succeed())
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{index, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(11),
				telem.NewSeriesV[int64](2),
			},
		))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(read(ctx, index).Data).To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
		Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
	})

	It("Should hand the keys of a group to a writer of the same group", func(
		ctx SpecContext,
	) {
		write := func(w *cesium.Writer, second telem.TimeStamp, value int64) {
			GinkgoHelper()
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{index, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(second),
					telem.NewSeriesV(value),
				},
			))
			MustSucceed2(w.Commit(ctx, nil))
		}
		from := MustSucceed(db.OpenWriter(ctx, group(index, data)))
		write(from, 10, 1)
		cfg := group(index, data)
		cfg.Start = 10*telem.SecondTS + 1
		cfg.Inheriting = true
		to := MustSucceed(db.OpenWriter(ctx, cfg))
		Expect(db.Handoff(ctx, index, from, to)).To(Succeed())
		Expect(from.Close(ctx)).To(Succeed())
		write(to, 11, 2)
		Expect(to.Close(ctx)).To(Succeed())
		Expect(read(ctx, index).Data).To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
		Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
	})

	It("Should refuse a group with neither its index in the keys nor a start", func(
		ctx SpecContext,
	) {
		cfg := group(data)
		cfg.Start = 0
		Expect(db.OpenWriter(ctx, cfg)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("index not written")),
		))
	})

	DescribeTable("Should refuse an invalid group",
		func(
			ctx SpecContext,
			change func(cfg *cesium.WriterConfig),
			message string,
		) {
			cfg := group(index, data)
			change(&cfg)
			Expect(db.OpenWriter(ctx, cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(message),
			))
		},
		Entry("beside a clock",
			func(cfg *cesium.WriterConfig) { cfg.Clock = index },
			"groups: cannot set clock or channels with groups",
		),
		Entry("beside channels",
			func(cfg *cesium.WriterConfig) {
				cfg.Channels = []cesium.ChannelKey{data}
			},
			"groups: cannot set clock or channels with groups",
		),
		Entry("with no keys",
			func(cfg *cesium.WriterConfig) { cfg.Groups[0].Keys = nil },
			"groups.0.keys: must be non-empty",
		),
		Entry("with a zero key",
			func(cfg *cesium.WriterConfig) {
				cfg.Groups[0].Keys = []cesium.ChannelKey{index, 0}
			},
			"groups.0.keys: keys must be nonzero",
		),
		Entry("with no keys beside a valid group",
			func(cfg *cesium.WriterConfig) {
				cfg.Groups = append(cfg.Groups, cesium.Group{Index: data})
			},
			"groups.1.keys: must be non-empty",
		),
	)

	It("Should refuse a key in two groups", func(ctx SpecContext) {
		cfg := group(index, data)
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

	It("Should refuse two groups of one index", func(ctx SpecContext) {
		cfg := group(index)
		cfg.Groups = append(cfg.Groups, cesium.Group{
			Index: index,
			Keys:  []cesium.ChannelKey{data},
		})
		Expect(db.OpenWriter(ctx, cfg)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("groups.1.index")),
		))
	})

	Describe("Several groups", func() {
		var index2, data2 cesium.ChannelKey
		BeforeEach(func(ctx SpecContext) {
			index2, data2 = GenerateChannelKey(), GenerateChannelKey()
			maps.Copy(
				dataTypes,
				testutil.Types(withIndex(index2, data2, telem.Int64T)...),
			)
		})
		both := func() cesium.WriterConfig {
			cfg := group(index, data)
			cfg.Groups = append(cfg.Groups, cesium.Group{
				Index: index2,
				Keys:  []cesium.ChannelKey{index2, data2},
			})
			return cfg
		}
		// frame holds one sample of each group, stamped at and at2 seconds.
		frame := func(at, at2 telem.TimeStamp, v int64) cesium.Frame {
			return telem.MultiFrame(
				[]cesium.ChannelKey{data2, index, index2, data},
				[]telem.Series{
					telem.NewSeriesV(-v),
					telem.NewSeriesSecondsTSV(at),
					telem.NewSeriesSecondsTSV(at2),
					telem.NewSeriesV(v),
				},
			)
		}
		// heldFrom10 matches the refusal of a key of the second group, which another
		// writer claims from 10 seconds.
		heldFrom10 := func() types.GomegaMatcher {
			tr := (10 * telem.SecondTS).Range(telem.TimeStampMax)
			return SatisfyAny(matchHeld(index2, tr), matchHeld(data2, tr))
		}
		empty := func(ctx SpecContext, keys ...cesium.ChannelKey) {
			GinkgoHelper()
			for _, key := range keys {
				Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
					Get(key).Len()).To(BeZero())
			}
		}

		It("Should write each group on its own index", func(ctx SpecContext) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			written, skipped := MustSucceed2(w.Write(ctx, frame(10, 30, 1), nil))
			Expect(skipped).To(BeFalse())
			Expect(written.Get(data).Series[0].Alignment).
				To(Equal(written.Get(index).Series[0].Alignment))
			Expect(written.Get(data2).Series[0].Alignment).
				To(Equal(written.Get(index2).Series[0].Alignment))
			end, skipped := MustSucceed2(w.Commit(ctx, nil))
			Expect(skipped).To(BeFalse())
			Expect(end).To(Equal(30*telem.SecondTS + 1))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{index, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(11),
					telem.NewSeriesV[int64](2),
				},
			))
			end, _ = MustSucceed2(w.Commit(ctx, nil))
			Expect(end).To(Equal(30*telem.SecondTS + 1))
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(read(ctx, index).Data).
				To(Equal(telem.NewSeriesSecondsTSV(10, 11).Data))
			Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
			Expect(read(ctx, index2).Data).To(Equal(telem.NewSeriesSecondsTSV(30).Data))
			Expect(read(ctx, data2).Data).To(Equal(telem.NewSeriesV[int64](-1).Data))
		})

		It("Should leave out only the group whose index is skipped", func(
			ctx SpecContext,
		) {
			cfg := both()
			cfg.EnableAutoCommit = new(true)
			w := MustSucceed(db.OpenWriter(ctx, cfg))
			written, skipped := MustSucceed2(w.Write(
				ctx,
				frame(10, 30, 1),
				func(k cesium.ChannelKey) bool { return k == index },
			))
			Expect(skipped).To(BeTrue())
			Expect(written.KeysSlice()).To(ConsistOf(index2, data2))
			Expect(w.Close(ctx)).To(Succeed())
			empty(ctx, index, data)
			Expect(read(ctx, data2).Data).To(Equal(telem.NewSeriesV[int64](-1).Data))
		})

		It("Should write no group when one of them refuses the frame", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			Expect(w.Write(
				ctx,
				frame(10, 30, 1).ExcludeKeys([]cesium.ChannelKey{data2}),
				nil,
			)).Error().To(MatchError(validate.ErrValidation))
			Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
			empty(ctx, index, data, index2, data2)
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
			Expect(w.Write(ctx, frame(10, 30, 1), nil)).Error().To(heldFrom10())
			MustSucceed2(w.Commit(ctx, nil))
			empty(ctx, index, data)
			written, skipped := MustSucceed2(w.Write(
				ctx,
				frame(10, 30, 1),
				func(k cesium.ChannelKey) bool { return k == index2 || k == data2 },
			))
			Expect(skipped).To(BeTrue())
			Expect(written.KeysSlice()).To(ConsistOf(index, data))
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
			w := MustSucceed(db.OpenWriter(ctx, group(index, data)))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(holder.Close(ctx)).To(Succeed())
		})

		It("Should sync the clock of each group whose stamps are not durable", func(
			ctx SpecContext,
		) {
			open := func(index cesium.ChannelKey) *cesium.Writer {
				GinkgoHelper()
				clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Groups: []cesium.Group{
						{Index: index, Keys: []cesium.ChannelKey{index}},
					},
					Types: dataTypes,
					Start: 10 * telem.SecondTS,
				}))
				mustWrite(ctx, clock, telem.UnaryFrame(
					index, telem.NewSeriesSecondsTSV(10),
				))
				MustSucceed2(clock.Commit(ctx, nil))
				return clock
			}
			clock, clock2 := open(index), open(index2)
			Expect(clock.Sync(ctx)).To(Succeed())
			// A sync of the log covers every record before it, so only stamps that
			// clock2 commits after it need a sync.
			mustWrite(ctx, clock2, telem.UnaryFrame(
				index2, telem.NewSeriesSecondsTSV(11),
			))
			MustSucceed2(clock2.Commit(ctx, nil))
			var synced []cesium.ChannelKey
			groupOf := func(clock *cesium.Writer, index, key cesium.ChannelKey) cesium.Group {
				return cesium.Group{
					Index: index,
					Keys:  []cesium.ChannelKey{key},
					SyncClock: func(ctx context.Context) error {
						synced = append(synced, index)
						return clock.Sync(ctx)
					},
				}
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{
					groupOf(clock, index, data),
					groupOf(clock2, index2, data2),
				},
				Types: dataTypes,
				Start: 10 * telem.SecondTS,
			}))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{data, data2},
				[]telem.Series{
					telem.NewSeriesV[int64](1),
					telem.NewSeriesV[int64](-1, -2),
				},
			))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(synced).To(Equal([]cesium.ChannelKey{index2}))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
			Expect(clock2.Close(ctx)).To(Succeed())
			Expect(read(ctx, data2).Data).
				To(Equal(telem.NewSeriesV[int64](-1, -2).Data))
		})

		It("Should hand off one clock, and keep the uncommitted samples of the other",
			func(ctx SpecContext) {
				from := MustSucceed(db.OpenWriter(ctx, both()))
				mustWrite(ctx, from, telem.MultiFrame(
					[]cesium.ChannelKey{index, data, index2, data2},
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
				Expect(db.Handoff(ctx, index, from, to)).To(Succeed())
				Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1).Data))
				Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data2)).
					Get(data2).Len()).To(BeZero())
				mustWrite(ctx, to, telem.MultiFrame(
					[]cesium.ChannelKey{index, data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(12),
						telem.NewSeriesV[int64](2),
					},
				))
				MustSucceed2(to.Commit(ctx, nil))
				MustSucceed2(from.Commit(ctx, nil))
				Expect(from.Close(ctx)).To(Succeed())
				Expect(to.Close(ctx)).To(Succeed())
				Expect(
					read(ctx, data).Data,
				).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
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
			mustWrite(ctx, w, frame(10, 30, 1))
			held := MatchError(func(err error) bool {
				_, ok := errors.AsType[cesium.HeldError](err)
				return ok
			}, "a held refusal")
			Expect(w.Commit(ctx, nil)).Error().To(held)
			Expect(w.Close(ctx)).To(held)
			Expect(read(ctx, index).Data).To(Equal(telem.NewSeriesSecondsTSV(10).Data))
			Expect(read(ctx, data).Data).To(Equal(telem.NewSeriesV[int64](1).Data))
			empty(ctx, index2, data2)
			Expect(holder.Close(ctx)).To(Succeed())
		})

		It("Should end the domain of each group whose index is not skipped", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			// domains writes a frame, and returns the alignment domain of each group.
			domains := func(at telem.TimeStamp) (uint32, uint32) {
				GinkgoHelper()
				written := mustWrite(ctx, w, frame(at, at, 1))
				return written.Get(index).Series[0].Alignment.DomainIndex(),
					written.Get(index2).Series[0].Alignment.DomainIndex()
			}
			first, second := domains(10)
			Expect(w.EndDomain(ctx, skipping(index))).To(BeTrue())
			kept, ended := domains(11)
			Expect(kept).To(Equal(first))
			Expect(ended).ToNot(Equal(second))
			Expect(w.EndDomain(ctx, nil)).To(BeFalse())
			last, _ := domains(12)
			Expect(last).ToNot(Equal(first))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should end the domain of only the groups of the clocks named", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, both()))
			domains := func(at telem.TimeStamp) (uint32, uint32) {
				GinkgoHelper()
				written := mustWrite(ctx, w, frame(at, at, 1))
				return written.Get(index).Series[0].Alignment.DomainIndex(),
					written.Get(index2).Series[0].Alignment.DomainIndex()
			}
			first, second := domains(10)
			Expect(w.EndDomain(ctx, nil, index2)).To(BeFalse())
			kept, ended := domains(11)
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
