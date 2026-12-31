// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"context"
	"math/rand/v2"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("HandleMigration", func() {
	var db *gorp.DB
	BeforeEach(func() { db = DeferClose(gorp.Wrap(memkv.New())) })
	channel := func(local v1.LocalKey, name string, group *uuid.UUID) v1.Channel {
		return v1.Channel{
			Name:        name,
			Leaseholder: node.KeyFree,
			LocalKey:    local,
			LocalIndex:  local,
			IsIndex:     true,
			Virtual:     true,
			Group:       group,
		}
	}
	// migrate stores channels, runs the migration, and returns the handle of each
	// channel by local key.
	migrate := func(ctx context.Context, channels ...v1.Channel) map[v1.LocalKey]string {
		GinkgoHelper()
		Expect(
			gorp.WrapWriter[v1.Key, *v1.Channel](
				db,
			).Set(ctx, lo.ToSlicePtr(channels)...),
		).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "channel",
			Migrations: []gorp.Migration{v1.HandleMigration},
		})).To(Succeed())
		var stored []v1.Channel
		Expect(gorp.BindValues(gorp.NewRetrieve[v1.Key, *v1.Channel](), &stored).
			Exec(ctx, db)).To(Succeed())
		names := make(map[v1.LocalKey]string, len(stored))
		for _, c := range stored {
			names[c.LocalKey] = c.Name
		}
		return names
	}

	DescribeTable("Should make a handle from a name that is not one, and stage it",
		func(ctx SpecContext, name, expected string) {
			ch := channel(1, name, nil)
			Expect(migrate(ctx, ch)[1]).To(Equal(expected))
			Expect(MustSucceed(v1.StagedRenames(db))).To(Equal([]v1.StagedRename{
				{ID: ch.ResourceID(), From: name, Reason: v1.ReasonFormat},
			}))
		},
		Entry("with a dot", "stand.pt", "stand_pt"),
		Entry("with a space after a dash", "Stand A-01", "stand_a_01"),
		Entry("with a dash", "PT-FU-01", "pt_fu_01"),
		Entry("with a unit in parentheses", "Tank Pressure (psi)", "tank_pressure_psi"),
		Entry("with an accent", "Café", "cafe"),
		Entry("with an accent not in NFC", "De\u0301bit", "debit"),
		Entry("that starts with a digit", "1_pt", "_1_pt"),
		Entry("with invalid bytes", "pt\xff\xfe", "pt"),
		Entry("with a control character", "pt\x00a", "pt_a"),
		Entry("that is too long", strings.Repeat("a", 200), strings.Repeat("a", 63)),
	)

	DescribeTable("Should name a channel by its key when its name gives no handle",
		func(ctx SpecContext, name string) {
			ch := channel(1, name, nil)
			Expect(migrate(ctx, ch)[1]).To(Equal("channel_" + ch.Key().String()))
		},
		Entry("an empty name", ""),
		Entry("spaces only", "   "),
		Entry("another script", "压力"),
	)

	It("Should keep each name that is a handle, repeats in other groups included",
		func(ctx SpecContext) {
			a, b := uuid.New(), uuid.New()
			builtin := channel(3, "sy_node_1_metrics", nil)
			builtin.Internal = true
			names := migrate(
				ctx,
				channel(1, "Ox_Tank_PT", nil),
				channel(2, "pressure", &a),
				channel(4, "Pressure", &b),
				channel(5, "class", nil),
				builtin,
			)
			Expect(names).To(Equal(map[v1.LocalKey]string{
				1: "Ox_Tank_PT",
				2: "pressure",
				3: "sy_node_1_metrics",
				4: "Pressure",
				5: "class",
			}))
			Expect(MustSucceed(v1.StagedRenames(db))).To(BeEmpty())
		})

	It("Should keep the name of the highest key in a group and move the lower keys",
		func(ctx SpecContext) {
			g := uuid.New()
			names := migrate(
				ctx,
				channel(5, "pressure", &g),
				channel(2, "pressure", &g),
				channel(8, "pressure", &g),
				channel(7, "pressure", nil),
			)
			Expect(names).To(Equal(map[v1.LocalKey]string{
				2: "pressure_3",
				5: "pressure_2",
				7: "pressure",
				8: "pressure",
			}))
			Expect(MustSucceed(v1.StagedRenames(db))).To(ConsistOf(
				v1.StagedRename{
					ID:     channel(2, "", nil).ResourceID(),
					From:   "pressure",
					Reason: v1.ReasonRepeat,
				},
				v1.StagedRename{
					ID:     channel(5, "", nil).ResourceID(),
					From:   "pressure",
					Reason: v1.ReasonRepeat,
				},
			))
		})

	It("Should keep only the highest key of names that differ in case in a group",
		func(ctx SpecContext) {
			names := migrate(ctx, channel(1, "PT1", nil), channel(2, "pt1", nil))
			Expect(names).To(Equal(map[v1.LocalKey]string{1: "PT1_2", 2: "pt1"}))
			Expect(MustSucceed(v1.StagedRenames(db))).To(ConsistOf(v1.StagedRename{
				ID:     channel(1, "", nil).ResourceID(),
				From:   "PT1",
				Reason: v1.ReasonRepeat,
			}))
		})

	It("Should move a channel that holds the name of a built-in in its group, even "+
		"with a higher key", func(ctx SpecContext) {
		builtin := channel(1, "sy_node_1_metrics", nil)
		builtin.Internal = true
		names := migrate(ctx, channel(9, "sy_node_1_metrics", nil), builtin)
		Expect(names[1]).To(Equal("sy_node_1_metrics"))
		Expect(names[9]).To(Equal("sy_node_1_metrics_2"))
	})

	It("Should keep the name of a built-in, even one that is not a handle",
		func(ctx SpecContext) {
			builtin := channel(9, "sy.metrics", nil)
			builtin.Internal = true
			names := migrate(ctx, channel(1, "sy.metrics", nil), builtin)
			Expect(names[9]).To(Equal("sy.metrics"))
			Expect(names[1]).To(Equal("sy_metrics"))
		})

	It("Should give a new handle the first suffix that no channel in any group holds",
		func(ctx SpecContext) {
			g := uuid.New()
			names := migrate(
				ctx,
				channel(1, "stand_pt", &g),
				channel(2, "stand_pt_2", nil),
				channel(3, "stand.pt", nil),
			)
			Expect(names[1]).To(Equal("stand_pt"))
			Expect(names[2]).To(Equal("stand_pt_2"))
			Expect(names[3]).To(Equal("stand_pt_3"))
		})

	It("Should give each of several new handles its own suffix",
		func(ctx SpecContext) {
			first, second := uuid.New(), uuid.New()
			names := migrate(
				ctx,
				channel(1, "a.b", nil),
				channel(2, "a b", &first),
				channel(3, "a.b", &second),
			)
			Expect(names).To(Equal(map[v1.LocalKey]string{
				1: "a_b_3",
				2: "a_b_2",
				3: "a_b",
			}))
		})

	It("Should leave only handles, no two alike, which a second pass keeps",
		func(ctx SpecContext) {
			pool := []rune{'a', 'Z', '-', '.', ' ', '\u0301', '\u200B', '\uFFFD'}
			rng := rand.New(rand.NewPCG(1, 2))
			channels := make([]v1.Channel, 2_000)
			for i := range channels {
				var b strings.Builder
				for range rng.IntN(40) {
					b.WriteRune(pool[rng.IntN(len(pool))])
				}
				if rng.IntN(10) == 0 {
					b.WriteByte(0xff)
				}
				channels[i] = channel(v1.LocalKey(i+1), b.String(), nil)
			}
			names := migrate(ctx, channels...)
			Expect(lo.UniqBy(lo.Values(names), handle.Fold)).To(HaveLen(len(channels)))
			for _, name := range names {
				Expect(handle.Fits(name)).To(BeTrue(), "%q", name)
			}
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  "second_pass",
				Migrations: []gorp.Migration{v1.HandleMigration},
			})).To(Succeed())
			var stored []v1.Channel
			Expect(gorp.BindValues(gorp.NewRetrieve[v1.Key, *v1.Channel](), &stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored).To(HaveLen(len(names)))
			for _, c := range stored {
				Expect(c.Name).To(Equal(names[c.LocalKey]))
			}
		})
})
