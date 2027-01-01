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
	"fmt"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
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

	It("Should set the unit of an axis and keep its bounds", func() {
		bounds := &spatial.ClosedBounds{Lower: 0, Upper: 800}
		res := MustSucceed(lineplot.Reduce(
			plot,
			lineplot.NewSetAxisBoundsAction(lineplot.SetAxisBoundsPayload{
				Key: lineplot.AxisKeyY2, Bounds: bounds,
			}),
			lineplot.NewSetAxisUnitsAction(
				lineplot.SetAxisUnitsPayload{Key: lineplot.AxisKeyY2, Units: "psi"},
			),
			lineplot.NewSetAxisUnitsAction(
				lineplot.SetAxisUnitsPayload{Key: lineplot.AxisKeyX1, Units: "bar"},
			),
		))
		Expect(res.Axes.Y2.Units).To(Equal("psi"))
		Expect(res.Axes.Y2.Bounds).To(Equal(bounds))
		Expect(res.Axes.X1.Units).To(Equal("bar"))
		Expect(res.Axes.Y1.Units).To(BeEmpty())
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
		Entry("on units", lineplot.NewSetAxisUnitsAction(
			lineplot.SetAxisUnitsPayload{Key: unknown, Units: "bar"},
		)),
		Entry("on a tick spacing", lineplot.NewSetAxisTickSpacingAction(
			lineplot.SetAxisTickSpacingPayload{Key: unknown, TickSpacing: 10},
		)),
	)
})

var _ = DescribeTableSubtree("Tick spacing",
	func(key lineplot.AxisKey, least float64) {
		set := func(spacing float64) lineplot.Action {
			return lineplot.NewSetAxisTickSpacingAction(
				lineplot.SetAxisTickSpacingPayload{Key: key, TickSpacing: spacing},
			)
		}
		// create creates a plot whose axis has the given tick spacing.
		create := func(ctx SpecContext, spacing float64) error {
			GinkgoHelper()
			p := MustSucceed(lineplot.Reduce(
				defaults.Fill(lineplot.LinePlot{Name: "spaced", Project: &proj.Key}),
				set(spacing),
			))
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &p)
			})
		}
		edit := func(ctx SpecContext, spacing float64) error {
			GinkgoHelper()
			plot := createPlot(ctx)
			return dispatch(ctx, plot.Key, "d1", []lineplot.Action{set(spacing)})
		}

		DescribeTable("Should accept",
			func(ctx SpecContext, spacing float64) {
				Expect(create(ctx, spacing)).To(Succeed())
				Expect(edit(ctx, spacing)).To(Succeed())
			},
			Entry("the least", least),
			Entry("a large value", 1000.0),
		)

		DescribeTable("Should refuse",
			func(ctx SpecContext, spacing float64) {
				refused := SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(fmt.Sprintf(
						"axes.%s.tick_spacing: must be greater than or equal to %v",
						key, least,
					))),
				)
				Expect(create(ctx, spacing)).To(refused)
				Expect(edit(ctx, spacing)).To(refused)
			},
			Entry("a value just below the least", least-0.1),
			Entry("zero", 0.0),
			Entry("a negative value", -5.0),
			Entry("NaN", math.NaN()),
			Entry("an infinite value", math.Inf(1)),
		)
	},
	Entry("on x1", lineplot.AxisKeyX1, 50.0),
	Entry("on y1", lineplot.AxisKeyY1, 15.0),
	Entry("on y2", lineplot.AxisKeyY2, 15.0),
	Entry("on y3", lineplot.AxisKeyY3, 15.0),
	Entry("on y4", lineplot.AxisKeyY4, 15.0),
)
