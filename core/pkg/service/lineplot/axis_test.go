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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/text"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Axis actions", func() {
	var plot lineplot.LinePlot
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
			lineplot.NewSetAxisLabelLevelAction(lineplot.SetAxisLabelLevelPayload{
				Key:        lineplot.AxisKeyX1,
				LabelLevel: text.LevelH2,
			}),
		))
		Expect(res.Axes.X1.LabelDirection).To(Equal(spatial.DirectionY))
		Expect(res.Axes.X1.LabelLevel).To(Equal(text.LevelH2))
		Expect(res.Axes.Y1.LabelLevel).To(Equal(plot.Axes.Y1.LabelLevel))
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
			lineplot.NewSetAxisLabelLevelAction(lineplot.SetAxisLabelLevelPayload{
				Key:        lineplot.AxisKeyY4,
				LabelLevel: text.LevelH2,
			}),
		))
		Expect(res.Axes.Y2.LabelDirection).To(Equal(spatial.DirectionY))
		Expect(res.Axes.Y3.LabelDirection).To(Equal(spatial.DirectionY))
		Expect(res.Axes.Y4.LabelLevel).To(Equal(text.LevelH2))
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
		Entry("on a label level", lineplot.NewSetAxisLabelLevelAction(
			lineplot.SetAxisLabelLevelPayload{Key: unknown},
		)),
		Entry("on bounds", lineplot.NewSetAxisBoundsAction(
			lineplot.SetAxisBoundsPayload{Key: unknown},
		)),
		Entry("on a tick spacing", lineplot.NewSetAxisTickSpacingAction(
			lineplot.SetAxisTickSpacingPayload{Key: unknown, TickSpacing: 10},
		)),
	)
})

var _ = Describe("Tick spacing", func() {
	keys := []lineplot.AxisKey{
		lineplot.AxisKeyX1,
		lineplot.AxisKeyY1,
		lineplot.AxisKeyY2,
		lineplot.AxisKeyY3,
		lineplot.AxisKeyY4,
	}
	// least returns the smallest tick spacing that the axis with key k accepts.
	least := func(k lineplot.AxisKey) float64 {
		if k == lineplot.AxisKeyX1 {
			return 50
		}
		return 15
	}
	// spaced returns a plot whose axis with key k has the given tick spacing.
	spaced := func(k lineplot.AxisKey, spacing float64) lineplot.LinePlot {
		GinkgoHelper()
		return MustSucceed(lineplot.Reduce(
			defaults.Fill(lineplot.LinePlot{
				Name: uuid.New().String(), Project: &proj.Key,
			}),
			setSpacing(k, spacing),
		))
	}
	create := func(ctx SpecContext, p *lineplot.LinePlot) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, p)
		})
	}
	refused := func(k lineplot.AxisKey) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(fmt.Sprintf(
				"axes.%s.tick_spacing: must be greater than or equal to %v",
				k, least(k),
			))),
		)
	}

	It("Should accept the least of each axis and a large value", func(ctx SpecContext) {
		for _, k := range keys {
			for _, spacing := range []float64{least(k), 1000} {
				p := spaced(k, spacing)
				Expect(create(ctx, &p)).To(Succeed())
				Expect(dispatch(ctx, p.Key, "d1", []lineplot.Action{
					setSpacing(k, spacing),
				})).To(Succeed())
			}
		}
	})

	DescribeTable("Should refuse a value below the least of each axis",
		func(ctx SpecContext, below func(least float64) float64) {
			plot := createPlot(ctx)
			for _, k := range keys {
				spacing := below(least(k))
				p := spaced(k, spacing)
				Expect(create(ctx, &p)).To(refused(k))
				Expect(dispatch(ctx, plot.Key, "d1", []lineplot.Action{
					setSpacing(k, spacing),
				})).To(refused(k))
			}
		},
		Entry("just below", func(least float64) float64 { return least - 0.1 }),
		Entry("zero", func(float64) float64 { return 0 }),
		Entry("negative", func(float64) float64 { return -5 }),
		Entry("NaN", func(float64) float64 { return math.NaN() }),
		Entry("infinite", func(float64) float64 { return math.Inf(1) }),
	)
})

// setSpacing returns the action that sets the tick spacing of the axis with key k.
func setSpacing(k lineplot.AxisKey, spacing float64) lineplot.Action {
	return lineplot.NewSetAxisTickSpacingAction(
		lineplot.SetAxisTickSpacingPayload{Key: k, TickSpacing: spacing},
	)
}
