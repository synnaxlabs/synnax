// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:words bara barg klbf krpm mbara mbarg

package unit_test

import (
	"encoding/json/v2"
	"io/fs"
	"math"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/unit"
)

// Exact definitions that several units build on, in SI units. The inch and the pound
// are from the agreement of 1959, and the mercury and the water of a pressure gauge
// have their conventional densities.
const (
	inch         = 0.0254
	foot         = 12 * inch
	mile         = 5280 * foot
	nauticalMile = 1852
	pound        = 0.45359237
	gravity      = 9.80665
	poundForce   = pound * gravity
	psi          = poundForce / (inch * inch)
	atmosphere   = 101325
	mercury      = 13595.1 * gravity
	water        = 1000 * gravity
	gallon       = 231 * inch * inch * inch
	minute       = 60
	hour         = 60 * minute
	degree       = math.Pi / 180
	turn         = 2 * math.Pi
)

// sizes holds the size of each unit in the base unit of its kind, worked out from its
// definition. Go computes constants exactly, and rounds only the result.
var sizes = map[unit.Kind]map[string]float64{
	unit.KindPressure: {
		"Pa": 1, "pPa": 1e-12, "nPa": 1e-9, "µPa": 1e-6, "mPa": 1e-3, "hPa": 1e2,
		"kPa": 1e3, "MPa": 1e6, "GPa": 1e9,
		"mbar": 1e2, "bar": 1e5,
		"psi": psi, "ksi": 1e3 * psi,
		"atm": atmosphere, "torr": atmosphere / 760.0, "mTorr": atmosphere / 760e3,
		"mmHg": 1e-3 * mercury, "inHg": inch * mercury, "inH₂O": inch * water,
	},
	unit.KindAbsolutePressure: {
		"kPaa": 1e3, "MPaa": 1e6, "mbara": 1e2, "bara": 1e5, "psia": psi,
	},
	unit.KindGaugePressure: {
		"kPag": 1e3, "MPag": 1e6, "mbarg": 1e2, "barg": 1e5, "psig": psi,
	},
	unit.KindTemperature: {
		"K": 1, "fK": 1e-15, "pK": 1e-12, "nK": 1e-9, "µK": 1e-6, "mK": 1e-3, "kK": 1e3,
		"°C": 1, "°F": 5.0 / 9, "°R": 5.0 / 9,
	},
	unit.KindTemperatureDifference: {"ΔK": 1, "Δ°C": 1, "Δ°F": 5.0 / 9},
	unit.KindMassFlow: {
		"kg/s": 1, "g/s": 1e-3, "kg/min": 1.0 / minute, "kg/h": 1.0 / hour,
		"t/h": 1e3 / hour, "lb/s": pound, "lb/min": pound / minute,
		"lb/h": pound / hour,
	},
	unit.KindVolumeFlow: {
		"m³/s": 1, "m³/h": 1.0 / hour, "L/s": 1e-3, "L/min": 1e-3 / minute,
		"L/h": 1e-3 / hour, "mL/min": 1e-6 / minute, "gpm": gallon / minute,
		"ft³/min": foot * foot * foot / minute,
	},
	unit.KindForce: {
		"N": 1, "mN": 1e-3, "kN": 1e3, "MN": 1e6, "kgf": gravity,
		"lbf": poundForce, "klbf": 1e3 * poundForce, "ozf": poundForce / 16,
	},
	unit.KindTorque: {
		"N·m": 1, "kN·m": 1e3, "ft·lb": foot * poundForce, "in·lb": inch * poundForce,
		"in·oz": inch * poundForce / 16,
	},
	unit.KindMass: {
		"kg": 1, "g": 1e-3, "mg": 1e-6, "µg": 1e-9, "ng": 1e-12, "pg": 1e-15,
		"fg": 1e-18, "t": 1e3, "lb": pound, "oz": pound / 16,
	},
	unit.KindLength: {
		"m": 1, "fm": 1e-15, "pm": 1e-12, "nm": 1e-9, "µm": 1e-6, "mm": 1e-3,
		"cm": 1e-2, "dm": 1e-1, "km": 1e3,
		"mil": 1e-3 * inch, "in": inch, "ft": foot, "yd": 3 * foot, "mi": mile,
		"nmi": nauticalMile,
	},
	unit.KindArea: {
		"m²": 1, "cm²": 1e-4, "mm²": 1e-6, "in²": inch * inch, "ft²": foot * foot,
	},
	unit.KindVolume: {
		"m³": 1, "L": 1e-3, "mL": 1e-6, "cm³": 1e-6, "in³": inch * inch * inch,
		"ft³": foot * foot * foot, "gal": gallon,
	},
	unit.KindSpeed: {
		"m/s": 1, "mm/s": 1e-3, "km/h": 1e3 / hour, "in/s": inch, "ft/s": foot,
		"mph": mile / hour, "kn": 1.0 * nauticalMile / hour,
	},
	unit.KindAcceleration: {"m/s²": 1, "in/s²": inch, "ft/s²": foot, "g₀": gravity},
	unit.KindAngle:        {"rad": 1, "°": degree, "rev": turn},
	unit.KindRotationalSpeed: {
		"rad/s": 1, "°/s": degree, "rps": turn, "rpm": turn / minute,
		"krpm": 1e3 * turn / minute,
	},
	unit.KindTime: {
		"s": 1, "ns": 1e-9, "µs": 1e-6, "ms": 1e-3, "min": minute, "h": hour,
		"d": 24 * hour,
	},
	unit.KindFrequency: {"Hz": 1, "kHz": 1e3, "MHz": 1e6, "GHz": 1e9},
	unit.KindVoltage: {
		"V": 1, "fV": 1e-15, "pV": 1e-12, "nV": 1e-9, "µV": 1e-6, "mV": 1e-3, "kV": 1e3,
		"MV": 1e6,
	},
	unit.KindCurrent: {
		"A": 1, "fA": 1e-15, "pA": 1e-12, "nA": 1e-9, "µA": 1e-6, "mA": 1e-3, "kA": 1e3,
		"MA": 1e6,
	},
	unit.KindResistance: {"Ω": 1, "mΩ": 1e-3, "kΩ": 1e3, "MΩ": 1e6},
	unit.KindCharge: {
		"pC": 1e-12, "nC": 1e-9, "µC": 1e-6, "mC": 1e-3, "Ah": hour, "mAh": 1e-3 * hour,
	},
	unit.KindPower: {
		"W": 1, "mW": 1e-3, "kW": 1e3, "MW": 1e6, "hp": 550 * foot * poundForce,
	},
	unit.KindEnergy: {
		"J": 1, "kJ": 1e3, "MJ": 1e6, "Wh": hour, "kWh": 1e3 * hour,
	},
	unit.KindStrain:      {"strain": 1, "µε": 1e-6},
	unit.KindBridgeRatio: {"V/V": 1, "mV/V": 1e-3},
	unit.KindRatio:       {"%": 1e-2, "ppm": 1e-6, "ppb": 1e-9},
	unit.KindCount:       {"count": 1, "samples": 1, "ticks": 1},
	unit.KindAmountOfData: {
		"bit": 1, "byte": 8, "KiB": 8 << 10, "MiB": 8 << 20, "GiB": 8 << 30,
	},
}

// readCases reads the cases of a file that the TypeScript specs read too.
func readCases[T any](file string) []T {
	GinkgoHelper()
	var cases []T
	data := MustSucceed(fs.ReadFile(os.DirFS("../../testdata/unit"), file))
	Expect(json.Unmarshal(data, &cases)).To(Succeed())
	Expect(cases).ToNot(BeEmpty())
	return cases
}

func findEntries() []TableEntry {
	GinkgoHelper()
	type findCase struct {
		Name   string  `json:"name"`
		Text   string  `json:"text"`
		Symbol *string `json:"symbol"`
	}
	return lo.Map(readCases[findCase]("find.json"), func(c findCase, _ int) TableEntry {
		return Entry(c.Name, c.Text, c.Symbol)
	})
}

func differEntries() []TableEntry {
	GinkgoHelper()
	type differCase struct {
		Name   string `json:"name"`
		A      string `json:"a"`
		B      string `json:"b"`
		Differ bool   `json:"differ"`
	}
	return lo.Map(
		readCases[differCase]("differ.json"),
		func(c differCase, _ int) TableEntry {
			return Entry(c.Name, c.A, c.B, c.Differ)
		},
	)
}

func find(text string) unit.Unit {
	GinkgoHelper()
	return MustBeOK(unit.Find(text))
}

// convert returns value, which is in the unit from, in the unit to.
func convert(value float64, from, to string) float64 {
	GinkgoHelper()
	f, t := find(from), find(to)
	Expect(f.Kind).To(Equal(t.Kind))
	up, down := f.Factor*t.Divisor, f.Divisor*t.Factor
	// To take 273.15 off a few nanokelvins and add it again would lose them.
	if shift := t.Zero - f.Zero*up/down; math.Abs(shift) <= 1e-12*math.Abs(t.Zero) {
		return value * up / down
	}
	return (value-f.Zero)*up/down + t.Zero
}

var _ = Describe("Unit", func() {
	Describe("Units", func() {
		It("Should give each unit the size of its definition", func() {
			known := 0
			for _, u := range unit.Units() {
				Expect(u.Factor).To(BeNumerically(">", 0), u.Name)
				Expect(u.Divisor).To(BeNumerically(">", 0), u.Name)
				Expect(sizes[u.Kind]).To(HaveKey(u.Symbol))
				size := sizes[u.Kind][u.Symbol]
				Expect(u.Factor/u.Divisor).To(
					BeNumerically("~", size, 3e-16*size), u.Name,
				)
			}
			for _, units := range sizes {
				known += len(units)
			}
			Expect(unit.Units()).To(HaveLen(known))
		})

		It("Should give each unit without π two whole numbers", func() {
			for _, u := range unit.Units() {
				if u.Kind == unit.KindAngle || u.Kind == unit.KindRotationalSpeed {
					continue
				}
				Expect(u.Factor).To(Equal(math.Trunc(u.Factor)), u.Name)
				Expect(u.Divisor).To(Equal(math.Trunc(u.Divisor)), u.Name)
			}
		})

		It("Should give a zero only to the temperatures that need one", func() {
			zeros := make(map[string]float64)
			for _, u := range unit.Units() {
				if u.Zero != 0 {
					zeros[u.Symbol] = u.Zero
				}
			}
			Expect(zeros).To(Equal(map[string]float64{
				"°F": 32, "°R": 491.67, "kK": 0.27315, "K": 273.15, "mK": 273.15e3,
				"µK": 273.15e6, "nK": 273.15e9, "pK": 273.15e12, "fK": 273.15e15,
			}))
		})

		It("Should name one unit by each symbol, alias, and name", func() {
			seen := make(map[string]string)
			for _, u := range unit.Units() {
				Expect(u.Name).ToNot(BeEmpty(), u.Symbol)
				for _, text := range append([]string{u.Symbol, u.Name}, u.Aliases...) {
					Expect(seen).ToNot(HaveKey(text), "%s names two units", text)
					seen[text] = u.Symbol
				}
			}
		})

		It("Should name another unit by each loose symbol", func() {
			loose := make(map[string][]string)
			for _, u := range unit.Units() {
				for _, symbol := range u.Loose {
					Expect(find(symbol).Symbol).To(Equal(symbol), u.Symbol)
				}
				if len(u.Loose) > 0 {
					loose[u.Symbol] = u.Loose
				}
			}
			Expect(loose).To(Equal(map[string][]string{
				"psia": {"psi"},
				"bara": {"bar"}, "mbara": {"mbar"}, "kPaa": {"kPa"}, "MPaa": {"MPa"},
				"psig": {"psi"}, "barg": {"bar"}, "mbarg": {"mbar"}, "kPag": {"kPa"},
				"MPag": {"MPa"}, "mmHg": {"torr"}, "lbf": {"lb"}, "ozf": {"oz"},
				"kgf": {"kg"}, "g₀": {"g"},
			}))
		})
	})

	Describe("Find", func() {
		It("Should find each unit by its symbol, each alias, and its name", func() {
			for _, u := range unit.Units() {
				for _, text := range append([]string{u.Symbol, u.Name}, u.Aliases...) {
					Expect(find(text)).To(Equal(u), text)
				}
			}
		})

		DescribeTable("Should give the shared answer",
			func(text string, symbol *string) {
				u, ok := unit.Find(text)
				Expect(ok).To(Equal(symbol != nil))
				if symbol != nil {
					Expect(u.Symbol).To(Equal(*symbol))
				}
			},
			findEntries(),
		)
	})

	Describe("Conversion", func() {
		// These have a round answer that a person expects to see with no stray digits.
		DescribeTable("Should give the exact answer",
			func(value float64, from, to string, expected float64) {
				Expect(convert(value, from, to)).To(Equal(expected))
			},
			Entry("the boiling point of water", 100.0, "°C", "°F", 212.0),
			Entry("the freezing point of water", 0.0, "°C", "°F", 32.0),
			Entry("the boiling point of water in °F", 212.0, "°F", "°C", 100.0),
			Entry("the freezing point of water in °F", 32.0, "°F", "°C", 0.0),
			Entry("the point where °C and °F meet", -40.0, "°F", "°C", -40.0),
			Entry("0 °C in kelvins", 0.0, "°C", "K", 273.15),
			Entry("millivolts to volts", 4700.0, "mV", "V", 4.7),
			Entry("volts to millivolts", 4.7, "V", "mV", 4700.0),
			Entry("atmospheres to torr", 1.0, "atm", "torr", 760.0),
			Entry("12 °C to °F", 12.0, "°C", "°F", 53.6),
			Entry("70 °F to °C", 70.0, "°F", "°C", 190.0/9),
			Entry("millikelvins to kelvins", 15.0, "mK", "K", 0.015),
			Entry("nanokelvins to kelvins", 100.0, "nK", "K", 1e-7),
			Entry("femtokelvins to kelvins", 3.0, "fK", "K", 3e-15),
			Entry("kelvins to °R", 100.0, "K", "°R", 180.0),
			Entry("feet to inches", 3.0, "ft", "in", 36.0),
			Entry("a difference of 10 °C to °F", 10.0, "Δ°C", "Δ°F", 18.0),
		)

		DescribeTable("Should turn a value into another unit of its kind",
			func(value float64, from, to string, expected float64) {
				Expect(convert(value, from, to)).
					To(BeNumerically("~", expected, 1e-9*max(1, expected)))
			},
			Entry("psi to bar", 100.0, "psi", "bar", 6.894757293168361),
			Entry("bar to psi", 50.0, "bar", "psi", 725.1886886510489),
			Entry("absolute zero in °F", 0.0, "K", "°F", -459.67),
			Entry("absolute zero in °R", 0.0, "K", "°R", 0.0),
			Entry("gallons to liters", 1.0, "gal", "L", 3.785411784),
			Entry("pounds of force to newtons", 1.0, "lbf", "N", 4.4482216152605),
			Entry("rpm to degrees per second", 1.0, "rpm", "°/s", 6.0),
			Entry("horsepower to watts", 1.0, "hp", "W", 745.6998715822702),
			Entry("miles per hour to km/h", 60.0, "mph", "km/h", 96.56064),
		)

		DescribeTable("Should keep apart quantities that do not convert",
			func(a, b string) { Expect(find(a).Kind).ToNot(Equal(find(b).Kind)) },
			Entry("pressure and gauge pressure", "psi", "psig"),
			Entry("pressure and absolute pressure", "psi", "psia"),
			Entry("absolute and gauge pressure", "bara", "barg"),
			Entry("mass and force", "lb", "lbf"),
			Entry("a temperature and a difference of temperature", "°C", "Δ°C"),
			Entry("torque and energy", "N·m", "J"),
			Entry("a ratio of voltages and a voltage", "mV/V", "mV"),
			Entry("frequency and rotational speed", "Hz", "rpm"),
		)
	})

	Describe("Differ", func() {
		DescribeTable("Should give the shared answer in both orders",
			func(a, b string, expected bool) {
				Expect(unit.Differ(a, b)).To(Equal(expected))
				Expect(unit.Differ(b, a)).To(Equal(expected))
			},
			differEntries(),
		)
	})
})
