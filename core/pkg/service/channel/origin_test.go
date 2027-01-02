// Copyright 2027 Synnax Labs, Inc.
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
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Origin", Ordered, func() {
	var (
		db  *gorp.DB
		svc *channel.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		dist := testutil.NewNode(ctx)
		db, svc = dist.DB, openService(ctx, dist)
	})
	create := func(ctx context.Context, origin *channel.Origin) (channel.Channel, error) {
		ch := channel.Channel{
			Name: UniqueChannelName(), DataType: telem.Float32T, Origin: origin,
		}
		if err := db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		}); err != nil {
			return channel.Channel{}, err
		}
		return ch, nil
	}

	It("Should refuse a second copy of one channel", func(ctx SpecContext) {
		origin := channel.Origin{Core: uuid.New(), Channel: 7}
		MustSucceed(create(ctx, &origin))
		Expect(create(ctx, &origin)).Error().
			To(MatchError(query.ErrUniqueViolation))
	})

	It("Should accept copies of one key from two Cores", func(ctx SpecContext) {
		MustSucceed(create(ctx, &channel.Origin{Core: uuid.New(), Channel: 7}))
		MustSucceed(create(ctx, &channel.Origin{Core: uuid.New(), Channel: 7}))
	})

	It("Should accept many channels with no origin", func(ctx SpecContext) {
		MustSucceed(create(ctx, nil))
		MustSucceed(create(ctx, nil))
	})

	It("Should accept a new copy after the first one is deleted", func(
		ctx SpecContext,
	) {
		origin := channel.Origin{Core: uuid.New(), Channel: 7}
		first := MustSucceed(create(ctx, &origin))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, first.Key(), false)
		})).To(Succeed())
		MustSucceed(create(ctx, &origin))
	})

	It("Should keep the origin when a create finds the channel by its name", func(
		ctx SpecContext,
	) {
		ch := MustSucceed(create(ctx, &channel.Origin{Core: uuid.New(), Channel: 7}))
		again := channel.Channel{
			Name:     ch.Name,
			DataType: ch.DataType,
			Origin:   &channel.Origin{Core: uuid.New(), Channel: 8},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				Create(ctx, &again, channel.RetrieveIfNameExists())
		})).To(Succeed())
		Expect(again.Key()).To(Equal(ch.Key()))
		Expect(again.Origin).To(Equal(ch.Origin))
	})

	It("Should match only the channels that were copied from the Core", func(
		ctx SpecContext,
	) {
		core := uuid.New()
		a := MustSucceed(create(ctx, &channel.Origin{Core: core, Channel: 7}))
		b := MustSucceed(create(ctx, &channel.Origin{Core: core, Channel: 8}))
		MustSucceed(create(ctx, &channel.Origin{Core: uuid.New(), Channel: 9}))
		MustSucceed(create(ctx, nil))
		var got []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchOriginCore(core)).
			Entries(&got).
			Exec(ctx, db)).To(Succeed())
		Expect(channel.KeysFromChannels(got)).To(ConsistOf(a.Key(), b.Key()))
	})

	DescribeTable(
		"Should refuse an edit of the origin",
		func(ctx SpecContext, act channel.Action) {
			ch := MustSucceed(create(
				ctx, &channel.Origin{Core: uuid.New(), Channel: 7},
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(ctx, ch.Key(), act)
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("origin")),
			))
		},
		Entry("a set", channel.NewSetAction(channel.SetPayload{
			Path: []string{"origin"},
			Value: map[string]any{
				"core": "7f4c1c5e-6a3e-4a55-9a58-1d5c1a7f1c11", "channel": 8,
			},
		})),
		Entry(
			"a remove",
			channel.NewRemoveAction(channel.RemovePayload{Key: "origin"}),
		),
	)

	set := func(field string, value any) channel.Action {
		return channel.NewSetAction(channel.SetPayload{
			Path: []string{"origin", field}, Value: value,
		})
	}
	apply := func(ctx context.Context, key channel.Key, act channel.Action) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, act)
			return err
		})
	}
	originOf := func(ctx context.Context, key channel.Key) channel.Origin {
		GinkgoHelper()
		var stored channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		return *stored.Origin
	}

	DescribeTable("Should refuse a second copy, whatever it says of its samples",
		func(ctx SpecContext, second channel.Origin) {
			second.Core, second.Channel = uuid.New(), 7
			MustSucceed(create(ctx, &channel.Origin{Core: second.Core, Channel: 7}))
			Expect(create(ctx, &second)).Error().
				To(MatchError(query.ErrUniqueViolation))
		},
		Entry("averages", channel.Origin{Reduced: true}),
		Entry("a rate", channel.Origin{Rate: new(telem.Rate(10))}),
	)

	It("Should refuse a second copy once the first one got a rate", func(
		ctx SpecContext,
	) {
		origin := channel.Origin{Core: uuid.New(), Channel: 7}
		first := MustSucceed(create(ctx, &origin))
		Expect(apply(ctx, first.Key(), set("rate", 10))).To(Succeed())
		Expect(create(ctx, &origin)).Error().
			To(MatchError(query.ErrUniqueViolation))
	})

	It("Should note once that a copy held averages, and never take it back", func(
		ctx SpecContext,
	) {
		ch := MustSucceed(create(ctx, &channel.Origin{Core: uuid.New(), Channel: 7}))
		Expect(ch.Origin.Reduced).To(BeFalse())
		Expect(apply(ctx, ch.Key(), set("reduced", true))).To(Succeed())
		Expect(apply(ctx, ch.Key(), set("reduced", true))).To(Succeed())
		Expect(apply(ctx, ch.Key(), set("reduced", false))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("origin.reduced: cannot be taken back")),
		))
		Expect(originOf(ctx, ch.Key())).To(Equal(channel.Origin{
			Core: ch.Origin.Core, Channel: 7, Reduced: true,
		}))
	})

	It("Should keep the lowest rate that a copy ever got", func(ctx SpecContext) {
		ch := MustSucceed(create(ctx, &channel.Origin{Core: uuid.New(), Channel: 7}))
		Expect(apply(ctx, ch.Key(), set("rate", 10))).To(Succeed())
		Expect(apply(ctx, ch.Key(), set("rate", 0.5))).To(Succeed())
		refused := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("origin.rate: can only go down")),
		)
		Expect(apply(ctx, ch.Key(), set("rate", 10))).To(refused)
		Expect(apply(ctx, ch.Key(), channel.NewRemoveAction(channel.RemovePayload{
			Path: []string{"origin"}, Key: "rate",
		}))).To(refused)
		Expect(originOf(ctx, ch.Key()).Rate).To(HaveValue(Equal(telem.Rate(0.5))))
	})

	DescribeTable("Should refuse a rate at which no sample comes",
		func(ctx SpecContext, rate telem.Rate) {
			Expect(create(ctx, &channel.Origin{
				Core: uuid.New(), Channel: 7, Rate: &rate,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("rate")),
			))
		},
		Entry("zero", telem.Rate(0)),
		Entry("below zero", telem.Rate(-1)),
		Entry("no number", telem.Rate(math.NaN())),
		Entry("without end", telem.Rate(math.Inf(1))),
	)

	DescribeTable("Should refuse an edit that makes a copy of another channel",
		func(ctx SpecContext, field string, value any) {
			ch := MustSucceed(create(
				ctx, &channel.Origin{Core: uuid.New(), Channel: 7},
			))
			Expect(apply(ctx, ch.Key(), set(field, value))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("origin: is set by a create only")),
			))
		},
		Entry("of another Core", "core", "7f4c1c5e-6a3e-4a55-9a58-1d5c1a7f1c11"),
		Entry("of another key", "channel", 8),
	)

	DescribeTable("Should refuse to note the samples of a channel that is no copy",
		func(ctx SpecContext, field string, value any) {
			ch := MustSucceed(create(ctx, nil))
			Expect(apply(ctx, ch.Key(), set(field, value))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("origin")),
			))
		},
		Entry("averages", "reduced", true),
		Entry("a rate", "rate", 10),
	)
})
