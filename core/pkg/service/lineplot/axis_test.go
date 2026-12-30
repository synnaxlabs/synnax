// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Axis actions", func() {
	var (
		plot  lineplot.LinePlot
		large = texttestutil.Fixed(27, 600)
		red   = fixed("#ff0000")
	)
	BeforeEach(func() { plot = defaults.Fill(lineplot.LinePlot{Name: "axes"}) })

	It("Should set the label layout of the x1 axis", func() {
		res := MustSucceed(lineplot.Reduce(
			plot,
			lineplot.NewSetAxisLabelDirectionAction(
				lineplot.SetAxisLabelDirectionPayload{
					Key:            lineplot.AxisKeyX1,
					LabelDirection: spatial.DirectionY,
				},
			),
			lineplot.NewSetAxisLabelStyleAction(lineplot.SetAxisLabelStylePayload{
				Key:        lineplot.AxisKeyX1,
				LabelStyle: large,
			}),
			lineplot.NewSetAxisLabelColorAction(lineplot.SetAxisLabelColorPayload{
				Key:        lineplot.AxisKeyX1,
				LabelColor: red,
			}),
		))
		Expect(res.Axes.X1.LabelDirection).To(Equal(spatial.DirectionY))
		Expect(res.Axes.X1.LabelStyle).To(Equal(large))
		Expect(res.Axes.X1.LabelColor).To(Equal(red))
		Expect(res.Axes.Y1.LabelStyle).To(Equal(plot.Axes.Y1.LabelStyle))
		Expect(res.Axes.Y1.LabelColor).To(BeNil())
	})

	It("Should set the label layout of a y axis", func() {
		res := MustSucceed(lineplot.Reduce(
			plot,
			lineplot.NewSetAxisLabelDirectionAction(
				lineplot.SetAxisLabelDirectionPayload{
					Key:            lineplot.AxisKeyY3,
					LabelDirection: spatial.DirectionY,
				},
			),
			lineplot.NewSetAxisLabelDirectionAction(
				lineplot.SetAxisLabelDirectionPayload{
					Key:            lineplot.AxisKeyY2,
					LabelDirection: spatial.DirectionY,
				},
			),
			lineplot.NewSetAxisLabelStyleAction(lineplot.SetAxisLabelStylePayload{
				Key:        lineplot.AxisKeyY4,
				LabelStyle: large,
			}),
			lineplot.NewSetAxisLabelColorAction(lineplot.SetAxisLabelColorPayload{
				Key:        lineplot.AxisKeyY4,
				LabelColor: red,
			}),
		))
		Expect(res.Axes.Y2.LabelDirection).To(Equal(spatial.DirectionY))
		Expect(res.Axes.Y3.LabelDirection).To(Equal(spatial.DirectionY))
		Expect(res.Axes.Y4.LabelStyle).To(Equal(large))
		Expect(res.Axes.Y4.LabelColor).To(Equal(red))
	})

	unknown := lineplot.AxisKey("x2")
	DescribeTable("Should refuse an unknown axis key",
		func(a lineplot.Action) {
			Expect(lineplot.Reduce(plot, a)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`unknown axis_key "x2"`)),
			))
		},
		Entry("on a label", lineplot.NewSetAxisLabelAction(
			lineplot.SetAxisLabelPayload{Key: unknown, Label: "x"},
		)),
		Entry("on a label direction", lineplot.NewSetAxisLabelDirectionAction(
			lineplot.SetAxisLabelDirectionPayload{Key: unknown},
		)),
		Entry("on a label style", lineplot.NewSetAxisLabelStyleAction(
			lineplot.SetAxisLabelStylePayload{Key: unknown},
		)),
		Entry("on a label color", lineplot.NewSetAxisLabelColorAction(
			lineplot.SetAxisLabelColorPayload{Key: unknown},
		)),
		Entry("on bounds", lineplot.NewSetAxisBoundsAction(
			lineplot.SetAxisBoundsPayload{Key: unknown},
		)),
		Entry("on a tick spacing", lineplot.NewSetAxisTickSpacingAction(
			lineplot.SetAxisTickSpacingPayload{Key: unknown, TickSpacing: 10},
		)),
	)
})
