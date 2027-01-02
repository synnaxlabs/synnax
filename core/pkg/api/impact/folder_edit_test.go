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
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Folder renames and moves", Ordered, func() {
	var (
		r     = &records{}
		layer *service.Layer
		db    *gorp.DB
		plan  freighter.UnaryHandler[apiimpact.PlanRequest, apiimpact.Response]
		apply freighter.UnaryHandler[apiimpact.ApplyRequest, apiimpact.Response]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		layer, db = openLayer(ctx)
		svc, binder := openRoutes(db, layer)
		plan = svc.PlanHandler(binder)
		apply = svc.ApplyHandler(binder)
		*r = records{db: db, layer: layer}
	})

	createFolder := r.createFolder
	retrieve := func(ctx SpecContext, g group.Group) group.Group {
		GinkgoHelper()
		var got group.Group
		Expect(layer.Group.NewRetrieve().
			Where(group.MatchKeys(g.Key)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		return got
	}
	createUser := r.createUserWith
	changeHandle := func(g group.Group, to string) apiimpact.Change {
		return apiimpact.Change{Variant: apiimpact.EditGroupChange{
			Group:  g.Key,
			Handle: &to,
		}}
	}
	moveGroups := func(parent group.Group, folders ...group.Group) apiimpact.Change {
		keys := make([]group.Key, len(folders))
		for i, f := range folders {
			keys[i] = f.Key
		}
		return apiimpact.Change{Variant: apiimpact.MoveGroupsChange{
			Groups: keys,
			Parent: &parent.Key,
		}}
	}
	all := []access.Action{access.ActionRetrieve, access.ActionUpdate}
	retrieveOnly := []access.Action{access.ActionRetrieve}

	It(
		"Should plan and apply a change of handle, under its own type",
		func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			u := createUser(ctx, all, g.ResourceID())
			next := UniqueChannelName()
			change := changeHandle(g, next)
			planned := MustSucceed(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
				Change: change,
			}))
			renamed, ok := planned.Variant.(apiimpact.EditGroupResponse)
			Expect(ok).To(BeTrue())
			Expect(renamed.Plan.Records).To(Equal([]resource.ID{g.ResourceID()}))
			Expect(renamed.Plan.Entries).To(BeEmpty())
			applied := MustSucceed(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: change,
				Token:  renamed.Plan.Token,
			}))
			Expect(applied).To(Equal(planned))
			Expect(retrieve(ctx, g)).To(SatisfyAll(
				HaveField("Handle", next),
				HaveField("Name", g.Name),
			))
		},
	)

	DescribeTable("Should plan and apply a new name of a folder",
		func(ctx SpecContext, handleOf func(group.Group) *string) {
			g := createFolder(ctx, nil)
			u := createUser(ctx, all, g.ResourceID())
			next := UniqueChannelName()
			name := strings.ToUpper(strings.ReplaceAll(next, "_", " "))
			edit := apiimpact.EditGroupChange{Group: g.Key, Name: &name}
			follow := &impact.Follow{Handle: next}
			if edit.Handle = handleOf(g); edit.Handle != nil {
				next, follow = *edit.Handle, nil
			}
			change := apiimpact.Change{Variant: edit}
			planned := MustSucceed(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
				Change: change,
			}))
			renamed, ok := planned.Variant.(apiimpact.EditGroupResponse)
			Expect(ok).To(BeTrue())
			Expect(renamed.Plan.Follow).To(Equal(follow))
			Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: change,
				Token:  renamed.Plan.Token,
			})).To(Equal(planned))
			Expect(retrieve(ctx, g)).To(SatisfyAll(
				HaveField("Handle", next),
				HaveField("Name", name),
			))
		},
		Entry(
			"with the handle that the name gives",
			func(group.Group) *string { return nil },
		),
		Entry(
			"with the handle that the change sets",
			func(group.Group) *string { return new(UniqueChannelName()) },
		),
		Entry(
			"with the handle that the folder has, when the change sets it",
			func(g group.Group) *string { return new(g.Handle) },
		),
	)

	It("Should plan and apply a move, under its own type", func(ctx SpecContext) {
		from, to := createFolder(ctx, nil), createFolder(ctx, nil)
		g := createFolder(ctx, &from)
		u := createUser(
			ctx,
			all,
			g.ResourceID(),
			from.ResourceID(),
			to.ResourceID(),
		)
		change := moveGroups(to, g)
		planned := MustSucceed(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
			Change: change,
		}))
		moved, ok := planned.Variant.(apiimpact.MoveGroupsResponse)
		Expect(ok).To(BeTrue())
		Expect(moved.Plan.Records).To(Equal([]resource.ID{
			g.ResourceID(),
			to.ResourceID(),
		}))
		Expect(moved.Plan.Entries).To(BeEmpty())
		applied := MustSucceed(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: change,
			Token:  moved.Plan.Token,
		}))
		Expect(applied).To(Equal(planned))
		Expect(retrieve(ctx, g).Parent).To(Equal(new(to.ResourceID())))
	})

	It("Should refuse the apply of a move onto a handle that is taken after the plan",
		func(ctx SpecContext) {
			g, to := createFolder(ctx, nil), createFolder(ctx, nil)
			held := createFolder(ctx, &to)
			u := createUser(
				ctx,
				all,
				g.ResourceID(),
				to.ResourceID(),
				held.ResourceID(),
			)
			change := moveGroups(to, g)
			planned := MustSucceed(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
				Change: change,
			}))
			moved, ok := planned.Variant.(apiimpact.MoveGroupsResponse)
			Expect(ok).To(BeTrue())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Group.NewWriter(tx).ChangeHandle(ctx, held.Key, g.Handle)
			})).To(Succeed())
			Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: change,
				Token:  moved.Plan.Token,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"a group with the handle "+g.Handle+" already exists in the same group",
				)),
			))
			Expect(retrieve(ctx, g).Parent).To(BeNil())
		},
	)

	It("Should move folders to the top when the parent is absent", func(
		ctx SpecContext,
	) {
		from := createFolder(ctx, nil)
		g := createFolder(ctx, &from)
		u := createUser(ctx, all, g.ResourceID(), from.ResourceID())
		change := apiimpact.Change{Variant: apiimpact.MoveGroupsChange{
			Groups: []group.Key{g.Key},
		}}
		MustSucceed(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{Change: change}))
		Expect(retrieve(ctx, g).Parent).To(BeNil())
	})

	DescribeTable(
		"Should refuse a change that names a folder the subject cannot retrieve, "+
			"before any plan",
		func(ctx SpecContext, change func(g, to group.Group) apiimpact.Change) {
			g, to := createFolder(ctx, nil), createFolder(ctx, nil)
			u := createUser(ctx, all, g.ResourceID())
			Expect(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
				Change: change(g, to),
			})).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(to.ResourceID().String())),
			))
			Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: change(g, to),
			})).Error().To(MatchError(access.ErrDenied))
			Expect(retrieve(ctx, to).Name).To(Equal(to.Name))
			Expect(retrieve(ctx, g).Parent).To(BeNil())
		},
		Entry("the folder of a rename", func(_, to group.Group) apiimpact.Change {
			return changeHandle(to, UniqueChannelName())
		}),
		Entry("a folder of a move", func(g, to group.Group) apiimpact.Change {
			return moveGroups(g, to)
		}),
		Entry("the parent of a move", func(g, to group.Group) apiimpact.Change {
			return moveGroups(to, g)
		}),
	)

	It("Should refuse a rename of a folder the subject may only retrieve", func(
		ctx SpecContext,
	) {
		g := createFolder(ctx, nil)
		u := createUser(ctx, retrieveOnly, g.ResourceID())
		change := changeHandle(g, UniqueChannelName())
		planned := MustSucceed(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
			Change: change,
		}))
		renamed, ok := planned.Variant.(apiimpact.EditGroupResponse)
		Expect(ok).To(BeTrue())
		Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: change,
			Token:  renamed.Plan.Token,
		})).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(g.ResourceID().String())),
		))
		Expect(retrieve(ctx, g).Name).To(Equal(g.Name))
	})

	DescribeTable(
		"Should refuse a move that the subject may not update a place of, "+
			"and move nothing",
		func(ctx SpecContext, refusedOn func(g, from, to group.Group) resource.ID) {
			from, to := createFolder(ctx, nil), createFolder(ctx, nil)
			g := createFolder(ctx, &from)
			refused := refusedOn(g, from, to)
			u := createUser(ctx, retrieveOnly, refused)
			for _, id := range []resource.ID{
				g.ResourceID(),
				from.ResourceID(),
				to.ResourceID(),
			} {
				if id != refused {
					MustSucceed(rbactestutil.Grant(
						ctx,
						db,
						layer.RBAC,
						layer.User,
						u.Key,
						all,
						id,
					))
				}
			}
			Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: moveGroups(to, g),
			})).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(refused.String())),
			))
			Expect(retrieve(ctx, g).Parent).To(Equal(new(from.ResourceID())))
		},
		Entry("the folder", func(g, _, _ group.Group) resource.ID {
			return g.ResourceID()
		}),
		Entry("the old parent", func(_, from, _ group.Group) resource.ID {
			return from.ResourceID()
		}),
		Entry("the new parent", func(_, _, to group.Group) resource.ID {
			return to.ResourceID()
		}),
	)

	DescribeTable(
		"Should refuse a pick whose key is not a record",
		func(ctx SpecContext, change func(g group.Group) apiimpact.Change) {
			g := createFolder(ctx, nil)
			u := createUser(ctx, all, g.ResourceID())
			Expect(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
				Change: change(g),
				Picks:  map[string]impact.Effect{"nowhere": impact.EffectKeep},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`"nowhere" is not a record`)),
			))
		},
		Entry("in a rename", func(g group.Group) apiimpact.Change {
			return changeHandle(g, UniqueChannelName())
		}),
		Entry("in a move", func(g group.Group) apiimpact.Change {
			return apiimpact.Change{Variant: apiimpact.MoveGroupsChange{
				Groups: []group.Key{g.Key},
			}}
		}),
	)
})
