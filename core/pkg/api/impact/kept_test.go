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
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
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
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc, binder := openRoutes(db, layer)
		plan = planOf(svc.PlanHandler(binder))
		apply = planOf(svc.ApplyHandler(binder))
		proj = project.Project{Name: "kept"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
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
		var value schematic.ValueNodeConfig
		value.SetDefaults()
		value.Channel = ch
		s := schematic.Schematic{
			Name:    "pid",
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
	// expectKept checks the Kept of the plan and of the apply with its token of the
	// delete of ch, as u sees them.
	expectKept := func(ctx SpecContext, ch channel.Channel, objects []resource.ID, n int) {
		GinkgoHelper()
		u := CreateUser(ctx, db, layer)
		Grant(ctx, db, layer, u, all, objects...)
		planned := MustSucceed(plan(
			AuthedCtx(ctx, u),
			apiimpact.PlanRequest{Change: deleteOf(ch)},
		))
		Expect(planned.Kept).To(BeEquivalentTo(n), "the Kept of the plan")
		applied := MustSucceed(apply(
			AuthedCtx(ctx, u),
			apiimpact.ApplyRequest{Change: deleteOf(ch), Token: planned.Token},
		))
		Expect(applied.Kept).To(BeEquivalentTo(n), "the Kept of the apply")
	}

	It("Should count a schematic that the subject can retrieve", func(ctx SpecContext) {
		ch := createChannel(ctx)
		s := createSchematic(ctx, ch.Key())
		expectKept(
			ctx,
			ch,
			[]resource.ID{channel.ResourceID(ch.Key()), schematic.ResourceID(s)},
			1,
		)
	})

	It("Should not count a schematic that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx)
		createSchematic(ctx, ch.Key())
		expectKept(ctx, ch, []resource.ID{channel.ResourceID(ch.Key())}, 0)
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
			expectKept(ctx, x, []resource.ID{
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
			expectKept(ctx, x, []resource.ID{
				channel.ResourceID(x.Key()),
				channel.ResourceID(out.Key()),
				calculation.ResourceID(c.Key),
			}, 0)
		})
	})
})
