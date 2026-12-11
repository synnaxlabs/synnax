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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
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
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: refusals of plans with tombstone entries", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		proj  project.Project
		plan  freighter.UnaryHandler[apiimpact.PlanRequest, apiimpact.Response]
		apply freighter.UnaryHandler[apiimpact.ApplyRequest, apiimpact.Response]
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
		plan = bind.Read(binder, svc.Plan)
		apply = svc.ApplyHandler(binder)
		proj = project.Project{Name: "refusal checks"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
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
	// createShown creates a channel named name in g and a schematic that shows it.
	createShown := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    g,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			var value schematic.ValueNodeConfig
			value.SetDefaults()
			value.Channel = ch.Key()
			s := schematic.Schematic{
				Name:    "pid",
				Project: &proj.Key,
				Nodes: []schematic.Node{{
					Key:    "value",
					Config: schematic.NodeConfig{Variant: value},
				}},
			}
			return layer.Schematic.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		return ch
	}
	// deleteShown creates a channel named name in g that a schematic shows, and
	// deletes it, so a tombstone keeps its path.
	deleteShown := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
		GinkgoHelper()
		ch := createShown(ctx, name, g)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		Expect(layer.Channel.TombstonesOf(ctx, db, ch.Key())).To(HaveLen(1))
		return ch
	}
	// createUser creates a user that may retrieve, update, and delete objects.
	createUser := func(ctx SpecContext, objects ...resource.ID) user.User {
		GinkgoHelper()
		u := MustSucceed(rbactestutil.CreateUser(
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
			[]access.Action{
				access.ActionRetrieve,
				access.ActionUpdate,
				access.ActionDelete,
			},
			objects...,
		))
		return u
	}
	// refused matches a denial that names no record and holds none of hidden.
	refused := func(hidden ...string) types.GomegaMatcher {
		matchers := make([]types.GomegaMatcher, 0, 2+len(hidden))
		matchers = append(
			matchers,
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring("a record that it cannot retrieve")),
		)
		for _, h := range hidden {
			matchers = append(matchers, Not(MatchError(ContainSubstring(h))))
		}
		return SatisfyAll(matchers...)
	}

	Describe("A delete that replaces a waiting tombstone", func() {
		// waiting creates a folder h and a tombstone at h.<name>, then moves a live
		// channel of that name that a schematic shows onto the path outside the tree,
		// so the tombstone waits and the delete of the live channel replaces it.
		waiting := func(ctx SpecContext) (h group.Group, dead, live channel.Channel) {
			GinkgoHelper()
			h = createFolder(ctx, nil)
			name := UniqueChannelName()
			dead = deleteShown(ctx, name, &h.Key)
			live = createShown(ctx, name, nil)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).SetGroup(ctx, &h.Key, live.Key())
			})).To(Succeed())
			Expect(layer.Channel.TombstonesOf(ctx, db, dead.Key())).To(HaveLen(1))
			return h, dead, live
		}
		deleteOf := func(live channel.Channel) apiimpact.Change {
			return apiimpact.Change{Variant: apiimpact.DeleteChange{
				Records: []resource.ID{channel.ResourceID(live.Key())},
			}}
		}
		// expectKept checks that live and the waiting tombstone of dead remain.
		expectKept := func(ctx SpecContext, dead, live channel.Channel) {
			GinkgoHelper()
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(live.Key())).
				Exists(ctx, db)).To(BeTrue())
			Expect(layer.Channel.TombstonesOf(ctx, db, dead.Key())).To(HaveLen(1))
			Expect(layer.Channel.TombstonesOf(ctx, db, live.Key())).Error().To(
				MatchError(query.ErrNotFound),
			)
		}

		It("Should plan the replace for a subject that can retrieve each record and "+
			"folder", func(ctx SpecContext) {
			h, dead, live := waiting(ctx)
			u := createUser(
				ctx,
				channel.ResourceID(live.Key()),
				channel.ResourceID(dead.Key()),
				h.ResourceID(),
			)
			planned := MustSucceed(plan(
				AuthedCtx(ctx, u),
				apiimpact.PlanRequest{Change: deleteOf(live)},
			))
			deleted, ok := planned.Variant.(apiimpact.DeleteResponse)
			Expect(ok).To(BeTrue())
			Expect(deleted.Plan.Entries).To(ConsistOf(SatisfyAll(
				HaveField("Record", channel.ResourceID(dead.Key())),
				HaveField("Effect", impact.EffectDelete),
				HaveField("Path", HaveValue(Equal(h.Name+"."+live.Name))),
			)))
		})

		It("Should refuse the plan when the subject cannot retrieve the folder of the "+
			"tombstone", func(ctx SpecContext) {
			h, dead, live := waiting(ctx)
			u := createUser(
				ctx,
				channel.ResourceID(live.Key()),
				channel.ResourceID(dead.Key()),
			)
			Expect(plan(
				AuthedCtx(ctx, u),
				apiimpact.PlanRequest{Change: deleteOf(live)},
			)).Error().To(refused(h.Key.String(), h.Name))
			expectKept(ctx, dead, live)
		})

		It("Should refuse the plan when the subject cannot retrieve the deleted "+
			"channel of the tombstone", func(ctx SpecContext) {
			h, dead, live := waiting(ctx)
			u := createUser(ctx, channel.ResourceID(live.Key()), h.ResourceID())
			Expect(plan(
				AuthedCtx(ctx, u),
				apiimpact.PlanRequest{Change: deleteOf(live)},
			)).Error().To(refused(dead.Key().String()))
			expectKept(ctx, dead, live)
		})

		It("Should refuse the apply when the subject cannot retrieve the folder of "+
			"the tombstone, and write nothing", func(ctx SpecContext) {
			h, dead, live := waiting(ctx)
			u := createUser(
				ctx,
				channel.ResourceID(live.Key()),
				channel.ResourceID(dead.Key()),
			)
			planned := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				[]resource.ID{channel.ResourceID(live.Key())},
				impact.PlanOptions{},
			))
			Expect(planned.Entries).To(HaveLen(1))
			Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: deleteOf(live),
				Token:  planned.Token,
			})).Error().To(refused(h.Key.String(), h.Name))
			expectKept(ctx, dead, live)
		})
	})

	Describe("A folder change with a tombstone in the folder", func() {
		deleteOf := func(g group.Group) apiimpact.Change {
			return apiimpact.Change{Variant: apiimpact.DeleteGroupsChange{
				Groups: []group.Key{g.Key},
			}}
		}
		ungroupOf := func(g group.Group) apiimpact.Change {
			return apiimpact.Change{Variant: apiimpact.UngroupGroupsChange{
				Groups: []group.Key{g.Key},
			}}
		}
		// planOf creates a folder g in a folder top with a tombstone in g, and a
		// channel in top at the tombstone's new path when taken is true. It plans
		// change of g for a subject that may act on g and the deleted channel, and on
		// top when it sees top.
		planOf := func(
			ctx SpecContext,
			change func(g group.Group) apiimpact.Change,
			taken bool,
			seesTop bool,
		) (
			top, g group.Group,
			dead channel.Channel,
			res apiimpact.Response,
			err error,
		) {
			GinkgoHelper()
			top = createFolder(ctx, nil)
			g = createFolder(ctx, &top)
			name := UniqueChannelName()
			dead = deleteShown(ctx, name, &g.Key)
			if taken {
				createShown(ctx, name, &top.Key)
			}
			objects := []resource.ID{g.ResourceID(), channel.ResourceID(dead.Key())}
			if seesTop {
				objects = append(objects, top.ResourceID())
			}
			u := createUser(ctx, objects...)
			res, err = plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{Change: change(g)})
			return top, g, dead, res, err
		}
		entriesOf := func(res apiimpact.Response) []impact.Entry {
			switch v := res.Variant.(type) {
			case apiimpact.DeleteGroupsResponse:
				return v.Plan.Entries
			case apiimpact.UngroupGroupsResponse:
				return v.Plan.Entries
			}
			Fail("the response is not of a folder change")
			return nil
		}

		DescribeTable("Should plan the tombstone for a subject that can retrieve each "+
			"folder on its path", func(
			ctx SpecContext,
			change func(g group.Group) apiimpact.Change,
			taken bool,
			effect impact.Effect,
		) {
			top, g, dead, res, err := planOf(ctx, change, taken, true)
			Expect(err).ToNot(HaveOccurred())
			Expect(entriesOf(res)).To(ContainElement(SatisfyAll(
				HaveField("Record", channel.ResourceID(dead.Key())),
				HaveField("Effect", effect),
				HaveField(
					"Path",
					HaveValue(Equal(top.Name+"."+g.Name+"."+dead.Name)),
				),
			)))
		},
			Entry("a delete", deleteOf, false, impact.EffectDelete),
			Entry("an ungroup", ungroupOf, true, impact.EffectDrop),
		)

		DescribeTable("Should refuse the plan when the subject cannot retrieve a "+
			"folder above the folder", func(
			ctx SpecContext,
			change func(g group.Group) apiimpact.Change,
			taken bool,
		) {
			top, g, dead, _, err := planOf(ctx, change, taken, false)
			Expect(err).To(refused(top.Key.String(), top.Name))
			Expect(layer.Group.NewRetrieve().
				Where(group.MatchKeys(g.Key)).
				Exists(ctx, db)).To(BeTrue())
			Expect(layer.Channel.TombstonesOf(ctx, db, dead.Key())).To(
				ConsistOf(HaveField("Group", HaveValue(Equal(g.Key)))),
			)
		},
			Entry("a delete", deleteOf, false),
			Entry("an ungroup", ungroupOf, true),
		)
	})
})
