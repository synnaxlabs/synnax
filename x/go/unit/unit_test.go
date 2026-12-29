// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:words DEGC millipascals

package unit_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/unit"
)

func find(text string) unit.Unit {
	GinkgoHelper()
	return MustBeOK(unit.Find(text))
}

// convert returns value, which is in the unit from, in the unit to.
func convert(value float64, from, to string) float64 {
	GinkgoHelper()
	f, t := find(from), find(to)
	Expect(f.Kind).To(Equal(t.Kind))
	return (f.Factor*value + f.Offset - t.Offset) / t.Factor
}

var _ = Describe("Unit", func() {
	Describe("All", func() {
		It("Should hold each symbol and each alias once", func() {
			seen := make(map[string]string)
			for e := range unit.All() {
				for _, text := range append([]string{e.Symbol}, e.Aliases...) {
					Expect(seen).ToNot(HaveKey(text), "%s names two units", text)
					seen[text] = e.Symbol
				}
			}
			Expect(seen).ToNot(BeEmpty())
		})

		It("Should give each unit a name, a kind, and a factor above zero", func() {
			for e := range unit.All() {
				Expect(e.Name).ToNot(BeEmpty(), e.Symbol)
				Expect(e.Kind).ToNot(BeEmpty(), e.Symbol)
				Expect(e.Factor).To(BeNumerically(">", 0), e.Symbol)
			}
		})

		It("Should name a unit of another kind by each loose symbol", func() {
			for e := range unit.All() {
				for _, symbol := range e.Loose {
					Expect(find(symbol).Kind).ToNot(Equal(e.Kind), e.Symbol)
				}
			}
		})
	})

	Describe("Find", func() {
		It("Should find each unit by its symbol and by each alias", func() {
			for e := range unit.All() {
				for _, text := range append([]string{e.Symbol}, e.Aliases...) {
					Expect(find(text)).To(Equal(e.Unit), text)
				}
			}
		})

		DescribeTable("Should find the unit that a text names",
			func(text, symbol string) { Expect(find(text).Symbol).To(Equal(symbol)) },
			Entry("a symbol", "psi", "psi"),
			Entry("another way to write it", "degC", "°C"),
			Entry("a word", "volts", "V"),
			Entry("space around it", "  bar ", "bar"),
			Entry("the Greek letter mu", "\u03bcm", "µm"),
			Entry("the ohm sign", "\u2126", "Ω"),
			Entry("a power with a caret", "m/s^2", "m/s²"),
			Entry("capitals, as a PLC writes them", "PSIG", "psig"),
			Entry("capitals of another way to write it", "DEGC", "°C"),
			Entry("millipascals", "mPa", "mPa"),
			Entry("megapascals", "MPa", "MPa"),
			Entry("a millivolt", "mV", "mV"),
			Entry("a megavolt", "MV", "MV"),
		)

		DescribeTable("Should find no unit",
			func(text string) {
				_, ok := unit.Find(text)
				Expect(ok).To(BeFalse())
			},
			Entry("in empty text", ""),
			Entry("in other text", "counts of the bridge"),
			Entry("in capitals that two units share", "MPA"),
			Entry("in a letter that means two units", "C"),
			Entry("in two capitals", "NA"),
			Entry("in mixed case that no unit has", "Psi"),
		)
	})

	Describe("Conversion", func() {
		DescribeTable("Should turn a value into another unit of its kind",
			func(value float64, from, to string, expected float64) {
				Expect(convert(value, from, to)).
					To(BeNumerically("~", expected, 1e-9*max(1, expected)))
			},
			Entry("psi to bar", 100.0, "psi", "bar", 6.894757293168361),
			Entry("bar to psi", 50.0, "bar", "psi", 725.1886886510489),
			Entry("atmospheres to torr", 1.0, "atm", "torr", 760.0),
			Entry("the boiling point of water", 100.0, "°C", "°F", 212.0),
			Entry("the point where °C and °F meet", -40.0, "°F", "°C", -40.0),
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
			Entry("absolute and gauge pressure", "psi", "psig"),
			Entry("mass and force", "lb", "lbf"),
			Entry("torque and energy", "N·m", "J"),
			Entry("a ratio of voltages and a voltage", "mV/V", "mV"),
			Entry("frequency and rotational speed", "Hz", "rpm"),
		)
	})

	Describe("Differ", func() {
		DescribeTable(
			"Should compare what a number means in two units",
			func(a, b string, expected bool) {
				Expect(unit.Differ(a, b)).To(Equal(expected))
				Expect(unit.Differ(b, a)).To(Equal(expected))
			},
			Entry("one unit", "psi", "psi", false),
			Entry("two ways to write one unit", "degC", "°C", false),
			Entry("two units of one size", "KB", "KiB", false),
			Entry("two sizes", "psi", "bar", true),
			Entry("one size from two zeros", "°C", "K", true),
			Entry("one factor of two kinds", "psi", "psig", true),
			Entry(
				"a unit and text that names none",
				"V",
				"counts of the bridge",
				false,
			),
			Entry("a unit and empty text", "V", "", false),
			Entry("a pound and a pound of force", "lb", "lbf", false),
			Entry("a pound and a newton", "lb", "N", true),
			Entry("a gram and a standard gravity", "g", "g₀", false),
			Entry("a gram and a volt", "g", "V", true),
		)
	})
})
