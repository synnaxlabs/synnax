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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a kill between the copy of extra times and its mark", func() {
	// The copy is durable before the record says so. A kill in between leaves a whole
	// copy that the record still owes, and the next start makes it again.
	It("Should add no time twice and mark the copy at the next start", func(
		ctx SpecContext,
	) {
		var (
			node               = testutil.NewNode(ctx)
			cfg, _             = serviceConfig(ctx, node, node.DB)
			svc                = MustSucceed(channel.OpenService(ctx, cfg))
			clock, data, extra channel.Channel
		)
		DeferCleanup(func() { Expect(svc.Close()).To(Succeed()) })
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			clock = channel.Channel{Name: "clock", DataType: telem.TimestampT}
			data = channel.Channel{Name: "ai_0", DataType: telem.Float64T}
			if err := errors.Join(
				w.Create(ctx, &clock), w.Create(ctx, &data),
			); err != nil {
				return err
			}
			StageIndexFacts(ctx, tx, clock.Key(), data.Key())
			return nil
		})).To(Succeed())

		write := func(start telem.TimeStamp, fr telem.Frame[cesium.ChannelKey]) {
			GinkgoHelper()
			keys := fr.KeysSlice()
			types := make(map[cesium.ChannelKey]telem.DataType, len(keys))
			for key, s := range fr.Entries() {
				types[key] = s.DataType
			}
			w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    uint32(clock.Key()),
				Types:    types,
				Start:    start,
			}))
			MustSucceed2(w.Write(ctx, fr, nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		write(telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{uint32(clock.Key()), uint32(data.Key())},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV(1.0, 2.0, 3.0),
			},
		))
		write(5*telem.SecondTS, telem.UnaryFrame(
			uint32(clock.Key()), telem.NewSeriesSecondsTSV(5, 7),
		))

		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			var err error
			if extra, err = w.CreateExtra(ctx, clock.Key()); err != nil {
				return err
			}
			return w.RetireIndexes(
				ctx,
				channel.Keys{clock.Key()},
				nil,
				map[channel.Key]channel.Key{clock.Key(): extra.Key()},
				set.New(clock.Key()),
				nil,
			)
		})).To(Succeed())

		expectCopy := func() {
			GinkgoHelper()
			Expect(svc.CopyExtraTimes(ctx)).To(Succeed())
			clocks := MustSucceed(channel.RetiredClocks(ctx, node.DB))
			Expect(clocks[clock.Key()].Copied).To(BeTrue())
			it := MustSucceed(node.Framer.OpenIterator(ctx, iterator.Config{
				Keys: channel.Keys{extra.Key()}, Bounds: telem.TimeRangeMax,
			}))
			defer func() { Expect(it.Close()).To(Succeed()) }()
			var got []telem.TimeStamp
			for ok := it.SeekFirst() && it.Next(iterator.AutoSpan); ok; ok = it.Next(
				iterator.AutoSpan,
			) {
				for _, s := range it.Value().Get(extra.Key()).Series {
					got = append(got, s.Unmarshal[telem.TimeStamp]()...)
				}
			}
			Expect(got).To(Equal([]telem.TimeStamp{
				5 * telem.SecondTS, 7 * telem.SecondTS,
			}))
		}
		expectCopy()

		// The kill: the copy is in storage, and the record does not have its mark.
		Expect(gorp.NewUpdate[channel.Key, *channel.RetiredClock]().
			Where(gorp.MatchKeys[channel.Key, *channel.RetiredClock](clock.Key())).
			Change(func(_ gorp.Context, c *channel.RetiredClock) *channel.RetiredClock {
				c.Copied = false
				return c
			}).Exec(ctx, node.DB)).To(Succeed())
		Expect(svc.Close()).To(Succeed())
		svc = MustSucceed(channel.OpenService(ctx, cfg))
		expectCopy()
	})
})
