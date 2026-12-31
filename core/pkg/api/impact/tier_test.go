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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Moves between tiers", Ordered, func() {
	var (
		r             = &records{}
		layer         *service.Layer
		db            *gorp.DB
		stand3        project.Project
		plan          freighter.UnaryHandler[apiimpact.PlanRequest, apiimpact.Response]
		apply         freighter.UnaryHandler[apiimpact.ApplyRequest, apiimpact.Response]
		ch            channel.Channel
		g             group.Group
		toProject     apiimpact.Change
		toGlobal      apiimpact.Change
		retrieve, all []access.Action
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		layer, db = openLayer(ctx)
		svc, binder := openRoutes(db, layer)
		plan, apply = svc.PlanHandler(binder), svc.ApplyHandler(binder)
		stand3 = createProject(ctx, db, layer, "stand_3")
		*r = records{db: db, layer: layer, proj: stand3.Key}
		retrieve = []access.Action{access.ActionRetrieve}
		all = []access.Action{access.ActionRetrieve, access.ActionUpdate}
	})
	BeforeEach(func(ctx SpecContext) {
		ch = r.createChannel(ctx, channeltestutil.UniqueChannelName(), nil)
		g = r.createFolder(ctx, nil)
		move := func(p *project.Key) apiimpact.Change {
			return apiimpact.Change{Variant: apiimpact.MoveToTierChange{
				Channels: []channel.Key{ch.Key()},
				Groups:   []group.Key{g.Key},
				Project:  p,
			}}
		}
		toProject, toGlobal = move(&stand3.Key), move(nil)
	})
	projectOf := func(ctx SpecContext) *project.Key {
		GinkgoHelper()
		var got channel.Channel
		Expect(layer.Channel.NewRetrieve().
			Where(channel.MatchKeys(ch.Key())).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		return got.Project
	}

	It("Should plan a move and apply it with the plan's token", func(
		ctx SpecContext,
	) {
		u := r.createUserWith(
			ctx, all, ch.ResourceID(), g.ResourceID(), stand3.ResourceID(),
		)
		for _, move := range []struct {
			change apiimpact.Change
			to     *project.Key
		}{{toProject, &stand3.Key}, {toGlobal, nil}} {
			res := MustSucceed(plan(
				AuthedCtx(ctx, u), apiimpact.PlanRequest{Change: move.change},
			))
			moved, ok := res.Variant.(apiimpact.MoveToTierResponse)
			Expect(ok).To(BeTrue())
			Expect(moved.Plan.Records).
				To(Equal([]resource.ID{ch.ResourceID(), g.ResourceID()}))
			Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: move.change,
				Token:  moved.Plan.Token,
			})).To(Equal(res))
			Expect(projectOf(ctx)).To(Equal(move.to))
		}
	})

	DescribeTable(
		"Should refuse a move that the subject may not update a record of, "+
			"and move nothing",
		func(ctx SpecContext, refusedOn func() resource.ID) {
			refused := refusedOn()
			u := r.createUserWith(ctx, retrieve, refused)
			for _, id := range []resource.ID{
				ch.ResourceID(),
				g.ResourceID(),
				stand3.ResourceID(),
			} {
				if id != refused {
					r.grant(ctx, u, all, id)
				}
			}
			Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: toProject,
			})).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(refused.String())),
			))
			Expect(projectOf(ctx)).To(BeNil())
		},
		Entry("the channel", func() resource.ID { return ch.ResourceID() }),
		Entry("the folder", func() resource.ID { return g.ResourceID() }),
		Entry("the project", func() resource.ID { return stand3.ResourceID() }),
	)

	It("Should refuse a move out of a project that the subject may not update", func(
		ctx SpecContext,
	) {
		admin := r.createUserWith(
			ctx, all, ch.ResourceID(), g.ResourceID(), stand3.ResourceID(),
		)
		MustSucceed(apply(
			AuthedCtx(ctx, admin), apiimpact.ApplyRequest{Change: toProject},
		))
		u := r.createUserWith(ctx, all, ch.ResourceID(), g.ResourceID())
		r.grant(ctx, u, retrieve, stand3.ResourceID())
		Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: toGlobal,
		})).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(stand3.ResourceID().String())),
		))
		Expect(projectOf(ctx)).To(Equal(&stand3.Key))
	})

	It("Should not name a project that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		admin := r.createUserWith(
			ctx, all, ch.ResourceID(), g.ResourceID(), stand3.ResourceID(),
		)
		MustSucceed(apply(
			AuthedCtx(ctx, admin), apiimpact.ApplyRequest{Change: toProject},
		))
		u := r.createUserWith(ctx, all, ch.ResourceID(), g.ResourceID())
		Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{Change: toGlobal})).
			Error().To(refused(stand3.Key.String(), stand3.Name))
		Expect(projectOf(ctx)).To(Equal(&stand3.Key))
	})
})
