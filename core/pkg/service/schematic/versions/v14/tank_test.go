// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v14_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	v14 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v14"
	vis "github.com/synnaxlabs/synnax/pkg/service/vis/versions/v0"
	border "github.com/synnaxlabs/x/border/versions/v0"
	"github.com/synnaxlabs/x/defaults"
	notation "github.com/synnaxlabs/x/notation/versions/v0"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A tank", func() {
	migrate := func(ctx SpecContext, set func(*v13.TankNodeConfig)) v14.TankNodeConfig {
		GinkgoHelper()
		old := defaults.Fill(v13.TankNodeConfig{})
		set(&old)
		out := MustSucceed(v14.MigrateSchematic(ctx, v13.Schematic{
			Nodes: []v13.Node{{Key: "n", Config: v13.NodeConfig{Variant: old}}},
		}))
		n, ok := out.Nodes[0].Config.Variant.(v14.TankNodeConfig)
		Expect(ok).To(BeTrue())
		Expect(n.Validate()).To(Succeed())
		return n
	}
	readout := func(side spatial.Location) v14.PlacedItem {
		return v14.PlacedItem{Item: v14.ItemKindReadout, Side: side}
	}

	It("Should keep its settings", func(ctx SpecContext) {
		n := migrate(ctx, func(c *v13.TankNodeConfig) {
			c.Channel = 1
			c.RollingAverage = 4
			c.Precision = new(uint8(3))
			c.Notation = notation.NotationScientific
			c.StalenessTimeout = 3 * telem.Second
			c.Bounds = spatial.Bounds{Lower: 9, Upper: -5}
			c.Units = "psi"
			c.StrokeColor, c.FillColor, c.LevelColor = shade(1), shade(2), shade(3)
			c.LevelHidden = true
			c.Dimensions = spatial.Dimensions{Width: 60, Height: 90}
			c.BorderRadius = &border.Radius{TopLeft: spatial.XY{X: 3, Y: 4}}
		})
		Expect(n.BoundedTelemConfig).To(Equal(vis.BoundedTelemConfig{
			Channel:          1,
			RollingAverage:   4,
			Precision:        new(uint8(3)),
			Notation:         notation.NotationScientific,
			StalenessTimeout: 3 * telem.Second,
			Bounds:           spatial.Endpoints{Lower: 9, Upper: -5},
			Units:            "psi",
		}))
		Expect(n.StrokeColor).To(Equal(fixed(1)))
		Expect(n.FillColor).To(Equal(fixed(2)))
		Expect(n.LevelColor).To(Equal(fixed(3)))
		Expect(n.LevelHidden).To(BeTrue())
		Expect(n.Dimensions).To(Equal(spatial.Dimensions{Width: 60, Height: 90}))
		Expect(n.BorderRadius).
			To(Equal(&border.Radius{TopLeft: spatial.XY{X: 3, Y: 4}}))
	})

	It("Should show no readout and no scale when nobody turned them on", func(
		ctx SpecContext,
	) {
		n := migrate(ctx, func(*v13.TankNodeConfig) {})
		want := defaults.Fill(v14.TankNodeConfig{})
		Expect(n.ReadoutVisible).To(BeFalse())
		Expect(n.ScaleVisible).To(BeFalse())
		Expect(n.ScaleSide).To(Equal(want.ScaleSide))
		Expect(n.LevelColor).To(BeNil())
		Expect(n.Places).To(Equal(unplaced))
	})

	DescribeTable("Should keep a scale on the side that it drew on",
		func(ctx SpecContext, old spatial.OuterLocation, want spatial.XLocation) {
			n := migrate(ctx, func(c *v13.TankNodeConfig) {
				c.ScaleVisible, c.Side = true, old
			})
			Expect(n.ScaleVisible).To(BeTrue())
			Expect(n.ScaleSide).To(Equal(want))
			Expect(n.ReadoutVisible).To(BeFalse())
			Expect(n.Places).To(Equal(unplaced))
		},
		Entry("left", spatial.OuterLocationLeft, spatial.XLocationLeft),
		Entry("right", spatial.OuterLocationRight, spatial.XLocationRight),
		Entry("top", spatial.OuterLocationTop, spatial.XLocationLeft),
		Entry("bottom", spatial.OuterLocationBottom, spatial.XLocationRight),
	)

	It("Should give a hidden scale the default side", func(ctx SpecContext) {
		n := migrate(ctx, func(c *v13.TankNodeConfig) {
			c.Side = spatial.OuterLocationLeft
		})
		Expect(n.ScaleSide).To(Equal(spatial.XLocationRight))
	})

	DescribeTable("Should put the readout where the caret was",
		func(ctx SpecContext, old spatial.OuterLocation, want spatial.Location) {
			n := migrate(ctx, func(c *v13.TankNodeConfig) {
				c.CaretVisible, c.CaretSide = true, old
			})
			Expect(n.ReadoutVisible).To(BeTrue())
			Expect(n.ScaleVisible).To(BeFalse())
			Expect(n.Places.Items).To(HaveExactElements(readout(want)))
			Expect(n.Places.Sides).To(BeEmpty())
		},
		Entry("left", spatial.OuterLocationLeft, left),
		Entry("right", spatial.OuterLocationRight, right),
		Entry("over the surface", spatial.OuterLocationTop, center),
		Entry("under the surface", spatial.OuterLocationBottom, center),
	)

	It("Should put the readout after a label on the same side", func(ctx SpecContext) {
		n := migrate(ctx, func(c *v13.TankNodeConfig) {
			c.CaretVisible, c.CaretSide = true, spatial.OuterLocationTop
			c.Label.Label, c.Label.Orientation = "T-1", center
		})
		Expect(n.Places.Items).To(HaveExactElements(
			v14.PlacedItem{Item: v14.ItemKindLabel, Side: center}, readout(center),
		))
	})

	It("Should place no readout for a hidden caret", func(ctx SpecContext) {
		n := migrate(ctx, func(c *v13.TankNodeConfig) {
			c.CaretSide = spatial.OuterLocationLeft
		})
		Expect(n.Places).To(Equal(unplaced))
	})
})
