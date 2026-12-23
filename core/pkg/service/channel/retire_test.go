// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("RetiringIndexes", func() {
	const index, data, other channel.Key = 1, 2, 3
	facts := func(fs ...channel.IndexFact) map[channel.Key]channel.IndexFact {
		out := make(map[channel.Key]channel.IndexFact, len(fs))
		for _, f := range fs {
			out[f.Key] = f
		}
		return out
	}
	var (
		stored  = channel.IndexFact{Key: index, Index: index, IsIndex: true}
		virtual = channel.IndexFact{
			Key: index, Index: index, IsIndex: true, Virtual: true,
		}
		timed = channel.IndexFact{Key: data, Index: index}
		plain = channel.IndexFact{Key: other}
	)
	DescribeTable("Should return the indexes whose times stay with other channels",
		func(
			facts map[channel.Key]channel.IndexFact,
			keys []cesium.StoredKey,
			want channel.Keys,
		) {
			Expect(channel.RetiringIndexes(facts, keys)).To(Equal(want))
		},
		Entry(
			"an index that is the clock of stored samples",
			facts(stored, timed, plain),
			[]cesium.StoredKey{
				{Key: 1, Size: 80, Users: []cesium.ChannelKey{2}},
				{Key: 2, Size: 80},
				{Key: 3, Size: 80},
			},
			channel.Keys{index},
		),
		Entry(
			"an index that is the clock of samples whose channel is deleted",
			facts(stored),
			[]cesium.StoredKey{{Key: 1, Size: 80, Users: []cesium.ChannelKey{2}}},
			channel.Keys{index},
		),
		Entry(
			"an index whose user only an unreadable part names",
			facts(stored, timed),
			[]cesium.StoredKey{{Key: 1, Size: 80}, {Key: 2, Size: 80}},
			channel.Keys{index},
		),
		Entry(
			"an index with no samples that times a channel",
			facts(stored, timed),
			nil,
			channel.Keys{index},
		),
		Entry(
			"an index whose samples a delete removes, that times a channel",
			facts(stored, timed),
			[]cesium.StoredKey{{Key: 1, Deleted: true}},
			channel.Keys{index},
		),
		Entry(
			"but no index with samples when the channels that it times have none",
			facts(stored, timed),
			[]cesium.StoredKey{{Key: 1, Size: 80}},
			channel.Keys{},
		),
		Entry(
			"but no index with samples that times no channel",
			facts(stored, plain),
			[]cesium.StoredKey{{Key: 1, Size: 80}, {Key: 3, Size: 80}},
			channel.Keys{},
		),
		Entry(
			"but no index with no samples that times no channel",
			facts(stored, plain),
			nil,
			channel.Keys{},
		),
		Entry(
			"but no virtual index",
			facts(virtual, timed),
			[]cesium.StoredKey{{Key: 1}},
			channel.Keys{},
		),
		Entry("but no channel that is no index", facts(plain), nil, channel.Keys{}),
	)

	It("Should return the indexes in key order", func() {
		fs := make([]channel.IndexFact, 0, 40)
		want := make(channel.Keys, 0, 20)
		for i := range channel.Key(20) {
			key := 2*i + 1
			fs = append(
				fs,
				channel.IndexFact{Key: key, Index: key, IsIndex: true},
				channel.IndexFact{Key: key + 1, Index: key},
			)
			want = append(want, key)
		}
		Expect(channel.RetiringIndexes(facts(fs...), nil)).To(Equal(want))
	})
})

var _ = Describe("RetireIndexes", func() {
	var (
		node   testutil.Node
		cfg    channel.ServiceConfig
		svc    *channel.Service
		folder group.Key
		// index times data, which holds samples. empty times bare, and neither has any.
		index, data, empty, bare channel.Channel
	)
	open := func(ctx SpecContext) *channel.Service {
		GinkgoHelper()
		return MustSucceed(channel.OpenService(ctx, cfg))
	}
	inTx := func(ctx SpecContext, f func(channel.Writer) error) error {
		return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return f(svc.NewWriter(tx))
		})
	}
	retire := func(ctx SpecContext, keys ...channel.Key) error {
		return inTx(ctx, func(w channel.Writer) error {
			return w.RetireIndexes(ctx, keys, nil)
		})
	}
	retired := func(ctx SpecContext) map[channel.Key]channel.RetiredClock {
		GinkgoHelper()
		return MustSucceed(channel.RetiredClocks(ctx, node.DB))
	}
	// read returns the samples of data with their times.
	read := func(ctx SpecContext) (samples []float64, times []telem.TimeStamp) {
		GinkgoHelper()
		it := MustSucceed(node.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{data.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		defer func() { Expect(it.Close()).To(Succeed()) }()
		for ok := it.SeekFirst() && it.Next(iterator.AutoSpan); ok; ok = it.Next(
			iterator.AutoSpan,
		) {
			fr := it.Value()
			for _, s := range fr.Get(data.Key()).Series {
				samples = append(samples, s.Unmarshal[float64]()...)
				times = append(
					times,
					fr.Get(channel.Key(s.Clock)).Series[0].Unmarshal[telem.TimeStamp]()...,
				)
			}
		}
		return samples, times
	}

	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		var groups *group.Service
		cfg, groups = serviceConfig(ctx, node, node.DB)
		svc = open(ctx)
		DeferCleanup(func() { Expect(svc.Close()).To(Succeed()) })
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			g := group.Group{Name: "daq", Scope: resource.TypeChannel}
			if err := groups.NewWriter(tx).Create(ctx, &g); err != nil {
				return err
			}
			folder = g.Key
			w := svc.NewWriter(tx)
			index = channel.Channel{
				Name:     "clock",
				Group:    &folder,
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			empty = channel.Channel{
				Name: "empty_time", DataType: telem.TimestampT, IsIndex: true,
			}
			if err := errors.Join(
				w.Create(ctx, &index),
				w.Create(ctx, &empty),
			); err != nil {
				return err
			}
			data = channel.Channel{
				Name: "ai_0", DataType: telem.Float64T, LocalIndex: index.LocalKey,
			}
			bare = channel.Channel{
				Name: "ai_1", DataType: telem.Float64T, LocalIndex: empty.LocalKey,
			}
			return errors.Join(w.Create(ctx, &data), w.Create(ctx, &bare))
		})).To(Succeed())
		keys := []cesium.ChannelKey{uint32(index.Key()), uint32(data.Key())}
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    keys[0],
			Types: map[cesium.ChannelKey]telem.DataType{
				keys[0]: telem.TimestampT,
				keys[1]: telem.Float64T,
			},
			Start: telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV(1.0, 2.0, 3.0),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should remove the records, keep the path of each, and keep the times of the "+
		"samples", func(ctx SpecContext) {
		Expect(retire(ctx, index.Key(), empty.Key())).To(Succeed())
		var left []channel.Channel
		Expect(svc.NewRetrieve().Entries(&left).Exec(ctx, node.DB)).To(Succeed())
		Expect(channel.KeysFromChannels(left)).
			To(ConsistOf(data.Key(), bare.Key()))
		Expect(left).To(HaveEach(HaveField("LocalIndex", BeZero())))
		Expect(retired(ctx)).To(Equal(map[channel.Key]channel.RetiredClock{
			index.Key(): {Key: index.Key(), Path: "daq.clock"},
			empty.Key(): {Key: empty.Key(), Path: "empty_time"},
		}))
		samples, times := read(ctx)
		Expect(samples).To(Equal([]float64{1, 2, 3}))
		Expect(times).To(Equal(
			[]telem.TimeStamp{telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS},
		))
	})

	It("Should let a channel continue the clock of its retired index", func(
		ctx SpecContext,
	) {
		Expect(retire(ctx, index.Key())).To(Succeed())
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(data.Key())}}},
			Types: map[cesium.ChannelKey]telem.DataType{
				uint32(data.Key()): telem.Float64T,
			},
			Start: 4 * telem.SecondTS,
		}))
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{uint32(index.Key())}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{uint32(index.Key()), uint32(data.Key())},
			[]telem.Series{telem.NewSeriesSecondsTSV(4), telem.NewSeriesV(4.0)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		samples, _ := read(ctx)
		Expect(samples).To(Equal([]float64{1, 2, 3, 4}))
	})

	It("Should free the paths and leave no tombstone", func(ctx SpecContext) {
		Expect(retire(ctx, index.Key())).To(Succeed())
		Expect(svc.Tombstones(ctx, node.DB, folder)).To(BeEmpty())
		again := channel.Channel{
			Name: "clock", Group: &folder, DataType: telem.Float64T,
		}
		Expect(inTx(ctx, func(w channel.Writer) error {
			return w.Create(ctx, &again)
		})).To(Succeed())
		Expect(again.Key()).ToNot(Equal(index.Key()))
	})

	DescribeTable(
		"Should give a kept channel the name of its index, or the first free "+
			"one when no channel can have the path",
		func(ctx SpecContext, name, want string) {
			// A v0.62 store can hold a channel that a create now refuses.
			index.Name = name
			index.Group = nil
			Expect(gorp.WrapWriter[channel.Key, *channel.Channel](node.DB).
				Set(ctx, &index)).To(Succeed())
			kept := channel.Channel{
				Name: "stands_in", DataType: telem.TimestampT, Virtual: true,
			}
			Expect(inTx(ctx, func(w channel.Writer) error {
				if err := w.Create(ctx, &kept); err != nil {
					return err
				}
				return w.RetireIndexes(
					ctx,
					channel.Keys{index.Key()},
					map[channel.Key]channel.Key{index.Key(): kept.Key()},
				)
			})).To(Succeed())
			var got channel.Channel
			Expect(svc.NewRetrieve().Where(channel.MatchKeys(kept.Key())).Entry(&got).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(got.Name).To(Equal(want))
			Expect(retired(ctx)[index.Key()].Path).To(Equal(name))
		},
		Entry("a name that a channel can have", "daq_time", "daq_time"),
		Entry("the reserved name", "time", "time_2"),
	)

	It("Should take the channels out of the count of the channel limit", func(
		ctx SpecContext,
	) {
		before := svc.CountLimited()
		Expect(retire(ctx, index.Key(), empty.Key())).To(Succeed())
		Expect(svc.CountLimited()).To(Equal(before - 2))
	})

	It("Should change nothing when the transaction fails", func(ctx SpecContext) {
		before := svc.CountLimited()
		failed := errors.New("a later step failed")
		Expect(inTx(ctx, func(w channel.Writer) error {
			return errors.Join(
				w.RetireIndexes(ctx, channel.Keys{index.Key()}, nil),
				failed,
			)
		})).To(MatchError(failed))
		Expect(retired(ctx)).To(BeEmpty())
		Expect(svc.CountLimited()).To(Equal(before))
		var kept channel.Channel
		Expect(svc.NewRetrieve().Where(channel.MatchKeys(data.Key())).Entry(&kept).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(kept.LocalIndex).To(Equal(index.LocalKey))
	})

	It("Should fail when a record that refuses the delete still holds an index", func(
		ctx SpecContext,
	) {
		holders := MustOpen(gorp.OpenTable(
			ctx,
			gorp.TableConfig[string, *taggedHolder]{
				DB:   node.DB,
				Name: "restricting_holder",
				References: []gorp.Reference[string, *taggedHolder]{
					gorp.NewKeyReference(gorp.KeyReferenceConfig[
						string,
						*taggedHolder,
						channel.Key,
					]{
						Name:     "channel",
						Table:    "channel",
						OnDelete: gorp.Restrict,
						Kind:     gorp.Use,
						Targets: func(h *taggedHolder) []channel.Key {
							return []channel.Key{h.Channel}
						},
					}),
				},
			},
		))
		Expect(holders.NewCreate().
			Entry(&taggedHolder{Key: "h", Channel: index.Key()}).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(retire(ctx, index.Key())).To(MatchError(gorp.RestrictError{
			Target:    gorp.NewTarget("channel", index.Key()),
			Holder:    gorp.NewTarget("restricting_holder", "h"),
			Reference: "channel",
		}))
		Expect(retired(ctx)).To(BeEmpty())
	})

	Describe("CopyExtra", func() {
		// keep keeps the stamps of the index with key and removes its record.
		keep := func(ctx SpecContext, key channel.Key) (extra channel.Channel, n int64) {
			GinkgoHelper()
			Expect(inTx(ctx, func(w channel.Writer) error {
				name, err := w.ExtraName(ctx, key)
				if err != nil {
					return err
				}
				if extra, err = w.CreateExtra(ctx, key); err != nil {
					return err
				}
				Expect(extra.Name).To(Equal(name))
				if n, err = w.CopyExtra(ctx, key, extra.Key()); err != nil {
					return err
				}
				return w.RetireIndexes(ctx, channel.Keys{key}, nil)
			})).To(Succeed())
			return extra, n
		}
		stampsOf := func(ctx SpecContext, key channel.Key) []telem.TimeStamp {
			GinkgoHelper()
			it := MustSucceed(node.Framer.OpenIterator(ctx, iterator.Config{
				Keys:   channel.Keys{key},
				Bounds: telem.TimeRangeMax,
			}))
			defer func() { Expect(it.Close()).To(Succeed()) }()
			var stamps []telem.TimeStamp
			for ok := it.SeekFirst() && it.Next(iterator.AutoSpan); ok; ok = it.Next(
				iterator.AutoSpan,
			) {
				for _, s := range it.Value().Get(key).Series {
					stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
				}
			}
			return stamps
		}
		pending := func(ctx SpecContext) []channel.PendingDrop {
			GinkgoHelper()
			var drops []channel.PendingDrop
			Expect(gorp.BindValues(
				gorp.NewRetrieve[uuid.UUID, *channel.PendingDrop](), &drops,
			).Exec(ctx, node.DB)).To(Succeed())
			return drops
		}

		BeforeEach(func(ctx SpecContext) {
			// Two stamps with no sample of data: event marks.
			key := uint32(index.Key())
			w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
				Types:    map[cesium.ChannelKey]telem.DataType{key: telem.TimestampT},
				Start:    5 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(
				ctx, telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(5, 7)), nil,
			))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should copy the stamps that no channel uses to a channel beside the index",
			func(ctx SpecContext) {
				extra, n := keep(ctx, index.Key())
				Expect(n).To(Equal(int64(2)))
				var stored channel.Channel
				Expect(svc.NewRetrieve().Where(channel.MatchKeys(extra.Key())).
					Entry(&stored).Exec(ctx, node.DB)).To(Succeed())
				Expect(stored).To(Equal(extra))
				Expect(stored).To(SatisfyAll(
					HaveField("Name", "clock_extra"),
					HaveField("Group", HaveValue(Equal(folder))),
					HaveField("DataType", telem.TimestampT),
					HaveField("Virtual", BeFalse()),
					HaveField("IsIndex", BeFalse()),
				))
				Expect(stampsOf(ctx, extra.Key())).To(Equal(
					[]telem.TimeStamp{5 * telem.SecondTS, 7 * telem.SecondTS},
				))
				samples, _ := read(ctx)
				Expect(samples).To(Equal([]float64{1, 2, 3}))
				Expect(pending(ctx)).To(BeEmpty())
			},
		)

		It("Should keep the copy when the last channel of the index goes", func(
			ctx SpecContext,
		) {
			extra, _ := keep(ctx, index.Key())
			Expect(inTx(ctx, func(w channel.Writer) error {
				return w.Delete(ctx, data.Key(), false)
			})).To(Succeed())
			Expect(svc.Close()).To(Succeed())
			svc = open(ctx)
			Expect(stampsOf(ctx, extra.Key())).To(HaveLen(2))
		})

		It("Should take the first free name when the name is taken", func(
			ctx SpecContext,
		) {
			Expect(inTx(ctx, func(w channel.Writer) error {
				return w.Create(ctx, &channel.Channel{
					Name: "clock_extra", Group: &folder, DataType: telem.Float64T,
				})
			})).To(Succeed())
			extra, _ := keep(ctx, index.Key())
			Expect(extra.Name).To(Equal("clock_extra_2"))
		})

		It("Should make a channel with no samples for an index with no such stamp",
			func(ctx SpecContext) {
				extra, n := keep(ctx, empty.Key())
				Expect(n).To(BeZero())
				Expect(extra.Name).To(Equal("empty_time_extra"))
				Expect(stampsOf(ctx, extra.Key())).To(BeEmpty())
			},
		)

		It("Should take the place of the index in a Core at its channel limit", func(
			ctx SpecContext,
		) {
			full := svc.CountLimited()
			Expect(svc.Close()).To(Succeed())
			cfg.Limit = func(count types.Uint20) error {
				if uint32(count) > uint32(full) {
					return errors.New("over the channel limit")
				}
				return nil
			}
			svc = open(ctx)
			keep(ctx, index.Key())
			Expect(svc.CountLimited()).To(Equal(full))
			Expect(inTx(ctx, func(w channel.Writer) error {
				return w.Create(ctx, &channel.Channel{
					Name: "one_more", DataType: telem.Float64T,
				})
			})).To(MatchError(ContainSubstring("over the channel limit")))
		})

		It("Should drop the copy at the next start when the transaction fails, and "+
			"copy it again", func(ctx SpecContext) {
			failed := errors.New("a later step failed")
			var lost channel.Channel
			Expect(inTx(ctx, func(w channel.Writer) error {
				var err error
				if lost, err = w.CreateExtra(ctx, index.Key()); err != nil {
					return err
				}
				_, err = w.CopyExtra(ctx, index.Key(), lost.Key())
				return errors.Join(err, failed)
			})).To(MatchError(failed))
			Expect(pending(ctx)).To(HaveExactElements(
				HaveField("Keys", channel.Keys{lost.Key()}),
			))
			Expect(svc.Close()).To(Succeed())
			svc = open(ctx)
			Expect(pending(ctx)).To(BeEmpty())
			Expect(node.Storage.TS.Keys()).ToNot(ContainElement(liveKey(lost.Key())))
			extra, n := keep(ctx, index.Key())
			Expect(extra.Key()).ToNot(Equal(lost.Key()))
			Expect(n).To(Equal(int64(2)))
			Expect(extra.Name).To(Equal("clock_extra"))
			Expect(stampsOf(ctx, extra.Key())).To(HaveLen(2))
		})

		It("Should fail for an index with no record", func(ctx SpecContext) {
			Expect(inTx(ctx, func(w channel.Writer) error {
				missing := bare.Key() + 100
				Expect(w.ExtraName(ctx, missing)).Error().
					To(MatchError(query.ErrNotFound))
				Expect(w.CreateExtra(ctx, missing)).Error().
					To(MatchError(query.ErrNotFound))
				return nil
			})).To(Succeed())
		})
	})

	It("Should do nothing for no keys", func(ctx SpecContext) {
		Expect(retire(ctx)).To(Succeed())
		Expect(retired(ctx)).To(BeEmpty())
	})

	It("Should count the samples of a retired clock as data that the Core keeps", func(
		ctx SpecContext,
	) {
		Expect(retire(ctx, index.Key())).To(Succeed())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewDelete[channel.Key, *channel.Channel]().
				Where(gorp.MatchKeys[channel.Key, *channel.Channel](data.Key())).
				Exec(ctx, tx)
		})).To(Succeed())
		kept := MustSucceed(channel.KeptData(ctx, node.DB, node.Storage.TS))
		Expect(kept).To(HaveExactElements(HaveField("Key", uint32(data.Key()))))
	})

	It("Should forget a retired clock with no samples at the next start, and no other",
		func(ctx SpecContext) {
			Expect(retire(ctx, index.Key(), empty.Key())).To(Succeed())
			Expect(svc.Close()).To(Succeed())
			svc = open(ctx)
			Expect(retired(ctx)).To(HaveLen(1))
			Expect(retired(ctx)).To(HaveKey(index.Key()))
			samples, _ := read(ctx)
			Expect(samples).To(HaveLen(3))
		})
})
