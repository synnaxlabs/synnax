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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/user"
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
		r     = &records{}
		layer *service.Layer
		db    *gorp.DB
		plan  freighter.UnaryHandler[apiimpact.PlanRequest, impact.Plan]
		apply freighter.UnaryHandler[apiimpact.ApplyRequest, impact.Plan]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		layer, db = openLayer(ctx)
		svc, binder := openRoutes(db, layer)
		plan = ungroupPlanOf(svc.PlanHandler(binder))
		apply = ungroupPlanOf(svc.ApplyHandler(binder))
		*r = records{db: db, layer: layer}
	})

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
		p = r.createFolder(ctx, nil)
		f = r.createFolder(ctx, &p)
		a = r.createChannel(ctx, UniqueChannelName(), &f.Key)
		b = r.createChannel(ctx, UniqueChannelName(), &f.Key)
		u = CreateUser(ctx, db, layer)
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
		Expect(r.groupOf(ctx, a.Key())).To(Equal(&p.Key))
		Expect(r.groupOf(ctx, b.Key())).To(Equal(&p.Key))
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
			Expect(r.groupOf(ctx, a.Key())).To(Equal(&f.Key))
			Expect(r.groupOf(ctx, b.Key())).To(Equal(&f.Key))
		},
		Entry(
			"a member it may only retrieve, named",
			[]access.Action{access.ActionRetrieve},
			true,
		),
		Entry("a member it cannot retrieve, not named", nil, false),
	)
})
