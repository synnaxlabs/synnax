// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v4"
	scale "github.com/synnaxlabs/synnax/pkg/service/scale/versions/v0"
	"github.com/synnaxlabs/x/curve"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Custom scales", func() {
	voltage := func(custom v3.ScaleVariant, lower, upper float64) v3.AIVoltageChannel {
		return v3.AIVoltageChannel{
			Key:    "ai",
			MinVal: lower, MaxVal: upper,
			CustomScale: v3.CustomScale{CustomScale: v3.Scale{Variant: custom}},
		}
	}
	migrate := func(ctx context.Context, ch v3.AIChannelVariant) v4.AnalogReadConfig {
		GinkgoHelper()
		return MustSucceed(v4.MigrateAnalogReadConfig(ctx, v3.AnalogReadConfig{
			Channels: []v3.AIChannel{{Variant: ch}},
		}))
	}
	migrateCounter := func(
		ctx context.Context,
		ch v3.CIChannelVariant,
	) v4.CounterReadConfig {
		GinkgoHelper()
		return MustSucceed(v4.MigrateCounterReadConfig(ctx, v3.CounterReadConfig{
			Channels: []v3.CIChannel{{Variant: ch}},
		}))
	}

	DescribeTable("Should keep the curve and the units of a scale",
		func(ctx SpecContext, custom v3.ScaleVariant, expected curve.CurveVariant) {
			Expect(migrate(ctx, voltage(custom, 0, 1)).Inline).To(HaveValue(Equal(
				scale.InlineList{Scales: []scale.Inline{{
					Channel:    "ai",
					Curve:      &curve.Curve{Variant: expected},
					InputUnit:  "Volts",
					OutputUnit: "psi",
				}}},
			)))
		},
		Entry("a line",
			v3.LinearScale{
				Slope:          50,
				YIntercept:     -2,
				PreScaledUnits: v3.UnitsVolts,
				ScaledUnits:    "psi",
			},
			curve.LinearCurve{Slope: 50, Offset: -2},
		),
		Entry("a map",
			v3.MapScale{
				PreScaledMin: 0.5, PreScaledMax: 4.5, ScaledMin: 0, ScaledMax: 500,
				PreScaledUnits: v3.UnitsVolts, ScaledUnits: "psi",
			},
			curve.MapCurve{
				PreScaled: spatial.ClosedBounds{Lower: 0.5, Upper: 4.5},
				Scaled:    spatial.Endpoints{Lower: 0, Upper: 500},
			},
		),
		Entry("a table",
			v3.TableScale{
				PreScaledVals: []float64{0, 5}, ScaledVals: []float64{0, 100},
				PreScaledUnits: v3.UnitsVolts, ScaledUnits: "psi",
			},
			curve.TableCurve{Breakpoints: []curve.Breakpoint{
				{PreScaled: 0, Scaled: 0}, {PreScaled: 5, Scaled: 100},
			}},
		),
		Entry("a polynomial",
			v3.PolynomialScale{
				ForwardCoeffs: []float64{1, 2}, ReverseCoeffs: []float64{-0.5, 0.5},
				PreScaledUnits: v3.UnitsVolts, ScaledUnits: "psi",
			},
			curve.PolynomialCurve{Coeffs: []curve.Coefficient{1, 2}},
		),
	)

	It("Should keep no scale for a channel without one", func(ctx SpecContext) {
		cfg := migrate(ctx, voltage(v3.NoneScale{}, -5, 5))
		Expect(cfg.Inline).To(BeNil())
		Expect(cfg.Channels[0].Variant).To(HaveField(
			"MinMaxVal.Range", spatial.ClosedBounds{Lower: -5, Upper: 5},
		))
		Expect(migrateCounter(ctx, v3.CIEdgeCountChannel{}).Inline).To(BeNil())
	})

	DescribeTable("Should turn the scaled range into a range of readings",
		func(
			ctx SpecContext,
			custom v3.ScaleVariant,
			lower, upper float64,
			expected spatial.ClosedBounds,
		) {
			cfg := migrate(ctx, voltage(custom, lower, upper))
			Expect(cfg.Channels[0].Variant).To(HaveField("MinMaxVal.Range", expected))
		},
		Entry("a line", v3.LinearScale{Slope: 50, YIntercept: -50},
			0.0, 450.0, spatial.ClosedBounds{Lower: 1, Upper: 10}),
		Entry("a line that falls", v3.LinearScale{Slope: -10},
			-50.0, 100.0, spatial.ClosedBounds{Lower: -10, Upper: 5}),
		Entry("a line that falls from zero", v3.LinearScale{Slope: -10},
			-100.0, 0.0, spatial.ClosedBounds{Lower: 0, Upper: 10}),
		Entry("a small range", v3.LinearScale{Slope: 3e6},
			-0.3, 0.3, spatial.ClosedBounds{Lower: -1e-7, Upper: 1e-7}),
		Entry("a reversed range", v3.LinearScale{Slope: 50},
			500.0, 0.0, spatial.ClosedBounds{Lower: 0, Upper: 10}),
		Entry("a line whose math is not exact", v3.LinearScale{Slope: 0.07},
			0.0, 0.7, spatial.ClosedBounds{Lower: 0, Upper: 10}),
		Entry("a map",
			v3.MapScale{PreScaledMax: 10, ScaledMin: -100, ScaledMax: 100},
			-50.0, 100.0, spatial.ClosedBounds{Lower: 2.5, Upper: 10}),
		Entry("a map that falls",
			v3.MapScale{PreScaledMax: 10, ScaledMin: 100, ScaledMax: 0},
			0.0, 75.0, spatial.ClosedBounds{Lower: 2.5, Upper: 10}),
		Entry("a map with one value",
			v3.MapScale{PreScaledMax: 10, ScaledMin: 5, ScaledMax: 5},
			0.0, 10.0, spatial.ClosedBounds{Lower: 0, Upper: 10}),
		Entry("a table, at and between its points",
			v3.TableScale{
				PreScaledVals: []float64{0, 5, 10}, ScaledVals: []float64{0, 200, 500},
			},
			100.0, 500.0, spatial.ClosedBounds{Lower: 2.5, Upper: 10}),
		Entry("a table that falls",
			v3.TableScale{
				PreScaledVals: []float64{0, 5, 10}, ScaledVals: []float64{500, 200, 0},
			},
			100.0, 500.0, spatial.ClosedBounds{Lower: 0, Upper: 7.5}),
		Entry("a table that rises and falls, with each reading in range",
			v3.TableScale{
				PreScaledVals: []float64{0, 5, 10}, ScaledVals: []float64{0, 100, 0},
			},
			50.0, 100.0, spatial.ClosedBounds{Lower: 2.5, Upper: 7.5}),
		Entry("a polynomial, with its reverse coefficients",
			v3.PolynomialScale{
				ForwardCoeffs: []float64{10, 20}, ReverseCoeffs: []float64{-0.5, 0.05},
			},
			10.0, 210.0, spatial.ClosedBounds{Lower: 0, Upper: 10}),
	)

	DescribeTable("Should read the full range when the scaled one has no match",
		func(ctx SpecContext, custom v3.ScaleVariant, lower, upper float64) {
			cfg := migrate(ctx, voltage(custom, lower, upper))
			Expect(cfg.Channels[0].Variant).To(HaveField(
				"MinMaxVal.Range", spatial.ClosedBounds{Lower: -10, Upper: 10},
			))
		},
		Entry("a flat line", v3.LinearScale{}, 0.0, 1.0),
		Entry("an empty range", v3.LinearScale{Slope: 50}, 5.0, 5.0),
		Entry("a range past a table",
			v3.TableScale{
				PreScaledVals: []float64{0, 5}, ScaledVals: []float64{0, 100},
			}, 200.0, 300.0),
		Entry("a polynomial with no reverse coefficients",
			v3.PolynomialScale{ForwardCoeffs: []float64{0, 2}}, 0.0, 1.0),
		Entry("a scale that was not finished", v3.TableScale{}, 0.0, 1.0),
	)

	flat := v3.CustomScale{CustomScale: v3.Scale{Variant: v3.LinearScale{}}}
	DescribeTable("Should give each kind of voltage a full range that it can read",
		func(ctx SpecContext, old v3.AIChannelVariant, full spatial.ClosedBounds) {
			cfg := migrate(ctx, old)
			Expect(cfg.Channels[0].Variant).To(HaveField("MinMaxVal.Range", full))
		},
		Entry("an RMS voltage", v3.AIVoltageRMSChannel{MaxVal: 1, CustomScale: flat},
			spatial.ClosedBounds{Lower: 0, Upper: 10}),
		Entry("a voltage with excitation",
			v3.AIVoltageWithExcitChannel{
				MinMaxVal: v3.MinMaxVal{MaxVal: 1}, CustomScale: flat,
			},
			spatial.ClosedBounds{Lower: -10, Upper: 10}),
		Entry("a voltage divided by its excitation",
			v3.AIVoltageWithExcitChannel{
				MinMaxVal:          v3.MinMaxVal{MaxVal: 1},
				CustomScale:        flat,
				ScaledByExcitation: true,
			},
			spatial.ClosedBounds{Lower: -1, Upper: 1}),
	)

	It("Should give a type that does not read a voltage its default range", func(
		ctx SpecContext,
	) {
		var def v4.AICurrentChannel
		def.SetDefaults()
		cfg := migrate(ctx, v3.AICurrentChannel{
			MaxVal: 1,
			CustomScale: v3.CustomScale{
				CustomScale: v3.Scale{Variant: v3.LinearScale{}},
			},
		})
		Expect(cfg.Channels[0].Variant).To(HaveField(
			"MinMaxVal.Range", def.Range,
		))
	})

	It("Should read in the units of the scale", func(ctx SpecContext) {
		custom := func(units v3.Units) v3.CustomScale {
			return v3.CustomScale{CustomScale: v3.Scale{
				Variant: v3.LinearScale{Slope: 1, PreScaledUnits: units},
			}}
		}
		By("Taking the units of the scale, as DAQmx does")
		Expect(migrate(ctx, v3.AIForceBridgeTableChannel{
			Units:       v3.ForceUnitsNewtons,
			CustomScale: custom(v3.UnitsPounds),
		}).Channels[0].Variant).To(HaveField("Units", v4.ForceUnitsPounds))
		Expect(migrateCounter(ctx, v3.CIPositionLinearChannel{
			Units:       v3.CILinearPositionUnitsMeters,
			CustomScale: custom(v3.UnitsInches),
		}).Channels[0].Variant).To(HaveField("Units", v4.CILinearPositionUnitsInches))
		By("Keeping its own units when its type does not have those of the scale")
		Expect(migrate(ctx, v3.AIForceBridgeTableChannel{
			Units:       v3.ForceUnitsNewtons,
			CustomScale: custom(v3.UnitsVolts),
		}).Channels[0].Variant).To(HaveField("Units", v4.ForceUnitsNewtons))
	})

	It("Should turn the range of a counter input into readings, except a duty cycle",
		func(ctx SpecContext) {
			custom := v3.CustomScale{
				CustomScale: v3.Scale{Variant: v3.LinearScale{Slope: 60}},
			}
			limits := v3.MinMaxVal{MinVal: 120, MaxVal: 6000}
			Expect(migrateCounter(ctx, v3.CIFrequencyChannel{
				MinMaxVal: limits, CustomScale: custom,
			}).Channels[0].Variant).To(HaveField(
				"MinMaxVal.Range", spatial.ClosedBounds{Lower: 2, Upper: 100},
			))
			duty := migrateCounter(ctx, v3.CIDutyCycleChannel{
				Key:         "ci",
				MinMaxVal:   limits,
				CustomScale: custom,
			})
			Expect(duty.Channels[0].Variant).To(HaveField(
				"MinMaxVal.Range", spatial.ClosedBounds{Lower: 120, Upper: 6000},
			))
			Expect(duty.Inline.Scales).To(HaveExactElements(HaveField("Channel", "ci")))
		},
	)
})
