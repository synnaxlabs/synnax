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
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	v14 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v14"
	vis "github.com/synnaxlabs/synnax/pkg/service/vis/versions/v0"
	xcolor "github.com/synnaxlabs/x/color/versions/v2"
	"github.com/synnaxlabs/x/defaults"
	notation "github.com/synnaxlabs/x/notation/versions/v0"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	text "github.com/synnaxlabs/x/text/versions/v0"
)

var _ = Describe("Gauges and scales", func() {
	const (
		left   = spatial.OuterLocationLeft
		right  = spatial.OuterLocationRight
		top    = spatial.OuterLocationTop
		bottom = spatial.OuterLocationBottom
	)
	// reading is what numeric and the settings of the specs below become in both.
	reading := func(width uint16) vis.GaugeConfig {
		return vis.GaugeConfig{
			Channel:          1,
			RollingAverage:   4,
			Precision:        new(uint8(3)),
			Notation:         notation.NotationScientific,
			StalenessTimeout: 3 * telem.Second,
			Bounds:           spatial.Endpoints{Lower: 9, Upper: -5},
			Units:            "psi",
			BarColor:         fixed(1),
			BarWidth:         &width,
		}
	}
	seriesOne := &servicecolor.Ref{
		Variant: servicecolor.NamedRef{Key: servicecolor.Series1},
	}

	Describe("A gauge", func() {
		migrate := func(
			ctx SpecContext,
			set func(*v13.GaugeNodeConfig),
		) v14.GaugeNodeConfig {
			GinkgoHelper()
			old := defaults.Fill(v13.GaugeNodeConfig{})
			set(&old)
			out := MustSucceed(v14.MigrateNodeConfig(ctx, v13.NodeConfig{Variant: old}))
			n, ok := out.Variant.(v14.GaugeNodeConfig)
			Expect(ok).To(BeTrue())
			return n
		}

		It("Should keep its settings at three quarters of a circle", func(
			ctx SpecContext,
		) {
			n := migrate(ctx, func(c *v13.GaugeNodeConfig) {
				c.NumericTelemConfig = numeric
				c.StalenessTimeout = 3 * telem.Second
				c.StrokeColor = shade(1)
				c.Bounds = spatial.Bounds{Lower: 9, Upper: -5}
				c.BarWidth = 12
				c.Units = "psi"
			})
			Expect(n.GaugeConfig).To(Equal(reading(12)))
			Expect(n.Shape).To(Equal(v14.GaugeShapeThreeQuarters))
			Expect(n.ScaleVisible).To(BeFalse())
			Expect(n.Validate()).To(Succeed())
		})

		It("Should take the first series color when it has none", func(
			ctx SpecContext,
		) {
			n := migrate(ctx, func(*v13.GaugeNodeConfig) {})
			Expect(n.BarColor).To(Equal(seriesOne))
		})

		It("Should have a bar of at least 1 px", func(ctx SpecContext) {
			n := migrate(ctx, func(c *v13.GaugeNodeConfig) { c.BarWidth = 0 })
			Expect(n.BarWidth).To(HaveValue(BeEquivalentTo(1)))
		})

		DescribeTable(
			"Should take the size closest to its level",
			func(ctx SpecContext, level text.Level, size v14.ComponentSize) {
				n := migrate(ctx, func(c *v13.GaugeNodeConfig) { c.Level = level })
				Expect(n.Size).To(Equal(size))
			},
			Entry("tiny", text.LevelTiny, v14.ComponentSizeTiny),
			Entry("small", text.LevelSmall, v14.ComponentSizeTiny),
			Entry("p", text.LevelP, v14.ComponentSizeTiny),
			Entry("h5", text.LevelH5, v14.ComponentSizeSmall),
			Entry("h4", text.LevelH4, v14.ComponentSizeMedium),
			Entry("h3", text.LevelH3, v14.ComponentSizeMedium),
			Entry("h2", text.LevelH2, v14.ComponentSizeLarge),
			Entry("h1", text.LevelH1, v14.ComponentSizeHuge),
			Entry(
				"a level that is not valid",
				text.Level("h9"),
				v14.ComponentSizeSmall,
			),
		)

		It("Should keep its place", func(ctx SpecContext) {
			at := spatial.XY{X: 40, Y: -7}
			n := MustSucceed(v14.MigrateNode(ctx, v13.Node{
				Position: at,
				Config:   v13.NodeConfig{Variant: v13.GaugeNodeConfig{}},
			}))
			Expect(n.Position).To(Equal(at))
		})
	})

	Describe("A scale", func() {
		migrate := func(
			ctx SpecContext,
			set func(*v13.ScaleNodeConfig),
		) v14.ScaleNodeConfig {
			GinkgoHelper()
			old := defaults.Fill(v13.ScaleNodeConfig{})
			set(&old)
			out := MustSucceed(v14.MigrateNodeConfig(ctx, v13.NodeConfig{Variant: old}))
			n, ok := out.Variant.(v14.ScaleNodeConfig)
			Expect(ok).To(BeTrue())
			return n
		}

		It("Should keep its settings, its direction, and the size of its bar", func(
			ctx SpecContext,
		) {
			n := migrate(ctx, func(c *v13.ScaleNodeConfig) {
				c.NumericTelemConfig = numeric
				c.StalenessTimeout = 3 * telem.Second
				c.LevelColor = shade(1)
				c.Bounds = spatial.Bounds{Lower: 9, Upper: -5}
				c.Units = "psi"
				c.Orientation = bottom
				c.Dimensions = spatial.Dimensions{Width: 34, Height: 160}
			})
			Expect(n.GaugeConfig).To(Equal(reading(34)))
			Expect(n.Orientation).To(Equal(bottom))
			Expect(n.Length).To(BeEquivalentTo(160))
			Expect(n.Size).To(Equal(v14.ComponentSizeMedium))
			Expect(n.ScaleHidden).To(BeFalse())
			Expect(n.ReadoutHidden).To(BeFalse())
			Expect(n.Validate()).To(Succeed())
		})

		DescribeTable("Should round its bar to at least 1 px", func(
			ctx SpecContext,
			facing spatial.OuterLocation,
			dims spatial.Dimensions,
			width, length int,
		) {
			n := migrate(ctx, func(c *v13.ScaleNodeConfig) {
				c.Orientation, c.Dimensions = facing, dims
			})
			Expect(n.BarWidth).To(HaveValue(BeEquivalentTo(width)))
			Expect(n.Length).To(BeEquivalentTo(length))
		},
			Entry("standing", top,
				spatial.Dimensions{Width: 20.4, Height: 99.5}, 20, 100),
			Entry("lying", left, spatial.Dimensions{Width: 200, Height: 12}, 12, 200),
			Entry("lying the other way", right,
				spatial.Dimensions{Width: 200, Height: 12}, 12, 200),
			Entry("with no room", top, spatial.Dimensions{}, 1, 1),
			Entry("below zero", top, spatial.Dimensions{Width: -4, Height: -2}, 1, 1),
			Entry("longer than a length can be", top,
				spatial.Dimensions{Width: 5, Height: 1e6}, 5, 65535),
		)

		It("Should take the first series color when its level has none", func(
			ctx SpecContext,
		) {
			n := migrate(ctx, func(*v13.ScaleNodeConfig) {})
			Expect(n.BarColor).To(Equal(seriesOne))
		})

		It("Should draw no bar for a level that is hidden", func(ctx SpecContext) {
			n := migrate(ctx, func(c *v13.ScaleNodeConfig) {
				c.LevelColor, c.LevelHidden = shade(1), true
			})
			Expect(n.BarColor).To(Equal(&servicecolor.Ref{
				Variant: servicecolor.FixedRef{Value: xcolor.Color{}},
			}))
		})

		It("Should hide the scale and the readout that were hidden", func(
			ctx SpecContext,
		) {
			n := migrate(ctx, func(c *v13.ScaleNodeConfig) { c.ScaleHidden = true })
			Expect(n.ScaleHidden).To(BeTrue())
			Expect(n.ReadoutHidden).To(BeFalse())
			n = migrate(ctx, func(c *v13.ScaleNodeConfig) { c.CaretHidden = true })
			Expect(n.ScaleHidden).To(BeFalse())
			Expect(n.ReadoutHidden).To(BeTrue())
		})

		// The bar of each old node below starts at (500, 500). In a v14 node of medium
		// size it starts at (48, 30) when it stands and at (16, 40) when it lies, and
		// at (48, 8) and (16, 10) with no readout.
		DescribeTable("Should move its node so its bar stays where it was", func(
			ctx SpecContext,
			facing, side spatial.OuterLocation,
			scaleHidden, caretHidden bool,
			before, after spatial.XY,
		) {
			old := defaults.Fill(v13.ScaleNodeConfig{})
			old.Orientation, old.Side = facing, side
			old.ScaleHidden, old.CaretHidden = scaleHidden, caretHidden
			n := MustSucceed(v14.MigrateNode(ctx, v13.Node{
				Position: before,
				Config:   v13.NodeConfig{Variant: old},
			}))
			Expect(n.Position).To(Equal(after))
		},
			Entry("standing, ticks on the right", top, right, false, false,
				spatial.XY{X: 500, Y: 500}, spatial.XY{X: 452, Y: 470}),
			Entry("standing, ticks on the left", bottom, left, false, false,
				spatial.XY{X: 474, Y: 500}, spatial.XY{X: 452, Y: 470}),
			Entry("standing, ticks stored on the top", top, top, false, false,
				spatial.XY{X: 474, Y: 500}, spatial.XY{X: 452, Y: 470}),
			Entry("standing, ticks stored on the bottom", top, bottom, false, false,
				spatial.XY{X: 500, Y: 500}, spatial.XY{X: 452, Y: 470}),
			Entry("standing, with no ticks", top, left, true, false,
				spatial.XY{X: 500, Y: 500}, spatial.XY{X: 452, Y: 470}),
			Entry("standing, with no readout", top, right, false, true,
				spatial.XY{X: 500, Y: 500}, spatial.XY{X: 452, Y: 492}),
			Entry("lying, ticks on the bottom", right, bottom, false, false,
				spatial.XY{X: 500, Y: 500}, spatial.XY{X: 484, Y: 460}),
			Entry("lying, ticks on the top", left, top, false, false,
				spatial.XY{X: 500, Y: 474}, spatial.XY{X: 484, Y: 460}),
			Entry("lying, ticks stored on the left", right, left, false, false,
				spatial.XY{X: 500, Y: 474}, spatial.XY{X: 484, Y: 460}),
			Entry("lying, with no ticks", right, top, true, false,
				spatial.XY{X: 500, Y: 500}, spatial.XY{X: 484, Y: 460}),
			Entry("lying, with no readout", right, bottom, false, true,
				spatial.XY{X: 500, Y: 500}, spatial.XY{X: 484, Y: 490}),
		)
	})
})
