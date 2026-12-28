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
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v4"
	scale "github.com/synnaxlabs/synnax/pkg/service/scale/versions/v0"
	live "github.com/synnaxlabs/x/curve"
	curve "github.com/synnaxlabs/x/curve/versions/v0"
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
		Entry("a flat map",
			v3.MapScale{PreScaledMax: 10, ScaledMin: 5, ScaledMax: 5}, 0.0, 10.0),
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
			v3.AIVoltageWithExcitChannel{MaxVal: 1, CustomScale: flat},
			spatial.ClosedBounds{Lower: -10, Upper: 10}),
		Entry("a voltage divided by its excitation",
			v3.AIVoltageWithExcitChannel{
				MaxVal: 1, CustomScale: flat, ScaledByExcitation: true,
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
		Expect(migrate(ctx, v3.AIForceIEPEChannel{
			Units:       v3.ForceUnitsNewtons,
			CustomScale: custom(v3.UnitsPounds),
		}).Channels[0].Variant).To(HaveField("Units", v4.ForceUnitsPounds))
		Expect(migrateCounter(ctx, v3.CIPositionLinearChannel{
			Units:       v3.CILinearPositionUnitsMeters,
			CustomScale: custom(v3.UnitsInches),
		}).Channels[0].Variant).To(HaveField("Units", v4.CILinearPositionUnitsInches))
		By("Keeping its own units when its type does not have those of the scale")
		Expect(migrate(ctx, v3.AIForceIEPEChannel{
			Units:       v3.ForceUnitsNewtons,
			CustomScale: custom(v3.UnitsVolts),
		}).Channels[0].Variant).To(HaveField("Units", v4.ForceUnitsNewtons))
	})

	DescribeTable("Should name the unit of a voltage with excitation",
		func(ctx SpecContext, ratio bool, unit string) {
			cfg := migrate(ctx, v3.AIVoltageWithExcitChannel{
				Key: "ai", ScaledByExcitation: ratio,
				CustomScale: v3.CustomScale{CustomScale: v3.Scale{
					Variant: v3.LinearScale{Slope: 1, PreScaledUnits: v3.UnitsVolts},
				}},
			})
			Expect(cfg.Inline.Scales).To(HaveExactElements(
				HaveField("InputUnit", unit),
			))
		},
		Entry("in volts", false, "Volts"),
		Entry("in volts per volt once DAQmx divides it, which a scale called volts",
			true, "VoltsPerVolt"),
	)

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

	Describe("Outputs", func() {
		output := func(custom v3.ScaleVariant, lower, upper float64) v3.AOChannel {
			return v3.AOChannel{Variant: v3.AOVoltageChannel{
				Key:    "ao",
				MinVal: lower, MaxVal: upper,
				CustomScale: v3.CustomScale{CustomScale: v3.Scale{Variant: custom}},
			}}
		}
		migrateOutput := func(
			ctx context.Context,
			ch v3.AOChannel,
		) v4.AnalogWriteConfig {
			GinkgoHelper()
			return MustSucceed(v4.MigrateAnalogWriteConfig(ctx, v3.AnalogWriteConfig{
				Channels: []v3.AOChannel{ch},
			}))
		}
		reverse := func(coeffs ...float64) v3.PolynomialScale {
			return v3.PolynomialScale{
				// Nothing on 0.62.1 checked that the two lists agree.
				ForwardCoeffs: []float64{7, 3}, ReverseCoeffs: coeffs,
				PreScaledUnits: v3.UnitsVolts, ScaledUnits: "psi",
			}
		}

		DescribeTable("Should keep the volts of each command",
			func(
				ctx SpecContext,
				custom v3.ScaleVariant,
				expected curve.CurveVariant,
				readings spatial.ClosedBounds,
			) {
				cfg := migrateOutput(ctx, output(custom, 0, 500))
				Expect(cfg.Inline).To(HaveValue(Equal(
					scale.InlineList{Scales: []scale.Inline{{
						Channel:    "ao",
						Curve:      &curve.Curve{Variant: expected},
						InputUnit:  "Volts",
						OutputUnit: "psi",
					}}},
				)))
				Expect(cfg.Channels[0].Variant).
					To(HaveField("MinMaxVal.Range", readings))
			},
			Entry("a line",
				v3.LinearScale{
					Slope: 100, YIntercept: -50,
					PreScaledUnits: v3.UnitsVolts, ScaledUnits: "psi",
				},
				curve.LinearCurve{Slope: 100, Offset: -50},
				spatial.ClosedBounds{Lower: 0.5, Upper: 5.5},
			),
			Entry("a map that falls",
				v3.MapScale{
					PreScaledMin: 1, PreScaledMax: 5, ScaledMin: 500, ScaledMax: 0,
					PreScaledUnits: v3.UnitsVolts, ScaledUnits: "psi",
				},
				curve.MapCurve{
					PreScaled: spatial.ClosedBounds{Lower: 1, Upper: 5},
					Scaled:    spatial.Endpoints{Lower: 500, Upper: 0},
				},
				spatial.ClosedBounds{Lower: 1, Upper: 5},
			),
			Entry("a table",
				v3.TableScale{
					PreScaledVals:  []float64{0, 5, 10},
					ScaledVals:     []float64{0, 100, 500},
					PreScaledUnits: v3.UnitsVolts,
					ScaledUnits:    "psi",
				},
				curve.TableCurve{Breakpoints: []curve.Breakpoint{
					{PreScaled: 0, Scaled: 0},
					{PreScaled: 5, Scaled: 100},
					{PreScaled: 10, Scaled: 500},
				}},
				spatial.ClosedBounds{Lower: 0, Upper: 10},
			),
			Entry("a polynomial, from its reverse coefficients alone",
				reverse(0.5, 0.0078125),
				curve.LinearCurve{Slope: 128, Offset: -64},
				spatial.ClosedBounds{Lower: 0.5, Upper: 4.40625},
			),
			Entry("a polynomial whose last reverse coefficients are 0",
				reverse(5, -0.0078125, 0, 0),
				curve.LinearCurve{Slope: -128, Offset: 640},
				spatial.ClosedBounds{Lower: 1.09375, Upper: 5},
			),
		)

		DescribeTable("Should make a table of a curved polynomial",
			func(
				ctx SpecContext,
				custom v3.PolynomialScale,
				readings spatial.ClosedBounds,
			) {
				cfg := migrateOutput(ctx, output(custom, 0, 500))
				Expect(cfg.Channels[0].Variant).
					To(HaveField("MinMaxVal.Range", readings))
				c := *cfg.Inline.Scales[0].Curve
				Expect(c.Validate()).To(Succeed())
				Expect(c.Variant).To(HaveField("Breakpoints", HaveLen(1000)))
				By("Giving the volts of 0.62.1 for each command in the range")
				commands := []float64{0, 1, 123.4, 250, 499, 500}
				volts := slices.Clone(commands)
				live.Evaluate(curve.Curve{Variant: curve.PolynomialCurve{
					Coeffs: custom.ReverseCoeffs,
				}}, volts)
				live.Evaluate(c, volts)
				for i, command := range commands {
					Expect(volts[i]).To(BeNumerically("~", command, 1e-3))
				}
			},
			Entry("one that rises", reverse(1, 0.004, 0.000008),
				spatial.ClosedBounds{Lower: 1, Upper: 5}),
			Entry("one that falls", reverse(5, -0.004, -0.000004),
				spatial.ClosedBounds{Lower: 2, Upper: 5}),
		)

		DescribeTable("Should hold no curve for a scale that gave no volts",
			func(ctx SpecContext, custom v3.ScaleVariant) {
				var def v4.AOVoltageChannel
				def.SetDefaults()
				cfg := migrateOutput(ctx, output(custom, 0, 500))
				Expect(cfg.Inline.Scales).
					To(HaveExactElements(HaveField("Curve", BeNil())))
				Expect(cfg.Channels[0].Variant).
					To(HaveField("MinMaxVal.Range", def.Range))
			},
			Entry("a table with no points", v3.TableScale{}),
			Entry("a polynomial with no reverse coefficients", reverse()),
			Entry("a polynomial with one volt for each command", reverse(2)),
			Entry("a polynomial whose reverse line is flat", reverse(2, 0)),
			Entry("a polynomial that turns in the range", reverse(0, 0.02, -0.00004)),
			Entry("a polynomial that is not finite", reverse(0, 1, math.Inf(1))),
		)

		It("Should keep no scale for an output without one", func(ctx SpecContext) {
			cfg := migrateOutput(ctx, output(v3.NoneScale{}, -5, 5))
			Expect(cfg.Inline).To(BeNil())
			Expect(cfg.Channels[0].Variant).To(HaveField(
				"MinMaxVal.Range", spatial.ClosedBounds{Lower: -5, Upper: 5},
			))
			Expect(migrateOutput(ctx, v3.AOChannel{
				Variant: v3.AOFuncGenChannel{Frequency: 1},
			}).Inline).To(BeNil())
		})
	})
})
