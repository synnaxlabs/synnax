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

var _ = Describe("AddBodyParens", func() {
	DescribeTable("Should put parentheses after a top-level stage or sequence",
		func(old, want string) {
			Expect(v4.AddBodyParens(old)).To(Equal(want))
			MustSucceed(parser.Parse(want))
		},
		Entry(
			"a sequence and the flow that starts it",
			"sequence main {\n    stage press {\n        1 -> out\n    }\n}\ntrig => main",
			"sequence main() {\n    stage press {\n        1 -> out\n    }\n}\n"+
				"trig => main()",
		),
		Entry("a stage and the flow that starts it",
			"stage hold {\n    1 -> out\n}\ntrig => hold",
			"stage hold() {\n    1 -> out\n}\ntrig => hold()"),
		Entry("an exported sequence",
			"export sequence fill {\n    stage open {\n        1 -> out\n    }\n}",
			"export sequence fill() {\n    stage open {\n        1 -> out\n    }\n}"),
		Entry("a use before the declaration",
			"trig => hold\nstage hold {\n    1 -> out\n}",
			"trig => hold()\nstage hold() {\n    1 -> out\n}"),
		Entry("a use in a stage of a sequence",
			"stage abort {\n    0 -> out\n}\nsequence main {\n    stage press {\n"+
				"        fault => abort\n    }\n}",
			"stage abort() {\n    0 -> out\n}\nsequence main() {\n    stage press {\n"+
				"        fault => abort()\n    }\n}"),
		Entry("a use in a routing table",
			"stage abort {\n    0 -> out\n}\nflag -> select() -> { true: abort }",
			"stage abort() {\n    0 -> out\n}\nflag -> select() -> { true: abort() }"),
		Entry("each use in one flow",
			"stage a {\n    1 -> out\n}\nstage b {\n    2 -> out\n}\ntrig => a => b",
			"stage a() {\n    1 -> out\n}\nstage b() {\n    2 -> out\n}\n"+
				"trig => a() => b()"),
		Entry("a use after ->",
			"stage hold {\n    1 -> out\n}\ntrig -> hold",
			"stage hold() {\n    1 -> out\n}\ntrig -> hold()"),
		Entry("a use after inline",
			"stage hold {\n    1 -> out\n}\nstage main {\n    inline hold\n}",
			"stage hold() {\n    1 -> out\n}\nstage main() {\n    inline hold()\n}"),
		Entry("a use in the declaration of a variable",
			"stage hold {\n    1 -> out\n}\nh := hold\ntrig => h",
			"stage hold() {\n    1 -> out\n}\nh := hold()\ntrig => h"),
		Entry("a use of a stage that has parentheses",
			"stage hold() {\n    1 -> out\n}\ntrig => hold",
			"stage hold() {\n    1 -> out\n}\ntrig => hold()"),
		Entry("a stage with no space before its brace",
			"stage hold{ 1 -> out }",
			"stage hold(){ 1 -> out }"),
		Entry("a stage with a comment before its brace",
			"stage hold /* armed */ { 1 -> out }",
			"stage hold() /* armed */ { 1 -> out }"),
		Entry("a use with a comment after it",
			"stage hold {\n    1 -> out\n}\ntrig => hold // start",
			"stage hold() {\n    1 -> out\n}\ntrig => hold() // start"),
	)

	DescribeTable(
		"Should leave the text as it is",
		func(src string) {
			Expect(v4.AddBodyParens(src)).To(Equal(src))
		},
		Entry("text that has the parentheses",
			"sequence main() {\n    stage press {\n        1 -> out\n    }\n}\n"+
				"trig => main()"),
		Entry("a stage in a sequence and the go to it",
			"sequence main() {\n    stage press {\n        done => vent\n    }\n"+
				"    stage vent {\n        0 -> out\n    }\n}"),
		Entry("a go to in a routing table",
			"sequence main() {\n    stage press {\n"+
				"        flag -> select() -> { true: vent }\n    }\n"+
				"    stage vent {\n        0 -> out\n    }\n}"),
		Entry("a sequence in a sequence",
			"sequence main() {\n    sequence fill {\n        stage open {\n"+
				"            1 -> out\n        }\n    }\n}"),
		Entry("a stage in a sequence with the name of a top-level stage",
			"stage vent() {\n    0 -> out\n}\nsequence main() {\n    stage press {\n"+
				"        done => vent\n    }\n    stage vent {\n        0 -> out\n    }\n}"),
		Entry("an anonymous stage", "trig => inline stage { 1 -> out }"),
		Entry("a named stage after an arrow", "trig => stage hold { 1 -> out }"),
		Entry("a stage with parameters and its call",
			"stage hold(level f32) {\n    level -> out\n}\ntrig => hold(1)"),
		Entry("a channel after an arrow", "sensor -> out"),
		Entry("a stage of an imported module", "import lib\n\ntrig => lib.fill"),
		Entry("a name after a dot",
			"stage hold() {\n    1 -> out\n}\ntrig => lib.hold"),
		Entry("a name before a dot",
			"sequence main() {\n    stage press {\n        1 -> out\n    }\n}\n"+
				"trig => main.press"),
		Entry("a routing key with the name of a stage",
			"stage hold() {\n    1 -> out\n}\nsensor -> pick() -> { hold: 1 -> out }"),
		Entry("the words in a string", `"sequence main {" -> log`),
		Entry("the words in a comment", "// sequence main {\n1 -> out"),
		Entry("empty text", ""),
	)

	It("Should change nothing on a second run", func() {
		once := v4.AddBodyParens(
			"sequence main {\n    stage press {\n        fault => abort\n    }\n}\n" +
				"stage abort {\n    0 -> out\n}\ntrig => main",
		)
		Expect(v4.AddBodyParens(once)).To(Equal(once))
	})

	It("Should rewrite text that does not parse", func() {
		Expect(v4.AddBodyParens("stage hold {\n    1 -> ")).
			To(Equal("stage hold() {\n    1 -> "))
	})

	It("Should keep a name with a dash whole when the config allows it", func() {
		cfg := parser.Config{AllowDashedNames: true}
		Expect(v4.AddBodyParens(
			"stage vent-hold {\n    1 -> vent-cmd\n}\ntank-pt > 1 => vent-hold",
			cfg,
		)).To(Equal(
			"stage vent-hold() {\n    1 -> vent-cmd\n}\ntank-pt > 1 => vent-hold()",
		))
	})

	It("Should keep text with characters of more than one byte", func() {
		Expect(v4.AddBodyParens(
			`"°C ✓" -> log` + "\nstage hold {\n    1 -> out\n}\ntrig => hold",
		)).To(Equal(
			`"°C ✓" -> log` + "\nstage hold() {\n    1 -> out\n}\ntrig => hold()",
		))
	})
})

var _ = Describe("AddImportedBodyParens", func() {
	DescribeTable(
		"Should put parentheses after a stage or sequence of an imported module",
		func(old, want string) {
			Expect(v4.AddImportedBodyParens(old)).To(Equal(want))
			MustSucceed(parser.Parse(want))
		},
		Entry("after =>",
			"import lib\n\ntrig => lib.fill",
			"import lib\n\ntrig => lib.fill()"),
		Entry("after ->",
			"import lib\n\ntrig -> lib.fill",
			"import lib\n\ntrig -> lib.fill()"),
		Entry("in a stage",
			"import lib\n\nstage main() {\n    fault => lib.abort\n}",
			"import lib\n\nstage main() {\n    fault => lib.abort()\n}"),
		Entry("a module with an alias",
			"import lib.valves as v\n\ntrig => v.open",
			"import lib.valves as v\n\ntrig => v.open()"),
		Entry("the last segment of a path",
			"import lib.valves\n\ntrig => valves.open",
			"import lib.valves\n\ntrig => valves.open()"),
		Entry("each module of an import block",
			"import (\n    lib\n    tools.valves as v\n)\n\ntrig => lib.fill\n"+
				"trig => v.open",
			"import (\n    lib\n    tools.valves as v\n)\n\ntrig => lib.fill()\n"+
				"trig => v.open()"),
		Entry(
			"each entry of a routing table",
			"import lib\n\nflag -> select() -> { true: lib.abort, false: lib.fill }",
			"import lib\n\nflag -> select() -> { true: lib.abort(), false: lib.fill() }",
		),
		Entry("each flow that ends a line",
			"import lib\n\ntrig => lib.fill\nstop => lib.vent",
			"import lib\n\ntrig => lib.fill()\nstop => lib.vent()"),
		Entry("a flow that ends a stage on one line",
			"import lib\n\nstage main() { fault => lib.abort }",
			"import lib\n\nstage main() { fault => lib.abort() }"),
		Entry("the end of a flow in a routing table",
			"import lib\n\nflag -> select() -> { true: scale() => lib.abort }",
			"import lib\n\nflag -> select() -> { true: scale() => lib.abort() }"),
	)

	DescribeTable(
		"Should leave the text as it is",
		func(src string) {
			Expect(v4.AddImportedBodyParens(src)).To(Equal(src))
		},
		Entry("a call", "import lib\n\ntrig => lib.fill()"),
		Entry("a call with arguments", "import lib\n\ntrig => lib.fill(1)"),
		Entry("a member that a flow reads", "import lib\n\nlib.limit -> out"),
		Entry("a member in a condition",
			"import lib\n\nsensor > lib.limit => inline stage { 1 -> out }"),
		Entry("a member of a member", "import lib\n\ntrig => lib.a.close"),
		Entry("a constant between two arrows", "import math\n\nx -> math.nan -> y"),
		Entry("a constant before =>", "import math\n\nx -> math.inf => b"),
		Entry("a variable of a module between two arrows",
			"import lib\n\ntrig -> lib.limit -> out"),
		Entry("a constant at the start of a routing table entry",
			"import math\n\nflag -> select() -> { true: math.nan -> y }"),
		Entry("a constant in an expression of a flow",
			"import math\n\ntrig -> math.pi * 2.0 -> out"),
		Entry("a constant in an expression that ends a flow",
			"import math\n\ntrig => math.pi * 2.0"),
		Entry("a variable of a module in an expression of a routing table entry",
			"import lib\n\nflag -> select() -> { true: lib.limit + 1 -> y }"),
		Entry("a variable of a module before an operator on the next line",
			"import lib\n\ntrig -> lib.limit\n    + 1 -> out"),
		Entry("a variable of a module before a routing table",
			"import lib\n\nlib.limit -> select() -> { true: out }\n"+
				"trig -> lib.limit -> { value: out }"),
		Entry("text that does not parse", "import lib\n\ntrig => lib.fill\nstage {"),
		Entry("the end of a slice",
			"import lib\n\nfunc tail(data series f64) series f64 {\n"+
				"    return data[1:lib.n]\n}"),
		Entry("a path that no import starts", "trig => rack.valve"),
		Entry("the full path of a module",
			"import lib.valves\n\ntrig => lib.valves"),
		Entry("the path of a module with an alias",
			"import lib.valves as v\n\ntrig => valves.open"),
		Entry("a top-level stage with the name of a member",
			"stage fill {\n    1 -> out\n}\ntrig => fill"),
		Entry("the words in a comment", "import lib\n\n// trig => lib.fill\n1 -> out"),
		Entry("empty text", ""),
	)

	It("Should change nothing on a second run", func() {
		once := v4.AddImportedBodyParens("import lib\n\ntrig => lib.fill")
		Expect(v4.AddImportedBodyParens(once)).To(Equal(once))
	})

	It("Should keep a name with a dash whole when the config allows it", func() {
		cfg := parser.Config{AllowDashedNames: true}
		Expect(v4.AddImportedBodyParens(
			"import lib\n\ntank-pt > 1 => lib.vent-hold",
			cfg,
		)).To(Equal("import lib\n\ntank-pt > 1 => lib.vent-hold()"))
	})
})
