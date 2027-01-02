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
	"unicode/utf8"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"golang.org/x/text/unicode/norm"
)

var _ = Describe("NameRuleMigration", func() {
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
	// migrate stores channels, runs the migration, and returns the name of each channel
	// by local key.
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
			Migrations: []gorp.Migration{v1.NameRuleMigration},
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
	staged := func() map[string]string {
		GinkgoHelper()
		renames := MustSucceed(v1.StagedRenames(db))
		from := make(map[string]string, len(renames))
		for _, r := range renames {
			Expect(r.ID.Type).To(Equal(resource.TypeChannel))
			from[r.ID.Key] = r.From
		}
		return from
	}

	DescribeTable("Should rewrite a name that a path cannot hold",
		func(ctx SpecContext, name, expected string) {
			names := migrate(ctx, channel(1, name, nil))
			Expect(names[1]).To(Equal(expected))
			key := channel(1, name, nil).Key().String()
			Expect(staged()).To(Equal(map[string]string{key: name}))
		},
		Entry("a separator", "stand.pt", "stand_pt"),
		Entry("each invalid byte", "pt\xff\xfe", "pt\uFFFD\uFFFD"),
		Entry("a separator in a name not in NFC", "e\u0301.x", "\u00E9_x"),
		Entry("a space at the start", " pressure", "pressure"),
		Entry("a line break at the end", "pressure\n", "pressure"),
		Entry("spaces at the ends and inside", " Stand  A ", "Stand  A"),
		Entry("a space at the end and a separator", "stand.pt ", "stand_pt"),
	)

	DescribeTable("Should keep a name that breaks the rule but not a path",
		func(ctx SpecContext, name string) {
			Expect(migrate(ctx, channel(1, name, nil))[1]).To(Equal(name))
			Expect(staged()).To(BeEmpty())
		},
		Entry("a dash and a space", "Stand A-01"),
		Entry("a control character", "pt\x00a"),
		Entry("a zero-width space", "pt\u200B01"),
		Entry("a no-break space", "pt\u00A001"),
	)

	It("Should write a kept name in NFC with no staged rename", func(ctx SpecContext) {
		Expect(migrate(ctx, channel(1, "cafe\u0301", nil))[1]).To(Equal("caf\u00E9"))
		Expect(staged()).To(BeEmpty())
	})

	DescribeTable("Should name a channel channel_<key> when its name is blank",
		func(ctx SpecContext, name string) {
			ch := channel(1, name, nil)
			Expect(migrate(ctx, ch)[1]).To(Equal("channel_" + ch.Key().String()))
			Expect(MustSucceed(v1.StagedRenames(db))).
				To(ConsistOf(HaveField("Reason", v1.ReasonEmpty)))
		},
		Entry("with no character", ""),
		Entry("with only spaces", "   "),
	)

	It(
		"Should number a trimmed name that another channel holds",
		func(ctx SpecContext) {
			Expect(migrate(
				ctx,
				channel(1, "pressure", nil),
				channel(2, " pressure", nil),
			)).To(Equal(map[v1.LocalKey]string{1: "pressure", 2: "pressure_2"}))
			renames := MustSucceed(v1.StagedRenames(db))
			Expect(renames).To(ConsistOf(HaveField("Reason", v1.ReasonOuterSpace)))
		},
	)

	It("Should keep the outer spaces of an internal channel", func(ctx SpecContext) {
		internal := channel(1, "sy_internal ", nil)
		internal.Internal = true
		Expect(migrate(ctx, internal)[1]).To(Equal("sy_internal "))
	})

	It("Should keep each legal name, built-ins and repeats in other groups included",
		func(ctx SpecContext) {
			a, b := uuid.New(), uuid.New()
			builtin := channel(3, "sy_node_1_metrics", nil)
			builtin.Internal = true
			names := migrate(
				ctx,
				channel(1, "Stand A-01", nil),
				channel(2, "pressure", &a),
				channel(4, "pressure", &b),
				builtin,
			)
			Expect(names).To(Equal(map[v1.LocalKey]string{
				1: "Stand A-01",
				2: "pressure",
				3: "sy_node_1_metrics",
				4: "pressure",
			}))
			Expect(staged()).To(BeEmpty())
		})

	It("Should keep the name of the higher key in a group and move the lower keys",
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
		})

	It("Should keep a legal name when a higher key matches it only after NFC",
		func(ctx SpecContext) {
			names := migrate(
				ctx,
				channel(2, "cafe\u0301", nil),
				channel(1, "caf\u00E9", nil),
			)
			Expect(names[1]).To(Equal("caf\u00E9"))
			Expect(names[2]).To(Equal("caf\u00E9_2"))
		})

	It("Should move a channel that holds the name of a built-in in its group, even "+
		"with a lower key", func(ctx SpecContext) {
		builtin := channel(9, "sy_node_1_metrics", nil)
		builtin.Internal = true
		names := migrate(ctx, channel(1, "sy_node_1_metrics", nil), builtin)
		Expect(names[9]).To(Equal("sy_node_1_metrics"))
		Expect(names[1]).To(Equal("sy_node_1_metrics_2"))
	})

	It("Should keep the name of a built-in, even one that breaks the rule",
		func(ctx SpecContext) {
			builtin := channel(9, "sy.metrics", nil)
			builtin.Internal = true
			names := migrate(ctx, channel(1, "sy.metrics", nil), builtin)
			Expect(names[9]).To(Equal("sy.metrics"))
			Expect(names[1]).To(Equal("sy_metrics"))
		})

	It("Should give a new name the first suffix that no channel in any group holds",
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

	It("Should give each of several new names its own suffix", func(ctx SpecContext) {
		first, second := uuid.New(), uuid.New()
		names := migrate(
			ctx,
			channel(1, "a.b", nil),
			channel(2, "a.b", &first),
			channel(3, "a.b", &second),
		)
		Expect(names).To(Equal(map[v1.LocalKey]string{
			1: "a_b_3",
			2: "a_b_2",
			3: "a_b",
		}))
	})

	It("Should leave only names that a path can hold, which a second pass keeps",
		func(ctx SpecContext) {
			pool := []rune{'a', 'Z', '.', ' ', '\u0301', '\u200B', '\u00A0', '\uFFFD'}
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
			for _, name := range names {
				Expect(name).ToNot(BeEmpty())
				Expect(name).ToNot(ContainSubstring("."))
				Expect(utf8.ValidString(name)).To(BeTrue(), "%q", name)
				Expect(norm.NFC.IsNormalString(name)).To(BeTrue(), "%q", name)
			}
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  "second_pass",
				Migrations: []gorp.Migration{v1.NameRuleMigration},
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
