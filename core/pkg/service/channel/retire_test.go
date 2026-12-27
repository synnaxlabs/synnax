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
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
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
			"but no index with samples when only storage names a channel on it",
			facts(stored, plain),
			[]cesium.StoredKey{
				{Key: 1, Size: 80, Users: []cesium.ChannelKey{2, 3}},
				{Key: 3, Size: 80},
			},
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

// restrictingHolder is a record that holds a channel, in the codec of the Core.
type restrictingHolder struct {
	Key     string
	Channel channel.Key
}

func (h restrictingHolder) GorpKey() string { return h.Key }

func (h restrictingHolder) EncodeOrc(w *orc.Writer) error {
	w.String(h.Key)
	w.Uint32(uint32(h.Channel))
	return nil
}

func (h *restrictingHolder) DecodeOrc(r *orc.Reader) error {
	var err error
	if h.Key, err = r.String(); err != nil {
		return err
	}
	key, err := r.Uint32()
	h.Channel = channel.Key(key)
	return err
}

// openRestricting opens a table whose records refuse the delete of the channel that
// they hold.
func openRestricting(
	ctx context.Context,
	db *gorp.DB,
) (*gorp.Table[string, *restrictingHolder], error) {
	return gorp.OpenTable(ctx, gorp.TableConfig[string, *restrictingHolder]{
		DB:   db,
		Name: "restricting_holder",
		References: []gorp.Reference[string, *restrictingHolder]{
			gorp.NewKeyReference(gorp.KeyReferenceConfig[
				string,
				*restrictingHolder,
				channel.Key,
			]{
				Name:     "channel",
				Table:    "channel",
				OnDelete: gorp.Restrict,
				Kind:     gorp.Use,
				Targets: func(h *restrictingHolder) []channel.Key {
					return []channel.Key{h.Channel}
				},
			}),
		},
	})
}

// restrict stores a record in db that refuses the delete of the channel with key, and
// returns the error of that delete.
func restrict(ctx context.Context, db *gorp.DB, key channel.Key) gorp.RestrictError {
	GinkgoHelper()
	holders := MustOpen(openRestricting(ctx, db))
	Expect(holders.NewCreate().
		Entry(&restrictingHolder{Key: "h", Channel: key}).
		Exec(ctx, db)).To(Succeed())
	return gorp.RestrictError{
		Target:    gorp.NewTarget("channel", key),
		Holder:    gorp.NewTarget("restricting_holder", "h"),
		Reference: "channel",
	}
}

var _ = Describe("RetireIndexes", func() {
	var (
		node   testutil.Node
		cfg    channel.ServiceConfig
		svc    *channel.Service
		folder group.Key
		groups *group.Service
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
			return w.RetireIndexes(ctx, keys, nil, nil, nil, nil)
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
			}
			empty = channel.Channel{Name: "empty_time", DataType: telem.TimestampT}
			if err := errors.Join(
				w.Create(ctx, &index),
				w.Create(ctx, &empty),
			); err != nil {
				return err
			}
			data = channel.Channel{Name: "ai_0", DataType: telem.Float64T}
			bare = channel.Channel{Name: "ai_1", DataType: telem.Float64T}
			if err := errors.Join(
				w.Create(ctx, &data),
				w.Create(ctx, &bare),
			); err != nil {
				return err
			}
			channeltestutil.StageIndexFacts(ctx, tx, index.Key(), data.Key())
			channeltestutil.StageIndexFacts(ctx, tx, empty.Key(), bare.Key())
			return nil
		})).To(Succeed())
		writeTimed(ctx, node.Storage.TS, index.Key(), data.Key(), telem.SecondTS)
	})

	It("Should remove the records, keep the path of each, and keep the times of the "+
		"samples", func(ctx SpecContext) {
		Expect(retire(ctx, index.Key(), empty.Key())).To(Succeed())
		var left []channel.Channel
		Expect(svc.NewRetrieve().Entries(&left).Exec(ctx, node.DB)).To(Succeed())
		Expect(channel.KeysFromChannels(left)).
			To(ConsistOf(data.Key(), bare.Key()))
		Expect(channel.IndexFacts(ctx, node.DB)).
			To(HaveEach(HaveField("Index", BeZero())))
		Expect(retired(ctx)).To(Equal(map[channel.Key]channel.RetiredClock{
			index.Key(): {
				Key:   index.Key(),
				Path:  "daq.clock",
				Users: channel.Keys{data.Key()},
			},
			empty.Key(): {
				Key:   empty.Key(),
				Path:  "empty_time",
				Users: channel.Keys{bare.Key()},
			},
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
			"one when no channel can have the path or a program must not find it",
		func(ctx SpecContext, name, want string, stops bool) {
			// A v0.62 store can hold a channel that a create now refuses.
			index.Name = name
			index.Group = nil
			Expect(gorp.WrapWriter[channel.Key, *channel.Channel](node.DB).
				Set(ctx, &index)).To(Succeed())
			kept := channel.Channel{
				Name: "stands_in", DataType: telem.TimestampT, Virtual: true,
			}
			gone := make(map[channel.Key]string)
			Expect(inTx(ctx, func(w channel.Writer) error {
				if err := w.Create(ctx, &kept); err != nil {
					return err
				}
				if stops {
					gone[index.Key()] = MustSucceed(w.FreeName(ctx, index.Key(), nil))
				}
				return w.RetireIndexes(
					ctx,
					channel.Keys{index.Key()},
					map[channel.Key]channel.Key{index.Key(): kept.Key()},
					nil,
					nil,
					gone,
				)
			})).To(Succeed())
			var got channel.Channel
			Expect(svc.NewRetrieve().Where(channel.MatchKeys(kept.Key())).Entry(&got).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(got.Name).To(Equal(want))
			Expect(retired(ctx)[index.Key()].Path).To(Equal(name))
		},
		Entry("a name that a channel can have", "daq_time", "daq_time", false),
		Entry("the reserved name", "time", "time_2", false),
		Entry("a name that a stopped program uses", "daq_time", "daq_time_2", true),
	)

	DescribeTable(
		"Should give no channel a name that another one leaves",
		func(
			ctx SpecContext,
			first, second string,
			pairs int,
			goes, stops bool,
			want ...string,
		) {
			var (
				keys = make(channel.Keys, 0, 2*pairs)
				got  = make(channel.Keys, 0, 2*pairs)
				kept = make(map[channel.Key]channel.Key)
				gone = make(map[channel.Key]string)
				left = make(channel.Keys, 0, 2*pairs)
			)
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				for i := range pairs {
					g := group.Group{
						Name: fmt.Sprintf("pair_%d", i), Scope: resource.TypeChannel,
					}
					if err := groups.NewWriter(tx).Create(ctx, &g); err != nil {
						return err
					}
					in := &g.Key
					if pairs == 1 {
						in = nil
					}
					for j, name := range []string{first, second} {
						ch := channel.Channel{
							Name: fmt.Sprintf("clock_%d", j), Group: in,
							DataType: telem.TimestampT,
						}
						if err := w.Create(ctx, &ch); err != nil {
							return err
						}
						channeltestutil.StageIndexFacts(ctx, tx, ch.Key())
						// A v0.62 store can hold a name that a create now refuses.
						ch.Name = name
						if err := gorp.WrapWriter[channel.Key, *channel.Channel](tx).
							Set(ctx, &ch); err != nil {
							return err
						}
						if stops || j == 1 {
							left = append(left, ch.Key())
						}
						if !goes {
							got = append(got, ch.Key())
							continue
						}
						to := channel.Channel{
							Name: fmt.Sprintf("stands_in_%d", j), Group: in,
							DataType: telem.TimestampT, Virtual: true,
						}
						if err := w.Create(ctx, &to); err != nil {
							return err
						}
						keys, kept[ch.Key()] = append(keys, ch.Key()), to.Key()
						got = append(got, to.Key())
					}
				}
				for _, key := range left {
					gone[key] = MustSucceed(w.FreeName(ctx, key, nil))
				}
				return w.RetireIndexes(ctx, keys, kept, nil, nil, gone)
			})).To(Succeed())
			for i, key := range got {
				var ch channel.Channel
				Expect(svc.NewRetrieve().Where(channel.MatchKeys(key)).Entry(&ch).
					Exec(ctx, node.DB)).To(Succeed())
				Expect(ch.Name).To(Equal(want[i%2]))
			}
		},
		// One pair can pass by chance, since the order of a set is random.
		Entry("two that stay",
			"clock", "clock_2", 8, false, true, "clock_3", "clock_2_2"),
		Entry("two that go",
			"clock", "clock_2", 8, true, true, "clock_3", "clock_2_2"),
		// The name time is reserved only outside a folder.
		Entry("a reserved name that goes",
			"time", "time_2", 1, true, false, "time_3", "time_2_2"),
	)

	It(
		"Should give an index that stays its name of gone, after the promised names",
		func(
			ctx SpecContext,
		) {
			Expect(inTx(ctx, func(w channel.Writer) error {
				Expect(w.FreeName(ctx, index.Key(), nil)).To(Equal(index.Name + "_2"))
				name := MustSucceed(w.FreeName(
					ctx, index.Key(), set.New(index.Name+"_2", index.Name+"_4"),
				))
				return w.RetireIndexes(
					ctx, nil, nil, nil, nil, map[channel.Key]string{index.Key(): name},
				)
			})).To(Succeed())
			var got channel.Channel
			Expect(svc.NewRetrieve().Where(channel.MatchKeys(index.Key())).Entry(&got).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(got.Name).To(Equal(index.Name + "_3"))
		},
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
				w.RetireIndexes(ctx, channel.Keys{index.Key()}, nil, nil, nil, nil),
				failed,
			)
		})).To(MatchError(failed))
		Expect(retired(ctx)).To(BeEmpty())
		Expect(svc.CountLimited()).To(Equal(before))
		facts := MustSucceed(
			channel.IndexFactsOf(ctx, node.DB, channel.Keys{data.Key()}),
		)
		Expect(facts[data.Key()].Index).To(Equal(index.Key()))
	})

	It("Should fail when a record that refuses the delete still holds an index", func(
		ctx SpecContext,
	) {
		restricted := restrict(ctx, node.DB, index.Key())
		Expect(retire(ctx, index.Key())).To(MatchError(restricted))
		Expect(retired(ctx)).To(BeEmpty())
	})

	Describe("RecordExtra", func() {
		It("Should name the channel, with no copy to do", func(ctx SpecContext) {
			Expect(retire(ctx, index.Key())).To(Succeed())
			Expect(inTx(ctx, func(w channel.Writer) error {
				return w.RecordExtra(ctx, index.Key(), bare.Key())
			})).To(Succeed())
			Expect(retired(ctx)[index.Key()]).To(SatisfyAll(
				HaveField("Extra", HaveValue(Equal(bare.Key()))),
				HaveField("Copied", BeTrue()),
			))
		})

		It("Should write to a mirror table only", func(ctx SpecContext) {
			Expect(retire(ctx, index.Key())).To(Succeed())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(svc.NewWriter(tx).RecordExtra(ctx, index.Key(), bare.Key())).
					To(Succeed())
				Expect(gorp.ChangesOf(tx)).To(HaveExactElements(HaveField(
					"Record.Table", BeElementOf(channel.MirrorTables()),
				)))
				return nil
			})).To(Succeed())
		})

		It("Should fail for a channel that is no retired clock", func(
			ctx SpecContext,
		) {
			Expect(inTx(ctx, func(w channel.Writer) error {
				return w.RecordExtra(ctx, data.Key(), bare.Key())
			})).To(MatchError(query.ErrNotFound))
		})
	})

	Describe("CopyExtraTimes", func() {
		// mark removes the record of the index with key, and leaves the copy of its
		// stamps to CopyExtraTimes.
		mark := func(ctx SpecContext, key channel.Key) (extra channel.Channel) {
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
				return w.RetireIndexes(
					ctx,
					channel.Keys{key},
					nil,
					map[channel.Key]channel.Key{key: extra.Key()},
					set.New(key),
					nil,
				)
			})).To(Succeed())
			return extra
		}
		// keep marks the index with key and makes the copy.
		keep := func(ctx SpecContext, key channel.Key) channel.Channel {
			GinkgoHelper()
			extra := mark(ctx, key)
			Expect(svc.CopyExtraTimes(ctx)).To(Succeed())
			return extra
		}
		// owed returns the channel that the stamps of the clock with key are still to
		// be copied to, or nil.
		owed := func(ctx SpecContext, key channel.Key) *channel.Key {
			GinkgoHelper()
			clocks := MustSucceed(channel.RetiredClocks(ctx, node.DB))
			Expect(clocks).To(HaveKey(key))
			if c := clocks[key]; c.CopyOwed() {
				return c.Extra
			}
			return nil
		}
		marks := []telem.TimeStamp{5 * telem.SecondTS, 7 * telem.SecondTS}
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
		// stamp writes a sample at each of seconds to the timestamp channel with ch.
		stamp := func(ctx SpecContext, ch channel.Key, seconds ...telem.TimeStamp) {
			GinkgoHelper()
			key := uint32(ch)
			start := seconds[0] * telem.SecondTS
			Expect(commitFrame(ctx, node.Storage.TS, key, start, telem.UnaryFrame(
				key, telem.NewSeriesSecondsTSV(seconds...),
			))).To(Succeed())
		}

		// failCopy makes the copy of the stamps of index to bare fail: storage refuses
		// a copy to a channel that holds other samples.
		failCopy := func(ctx SpecContext) {
			GinkgoHelper()
			keys := []cesium.ChannelKey{uint32(empty.Key()), uint32(bare.Key())}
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
				telem.NewSeriesSecondsTSV(1), telem.NewSeriesV(1.0),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(inTx(ctx, func(w channel.Writer) error {
				return w.RetireIndexes(
					ctx,
					channel.Keys{index.Key()},
					nil,
					map[channel.Key]channel.Key{index.Key(): bare.Key()},
					set.New(index.Key()),
					nil,
				)
			})).To(Succeed())
			Expect(svc.CopyExtraTimes(ctx)).To(Succeed())
		}

		BeforeEach(func(ctx SpecContext) {
			// Two stamps with no sample of data: event marks.
			stamp(ctx, index.Key(), 5, 7)
		})

		It("Should copy the stamps that no channel uses to a channel beside the index",
			func(ctx SpecContext) {
				extra := keep(ctx, index.Key())
				var stored channel.Channel
				Expect(svc.NewRetrieve().Where(channel.MatchKeys(extra.Key())).
					Entry(&stored).Exec(ctx, node.DB)).To(Succeed())
				Expect(stored).To(Equal(extra))
				Expect(stored).To(SatisfyAll(
					HaveField("Name", "clock_extra"),
					HaveField("Group", HaveValue(Equal(folder))),
					HaveField("DataType", telem.TimestampT),
					HaveField("Virtual", BeFalse()),
				))
				Expect(stampsOf(ctx, extra.Key())).To(Equal(marks))
				samples, _ := read(ctx)
				Expect(samples).To(Equal([]float64{1, 2, 3}))
				Expect(owed(ctx, index.Key())).To(BeNil())
				Expect(retired(ctx)[index.Key()]).To(SatisfyAll(
					HaveField("Extra", HaveValue(Equal(extra.Key()))),
					HaveField("Copied", BeTrue()),
				))
			},
		)

		It("Should make a copy once", func(ctx SpecContext) {
			extra := keep(ctx, index.Key())
			// The stamps of the deleted samples then time no channel either.
			Expect(node.Framer.DeleteTimeRange(
				ctx, channel.Keys{data.Key()}, telem.TimeRangeMax,
			)).To(Succeed())
			Expect(svc.Close()).To(Succeed())
			svc = open(ctx)
			Expect(svc.CopyExtraTimes(ctx)).To(Succeed())
			Expect(stampsOf(ctx, extra.Key())).To(Equal(marks))
		})

		It("Should copy nothing to the channel of an index that is not in owed", func(
			ctx SpecContext,
		) {
			var extra channel.Channel
			Expect(inTx(ctx, func(w channel.Writer) error {
				var err error
				if extra, err = w.CreateExtra(ctx, index.Key()); err != nil {
					return err
				}
				return w.RetireIndexes(
					ctx,
					channel.Keys{index.Key()},
					nil,
					map[channel.Key]channel.Key{index.Key(): extra.Key()},
					nil,
					nil,
				)
			})).To(Succeed())
			Expect(retired(ctx)[index.Key()]).To(SatisfyAll(
				HaveField("Extra", HaveValue(Equal(extra.Key()))),
				HaveField("Copied", BeTrue()),
			))
			Expect(svc.CopyExtraTimes(ctx)).To(Succeed())
			Expect(stampsOf(ctx, extra.Key())).To(BeEmpty())
		})

		It("Should forget a clock with a copy when storage and its channels are gone",
			func(ctx SpecContext) {
				keep(ctx, index.Key())
				Expect(inTx(ctx, func(w channel.Writer) error {
					return w.Delete(ctx, data.Key(), false)
				})).To(Succeed())
				// The first start deletes the storage. Once its files are gone, the
				// next one deletes the entry.
				Expect(svc.Close()).To(Succeed())
				svc = open(ctx)
				Eventually(node.Storage.TS.Keys).
					ShouldNot(ContainElement(HaveField("Key", uint32(index.Key()))))
				Expect(svc.Close()).To(Succeed())
				svc = open(ctx)
				Expect(retired(ctx)).ToNot(HaveKey(index.Key()))
			},
		)

		It("Should keep the copy when the last channel of the index goes", func(
			ctx SpecContext,
		) {
			extra := keep(ctx, index.Key())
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
			extra := keep(ctx, index.Key())
			Expect(extra.Name).To(Equal("clock_extra_2"))
		})

		It("Should make a channel at the top of the project of the index", func(
			ctx SpecContext,
		) {
			projects := MustOpen(project.OpenService(
				ctx, project.ServiceConfig{DB: node.DB},
			))
			stand := project.Project{Name: "stand_3"}
			var extra channel.Channel
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
				if err = projects.NewWriter(tx).Create(ctx, &stand); err != nil {
					return err
				}
				w := svc.NewWriter(tx)
				clock := channel.Channel{
					Name: "clock", DataType: telem.TimestampT, Project: &stand.Key,
				}
				if err = w.Create(ctx, &clock); err != nil {
					return err
				}
				extra, err = w.CreateExtra(ctx, clock.Key())
				return err
			})).To(Succeed())
			Expect(extra.Name).To(Equal("clock_extra"))
			Expect(extra.Project).To(HaveValue(Equal(stand.Key)))
			Expect(extra.Group).To(BeNil())
		})

		It("Should make a channel with no samples for an index with no such stamp",
			func(ctx SpecContext) {
				extra := keep(ctx, empty.Key())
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
				if uint32(count) > full {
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

		It("Should copy nothing when the transaction fails", func(ctx SpecContext) {
			failed := errors.New("a later step failed")
			var lost channel.Channel
			Expect(inTx(ctx, func(w channel.Writer) error {
				var err error
				if lost, err = w.CreateExtra(ctx, index.Key()); err != nil {
					return err
				}
				return errors.Join(w.RetireIndexes(
					ctx,
					channel.Keys{index.Key()},
					nil,
					map[channel.Key]channel.Key{index.Key(): lost.Key()},
					set.New(index.Key()),
					nil,
				), failed)
			})).To(MatchError(failed))
			Expect(svc.CopyExtraTimes(ctx)).To(Succeed())
			Expect(node.Storage.TS.Keys()).ToNot(ContainElement(liveKey(lost.Key())))
			Expect(stampsOf(ctx, keep(ctx, index.Key()).Key())).To(Equal(marks))
		})

		It("Should make the copy at the next start after a crash before it", func(
			ctx SpecContext,
		) {
			extra := mark(ctx, index.Key())
			Expect(owed(ctx, index.Key())).To(HaveValue(Equal(extra.Key())))
			Expect(svc.Close()).To(Succeed())
			svc = open(ctx)
			Expect(owed(ctx, index.Key())).To(HaveValue(Equal(extra.Key())))
			Expect(svc.CopyExtraTimes(ctx)).To(Succeed())
			Expect(owed(ctx, index.Key())).To(BeNil())
			Expect(stampsOf(ctx, extra.Key())).To(Equal(marks))
		})

		DescribeTable("Should finish a copy that a crash ended, with no stamp twice",
			func(ctx SpecContext, copied ...telem.TimeStamp) {
				extra := mark(ctx, index.Key())
				stamp(ctx, extra.Key(), copied...)
				Expect(svc.Close()).To(Succeed())
				svc = open(ctx)
				Expect(svc.CopyExtraTimes(ctx)).To(Succeed())
				Expect(owed(ctx, index.Key())).To(BeNil())
				Expect(stampsOf(ctx, extra.Key())).To(Equal(marks))
				Expect(svc.CopyExtraTimes(ctx)).To(Succeed())
				Expect(stampsOf(ctx, extra.Key())).To(Equal(marks))
			},
			Entry("a part of the copy", telem.TimeStamp(5)),
			Entry(
				"the whole copy, before its mark",
				telem.TimeStamp(5), telem.TimeStamp(7),
			),
		)

		It("Should leave the copy to do when its context ends", func(ctx SpecContext) {
			extra := mark(ctx, index.Key())
			ended, cancel := context.WithCancel(ctx)
			cancel()
			Expect(svc.CopyExtraTimes(ended)).To(MatchError(context.Canceled))
			Expect(owed(ctx, index.Key())).To(HaveValue(Equal(extra.Key())))
		})

		It("Should warn of a copy that fails, and keep its times until it is made",
			func(ctx SpecContext) {
				StartRun(svc.Run)
				failCopy(ctx)
				Expect(owed(ctx, index.Key())).To(HaveValue(Equal(bare.Key())))
				warning := MustSucceed(
					storedStatus(ctx, node.DB, "channel_extra_times"),
				)
				Expect(warning).To(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField(
						"Message", "Failed to copy the times of old time channels",
					),
					HaveField("Description", SatisfyAll(
						ContainSubstring("takes no writes and no deletes until"),
						ContainSubstring("`daq.clock`: "),
						HaveSuffix(". Start the Core again to copy them."),
					)),
				))
				Expect(inTx(ctx, func(w channel.Writer) error {
					return w.Delete(ctx, data.Key(), false)
				})).To(Succeed())
				Eventually(node.Storage.TS.Keys).
					ShouldNot(ContainElement(liveKey(data.Key())))
				Expect(node.Storage.TS.Keys()).To(ContainElement(liveKey(index.Key())))
			},
		)

		It("Should refuse the channel of a copy that failed, until it is made", func(
			ctx SpecContext,
		) {
			Expect(svc.CheckOwedTimes(bare.Key())).To(Succeed())
			failCopy(ctx)
			refused := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"channel <%d>: old times of `daq.clock` are not copied to this channel "+
						"yet. Start the Core again to copy them",
					bare.Key(),
				)),
			)
			Expect(svc.CheckOwedTimes(data.Key(), bare.Key())).To(refused)
			Expect(svc.CheckOwedTimes(data.Key(), index.Key())).To(Succeed())
			Expect(inTx(ctx, func(w channel.Writer) error {
				return w.Delete(ctx, bare.Key(), false)
			})).To(refused)
			Expect(gorp.NewUpdate[channel.Key, *channel.RetiredClock]().
				Where(gorp.MatchKeys[channel.Key, *channel.RetiredClock](index.Key())).
				Change(func(
					_ gorp.Context, c *channel.RetiredClock,
				) *channel.RetiredClock {
					c.Copied = true
					return c
				}).Exec(ctx, node.DB)).To(Succeed())
			Expect(svc.CopyExtraTimes(ctx)).To(Succeed())
			Expect(svc.CheckOwedTimes(bare.Key())).To(Succeed())
		})

		DescribeTable("Should copy each stamp after a delete of samples over it",
			func(ctx SpecContext, tr telem.TimeRange) {
				extra := mark(ctx, index.Key())
				Expect(node.Framer.DeleteTimeRange(
					ctx, channel.Keys{data.Key()}, tr,
				)).To(Succeed())
				Expect(svc.CopyExtraTimes(ctx)).To(Succeed())
				Expect(stampsOf(ctx, extra.Key())).To(ContainElements(marks))
			},
			Entry("a part of the samples", telem.TimeRange{
				Start: 3 * telem.SecondTS, End: 6 * telem.SecondTS,
			}),
			Entry("all samples", telem.TimeRangeMax),
		)

		It("Should fail for an index with no record", func(ctx SpecContext) {
			Expect(inTx(ctx, func(w channel.Writer) error {
				missing := bare.Key() + 100
				Expect(w.ExtraName(ctx, missing)).Error().
					To(MatchError(query.ErrNotFound))
				Expect(w.CreateExtra(ctx, missing)).Error().
					To(MatchError(query.ErrNotFound))
				Expect(w.FreeName(ctx, missing, nil)).Error().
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
			Expect(inTx(ctx, func(w channel.Writer) error {
				return w.Delete(ctx, bare.Key(), false)
			})).To(Succeed())
			Expect(svc.Close()).To(Succeed())
			svc = open(ctx)
			Expect(retired(ctx)).To(HaveLen(1))
			Expect(retired(ctx)).To(HaveKey(index.Key()))
			samples, _ := read(ctx)
			Expect(samples).To(HaveLen(3))
		})
})

var _ = Describe("Users of a retired clock", func() {
	const (
		first distchannel.LocalKey = iota + 901
		second
		dataC
		dataA
		dataB
	)
	var (
		n   testutil.Node
		cfg channel.ServiceConfig
		svc *channel.Service
	)
	key := func(local distchannel.LocalKey) channel.Key {
		return distchannel.NewKey(n.Identity.HostKey, local)
	}
	stored := func(name string, local, index distchannel.LocalKey) v1.Channel {
		ch := v1.Channel{
			Name:        name,
			Leaseholder: n.Identity.HostKey,
			LocalKey:    local,
			LocalIndex:  index,
			DataType:    telem.Float64T,
		}
		if local == index {
			ch.IsIndex, ch.DataType = true, telem.TimestampT
		}
		return ch
	}
	open := func(ctx SpecContext) {
		GinkgoHelper()
		svc = MustSucceed(channel.OpenService(ctx, cfg))
	}
	restart := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(svc.Close()).To(Succeed())
		open(ctx)
	}
	// upgrade opens the service on channels, and retires the indexes with locals.
	upgrade := func(
		ctx SpecContext,
		locals []distchannel.LocalKey,
		channels ...v1.Channel,
	) {
		GinkgoHelper()
		createV062(ctx, n.DB, channels...)
		cfg, _ = serviceConfig(ctx, n, n.DB)
		open(ctx)
		DeferCleanup(func() { Expect(svc.Close()).To(Succeed()) })
		keys := make(channel.Keys, len(locals))
		for i, l := range locals {
			keys[i] = key(l)
		}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).RetireIndexes(ctx, keys, nil, nil, nil, nil)
		})).To(Succeed())
	}
	remove := func(ctx SpecContext, local distchannel.LocalKey) {
		GinkgoHelper()
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, key(local), false)
		})).To(Succeed())
	}
	retired := func(ctx SpecContext) map[channel.Key]channel.RetiredClock {
		GinkgoHelper()
		return MustSucceed(channel.RetiredClocks(ctx, n.DB))
	}
	// write commits three samples of data on the clock index.
	write := func(ctx SpecContext, index, data distchannel.LocalKey) {
		GinkgoHelper()
		writeTimed(ctx, n.Storage.TS, key(index), key(data), telem.SecondTS)
	}
	BeforeEach(func(ctx SpecContext) { n = testutil.NewNode(ctx) })

	It("Should hold the data channels of each index in rising order of key",
		func(ctx SpecContext) {
			upgrade(
				ctx,
				[]distchannel.LocalKey{first, second},
				stored("clock", first, first),
				stored("other", second, second),
				stored("b", dataB, first),
				stored("a", dataA, second),
				stored("c", dataC, first),
			)
			Expect(retired(ctx)).To(Equal(map[channel.Key]channel.RetiredClock{
				key(first): {
					Key:   key(first),
					Path:  "clock",
					Users: channel.Keys{key(dataC), key(dataB)},
				},
				key(second): {
					Key:   key(second),
					Path:  "other",
					Users: channel.Keys{key(dataA)},
				},
			}))
		},
	)

	It("Should hold a channel that moved to another index under its last one only",
		func(ctx SpecContext) {
			write(ctx, first, dataA)
			upgrade(
				ctx,
				[]distchannel.LocalKey{first, second},
				stored("clock", first, first),
				stored("other", second, second),
				stored("a", dataA, second),
				stored("b", dataB, first),
			)
			clocks := retired(ctx)
			Expect(clocks[key(first)].Users).To(Equal([]channel.Key{key(dataB)}))
			Expect(clocks[key(second)].Users).To(Equal([]channel.Key{key(dataA)}))
		},
	)

	It("Should write an entry with RecordUsers for each index that times a channel, "+
		"and change no channel", func(ctx SpecContext) {
		createV062(
			ctx,
			n.DB,
			stored("clock", first, first),
			stored("other", second, second),
			stored("a", dataA, first),
		)
		cfg, _ = serviceConfig(ctx, n, n.DB)
		open(ctx)
		DeferCleanup(func() { Expect(svc.Close()).To(Succeed()) })
		before := MustSucceed(channel.IndexFacts(ctx, n.DB))
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				RecordUsers(ctx, channel.Keys{key(first), key(second)})
		})).To(Succeed())
		Expect(retired(ctx)).To(Equal(map[channel.Key]channel.RetiredClock{
			key(first): {
				Key:   key(first),
				Path:  "clock",
				Users: channel.Keys{key(dataA)},
			},
		}))
		Expect(channel.IndexFacts(ctx, n.DB)).To(Equal(before))
	})

	It("Should keep the list when a data channel is deleted", func(ctx SpecContext) {
		upgrade(
			ctx,
			[]distchannel.LocalKey{first},
			stored("clock", first, first),
			stored("a", dataA, first),
			stored("b", dataB, first),
		)
		want := retired(ctx)
		Expect(want[key(first)].Users).
			To(Equal([]channel.Key{key(dataA), key(dataB)}))
		remove(ctx, dataA)
		restart(ctx)
		Expect(retired(ctx)).To(Equal(want))
	})

	It("Should keep the entry of a clock with no samples until its last data channel "+
		"is deleted", func(ctx SpecContext) {
		upgrade(
			ctx,
			[]distchannel.LocalKey{first},
			stored("clock", first, first),
			stored("a", dataA, first),
			stored("b", dataB, first),
		)
		Expect(retired(ctx)).To(HaveKey(key(first)))
		restart(ctx)
		restart(ctx)
		Expect(retired(ctx)).To(HaveKey(key(first)))
		remove(ctx, dataB)
		restart(ctx)
		Expect(retired(ctx)).To(HaveKey(key(first)))
		remove(ctx, dataA)
		restart(ctx)
		Expect(retired(ctx)).To(BeEmpty())
	})

	It("Should delete the entry of a clock with no users and no samples at the next "+
		"start", func(ctx SpecContext) {
		upgrade(
			ctx,
			[]distchannel.LocalKey{first},
			stored("clock", first, first),
			stored("a", dataA, 0),
		)
		Expect(retired(ctx)).To(HaveKey(key(first)))
		restart(ctx)
		Expect(retired(ctx)).To(BeEmpty())
	})

	It("Should still name the data of a lost channel on a clock with no samples",
		func(ctx SpecContext) {
			// The record of b and the one of its clock are gone. The entry of first
			// stays for a.
			write(ctx, second, dataB)
			upgrade(
				ctx,
				[]distchannel.LocalKey{first},
				stored("clock", first, first),
				stored("a", dataA, first),
			)
			restart(ctx)
			Expect(retired(ctx)).To(HaveKey(key(first)))
			st := MustSucceed(storedStatus(ctx, n.DB, "channel_kept_data"))
			Expect(st.Description).To(ContainSubstring(key(dataB).String()))
		},
	)
})
