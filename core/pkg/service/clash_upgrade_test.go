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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	arcfolder "github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Clash upgrade", func() {
	It("Should write the new name into text that v0.62 lexed with dashed names off",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			stored := storeV062(
				ctx,
				n,
				[]string{channelv1.MetricsHandle, "less"},
				func(cs []channelv1.Channel) { cs[1].Expression = "return metrics-1" },
				folder("Metrics"),
			)
			arcs := storeArcs(ctx, n, []string{"x := metrics-1"}, nil)
			// The layer opens with name validation on, the default, so v0.62 read
			// "metrics-1" as metrics minus 1.
			MustOpenContext(layer.Open(ctx, n))
			Expect(handlesOf(ctx, n, stored)[stored[0].Key()]).To(Equal("metrics_2"))
			Expect(
				expressionOf(ctx, n, stored[1].Key()),
			).To(Equal("return metrics_2-1"))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal("x := metrics_2-1"))
		})

	It(
		"Should keep a calculation on the channel with the highest key when a channel in "+
			"another folder holds the old name",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			plant := folder("Plant")
			stored := storeV062(
				ctx,
				n,
				[]string{channelv1.MetricsHandle, channelv1.MetricsHandle, "doubled"},
				func(cs []channelv1.Channel) {
					cs[0].Group = &plant.Key
					cs[2].Expression = "return metrics * 2"
				},
				plant,
				folder("Metrics"),
			)
			// "metrics" reads the channel with the highest key: the top-level one.
			bound, other := stored[1].Key(), stored[0].Key()
			Expect(bound).To(BeNumerically(">", other))
			l := MustOpenContext(layer.Open(ctx, n))
			names := handlesOf(ctx, n, stored)
			Expect(names[bound]).To(Equal("metrics_2"))
			Expect(names[other]).To(Equal(channelv1.MetricsHandle))
			var calc channel.Channel
			Expect(gorp.BindValue(gorp.NewRetrieve[channel.Key, *channel.Channel]().
				Where(gorp.MatchKeys[channel.Key, *channel.Channel](stored[2].Key())),
				&calc).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(l.Calculation.Inputs(ctx, n.DB, channel.Keys{calc.Key()})).
				To(ConsistOf(bound))
		},
	)

	It("Should number one of two channels whose names differ only in case, and move "+
		"the text to it", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{"PT1", "pt1", "Ox_Tank_PT", "summed"},
			func(cs []channelv1.Channel) {
				cs[3].Expression = "return PT1 + pt1 * Ox_Tank_PT"
			},
		)
		arcs := storeArcs(ctx, n, []string{"x := PT1 - pt1"}, nil)
		MustOpenContext(layer.Open(ctx, n))
		handles := handlesOf(ctx, n, stored)
		Expect(handles[stored[0].Key()]).To(Equal("PT1_2"))
		Expect(handles[stored[1].Key()]).To(Equal("pt1"))
		Expect(handles[stored[2].Key()]).To(Equal("Ox_Tank_PT"))
		Expect(expressionOf(ctx, n, stored[3].Key())).
			To(Equal("return PT1_2 + pt1 * Ox_Tank_PT"))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal("x := PT1_2 - pt1"))
		Expect(renameStatuses(ctx, n)).To(HaveKey("PT1_2"))
	})

	It("Should not let a local of the new name capture the read of a renamed channel",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			stored := storeV062(
				ctx,
				n,
				[]string{channelv1.MetricsHandle, "scaled", "pt", "control"},
				func(cs []channelv1.Channel) {
					cs[1].Expression = "metrics_2 f32 := 2.0\nreturn metrics * metrics_2"
					cs[3].Expression = "pt_2 f32 := 2.0\nreturn pt * pt_2"
				},
				folder("Metrics"),
			)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(handlesOf(ctx, n, stored)[stored[0].Key()]).To(Equal("metrics_2"))
			var calcs []channel.Channel
			Expect(gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel]().
				Where(gorp.MatchKeys[channel.Key, *channel.Channel](
					stored[1].Key(),
					stored[3].Key(),
				)), &calcs).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(calcs).To(HaveLen(2))
			byKey := map[channel.Key]channel.Channel{}
			for _, c := range calcs {
				byKey[c.Key()] = c
			}
			// The same shape with a channel that keeps its name reads the channel.
			Expect(l.Calculation.Inputs(
				ctx,
				n.DB,
				channel.Keys{byKey[stored[3].Key()].Key()},
			)).To(ConsistOf(stored[2].Key()))
			// A local in scope holds the new name, so only quotes name the channel.
			Expect(expressionOf(ctx, n, byKey[stored[1].Key()].Key())).
				To(Equal("metrics_2 f32 := 2.0\nreturn 'metrics_2' * metrics_2"))
			Expect(keptStatuses(ctx, n)).To(BeEmpty())
		})

	It("Should write the path of handles of a renamed channel in a folder with a "+
		"space in its name", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		stand := folder("Stand A")
		// "pt" reads the user's channel, the higher key, and the built-in of the name
		// in its folder takes the name from it.
		stored := storeV062(
			ctx,
			n,
			[]string{"pt", "pt", "doubled"},
			func(cs []channelv1.Channel) {
				cs[0].Internal, cs[0].Group = true, &stand.Key
				cs[1].Group = &stand.Key
				cs[2].Expression = "return pt * 2"
			},
			stand,
		)
		MustOpenContext(layer.Open(ctx, n))
		Expect(handlesOf(ctx, n, stored)[stored[1].Key()]).To(Equal("pt_2"))
		Expect(expressionOf(ctx, n, stored[2].Key())).
			To(Equal("return stand_a.pt_2 * 2"))
		Expect(keptStatuses(ctx, n)).To(BeEmpty())
	})

	It("Should leave a graph function body that reads its own input of the old name",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			storeV062(
				ctx,
				n,
				[]string{channelv1.MetricsHandle},
				func([]channelv1.Channel) {},
				folder("Metrics"),
			)
			storeArcs(ctx, n, nil, nil)
			isRoot := func(_ gorp.Context, d *arcfolder.Folder) (bool, error) {
				return d.Parent == nil, nil
			}
			var root arcfolder.Folder
			Expect(
				gorp.BindValue(gorp.NewRetrieve[arcfolder.Key, *arcfolder.Folder]().
					Where(gorp.Match(isRoot)), &root).
					Exec(ctx, n.DB),
			).To(Succeed())
			// v0.62 binds the input in the scope of the function, so the body reads the
			// input and not the channel metrics.
			const body = "{ return metrics * 2 }"
			a := svcarc.Arc{Variant: svcarc.AutomationArc{Base: svcarc.Base{
				Key:    uuid.New(),
				Name:   "graph",
				Folder: &root.Key,
				Source: svcarc.Source{Variant: svcarc.GraphSource{Graph: graph.Graph{
					Functions: ir.Functions{{
						Key: "scale",
						Inputs: types.Params{
							{Name: channelv1.MetricsHandle, Type: types.F64()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: body},
					}},
				}}},
			}}}
			Expect(gorp.WrapWriter[svcarc.Key, *svcarc.Arc](n.DB).Set(ctx, &a)).
				To(Succeed())
			MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, a.Base().Key)).To(Equal(body))
		})

	It("Should report the reserved handle of a metrics channel when the store held no "+
		"metrics folder", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeV062(
			ctx,
			n,
			[]string{channelv1.MetricsHandle},
			func([]channelv1.Channel) {},
		)
		MustOpenContext(layer.Open(ctx, n))
		statuses := renameStatuses(ctx, n)
		Expect(statuses).To(HaveLen(1))
		Expect(statuses["metrics_2"].Description).To(Equal(
			`The upgrade gave channel "metrics" the handle "metrics_2", because the ` +
				`Core keeps the top-level handle "metrics" for its metrics folder. Use ` +
				"the handle in each reference to the channel outside Synnax.",
		))
	})

	It("Should keep the names of two top-level Metrics folders, and report neither",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			first, second := folder("Metrics"), folder("Metrics")
			first.Key = uuid.MustParse("00000000-0000-4000-8000-000000000001")
			second.Key = uuid.MustParse("00000000-0000-4000-8000-000000000002")
			storeV062(ctx, n, nil, func([]channelv1.Channel) {}, first, second)
			MustOpenContext(layer.Open(ctx, n))
			Expect(folderOf(ctx, n, first.Key)).To(SatisfyAll(
				HaveField("Name", "Metrics"),
				HaveField("Handle", "metrics"),
			))
			Expect(folderOf(ctx, n, second.Key)).To(SatisfyAll(
				HaveField("Name", "Metrics"),
				HaveField("Handle", "metrics_2"),
			))
			Expect(renameStatuses(ctx, n)).To(BeEmpty())
		})
})
