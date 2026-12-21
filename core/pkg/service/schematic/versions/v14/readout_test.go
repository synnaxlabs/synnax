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
	"github.com/synnaxlabs/x/defaults"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	text "github.com/synnaxlabs/x/text/versions/v0"
)

var _ = Describe("Readouts", func() {
	lift := func(ctx SpecContext, old v13.NodeConfigVariant) v14.ReadoutNodeConfig {
		GinkgoHelper()
		out := MustSucceed(v14.MigrateNodeConfig(ctx, v13.NodeConfig{Variant: old}))
		return MustBeOk(asReadout(out))
	}

	DescribeTable("Should give a state indicator the text level of its size",
		func(ctx SpecContext, size v13.ComponentSize, level text.Level) {
			Expect(lift(ctx, v13.StateIndicatorNodeConfig{Size: size}).Level).
				To(Equal(level))
		},
		Entry("tiny", v13.ComponentSizeTiny, text.LevelSmall),
		Entry("small", v13.ComponentSizeSmall, text.LevelH5),
		Entry("medium", v13.ComponentSizeMedium, text.LevelH4),
		Entry("large", v13.ComponentSizeLarge, text.LevelH3),
		Entry("huge", v13.ComponentSizeHuge, text.LevelH2),
		Entry("none", v13.ComponentSize(""), text.LevelH4),
	)

	DescribeTable(
		"Should take the border out of a width that holds it, down to 1",
		func(ctx SpecContext, old, content uint16) {
			display := v13.StringDisplayNodeConfig{InlineSize: old}
			Expect(lift(ctx, display).InlineSize).To(Equal(content))
			indicator := v13.StateIndicatorNodeConfig{InlineSize: old}
			Expect(lift(ctx, indicator).InlineSize).To(Equal(content))
			Expect(lift(ctx, v13.ValueNodeConfig{InlineSize: old}).InlineSize).
				To(Equal(old))
		},
		Entry("zero", uint16(0), uint16(1)),
		Entry("the narrowest", uint16(1), uint16(1)),
		Entry("the border alone", uint16(2), uint16(1)),
		Entry("one pixel of content", uint16(3), uint16(1)),
		Entry("the default", uint16(100), uint16(98)),
		Entry("the widest", uint16(65535), uint16(65533)),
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
		want := defaults.Fill(v14.ReadoutNodeConfig{})
		// Each old node drew at h4 by default, which a new readout does not.
		want.Level = text.LevelH4
		Expect(lift(ctx, defaults.Fill(v13.ValueNodeConfig{}))).To(Equal(want))
		want.InlineSize = 98
		for _, old := range []v13.NodeConfigVariant{
			defaults.Fill(v13.StringDisplayNodeConfig{}),
			defaults.Fill(v13.StateIndicatorNodeConfig{}),
		} {
			Expect(lift(ctx, old)).To(Equal(want))
		}
	})
})

func asReadout(cfg v14.NodeConfig) (v14.ReadoutNodeConfig, bool) {
	r, ok := cfg.Variant.(v14.ReadoutNodeConfig)
	return r, ok
}
