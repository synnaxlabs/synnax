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
				MatchError(ContainSubstring("%s is a reserved word", h)),
			))
		},
		Entry("the file of a folder", handle.Handle("folder")),
		Entry("a device name of Windows", handle.Handle("con")),
		Entry("a numbered device name of Windows", handle.Handle("lpt9")),
	)

	DescribeTable("Should accept any other handle",
		func(h handle.Handle) { Expect(handle.Check(h)).To(Succeed()) },
		Entry("a word", handle.Handle("daq_read")),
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
})

var _ = Describe("FromCased", func() {
	DescribeTable("Should make a handle that keeps capitals",
		func(name string, expected handle.Handle) {
			made := handle.FromCased(name, "arc")
			Expect(made).To(Equal(expected))
			Expect(handle.FitsCased(made)).To(BeTrue())
			Expect(handle.Check(made)).To(Succeed())
			Expect(handle.FromCased(made, "arc")).To(Equal(expected))
		},
		Entry("with a space", "DAQ Read", handle.Handle("DAQ_Read")),
		Entry("that is a handle", "DAQ__Read_", handle.Handle("DAQ__Read_")),
		Entry("that starts with a digit", "2nd stage", handle.Handle("_2nd_stage")),
		Entry("with an accent", "Café É", handle.Handle("Cafe_E")),
		Entry("that is a device name of Windows", "Com1", handle.Handle("_Com1")),
		Entry("that is the file of a folder", "Folder", handle.Handle("_Folder")),
		Entry("in another script", "压力", handle.Handle("arc")),
		Entry("that is empty", "", handle.Handle("arc")),
		Entry(
			"that is too long",
			strings.Repeat("A", 127)+" b",
			strings.Repeat("A", 127),
		),
	)
})

var _ = Describe("FitsCased", func() {
	DescribeTable("Should report whether a name can be a handle",
		func(name string, fits bool) {
			Expect(handle.FitsCased(name)).To(Equal(fits))
		},
		Entry("with capitals", "DAQ_Read2", true),
		Entry("of the most bytes", strings.Repeat("A", 128), true),
		Entry("that is too long", strings.Repeat("A", 129), false),
		Entry("with a space", "DAQ Read", false),
		Entry("that starts with a digit", "2nd", false),
		Entry("that is empty", "", false),
	)
})

var _ = Describe("FromDashed", func() {
	DescribeTable("Should make a handle that keeps capitals and dashes",
		func(name string, expected handle.Handle) {
			made := handle.FromDashed(name, "channel")
			Expect(made).To(Equal(expected))
			Expect(handle.FitsDashed(made)).To(BeTrue())
			Expect(handle.FromDashed(made, "channel")).To(Equal(expected))
		},
		Entry("that is a handle", "PT-FU-01", handle.Handle("PT-FU-01")),
		Entry("with underscores at its ends", "__a__", handle.Handle("__a__")),
		Entry("with a space after a dash", "PT-FU 01", handle.Handle("PT-FU_01")),
		Entry("with a dash between spaces", "Tank - Top", handle.Handle("Tank_Top")),
		Entry("with a stretch of dashes", "a--b c", handle.Handle("a-b_c")),
		Entry("with symbols at its ends", "-Tank (psi)-", handle.Handle("Tank_psi")),
		Entry("that starts with a digit", "1-PT", handle.Handle("_1-PT")),
		Entry("with an accent", "Débit", handle.Handle("Debit")),
		Entry("that names no file", "COM1", handle.Handle("COM1")),
		Entry("in another script", "压力", handle.Handle("channel")),
		Entry(
			"that is too long",
			strings.Repeat("a", 127)+"-b",
			strings.Repeat("a", 127),
		),
	)
})

var _ = Describe("FitsDashed", func() {
	DescribeTable("Should report whether a name can be a handle",
		func(name string, expected bool) {
			Expect(handle.FitsDashed(name)).To(Equal(expected))
		},
		Entry("with a dash and capitals", "PT-FU-01", true),
		Entry("that starts with an underscore", "_1", true),
		Entry("that starts with a dash", "-a", false),
		Entry("that starts with a digit", "1a", false),
		Entry("with a dot", "a.b", false),
		Entry("that is empty", "", false),
		Entry("of the longest length", strings.Repeat("a", 128), true),
		Entry("that is too long", strings.Repeat("a", 129), false),
	)
})

var _ = Describe("CheckDashed", func() {
	DescribeTable("Should accept a handle",
		func(h handle.Handle) { Expect(handle.CheckDashed(h)).To(Succeed()) },
		Entry("with a dash and capitals", "PT-FU-01"),
		Entry("of the longest length", strings.Repeat("a", 128)),
	)
	DescribeTable("Should refuse a handle",
		func(h handle.Handle, text string) {
			Expect(handle.CheckDashed(h)).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(text)),
			))
		},
		Entry("that is empty", "", "required"),
		Entry("that is too long", strings.Repeat("a", 129), "at most 128 characters"),
		Entry("with a dot", "a.b", `"a.b" must hold only letters`),
		Entry("that starts with a digit", "1a", `"1a" must hold only letters`),
		Entry("that starts with a dash", "-a", `"-a" must hold only letters`),
	)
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
		Entry("to a reserved word", handle.Handle("Con"), "Con is a reserved word"),
	)
})

var _ = Describe("NumberedCased", func() {
	It("Should put the number after the handle", func() {
		Expect(handle.NumberedCased("DAQ_Read", 2)).
			To(Equal(handle.Handle("DAQ_Read_2")))
	})

	It("Should cut a handle that leaves no room for the number", func() {
		Expect(handle.NumberedCased(strings.Repeat("A", 125)+"_bc", 10)).
			To(Equal(strings.Repeat("A", 125) + "_10"))
	})
})
