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

	DescribeTable("Should refuse an edit of the origin",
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
		Entry("a remove", channel.NewRemoveAction(channel.RemovePayload{
			Path: []string{"origin"},
		})),
	)

	reduce := func(value bool) channel.Action {
		return channel.NewSetAction(channel.SetPayload{
			Path: []string{"reduced"}, Value: value,
		})
	}
	apply := func(ctx context.Context, key channel.Key, act channel.Action) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, act)
			return err
		})
	}

	It("Should note once that a copy held averages, and never take it back", func(
		ctx SpecContext,
	) {
		ch := MustSucceed(create(ctx, &channel.Origin{Core: uuid.New(), Channel: 7}))
		Expect(ch.Reduced).To(BeFalse())
		Expect(apply(ctx, ch.Key(), reduce(true))).To(Succeed())
		Expect(apply(ctx, ch.Key(), reduce(true))).To(Succeed())
		Expect(apply(ctx, ch.Key(), reduce(false))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("reduced: cannot be taken back")),
		))
		var stored channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(ch.Key())).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Reduced).To(BeTrue())
	})

	It("Should refuse the note for a channel that is no copy", func(ctx SpecContext) {
		refused := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("reduced: must be false")),
		)
		ch := MustSucceed(create(ctx, nil))
		Expect(apply(ctx, ch.Key(), reduce(true))).To(refused)
		made := channel.Channel{
			Name: UniqueChannelName(), DataType: telem.Float32T, Reduced: true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &made)
		})).To(refused)
	})
})
