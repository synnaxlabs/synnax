// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package handle_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/validate"
)

// beValid matches a handle that the schema accepts.
func beValid() OmegaMatcher {
	return MatchRegexp("^[a-z_][a-z0-9_]{0,62}$")
}

var _ = Describe("From", func() {
	DescribeTable("Should make a handle from a name",
		func(name string, expected handle.Handle) {
			made := handle.From(name, "task")
			Expect(made).To(Equal(expected))
			Expect(made).To(beValid())
			Expect(handle.Check(made)).To(Succeed())
			Expect(handle.From(made, "task")).To(Equal(expected))
		},
		Entry("with a space", "DAQ Read", handle.Handle("daq_read")),
		Entry("that is a handle", "daq_read", handle.Handle("daq_read")),
		Entry("with a stretch of symbols", "Feed A / B", handle.Handle("feed_a_b")),
		Entry("with symbols at its ends", "(Tank 1)", handle.Handle("tank_1")),
		Entry("with a number suffix", "plant_1 (1)", handle.Handle("plant_1_1")),
		Entry("that starts with a digit", "2nd stage", handle.Handle("_2nd_stage")),
		Entry("with an accent", "Café é", handle.Handle("cafe_e")),
		Entry("with an accent as its own rune", "Cafe\u0301", handle.Handle("cafe")),
		Entry("with a letter that folds to two", "Maß", handle.Handle("mass")),
		Entry("with a symbol that holds capitals", "№ 5", handle.Handle("no_5")),
		Entry("that is a device name of Windows", "COM1", handle.Handle("_com1")),
		Entry("that is the file of a folder", "Folder", handle.Handle("_folder")),
		Entry("that starts with a device name", "Con 2", handle.Handle("con_2")),
		Entry("that is a keyword of Python", "Class", handle.Handle("_class")),
		Entry("that is a keyword of Arc", "Stage", handle.Handle("_stage")),
		Entry("with a path in it", "a.b#c", handle.Handle("a_b_c")),
		Entry("with a dash", "PT-FU-01", handle.Handle("pt_fu_01")),
		Entry("with invalid UTF-8", "a\xffb", handle.Handle("a_b")),
		Entry("in another script", "压力", handle.Handle("task")),
		Entry("with no letter", " - ", handle.Handle("task")),
		Entry("that is empty", "", handle.Handle("task")),
		Entry(
			"that is too long",
			strings.Repeat("a", 62)+" b",
			strings.Repeat("a", 62),
		),
	)
})

var _ = Describe("Check", func() {
	DescribeTable("Should refuse a word that cannot name a file",
		func(h handle.Handle) {
			Expect(handle.Check(h)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("%q is a reserved word", h)),
			))
		},
		Entry("the file of a folder", handle.Handle("folder")),
		Entry("a device name of Windows", handle.Handle("con")),
		Entry("a numbered device name of Windows", handle.Handle("lpt9")),
		Entry("a device name of Windows in capitals", handle.Handle("COM1")),
		Entry("a keyword of Python", handle.Handle("lambda")),
		Entry("a keyword of Python with a capital", handle.Handle("None")),
		Entry("a keyword of Arc", handle.Handle("sequence")),
	)

	DescribeTable("Should accept any other handle",
		func(h handle.Handle) { Expect(handle.Check(h)).To(Succeed()) },
		Entry("a word", handle.Handle("daq_read")),
		Entry("a word with capitals", handle.Handle("Ox_Tank_PT")),
		Entry("a keyword in another case", handle.Handle("If")),
		Entry("a reserved word with an underscore", handle.Handle("_con")),
		Entry("no handle", handle.Handle("")),
	)
})

var _ = Describe("Numbered", func() {
	It("Should put the number after the handle", func() {
		Expect(handle.Numbered("daq_read", 2)).To(Equal(handle.Handle("daq_read_2")))
	})

	It("Should cut a handle that leaves no room for the number", func() {
		long := strings.Repeat("a", 60) + "_bc"
		numbered := handle.Numbered(long, 10)
		Expect(numbered).To(Equal(strings.Repeat("a", 60) + "_10"))
		Expect(numbered).To(beValid())
	})

	It("Should keep the length of a longer handle, which a person typed", func() {
		Expect(handle.Numbered(strings.Repeat("A", 100), 2)).
			To(Equal(strings.Repeat("A", 98) + "_2"))
	})
})

var _ = Describe("Fits", func() {
	DescribeTable("a name that can be a handle as it is",
		func(name string) { Expect(handle.Fits(name)).To(BeTrue()) },
		Entry("lower case", "ox_tank_pt"),
		Entry("capitals", "Ox_Tank_PT"),
		Entry("an underscore first", "_pt_1"),
		Entry("128 characters", strings.Repeat("a", 128)),
	)

	DescribeTable("a name that cannot",
		func(name string) { Expect(handle.Fits(name)).To(BeFalse()) },
		Entry("an empty one", ""),
		Entry("a digit first", "1_pt"),
		Entry("a dash", "ox-tank"),
		Entry("a space", "ox tank"),
		Entry("a letter with an accent", "é"),
		Entry("129 characters", strings.Repeat("a", 129)),
	)
})

var _ = Describe("WithSuffix", func() {
	It("Should put the suffix after the handle and keep its case", func() {
		Expect(handle.WithSuffix("Ox_time", "extra")).To(Equal("Ox_time_extra"))
	})

	It("Should cut the handle where the result is too long", func() {
		Expect(handle.WithSuffix(strings.Repeat("a", 63), "extra")).
			To(Equal(strings.Repeat("a", 57) + "_extra"))
	})
})

var _ = Describe("Fold", func() {
	It("Should make two handles that differ only in case equal", func() {
		Expect(handle.Fold("Ox_Tank_PT")).To(Equal(handle.Fold("ox_tank_pt")))
	})

	It("Should keep two other handles apart", func() {
		Expect(handle.Fold("ox_tank_pt")).ToNot(Equal(handle.Fold("ox_tank_tc")))
	})
})

var _ = Describe("CheckChange", func() {
	DescribeTable("Should accept a change",
		func(prev, next handle.Handle) {
			Expect(handle.CheckChange(prev, next)).To(Succeed())
		},
		Entry("to another handle", handle.Handle("daq"), handle.Handle("daq_2")),
		Entry("from no handle", handle.Handle(""), handle.Handle("daq")),
		Entry("that keeps a reserved word", handle.Handle("con"), handle.Handle("con")),
		Entry("that keeps no handle", handle.Handle(""), handle.Handle("")),
	)

	DescribeTable("Should refuse a change",
		func(next handle.Handle, message string) {
			Expect(handle.CheckChange("daq", next)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("to no handle", handle.Handle(""), "it cannot be empty"),
		Entry("to a reserved word", handle.Handle("Con"), `"Con" is a reserved word`),
	)
})
