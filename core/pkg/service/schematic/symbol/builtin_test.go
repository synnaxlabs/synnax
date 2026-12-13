// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	. "github.com/synnaxlabs/x/testutil"
)

func builtin(name string) symbol.Builtin {
	GinkgoHelper()
	return MustBeOk(lo.Find(symbol.Builtins(), func(b symbol.Builtin) bool {
		return b.Name == name
	}))
}

type shipped struct {
	enumeration          enumeration.Key
	deactivate, activate string
}

func enumerationOf(st symbol.State) *enumeration.Key {
	GinkgoHelper()
	enum, ok := st.Variant.(symbol.EnumerationState)
	Expect(ok).To(BeTrue())
	return enum.Enumeration
}

func commandNames(b symbol.Builtin) []string {
	return lo.Map(b.Commands, func(c symbol.Command, _ int) string { return c.Name })
}

var _ = Describe("Builtins", func() {
	everyBuiltin := lo.Map(symbol.Builtins(), func(b symbol.Builtin, _ int) TableEntry {
		return Entry(b.Name, b)
	})

	It("Should name each built-in once", func() {
		names := lo.Map(symbol.Builtins(), func(b symbol.Builtin, _ int) string {
			return b.Name
		})
		Expect(names).To(HaveLen(163))
		Expect(lo.Uniq(names)).To(HaveLen(len(names)))
	})

	DescribeTable("Should ship each valve of a body and an actuator as a valve",
		func(name string) {
			b := builtin(name)
			Expect(b.States).To(HaveLen(1))
			Expect(commandNames(b)).To(Equal([]string{"Close", "Open"}))
		},
		Entry("a body alone", "globe_valve"),
		Entry("a solenoid on a gate kept its name", "solenoid_valve"),
		Entry("a pneumatic globe", "globe_valve_pneumatic"),
		Entry("a cryogenic three way ball", "three_way_ball_valve_cryogenic"),
		Entry("a hand wheel on an angle", "angled_valve_manual"),
	)

	DescribeTable("Should ship the controllers as static symbols", func(name string) {
		b := builtin(name)
		Expect(b.States).To(BeEmpty())
		Expect(b.Commands).To(BeEmpty())
	},
		Entry("back pressure regulator", "back_pressure_regulator"),
		Entry("mass flow controller", "mass_flow_controller"),
	)

	DescribeTable("Should ship the line parts as static symbols", func(name string) {
		b := builtin(name)
		Expect(b.States).To(BeEmpty())
		Expect(b.Commands).To(BeEmpty())
	},
		Entry("flange", "flange"),
		Entry("blind flange", "blind_flange"),
		Entry("union", "union"),
		Entry("spectacle blind", "spectacle_blind"),
		Entry("shut spectacle blind", "spectacle_blind_closed"),
		Entry("bellows", "bellows"),
		Entry("sight glass", "sight_glass"),
		Entry("quick connect", "quick_connect"),
		Entry("instrument tap", "instrument_tap"),
		Entry("thermowell", "thermowell"),
		Entry("drain", "drain"),
		Entry("spray nozzle", "spray_nozzle"),
		Entry("bell nozzle", "bell_nozzle"),
		Entry("olet tee", "olet_tee"),
		Entry("block tee", "block_tee"),
	)

	DescribeTable(
		"Should keep every rule of the symbol model",
		func(ctx SpecContext, b symbol.Builtin) {
			tx := DeferClose(db.OpenTx())
			sym := symbol.Symbol{Name: b.Name, Data: symbol.Spec{
				Drawing:  svg(`<svg/>`),
				Scale:    1,
				States:   b.States,
				Commands: b.Commands,
			}}
			Expect(svc.NewWriter(tx).Create(ctx, &sym)).To(Succeed())
		},
		everyBuiltin,
	)

	DescribeTable(
		"Should give each state a built-in enumeration",
		func(b symbol.Builtin) {
			keys := lo.Map(
				enumeration.Builtins(),
				func(e enumeration.Enumeration, _ int) enumeration.Key { return e.Key },
			)
			for _, st := range b.States {
				enum := enumerationOf(st)
				Expect(enum).ToNot(BeNil())
				Expect(keys).To(ContainElement(*enum))
			}
		},
		everyBuiltin,
	)

	DescribeTable(
		"Should name the commands of each family",
		func(name string, want shipped) {
			b := builtin(name)
			Expect(b.States).To(HaveLen(1))
			Expect(enumerationOf(b.States[0])).To(HaveValue(Equal(want.enumeration)))
			Expect(commandNames(b)).To(Equal([]string{want.deactivate, want.activate}))
			for i, c := range b.Commands {
				Expect(c.State).To(HaveValue(Equal("active")))
				Expect(c.Value.Variant).
					To(Equal(symbol.FixedCommandValue{Value: float64(i)}))
			}
		},
		Entry("valve", "valve", shipped{enumeration.ValveKey, "Close", "Open"}),
		Entry(
			"local valve",
			"manual_valve",
			shipped{enumeration.ValveKey, "Close", "Open"},
		),
		Entry(
			"normally open valve",
			"normally_open_solenoid_valve",
			shipped{enumeration.NormallyOpenValveKey, "Open", "Close"},
		),
		Entry(
			"pump",
			"turbo_compressor",
			shipped{enumeration.PumpKey, "Stop", "Start"},
		),
		Entry(
			"agitator",
			"rotary_mixer",
			shipped{enumeration.PumpKey, "Stop", "Start"},
		),
		Entry(
			"switch",
			"thruster",
			shipped{enumeration.SwitchKey, "Turn off", "Turn on"},
		),
	)

	It("Should give a static picture no state or command", func() {
		b := builtin("t_junction")
		Expect(b.States).To(BeEmpty())
		Expect(b.Commands).To(BeEmpty())
	})

	It("Should give the light a state and no command", func() {
		b := builtin("light")
		Expect(b.States).To(HaveLen(1))
		Expect(enumerationOf(b.States[0])).To(HaveValue(Equal(enumeration.LightKey)))
		Expect(b.Commands).To(BeEmpty())
	})
})
