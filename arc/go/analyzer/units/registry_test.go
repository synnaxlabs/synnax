// Copyright 2026 Synnax Labs, Inc.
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
			Entry("another symbol", "%", "pct"),
			Entry("a symbol with a sign", "µs", "us"),
			Entry("an alias", "PSI", "psi"),
			Entry("an absolute temperature", "K", "K"),
		)
		DescribeTable("Should convert a unit that has no name in Arc",
			func(text, to string, expected float64) {
				found := units.In(types.F64(), text).Unit
				Expect(found.Name).To(Equal(text))
				Expect(units.ScaleFactor(found, MustBeOK(units.Resolve(to)))).
					To(BeNumerically("~", expected, 1e-3))
			},
			Entry("a pressure", "inHg", "Pa", 3386.389),
			Entry("a temperature that starts at absolute zero", "°R", "K", 5.0/9),
		)
		DescribeTable(
			"Should give no size to a unit that Arc cannot convert",
			func(text string) {
				Expect(units.In(types.F64(), text).Unit).
					To(Equal(&types.Unit{Name: text}))
			},
			Entry("a temperature with an offset", "°C"),
			Entry("a temperature with an offset and another size", "°F"),
			Entry("a gauge pressure", "psig"),
			Entry("an absolute pressure", "psia"),
			Entry("a unit of a quantity that Arc has no name for", "kg/s"),
		)
		DescribeTable(
			"Should give no unit for text that names none",
			func(text string) {
				Expect(units.In(types.F64(), text)).To(Equal(types.F64()))
			},
			Entry("a unit that means two sizes", "ton"),
			Entry("text that is no unit", "of max"),
			Entry("no text", ""),
		)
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
