// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree_test

import (
	"maps"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Policies", Ordered, func() {
	var (
		db       *gorp.DB
		channels *channel.Service
		// all maps every reference to the channel table to PolicyKeep.
		all map[gorp.ReferenceID]tree.Policy
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(group.OpenService(ctx, group.ServiceConfig{DB: db}))
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		channels = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
		}))
		all = make(map[gorp.ReferenceID]tree.Policy)
		for _, r := range db.References("channel") {
			all[r.ID] = tree.PolicyKeep
		}
	})

	tombstoneRewires := gorp.ReferenceID{
		Table: "channel_tombstone",
		Name:  "rewires.from",
	}
	check := func(ctx SpecContext, p tree.Policies) error {
		GinkgoHelper()
		svc := MustSucceed(tree.OpenService(tree.ServiceConfig{
			Channel:  channels,
			DB:       db,
			Policies: p,
		}))
		return svc.Check()
	}
	type policyMap = map[gorp.ReferenceID]tree.Policy
	with := func(id gorp.ReferenceID, p tree.Policy) policyMap {
		links := maps.Clone(all)
		links[id] = p
		return links
	}

	Describe("Check", func() {
		It("Should pass when each channel link maps to one policy", func(
			ctx SpecContext,
		) {
			Expect(all).To(HaveKey(tombstoneRewires))
			Expect(check(ctx, tree.Policies{Links: all})).To(Succeed())
		})

		It("Should name a channel link with no policy", func(ctx SpecContext) {
			links := maps.Clone(all)
			delete(links, tombstoneRewires)
			Expect(check(ctx, tree.Policies{Links: links})).To(MatchError(
				"[channel.tree] - no policy for channel_tombstone.rewires.from",
			))
		})

		It("Should name a policy for a reference that no table holds", func(
			ctx SpecContext,
		) {
			nothing := gorp.ReferenceID{Table: "nothing", Name: "channel"}
			Expect(check(ctx, tree.Policies{
				Links: with(nothing, tree.PolicyKeep),
			})).To(MatchError(
				"[channel.tree] - policies for nothing.channel, which no table holds",
			))
		})

		It("Should name a policy for a table that Kept keeps whole", func(
			ctx SpecContext,
		) {
			Expect(check(ctx, tree.Policies{
				Links: all,
				Kept:  func(table string) bool { return table == "channel_tombstone" },
			})).To(MatchError(
				"[channel.tree] - policies for channel_tombstone.rewires.from, " +
					"whose tables keep every link",
			))
		})

		It("Should name a retarget policy for a reference that cannot retarget", func(
			ctx SpecContext,
		) {
			links := with(tombstoneRewires, tree.PolicyRetarget)
			Expect(check(ctx, tree.Policies{Links: links})).To(MatchError(
				"[channel.tree] - channel_tombstone.rewires.from cannot retarget",
			))
		})

		It("Should name a policy that is not one of the policies", func(
			ctx SpecContext,
		) {
			links := with(tombstoneRewires, tree.Policy(9))
			Expect(check(ctx, tree.Policies{Links: links})).To(MatchError(
				"[channel.tree] - no valid policy for channel_tombstone.rewires.from",
			))
		})
	})

	Describe("Retargets", func() {
		display := gorp.ReferenceID{Table: "display", Name: "channel"}
		DescribeTable("Should retarget only the links of a retarget policy",
			func(p tree.Policies, want bool) {
				Expect(p.Retargets(display)).To(Equal(want))
			},
			Entry("retarget", tree.Policies{
				Links: map[gorp.ReferenceID]tree.Policy{display: tree.PolicyRetarget},
			}, true),
			Entry("keep", tree.Policies{
				Links: map[gorp.ReferenceID]tree.Policy{display: tree.PolicyKeep},
			}, false),
			Entry("text", tree.Policies{
				Links: map[gorp.ReferenceID]tree.Policy{display: tree.PolicyText},
			}, false),
			Entry("a kept table", tree.Policies{
				Links: map[gorp.ReferenceID]tree.Policy{display: tree.PolicyRetarget},
				Kept:  func(table string) bool { return table == "display" },
			}, false),
			Entry("no policy", tree.Policies{}, false),
		)
	})
})
