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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	v14 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v14"
	colorv2 "github.com/synnaxlabs/x/color/versions/v2"
	color "github.com/synnaxlabs/x/color/versions/v3"
	"github.com/synnaxlabs/x/defaults"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	text "github.com/synnaxlabs/x/text/versions/v0"
)

var _ = Describe("Readouts", func() {
	lift := func(ctx SpecContext, old v13.NodeConfigVariant) v14.ReadoutNodeConfig {
		GinkgoHelper()
		out := MustSucceed(v14.MigrateNodeConfig(ctx, v13.NodeConfig{Variant: old}))
		return MustBeOK(asReadout(out))
	}

	DescribeTable("Should give a state indicator the text of its size",
		func(ctx SpecContext, size v13.ComponentSize, px, weight int) {
			Expect(lift(ctx, v13.StateIndicatorNodeConfig{Size: size}).TextStyle).
				To(Equal(fixedText(px, weight)))
		},
		Entry("tiny", v13.ComponentSizeTiny, 12, 400),
		Entry("small", v13.ComponentSizeSmall, 14, 450),
		Entry("medium", v13.ComponentSizeMedium, 16, 500),
		Entry("large", v13.ComponentSizeLarge, 21, 500),
		Entry("huge", v13.ComponentSizeHuge, 27, 500),
		Entry("none", v13.ComponentSize(""), 16, 500),
	)

	DescribeTable("Should draw a value and a string display at weight 400",
		func(ctx SpecContext, level text.Level, px int) {
			want := fixedText(px, 400)
			Expect(lift(ctx, v13.ValueNodeConfig{Level: level}).TextStyle).
				To(Equal(want))
			Expect(lift(ctx, v13.StringDisplayNodeConfig{Level: level}).TextStyle).
				To(Equal(want))
		},
		Entry("h2", text.LevelH2, 27),
		Entry("h5", text.LevelH5, 14),
		Entry("small", text.LevelSmall, 12),
		Entry("a level that is not valid", text.Level("h9"), 13),
	)

	DescribeTable(
		"Should take the border out of a width that holds it, down to 1",
		func(ctx SpecContext, old, content uint16) {
			display := v13.StringDisplayNodeConfig{InlineSize: old}
			Expect(lift(ctx, display).InlineSize).To(HaveValue(Equal(content)))
			indicator := v13.StateIndicatorNodeConfig{InlineSize: old}
			Expect(lift(ctx, indicator).InlineSize).To(HaveValue(Equal(content)))
		},
		Entry("zero", uint16(0), uint16(1)),
		Entry("the narrowest", uint16(1), uint16(1)),
		Entry("the border alone", uint16(2), uint16(1)),
		Entry("one pixel of content", uint16(3), uint16(1)),
		Entry("the default", uint16(100), uint16(98)),
		Entry("the widest", uint16(65535), uint16(65533)),
	)

	DescribeTable(
		"Should keep the width of a resized value and add its units",
		func(ctx SpecContext, size uint16, units string, level text.Level, want uint16) {
			old := v13.ValueNodeConfig{InlineSize: size, Units: units, Level: level}
			Expect(lift(ctx, old).InlineSize).To(HaveValue(Equal(want)))
		},
		Entry("no units", uint16(90), "", text.LevelH4, uint16(90)),
		Entry("psi at h4", uint16(90), "psi", text.LevelH4, uint16(127)),
		Entry("psi at h1", uint16(90), "psi", text.LevelH1, uint16(151)),
		Entry("a degree sign as one character",
			uint16(90), "°C", text.LevelH4, uint16(119)),
		Entry("zero", uint16(0), "", text.LevelH4, uint16(1)),
		Entry("the widest", uint16(65535), "psi", text.LevelH4, uint16(65535)),
	)

	DescribeTable("Should size a value that nobody resized from its format",
		func(ctx SpecContext, units string) {
			old := v13.ValueNodeConfig{InlineSize: 70, Units: units}
			Expect(lift(ctx, old).InlineSize).To(BeNil())
		},
		Entry("no units", ""),
		Entry("units", "psi"),
	)

	It("Should face a state indicator left and keep the side of the others", func(
		ctx SpecContext,
	) {
		side := v13.LabeledConfig{Orientation: spatial.OuterLocationTop}
		Expect(
			lift(ctx, v13.StateIndicatorNodeConfig{LabeledConfig: side}).Orientation,
		).
			To(Equal(spatial.OuterLocationLeft))
		Expect(lift(ctx, v13.StringDisplayNodeConfig{LabeledConfig: side}).Orientation).
			To(Equal(spatial.OuterLocationTop))
		Expect(lift(ctx, v13.ValueNodeConfig{LabeledConfig: side}).Orientation).
			To(Equal(spatial.OuterLocationTop))
	})

	It("Should fill each field that the old node lacks with its default", func(
		ctx SpecContext,
	) {
		for _, old := range []v13.NodeConfigVariant{
			defaults.Fill(v13.StringDisplayNodeConfig{}),
			defaults.Fill(v13.StateIndicatorNodeConfig{}),
		} {
			want := defaults.Fill(v14.ReadoutNodeConfig{})
			want.InlineSize = new(uint16(98))
			want.Places = unplaced
			got := lift(ctx, old)
			want.TextStyle, want.Label.TextStyle = got.TextStyle, got.Label.TextStyle
			Expect(got).To(Equal(want))
		}
		want := defaults.Fill(v14.ReadoutNodeConfig{})
		want.Places = unplaced
		want.Redline.Bands = []color.Band{}
		got := lift(ctx, defaults.Fill(v13.ValueNodeConfig{}))
		want.TextStyle, want.Label.TextStyle = got.TextStyle, got.Label.TextStyle
		Expect(got).To(Equal(want))
	})

	It("Should drop the fill of a value with bands", func(ctx SpecContext) {
		green := colorv2.Color{G: 200, A: 255}
		old := v13.ValueNodeConfig{FillColor: &green}
		Expect(lift(ctx, old).FillColor).ToNot(BeNil())
		old.Redline.Bands = []colorv2.Band{{Key: "high", Threshold: 7}}
		got := lift(ctx, old)
		Expect(got.FillColor).To(BeNil())
		Expect(got.Redline.Bands).To(HaveLen(1))
	})
})

func asReadout(cfg v14.NodeConfig) (v14.ReadoutNodeConfig, bool) {
	r, ok := cfg.Variant.(v14.ReadoutNodeConfig)
	return r, ok
}
