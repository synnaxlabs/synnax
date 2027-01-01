// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package formatter_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/parser"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Formatter", func() {
	DescribeTable(
		"Declaration hoisting",
		func(input, expected string) {
			Expect(formatter.HoistDeclarations(input, nil)).To(Equal(expected))
		},
		Entry(
			"keeps leading declarations where they are",
			"sequence main() {\n    a := 1\n    b $= 2\n    stage s {\n        true => next\n    }\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1\n    b $= 2\n    stage s {\n        true => next\n    }\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"moves one declaration above the first stage",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1\n    stage s {\n        true => next\n    }\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"keeps the order of declarations interlaced with steps",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1\n    stage t {\n        true => next\n    }\n    b := 2\n    stage u {\n        wait(1s)\n    }\n    c $= 3\n}",
			"sequence main() {\n    a := 1\n    b := 2\n    c $= 3\n    stage s {\n        true => next\n    }\n    stage t {\n        true => next\n    }\n    stage u {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"places late declarations after the leading ones",
			"sequence main() {\n    a := 1\n    stage s {\n        true => next\n    }\n    stage t {\n        true => next\n    }\n    b := 2\n    c := 3\n    stage u {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1\n    b := 2\n    c := 3\n    stage s {\n        true => next\n    }\n    stage t {\n        true => next\n    }\n    stage u {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"treats an assignment as a step",
			"sequence main() {\n    a := 1\n    a = 2\n    b := 3\n    stage s {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1\n    b := 3\n    a = 2\n    stage s {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"moves a declaration above a flow in a stage",
			"stage main() {\n    wait(1s) -> done\n    x := 1\n    x -> out\n    y := 2\n}",
			"stage main() {\n    x := 1\n    y := 2\n    wait(1s) -> done\n    x -> out\n}",
		),
		Entry(
			"hoists inside a nested sequence without leaving it",
			"sequence main() {\n    sequence inner {\n        stage s {\n            true => next\n        }\n        a := 1\n        stage t {\n            wait(1s)\n        }\n    }\n    stage u {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    sequence inner {\n        a := 1\n        stage s {\n            true => next\n        }\n        stage t {\n            wait(1s)\n        }\n    }\n    stage u {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"hoists an outer declaration past a nested sequence that also hoists",
			"sequence main() {\n    sequence inner {\n        stage s {\n            true => next\n        }\n        a := 1\n        stage t {\n            wait(1s)\n        }\n    }\n    b := 2\n    stage u {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    b := 2\n    sequence inner {\n        a := 1\n        stage s {\n            true => next\n        }\n        stage t {\n            wait(1s)\n        }\n    }\n    stage u {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"hoists in a stage nested in a sequence and in the sequence itself",
			"sequence main() {\n    stage s {\n        wait(1s) -> done\n        x := 1\n    }\n    a := 1\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1\n    stage s {\n        x := 1\n        wait(1s) -> done\n    }\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"keeps a variable of a body in a stage and hoists inside its body",
			"stage main() {\n    a -> b\n    x := stage {\n        c -> d\n        y := 1\n    }\n    z := 2\n}",
			"stage main() {\n    z := 2\n    a -> b\n    x := stage {\n        y := 1\n        c -> d\n    }\n}",
		),
		Entry(
			"moves a trailing comment with its declaration",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1 // start\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1 // start\n    stage s {\n        true => next\n    }\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"moves a leading comment with its declaration",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    // start time\n    a := 1\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    // start time\n    a := 1\n    stage s {\n        true => next\n    }\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"moves a trailing block comment over two lines with its declaration",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1 /* start\n       time */\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1 /* start\n       time */\n    stage s {\n        true => next\n    }\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"moves a trailing block comment over three lines with its declaration",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1 /* start\n       of the\n       time */\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1 /* start\n       of the\n       time */\n    stage s {\n        true => next\n    }\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"moves a trailing block comment over four lines with its declaration",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1 /* start\n       of the\n       first\n       stage */\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1 /* start\n       of the\n       first\n       stage */\n    stage s {\n        true => next\n    }\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"moves a multi-line declaration with its trailing block comment",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := (1 +\n        2) /* sum\n       of both */\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := (1 +\n        2) /* sum\n       of both */\n    stage s {\n        true => next\n    }\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"moves a leading block comment with its declaration",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    /* start\n       time */\n    a := 1\n}",
			"sequence main() {\n    /* start\n       time */\n    a := 1\n    stage s {\n        true => next\n    }\n}",
		),
		Entry(
			"places declarations above the first step's leading comment",
			"sequence main() {\n    // first\n    stage s {\n        true => next\n    }\n    a := 1\n}",
			"sequence main() {\n    a := 1\n    // first\n    stage s {\n        true => next\n    }\n}",
		),
		Entry(
			"leaves a comment above a blank line in place",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    // section\n\n    a := 1\n}",
			"sequence main() {\n    a := 1\n    stage s {\n        true => next\n    }\n    // section\n}",
		),
		Entry(
			"drops the blank line above a moved declaration",
			"sequence main() {\n    stage s {\n        true => next\n    }\n\n    a := 1\n}",
			"sequence main() {\n    a := 1\n    stage s {\n        true => next\n    }\n}",
		),
		Entry(
			"keeps the blank line between two stages when it is above the declaration",
			"sequence main() {\n    stage s {\n        true => next\n    }\n\n    a := 1\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1\n    stage s {\n        true => next\n    }\n\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"keeps one blank line between two stages when it is on both sides",
			"sequence main() {\n    stage s {\n        true => next\n    }\n\n    a := 1\n\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1\n    stage s {\n        true => next\n    }\n\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"keeps one blank line between two stages around consecutive declarations",
			"sequence main() {\n    stage s {\n        true => next\n    }\n\n    a := 1\n\n    b := 2\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1\n    b := 2\n    stage s {\n        true => next\n    }\n\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"keeps the blank line between two stages when it is inside the declarations",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1\n\n    b := 2\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1\n    b := 2\n    stage s {\n        true => next\n    }\n\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"keeps a section comment apart from the next stage",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    // section\n\n    a := 1\n    stage t {\n        wait(1s)\n    }\n}",
			"sequence main() {\n    a := 1\n    stage s {\n        true => next\n    }\n    // section\n\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"leaves the previous step's trailing comment in place",
			"stage main() {\n    wait(1s) -> done // first\n    x := 1\n}",
			"stage main() {\n    x := 1\n    wait(1s) -> done // first\n}",
		),
		Entry(
			"leaves the previous step's trailing block comment in place",
			"stage main() {\n    wait(1s) -> done /* first\n       step */\n    x := 1\n}",
			"stage main() {\n    x := 1\n    wait(1s) -> done /* first\n       step */\n}",
		),
		Entry(
			"leaves a declaration on the line a block comment ends alone",
			"stage main() {\n    wait(1s) -> done /* first\n       step */ x := 1\n}",
			"stage main() {\n    wait(1s) -> done /* first\n       step */ x := 1\n}",
		),
		Entry(
			"leaves top-level declarations alone",
			"stage main() {\n    wait(1s)\n}\ntrue => main()\na := 1",
			"stage main() {\n    wait(1s)\n}\ntrue => main()\na := 1",
		),
		Entry(
			"leaves content that does not parse alone",
			"sequence main() {\n    stage s {\n    a := 1",
			"sequence main() {\n    stage s {\n    a := 1",
		),
		Entry(
			"leaves a body written on one line alone",
			"sequence main() { 1 -> out, x := 1, y := 2 }",
			"sequence main() { 1 -> out, x := 1, y := 2 }",
		),
		Entry(
			"leaves a declaration that shares a line with a brace alone",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1 }",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1 }",
		),
		Entry(
			"moves a declaration with a multi-line string as a block",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := `one\ntwo` // note\n}",
			"sequence main() {\n    a := `one\ntwo` // note\n    stage s {\n        true => next\n    }\n}",
		),
		Entry(
			"leaves a multi-line string that ends on the closing brace's line alone",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := `one\ntwo` }",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := `one\ntwo` }",
		),
		Entry(
			"hoists below a parameter list on several lines",
			"sequence main(\n    x f32,\n) {\n    stage s {\n        true => next\n    }\n    a := 1\n}",
			"sequence main(\n    x f32,\n) {\n    a := 1\n    stage s {\n        true => next\n    }\n}",
		),
		Entry(
			"leaves a step that shares a line with the end of a parameter list alone",
			"sequence main(\n    x f32,\n) { stage s {\n        true => next\n    }\n    a := 1\n}",
			"sequence main(\n    x f32,\n) { stage s {\n        true => next\n    }\n    a := 1\n}",
		),
	)

	const (
		fill = "sequence fill() {\n    stage open {\n        wait(1s)\n    }\n}\n"
		head = "sequence main() {\n    stage s {\n        true => next\n    }\n"
	)

	DescribeTable(
		"Declaration hoisting in a sequence with a variable that is a step",
		func(input, expected string) {
			Expect(formatter.HoistDeclarations(input, nil)).To(Equal(expected))
		},
		Entry(
			"keeps a variable that calls a sequence of the document at its line",
			fill+head+"    f := fill()\n    stage t {\n        wait(1s)\n    }\n}",
			fill+head+"    f := fill()\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"keeps a variable that declares its stage at its line",
			head+"    v := stage {\n        wait(1s)\n    }\n}",
			head+"    v := stage {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"moves a declaration above a variable that is the first step",
			fill+"sequence main() {\n    f := fill()\n    a := 1\n}",
			fill+"sequence main() {\n    a := 1\n    f := fill()\n}",
		),
		Entry(
			"moves a declaration that calls a function of the document",
			"func one() f64 {\n    return 1.0\n}\n"+head+"    a := one()\n}",
			"func one() f64 {\n    return 1.0\n}\nsequence main() {\n    a := one()\n"+
				"    stage s {\n        true => next\n    }\n}",
		),
		Entry(
			"moves a declaration with a type that calls a qualified name",
			head+"    t i64 := time.now()\n}",
			"sequence main() {\n    t i64 := time.now()\n    stage s {\n"+
				"        true => next\n    }\n}",
		),
		Entry(
			"stops at a variable of a sequence that calls a qualified name",
			head+"    a := 1\n    t := time.now()\n    b := 2\n}",
			"sequence main() {\n    a := 1\n    stage s {\n        true => next\n"+
				"    }\n    t := time.now()\n    b := 2\n}",
		),
		Entry(
			"moves a variable of a stage that calls a qualified name",
			"stage main() {\n    wait(1s) -> done\n    t := time.now()\n}",
			"stage main() {\n    t := time.now()\n    wait(1s) -> done\n}",
		),
	)

	It("hoists a body written on one line after expanding it", func() {
		Expect(
			formatter.Format("sequence main() { 1 -> out, x := 1, y := 2 }"),
		).To(Equal(
			"sequence main() {\n    x := 1\n    y := 2\n    1 -> out\n}\n",
		))
	})

	DescribeTable(
		"DeclarationHoists",
		func(input string, expected []formatter.LineMove) {
			Expect(formatter.DeclarationHoists(input, nil)).To(Equal(expected))
		},
		Entry(
			"one move per late declaration, anchored at the first step",
			"sequence main() {\n    a := 1\n    stage s {\n        true => next\n    }\n    b := 2\n    stage t {\n        wait(1s)\n    }\n    c $= 3\n}",
			[]formatter.LineMove{
				{Start: 5, End: 6, Anchor: 2},
				{Start: 9, End: 10, Anchor: 2},
			},
		),
		Entry(
			"a multi-line declaration moves as a block",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := (1 +\n        2)\n    stage t {\n        wait(1s)\n    }\n}",
			[]formatter.LineMove{{Start: 4, End: 6, Anchor: 1}},
		),
		Entry(
			"a declaration's leading comment moves with it",
			"sequence main() {\n    // first\n    stage s {\n        true => next\n    }\n    // start\n    a := 1\n}",
			[]formatter.LineMove{{Start: 5, End: 7, Anchor: 1}},
		),
		Entry(
			"a declaration's trailing block comment moves with it",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1 /* start\n       of the\n       time */\n}",
			[]formatter.LineMove{{Start: 4, End: 7, Anchor: 1}},
		),
		Entry(
			"the blank lines above a declaration go when no step follows it",
			"sequence main() {\n    stage s {\n        true => next\n    }\n\n    a := 1\n\n\n    b := 2\n}",
			[]formatter.LineMove{
				{Blank: 1, Start: 5, End: 6, Anchor: 1},
				{Blank: 2, Start: 8, End: 9, Anchor: 1},
			},
		),
		Entry(
			"the blank line above a declaration stays when a step follows it",
			"sequence main() {\n    stage s {\n        true => next\n    }\n\n    a := 1\n    stage t {\n        wait(1s)\n    }\n}",
			[]formatter.LineMove{{Start: 5, End: 6, Anchor: 1}},
		),
		Entry(
			"the first blank line inside the declarations stays when a step follows them",
			"sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1\n\n    b := 2\n\n    c := 3\n    stage t {\n        wait(1s)\n    }\n}",
			[]formatter.LineMove{
				{Start: 4, End: 5, Anchor: 1},
				{Start: 6, End: 7, Anchor: 1},
				{Blank: 1, Start: 8, End: 9, Anchor: 1},
			},
		),
		Entry(
			"no late declaration",
			"sequence main() {\n    a := 1\n    stage s {\n        wait(1s)\n    }\n}",
			nil,
		),
		Entry(
			"a body on one line",
			"sequence main() { 1 -> out, x := 1, y := 2 }",
			nil,
		),
		Entry("unparsable content", "sequence main() {\n    a := 1", nil),
	)

	DescribeTable(
		"DeclarationHoists with the names of a module",
		func(input string, expected []formatter.LineMove) {
			imported := func(n parser.Name) bool { return n.String() == "m.fill" }
			Expect(formatter.DeclarationHoists(input, imported)).To(Equal(expected))
		},
		Entry(
			"a variable that calls a sequence of the module stays",
			"sequence main() {\n    stage s {\n        true => next\n    }\n"+
				"    f := m.fill()\n}",
			nil,
		),
		Entry(
			"a variable that calls a function of a module moves",
			"sequence main() {\n    stage s {\n        true => next\n    }\n"+
				"    t := time.now()\n    f := m.fill()\n    b := 2\n}",
			[]formatter.LineMove{
				{Start: 4, End: 5, Anchor: 1},
				{Start: 6, End: 7, Anchor: 1},
			},
		),
		Entry(
			"a variable that calls a sequence of the module is the first step",
			"sequence main() {\n    f := m.fill()\n    a := 1\n}",
			[]formatter.LineMove{{Start: 2, End: 3, Anchor: 1}},
		),
	)

	DescribeTable(
		"SplitBodyLines",
		func(input, split, hoisted string) {
			cfg := parser.Config{FreeLines: true}
			Expect(formatter.SplitBodyLines(input, nil, cfg)).To(Equal(split))
			Expect(formatter.HoistDeclarations(split, nil)).To(Equal(hoisted))
		},
		Entry(
			"splits an item from the opening brace of a body with a late declaration",
			"stage hold() { 1 -> out\n    limit := 5\n}",
			"stage hold() {\n1 -> out\n    limit := 5\n}",
			"stage hold() {\n    limit := 5\n1 -> out\n}",
		),
		Entry(
			"splits the closing brace from a late declaration",
			"stage hold() {\n    1 -> out\n    limit := 5 }",
			"stage hold() {\n    1 -> out\n    limit := 5\n    }",
			"stage hold() {\n    limit := 5\n    1 -> out\n    }",
		),
		Entry(
			"splits a body on one line and drops the commas between its items",
			"sequence main() { 1 -> out, x := 1, y := 2 }",
			"sequence main() {\n1 -> out\nx := 1\ny := 2\n}",
			"sequence main() {\nx := 1\ny := 2\n1 -> out\n}",
		),
		Entry(
			"leaves a body with no late declaration alone",
			"stage hold() { limit := 5\n    1 -> out }",
			"stage hold() { limit := 5\n    1 -> out }",
			"stage hold() { limit := 5\n    1 -> out }",
		),
		Entry(
			"leaves content that does not parse alone",
			"stage hold() { 1 -> out\n    limit := 5",
			"stage hold() { 1 -> out\n    limit := 5",
			"stage hold() { 1 -> out\n    limit := 5",
		),
	)

	It("hoists once and then holds", func() {
		input := "sequence main() {\n    stage s {\n        true => next\n    }\n    a := 1\n    stage t {\n        true => next\n    }\n    b := 2\n    stage u {\n        wait(1s)\n    }\n}"
		once := formatter.HoistDeclarations(input, nil)
		Expect(formatter.HoistDeclarations(once, nil)).To(Equal(once))
	})

	It("hoists as part of Format", func() {
		input := "sequence main() {\nstage s {\ntrue => next\n}\na:=1\nstage t {\nwait(1s)\n}\n}\n"
		Expect(formatter.Format(input)).To(Equal(
			"sequence main() {\n    a := 1\n    stage s {\n        true => next\n    }\n    stage t {\n        wait(1s)\n    }\n}\n",
		))
	})

	DescribeTable(
		"Binary Operators",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("should add spaces around :=", "x:=42", "x := 42\n"),
		Entry("should add spaces around $=", "count$=0", "count $= 0\n"),
		Entry(
			"should add spaces around arithmetic operators",
			"x:=a+b*c-d/e%f",
			"x := a + b * c - d / e % f\n",
		),
		Entry("should add spaces around comparison operators", "x==y", "x == y\n"),
		Entry(
			"should add spaces around logical operators",
			"x and y or z",
			"x and y or z\n",
		),
		Entry("should add spaces around flow operators", "a->b=>c", "a -> b => c\n"),
		Entry(
			"should add spaces around compound assignment operators",
			"x+=5",
			"x += 5\n",
		),
		Entry(
			"all compound operators",
			"x += 1\ny -= 2\nz *= 3\na /= 4\nb %= 5",
			"x += 1\ny -= 2\nz *= 3\na /= 4\nb %= 5\n",
		),
		Entry("power operator", "x := 2 ^ 3", "x := 2 ^ 3\n"),
		Entry("chained power", "x := a ^ b ^ c", "x := a ^ b ^ c\n"),
		Entry("power with multiply", "x := 2 ^ 3 * 4", "x := 2 ^ 3 * 4\n"),
	)

	DescribeTable(
		"Imports",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("single module collapses to bare form", "import(time)", "import time\n"),
		Entry("bare form stays bare", "import time", "import time\n"),
		Entry(
			"aliased collapses to bare form",
			"import (time as t)",
			"import time as t\n",
		),
		Entry("bare aliased stays bare", "import time as t", "import time as t\n"),
		Entry(
			"hierarchical path collapses to bare form",
			"import (math.trig)",
			"import math.trig\n",
		),
		Entry("multiple modules expand to multi-line block",
			"import (time math status)",
			"import (\n    time\n    math\n    status\n)\n"),
		Entry("multiple modules with alias",
			"import (time as t math)",
			"import (\n    time as t\n    math\n)\n"),
		Entry("multiple modules with hierarchical path",
			"import (time math.trig)",
			"import (\n    time\n    math.trig\n)\n"),
		Entry("multi-line single item collapses to bare form",
			"import (\n    time\n)",
			"import time\n"),
		Entry(
			"multi-line single item preserves trailing declarations",
			"import (\n    time\n)\n\nauthority 255\n\nfunc cat() {\n    time.now()\n}\n",
			"import time\n\nauthority 255\n\nfunc cat() {\n    time.now()\n}\n",
		),
		Entry(
			"single module puts a flow on its line below it",
			"import (time) clock -> out",
			"import time\nclock -> out\n",
		),
		Entry(
			"multiple modules put a flow on their line below them",
			"import (time math) clock -> out",
			"import (\n    time\n    math\n)\nclock -> out\n",
		),
		Entry(
			"single module puts a paren on its line below it",
			"import (time) (1 + 2) -> out",
			"import time\n(1 + 2) -> out\n",
		),
		Entry(
			"single module puts a bracket on its line below it",
			"import (time) [1, 2] -> out",
			"import time\n[1, 2] -> out\n",
		),
		Entry(
			"multiple modules put a paren on their line below them",
			"import (time math) (1 + 2) -> out",
			"import (\n    time\n    math\n)\n(1 + 2) -> out\n",
		),
		Entry(
			"multiple modules put a bracket on their line below them",
			"import (time math) [1, 2] -> out",
			"import (\n    time\n    math\n)\n[1, 2] -> out\n",
		),
		Entry("empty is removed", "import ()", ""),
		Entry("empty is removed and following declarations are preserved",
			"import ()\n\nauthority 255\n",
			"authority 255\n"),
	)

	DescribeTable(
		"Unit Literals",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"should not add space between number and unit suffix",
			"delay := 100ms",
			"delay := 100ms\n",
		),
		Entry(
			"should not add space between float and unit suffix",
			"pressure := 14.7psi",
			"pressure := 14.7psi\n",
		),
	)

	DescribeTable(
		"Stages and sequences in place",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("a name as an item of a stage",
			"stage main(){watch(500)}",
			"stage main() {\n    watch(500)\n}\n"),
		Entry("a name as a step of a sequence",
			"sequence main(){purge\nfill(1)}",
			"sequence main() {\n    purge\n    fill(1)\n}\n"),
		Entry("a name after an arrow",
			"stage main(){trig=>abort}",
			"stage main() {\n    trig => abort\n}\n"),
		Entry("a stage after an arrow",
			"stage main(){trig=>stage{1->a}}",
			"stage main() {\n    trig => stage {\n        1 -> a\n    }\n}\n"),
		Entry(
			"a sequence after an arrow",
			"stage main(){trig=>sequence{1->a}}",
			"stage main() {\n    trig => sequence {\n        1 -> a\n    }\n}\n",
		),
		Entry("a stage as a step of a sequence",
			"sequence main(){stage{1->a}}",
			"sequence main() {\n    stage {\n        1 -> a\n    }\n}\n"),
		Entry("a stage at the top level",
			"stage{1->a}",
			"stage {\n    1 -> a\n}\n"),
		Entry(
			"a stage in a routing table entry",
			"flag->select()->{true:stage{1->a}}",
			"flag -> select() -> {\n    true: stage {\n        1 -> a\n    }\n}\n",
		),
	)

	DescribeTable(
		"A variable that declares its stage or sequence",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("a sequence",
			"main:=sequence{stage one{1->a}}",
			"main := sequence {\n    stage one {\n        1 -> a\n    }\n}\n"),
		Entry("a stage",
			"hold:=stage{1->a}",
			"hold := stage {\n    1 -> a\n}\n"),
		Entry("an exported sequence",
			"export main:=sequence{stage one{1->a}}",
			"export main := sequence {\n    stage one {\n        1 -> a\n    }\n}\n"),
		Entry("a stage in a sequence",
			"sequence main(){w:=stage{1->a}\nstage one{trig=>w}}",
			"sequence main() {\n    w := stage {\n        1 -> a\n    }\n"+
				"    stage one {\n        trig => w\n    }\n}\n"),
	)

	It("Should keep a member on the line of its call", func() {
		Expect(formatter.Format("trig=>tour() . three")).
			To(Equal("trig => tour().three\n"))
	})

	DescribeTable(
		"Exports",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("exported function", "export func f(){}", "export func f() {}\n"),
		Entry("exported variable", "export x:=1", "export x := 1\n"),
		Entry(
			"exported sequence",
			"export sequence main(){stage first{}}",
			"export sequence main() {\n    stage first {}\n}\n",
		),
		Entry(
			"export after a function",
			"func a(){}\nexport func b(){}",
			"func a() {}\nexport func b() {}\n",
		),
	)

	DescribeTable(
		"Functions",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"simple function",
			"func add() {x i32,y i32}i32{return x+y}",
			"func add() {x i32, y i32} i32 {\n    return x + y\n}\n",
		),
		Entry(
			"function with input block inline",
			"func threshold(limit f64){value f64}u8{return u8(0)}",
			"func threshold(limit f64) {value f64} u8 {\n    return u8(0)\n}\n",
		),
		Entry("empty function body", "func noop(){}", "func noop() {}\n"),
		Entry(
			"input with 3 params",
			"func threshold(max f64, min f64, step i32){value f64} f64 {return value}",
			"func threshold(max f64, min f64, step i32) {value f64} f64 {\n    return value\n}\n",
		),
		Entry("input with chan type",
			"func dispatch(target chan i64) {}",
			"func dispatch(target chan i64) {}\n"),
		Entry(
			"named multi output",
			"func divide() {a i32, b i32}(quotient i32, remainder i32){return}",
			"func divide() {a i32, b i32} (quotient i32, remainder i32) {\n    return\n}\n",
		),
		Entry(
			"single named output",
			"func foo() f64 {return 0}",
			"func foo() f64 {\n    return 0\n}\n",
		),
		Entry(
			"bare return",
			"func test() {\n    return\n}",
			"func test() {\n    return\n}\n",
		),
		Entry("return complex expression",
			"func test() {\n    return a + b * (c - d)\n}",
			"func test() {\n    return a + b * (c - d)\n}\n"),
		Entry("func inside func body",
			"func a() {\n    func b() {\n        return 1\n    }\n}",
			"func a() {\n    func b() {\n        return 1\n    }\n}\n"),
	)

	DescribeTable(
		"Sequences",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"sequence with stages",
			"sequence main(){stage first{}stage second{}}",
			"sequence main() {\n    stage first {}\n    stage second {}\n}\n",
		),
		Entry(
			"sequence with parameters",
			"sequence main(x f32,y chan f32,){stage first{x->y}}",
			"sequence main(x f32, y chan f32) {\n    stage first {\n        x -> y\n    }\n}\n",
		),
		Entry(
			"stage with parameters",
			"export stage hold(out chan f32,value f32=7.5){value->out,1->out}",
			"export stage hold(out chan f32, value f32 = 7.5) {\n    value -> out\n    1 -> out\n}\n",
		),
		Entry(
			"stage and sequence as the types of parameters",
			"sequence run(target stage,hf sequence){stage a{}}",
			"sequence run(target stage, hf sequence) {\n    stage a {}\n}\n",
		),
		Entry(
			"stage and sequence as the types of parameters longer than a line",
			"stage watch(first_target stage, second_target stage, hotfire_run sequence, backup_run sequence) {}",
			"stage watch(\n    first_target stage,\n    second_target stage,\n    hotfire_run sequence,\n    backup_run sequence,\n) {}\n",
		),
		Entry(
			"stage with parameters and an empty body",
			"stage hold(out chan f32){}",
			"stage hold(out chan f32) {}\n",
		),
		Entry(
			"parameters longer than a line",
			"sequence fill(limit f32, level chan f32, valve chan bool, echo chan f32, ready chan bool) {\n    stage open {\n        true -> valve\n    }\n}",
			"sequence fill(\n    limit f32,\n    level chan f32,\n    valve chan bool,\n    echo chan f32,\n    ready chan bool,\n) {\n    stage open {\n        true -> valve\n    }\n}\n",
		),
		Entry(
			"parameters with a comment",
			"stage hold(\nout chan f32, // sink\nvalue f32\n) {\n    value -> out\n}",
			"stage hold(\n    out chan f32, // sink\n    value f32,\n) {\n    value -> out\n}\n",
		),
		Entry(
			"function after a sequence with parameters",
			"sequence main(x f32){stage s{x->out}}\nfunc add(a f32){b f32}f32{return a+b}",
			"sequence main(x f32) {\n    stage s {\n        x -> out\n    }\n}\nfunc add(a f32) {b f32} f32 {\n    return a + b\n}\n",
		),
		Entry(
			"comments between stages",
			"sequence main() {\n    // setup phase\n    stage init {\n        x := 0\n    }\n    // execution phase\n    stage run {\n        x := x + 1\n    }\n}",
			"sequence main() {\n    // setup phase\n    stage init {\n        x := 0\n    }\n    // execution phase\n    stage run {\n        x := x + 1\n    }\n}\n",
		),
	)

	DescribeTable(
		"Control Flow",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("if statement", "if x>0{return 1}", "if x > 0 {\n    return 1\n}\n"),
		Entry(
			"if-else statement",
			"if x>0{return 1}else{return 0}",
			"if x > 0 {\n    return 1\n} else {\n    return 0\n}\n",
		),
		Entry(
			"nested if-else",
			"if a > 0 {\n    if b > 0 {\n        return 1\n    } else {\n        return 2\n    }\n} else {\n    return 0\n}",
			"if a > 0 {\n    if b > 0 {\n        return 1\n    } else {\n        return 2\n    }\n} else {\n    return 0\n}\n",
		),
		Entry(
			"comment in nested if",
			"if x > 0 {\n    // check inner\n    if y > 0 {\n        // deepest\n        return 1\n    }\n}",
			"if x > 0 {\n    // check inner\n    if y > 0 {\n        // deepest\n        return 1\n    }\n}\n",
		),
		Entry("if with identifier condition",
			"if ready{return 1}",
			"if ready {\n    return 1\n}\n"),
		Entry("if with qualified identifier condition",
			"if foo.bar{return 1}",
			"if foo.bar {\n    return 1\n}\n"),
		Entry("for with identifier condition",
			"for ready{x := 1}",
			"for ready {\n    x := 1\n}\n"),
	)

	DescribeTable(
		"Comments",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"preserve single-line comments",
			"// comment\nx := 1",
			"// comment\nx := 1\n",
		),
		Entry("preserve trailing comments", "x := 1 // comment", "x := 1 // comment\n"),
		Entry(
			"preserve multi-line comments",
			"/* multi\nline */ x := 1",
			"/* multi\nline */\nx := 1\n",
		),
		Entry(
			"keep a comment after the brace of a function on its line",
			"func f() { // note\n    x := 1\n}",
			"func f() { // note\n    x := 1\n}\n",
		),
		Entry(
			"keep a comment after the brace of an if on its line",
			"func f() {\n    if x > 1 { // note\n        y = 1\n    }\n}",
			"func f() {\n    if x > 1 { // note\n        y = 1\n    }\n}\n",
		),
		Entry(
			"keep a comment after the brace of a sequence on its line",
			"sequence main() { // note\n    stage a {\n        1 -> x\n    }\n}",
			"sequence main() { // note\n    stage a {\n        1 -> x\n    }\n}\n",
		),
		Entry(
			"keep a comment after the brace of a body of only comments",
			"stage a() { // note\n}",
			"stage a() { // note\n}\n",
		),
		Entry(
			"keep a comment in an empty block apart from its closing brace",
			"func f() { // note\n}",
			"func f() { // note\n}\n",
		),
		Entry(
			"keep a comment after the paren of an input list on its line",
			"func f( // note\n    a i32,\n) {\n    x := a\n}",
			"func f( // note\n    a i32,\n) {\n    x := a\n}\n",
		),
		Entry(
			"keep a comment after the paren of an authority block on its line",
			"authority ( // note\n    valve 100\n)",
			"authority ( // note\n    valve 100\n)\n",
		),
		Entry(
			"keep a comment after the paren of an import block on its line",
			"import ( // note\n    math\n    time\n)",
			"import ( // note\n    math\n    time\n)\n",
		),
		Entry(
			"keep a comment in an empty authority block apart from its paren",
			"authority ( // note\n)",
			"authority ( // note\n)\n",
		),
		Entry(
			"keep a comment in an empty input list apart from its paren",
			"func f( // note\n) {\n    x := 1\n}",
			"func f( // note\n) {\n    x := 1\n}\n",
		),
		Entry(
			"keep the parens of a one-item import block with a comment",
			"import ( // note\n    math\n)",
			"import ( // note\n    math\n)\n",
		),
		Entry(
			"keep the parens of a one-item import block with a leading comment",
			"import (\n    // note\n    math\n)",
			"import (\n    // note\n    math\n)\n",
		),
	)

	DescribeTable(
		"Series Literals",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("format series literal", "[1,2,3]", "[1, 2, 3]\n"),
		Entry("format empty series", "[]", "[]\n"),
		Entry("add space after := before series literal", "d:=[1,2]", "d := [1, 2]\n"),
		Entry("add space after $= before series literal", "d$=[1,2]", "d $= [1, 2]\n"),
		Entry("single element series", "single := [42]", "single := [42]\n"),
		Entry(
			"series with expressions",
			"data := [1+2, 3*4, a-b]",
			"data := [1 + 2, 3 * 4, a - b]\n",
		),
	)

	DescribeTable("Indexing",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("simple index", "x := arr[0]", "x := arr[0]\n"),
		Entry("index with expression", "x := arr[i+1]", "x := arr[i + 1]\n"),
	)

	DescribeTable("Spaces After Binary Operators",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("should add space after := before paren", "x:=(1+2)", "x := (1 + 2)\n"),
		Entry("should add space after $= before paren", "x$=(a)", "x $= (a)\n"),
		Entry("should add space after = before paren", "x=(1)", "x = (1)\n"),
		Entry("should add space after := before identifier", "x:=y", "x := y\n"),
		Entry("should add space after + before paren", "x:=a+(b)", "x := a + (b)\n"),
		Entry("should add space after + before bracket", "x:=a+[1]", "x := a + [1]\n"),
		Entry("should add space after comma before paren", "f(1,(2))", "f(1, (2))\n"),
		Entry(
			"should add space after comma before bracket",
			"x:=[[1,2],[3]]",
			"x := [[1, 2], [3]]\n",
		),
	)

	DescribeTable(
		"Idempotency",
		func(input string) {
			first := formatter.Format(input)
			second := formatter.Format(first)
			third := formatter.Format(second)
			Expect(second).To(Equal(first))
			Expect(third).To(Equal(second))
		},
		Entry(
			"formatted function",
			"func add() {x i32, y i32} i32 {\n    return x + y\n}\n",
		),
		Entry("messy input", "func   add() {x i32,y i32}i32{return   x+y}"),
		Entry("complex expressions", "x := (a + b) * (c - d) / (e % f) ^ g"),
		Entry("deeply nested structures", "func a(){if x>0{if y>0{if z>0{return 1}}}}"),
		Entry(
			"all operator combinations",
			"x := a + b - c * d / e % f ^ g == h != i < j > k <= l >= m and n or o",
		),
		Entry(
			"mixed comments and code",
			"// header\nfunc test() {\n    // body\n    x := 1 // inline\n}\n// footer",
		),
		Entry(
			"multiline input block inlined",
			"func dog(\n    cat chan f32\n) u8 {\n    return 12\n}",
		),
		Entry(
			"input block with comment forced multiline",
			"func dog(\n    cat chan f32, // blue green\n) u8 {\n    return 12\n}",
		),
		Entry(
			"stage body with trailing comment",
			"stage init() {\n    x := 0, // setup\n}",
		),
		Entry(
			"stage body with comment on comma",
			"stage init() {\n    x := 0, // first\n    y := 1,\n}",
		),
		Entry(
			"sequences with stages",
			"sequence s(){stage a{x:=1}stage b{y:=2}stage c{z:=3}}",
		),
		Entry("input values", "wait(duration=2ms, retries=3)"),
		Entry("input values in flow", "sensor -> filter(threshold=10) -> output"),
		Entry("blank funcs then sequence",
			"func a() {}\n\nfunc b() {}\n\nsequence s() {\n    stage init {}\n}"),
		Entry("authority blank line before func",
			"authority 100\n\nfunc test() {}"),
		Entry(
			"declaration after a blank line below a stage",
			"sequence main() {\n    stage s {\n        wait(1s)\n    }\n\n    a := 1\n}",
		),
		Entry(
			"declaration after a blank line between two stages",
			"sequence main() {\n    stage s {\n        wait(1s)\n    }\n\n    a := 1\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"declaration between blank lines between two stages",
			"sequence main() {\n    stage s {\n        wait(1s)\n    }\n\n    a := 1\n\n    stage t {\n        wait(1s)\n    }\n}",
		),
		Entry(
			"blank line before the paren of a multiline input list",
			"func f(\n    a f32, // note\n    b f32\n\n) {}",
		),
		Entry("multi sequential comments",
			"x := 1 // first\n// second\n// third\ny := 2"),
		Entry(
			"nested if-else",
			"if a > 0 {\n    if b > 0 {\n        return 1\n    } else {\n        return 2\n    }\n} else {\n    return 0\n}",
		),
		Entry("global constants before func", "A := 1\nB := 2\nfunc foo() {}"),
		Entry("power operator chained", "x := a ^ b ^ c"),
		Entry("long flow chain", "a -> b -> c -> d -> e -> f -> g"),
		Entry("input with 3 params",
			"func threshold(max f64, min f64, step i32){value f64} f64 {return value}"),
		Entry("named multi output",
			"func divide() {a i32, b i32}(quotient i32, remainder i32){return}"),
	)

	DescribeTable("Edge Cases",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("empty input", "", ""),
		Entry("whitespace-only input", "   \n\n   ", "   \n\n   "),
	)

	DescribeTable("Should put a statement after break or continue on its own line",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"break before a statement on its line",
			"func f() {\n    for {\n        break x := 1\n    }\n}",
			"func f() {\n    for {\n        break\n        x := 1\n    }\n}\n",
		),
		Entry(
			"continue before a statement on its line",
			"func f() {\n    for {\n        continue x := 1\n    }\n}",
			"func f() {\n    for {\n        continue\n        x := 1\n    }\n}\n",
		),
	)

	DescribeTable(
		"Blank Lines",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"preserve single blank line between functions",
			"func first() {}\n\nfunc second() {}",
			"func first() {}\n\nfunc second() {}\n",
		),
		Entry(
			"preserve blank lines between statements",
			"x := 1\n\ny := 2",
			"x := 1\n\ny := 2\n",
		),
		Entry(
			"limit blank lines to MaxBlankLines",
			"x := 1\n\n\n\n\ny := 2",
			"x := 1\n\n\ny := 2\n",
		),
		Entry("blank funcs then sequence",
			"func a() {}\n\nfunc b() {}\n\nsequence s() {\n    stage init {}\n}",
			"func a() {}\n\nfunc b() {}\n\nsequence s() {\n    stage init {}\n}\n"),
		Entry("authority blank line before func",
			"authority 100\n\nfunc test() {}",
			"authority 100\n\nfunc test() {}\n"),
		Entry(
			"drop blank lines before the paren of a multiline input list",
			"func f(\n    a f32, // note\n    b f32\n\n) {}",
			"func f(\n    a f32, // note\n    b f32,\n) {}\n",
		),
		Entry(
			"drop blank lines before the paren of multiline input values",
			"x := f(\n    a=1, // note\n    b=2\n\n)",
			"x := f(\n    a=1, // note\n    b=2\n)\n",
		),
	)

	DescribeTable(
		"Multi-line Code",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"preserve newlines between statements",
			"x := 1\ny := 2\nz := 3",
			"x := 1\ny := 2\nz := 3\n",
		),
		Entry(
			"already formatted function with newlines",
			"func add() {x i32, y i32} i32 {\n    return x + y\n}",
			"func add() {x i32, y i32} i32 {\n    return x + y\n}\n",
		),
		Entry(
			"multiple functions",
			"func foo() {}\nfunc bar() {}",
			"func foo() {}\nfunc bar() {}\n",
		),
		Entry(
			"function with multiple statements",
			"func test() {\n    x := 1\n    y := 2\n    return x + y\n}",
			"func test() {\n    x := 1\n    y := 2\n    return x + y\n}\n",
		),
		Entry(
			"sequence with stages and content",
			"sequence main() {\n    stage init {\n        x := 0\n    }\n    stage run {\n        x := x + 1\n    }\n}",
			"sequence main() {\n    stage init {\n        x := 0\n    }\n    stage run {\n        x := x + 1\n    }\n}\n",
		),
		Entry(
			"nested if statements",
			"func test() {\n    if x > 0 {\n        if y > 0 {\n            return 1\n        }\n    }\n}",
			"func test() {\n    if x > 0 {\n        if y > 0 {\n            return 1\n        }\n    }\n}\n",
		),
	)

	DescribeTable("Unary Operators",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("negation", "x:=-5", "x := -5\n"),
		Entry("not operator", "x:=not y", "x := not y\n"),
		Entry("negation in expression", "x:=a+-b", "x := a + -b\n"),
		Entry("double not", "x := not not y", "x := not not y\n"),
		Entry("not with and", "x := not a and b", "x := not a and b\n"),
		Entry("and with not", "x := a and not b", "x := a and not b\n"),
		Entry("negation in call argument", "x := f(-1)", "x := f(-1)\n"),
		Entry("named arguments in a declaration",
			"a := fill(valve = valve_a,limit = 10)",
			"a := fill(valve=valve_a, limit=10)\n"),
		Entry("negation in index", "x := a[-1]", "x := a[-1]\n"),
	)

	DescribeTable("Type Casts",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("no space between type and paren", "x:=i32(y)", "x := i32(y)\n"),
		Entry("nested casts", "x:=f64(i32(y))", "x := f64(i32(y))\n"),
		Entry("cast with binary ops", "x := i32(a + b * c)", "x := i32(a + b * c)\n"),
		Entry("triple nested cast", "x := i32(f64(u8(y)))", "x := i32(f64(u8(y)))\n"),
	)

	DescribeTable(
		"String Literals",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("preserve string content", `x:="hello world"`, "x := \"hello world\"\n"),
		Entry(
			"preserve strings with spaces",
			`msg:="  spaces  "`,
			"msg := \"  spaces  \"\n",
		),
		Entry(
			"preserve string escapes",
			`x := "hello\nworld"`,
			"x := \"hello\\nworld\"\n",
		),
	)

	DescribeTable(
		"Raw, Multi-Line, and Format String Literals",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("bare format literal", `f"hello"`, "f\"hello\"\n"),
		Entry("simple raw in assignment", `x := r"hello"`, "x := r\"hello\"\n"),
		Entry("tight raw in assignment adds spaces", `x:=r"hi"`, "x := r\"hi\"\n"),
		Entry("format string in func call", `log(f"hi")`, "log(f\"hi\")\n"),
		Entry("multi-line preserves newlines", "x := `a\nb`", "x := `a\nb`\n"),
		Entry(
			"multi-line preserves indentation",
			"x := `\n    indent`",
			"x := `\n    indent`\n",
		),
		Entry(
			"embedded escaped quotes preserved",
			`x := "say \"hi\""`,
			"x := \"say \\\"hi\\\"\"\n",
		),
		Entry("spacing format next to identifier", `x:=f"y"`, "x := f\"y\"\n"),
		Entry("rf prefix preserved", `x := rf"path: {p}"`, "x := rf\"path: {p}\"\n"),
		Entry(
			"format multi-line with placeholder",
			"x := f`a={p}\nb={q}`",
			"x := f`a={p}\nb={q}`\n",
		),
		Entry("raw multi-line preserved", "x := r`a\\nb\nc`", "x := r`a\\nb\nc`\n"),
		Entry(
			"rf multi-line preserved",
			"x := rf`path\\to\n{p}`",
			"x := rf`path\\to\n{p}`\n",
		),
	)

	DescribeTable(
		"Global Constants",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("simple global", "MAX := 100", "MAX := 100\n"),
		Entry(
			"globals before function",
			"A := 1\nB := 2\nfunc foo() {}",
			"A := 1\nB := 2\nfunc foo() {}\n",
		),
	)

	DescribeTable(
		"Nested Structures",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"nested function calls",
			"x:=foo(bar(baz(1)))",
			"x := foo(bar(baz(1)))\n",
		),
		Entry("mixed nesting", "x:=foo([1,2,3])", "x := foo([1, 2, 3])\n"),
	)

	DescribeTable(
		"Flow Statements",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"long flow chain",
			"a -> b -> c -> d -> e -> f -> g",
			"a -> b -> c -> d -> e -> f -> g\n",
		),
		Entry("flow with multiple input values",
			"sensor -> filter(threshold=10) -> scale(factor=2) -> output",
			"sensor -> filter(threshold=10) -> scale(factor=2) -> output\n"),
		Entry("dotted identifier with anonymous input in flow stays on one line",
			`time.interval(1s) -> "hello" -> arc_string_test`,
			"time.interval(1s) -> \"hello\" -> arc_string_test\n"),
		Entry("plain identifier with anonymous input in flow stays on one line",
			"interval(1s) -> output",
			"interval(1s) -> output\n"),
	)

	DescribeTable(
		"Next Statement",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("next with stage name", "next done", "next done\n"),
		Entry(
			"next in stage",
			"stage check(){if x>0{next success}}",
			"stage check() {\n    if x > 0 {\n        next success\n    }\n}\n",
		),
	)

	DescribeTable(
		"Comments in Blocks",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"comment before closing brace",
			"func test() {\n    x := 1\n    // end\n}",
			"func test() {\n    x := 1\n    // end\n}\n",
		),
		Entry(
			"comment after opening brace",
			"func test() {\n    // start\n    x := 1\n}",
			"func test() {\n    // start\n    x := 1\n}\n",
		),
	)

	Describe("Boundary Blank Lines", func() {
		It("should strip leading blank lines", func() {
			input := "\n\nx := 1"
			result := formatter.Format(input)
			Expect(result).To(Equal("x := 1\n"))
		})

		It("should handle trailing blank lines", func() {
			input := "x := 1\n\n"
			result := formatter.Format(input)
			Expect(result).To(HaveSuffix("\n"))
		})
	})

	DescribeTable(
		"Multi-line tokens",
		func(input string) {
			Expect(formatter.Format(input)).To(Equal(input))
		},
		Entry(
			"no blank line after a multi-line string",
			"func f() {\n    x := `a\nb`\n    y := 1\n}\n",
		),
		Entry(
			"no blank line after a multi-line trailing comment",
			"func f() {\n    x := 1 /* a\nb */\n    y := 1\n}\n",
		),
		Entry(
			"trailing comment after a multi-line string",
			"func f() {\n    x := `a\nb` // note\n    y := 1\n}\n",
		),
		Entry(
			"trailing comment after an expression with a multi-line string",
			"func f() {\n    x := `a\nb` + 1 // c\n    y := 1\n}\n",
		),
	)

	Describe("Quoted names", func() {
		DescribeTable("Should space a quoted name as an identifier",
			func(input, expected string) {
				Expect(formatter.Format(input)).To(Equal(expected))
			},
			Entry("a flow", "'Stand A.pt'->'b-1'\n", "'Stand A.pt' -> 'b-1'\n"),
			Entry("an assignment",
				"func f(){\n'b-1'='a-1'*2\n}\n",
				"func f() {\n    'b-1' = 'a-1' * 2\n}\n",
			),
			Entry("a negative value under another step",
				"stage s{\nf()\n-1->a\nx->b\n-2->a\n[1,2]->c\n}\n",
				"stage s {\n    f()\n    -1 -> a\n    x -> b\n    -2 -> a\n"+
					"    [1, 2] -> c\n}\n",
			),
			Entry("a value over two lines",
				"func f(){\ny:=x\n+1\n}\n",
				"func f() {\n    y := (x +\n        1)\n}\n",
			),
			Entry("a value over three lines with nested parentheses",
				"func f(){\ny:=((x+\n1)*\n2)\nz:=1\n}\n",
				"func f() {\n    y := ((x +\n        1) *\n        2)\n    z := 1\n}\n",
			),
			Entry("a value between parentheses on their own lines",
				"func f(){\ny:=(\nx+1\n)\n}\n",
				"func f() {\n    y := (\n        x + 1\n    )\n}\n",
			),
			Entry("a series over two lines",
				"func f(){\ny:=[1,\n2]\n}\n",
				"func f() {\n    y := [1,\n        2]\n}\n",
			),
			Entry("a series between brackets on their own lines",
				"func f(){\ny:=[\n1,\n2\n]\n}\n",
				"func f() {\n    y := [\n        1,\n        2\n    ]\n}\n",
			),
			Entry("a flow that starts with a value over two lines",
				"(a-\nb)->c\n", "(a -\n    b) -> c\n"),
			Entry("a call argument", "f( 'a-1','b-1' )\n", "f('a-1', 'b-1')\n"),
			Entry("an authority list",
				"authority ('a-1' 100 'b-1' 200)\n",
				"authority (\n    'a-1' 100\n    'b-1' 200\n)\n",
			),
			Entry("a return", "func f() f64 {\nreturn'a-1'\n}\n",
				"func f() f64 {\n    return 'a-1'\n}\n"),
			Entry("a quote and a dot in the name", "'it\\'s.x y'->b\n",
				"'it\\'s.x y' -> b\n"),
		)
	})

	Describe("Dashed names", func() {
		It("Should keep a dashed channel name when dashed names are allowed", func() {
			input := "sensor-1 -> valve-2\n"
			Expect(
				formatter.Format(input, parser.Config{AllowDashedNames: true}),
			).To(Equal(input))
		})

		It("Should hoist a declaration past a dashed-name assignment", func() {
			input := "sequence main() {\n    valve-2a = 1\n    x := 1\n    stage s {\n" +
				"        pt-3b -> out\n    }\n}\n"
			Expect(
				formatter.Format(input, parser.Config{AllowDashedNames: true}),
			).To(Equal(
				"sequence main() {\n    x := 1\n    valve-2a = 1\n    stage s {\n" +
					"        pt-3b -> out\n    }\n}\n",
			))
		})

		It("Should keep a dashed channel name in a formatted range", func() {
			input := "x:=1\nsensor-1 -> valve-2\nz:=3"
			Expect(formatter.FormatRange(
				input,
				1,
				1,
				parser.Config{AllowDashedNames: true},
			)).To(Equal(input))
		})
	})

	Describe("FormatRange", func() {
		It("should format only the specified range", func() {
			input := "x:=1\ny:=2\nz:=3"
			result := formatter.FormatRange(input, 1, 1)
			Expect(result).To(ContainSubstring("y := 2"))
		})

		It("should return unchanged for invalid range", func() {
			input := "x := 1"
			result := formatter.FormatRange(input, 5, 10)
			Expect(result).To(Equal(input))
		})
		DescribeTable("should format the whole top-level items that hold the range",
			func(input string, start, end int, expected string) {
				Expect(formatter.FormatRange(input, start, end)).To(Equal(expected))
			},
			Entry("a line in a function",
				"a:=1\nfunc f() {\n    x:=1\n}\nb:=2", 2, 2,
				"a:=1\nfunc f() {\n    x := 1\n}\nb:=2",
			),
			Entry("the closing braces of a block",
				"func f() {\nif x {\ny = 1\n}\n}", 3, 4,
				"func f() {\n    if x {\n        y = 1\n    }\n}",
			),
			Entry("a line in a multi-line string",
				"func f() {\n    a := `one\n  two   three\n`\n}", 2, 2,
				"func f() {\n    a := `one\n  two   three\n`\n}",
			),
			Entry("a line in a block comment",
				"a:=1\n/* c\n  d */\nb:=2", 2, 2,
				"a:=1\n/* c\n  d */\nb:=2",
			),
		)
	})

	Describe("Real World Code", func() {
		It("should format a complete sequence correctly", func() {
			input := `sequence pressurize() {
    stage start {
        valve_open := true
        pump_speed $= 50
    }
    stage monitor {
        if pressure > 100psi {
            pump_speed $= 0
            next done
        }
    }
    stage done {
        valve_open := false
    }
}`
			result := formatter.Format(input)
			Expect(result).To(ContainSubstring("sequence pressurize() {"))
			Expect(result).To(ContainSubstring("    stage start {"))
			Expect(result).To(ContainSubstring("        valve_open := true"))
			Expect(result).To(ContainSubstring("        pump_speed $= 50"))
			Expect(result).To(ContainSubstring("    }"))
		})

		It("should not collapse everything onto one line", func() {
			input := "x := 1\ny := 2"
			result := formatter.Format(input)
			Expect(result).To(ContainSubstring("\n"))
			Expect(result).ToNot(Equal("x := 1y := 2\n"))
		})
	})

	DescribeTable(
		"Authority Blocks",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("simple authority", "authority 200", "authority 200\n"),
		Entry(
			"authority with grouped entries",
			"authority (200 valve 100 vent 150)",
			"authority (\n    200\n    valve 100\n    vent 150\n)\n",
		),
		Entry(
			"authority with single default entry",
			"authority (200)",
			"authority (\n    200\n)\n",
		),
		Entry(
			"authority with single channel entry",
			"authority (valve 100)",
			"authority (\n    valve 100\n)\n",
		),
		Entry(
			"authority before sequence",
			"authority 200\nsequence main(){stage init{}}",
			"authority 200\nsequence main() {\n    stage init {}\n}\n",
		),
		Entry(
			"authority before function",
			"authority 100\nfunc foo(){}",
			"authority 100\nfunc foo() {}\n",
		),
		Entry(
			"authority with blank line before sequence",
			"authority 200\n\nsequence main(){stage init{}}",
			"authority 200\n\nsequence main() {\n    stage init {}\n}\n",
		),
		Entry(
			"grouped authority before sequence",
			"authority (200 valve 100)\nsequence main(){stage init{}}",
			"authority (\n    200\n    valve 100\n)\nsequence main() {\n    stage init {}\n}\n",
		),
		Entry(
			"default reordered to top",
			"authority (valve 100 200 vent 150)",
			"authority (\n    200\n    valve 100\n    vent 150\n)\n",
		),
		Entry(
			"comment on its own line between entries",
			"authority (\n    valve 100\n    // vent note\n    vent 150\n)",
			"authority (\n    valve 100\n    // vent note\n    vent 150\n)\n",
		),
		Entry(
			"comment on its own line after the last entry",
			"authority (\n    valve 100\n    // end\n)",
			"authority (\n    valve 100\n    // end\n)\n",
		),
		Entry(
			"comment between entries stays with its entry when a default moves up",
			"authority (\n    valve 100\n    // vent note\n    vent 150\n    200\n)",
			"authority (\n    200\n    valve 100\n    // vent note\n    vent 150\n)\n",
		),
		Entry(
			"comment above the first entry stays with it when a default moves up",
			"authority (\n    // valve note\n    valve 100\n    200\n)",
			"authority (\n    200\n    // valve note\n    valve 100\n)\n",
		),
		Entry(
			"comment above a default entry moves up with it",
			"authority (\n    valve 100\n    // default note\n    200\n)",
			"authority (\n    // default note\n    200\n    valve 100\n)\n",
		),
		Entry(
			"trailing comment on a default entry moves up with it",
			"authority (\n    valve 100\n    200 // default note\n)",
			"authority (\n    200 // default note\n    valve 100\n)\n",
		),
		Entry(
			"trailing comments stay with their entries when a default moves up",
			"authority (\n    valve 100 // valve note\n    vent 50 // vent note\n    200\n)",
			"authority (\n    200\n    valve 100 // valve note\n    vent 50 // vent note\n)\n",
		),
		Entry(
			"default already at top stays",
			"authority (200 valve 100)",
			"authority (\n    200\n    valve 100\n)\n",
		),
		Entry(
			"default at end moves to top",
			"authority (valve 100 vent 150 200)",
			"authority (\n    200\n    valve 100\n    vent 150\n)\n",
		),
		Entry(
			"keeps the dots of a channel path",
			"authority (sensors.valve 100 200)",
			"authority (\n    200\n    sensors.valve 100\n)\n",
		),
		Entry(
			"keeps the dots of a path on its own line",
			"authority (\n    sensors.valve 100\n    vent 150\n)",
			"authority (\n    sensors.valve 100\n    vent 150\n)\n",
		),
	)

	DescribeTable("Malformed Input",
		func(input, shouldContain string) {
			result := formatter.Format(input)
			Expect(result).To(ContainSubstring(shouldContain))
		},
		Entry("unclosed brace", "func test() {", "func test()"),
		Entry("unclosed paren", "x := foo(1, 2", "foo("),
		Entry("extra closing brace", "x := 1}", "x := 1"),
		Entry("mismatched delimiters", "x := [1, 2)", "[1, 2)"),
		Entry("incomplete expression", "x := a +", "x := a +"),
		Entry("unclosed if", "if x > 0 { return 1", "if x > 0"),
		Entry("extra bracket", "x := [1, 2]]", "x := [1, 2]"),
		Entry("extra paren", "x := foo(1))", "x := foo(1)"),
		Entry("extra paren before a comma in a stage", "stage s() { x)), y }", "x))"),
	)

	DescribeTable(
		"Input Values (Function Instantiation)",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"short input values inline without spaces around =",
			"wait(duration=2ms)",
			"wait(duration=2ms)\n",
		),
		Entry(
			"multiple input values inline",
			"wait(duration=2ms,retries=3)",
			"wait(duration=2ms, retries=3)\n",
		),
		Entry("empty input values inline", "wait()", "wait()\n"),
		Entry(
			"input values in flow statements",
			"sensor -> filter(threshold=10) -> output",
			"sensor -> filter(threshold=10) -> output\n",
		),
		Entry(
			"function declaration trigger list inline",
			"func threshold(limit f64){value f64}u8{return u8(0)}",
			"func threshold(limit f64) {value f64} u8 {\n    return u8(0)\n}\n",
		),
		Entry(
			"nested input values",
			"x := foo(a=1) + bar(b=2)",
			"x := foo(a=1) + bar(b=2)\n",
		),
		Entry("multiline anonymous input value collapses to one line",
			"wait(\n    duration=2ms\n)",
			"wait(duration=2ms)\n"),
		Entry(
			"multiline anonymous input value with trailing comma collapses to one line",
			"wait(\n    duration=2ms,\n)",
			"wait(duration=2ms)\n",
		),
		Entry(
			"multiline anonymous input value with multiple entries collapses to one line",
			"wait(\n    duration=2ms,\n    retries=3\n)",
			"wait(duration=2ms, retries=3)\n",
		),
		Entry(
			"multiline anonymous input value with trailing comma on last entry collapses to one line",
			"wait(\n    duration=2ms,\n    retries=3,\n)",
			"wait(duration=2ms, retries=3)\n",
		),
		Entry("multiline anonymous input value in flow collapses to one line",
			"sensor -> filter(\n    threshold=10\n) -> output",
			"sensor -> filter(threshold=10) -> output\n"),
		Entry(
			"multiline anonymous input value in stage collapses to one line",
			"stage run() {\n    sensor -> filter(\n        threshold=10\n    ) -> output\n}",
			"stage run() {\n    sensor -> filter(threshold=10) -> output\n}\n",
		),
		Entry(
			"multi-line input values keep = tight (no spaces around =)",
			"status.set(\n    key_or_name=\"lifecycle_press_alarm\",\n    message=\"Pressure stable above 25 PSI\",\n    variant=\"warning\"\n)",
			"status.set(\n    key_or_name=\"lifecycle_press_alarm\",\n    message=\"Pressure stable above 25 PSI\",\n    variant=\"warning\"\n)\n",
		),
		Entry(
			"multi-line input values strip spaces around = from source",
			"status.set(\n    key_or_name = \"lifecycle_press_alarm\",\n    message = \"Pressure stable above 25 PSI\",\n    variant = \"warning\"\n)",
			"status.set(\n    key_or_name=\"lifecycle_press_alarm\",\n    message=\"Pressure stable above 25 PSI\",\n    variant=\"warning\"\n)\n",
		),
		Entry("for-loop body is not treated as input values (single binding)",
			"func f() {\n    for x := data {\n        sum = sum + x\n    }\n}",
			"func f() {\n    for x := data {\n        sum = sum + x\n    }\n}\n"),
		Entry(
			"for-loop body is not treated as input values (pair binding)",
			"func f() {\n    for i, x := data {\n        if x > peak {\n            peak = x\n            peak_idx = i\n        }\n    }\n}",
			"func f() {\n    for i, x := data {\n        if x > peak {\n            peak = x\n            peak_idx = i\n        }\n    }\n}\n",
		),
		Entry(
			"module constants and float checks keep their dots",
			"func f() {x f64} bool {\n    return  math.is_nan( x ) or x<-math.inf\n}",
			"func f() {x f64} bool {\n    return math.is_nan(x) or x < -math.inf\n}\n",
		),
		Entry(
			"long call in a func body stays on its line",
			"func f() {x f64} f64 {\n    return math.clamp(x, "+
				"lower_bound_of_the_allowed_range, upper_bound_of_the_allowed_range)\n}",
			"func f() {x f64} f64 {\n    return math.clamp(x, "+
				"lower_bound_of_the_allowed_range, upper_bound_of_the_allowed_range)\n}\n",
		),
	)

	DescribeTable(
		"Input List Formatting",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("single param inline", "func foo(x i32){}", "func foo(x i32) {}\n"),
		Entry(
			"multiple params inline",
			"func foo(x i32, y f64){}",
			"func foo(x i32, y f64) {}\n",
		),
		Entry("empty input block", "func foo(){}", "func foo() {}\n"),
		Entry(
			"already inline is idempotent",
			"func foo(x i32) {}\n",
			"func foo(x i32) {}\n",
		),
		Entry(
			"multiple params inline is idempotent",
			"func foo(x i32, y f64) {}\n",
			"func foo(x i32, y f64) {}\n",
		),
		Entry(
			"long input list goes multi-line",
			"func very_long_function_name_here(very_long_parameter_name_one f64, very_long_parameter_name_two f64){}",
			"func very_long_function_name_here(\n    very_long_parameter_name_one f64,\n    very_long_parameter_name_two f64,\n) {}\n",
		),
		Entry("multiline source inlined when short enough",
			"func dog(\n    cat chan f32\n) u8 {\n    return 12\n}",
			"func dog(cat chan f32) u8 {\n    return 12\n}\n"),
		Entry(
			"input list with comment forces multiline",
			"func dog(\n    cat chan f32 // blue green\n) u8 {\n    return 12\n}",
			"func dog(\n    cat chan f32, // blue green\n) u8 {\n    return 12\n}\n",
		),
		Entry("input list with comment on single line forces multiline",
			"func foo(x i32 // param\n) {}",
			"func foo(\n    x i32, // param\n) {}\n"),
	)

	DescribeTable(
		"Trigger List Formatting",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("single trigger inline", "func f(){x i32}{}", "func f() {x i32} {}\n"),
		Entry(
			"empty trigger list before an empty body",
			"func f(){}{}",
			"func f() {} {}\n",
		),
		Entry(
			"body alone is not a trigger list",
			"func f(){x := 1}",
			"func f() {\n    x := 1\n}\n",
		),
		Entry(
			"trigger list before a single output",
			"func f(a i32){x i32}i32{return x}",
			"func f(a i32) {x i32} i32 {\n    return x\n}\n",
		),
		Entry(
			"trigger list before a named output",
			"func f(){x i32}result i32{result = x}",
			"func f() {x i32} result i32 {\n    result = x\n}\n",
		),
		Entry(
			"trigger list before multiple outputs",
			"func f(){x i32}(a i32,b i32){return}",
			"func f() {x i32} (a i32, b i32) {\n    return\n}\n",
		),
		Entry(
			"long trigger list goes multi-line",
			"func f(){very_long_trigger_name_number_one_of_two f64, very_long_trigger_name_number_two_of_two f64}{}",
			"func f() {\n    very_long_trigger_name_number_one_of_two f64,\n    very_long_trigger_name_number_two_of_two f64,\n} {}\n",
		),
		Entry(
			"multiline trigger list inlined when short enough",
			"func f() {\n    x i32\n} {}",
			"func f() {x i32} {}\n",
		),
		Entry(
			"trigger list with comment forces multiline",
			"func f() {\n    x i32 // the trigger\n} {}",
			"func f() {\n    x i32, // the trigger\n} {}\n",
		),
	)

	DescribeTable(
		"Should remove the gap before the parameters of a declaration",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"function",
			"func greet (text str) str {\n    return text\n}",
			"func greet(text str) str {\n    return text\n}\n",
		),
		Entry(
			"function with a tab and no parameters",
			"func tick\t() {\n    return\n}",
			"func tick() {\n    return\n}\n",
		),
		Entry(
			"function with a new line",
			"func greet\n(text str) str {\n    return text\n}",
			"func greet(text str) str {\n    return text\n}\n",
		),
		Entry(
			"sequence",
			"sequence main (limit f64) {\n    stage a {\n        1 -> out\n    }\n}",
			"sequence main(limit f64) {\n    stage a {\n        1 -> out\n    }\n}\n",
		),
		Entry(
			"sequence with no parameters",
			"sequence main () {\n    stage a {\n        1 -> out\n    }\n}",
			"sequence main() {\n    stage a {\n        1 -> out\n    }\n}\n",
		),
		Entry(
			"stage with spaces in the parentheses",
			"stage hold(  ) {\n    1 -> out\n}",
			"stage hold() {\n    1 -> out\n}\n",
		),
		Entry(
			"stage with a new line in the parentheses",
			"stage hold(\n) {\n    1 -> out\n}",
			"stage hold() {\n    1 -> out\n}\n",
		),
		Entry(
			"stage with a new line",
			"stage hold\n    (limit f64) {\n    1 -> out\n}",
			"stage hold(limit f64) {\n    1 -> out\n}\n",
		),
	)

	DescribeTable(
		"Flow Node Parens",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"a gap before the paren in a flow is kept",
			"sensor -> filter (50.0) -> out",
			"sensor -> filter (50.0) -> out\n",
		),
		Entry(
			"a gap before the paren of a call in a function is kept",
			"func f() i64 {\n    return twice (2)\n}",
			"func f() i64 {\n    return twice (2)\n}\n",
		),
		Entry(
			"a paren on the next line stays there",
			"sensor -> filter\n(50.0) -> out",
			"sensor -> filter\n(50.0) -> out\n",
		),
		Entry(
			"long input values go multi-line without a trailing comma",
			"status.set(key_or_name=\"lifecycle_press_alarm\", message=\"Pressure stable above 25 PSI\", variant=\"warning\")",
			"status.set(\n    key_or_name=\"lifecycle_press_alarm\",\n    message=\"Pressure stable above 25 PSI\",\n    variant=\"warning\"\n)\n",
		),
	)

	DescribeTable("Stage Body Formatting",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		// Non-empty stage bodies are always multi-line with newline-separated
		// items and no commas, regardless of how the source was laid out.
		Entry("empty stage body stays inline", "stage init(){}", "stage init() {}\n"),
		Entry("single-line source with commas expands to multi-line",
			"stage init() { x := 0, y := 1 }",
			"stage init() {\n    x := 0\n    y := 1\n}\n"),
		Entry("single-line source with trailing comma expands and drops comma",
			"stage init() { x := 0, y := 1, }",
			"stage init() {\n    x := 0\n    y := 1\n}\n"),
		Entry("single item expands to multi-line",
			"stage init(){x:=0}",
			"stage init() {\n    x := 0\n}\n"),
		Entry("flow statement on one line expands to multi-line",
			"stage run(){sensor->output}",
			"stage run() {\n    sensor -> output\n}\n"),
		Entry("multi-line source keeps multi-line, no commas",
			"stage init() {\n    x := 0\n    y := 1\n}",
			"stage init() {\n    x := 0\n    y := 1\n}\n"),
		Entry("multi-line drops user-written commas",
			"stage init() {\n    x := 0,\n    y := 1,\n}",
			"stage init() {\n    x := 0\n    y := 1\n}\n"),
		Entry("multi-line with flow, comma dropped",
			"stage run() {\n    sensor -> output,\n}",
			"stage run() {\n    sensor -> output\n}\n"),
		Entry("trailing comment on last item, no comma",
			"stage init() {\n    x := 0 // setup\n}",
			"stage init() {\n    x := 0 // setup\n}\n"),
		Entry("trailing comment on previously-comma item",
			"stage init() {\n    x := 0, // first\n    y := 1\n}",
			"stage init() {\n    x := 0 // first\n    y := 1\n}\n"),
		Entry("mixed items: assignment, flow, next on separate lines",
			"stage run() {\n    x := 1\n    sensor -> output\n    next done\n}",
			"stage run() {\n    x := 1\n    sensor -> output\n    next done\n}\n"),
		Entry("stage with nested if block, no trailing comma",
			"stage check() {\n    if x > 0 {\n        next success\n    }\n}",
			"stage check() {\n    if x > 0 {\n        next success\n    }\n}\n"),
		Entry(
			"call inputs keep their commas",
			"sequence s() { stage a { control.set_authority(value=220, channel=press_vlv_cmd) } }",
			"sequence s() {\n    stage a {\n        control.set_authority(value=220, channel=press_vlv_cmd)\n    }\n}\n",
		),
		Entry("flow call inputs keep their commas",
			"stage s() { x -> f(a=1, b=2) -> y }",
			"stage s() {\n    x -> f(a=1, b=2) -> y\n}\n"),
	)

	DescribeTable("Reactive Body Round-Trip",
		func(input string) {
			formatted := formatter.Format(input)
			MustSucceed(parser.Parse(formatted))
			Expect(formatter.Format(formatted)).To(Equal(formatted))
		},
		Entry("comma-separated stage body",
			"sequence seq() { stage s { 1 -> a, 1 -> b, 1 -> c } }"),
		Entry(
			"newline-separated stage body",
			"sequence seq() {\n    stage s {\n        1 -> a\n        1 -> b\n        1 -> c\n    }\n}",
		),
		Entry(
			"mixed separators in stage body",
			"sequence seq() {\n    stage s {\n        1 -> a,\n        1 -> b\n        1 -> c\n    }\n}",
		),
		Entry("comma-separated stageless sequence body",
			"sequence main() { 1 -> valve_a, 1 -> valve_b }"),
		Entry("newline-separated stageless sequence body",
			"sequence main() {\n    1 -> valve_a\n    1 -> valve_b\n}"),
		Entry("sequence of stages with commas gets de-commaed",
			"sequence main() { stage a {}, stage b {} }"),
		Entry(
			"transitions in stage",
			"sequence seq() {\n    stage hold {\n        cond1 => next\n        cond2 => next\n    }\n}",
		),
		Entry(
			"call inputs in a stage",
			"sequence s() { stage a { control.set_authority(value=220, channel=press_vlv_cmd) } }",
		),
		Entry("flow call inputs in a stage",
			"stage s() { x -> f(a=1, b=2) -> y }"),
		Entry("call inputs in a stageless sequence",
			"sequence s() { x -> f(a=1, b=2) -> y }"),
		Entry("series literal in a stage", "stage s() { x := [1, 2, 3] }"),
		Entry(
			"bang-bang control docs example",
			`import time

func bang_bang(
    low f64,
    high f64,
) {value f64} u8 {
    on $= false
    if value < low {
        on = true
    } else if value > high {
        on = false
    }
    return u8(on)
}

sequence soak() {
    stage heat {
        tank_temp -> bang_bang(low=48.0, high=52.0) -> heater_cmd
        tank_temp > 80 => next
        time.wait(duration=10min) => next
    }
    0 -> heater_cmd
}

start_cmd == 1 => soak()
`,
		),
		Entry(
			"set_authority docs example",
			`import control

authority 100

sequence fill() {
    stage pressurize {
        control.set_authority(value=220, channel=press_vlv_cmd)
        1 -> press_vlv_cmd
        tank_pt > 300 => next
    }
    stage hold {
        control.set_authority(value=100)
        0 -> press_vlv_cmd
    }
}

start_cmd == 1 => fill()
`,
		),
	)

	DescribeTable("Stageless Sequence Body Formatting",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry("single-line source with commas expands to multi-line",
			"sequence main() { 1 -> a, 1 -> b }",
			"sequence main() {\n    1 -> a\n    1 -> b\n}\n"),
		Entry("single-line source drops trailing comma and expands",
			"sequence main() { 1 -> a, 1 -> b, }",
			"sequence main() {\n    1 -> a\n    1 -> b\n}\n"),
		Entry("multi-line source stays multi-line with no commas",
			"sequence main() {\n    1 -> valve_a\n    1 -> valve_b\n}",
			"sequence main() {\n    1 -> valve_a\n    1 -> valve_b\n}\n"),
		Entry("multi-line drops user-written commas",
			"sequence main() {\n    1 -> valve_a,\n    1 -> valve_b,\n}",
			"sequence main() {\n    1 -> valve_a\n    1 -> valve_b\n}\n"),
		Entry("sequence containing stages expands to multi-line",
			"sequence main() { stage a {} stage b {} }",
			"sequence main() {\n    stage a {}\n    stage b {}\n}\n"),
		Entry("sequence containing stages with commas strips them",
			"sequence main() { stage a {}, stage b {} }",
			"sequence main() {\n    stage a {}\n    stage b {}\n}\n"),
	)

	DescribeTable(
		"Function Parameter Trailing Commas",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"short params stay inline",
			"func foo() {x i32, y f64}{}",
			"func foo() {x i32, y f64} {}\n",
		),
		Entry("empty params no change", "func foo(){}", "func foo() {}\n"),
	)

	DescribeTable(
		"Multi-Output Trailing Commas",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"short outputs stay inline",
			"func foo()(a f64, b f64){return}",
			"func foo() (a f64, b f64) {\n    return\n}\n",
		),
		Entry(
			"single output no parens",
			"func foo() f64{return 0}",
			"func foo() f64 {\n    return 0\n}\n",
		),
	)

	DescribeTable(
		"An item after a closing brace on its line",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected))
		},
		Entry(
			"starts a function on a new line",
			"func a() {} func b() {}",
			"func a() {}\nfunc b() {}\n",
		),
		Entry(
			"starts a sequence on a new line",
			"func a() {} sequence s {}",
			"func a() {}\nsequence s {}\n",
		),
		Entry(
			"starts an exported function on a new line",
			"func a() {} export func b() {}",
			"func a() {}\nexport func b() {}\n",
		),
		Entry(
			"starts a struct on a new line",
			"func a() {} struct t { x f32 }",
			"func a() {}\nstruct t {x f32}\n",
		),
		Entry(
			"starts a flow on a new line",
			"stage s { a -> b } start -> s",
			"stage s {\n    a -> b\n}\nstart -> s\n",
		),
		Entry(
			"starts a statement on a new line",
			"func f() i32 { if true { return 1 } return 2 }",
			"func f() i32 {\n    if true {\n        return 1\n    }\n    return 2\n}\n",
		),
	)

	Describe("Boundary Conditions", func() {
		It("should handle single character", func() {
			input := "x"
			result := formatter.Format(input)
			Expect(result).To(Equal("x\n"))
		})

		It("should handle very long identifier", func() {
			longName := "x" + strings.Repeat("a", 100)
			input := longName + " := 1"
			result := formatter.Format(input)
			Expect(result).To(ContainSubstring(longName))
			Expect(result).To(ContainSubstring(":= 1"))
		})

		It("should handle deeply nested structures (10 levels)", func() {
			input := "func a(){func b(){func c(){func d(){func e(){func f(){func g(){func h(){func i(){func j(){}}}}}}}}}}"
			result := formatter.Format(input)
			Expect(result).To(ContainSubstring("func a()"))
			Expect(result).To(ContainSubstring("func j()"))
		})

		It("should handle file with only comments gracefully", func() {
			input := "// comment 1\n// comment 2\n/* multi\nline */"
			Expect(formatter.Format(input)).To(Equal(input + "\n"))
		})

		It("should handle large file with many statements", func() {
			var input strings.Builder
			for range 100 {
				input.WriteString("x := 1\n")
			}
			result := formatter.Format(input.String())
			Expect(result).To(Equal(input.String()))
		})
	})

	DescribeTable(
		"Comment Edge Cases",
		func(input, shouldContain string) {
			result := formatter.Format(input)
			Expect(result).To(ContainSubstring(shouldContain))
		},
		Entry(
			"comment on its own line before code",
			"/* comment */\nx := 1",
			"/* comment */",
		),
		Entry("empty single-line comment", "//\nx := 1", "//"),
		Entry("empty multi-line comment", "/**/\nx := 1", "/**/"),
		Entry(
			"comment with special characters",
			"// @#$%^&*()_+\nx := 1",
			"// @#$%^&*()_+",
		),
		Entry(
			"multiple trailing comments - first",
			"x := 1 // first\ny := 2 // second",
			"// first",
		),
		Entry(
			"multiple trailing comments - second",
			"x := 1 // first\ny := 2 // second",
			"// second",
		),
		Entry("multi sequential line comments",
			"x := 1 // first\n// second\n// third\ny := 2", "// second\n// third"),
	)

	DescribeTable(
		"FormatRange Edge Cases",
		func(input string, startLine, endLine int, check func(string)) {
			result := formatter.FormatRange(input, startLine, endLine)
			check(result)
		},
		Entry(
			"formatting first line only",
			"x:=1\ny := 2\nz := 3",
			0,
			0,
			func(r string) {
				Expect(r).To(ContainSubstring("x := 1"))
				Expect(r).To(ContainSubstring("y := 2"))
			},
		),
		Entry(
			"formatting last line only",
			"x := 1\ny := 2\nz:=3",
			2,
			2,
			func(r string) {
				Expect(r).To(ContainSubstring("z := 3"))
			},
		),
		Entry("negative start line", "x := 1\ny := 2", -1, 1, func(r string) {
			Expect(r).To(Equal("x := 1\ny := 2"))
		}),
		Entry("start > end", "x := 1\ny := 2", 1, 0, func(r string) {
			Expect(r).To(Equal("x := 1\ny := 2"))
		}),
		Entry("entire file range", "x:=1\ny:=2\nz:=3", 0, 2, func(r string) {
			Expect(r).To(ContainSubstring("x := 1"))
			Expect(r).To(ContainSubstring("y := 2"))
			Expect(r).To(ContainSubstring("z := 3"))
		}),
	)
})
