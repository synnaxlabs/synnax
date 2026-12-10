// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("AddInline", func() {
	DescribeTable("Should put inline in front of an anonymous stage or sequence",
		func(old, want string) {
			Expect(v4.AddInline(old)).To(Equal(want))
			MustSucceed(parser.Parse(want))
		},
		Entry("a stage after =>",
			"trig => stage { 1 -> out }",
			"trig => inline stage { 1 -> out }"),
		Entry("a sequence after ->",
			"trig -> sequence { 1 -> out }",
			"trig -> inline sequence { 1 -> out }"),
		Entry("a stage that is a step of a sequence",
			"sequence main {\n    stage {\n        1 -> out\n    }\n}",
			"sequence main {\n    inline stage {\n        1 -> out\n    }\n}"),
		Entry("a sequence in a stage",
			"stage main {\n    sequence {\n        1 -> out\n    }\n}",
			"stage main {\n    inline sequence {\n        1 -> out\n    }\n}"),
		Entry("a stage at the top level",
			"stage {\n    sensor -> out\n}",
			"inline stage {\n    sensor -> out\n}"),
		Entry("a stage in a routing table entry",
			"flag -> select() -> { true: stage { 1 -> out } }",
			"flag -> select() -> { true: inline stage { 1 -> out } }"),
		Entry("a stage in an anonymous sequence",
			"trig => sequence { stage { 1 -> out } }",
			"trig => inline sequence { inline stage { 1 -> out } }"),
		Entry("a stage with no space before its brace",
			"trig => stage{ 1 -> out }",
			"trig => inline stage{ 1 -> out }"),
		Entry("a stage with a comment before its brace",
			"trig => stage /* armed */ { 1 -> out }",
			"trig => inline stage /* armed */ { 1 -> out }"),
	)

	DescribeTable(
		"Should leave the text as it is",
		func(src string) {
			Expect(v4.AddInline(src)).To(Equal(src))
		},
		Entry("a named stage and a named sequence",
			"sequence main {\n    stage press {\n        1 -> out\n    }\n}"),
		Entry("a stage that has inline", "trig => inline stage { 1 -> out }"),
		Entry("a name after inline", "stage main {\n    inline watch(500)\n}"),
		Entry("the words in a string", `"stage { sequence {" -> log`),
		Entry("the words in a comment", "// trig => stage { }\n1 -> out"),
		Entry("an export with no name", "export sequence { 1 -> out }"),
		Entry(
			"a stage with parameters and no name",
			"trig => stage(x f32) { 1 -> out }",
		),
		Entry("empty text", ""),
	)

	It("Should change nothing on a second run", func() {
		once := v4.AddInline(
			"trig => sequence { stage { 1 -> out } }\nstage { 2 -> out }",
		)
		Expect(v4.AddInline(once)).To(Equal(once))
	})

	It("Should rewrite text that does not parse", func() {
		Expect(v4.AddInline("trig => stage { 1 -> ")).
			To(Equal("trig => inline stage { 1 -> "))
	})

	It("Should keep a name with a dash whole when the config allows it", func() {
		cfg := parser.Config{AllowDashedNames: true}
		Expect(v4.AddInline("tank-pt > 1 => stage { 1 -> vent-cmd }", cfg)).
			To(Equal("tank-pt > 1 => inline stage { 1 -> vent-cmd }"))
	})

	It("Should keep text with characters of more than one byte", func() {
		Expect(v4.AddInline(`"°C ✓" -> log` + "\ntrig => stage { 1 -> out }")).
			To(Equal(`"°C ✓" -> log` + "\ntrig => inline stage { 1 -> out }"))
	})
})
