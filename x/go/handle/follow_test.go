// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package handle_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/handle"
)

var _ = Describe("Followed", func() {
	DescribeTable(
		"Should give the handle that a new name gives",
		func(h, prev, next, want string) {
			Expect(handle.Followed(h, prev, next, "arc")).To(Equal(want))
		},
		Entry("a handle that the old name gives",
			"thrust_lbf", "Thrust (lbf)", "Thrust (N)", "thrust_n"),
		Entry("a handle in another case",
			"Ox_Tank", "Ox tank", "Fuel tank", "fuel_tank"),
		Entry(
			"a handle with a number",
			"ox_tank_2",
			"Ox tank",
			"Fuel tank",
			"fuel_tank",
		),
		Entry("a reserved word that is the old name",
			"Sequence", "Sequence", "Ignition", "ignition"),
		Entry("the old name with a number that an upgrade added",
			"ox__tank_2", "Ox__tank", "Fuel tank", "fuel_tank"),
		Entry("the word of a name that gives none", "arc", "+++", "Purge", "purge"),
		Entry("a record with no name", "Ox_Tank", "", "Fuel tank", "fuel_tank"),
	)

	DescribeTable("Should give none when the handle stays",
		func(h, prev, next string) {
			Expect(handle.Followed(h, prev, next, "arc")).To(BeEmpty())
		},
		Entry("a handle that a person set", "pt_01", "Ox tank", "Fuel tank"),
		Entry("the same name", "ox_tank", "Ox tank", "Ox tank"),
		Entry("a name that gives the same handle", "ox_tank", "Ox tank", "Ox Tank"),
		Entry("a name that gives the handle without its number",
			"ox_tank_2", "Ox tank", "OX TANK"),
		Entry("a name that gives none", "ox_tank", "Ox tank", "+++"),
		Entry("a stored record with no handle", "", "Ox tank", "Fuel tank"),
		Entry("the number 1, which no create gives", "ox_tank_1", "Ox tank", "Fuel"),
	)
})

var _ = Describe("ComesFrom", func() {
	DescribeTable(
		"Should report whether a handle is a made one, with or without a number",
		func(h string, want bool) {
			Expect(handle.ComesFrom(h, "ox_tank")).To(Equal(want))
		},
		Entry("the made one", "ox_tank", true),
		Entry("the made one in another case", "Ox_Tank", true),
		Entry("a number that a create adds", "ox_tank_2", true),
		Entry("the number 1", "ox_tank_1", false),
		Entry("a text after it", "ox_tank_top", false),
		Entry("another handle", "fuel_tank", false),
	)
})
