// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"context"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// ungroupPlanOf returns h with the plan of its ungroup response.
func ungroupPlanOf[RQ freighter.Payload](
	h freighter.UnaryHandler[RQ, apiimpact.Response],
) freighter.UnaryHandler[RQ, impact.Plan] {
	return func(ctx context.Context, req RQ) (impact.Plan, error) {
		GinkgoHelper()
		res, err := h(ctx, req)
		if err != nil {
			return impact.Plan{}, err
		}
		ungrouped, ok := res.Variant.(apiimpact.UngroupGroupsResponse)
		Expect(ok).To(BeTrue())
		return ungrouped.Plan, nil
	}
}

var _ = Describe("Folder ungroups", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		plan  freighter.UnaryHandler[apiimpact.PlanRequest, impact.Plan]
		apply freighter.UnaryHandler[apiimpact.ApplyRequest, impact.Plan]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc := MustSucceed(apiimpact.NewService(apiimpact.ServiceConfig{
			RBAC:     layer.RBAC,
			Impact:   layer.Impact,
			Tree:     layer.Tree,
			Channel:  layer.Channel,
			Resource: layer.Resource,
		}))
		binder := MustSucceed(bind.NewService(bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           layer.TaskHolders,
			DB:                db,
			RBAC:              layer.RBAC,
			Held:              apiauth.HeldTables(),
			Mirrors:           channel.MirrorTables(),
		}))
		plan = ungroupPlanOf(bind.Read(binder, svc.Plan))
		apply = ungroupPlanOf(svc.ApplyHandler(binder))
	})

	createFolder := func(ctx SpecContext, parent *group.Group) group.Group {
		GinkgoHelper()
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(parent.ResourceID())
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	createChannel := func(ctx SpecContext, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	groupOf := func(ctx SpecContext, ch channel.Channel) *group.Key {
		GinkgoHelper()
		var got channel.Channel
		Expect(layer.Channel.NewRetrieve().
			Where(channel.MatchKeys(ch.Key())).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		return got.Group
	}
	ungroup := func(keys ...group.Key) apiimpact.Change {
		return apiimpact.Change{Variant: apiimpact.UngroupGroupsChange{Groups: keys}}
	}
	all := []access.Action{
		access.ActionRetrieve,
		access.ActionUpdate,
		access.ActionDelete,
	}

	// setUp makes folder f in folder p with channels a and b, and a user that may
	// retrieve, update, and delete p, f, and a.
	setUp := func(ctx SpecContext) (p, f group.Group, a, b channel.Channel, u user.User) {
		GinkgoHelper()
		p = createFolder(ctx, nil)
		f = createFolder(ctx, &p)
		a, b = createChannel(ctx, f), createChannel(ctx, f)
		u = MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			user.User{Name: uuid.New().String()},
		))
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			u.Key,
			all,
			p.ResourceID(),
			f.ResourceID(),
			a.ResourceID(),
		))
		return p, f, a, b, u
	}

	It("Should ungroup for a subject that may update each member", func(
		ctx SpecContext,
	) {
		p, f, a, b, u := setUp(ctx)
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			u.Key,
			all,
			b.ResourceID(),
		))
		planned := MustSucceed(plan(
			AuthedCtx(ctx, u),
			apiimpact.PlanRequest{Change: ungroup(f.Key)},
		))
		MustSucceed(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: ungroup(f.Key),
			Token:  planned.Token,
		}))
		Expect(groupOf(ctx, a)).To(Equal(&p.Key))
		Expect(groupOf(ctx, b)).To(Equal(&p.Key))
	})

	DescribeTable(
		"Should refuse an ungroup that moves a member the subject may not update, "+
			"and move nothing",
		func(ctx SpecContext, actions []access.Action, named bool) {
			_, f, a, b, u := setUp(ctx)
			if len(actions) > 0 {
				MustSucceed(rbactestutil.Grant(
					ctx,
					db,
					layer.RBAC,
					layer.User,
					u.Key,
					actions,
					b.ResourceID(),
				))
			}
			planned := MustSucceed(plan(
				AuthedCtx(ctx, u),
				apiimpact.PlanRequest{Change: ungroup(f.Key)},
			))
			Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: ungroup(f.Key),
				Token:  planned.Token,
			})).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				WithTransform(func(err error) bool {
					return strings.Contains(err.Error(), b.ResourceID().String())
				}, Equal(named)),
			))
			Expect(groupOf(ctx, a)).To(Equal(&f.Key))
			Expect(groupOf(ctx, b)).To(Equal(&f.Key))
		},
		Entry(
			"a member it may only retrieve, named",
			[]access.Action{access.ActionRetrieve},
			true,
		),
		Entry("a member it cannot retrieve, not named", nil, false),
	)
})
