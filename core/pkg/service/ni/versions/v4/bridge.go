// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"reflect"

	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	"github.com/synnaxlabs/x/curve"
)

// calibration is the sensor calibration of a v3 force, pressure, or torque bridge.
type calibration struct {
	// bridge is the plain bridge input that gives the reading.
	bridge v3.AIBridgeChannel
	steps  []step
	// physicalUnits are the units that the steps give.
	physicalUnits string
	// units are the units of the value of the input when it has no custom scale.
	units string
}

// calibrationOf returns the calibration of variant, a v3 analog or counter input, or
// false when the input has none.
func calibrationOf(variant any) (calibration, bool) {
	var (
		c   calibration
		cal step
	)
	if t, ok := embedded[v3.Table](variant, "Table"); ok {
		cal = newStep(task.TableScale{
			PreScaledVals: t.ElectricalVals,
			ScaledVals:    t.PhysicalVals,
		})
		c.bridge.Units = t.ElectricalUnits
	} else if p, ok := embedded[v3.TwoPointLin](variant, "TwoPointLin"); ok {
		cal = newStep(task.MapScale{
			PreScaledMin: p.FirstElectricalVal,
			PreScaledMax: p.SecondElectricalVal,
			ScaledMin:    p.FirstPhysicalVal,
			ScaledMax:    p.SecondPhysicalVal,
		})
		c.bridge.Units = p.ElectricalUnits
	} else if p, ok := embedded[v3.BridgePolynomial](variant, "BridgePolynomial"); ok {
		cal = newPolynomialStep(p.ForwardCoeffs, p.ReverseCoeffs)
		c.bridge.Units = p.ElectricalUnits
	} else {
		return calibration{}, false
	}
	c.steps = []step{cal}
	c.bridge.BaseAIChannel, _ = aiBase[v3.BaseAIChannel](variant)
	c.bridge.MinMaxVal, _ = embedded[v3.MinMaxVal](variant, "MinMaxVal")
	c.bridge.Bridge, _ = embedded[v3.Bridge](variant, "Bridge")
	c.bridge.VoltageExcitation, _ = embedded[v3.VoltageExcitation](
		variant,
		"VoltageExcitation",
	)
	v := reflect.ValueOf(variant)
	c.physicalUnits = v.FieldByName("PhysicalUnits").String()
	c.units = v.FieldByName("Units").String()
	return c, true
}

type quantity uint8

const (
	force quantity = iota
	pressure
	torque
)

const (
	// newtonsPerKilogramForce is the standard acceleration of gravity.
	newtonsPerKilogramForce = 9.80665
	newtonsPerPound         = 0.45359237 * newtonsPerKilogramForce
	metersPerInch           = 0.0254
	metersPerFoot           = 12 * metersPerInch
)

// unitSizes holds the size of each unit of a calibration, in the SI unit of its
// quantity.
var unitSizes = map[string]struct {
	quantity quantity
	size     float64
}{
	string(v3.ForceUnitsNewtons):       {force, 1},
	string(v3.ForceUnitsPounds):        {force, newtonsPerPound},
	string(v3.ForceUnitsKilogramForce): {force, newtonsPerKilogramForce},
	string(v3.PressureUnitsPascals):    {pressure, 1},
	string(v3.PressureUnitsPoundsPerSquareInch): {
		pressure, newtonsPerPound / (metersPerInch * metersPerInch),
	},
	string(v3.PressureUnitsBar):        {pressure, 1e5},
	string(v3.TorqueUnitsNewtonMeters): {torque, 1},
	string(v3.TorqueUnitsInchOunces):   {torque, newtonsPerPound / 16 * metersPerInch},
	string(v3.TorqueUnitsInchPounds):   {torque, newtonsPerPound * metersPerInch},
	string(v3.TorqueUnitsFootPounds):   {torque, newtonsPerPound * metersPerFoot},
}

// conversion returns the step from one unit of a calibration to another. It is not
// finished when the two are not units of one quantity, which DAQmx refused.
func conversion(from, to string) step {
	slope := 1.0
	if from != to {
		f, fromOK := unitSizes[from]
		t, toOK := unitSizes[to]
		if !fromOK || !toOK || f.quantity != t.quantity {
			return step{}
		}
		slope = f.size / t.size
	}
	return step{curve: &curve.Curve{Variant: curve.LinearCurve{Slope: slope}}}
}
