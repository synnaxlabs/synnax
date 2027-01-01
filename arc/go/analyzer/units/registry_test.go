// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package units_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/unit"
)

// ambiguous holds the names that the shared list leaves out, because people use each
// for two units: ton for 1,000 kg and for 2,000 lb, the others for powers of 1,000 and
// of 1,024 bytes.
var ambiguous = []string{"ton", "KB", "MB", "GB"}

var _ = Describe("Registry", func() {
	Describe("Resolve", func() {
		type validEntry struct {
			name       string
			scale      float64
			approx     bool
			dimensions types.Dimensions
		}

		DescribeTable(
			"Valid units",
			func(unitName string, expected validEntry) {
				u := MustBeOK(units.Resolve(unitName))
				Expect(u.Name).To(Equal(expected.name))
				if expected.approx {
					Expect(u.Scale).To(BeNumerically("~", expected.scale, 0.01))
				} else {
					Expect(u.Scale).To(Equal(expected.scale))
				}
				Expect(u.Dimensions).To(Equal(expected.dimensions))
			},
			// Time units
			Entry("nanoseconds", "ns", validEntry{"ns", 1.0, false, types.DimTime}),
			Entry("milliseconds", "ms", validEntry{"ms", 1e6, false, types.DimTime}),
			Entry("seconds", "s", validEntry{"s", 1e9, false, types.DimTime}),
			Entry("minutes", "min", validEntry{"min", 60e9, false, types.DimTime}),
			Entry("hours", "h", validEntry{"h", 3600e9, false, types.DimTime}),
			Entry("days", "d", validEntry{"d", 86400e9, false, types.DimTime}),
			// Pressure units
			Entry("psi", "psi", validEntry{"psi", 6894.76, true, types.DimPressure}),
			Entry("Pa", "Pa", validEntry{"Pa", 1.0, false, types.DimPressure}),
			Entry("bar", "bar", validEntry{"bar", 1e5, false, types.DimPressure}),
			// Frequency units
			Entry(
				"Hz (uppercase)",
				"Hz",
				validEntry{"Hz", 1.0, false, types.DimFrequency},
			),
			Entry(
				"hz (lowercase)",
				"hz",
				validEntry{"hz", 1.0, false, types.DimFrequency},
			),
			Entry("kHz", "kHz", validEntry{"kHz", 1e3, false, types.DimFrequency}),
			Entry("MHz", "MHz", validEntry{"MHz", 1e6, false, types.DimFrequency}),
			Entry("GHz", "GHz", validEntry{"GHz", 1e9, false, types.DimFrequency}),
			Entry("ghz", "ghz", validEntry{"ghz", 1e9, false, types.DimFrequency}),
			// Length units
			Entry("m (meters)", "m", validEntry{"m", 1.0, false, types.DimLength}),
			Entry("km", "km", validEntry{"km", 1e3, false, types.DimLength}),
			Entry("ft", "ft", validEntry{"ft", 0.3048, true, types.DimLength}),
			// Voltage units
			Entry("V", "V", validEntry{"V", 1.0, false, types.DimVoltage}),
			Entry("mV", "mV", validEntry{"mV", 1e-3, false, types.DimVoltage}),
		)

		DescribeTable("Invalid units",
			func(unitName string) {
				_, ok := units.Resolve(unitName)
				Expect(ok).To(BeFalse())
			},
			Entry("unknown unit", "foobar"),
			Entry("empty string", ""),
		)
	})

	Describe("In", func() {
		DescribeTable(
			"Should return the unit that means the same",
			func(text, name string) {
				want := MustBeOK(units.Resolve(name))
				Expect(units.In(types.F64(), text)).
					To(Equal(types.WithUnit(types.F64(), want)))
			},
			Entry("its own symbol", "psi", "psi"),
			Entry("an alias", "PSI", "psi"),
			Entry("an absolute temperature", "K", "K"),
			Entry("a flow", "kg/s", "kg/s"),
			Entry("a gauge pressure", "psig", "psig"),
			Entry("a temperature with an offset", "°C", "degC"),
		)
		DescribeTable("Should convert a unit that source has another name for",
			func(text, to string, expected float64) {
				found := units.In(types.F64(), text).Unit
				Expect(found.Name).To(Equal(text))
				Expect(units.ScaleFactor(found, MustBeOK(units.Resolve(to)))).
					To(BeNumerically("~", expected, 1e-3))
			},
			Entry("a ratio", "%", "pct", 1.0),
			Entry("a symbol with a sign", "µs", "us", 1.0),
			Entry("a pressure", "inHg", "Pa", 3386.389),
			Entry("a temperature that starts at absolute zero", "°R", "K", 5.0/9),
		)
		DescribeTable(
			"Should give no size to text that names no one unit",
			func(text string) {
				Expect(units.In(types.F64(), text).Unit).
					To(Equal(&types.Unit{Name: text}))
			},
			Entry("a unit that means two sizes", "ton"),
			Entry("the text of a person", "of max"),
		)
		It("Should give no unit for no text", func() {
			Expect(units.In(types.F64(), "")).To(Equal(types.F64()))
		})
		It("Should keep a whole number in ns from being a timestamp", func() {
			t := units.In(types.I64(), "ns")
			Expect(MustBeOK(t.ToTelem())).To(Equal(telem.Int64T))
			Expect(units.ScaleFactor(MustBeOK(units.Resolve("ms")), t.Unit)).
				To(Equal(1e6))
		})
		It("Should keep a timestamp", func() {
			Expect(units.In(types.TimeStamp(), "psi")).To(Equal(types.TimeStamp()))
			Expect(units.In(types.TimeStamp(), "")).To(Equal(types.TimeStamp()))
		})
	})

	DescribeTable("InUnitOf",
		func(t, of, expected types.Type) {
			Expect(units.InUnitOf(t, of)).To(Equal(expected))
		},
		Entry("a unit", types.I64(), units.In(types.F64(), "psi"),
			units.In(types.I64(), "psi")),
		Entry("no unit", units.In(types.F64(), "psi"), types.F64(), types.F64()),
		Entry("ns for a whole number", types.I64(), units.In(types.F64(), "ns"),
			units.In(types.I64(), "ns")),
		Entry("ns of a whole number", types.F64(), units.In(types.I64(), "ns"),
			units.In(types.F64(), "ns")),
		Entry("a unit for a timestamp", types.TimeStamp(),
			units.In(types.F64(), "psi"), types.TimeStamp()),
		Entry("the ns of a timestamp", types.I64(), types.TimeStamp(), types.I64()),
	)

	DescribeTable(
		"Exact conversion factors",
		func(from, to string, expected float64) {
			f := MustSucceed(units.ScaleFactor(
				MustBeOK(units.Resolve(from)),
				MustBeOK(units.Resolve(to)),
			))
			Expect(f).To(BeNumerically("~", expected, math.Abs(expected)*1e-12))
		},
		Entry("deg to rad", "deg", "rad", math.Pi/180),
		Entry("rev to rad", "rev", "rad", 2*math.Pi),
		Entry("rev to deg", "rev", "deg", 360.0),
		Entry("lb to kg", "lb", "kg", 0.45359237),
		Entry("oz to lb", "oz", "lb", 1.0/16),
		Entry("psi to Pa", "psi", "Pa", 0.45359237*9.80665/(0.0254*0.0254)),
		Entry("torr to Pa", "torr", "Pa", 101325.0/760),
	)

	DescribeTable("Should keep the size of each name that v0.62 has",
		func(d types.Dimensions, sizes map[string]float64) {
			for name, size := range sizes {
				u := MustBeOK(units.Resolve(name))
				Expect(u.Name).To(Equal(name))
				Expect(u.Dimensions).To(Equal(d), name)
				// v0.62 has some sizes to six digits only.
				Expect(u.Scale).To(BeNumerically("~", size, 1e-5*size), name)
			}
		},
		Entry("times", types.DimTime, map[string]float64{
			"ns": 1, "us": 1e3, "ms": 1e6, "s": 1e9, "min": 60e9, "h": 3600e9,
			"d": 86400e9,
		}),
		Entry("lengths", types.DimLength, map[string]float64{
			"fm": 1e-15, "pm": 1e-12, "nm": 1e-9, "um": 1e-6, "mm": 1e-3, "cm": 1e-2,
			"dm": 1e-1, "m": 1, "km": 1e3, "in": 0.0254, "ft": 0.3048, "yd": 0.9144,
			"mi": 1609.344, "nmi": 1852, "meter": 1,
		}),
		Entry("masses", types.DimMass, map[string]float64{
			"fg": 1e-18, "pg": 1e-15, "ng": 1e-12, "ug": 1e-9, "mg": 1e-6, "g": 1e-3,
			"kg": 1, "lb": 0.453592, "oz": 0.0283495, "ton": 1000,
		}),
		Entry("pressures", types.DimPressure, map[string]float64{
			"pPa": 1e-12, "nPa": 1e-9, "uPa": 1e-6, "mPa": 1e-3, "Pa": 1, "kPa": 1e3,
			"MPa": 1e6, "GPa": 1e9, "bar": 1e5, "mbar": 100, "psi": 6894.76,
			"atm": 101325, "torr": 133.322,
		}),
		Entry("frequencies", types.DimFrequency, map[string]float64{
			"Hz": 1, "hz": 1, "kHz": 1e3, "khz": 1e3, "MHz": 1e6, "mhz": 1e6,
			"GHz": 1e9,
		}),
		Entry("voltages", types.DimVoltage, map[string]float64{
			"fV": 1e-15, "pV": 1e-12, "nV": 1e-9, "uV": 1e-6, "mV": 1e-3, "V": 1,
			"kV": 1e3, "MV": 1e6,
		}),
		Entry("currents", types.DimCurrent, map[string]float64{
			"fA": 1e-15, "pA": 1e-12, "nA": 1e-9, "uA": 1e-6, "mA": 1e-3, "A": 1,
			"kA": 1e3, "MA": 1e6,
		}),
		Entry("temperatures", types.DimTemperature, map[string]float64{
			"fK": 1e-15, "pK": 1e-12, "nK": 1e-9, "uK": 1e-6, "mK": 1e-3, "K": 1,
			"kK": 1e3,
		}),
		Entry("angles", types.DimAngle, map[string]float64{
			"rad": 1, "deg": 0.0174533, "rev": 6.28319,
		}),
		Entry("amounts of data", types.DimData, map[string]float64{
			"bit": 1, "byte": 8, "KB": 8 * 1024, "MB": 8 * 1024 * 1024,
			"GB": 8 * 1024 * 1024 * 1024, "KiB": 8 * 1024, "MiB": 8 * 1024 * 1024,
			"GiB": 8 * 1024 * 1024 * 1024,
		}),
		Entry("counts", types.DimCount, map[string]float64{
			"count": 1, "samples": 1,
		}),
		Entry("ratios", types.DimNone, map[string]float64{
			"pct": 0.01, "percent": 0.01,
		}),
	)

	It("Should hold each name that the shared list leaves out", func() {
		for _, name := range ambiguous {
			MustBeOK(units.Resolve(name))
			_, ok := unit.Find(name)
			Expect(ok).To(BeFalse(), name)
		}
	})

	Specify("Mutating a Unit Entry Should not Modify Value in Registry", func() {
		u := MustBeOK(units.Resolve("m"))
		u.Scale = 12
		u2 := MustBeOK(units.Resolve("m"))
		Expect(u2.Scale).To(Equal(1.0))
	})
})
