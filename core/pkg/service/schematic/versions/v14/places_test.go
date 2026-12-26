// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v14_test

import (
	"reflect"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	v14 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v14"
	control "github.com/synnaxlabs/x/control/versions/v0"
	"github.com/synnaxlabs/x/defaults"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const (
	top    = spatial.LocationTop
	right  = spatial.LocationRight
	bottom = spatial.LocationBottom
	left   = spatial.LocationLeft
	center = spatial.LocationCenter
)

// unplaced is the places of a node whose items nobody moved.
var unplaced = v14.Places{Items: []v14.PlacedItem{}, Sides: []v14.SideLayout{}}

var _ = Describe("Places", func() {
	labeled := func(
		label spatial.Location,
		body spatial.OuterLocation,
	) v13.LabeledConfig {
		l := defaults.Fill(v13.LabeledConfig{})
		l.Label.Label, l.Label.Orientation, l.Orientation = "V-1", label, body
		return l
	}
	toggle := func(
		label, state spatial.Location,
		body spatial.OuterLocation,
	) v13.ToggleConfig {
		t := defaults.Fill(v13.ToggleConfig{})
		t.LabeledConfig = labeled(label, body)
		t.Control.Orientation = state
		return t
	}
	valve := func(
		label, state spatial.Location,
		body spatial.OuterLocation,
	) v13.ValveNodeConfig {
		var v v13.ValveNodeConfig
		v.ToggleConfig = toggle(label, state, body)
		return v
	}
	migrate := func(ctx SpecContext, cfg v13.NodeConfigVariant) v14.Places {
		GinkgoHelper()
		out := MustSucceed(v14.MigrateSchematic(ctx, v13.Schematic{
			Nodes: []v13.Node{{Key: "n", Config: v13.NodeConfig{Variant: cfg}}},
		}))
		return MustBeOK(reflect.TypeAssert[v14.LabeledConfig](
			reflect.ValueOf(out.Nodes[0].Config.Variant).FieldByName("LabeledConfig"),
		)).Places
	}
	name := func(side spatial.Location) v14.PlacedItem {
		return v14.PlacedItem{Item: v14.ItemKindLabel, Side: side}
	}
	state := func(side spatial.Location) v14.PlacedItem {
		return v14.PlacedItem{Item: v14.ItemKindControl, Side: side}
	}

	DescribeTable("Should place only the items that a person moved",
		func(ctx SpecContext, cfg v13.NodeConfigVariant, want ...v14.PlacedItem) {
			places := migrate(ctx, cfg)
			Expect(places.Items).To(HaveExactElements(want))
			Expect(places.Sides).To(BeEmpty())
		},
		Entry("none at the default sides", valve(top, bottom, "left")),
		Entry("none at the default sides of a turned body", valve(top, bottom, "top")),
		Entry("the label", valve(left, bottom, "left"), name(left)),
		Entry("the control state", valve(top, right, "left"), state(right)),
		Entry("both on one side, the label first",
			valve(right, right, "left"), name(right), state(right)),
		Entry("the label under the control state",
			valve(bottom, bottom, "left"), name(bottom)),
		Entry("none for a side that was never stored", valve("", "", "left")),
		Entry("none at the center of a body that cannot hold it",
			valve(center, center, "left")),
		Entry("a label inside a box",
			v13.BoxNodeConfig{LabeledConfig: labeled(center, "left")}, name(center)),
		Entry("a label inside a tank",
			v13.TankNodeConfig{LabeledConfig: labeled(center, "left")}, name(center)),
	)

	It("Should place an item that a person hid", func(ctx SpecContext) {
		v := valve(top, left, "left")
		v.Control.Hidden = true
		Expect(migrate(ctx, v).Items).To(HaveExactElements(state(left)))
	})

	DescribeTable("Should keep the side of the screen when the body turns",
		func(
			ctx SpecContext,
			body spatial.OuterLocation,
			ofLeft, ofRight, ofBottom spatial.Location,
		) {
			Expect(migrate(ctx, valve(left, right, body)).Items).
				To(HaveExactElements(name(ofLeft), state(ofRight)))
			Expect(migrate(ctx, valve(bottom, top, body)).Items[0]).
				To(Equal(name(ofBottom)))
		},
		Entry("left", spatial.OuterLocationLeft, left, right, bottom),
		Entry("right", spatial.OuterLocationRight, right, left, top),
		Entry("top", spatial.OuterLocationTop, top, bottom, left),
		Entry("bottom", spatial.OuterLocationBottom, bottom, top, right),
	)

	DescribeTable("Should read the turn of a switch after it turns upright",
		func(ctx SpecContext, body spatial.OuterLocation, want spatial.Location) {
			var s v13.SwitchNodeConfig
			s.ToggleConfig = toggle(left, bottom, body)
			Expect(migrate(ctx, s).Items).To(HaveExactElements(name(want)))
		},
		Entry("facing right", spatial.OuterLocationRight, left),
		Entry("facing bottom", spatial.OuterLocationBottom, top),
	)

	DescribeTable("Should keep the side of a body that does not turn",
		func(ctx SpecContext, cfg v13.NodeConfigVariant) {
			Expect(migrate(ctx, cfg).Items).To(HaveExactElements(name(left)))
		},
		Entry("tank", v13.TankNodeConfig{LabeledConfig: labeled(left, "top")}),
		Entry("box", v13.BoxNodeConfig{LabeledConfig: labeled(left, "top")}),
		Entry("circle", v13.CircleNodeConfig{LabeledConfig: labeled(left, "top")}),
		Entry("gauge", v13.GaugeNodeConfig{LabeledConfig: labeled(left, "top")}),
		Entry("value", v13.ValueNodeConfig{LabeledConfig: labeled(left, "top")}),
	)

	DescribeTable("Should turn the side of each other body that turns",
		func(ctx SpecContext, cfg v13.NodeConfigVariant) {
			Expect(migrate(ctx, cfg).Items).To(HaveExactElements(name(top)))
		},
		Entry("cylinder", v13.CylinderNodeConfig{LabeledConfig: labeled(left, "top")}),
		Entry("polygon", v13.PolygonNodeConfig{LabeledConfig: labeled(left, "top")}),
		Entry("scale", v13.ScaleNodeConfig{LabeledConfig: labeled(left, "top")}),
	)

	DescribeTable("Should put the control state first where the body drew it first",
		func(ctx SpecContext, cfg v13.NodeConfigVariant) {
			Expect(migrate(ctx, cfg).Items).
				To(HaveExactElements(state(right), name(right)))
		},
		Entry("input", v13.InputNodeConfig{
			LabeledConfig: labeled(right, "left"),
			Control:       v13.ControlStateConfig{Orientation: right},
		}),
		Entry("select", v13.SelectNodeConfig{
			LabeledConfig: labeled(right, "left"),
			Control:       v13.ControlStateConfig{Orientation: right},
		}),
		Entry("setpoint", v13.SetpointNodeConfig{
			LabeledConfig: labeled(right, "left"),
			Control:       v13.ControlStateConfig{Orientation: right},
		}),
	)

	It("Should place nothing for an off-page reference, which draws its label inside",
		func(ctx SpecContext) {
			Expect(migrate(ctx, v13.OffPageReferenceNodeConfig{
				LabeledConfig: labeled(left, "left"),
			})).To(Equal(unplaced))
		},
	)

	DescribeTable("Should refuse a repeated entry",
		func(p v14.Places, message string) {
			Expect(p.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry(
			"an item placed twice",
			v14.Places{
				Items: []v14.PlacedItem{name(left), name(right)},
			},
			"items.1.item: must be unique",
		),
		Entry("a side laid out twice", v14.Places{Sides: []v14.SideLayout{
			{Side: left, Direction: "x", Align: v14.SideAlignStart},
			{Side: left, Direction: "y", Align: v14.SideAlignEnd},
		}}, "sides.1.side: must be unique"),
	)
})

var _ = Describe("MigrateControlStateConfig", func() {
	DescribeTable("Should hide the control state only when v13 showed no part of it",
		func(ctx SpecContext, old v13.ControlStateConfig, hidden bool) {
			old.Authority = new(control.Authority(200))
			old.Orientation = left
			Expect(v14.MigrateControlStateConfig(ctx, old)).
				To(Equal(v14.ControlStateConfig{Hidden: hidden}))
		},
		Entry("nothing hidden", v13.ControlStateConfig{}, false),
		Entry("all hidden", v13.ControlStateConfig{Hidden: true}, true),
		Entry("only the chip hidden", v13.ControlStateConfig{ChipHidden: true}, false),
		Entry("only the indicator hidden",
			v13.ControlStateConfig{IndicatorHidden: true}, false),
		Entry("both parts hidden",
			v13.ControlStateConfig{ChipHidden: true, IndicatorHidden: true}, true),
	)
})
