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
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Import of an old Console file", Ordered, ContinueOnFailure, func() {
	const (
		light    = `"key": "light"`
		actuator = `
				"key": "customActuator",
				"specKey": "6f2c1f0e-8d0c-4f7a-9d55-0c6f4d1f7a10"`
	)
	var (
		layer *service.Layer
		db    *gorp.DB
		proj  project.Project
		u     user.User
		plan  freighter.UnaryHandler[apiimpact.PlanRequest, impact.Plan]
		apply freighter.UnaryHandler[apiimpact.ApplyRequest, impact.Plan]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc, binder := openRoutes(db, layer)
		plan = importPlanOf(svc.PlanHandler(binder))
		apply = importPlanOf(svc.ApplyHandler(binder))
		proj = project.Project{Name: "Stand"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		u = CreateUser(ctx, db, layer)
		grant := func(action access.Action, objects ...resource.ID) {
			Grant(ctx, db, layer, u, []access.Action{action}, objects...)
		}
		grant(
			access.ActionCreate,
			resource.ID{Type: resource.TypeLineplot},
			resource.ID{Type: resource.TypeSchematic},
			resource.ID{Type: resource.TypeEnumeration},
		)
		grant(access.ActionUpdate, project.ResourceID(proj.Key))
		grant(
			access.ActionRetrieve,
			project.ResourceID(proj.Key),
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeColor},
			resource.ID{Type: resource.TypeEnumeration},
			resource.ID{Type: resource.TypeSchematicSymbol},
		)
	})

	createChannel := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name: UniqueChannelName(), DataType: telem.Float32T, Virtual: true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	drop := func(_ SpecContext, ch channel.Channel) map[string]impact.Effect {
		return map[string]impact.Effect{ch.ResourceID().String(): impact.EffectDrop}
	}

	remove := func(
		ctx SpecContext, ch channel.Channel,
	) map[string]impact.Effect {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		return nil
	}

	// importWithout plans the import of file with picks, expects the plan to drop the
	// link to lost, and applies it. It returns the key of the new record.
	importWithout := func(
		ctx SpecContext,
		file string,
		lost channel.Channel,
		picks map[string]impact.Effect,
	) uuid.UUID {
		GinkgoHelper()
		change := apiimpact.Change{Variant: apiimpact.ImportChange{
			File:     file,
			Filename: "Old.json",
			Parent:   new(project.ResourceID(proj.Key)),
		}}
		p := MustSucceed(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
			Change: change, Picks: picks,
		}))
		Expect(p.Entries).To(ContainElement(And(
			HaveField("Record", lost.ResourceID()),
			HaveField("Effect", impact.EffectDrop),
		)))
		applied := MustSucceed(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: change, Token: p.Token, Picks: picks,
		}))
		Expect(applied.Records).To(HaveLen(1))
		return uuid.MustParse(applied.Records[0].Key)
	}

	// A line of a v5 to v7 file names its channels only in its key, as the text
	// "<y-axis>---<x-axis>---<range>---<x-channel>---<y-channel>".
	DescribeTable("Should keep the style of a plot line that loses its x channel", func(
		ctx SpecContext,
		lose func(SpecContext, channel.Channel) map[string]impact.Effect,
	) {
		x, y := createChannel(ctx), createChannel(ctx)
		picks := lose(ctx, x)
		key := importWithout(ctx, fmt.Sprintf(`{
			"version": 6,
			"type": "lineplot",
			"key": "11111111-2222-3333-4444-555555555555",
			"name": "Pressures",
			"title": {"level": "h4", "visible": true},
			"legend": {"hidden": false, "position": {"x": 50, "y": 50}},
			"channels": {
				"x1": %[1]d, "x2": 0, "y1": [%[2]d], "y2": [], "y3": [], "y4": []
			},
			"ranges": {"x1": ["recent"], "x2": []},
			"lines": [{
				"key": "y1---x1---recent---%[1]d---%[2]d",
				"color": "#ff0000",
				"stroke_width": 7.5,
				"downsample": 4,
				"downsample_mode": "average"
			}],
			"rules": []
		}`, x.Key(), y.Key()), x, picks)

		var plot lineplot.LinePlot
		Expect(layer.LinePlot.NewRetrieve().
			Where(lineplot.MatchKeys(key)).
			Entry(&plot).
			Exec(ctx, db)).To(Succeed())
		Expect(plot.Channels.X1).To(BeZero())
		Expect(plot.Channels.Y1).To(Equal([]channel.Key{y.Key()}))
		Expect(plot.Lines).To(HaveLen(1))
		Expect(plot.Lines[0].XChannel).To(BeZero())
		Expect(plot.Lines[0].StrokeWidth).To(Equal(7.5))
	},
		Entry("by a drop in the plan", drop),
		Entry("by a delete before the import", remove),
	)

	DescribeTable("Should store no link to a channel that a node loses", func(
		ctx SpecContext,
		symbol string,
		lose func(SpecContext, channel.Channel) map[string]impact.Effect,
	) {
		lost := createChannel(ctx)
		picks := lose(ctx, lost)
		key := importWithout(ctx, fmt.Sprintf(`{
			"version": "5.0.0",
			"type": "schematic",
			"nodes": [
				{
					"key": "n1",
					"type": "custom",
					"zIndex": 4,
					"position": {"x": 5, "y": 6}
				}
			],
			"edges": [],
			"props": {"n1": {
				%s,
				"color": [250, 250, 250, 1],
				"label": {"label": "Purge", "level": "p"},
				"orientation": "left",
				"scale": 1,
				"source": {
					"type": "source-pipeline",
					"variant": "source",
					"valueType": "boolean",
					"props": {
						"outlet": "threshold",
						"connections": [{"from": "valueStream", "to": "threshold"}],
						"segments": {
							"valueStream": {
								"type": "stream-channel-value",
								"variant": "source",
								"valueType": "number",
								"props": {"channel": %d}
							},
							"threshold": {
								"type": "boolean-source",
								"variant": "source",
								"valueType": "boolean",
								"props": {"trueBound": {"lower": 0.9, "upper": 1.1}}
							}
						}
					}
				}
			}}
		}`, symbol, lost.Key()), lost, picks)

		var sch schematic.Schematic
		Expect(layer.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(key)).
			Entry(&sch).
			Exec(ctx, db)).To(Succeed())
		Expect(sch.Nodes).To(HaveLen(1))
		node, ok := sch.Nodes[0].Config.Variant.(schematic.SymbolNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(node.States).To(HaveLen(1))
		source, ok := node.States[0].Source.Variant.(schematic.ChannelSource)
		Expect(ok).To(BeTrue())
		Expect(source.Key).To(Or(BeNil(), HaveValue(BeZero())))
	},
		Entry("a light, by a drop in the plan", light, drop),
		Entry("a light, by a delete before the import", light, remove),
		Entry("a custom actuator, by a drop in the plan", actuator, drop),
		Entry("a custom actuator, by a delete before the import", actuator, remove),
	)
})
