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
	"github.com/synnaxlabs/synnax/pkg/service/arc/drift"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Policies", Ordered, func() {
	// holderReads is a reference of a table of the spec, which cannot retarget.
	holderReads := gorp.ReferenceID{Table: "holder", Name: "reads"}
	var (
		db *gorp.DB
		// all maps every reference to the channel table to PolicyKeep.
		all map[gorp.ReferenceID]tree.Policy
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		groups := channeltestutil.OpenGroups(ctx, db)
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			Framer:  node.Framer,
			TS:      node.Storage.TS,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
		}))
		type config = gorp.KeyReferenceConfig[drift.Key, *drift.Record, channel.Key]
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[drift.Key, *drift.Record]{
			DB:   db,
			Name: holderReads.Table,
			References: []gorp.Reference[drift.Key, *drift.Record]{
				gorp.NewKeyReference(config{
					Name:     holderReads.Name,
					Table:    "channel",
					OnDelete: gorp.Weak,
					Kind:     gorp.Use,
					Targets:  func(r *drift.Record) []channel.Key { return r.Reads },
				}),
			},
		}))
		all = make(map[gorp.ReferenceID]tree.Policy)
		for _, r := range db.References("channel") {
			all[r.ID] = tree.PolicyKeep
		}
	})

	check := func(p tree.Policies) error { return p.Check(db) }
	type policyMap = map[gorp.ReferenceID]tree.Policy
	with := func(id gorp.ReferenceID, p tree.Policy) policyMap {
		links := maps.Clone(all)
		links[id] = p
		return links
	}

	Describe("Check", func() {
		It("Should pass when each channel link maps to one policy", func() {
			Expect(all).To(HaveKey(holderReads))
			Expect(check(tree.Policies{Links: all})).To(Succeed())
		})

		It("Should name a channel link with no policy", func() {
			links := maps.Clone(all)
			delete(links, holderReads)
			Expect(check(tree.Policies{Links: links})).To(MatchError(
				"[channel.tree] - no policy for holder.reads",
			))
		})

		It("Should name a policy for a reference that no table holds", func() {
			nothing := gorp.ReferenceID{Table: "nothing", Name: "channel"}
			Expect(check(tree.Policies{
				Links: with(nothing, tree.PolicyKeep),
			})).To(MatchError(
				"[channel.tree] - policies for nothing.channel, which no table holds",
			))
		})

		It("Should name a policy for a table that Kept keeps whole", func() {
			Expect(check(tree.Policies{
				Links: all,
				Kept:  func(table string) bool { return table == "holder" },
			})).To(MatchError(
				"[channel.tree] - policies for holder.reads, " +
					"whose tables keep every link",
			))
		})

		It("Should name a retarget policy for a link that cannot retarget", func() {
			links := with(holderReads, tree.PolicyRetarget)
			Expect(check(tree.Policies{Links: links})).To(MatchError(
				"[channel.tree] - holder.reads cannot retarget",
			))
		})

		It("Should name a policy that is not one of the policies", func() {
			links := with(holderReads, tree.Policy(9))
			Expect(check(tree.Policies{Links: links})).To(MatchError(
				"[channel.tree] - no valid policy for holder.reads",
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
			Entry("a kept table", tree.Policies{
				Links: map[gorp.ReferenceID]tree.Policy{display: tree.PolicyRetarget},
				Kept:  func(table string) bool { return table == "display" },
			}, false),
			Entry("no policy", tree.Policies{}, false),
		)
	})
})
