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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Retrieve", Ordered, func() {
	var x fixture
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		x = openFixture(ctx)
	})

	DescribeTable(
		"Should name the missing key in the error for",
		func(ctx SpecContext, k channel.Key, message string) {
			var found []channel.Channel
			Expect(x.svc.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Entries(&found).
				Exec(ctx, x.db)).To(SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry(
			"a key that no channel has",
			channel.Key(435),
			"Channels with keys [435] not found",
		),
		Entry("the zero key", channel.Key(0), "Channels with keys [0] not found"),
	)

	It("Should filter channels by a search term", func(ctx SpecContext) {
		x.createIn(ctx, "a_completely_different_name", nil)
		x.createIn(ctx, "catalina", nil)
		var found []channel.Channel
		Expect(x.svc.NewRetrieve().
			Search("catalina").
			Entries(&found).
			Exec(ctx, x.db)).To(Succeed())
		Expect(found).To(HaveExactElements(HaveField("Handle", "catalina")))
	})

	Describe("OrderByName", func() {
		var tank, pump, valve channel.Channel
		listed := func(ctx context.Context, order channel.Order) []channel.Key {
			GinkgoHelper()
			var found []channel.Channel
			Expect(x.svc.NewRetrieve().
				Where(channel.MatchKeys(tank.Key(), pump.Key(), valve.Key())).
				OrderBy(order).
				Entries(&found).
				Exec(ctx, x.db)).To(Succeed())
			return lo.Map(found, func(ch channel.Channel, _ int) channel.Key {
				return ch.Key()
			})
		}
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			tank = virtualIn("pt_01", nil)
			tank.Name = "Tank pressure"
			valve = virtualIn("ov_01", nil)
			valve.Name = "Valve state"
			pump = virtualIn("transfer_pump", nil)
			for _, ch := range []*channel.Channel{&tank, &valve, &pump} {
				Expect(x.create(ctx, ch)).To(Succeed())
			}
		})

		It("Should order a channel with no name by its handle", func(ctx SpecContext) {
			Expect(listed(ctx, channel.OrderByName(gorp.DirectionAsc))).
				To(Equal([]channel.Key{tank.Key(), pump.Key(), valve.Key()}))
			Expect(listed(ctx, channel.OrderByName(gorp.DirectionDesc))).
				To(Equal([]channel.Key{valve.Key(), pump.Key(), tank.Key()}))
		})

		It("Should resume past a channel with no name", func(ctx SpecContext) {
			Expect(listed(ctx, channel.OrderByNameAfter(
				gorp.DirectionAsc,
				"transfer_pump",
				pump.Key(),
			))).To(Equal([]channel.Key{valve.Key()}))
		})
	})
})
