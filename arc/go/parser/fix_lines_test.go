// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package parser_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("FixLines", func() {
	free := parser.Config{FreeLines: true}

	DescribeTable("Should keep the items of a text with free lines",
		func(source, want string) {
			fixed := MustBeOK(parser.FixLines(source, free))
			Expect(fixed).To(Equal(want))
			again := MustBeOK(parser.FixLines(fixed))
			Expect(again).To(Equal(fixed))
		},
		Entry("a text that needs no change", "a -> b\nc -> d\n", "a -> b\nc -> d\n"),
		Entry("a '-' under a call", "stage s {\n    f()\n    - 1 -> a\n}",
			"stage s {\n    (f() -\n    1) -> a\n}"),
		Entry("steps with commas on one line",
			"sequence s { 1 -> a, wait(2s), 0 -> a }",
			"sequence s {\n    1 -> a\n    wait(2s)\n    0 -> a\n}"),
		Entry("a step after a comma that starts with '-'",
			"stage s { f(), - 1 -> a }", "stage s {\n    f()\n    - 1 -> a\n}"),
		Entry("a flow on several lines", "a\n    -> f()\n    -> b", "a -> f() -> b"),
		Entry("a comment in a flow", "a // first\n    -> b", "// first\na -> b"),
		Entry("a comment between two steps on one line",
			"stage s { a -> b /* one */ c -> d }",
			"stage s {\n    a -> b /* one */\n    c -> d\n}"),
		Entry("a comment on each side of a comma",
			"stage s { a -> b /* one */, /* two */ c -> d }",
			"stage s {\n    a -> b /* one */ /* two */\n    c -> d\n}"),
		Entry("a comment next to each brace",
			"stage s { /* one */ a -> b, c -> d /* two */ }",
			"stage s {\n    /* one */ a -> b\n    c -> d /* two */\n}"),
		Entry("a value on several lines", "x := a\n    + b", "x := (a +\n    b)"),
		Entry("a value after a line that ends with an operator",
			"x := a +\n    b", "x := (a +\n    b)"),
		Entry("a value under its ':='", "x :=\n    a", "x := (\n    a)"),
		Entry("a '.' at the start of a line", "x := a\n    .b", "x := a.b"),
		Entry("a '.' at the end of a line", "x := a.\n    b", "x := a.b"),
		Entry(
			"a call that a '.' splits",
			"func f() {\n    math\n        .sqrt(x)\n}",
			"func f() {\n    math.sqrt(x)\n}",
		),
		Entry("a value on several lines with a '.' at the start of one",
			"x := a\n    .b\n    + c", "x := (a.b +\n    c)"),
		Entry("an operator at the start of a line in parentheses",
			"x := (a\n    - b)", "x := (a -\n    b)"),
		Entry("a brace on its own line",
			"stage s\n{\n    a -> b\n}", "stage s {\n    a -> b\n}"),
		Entry("an else on its own line",
			"func f() {\n    if x {\n    }\n    else {\n    }\n}",
			"func f() {\n    if x {\n    } else {\n    }\n}"),
		Entry("the entries of an import",
			"import (\n    math\n    time\n)", "import (\n    math\n    time\n)"),
	)

	It("Should keep a lone value of a function", func() {
		const source = "func f(x f64) {\n    x * 2\n    y := 1 z := 2\n}"
		fixed := MustBeOK(parser.FixLines(source, free))
		Expect(fixed).
			To(Equal("func f(x f64) {\n    x * 2\n    y := 1\n    z := 2\n}"))
	})

	It("Should leave a text that does not parse", func() {
		const source = "a -> -> b, c"
		fixed, ok := parser.FixLines(source, free)
		Expect(ok).To(BeFalse())
		Expect(fixed).To(Equal(source))
	})

	DescribeTable("Should fix the lines of a body",
		func(body, want string) {
			fixed := MustBeOK(parser.FixBodyLines(body, free))
			Expect(fixed).To(Equal(want))
		},
		Entry("two statements", "x := 1 return x", "x := 1\nreturn x"),
		Entry("a return after an if on the same line",
			"if x > 50 { return 1.0 } return 0.0",
			"if x > 50 { return 1.0 }\nreturn 0.0"),
		Entry("a value on several lines", "return a\n    + b", "return (a +\n    b)"),
		Entry("a body that needs no change", "return a // sum\n", "return a // sum\n"),
	)

	DescribeTable("Should fix the lines of a block",
		func(block, want string) {
			fixed := MustBeOK(parser.FixBlockLines(block, free))
			Expect(fixed).To(Equal(want))
		},
		Entry("on one line", "{ x := 1 return x }", "{\n    x := 1\n    return x\n}"),
		Entry("on several lines",
			"{\n    return a\n        + b\n}", "{\n    return (a +\n        b)\n}"),
		Entry("with one statement", "{ return x }", "{ return x }"),
		Entry("on one line with a value on several lines",
			"{ x := 1 y := a\n    + b }", "{\n    x := 1\n    y := (a +\n    b)\n}"),
	)

	It("Should leave a body that does not parse", func() {
		fixed, ok := parser.FixBodyLines("return (", free)
		Expect(ok).To(BeFalse())
		Expect(fixed).To(Equal("return ("))
	})
})
