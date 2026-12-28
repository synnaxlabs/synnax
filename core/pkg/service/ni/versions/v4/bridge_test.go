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
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v4"
	scale "github.com/synnaxlabs/synnax/pkg/service/scale/versions/v0"
	live "github.com/synnaxlabs/x/curve"
	curve "github.com/synnaxlabs/x/curve/versions/v0"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Bridge calibrations", func() {
	migrate := func(
		ctx context.Context,
		ch v3.AIChannelVariant,
	) (v4.AIBridgeChannel, scale.Inline) {
		GinkgoHelper()
		cfg := MustSucceed(v4.MigrateAnalogReadConfig(ctx, v3.AnalogReadConfig{
			Channels: []v3.AIChannel{{Variant: ch}},
		}))
		Expect(cfg.Inline.Scales).To(HaveLen(1))
		bridge, ok := cfg.Channels[0].Variant.(v4.AIBridgeChannel)
		Expect(ok).To(BeTrue())
		return bridge, cfg.Inline.Scales[0]
	}
	// line reads 2 mV/V at 100 N.
	line := v3.TwoPointLin{
		SecondElectricalVal: 2,
		ElectricalUnits:     v3.ElectricalUnitsMVoltsPerVolt,
		SecondPhysicalVal:   100,
	}
	table := v3.Table{
		ElectricalVals:  []float64{0, 1, 2},
		ElectricalUnits: v3.ElectricalUnitsMVoltsPerVolt,
		PhysicalVals:    []float64{0, 40, 100},
	}
	polynomial := v3.BridgePolynomial{
		ForwardCoeffs:   []float64{1, 40, 5},
		ReverseCoeffs:   []float64{0, 0.02},
		ElectricalUnits: v3.ElectricalUnitsMVoltsPerVolt,
	}
	tableCurve := curve.TableCurve{Breakpoints: []curve.Breakpoint{
		{}, {PreScaled: 1, Scaled: 40}, {PreScaled: 2, Scaled: 100},
	}}
	mapCurve := curve.MapCurve{
		PreScaled: spatial.ClosedBounds{Upper: 2},
		Scaled:    spatial.Endpoints{Upper: 100},
	}
	polynomialCurve := curve.PolynomialCurve{Coeffs: []float64{1, 40, 5}}
	custom := func(variant v3.ScaleVariant) v3.CustomScale {
		return v3.CustomScale{CustomScale: v3.Scale{Variant: variant}}
	}
	doubled := custom(v3.LinearScale{
		Slope: 2, YIntercept: 10, PreScaledUnits: v3.UnitsNewtons,
	})
	squared := custom(v3.TableScale{
		PreScaledVals:  []float64{0, 50, 100},
		ScaledVals:     []float64{0, 1, 4},
		PreScaledUnits: v3.UnitsNewtons,
	})

	It("Should turn the input into a plain bridge that keeps its settings", func(
		ctx SpecContext,
	) {
		ch, s := migrate(ctx, v3.AIForceBridgeTwoPointLinChannel{
			Key: "ai", Name: "Load cell", Channel: 12, Device: "dev", Port: 3,
			MinVal: 0, MaxVal: 50,
			BridgeConfig:            v3.BridgeConfigHalfBridge,
			NominalBridgeResistance: 350,
			VoltageExcitSource:      v3.ExcitationSourceInternal,
			VoltageExcitVal:         2.5,
			TwoPointLin:             line,
			Units:                   v3.ForceUnitsNewtons,
			PhysicalUnits:           v3.ForceUnitsNewtons,
		})
		Expect(ch).To(Equal(v4.AIBridgeChannel{
			Key:                     "ai",
			Name:                    "Load cell",
			Channel:                 12,
			Device:                  new(legacy.TypedKey("dev")),
			Port:                    3,
			Range:                   spatial.ClosedBounds{Upper: 1},
			BridgeConfig:            v4.BridgeConfigHalfBridge,
			NominalBridgeResistance: 350,
			VoltageExcitSource:      v4.ExcitationSourceInternal,
			VoltageExcitVal:         2.5,
			Units:                   v4.ElectricalUnitsMVoltsPerVolt,
		}))
		Expect(s).To(Equal(scale.Inline{
			Channel: "ai",
			Curve: &curve.Curve{Variant: curve.MapCurve{
				PreScaled: spatial.ClosedBounds{Upper: 2},
				Scaled:    spatial.Endpoints{Upper: 100},
			}},
			InputUnit:  "mVoltsPerVolt",
			OutputUnit: "Newtons",
		}))
	})

	DescribeTable("Should keep the calibration of each type",
		func(ctx SpecContext, ch v3.AIChannelVariant, expected curve.CurveVariant) {
			_, s := migrate(ctx, ch)
			Expect(s.Curve).To(HaveValue(Equal(curve.Curve{Variant: expected})))
		},
		Entry("a force table", v3.AIForceBridgeTableChannel{Table: table}, tableCurve),
		Entry("a force line", v3.AIForceBridgeTwoPointLinChannel{TwoPointLin: line},
			mapCurve),
		Entry("a force polynomial",
			v3.AIForceBridgePolynomialChannel{BridgePolynomial: polynomial},
			polynomialCurve),
		Entry("a pressure table", v3.AIPressureBridgeTableChannel{Table: table},
			tableCurve),
		Entry("a pressure line",
			v3.AIPressureBridgeTwoPointLinChannel{TwoPointLin: line}, mapCurve),
		Entry("a pressure polynomial",
			v3.AIPressureBridgePolynomialChannel{BridgePolynomial: polynomial},
			polynomialCurve),
		Entry("a torque table", v3.AITorqueBridgeTableChannel{Table: table},
			tableCurve),
		Entry("a torque line", v3.AITorqueBridgeTwoPointLinChannel{TwoPointLin: line},
			mapCurve),
		Entry("a torque polynomial",
			v3.AITorqueBridgePolynomialChannel{BridgePolynomial: polynomial},
			polynomialCurve),
	)

	DescribeTable("Should give the value in the units of the input",
		func(ctx SpecContext, ch v3.AIChannelVariant, unit string, perUnit float64) {
			in, s := migrate(ctx, ch)
			Expect(s.OutputUnit).To(Equal(unit))
			readings := []float64{2}
			live.Evaluate(*s.Curve, readings)
			Expect(readings[0]).To(BeNumerically("~", 100*perUnit, 1e-9*perUnit))
			Expect(in.Range).To(Equal(spatial.ClosedBounds{Upper: 2}))
		},
		Entry("force", v3.AIForceBridgeTwoPointLinChannel{
			MaxVal: 22.4808943099710, TwoPointLin: line,
			PhysicalUnits: v3.ForceUnitsNewtons, Units: v3.ForceUnitsPounds,
		}, "Pounds", 0.224808943099710),
		Entry("force from kilograms", v3.AIForceBridgeTwoPointLinChannel{
			MaxVal: 980.665, TwoPointLin: line,
			PhysicalUnits: v3.ForceUnitsKilogramForce, Units: v3.ForceUnitsNewtons,
		}, "Newtons", 9.80665),
		Entry("pressure", v3.AIPressureBridgeTwoPointLinChannel{
			MaxVal: 6.89475729316836, TwoPointLin: line,
			PhysicalUnits: v3.PressureUnitsPoundsPerSquareInch,
			Units:         v3.PressureUnitsBar,
		}, "Bar", 0.0689475729316836),
		Entry("pressure to pascals", v3.AIPressureBridgeTwoPointLinChannel{
			MaxVal: 1e7, TwoPointLin: line,
			PhysicalUnits: v3.PressureUnitsBar, Units: v3.PressureUnitsPascals,
		}, "Pascals", 1e5),
		Entry("torque", v3.AITorqueBridgeTwoPointLinChannel{
			MaxVal: 1200, TwoPointLin: line,
			PhysicalUnits: v3.TorqueUnitsFootPounds, Units: v3.TorqueUnitsInchPounds,
		}, "InchPounds", 12.0),
		Entry("torque in ounces", v3.AITorqueBridgeTwoPointLinChannel{
			MaxVal: 1600, TwoPointLin: line,
			PhysicalUnits: v3.TorqueUnitsInchPounds, Units: v3.TorqueUnitsInchOunces,
		}, "InchOunces", 16.0),
		Entry("torque in newton meters", v3.AITorqueBridgeTwoPointLinChannel{
			MaxVal: 135.5817948331400, TwoPointLin: line,
			PhysicalUnits: v3.TorqueUnitsFootPounds, Units: v3.TorqueUnitsNewtonMeters,
		}, "NewtonMeters", 1.3558179483314),
	)

	DescribeTable("Should join the calibration and a custom scale in one curve",
		func(
			ctx SpecContext,
			ch v3.AIChannelVariant,
			expected curve.CurveVariant,
			readings spatial.ClosedBounds,
		) {
			in, s := migrate(ctx, ch)
			Expect(s.Curve).To(HaveValue(Equal(curve.Curve{Variant: expected})))
			Expect(in.Range).To(Equal(readings))
		},
		Entry("two lines",
			v3.AIForceBridgeTwoPointLinChannel{
				MinVal: 10, MaxVal: 210,
				TwoPointLin:   line,
				CustomScale:   doubled,
				PhysicalUnits: v3.ForceUnitsNewtons,
			},
			curve.MapCurve{
				PreScaled: spatial.ClosedBounds{Upper: 2},
				Scaled:    spatial.Endpoints{Lower: 10, Upper: 210},
			},
			spatial.ClosedBounds{Upper: 2},
		),
		Entry("a table and a line",
			v3.AIForceBridgeTableChannel{
				MinVal: 10, MaxVal: 90,
				Table:         table,
				CustomScale:   doubled,
				PhysicalUnits: v3.ForceUnitsNewtons,
			},
			curve.TableCurve{Breakpoints: []curve.Breakpoint{
				{Scaled: 10},
				{PreScaled: 1, Scaled: 90},
				{PreScaled: 2, Scaled: 210},
			}},
			spatial.ClosedBounds{Upper: 1},
		),
		Entry("a polynomial and a line",
			v3.AIForceBridgePolynomialChannel{
				MinVal: 10, MaxVal: 110,
				BridgePolynomial: polynomial,
				CustomScale:      doubled,
				PhysicalUnits:    v3.ForceUnitsNewtons,
			},
			curve.PolynomialCurve{Coeffs: []float64{12, 80, 10}},
			spatial.ClosedBounds{Upper: 1},
		),
		Entry("a line and a table",
			v3.AIForceBridgeTwoPointLinChannel{
				MinVal: 1, MaxVal: 4,
				TwoPointLin:   line,
				CustomScale:   squared,
				PhysicalUnits: v3.ForceUnitsNewtons,
			},
			curve.TableCurve{Breakpoints: []curve.Breakpoint{
				{}, {PreScaled: 1, Scaled: 1}, {PreScaled: 2, Scaled: 4},
			}},
			spatial.ClosedBounds{Lower: 1, Upper: 2},
		),
		Entry("a line that falls and a table",
			v3.AIForceBridgeTwoPointLinChannel{
				MinVal: 1, MaxVal: 4,
				SecondElectricalVal: 2, FirstPhysicalVal: 100,
				CustomScale:   squared,
				PhysicalUnits: v3.ForceUnitsNewtons,
			},
			curve.TableCurve{Breakpoints: []curve.Breakpoint{
				{Scaled: 4}, {PreScaled: 1, Scaled: 1}, {PreScaled: 2},
			}},
			spatial.ClosedBounds{Upper: 1},
		),
		Entry("a polynomial that is a line and a table",
			v3.AIForceBridgePolynomialChannel{
				MinVal: 1, MaxVal: 4,
				ForwardCoeffs: []float64{0, 50}, ReverseCoeffs: []float64{0, 0.02},
				CustomScale:   squared,
				PhysicalUnits: v3.ForceUnitsNewtons,
			},
			curve.TableCurve{Breakpoints: []curve.Breakpoint{
				{}, {PreScaled: 1, Scaled: 1}, {PreScaled: 2, Scaled: 4},
			}},
			spatial.ClosedBounds{Lower: 1, Upper: 2},
		),
		Entry("a line and a polynomial",
			v3.AIForceBridgeTwoPointLinChannel{
				MinVal: 10, MaxVal: 110,
				SecondElectricalVal: 2,
				FirstPhysicalVal:    10,
				SecondPhysicalVal:   110,
				CustomScale: custom(v3.PolynomialScale{
					ForwardCoeffs:  []float64{3, 2, 1},
					ReverseCoeffs:  []float64{0, 1},
					PreScaledUnits: v3.UnitsNewtons,
				}),
				PhysicalUnits: v3.ForceUnitsNewtons,
			},
			curve.PolynomialCurve{Coeffs: []float64{123, 1100, 2500}},
			spatial.ClosedBounds{Upper: 2},
		),
	)

	It("Should join two tables in one of 1,000 points across the first", func(
		ctx SpecContext,
	) {
		in, s := migrate(ctx, v3.AIForceBridgeTableChannel{
			MinVal: 0, MaxVal: 0.8,
			Table:         table,
			CustomScale:   squared,
			PhysicalUnits: v3.ForceUnitsNewtons,
		})
		Expect(in.Range).To(Equal(spatial.ClosedBounds{Upper: 1}))
		joined, ok := s.Curve.Variant.(curve.TableCurve)
		Expect(ok).To(BeTrue())
		points := joined.Breakpoints
		Expect(points).To(HaveLen(1000))
		Expect(points[0]).To(Equal(curve.Breakpoint{}))
		Expect(points[999]).To(Equal(curve.Breakpoint{PreScaled: 2, Scaled: 4}))
		readings := []float64{0.5, 1, 1.5}
		live.Evaluate(*s.Curve, readings)
		// 20, 40, and 70 N.
		Expect(readings).To(HaveExactElements(
			BeNumerically("~", 0.4, 1e-3),
			BeNumerically("~", 0.8, 1e-3),
			BeNumerically("~", 2.2, 1e-3),
		))
	})

	It("Should join a polynomial and a table across the range", func(ctx SpecContext) {
		in, s := migrate(ctx, v3.AIForceBridgePolynomialChannel{
			MinVal: 0, MaxVal: 0.9,
			ForwardCoeffs: []float64{0, 40, 5},
			ReverseCoeffs: []float64{0, 1.0 / 45},
			CustomScale:   squared,
			PhysicalUnits: v3.ForceUnitsNewtons,
		})
		Expect(in.Range).To(Equal(spatial.ClosedBounds{Upper: 1}))
		joined, ok := s.Curve.Variant.(curve.TableCurve)
		Expect(ok).To(BeTrue())
		points := joined.Breakpoints
		Expect(points).To(HaveLen(1000))
		Expect(points[0]).To(Equal(curve.Breakpoint{}))
		Expect(points[999].PreScaled).To(Equal(1.0))
		Expect(points[999].Scaled).To(BeNumerically("~", 0.9, 1e-12))
	})

	DescribeTable("Should give no curve for two that have no readings in the range",
		func(ctx SpecContext, ch v3.AIChannelVariant) {
			in, s := migrate(ctx, ch)
			Expect(s.Curve).To(BeNil())
			Expect(in.Range).To(Equal(spatial.ClosedBounds{Upper: 1}))
		},
		Entry("a range past the end of two tables", v3.AIForceBridgeTableChannel{
			MinVal: 5, MaxVal: 10,
			Table:         table,
			CustomScale:   squared,
			PhysicalUnits: v3.ForceUnitsNewtons,
		}),
		Entry("a polynomial with no reverse coefficients and a table",
			v3.AIForceBridgePolynomialChannel{
				MinVal: 0, MaxVal: 4,
				ForwardCoeffs: []float64{1, 40, 5},
				CustomScale:   squared,
				PhysicalUnits: v3.ForceUnitsNewtons,
			},
		),
	)

	It("Should give a custom scale the units that it takes", func(ctx SpecContext) {
		in, s := migrate(ctx, v3.AIForceBridgeTwoPointLinChannel{
			MaxVal:        224.808943099710,
			TwoPointLin:   line,
			PhysicalUnits: v3.ForceUnitsNewtons,
			CustomScale: custom(v3.LinearScale{
				Slope: 10, PreScaledUnits: v3.UnitsPounds, ScaledUnits: "bags",
			}),
		})
		Expect(in.Range).To(Equal(spatial.ClosedBounds{Upper: 2}))
		Expect(s.InputUnit).To(Equal("mVoltsPerVolt"))
		Expect(s.OutputUnit).To(Equal("bags"))
		readings := []float64{2}
		live.Evaluate(*s.Curve, readings)
		Expect(readings[0]).To(BeNumerically("~", 224.808943099710, 1e-9))
	})

	DescribeTable("Should give no curve when a part was not finished",
		func(ctx SpecContext, ch v3.AIChannelVariant) {
			_, s := migrate(ctx, ch)
			Expect(s.Curve).To(BeNil())
		},
		Entry("a calibration with one point", v3.AIForceBridgeTableChannel{
			ElectricalVals: []float64{1}, PhysicalVals: []float64{1},
		}),
		Entry("a calibration with one point and a custom scale",
			v3.AIForceBridgeTableChannel{
				CustomScale:   doubled,
				PhysicalUnits: v3.ForceUnitsNewtons,
			},
		),
		Entry("a custom scale with no points", v3.AIForceBridgeTwoPointLinChannel{
			TwoPointLin:   line,
			CustomScale:   custom(v3.TableScale{PreScaledUnits: v3.UnitsNewtons}),
			PhysicalUnits: v3.ForceUnitsNewtons,
		}),
		Entry("a custom scale of another quantity",
			v3.AIForceBridgeTwoPointLinChannel{
				TwoPointLin: line,
				CustomScale: custom(v3.LinearScale{
					Slope: 1, PreScaledUnits: v3.UnitsPascals,
				}),
				PhysicalUnits: v3.ForceUnitsNewtons,
			},
		),
		Entry("a flat calibration and a table", v3.AIForceBridgeTwoPointLinChannel{
			SecondElectricalVal: 2,
			CustomScale:         squared,
			PhysicalUnits:       v3.ForceUnitsNewtons,
		}),
	)
})
