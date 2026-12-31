// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Retention rules", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
	})

	// createTargets creates a project, and a folder with a channel in it.
	createTargets := func(ctx SpecContext) (
		p project.Project,
		g group.Group,
		ch channel.Channel,
	) {
		GinkgoHelper()
		p = project.Project{Name: UniqueChannelName()}
		g = group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		ch = channel.Channel{Handle: UniqueChannelName(), DataType: telem.Float32T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Project.NewWriter(tx).Create(ctx, &p); err != nil {
				return err
			}
			if err := layer.Group.NewWriter(tx).Create(ctx, &g); err != nil {
				return err
			}
			ch.Group = &g.Key
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return p, g, ch
	}

	It("Should delete the rule of a target with the target, and no other rule", func(
		ctx SpecContext,
	) {
		p, g, ch := createTargets(ctx)
		rules := []retention.Rule{
			{Target: new(p.ResourceID())},
			{Target: new(g.ResourceID())},
			{Target: new(ch.ResourceID())},
			{},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Retention.NewWriter(tx).CreateMany(ctx, &rules)
		})).To(Succeed())
		expectRules := func(want ...retention.Rule) {
			GinkgoHelper()
			var got []retention.Rule
			Expect(
				layer.Retention.NewRetrieve().Entries(&got).Exec(ctx, db),
			).To(Succeed())
			Expect(got).To(ConsistOf(want))
		}
		expectRules(rules...)
		remove := func(f func(ctx context.Context, tx gorp.Tx) error) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return f(ctx, tx)
			})).To(Succeed())
		}
		remove(func(ctx context.Context, tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})
		expectRules(rules[0], rules[1], rules[3])
		remove(func(ctx context.Context, tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Delete(ctx, g.Key)
		})
		expectRules(rules[0], rules[3])
		remove(func(ctx context.Context, tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Delete(ctx, p.Key)
		})
		expectRules(rules[3])
	})

	It("Should delete the rules of what a project holds with the project", func(
		ctx SpecContext,
	) {
		p := project.Project{Name: UniqueChannelName()}
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		inFolder := channel.Channel{
			Handle: UniqueChannelName(), DataType: telem.Float32T,
		}
		inProject := channel.Channel{
			Handle: UniqueChannelName(), DataType: telem.Float32T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Project.NewWriter(tx).Create(ctx, &p); err != nil {
				return err
			}
			g.Parent = new(p.ResourceID())
			if err := layer.Group.NewWriter(tx).Create(ctx, &g); err != nil {
				return err
			}
			inFolder.Group, inProject.Project = &g.Key, &p.Key
			w := layer.Channel.NewWriter(tx)
			if err := w.Create(ctx, &inFolder); err != nil {
				return err
			}
			if err := w.Create(ctx, &inProject); err != nil {
				return err
			}
			return layer.Retention.NewWriter(tx).CreateMany(ctx, &[]retention.Rule{
				{Target: new(p.ResourceID())},
				{Target: new(g.ResourceID())},
				{Target: new(inFolder.ResourceID())},
				{Target: new(inProject.ResourceID())},
			})
		})).To(Succeed())
		targets := []resource.ID{
			p.ResourceID(), g.ResourceID(),
			inFolder.ResourceID(), inProject.ResourceID(),
		}
		count := func() int {
			GinkgoHelper()
			var got []retention.Rule
			Expect(layer.Retention.NewRetrieve().
				Where(retention.MatchTargets(targets...)).
				Entries(&got).
				Exec(ctx, db)).To(Succeed())
			return len(got)
		}
		Expect(count()).To(Equal(4))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Delete(ctx, p.Key)
		})).To(Succeed())
		Expect(count()).To(BeZero())
	})
})
