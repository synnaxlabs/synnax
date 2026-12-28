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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Kept of a delete through the routes", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		proj  project.Project
		plan  freighter.UnaryHandler[apiimpact.PlanRequest, impact.Plan]
		apply freighter.UnaryHandler[apiimpact.ApplyRequest, impact.Plan]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		layer, db = openLayer(ctx)
		svc, binder := openRoutes(db, layer)
		plan = planOf(svc.PlanHandler(binder))
		apply = planOf(svc.ApplyHandler(binder))
		proj = createProject(ctx, db, layer, "kept")
	})

	all := []access.Action{
		access.ActionRetrieve,
		access.ActionUpdate,
		access.ActionDelete,
	}
	createChannel := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	createSchematic := func(ctx SpecContext, ch channel.Key) schematic.Key {
		GinkgoHelper()
		var value schematic.ReadoutNodeConfig
		value.SetDefaults()
		value.Channel = ch
		s := schematic.Schematic{
			Name:    uuid.New().String(),
			Project: &proj.Key,
			Nodes: []schematic.Node{{
				Key:    "value",
				Config: schematic.NodeConfig{Variant: value},
			}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Schematic.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		return s.Key
	}
	// expectKept checks the Kept of the plan and of the apply with its token of change,
	// as a user with access to objects sees them.
	expectKept := func(
		ctx SpecContext,
		change apiimpact.Change,
		objects []resource.ID,
		n int,
	) {
		GinkgoHelper()
		u := CreateUser(ctx, db, layer)
		Grant(ctx, db, layer, u, all, objects...)
		planned := MustSucceed(plan(
			AuthedCtx(ctx, u),
			apiimpact.PlanRequest{Change: change},
		))
		Expect(planned.Kept).To(BeEquivalentTo(n), "the Kept of the plan")
		applied := MustSucceed(apply(
			AuthedCtx(ctx, u),
			apiimpact.ApplyRequest{Change: change, Token: planned.Token},
		))
		Expect(applied.Kept).To(BeEquivalentTo(n), "the Kept of the apply")
	}

	It("Should count a schematic that the subject can retrieve", func(ctx SpecContext) {
		ch := createChannel(ctx)
		s := createSchematic(ctx, ch.Key())
		expectKept(
			ctx,
			deleteOf(ch),
			[]resource.ID{channel.ResourceID(ch.Key()), schematic.ResourceID(s)},
			1,
		)
	})

	It("Should not count a schematic that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx)
		createSchematic(ctx, ch.Key())
		expectKept(ctx, deleteOf(ch), []resource.ID{channel.ResourceID(ch.Key())}, 0)
	})

	Describe("A calculation", func() {
		// createCalc creates a calculation that reads x and y, and returns it with its
		// output.
		createCalc := func(
			ctx SpecContext,
			x, y channel.Channel,
		) (calculation.Calculation, channel.Channel) {
			GinkgoHelper()
			out := createChannel(ctx)
			c := calculation.Calculation{
				Output:     out.Key(),
				Expression: "return " + x.Name + " + " + y.Name,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Calculation.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			return c, out
		}

		It("Should count a calculation that the subject can read", func(
			ctx SpecContext,
		) {
			x, y := createChannel(ctx), createChannel(ctx)
			c, out := createCalc(ctx, x, y)
			expectKept(ctx, deleteOf(x), []resource.ID{
				channel.ResourceID(x.Key()),
				channel.ResourceID(y.Key()),
				channel.ResourceID(out.Key()),
				calculation.ResourceID(c.Key),
			}, 1)
		})

		It("Should not count a calculation that reads a channel that the subject "+
			"cannot retrieve", func(ctx SpecContext) {
			x, y := createChannel(ctx), createChannel(ctx)
			c, out := createCalc(ctx, x, y)
			expectKept(ctx, deleteOf(x), []resource.ID{
				channel.ResourceID(x.Key()),
				channel.ResourceID(out.Key()),
				calculation.ResourceID(c.Key),
			}, 0)
		})
	})

	Describe("A range that recorded the commit of a project", func() {
		const hash = "3b4fcf4924f0c1d2e3f405162738495a6b7c8d9e"
		// attach creates a range that recorded the commit of p.
		attach := func(ctx SpecContext, p project.Project) ranger.Range {
			GinkgoHelper()
			r := ranger.Range{Name: "Hot fire", TimeRange: telem.NewRangeSeconds(1, 5)}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := layer.Ranger.NewWriter(tx)
				if err := w.Create(ctx, &r); err != nil {
					return err
				}
				return w.AttachConfiguration(ctx, r.Key, ranger.Configuration{
					Time:    telem.Now(),
					Commits: []ranger.UnitCommit{{Project: &p.Key, Hash: hash}},
				})
			})).To(Succeed())
			return r
		}
		deleteProject := func(p project.Project) apiimpact.Change {
			return apiimpact.Change{Variant: apiimpact.DeleteChange{
				Records: []resource.ID{p.ResourceID()},
			}}
		}
		// expectCommitOf checks that the range r still holds the commit of p.
		expectCommitOf := func(ctx SpecContext, r ranger.Range, p project.Project) {
			GinkgoHelper()
			var stored ranger.Range
			Expect(layer.Ranger.NewRetrieve().
				Where(ranger.MatchKeys(r.Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Configuration).ToNot(BeNil())
			Expect(stored.Configuration.Commits).To(ConsistOf(
				ranger.UnitCommit{Project: &p.Key, Hash: hash},
			))
		}

		It("Should count when the subject can retrieve it, and keep the commit", func(
			ctx SpecContext,
		) {
			p := createProject(ctx, db, layer, "recorded")
			r := attach(ctx, p)
			expectKept(
				ctx,
				deleteProject(p),
				[]resource.ID{p.ResourceID(), ranger.ResourceID(r.Key)},
				1,
			)
			expectCommitOf(ctx, r, p)
		})

		It("Should not count when the subject cannot retrieve it", func(
			ctx SpecContext,
		) {
			p := createProject(ctx, db, layer, "hidden")
			r := attach(ctx, p)
			expectKept(ctx, deleteProject(p), []resource.ID{p.ResourceID()}, 0)
			expectCommitOf(ctx, r, p)
		})
	})
})

// treePlanOf returns h with the plan of its move, rename, or ungroup response.
func treePlanOf[RQ freighter.Payload](
	h freighter.UnaryHandler[RQ, apiimpact.Response],
) freighter.UnaryHandler[RQ, impact.Plan] {
	return func(ctx context.Context, req RQ) (impact.Plan, error) {
		GinkgoHelper()
		res, err := h(ctx, req)
		if err != nil {
			return impact.Plan{}, err
		}
		switch v := res.Variant.(type) {
		case apiimpact.MoveChannelsResponse:
			return v.Plan, nil
		case apiimpact.RenameChannelResponse:
			return v.Plan, nil
		case apiimpact.UngroupGroupsResponse:
			return v.Plan, nil
		}
		Fail("the response holds no plan of a tree change")
		return impact.Plan{}, nil
	}
}

var _ = Describe("Kept of a tree change through the routes", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		proj  project.Project
		plan  freighter.UnaryHandler[apiimpact.PlanRequest, impact.Plan]
		apply freighter.UnaryHandler[apiimpact.ApplyRequest, impact.Plan]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		layer, db = openLayer(ctx)
		svc, binder := openRoutes(db, layer)
		plan = treePlanOf(svc.PlanHandler(binder))
		apply = treePlanOf(svc.ApplyHandler(binder))
		proj = createProject(ctx, db, layer, "kept")
	})

	all := []access.Action{
		access.ActionRetrieve,
		access.ActionUpdate,
		access.ActionDelete,
	}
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
	createChannel := func(ctx SpecContext, name string, g *group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
		if g != nil {
			ch.Group = &g.Key
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// deleteCommanded creates a channel in g that a schematic button commands, and
	// deletes it, so a tombstone keeps its path and a heal leaves the button on it. It
	// returns the channel and the schematic.
	deleteCommanded := func(
		ctx SpecContext,
		g group.Group,
	) (channel.Channel, resource.ID) {
		GinkgoHelper()
		dead := createChannel(ctx, UniqueChannelName(), &g)
		var button schematic.ButtonNodeConfig
		button.SetDefaults()
		button.CommandChannel = dead.Key()
		s := schematic.Schematic{
			Name:    uuid.New().String(),
			Project: &proj.Key,
			Nodes: []schematic.Node{{
				Key:    "button",
				Config: schematic.NodeConfig{Variant: button},
			}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Schematic.NewWriter(tx).Create(ctx, &s); err != nil {
				return err
			}
			return layer.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
		})).To(Succeed())
		return dead, schematic.ResourceID(s.Key)
	}
	// expectKept checks the Kept of the plan and of the apply of change, as a user
	// that may retrieve, update, and delete objects sees them.
	expectKept := func(
		ctx SpecContext,
		change apiimpact.Change,
		objects []resource.ID,
		n int,
	) {
		GinkgoHelper()
		u := CreateUser(ctx, db, layer)
		Grant(ctx, db, layer, u, all, objects...)
		planned := MustSucceed(plan(
			AuthedCtx(ctx, u),
			apiimpact.PlanRequest{Change: change},
		))
		Expect(planned.Kept).To(BeEquivalentTo(n), "the Kept of the plan")
		applied := MustSucceed(apply(
			AuthedCtx(ctx, u),
			apiimpact.ApplyRequest{Change: change, Token: planned.Token},
		))
		Expect(applied.Kept).To(BeEquivalentTo(n), "the Kept of the apply")
	}

	// setUp returns a change that heals the tombstone of a channel that a schematic
	// commands, the records the change needs access to, and the schematic.
	type setUp func(ctx SpecContext) (apiimpact.Change, []resource.ID, resource.ID)
	move := func(ctx SpecContext) (apiimpact.Change, []resource.ID, resource.ID) {
		g := createFolder(ctx, nil)
		dead, s := deleteCommanded(ctx, g)
		live := createChannel(ctx, dead.Name, nil)
		return moveTo(g, live), []resource.ID{
			g.ResourceID(),
			channel.ResourceID(dead.Key()),
			channel.ResourceID(live.Key()),
		}, s
	}
	rename := func(ctx SpecContext) (apiimpact.Change, []resource.ID, resource.ID) {
		g := createFolder(ctx, nil)
		dead, s := deleteCommanded(ctx, g)
		live := createChannel(ctx, UniqueChannelName(), &g)
		return apiimpact.Change{Variant: apiimpact.RenameChannelChange{
			Channel: live.Key(),
			Name:    dead.Name,
		}}, []resource.ID{
			g.ResourceID(),
			channel.ResourceID(dead.Key()),
			channel.ResourceID(live.Key()),
		}, s
	}
	ungroup := func(ctx SpecContext) (apiimpact.Change, []resource.ID, resource.ID) {
		p := createFolder(ctx, nil)
		f := createFolder(ctx, &p)
		dead, s := deleteCommanded(ctx, p)
		live := createChannel(ctx, dead.Name, &f)
		return apiimpact.Change{Variant: apiimpact.UngroupGroupsChange{
			Groups: []group.Key{f.Key},
		}}, []resource.ID{
			p.ResourceID(),
			f.ResourceID(),
			channel.ResourceID(dead.Key()),
			channel.ResourceID(live.Key()),
		}, s
	}

	DescribeTable("Should count a schematic that the subject can retrieve",
		func(ctx SpecContext, s setUp) {
			change, objects, held := s(ctx)
			expectKept(ctx, change, append(objects, held), 1)
		},
		Entry("a move", setUp(move)),
		Entry("a rename", setUp(rename)),
		Entry("an ungroup", setUp(ungroup)),
	)

	DescribeTable("Should not count a schematic that the subject cannot retrieve",
		func(ctx SpecContext, s setUp) {
			change, objects, _ := s(ctx)
			expectKept(ctx, change, objects, 0)
		},
		Entry("a move", setUp(move)),
		Entry("a rename", setUp(rename)),
		Entry("an ungroup", setUp(ungroup)),
	)
})
