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

var _ = Describe("DeclareBodyVariables", func() {
	DescribeTable("Should declare a variable for a top-level stage or sequence",
		func(old, want string) {
			Expect(v4.DeclareBodyVariables(old)).To(Equal(want))
			MustSucceed(parser.Parse(want))
		},
		Entry(
			"a sequence and the flow that starts it",
			"sequence main {\n    stage press {\n        1 -> out\n    }\n}\ntrig => main",
			"main := sequence {\n    stage press {\n        1 -> out\n    }\n}\n"+
				"trig => main",
		),
		Entry("a stage and the flow that starts it",
			"stage hold {\n    1 -> out\n}\ntrig => hold",
			"hold := stage {\n    1 -> out\n}\ntrig => hold"),
		Entry("an exported sequence",
			"export sequence fill {\n    stage open {\n        1 -> out\n    }\n}",
			"export fill := sequence {\n    stage open {\n        1 -> out\n    }\n}"),
		Entry("a use before the declaration",
			"trig => hold\nstage hold {\n    1 -> out\n}",
			"trig => hold\nhold := stage {\n    1 -> out\n}"),
		Entry("two sequences that go to each other",
			"sequence main {\n    stage press {\n        fault => abort\n    }\n}\n"+
				"sequence abort {\n    stage safe {\n        reset => main\n    }\n}",
			"main := sequence {\n    stage press {\n        fault => abort\n    }\n}\n"+
				"abort := sequence {\n    stage safe {\n        reset => main\n    }\n}"),
		Entry("each use in a routing table",
			"stage abort {\n    0 -> out\n}\nflag -> select() -> { true: abort }",
			"abort := stage {\n    0 -> out\n}\nflag -> select() -> { true: abort }"),
		Entry("a stage with no space before its brace",
			"stage hold{\n    1 -> out\n}",
			"hold := stage{\n    1 -> out\n}"),
		Entry("a stage with a comment before its name",
			"stage /* first */ hold {\n    1 -> out\n}",
			"hold := stage /* first */ {\n    1 -> out\n}"),
		Entry("a stage with its name on the next line",
			"stage\nhold {\n    1 -> out\n}",
			"hold := stage {\n    1 -> out\n}"),
	)

	DescribeTable(
		"Should leave the text as it is",
		func(src string) {
			Expect(v4.DeclareBodyVariables(src)).To(Equal(src))
		},
		Entry("a stage with parentheses and its call",
			"stage hold() {\n    1 -> out\n}\ntrig => hold()"),
		Entry("a stage with parameters and its call",
			"stage hold(limit f64) {\n    1 -> out\n}\ntrig => hold(1.0)"),
		Entry("a variable that declares its stage",
			"hold := stage {\n    1 -> out\n}\ntrig => hold"),
		Entry("a stage in a sequence and the go to it",
			"sequence main() {\n    stage a {\n        trig => b\n    }\n"+
				"    stage b {\n        1 -> out\n    }\n}"),
		Entry("a sequence in a sequence",
			"sequence main() {\n    sequence inner {\n        stage a {\n"+
				"            1 -> out\n        }\n    }\n}"),
		Entry("an anonymous stage", "trig => inline stage { 1 -> out }"),
		Entry("a named stage after an arrow", "trig => stage hold { 1 -> out }"),
		Entry("a named stage in a variable", "h := stage hold { 1 -> out }"),
		Entry("a stage of an imported module", "import lib\n\ntrig => lib.fill"),
		Entry("a routing key with the name of a keyword",
			"flag -> select() -> { true: hold }"),
		Entry("the words in a string", `"sequence main {" -> log`),
		Entry("the words in a comment", "// sequence main {\n1 -> out"),
		Entry("empty text", ""),
	)

	It("Should change nothing on a second run", func() {
		once := v4.DeclareBodyVariables(
			"sequence main {\n    stage press {\n        1 -> out\n    }\n}\ntrig => main",
		)
		Expect(v4.DeclareBodyVariables(once)).To(Equal(once))
	})

	It("Should rewrite text that does not parse", func() {
		Expect(v4.DeclareBodyVariables("stage hold {\n    1 ->\n}\ntrig => hold")).
			To(Equal("hold := stage {\n    1 ->\n}\ntrig => hold"))
	})

	It("Should keep a name with a dash whole when the config allows it", func() {
		cfg := parser.Config{AllowDashedNames: true}
		Expect(v4.DeclareBodyVariables(
			"stage vent-hold {\n    1 -> vent-cmd\n}\ntrig => vent-hold", cfg,
		)).To(Equal("vent-hold := stage {\n    1 -> vent-cmd\n}\ntrig => vent-hold"))
	})

	It("Should keep text with characters of more than one byte", func() {
		Expect(v4.DeclareBodyVariables(
			"// café\nstage hold {\n    1 -> out\n}\n// café\ntrig => hold",
		)).To(Equal("// café\nhold := stage {\n    1 -> out\n}\n// café\ntrig => hold"))
	})
})
