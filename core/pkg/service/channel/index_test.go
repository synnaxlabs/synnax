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
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Index facts", func() {
	var (
		db    *gorp.DB
		index = channel.Channel{
			RawKey:   distchannel.NewKey(1, 1),
			Handle:   "daq_time",
			DataType: telem.TimestampT,
		}
		data = channel.Channel{
			RawKey:   distchannel.NewKey(1, 2),
			Handle:   "ai_0",
			DataType: telem.Float64T,
		}
		virtual = channel.Channel{
			RawKey:   distchannel.NewKey(1, 3),
			Handle:   "calc_time",
			DataType: telem.TimestampT,
			Virtual:  true,
		}
		plain = channel.Channel{
			RawKey:   distchannel.NewKey(1, 4),
			Handle:   "ai_1",
			DataType: telem.Float64T,
		}
	)
	facts := map[channel.Key]channel.IndexFact{
		index.Key(): {
			Key:     index.Key(),
			Handle:  index.Handle,
			Index:   index.Key(),
			IsIndex: true,
		},
		data.Key(): {Key: data.Key(), Handle: data.Handle, Index: index.Key()},
		virtual.Key(): {
			Key:     virtual.Key(),
			Handle:  virtual.Handle,
			Index:   virtual.Key(),
			IsIndex: true,
			Virtual: true,
		},
		plain.Key(): {Key: plain.Key(), Handle: plain.Handle},
	}
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).
			Set(ctx, &index, &data, &virtual, &plain)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			channeltestutil.StageIndexFacts(ctx, tx, index.Key(), data.Key())
			channeltestutil.StageIndexFacts(ctx, tx, virtual.Key())
			return nil
		})).To(Succeed())
	})

	Describe("IndexFacts", func() {
		It("Should return the fact of every channel", func(ctx SpecContext) {
			Expect(channel.IndexFacts(ctx, db)).To(Equal(facts))
		})
		It("Should read the writes of its transaction", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				channeltestutil.StageIndexFacts(ctx, tx, index.Key(), plain.Key())
				Expect(MustSucceed(channel.IndexFacts(ctx, tx))[plain.Key()].Index).
					To(Equal(index.Key()))
				return nil
			})).To(Succeed())
		})
	})

	Describe("IndexFactsOf", func() {
		It("Should return the facts of the keys that exist", func(ctx SpecContext) {
			keys := channel.Keys{data.Key(), distchannel.NewKey(1, 99)}
			Expect(channel.IndexFactsOf(ctx, db, keys)).
				To(Equal(map[channel.Key]channel.IndexFact{data.Key(): facts[data.Key()]}))
		})
		It("Should return no fact for no keys", func(ctx SpecContext) {
			Expect(channel.IndexFactsOf(ctx, db, nil)).To(BeEmpty())
		})
	})

	Describe("ClearIndexFacts", func() {
		It("Should clear the facts of its keys alone", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channel.ClearIndexFacts(
					ctx,
					tx,
					channel.Keys{data.Key(), virtual.Key(), distchannel.NewKey(1, 99)},
				)
			})).To(Succeed())
			Expect(
				channel.IndexFacts(ctx, db),
			).To(Equal(map[channel.Key]channel.IndexFact{
				index.Key(): facts[index.Key()],
				data.Key():  {Key: data.Key(), Handle: data.Handle},
				virtual.Key(): {
					Key:     virtual.Key(),
					Handle:  virtual.Handle,
					Virtual: true,
				},
				plain.Key(): facts[plain.Key()],
			}))
		})
		It("Should change nothing for no keys", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channel.ClearIndexFacts(ctx, tx, nil)
			})).To(Succeed())
			Expect(channel.IndexFacts(ctx, db)).To(Equal(facts))
		})
	})
})
