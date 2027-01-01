// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni

import (
	"reflect"

	"github.com/synnaxlabs/x/errors"
)

// unitSymbols holds the symbol of each unit that a config names.
var unitSymbols = map[string]string{
	"Volts":                  "V",
	"mVoltsPerVolt":          "mV/V",
	"VoltsPerVolt":           "V/V",
	"Amps":                   "A",
	"Ohms":                   "Ω",
	"Coulombs":               "C",
	"PicoCoulombs":           "pC",
	"DegC":                   "°C",
	"DegF":                   "°F",
	"DegR":                   "°R",
	"Kelvins":                "K",
	"Strain":                 "strain",
	"g":                      "g₀",
	"MetersPerSecondSquared": "m/s²",
	"InchesPerSecondSquared": "in/s²",
	"MetersPerSecond":        "m/s",
	"InchesPerSecond":        "in/s",
	"Newtons":                "N",
	"Pounds":                 "lbf",
	"KilogramForce":          "kgf",
	"PoundsPerSquareInch":    "psi",
	"Pascals":                "Pa",
	"Bar":                    "bar",
	"NewtonMeters":           "N·m",
	"InchOunces":             "in·oz",
	"InchPounds":             "in·lb",
	"FootPounds":             "ft·lb",
	"Hz":                     "Hz",
	"Seconds":                "s",
	"Ticks":                  "ticks",
	"RPM":                    "RPM",
	"Radians/s":              "rad/s",
	"Degrees/s":              "°/s",
	"m/s":                    "m/s",
	"in/s":                   "in/s",
	"Meters":                 "m",
	"Inches":                 "in",
	"Degrees":                "°",
	"Radians":                "rad",
}

// unitSymbol returns the symbol of the unit that a config calls name, or name itself
// when it is not one of the names of NI, such as text that a user typed.
func unitSymbol(name string) string {
	if symbol, ok := unitSymbols[name]; ok {
		return symbol
	}
	return name
}

// portUnit returns the symbol of the unit that variant, an analog or counter input or
// an analog output, reads or writes at its port, or an empty string for a plain number.
func portUnit(variant any) string {
	switch v := variant.(type) {
	case AIVoltageChannel, AIVoltageRMSChannel, AOVoltageChannel:
		return "V"
	case AIVoltageWithExcitChannel:
		if v.ScaledByExcitation {
			return "V/V"
		}
		return "V"
	case AICurrentChannel, AICurrentRMSChannel, AOCurrentChannel:
		return "A"
	case AIFreqVoltageChannel:
		return "Hz"
	case AIMicrophoneChannel:
		return "Pa"
	case AIResistanceChannel:
		return "Ω"
	case AIStrainGaugeChannel:
		return "strain"
	case CIDutyCycleChannel, CIEdgeCountChannel, nil:
		return ""
	default:
		units := reflect.ValueOf(v).FieldByName("Units")
		if !units.IsValid() {
			panic(errors.Newf("input variant %T has no Units field", variant))
		}
		return unitSymbol(units.String())
	}
}
