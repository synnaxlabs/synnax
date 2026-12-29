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
			Expect(handle.From(string(made), "task")).To(Equal(expected))
		},
		Entry("with a space", "DAQ Read", handle.Handle("daq_read")),
		Entry("that is a handle", "daq_read", handle.Handle("daq_read")),
		Entry("with a stretch of symbols", "Feed A / B", handle.Handle("feed_a_b")),
		Entry("with symbols at its ends", "(Tank 1)", handle.Handle("tank_1")),
		Entry("with a number suffix", "plant_1 (1)", handle.Handle("plant_1_1")),
		Entry("that starts with a digit", "2nd stage", handle.Handle("_2nd_stage")),
		Entry("with an accent", "Kühlkreis é", handle.Handle("kuhlkreis_e")),
		Entry("with an accent as its own rune", "Ku\u0308hl", handle.Handle("kuhl")),
		Entry("with a letter that folds to two", "Maß", handle.Handle("mass")),
		Entry("with a path in it", "a.b#c", handle.Handle("a_b_c")),
		Entry("with a dash", "PT-FU-01", handle.Handle("pt_fu_01")),
		Entry("with invalid UTF-8", "a\xffb", handle.Handle("a_b")),
		Entry("in another script", "压力", handle.Handle("task")),
		Entry("with no letter", " - ", handle.Handle("task")),
		Entry("that is empty", "", handle.Handle("task")),
		Entry(
			"that is too long",
			strings.Repeat("a", 62)+" b",
			handle.Handle(strings.Repeat("a", 62)),
		),
	)
})

var _ = Describe("Numbered", func() {
	It("Should put the number after the handle", func() {
		Expect(handle.Numbered("daq_read", 2)).To(Equal(handle.Handle("daq_read_2")))
	})

	It("Should cut a handle that leaves no room for the number", func() {
		long := handle.Handle(strings.Repeat("a", 60) + "_bc")
		numbered := handle.Numbered(long, 10)
		Expect(numbered).To(Equal(handle.Handle(strings.Repeat("a", 60) + "_10")))
		Expect(numbered).To(beValid())
	})
})
