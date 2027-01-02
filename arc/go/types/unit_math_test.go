// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	"fmt"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/unit"
)

// read returns the unit of the text of a channel.
func read(text string) *types.Unit {
	GinkgoHelper()
	u := types.ReadUnit(text)
	Expect(u).ToNot(BeNil(), text)
	return u
}

// listed returns the symbols of the units of kind in the shared list.
func listed(kind unit.Kind) []string {
	return lo.FilterMap(unit.Units(), func(u unit.Unit, _ int) (string, bool) {
		return u.Symbol, u.Kind == kind
	})
}

var _ = Describe("Unit math", func() {
	resultOf := func(op string, a, b *types.Unit) *types.Unit {
		u, _ := types.OperatorUnit(op, a, b)
		return u
	}
	product := func(a, b string) *types.Unit {
		GinkgoHelper()
		return resultOf("*", read(a), read(b))
	}
	quotient := func(a, b string) *types.Unit {
		GinkgoHelper()
		return resultOf("/", read(a), read(b))
	}
	power := func(base string, exponent float64) *types.Unit {
		GinkgoHelper()
		return types.PowerUnit(read(base), exponent)
	}
	// expectSame checks that a number means the same in a and b.
	expectSame := func(a, b *types.Unit) {
		GinkgoHelper()
		Expect(types.UnitsIncompatible(a, b)).
			To(BeFalse(), "%s does not convert to %s", a.Name, b.Name)
		Expect(a.Scale/b.Scale).To(BeNumerically("~", 1, 1e-12), a.Name)
	}

	Describe("Shared list", func() {
		It("Should know the dimensions of each kind", func() {
			plain := set.New(unit.KindStrain, unit.KindBridgeRatio, unit.KindRatio)
			for _, u := range unit.Units() {
				found := read(u.Symbol)
				Expect(found.Dimensions.IsZero()).
					To(Equal(plain.Contains(u.Kind)), u.Symbol)
				Expect(types.UnitKind(found)).To(Equal(u.Kind), u.Symbol)
			}
		})

		It("Should convert two units when the rest of Synnax does", func() {
			// A unit of Arc has no offset, so these two convert to nothing.
			offset := set.New("°C", "°F")
			wrong := make([]string, 0)
			for _, from := range unit.Units() {
				for _, to := range unit.Units() {
					if offset.Contains(from.Symbol) || offset.Contains(to.Symbol) {
						continue
					}
					a, b := read(from.Symbol), read(to.Symbol)
					conversion, converts := unit.NewConversion(from, to)
					if types.UnitsIncompatible(a, b) == converts {
						wrong = append(wrong, fmt.Sprintf(
							"%s converts to %s in only one of them",
							from.Symbol, to.Symbol,
						))
						continue
					}
					if !converts {
						continue
					}
					want := conversion.Series(telem.NewSeriesV(0.0, 7.0)).
						Unmarshal[float64]()
					got := 7 * types.UnitFactor(a, b)
					if want[0] != 0 || math.Abs(got/want[1]-1) > 1e-14 {
						wrong = append(wrong, fmt.Sprintf(
							"0 and 7 %s are 0 and %g %s, and %v elsewhere",
							from.Symbol, got, to.Symbol, want,
						))
					}
				}
			}
			Expect(wrong).To(BeEmpty())
		})

		It("Should read the name of each product and quotient back", func() {
			partners := lo.UniqBy(unit.Units(), func(u unit.Unit) unit.Kind {
				return u.Kind
			})
			for _, a := range unit.Units() {
				for _, b := range partners {
					for _, u := range []*types.Unit{
						product(a.Symbol, b.Symbol),
						quotient(a.Symbol, b.Symbol),
						quotient(b.Symbol, a.Symbol),
					} {
						if u == nil {
							continue
						}
						back := read(u.Name)
						Expect(back.Name).To(Equal(u.Name))
						Expect(back.Scale).
							To(BeNumerically("~", u.Scale, 1e-12*u.Scale), u.Name)
						Expect(types.UnitsAssignable(u, back)).To(BeTrue(), u.Name)
					}
				}
			}
		})
	})

	DescribeTable("Name and size of a result",
		func(u func() *types.Unit, name, size string) {
			result := u()
			Expect(result).ToNot(BeNil())
			Expect(result.Name).To(Equal(name))
			expectSame(result, read(size))
		},
		Entry("the names in order",
			func() *types.Unit { return product("psi", "s") }, "psi·s", "s·psi"),
		Entry(
			"like factors",
			func() *types.Unit { return product("psi·s", "psi") },
			"psi²·s",
			"psi·psi·s",
		),
		Entry("one factor below",
			func() *types.Unit { return quotient("psi", "s") }, "psi/s", "psi/s"),
		Entry("two factors below",
			func() *types.Unit { return quotient("g/s", "cm·s") },
			"g/(s²·cm)", "g/(cm·s^2)"),
		Entry("factors that cancel",
			func() *types.Unit { return quotient("psi·L/min", "L/min") }, "psi", "psi"),
		Entry("no unit above", func() *types.Unit {
			return resultOf("/", nil, read("s"))
		}, "1/s", "Hz"),
		Entry("a listed unit",
			func() *types.Unit { return quotient("lbf", "in²") }, "psi", "psi"),
		Entry("a listed unit with a name of its own",
			func() *types.Unit { return quotient("gal", "min") },
			"gpm", "gpm"),
		Entry("the listed unit of that size",
			func() *types.Unit { return product("V", "A") }, "W", "W"),
		Entry("the listed unit of that size, from four factors",
			func() *types.Unit { return product("kg/s", "m/s") }, "N", "N"),
		Entry("the listed pressure of that size",
			func() *types.Unit { return quotient("N", "m²") }, "Pa", "Pa"),
		Entry("a size that no listed unit has",
			func() *types.Unit { return product("psi", "cm²") }, "psi·cm²", "cm²·psi"),
		Entry("a force times a length, as the list has it",
			func() *types.Unit { return product("lbf", "ft") }, "ft·lb", "ft·lb"),
		Entry("a force times a length, which has two kinds",
			func() *types.Unit { return product("m", "N") }, "m·N", "J"),
		Entry("a length times a mass is not ft·lb",
			func() *types.Unit { return product("ft", "lb") }, "lb·ft", "lb*ft"),
		Entry("a length times a mass is not in·oz",
			func() *types.Unit { return product("in", "oz") }, "oz·in", "oz*in"),
		Entry(
			"a ratio of two units, times itself",
			func() *types.Unit { return product("mV/V", "mV/V") },
			"(mV/V)²",
			"(mV/V)^2",
		),
		Entry("one over a ratio of two units", func() *types.Unit {
			return resultOf("/", nil, read("mV/V"))
		}, "1/(mV/V)", "V/mV"),
		Entry("a ratio of two units, times the one below",
			func() *types.Unit { return product("mV/V", "V") }, "(mV/V)·V", "mV"),
		Entry("a ratio of two units that a person names",
			func() *types.Unit { return quotient("(g/kg)·s", "s") }, "g/kg", "g/kg"),
		Entry("a listed ratio with the size of 1",
			func() *types.Unit { return quotient("(V/V)·s", "s") }, "V/V", "V/V"),
		Entry("a ratio of two volumes",
			func() *types.Unit { return quotient("(mL/m³)·s", "s") }, "mL/m³", "mL/m³"),
		Entry("two units that math makes a ratio of, times a third",
			func() *types.Unit { return quotient("mV·s", "V") }, "s", "s"),
		Entry("a modulus times a strain",
			func() *types.Unit { return product("GPa", "µε") }, "GPa·µε", "kPa"),
		Entry("a speed times a turn",
			func() *types.Unit { return product("rad/s", "m") }, "m/s", "m/s"),
		Entry("a torque times an angular speed",
			func() *types.Unit { return product("N·m", "rad/s") }, "W", "W"),
		Entry("a percent of a pressure, which has the size of a kPa",
			func() *types.Unit { return product("%", "bar") }, "%·bar", "kPa"),
		Entry("a percent times a ratio with the size of 1",
			func() *types.Unit { return quotient("%·m", "cm") }, "%", "%"),
		Entry("an angle times a voltage, which has the size of a V",
			func() *types.Unit { return product("rad", "V") }, "rad·V", "rad·V"),
		Entry("an angle times a ratio",
			func() *types.Unit { return quotient("°·V", "V") }, "°", "°"),
		Entry("an angle times a ratio of two torques",
			func() *types.Unit { return quotient("°·N·m", "N·m") }, "°", "°"),
		Entry("a length over a length per turn",
			func() *types.Unit { return quotient("mm", "mm/rev") }, "rev", "rev"),
		Entry("a torque over a torque per degree",
			func() *types.Unit { return quotient("N·m", "N·m/°") }, "°", "°"),
		Entry("a current over a smaller current per percent",
			func() *types.Unit { return quotient("A", "mA/%") }, "%", "%"),
		Entry("a pressure per percent that has the size of a bar",
			func() *types.Unit { return quotient("kPa", "%") }, "kPa/%", "kPa/%"),
		Entry("a difference in °C",
			func() *types.Unit { return quotient("°C", "s") }, "°C/s", "K/s"),
		Entry("a gauge pressure",
			func() *types.Unit { return product("psig", "in²") }, "lbf", "lbf"),
		Entry("a whole power",
			func() *types.Unit { return power("psi", 2) }, "psi²", "psi·psi"),
		Entry("a large power",
			func() *types.Unit { return power("m", 4) }, "m^4", "m²·m²"),
		Entry("a negative power",
			func() *types.Unit { return power("s", -1) }, "1/s", "1/s"),
		Entry("a fraction of a whole power",
			func() *types.Unit { return power("psi²", 0.5) }, "psi", "psi"),
		Entry("a root of two units that is a speed",
			func() *types.Unit {
				return types.PowerUnit(quotient("Pa", "kg/m³"), 0.5)
			},
			"m/s", "m/s"),
		Entry("the most powers that a dimension holds",
			func() *types.Unit { return power("m", 127) }, "m^127", "m^127"),
	)

	DescribeTable("OperandUnit",
		func(op, a, b string, expected *types.Unit) {
			Expect(types.OperandUnit(op, read(a), read(b))).To(Equal(expected))
		},
		Entry("the smaller of two that convert", "/", "bar", "psi", read("psi")),
		Entry("none for two that do not convert", "*", "V", "A", nil),
		Entry("none for a value over one per ratio", "/", "mA", "mA/%", nil),
		Entry("none for a torque over one per degree", "/", "N·m", "N·m/°", nil),
		Entry("one for two per ratio", "/", "mA/%", "A/%", read("mA/%")),
		Entry("none for a value per ratio over a value", "/", "mA/%", "mA", nil),
		Entry("none for a percent of a value over a value", "/", "%·V", "V", nil),
		Entry("none for an angle times a value over a value", "/", "°·V", "V", nil),
		Entry("none for a ratio times a value, times a value",
			"*", "(V/mV)·V", "V", nil),
		Entry("one for a power over a torque times an angular speed",
			"/", "kW", "N·m·rpm", read("N·m·rpm")),
		Entry("one for a speed over a radius times an angular speed",
			"/", "m/s", "rpm·m", read("rpm·m")),
		Entry("one for a sum", "+", "mA", "mA/%", read("mA")),
		Entry("the left of two temperatures that compare", ">", "°C", "K", read("°C")),
		Entry("none for a sum of two temperatures", "+", "°C", "K", nil),
		Entry("none for a remainder of two temperatures", "%", "°C", "K", nil),
	)

	DescribeTable("Result with no size",
		func(u func() *types.Unit, name string) {
			Expect(u()).To(Equal(&types.Unit{Name: name}))
		},
		Entry("a fraction of a dimension",
			func() *types.Unit { return power("psi", 0.5) }, "psi^0.5"),
		Entry("more powers than a dimension holds",
			func() *types.Unit { return power("m", 128) }, "m^128"),
		Entry("a size above the largest number",
			func() *types.Unit { return power("GHz", 35) }, "GHz^35"),
		Entry("the text of a person",
			func() *types.Unit { return product("widgets", "psi") }, "widgets·psi"),
		Entry("the text of a person below",
			func() *types.Unit { return quotient("psi", "widgets (left)") },
			"psi/widgets (left)"),
		Entry("the text of a person with a quotient",
			func() *types.Unit { return product("% (v/v)", "s") }, "% (v/v)·s"),
		Entry("text that can mean two units",
			func() *types.Unit { return product("W/m·K", "s") }, "W/m·K·s"),
		Entry("a name that means two sizes",
			func() *types.Unit { return quotient("MB", "s") }, "MB/s"),
	)

	It("Should give the unit back from a fraction of a dimension", func() {
		expectSame(types.PowerUnit(power("psi", 0.5), 2), read("psi"))
		expectSame(quotient("widgets·psi", "widgets"), read("psi"))
	})

	DescribeTable(
		"Result with no unit",
		func(u func() *types.Unit) { Expect(u()).To(BeNil()) },
		Entry("a ratio of one unit",
			func() *types.Unit { return quotient("psi", "psi") }),
		Entry("a ratio of two units that convert",
			func() *types.Unit { return quotient("h", "min") }),
		Entry("a ratio of two units per turn",
			func() *types.Unit { return quotient("V/rev", "mV/°") }),
		Entry("units that cancel to 1",
			func() *types.Unit { return product("Hz", "s") }),
		Entry("names that differ and cancel to 1",
			func() *types.Unit { return quotient("psi·in²", "lbf") }),
		Entry("the power 0", func() *types.Unit { return power("psi", 0) }),
		Entry(
			"a power of a number",
			func() *types.Unit { return types.PowerUnit(nil, 2) },
		),
	)

	DescribeTable("Units that cancel",
		func(op string, a, b *types.Unit, name string, size float64) {
			u, from := types.OperatorUnit(op, a, b)
			Expect(u).To(BeNil())
			Expect(from).To(HaveField("Name", name))
			Expect(types.UnitFactor(from, types.PlainNumber())).
				To(BeNumerically("~", size, 1e-12*size))
		},
		Entry("a rate times a time", "*", read("Hz"), read("ms"), "Hz·ms", 0.001),
		Entry("a time times a rate", "*", read("min"), read("kHz"), "min·kHz", 6e4),
		Entry("one over a voltage, times another",
			"*", read("1/mV"), read("V"), "V/mV", 1000.0),
		Entry("units that cancel to a listed ratio",
			"*", read("1/V"), read("mV"), "mV/V", 0.001),
		Entry("a speed times a time, over a turn",
			"/", read("rpm·s"), read("rev"), "rpm·s/rev", 1.0/60),
		Entry("an energy over another one, and two times", "*", read("psi·L·s"),
			read("1/(J·ms)"), "psi·L·s/(J·ms)", 6894.757293168361),
	)

	DescribeTable("Units of one kind above and below the line",
		func(op string, a, b *types.Unit, name, from string, size float64) {
			u, whole := types.OperatorUnit(op, a, b)
			Expect(u).To(HaveField("Name", name))
			Expect(whole).To(HaveField("Name", from))
			Expect(types.UnitFactor(whole, types.PlainNumber())).
				To(BeNumerically("~", size, 1e-12*size))
		},
		Entry("two times", "/", read("psi·s"), read("ms"), "psi", "psi·s/ms", 1000.0),
		Entry("a flow times a time",
			"*", read("L/min"), read("s"), "L", "L·s/min", 1.0/60),
		Entry("a time times a flow",
			"*", read("s"), read("L/min"), "L", "s·L/min", 1.0/60),
		Entry("a rate and a time",
			"*", read("psi·Hz"), read("ms"), "psi", "psi·Hz·ms", 0.001),
		Entry("more above the line", "/", read("psi·m²"), read("mm"),
			"psi·m", "psi·m²/mm", 1000.0),
		Entry("more below the line", "/", read("psi·m"), read("mm²"),
			"psi/mm", "psi·m/mm²", 1000.0),
		Entry("a volume and the cube of a length",
			"*", read("kg/m³"), read("L"), "kg", "kg·L/m³", 0.001),
		Entry("a volume and more than the cube of a length",
			"/", read("psi·m^5"), read("L"), "psi·m²", "psi·m^5/L", 1000.0),
		Entry("a percent of it", "/", read("%·s"), read("ms"), "%", "%·s/ms", 1000.0),
		Entry("a ratio that a channel names",
			"/", read("(mV/V)·s"), read("ms"), "mV/V", "(mV/V)·s/ms", 1000.0),
		Entry("a gauge pressure",
			"/", read("psig·s"), read("ms"), "psig", "psig·s/ms", 1000.0),
		Entry("a difference in °C",
			"/", read("°C·s"), read("ms"), "°C", "°C·s/ms", 1000.0),
		Entry("the text of a person",
			"/", read("widgets·s"), read("ms"), "widgets", "widgets·s/ms", 1000.0),
		Entry("half a power",
			"/", read("psi^0.5·s"), read("ms"), "psi^0.5", "psi^0.5·s/ms", 1000.0),
	)

	DescribeTable("Should keep the number of",
		func(op string, a, b *types.Unit, name string) {
			u, from := types.OperatorUnit(op, a, b)
			Expect(u).To(HaveField("Name", name))
			Expect(from).To(BeNil())
		},
		Entry("units of one kind and one size", "*", read("psi·Hz"), read("s"), "psi"),
		Entry("units of one kind above the line",
			"*", read("m·psi"), read("mm"), "m·psi·mm"),
		Entry("units of one kind below the line",
			"/", read("m/s"), read("ms"), "m/(s·ms)"),
		Entry("a volume and the square of a length",
			"/", read("L"), read("m²·h"), "L/(m²·h)"),
		Entry("a pressure and a gauge pressure",
			"/", read("psig·s"), read("kPa"), "psig·s/kPa"),
		Entry("two texts of a person",
			"/", read("widgets"), read("parts"), "widgets/parts"),
	)

	DescribeTable("UnitPer",
		func(u, per, name string, scale float64) {
			rate := types.UnitPer(read(u), read(per))
			Expect(rate).To(HaveField("Name", name))
			Expect(rate.Scale).To(BeNumerically("~", scale, 1e-12*scale))
		},
		Entry("a pressure", "psi", "s", "psi/s", 6894.757293168361),
		Entry("a listed result", "J", "s", "W", 1.0),
		Entry("a speed", "m/s", "s", "m/s²", 1.0),
		Entry("a time that does not convert", "ms", "s", "ms/s", 0.001),
		Entry("a rate that does not convert", "kHz", "s", "kHz/s", 1000.0),
		Entry("a difference of a temperature", "°C", "s", "°C/s", 1.0),
		Entry("a ratio", "%", "s", "%/s", 0.01),
		Entry("the text of a person", "widgets", "s", "widgets/s", 0.0),
	)

	It("Should give no unit per a unit when nothing has one or both are equal", func() {
		Expect(types.UnitPer(nil, read("s"))).To(BeNil())
		Expect(types.UnitPer(read("s"), read("s"))).To(BeNil())
		Expect(types.UnitPer(read("psi"), nil)).To(Equal(read("psi")))
	})

	It("Should convert nothing when units cancel to 1", func() {
		_, from := types.OperatorUnit("*", read("Hz"), read("s"))
		Expect(from).To(BeNil())
	})

	DescribeTable("Text of a channel",
		func(text, name, size string) {
			u := read(text)
			Expect(u.Name).To(Equal(name))
			expectSame(u, read(size))
		},
		Entry("an alias", "degR", "°R", "°R"),
		Entry("a name as Arc source has it", "kg/m/s^3", "kg/(m·s³)", "Pa/s"),
		Entry("space around it", " psi * s ", "psi·s", "psi·s"),
		Entry("an alias of a quotient below", "psi/lpm", "psi·min/L", "psi*min/L"),
		Entry("a ratio over a unit", "mV/V/psi", "(mV/V)/psi", "mV/(V·psi)"),
		Entry("a ratio over a unit, with a power",
			"mL/(s·m³)", "(mL/m³)/s", "mL/m³/s"),
		Entry("two units above the line", "mV*s/V", "ms", "ms"),
	)

	DescribeTable("Text of a channel that Arc gives no size",
		func(text string) {
			Expect(types.ReadUnit(text)).To(Equal(&types.Unit{Name: text}))
		},
		Entry("a name of a person", "widgets"),
		Entry("a power that is no number", "m^x"),
		Entry("text with no parentheses below the line", "W/m·K"),
		Entry("text with a unit after the parentheses below the line", "W/(m·K)·s"),
		Entry("a unit in parentheses", "(psi)"),
		Entry("a name that means two sizes", "ton"),
		Entry("a name that means two sizes in a product", "MB/s"),
	)

	It("Should drop the space around text that names no unit", func() {
		Expect(types.ReadUnit(" widgets ")).To(Equal(&types.Unit{Name: "widgets"}))
	})

	It("Should read no unit from text that names a plain number", func() {
		for _, text := range []string{"", " ", "1", "m/m"} {
			Expect(types.ReadUnit(text)).To(BeNil(), text)
		}
	})

	Describe("Torque", func() {
		DescribeTable("Should give its force when a length divides it",
			func(torque, length, force string) {
				Expect(listed(unit.KindTorque)).To(ContainElement(torque))
				expectSame(quotient(torque, length), read(force))
			},
			Entry("N·m", "N·m", "m", "N"),
			Entry("kN·m", "kN·m", "m", "kN"),
			Entry("ft·lb", "ft·lb", "ft", "lbf"),
			Entry("in·lb", "in·lb", "in", "lbf"),
			Entry("in·oz", "in·oz", "in", "ozf"),
		)

		It("Should give a power with each angular speed", func() {
			for _, torque := range listed(unit.KindTorque) {
				for _, speed := range listed(unit.KindRotationalSpeed) {
					result := product(torque, speed)
					Expect(types.UnitsIncompatible(result, read("W"))).
						To(BeFalse(), result.Name)
					Expect(result.Scale).To(BeNumerically(
						"~", read(torque).Scale*read(speed).Scale, 1e-12*result.Scale,
					), result.Name)
				}
			}
		})

		It("Should convert to no energy", func() {
			for _, torque := range listed(unit.KindTorque) {
				for _, energy := range listed(unit.KindEnergy) {
					Expect(types.UnitsIncompatible(read(torque), read(energy))).
						To(BeTrue(), "%s to %s", torque, energy)
					Expect(types.UnitsIncompatible(read(energy), read(torque))).
						To(BeTrue(), "%s to %s", energy, torque)
				}
			}
		})

		It("Should take a power over each angular speed", func() {
			for _, speed := range listed(unit.KindRotationalSpeed) {
				Expect(types.UnitsIncompatible(quotient("W", speed), read("N·m"))).
					To(BeFalse(), speed)
			}
		})

		It("Should take a product, as an energy does", func() {
			for _, name := range append(
				listed(unit.KindTorque), listed(unit.KindEnergy)...,
			) {
				Expect(types.UnitsIncompatible(product("N", "m"), read(name))).
					To(BeFalse(), name)
				Expect(types.UnitsIncompatible(read(name), product("lbf", "ft"))).
					To(BeFalse(), name)
			}
		})

		It("Should differ from a product of the same name only in its kind", func() {
			result, torque := product("N", "m"), read("N·m")
			Expect(result.Name).To(Equal(torque.Name))
			Expect(types.UnitKind(result)).To(BeEmpty())
			Expect(types.UnitKind(torque)).To(Equal(unit.KindTorque))
			Expect(types.UnitsAssignable(result, torque)).To(BeTrue())
			Expect(types.UnitsConvertible(result, torque)).To(BeFalse())
		})

		It("Should give its kind to a sum with a product of one size", func() {
			result, torque := product("N", "m"), read("N·m")
			Expect(types.CommonUnit(result, torque)).To(BeIdenticalTo(torque))
			Expect(types.CommonUnit(torque, result)).To(BeIdenticalTo(torque))
		})
	})

	It("Should tell a rate from an angular speed", func() {
		Expect(types.UnitsIncompatible(read("Hz"), read("rpm"))).To(BeTrue())
		Expect(types.UnitsIncompatible(read("1/s"), read("rpm"))).To(BeTrue())
		Expect(
			types.UnitsIncompatible(quotient("rev", "min"), read("rpm")),
		).To(BeFalse())
	})

	It("Should tell a unit per turn from the unit", func() {
		Expect(types.UnitsIncompatible(read("mm/rev"), read("mm"))).To(BeTrue())
		Expect(types.UnitsIncompatible(quotient("V", "rad"), read("V"))).To(BeTrue())
		Expect(types.UnitsIncompatible(read("mm/rev"), read("in/°"))).To(BeFalse())
	})

	Describe("NamedUnit", func() {
		It("Should keep the name as written", func() {
			Expect(MustBeOK(types.NamedUnit("meter")).Name).To(Equal("meter"))
		})

		It("Should keep the symbol of a unit with no size", func() {
			Expect(MustBeOK(types.NamedUnit("degC"))).To(Equal(read("°C")))
		})

		It("Should find each name that only Arc has", func() {
			rate := resultOf("/", MustBeOK(types.NamedUnit("MB")), read("s"))
			Expect(rate.Name).To(Equal("MB/s"))
			expectSame(resultOf("*", rate, read("s")), read("MiB"))
		})

		DescribeTable("Should find a composed unit",
			func(name, shown, same string) {
				u := MustBeOK(types.NamedUnit(name))
				Expect(u.Name).To(Equal(shown))
				expectSame(u, read(same))
			},
			Entry("a listed quotient", "km/h", "km/h", "km/h"),
			Entry("a quotient that is not listed", "psi/s", "psi/s", "psi/s"),
			Entry("a unit with a name of its own", "V*A", "V·A", "W"),
			Entry("powers", "kg/m/s^2", "kg/(m·s²)", "Pa"),
			Entry("a difference in °C", "degC/min", "°C/min", "K/min"),
			Entry("a name that only Arc has", "KB/s", "KB/s", "KiB/s"),
			Entry("a flow over the two units of another flow",
				"gpm/L/min", "gpm/(L·min)", "gpm/(L·min)"),
		)

		DescribeTable("Should find no unit",
			func(name string) {
				_, ok := types.NamedUnit(name)
				Expect(ok).To(BeFalse())
			},
			Entry("another name", "zzz"),
			Entry("a power past the limit", "m^200"),
		)
	})

	DescribeTable("SourceUnit",
		func(text, name string) {
			Expect(types.SourceUnit(read(text))).
				To(HaveField("Name", name))
		},
		Entry("a name that source has", "psi", "psi"),
		Entry("a sign", "µm", "um"),
		Entry("a percent", "%", "pct"),
		Entry("a unit with no size", "°C", "degC"),
		Entry("a name that only Arc gives a size", "ton", "ton"),
		Entry("a quotient", "km/h", "km/h"),
		Entry("a listed power", "m/s²", "m/s^2"),
		Entry("a product", "psi·s", "psi*s"),
		Entry("powers and signs", "µm·Ω²/(°C·s³)", "um*ohm^2/degC/s^3"),
		Entry("a ratio", "µm/m", "um/m"),
		Entry("a ratio over a unit", "mV/(V·psi)", "mV/V/psi"),
	)

	It("Should have a source name for each listed unit", func() {
		for _, u := range unit.Units() {
			source := types.SourceUnit(read(u.Symbol))
			Expect(source).ToNot(BeNil(), u.Symbol)
			named := MustBeOK(types.NamedUnit(source.Name))
			Expect(named.Dimensions).To(Equal(source.Dimensions), u.Symbol)
			Expect(named.Scale).
				To(BeNumerically("~", source.Scale, 1e-12*source.Scale), u.Symbol)
		}
	})

	DescribeTable("Should have no source name",
		func(text string) { Expect(types.SourceUnit(read(text))).To(BeNil()) },
		Entry("for one over a unit", "1/psi"),
		Entry("for a fraction", "psi^0.5"),
		Entry("for the text of a person", "widgets"),
		Entry("for a product with the text of a person", "widgets·s"),
		Entry("for a ratio times a unit, which mV*s/V does not keep", "(mV/V)·s"),
		Entry("for a power of a ratio", "(mV/V)²"),
	)

	It("Should have a name after a number for a unit of one name only", func() {
		Expect(types.LiteralUnit(read("µm"))).To(HaveField("Name", "um"))
		Expect(types.LiteralUnit(read("m/s"))).To(BeNil())
	})
})
