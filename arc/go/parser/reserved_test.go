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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/validate"
	"go.lsp.dev/protocol"
)

var _ = Describe("Reserved words as names", func() {
	const quoteHint = "to name a channel, write 'struct'"

	// parse returns the message and the notes of each error of source.
	parse := func(source string) (messages, notes []string) {
		GinkgoHelper()
		_, diags := parser.Parse(source)
		if diags == nil {
			return nil, nil
		}
		for _, d := range *diags {
			messages = append(messages, d.Message)
			for _, n := range d.Notes {
				notes = append(notes, n.Message)
			}
		}
		return messages, notes
	}
	reserved := func(word string) string {
		return "syntax error: '" + word + "' is a reserved word and cannot be a name"
	}

	It("Should have no keyword that can be the handle of a channel", func() {
		var words []string
		for _, literal := range parser.NewArcLexer(nil).LiteralNames {
			word := strings.Trim(literal, "'")
			if !validate.IsIdentifier(word) {
				continue
			}
			words = append(words, word)
			Expect(handle.Check(word)).To(MatchError(validate.ErrValidation), word)
		}
		Expect(words).To(ContainElements("func", "stage", "f64"))
	})

	DescribeTable("Should say that struct is reserved as the name of",
		func(source string) {
			messages, notes := parse(source)
			Expect(messages).To(Equal([]string{reserved("struct")}))
			Expect(notes).To(BeEmpty())
		},
		Entry("a variable", "struct := 5\n"),
		Entry("a variable with a type", "struct f64 := 5\n"),
		Entry("an exported variable", "export struct := 5\n"),
		Entry("a variable of a function", "func f() {\n    struct := 5\n}"),
		Entry("a stateful variable", "func f() {\n    struct $= 5\n}"),
		Entry("a loop variable", "func f() {\n    for struct := range(3) {\n    }\n}"),
		Entry("the second loop variable",
			"func f() {\n    for i, struct := [1, 2] {\n    }\n}"),
		Entry("a function", "func struct() {\n}"),
		Entry("a parameter", "func f(struct f64) {\n}"),
		Entry("the second parameter", "func f(a f64, struct f64) {\n}"),
		Entry("a trigger", "func f() {struct f64} {\n}"),
		Entry("an output", "func f() (struct f64) {\n}"),
		Entry("a named argument", "trig -> f(struct = 1)"),
		Entry("a stage", "stage struct {\n}"),
		Entry("a stage of a sequence", "sequence main {\n    stage struct {\n    }\n}"),
		Entry("a sequence", "sequence struct {\n}"),
		Entry("a parameter of a stage", "stage hold(struct f64) {\n}"),
		Entry("a struct", "struct struct {\n    a f64\n}"),
		Entry("a field", "struct tank {\n    struct f64\n}"),
		Entry("a field of a value", "tank_a := tank{struct = 1}"),
		Entry("a module", "import struct\n"),
		Entry("a module alias", "import a as struct\n"),
		Entry("a call", "trig => struct()"),
	)

	DescribeTable("Should say how to name a channel struct as",
		func(source string) {
			messages, notes := parse(source)
			Expect(messages).To(Equal([]string{reserved("struct")}))
			Expect(notes).To(Equal([]string{quoteHint}))
		},
		Entry("the source of a flow", "struct -> out\n"),
		Entry("the target of a flow", "trig -> struct\n"),
		Entry("a value", "x := struct\n"),
		Entry("an operand", "x := struct + 1\n"),
		Entry("an entry of an authority block", "authority (\n    struct 5\n)"),
		Entry("an argument on its own line", "x := f(\n    struct\n)"),
	)

	DescribeTable("Should report each other reserved word that is a name",
		func(word string) {
			messages, _ := parse(word + " := 5\n")
			Expect(messages).To(Equal([]string{reserved(word)}))
		},
		Entry("stage", "stage"),
		Entry("sequence", "sequence"),
		Entry("next", "next"),
		Entry("func", "func"),
		Entry("import", "import"),
		Entry("export", "export"),
		Entry("as", "as"),
		Entry("authority", "authority"),
		Entry("for", "for"),
		Entry("if", "if"),
		Entry("return", "return"),
		Entry("and", "and"),
		Entry("true", "true"),
		Entry("chan", "chan"),
		Entry("series", "series"),
		Entry("i8", "i8"),
	)

	It("Should report each use of a reserved word, at the word", func() {
		_, diags := parser.Parse("struct := 5\nstruct tank {\n    a f64\n}\n" +
			"func f(struct f64, stage f64) {\n}")
		Expect(*diags).To(HaveLen(3))
		at := func(line, start, end uint32) protocol.Range {
			return protocol.Range{
				Start: protocol.Position{Line: line, Character: start},
				End:   protocol.Position{Line: line, Character: end},
			}
		}
		Expect((*diags)[0].Range).To(Equal(at(0, 0, 6)))
		Expect((*diags)[1].Range).To(Equal(at(4, 7, 13)))
		Expect((*diags)[2].Range).To(Equal(at(4, 19, 24)))
	})

	It("Should report the reserved word before a syntax error on a later line", func() {
		messages, _ := parse("struct := 5\nx := (1 + 2\n")
		Expect(messages).To(Equal([]string{reserved("struct")}))
	})

	DescribeTable("Should report a reserved word when a later line is not complete",
		func(source string) {
			messages, _ := parse(source)
			Expect(messages).To(Equal([]string{reserved("struct")}))
		},
		Entry("a variable", "func f() {\n    struct := 1\n    x := 1 +\n}"),
		Entry("a top-level variable", "struct := 1\nx := 1 +\n"),
		Entry("a parameter", "func f(struct f64) {\n    x := 1 +\n}"),
		Entry("a loop variable",
			"func f() {\n    for i, struct := [1, 2] {\n    }\n    x := 1 +\n}"),
	)

	DescribeTable("Should report a type word that starts a line of a list",
		func(source, word string) {
			messages, _ := parse(source)
			Expect(messages).To(Equal([]string{reserved(word)}))
		},
		Entry("a parameter", "func f(\n    a f64,\n    series f64,\n) {\n}", "series"),
		Entry("a field", "struct tank {\n    a f64,\n    chan f64,\n}", "chan"),
	)

	It("Should stop after 10 reserved words", func() {
		messages, _ := parse(strings.Repeat("struct := 5\n", 20))
		Expect(messages).To(HaveLen(10))
	})

	It("Should stop after 10 reserved words on one line", func() {
		messages, _ := parse(
			"func f(" + strings.Repeat("struct f64, ", 11) + "x f64) {\n}",
		)
		Expect(messages).To(HaveLen(10))
	})

	DescribeTable(
		"Should find a reserved word that starts a line of a list",
		func(source string) {
			messages, _ := parse(source)
			Expect(messages).To(Equal([]string{reserved("struct")}))
		},
		Entry("a parameter", "func f(\n    a f64,\n    struct f64,\n) {\n}"),
		Entry("a parameter that takes a struct",
			"func f(\n    a f64,\n    struct tank,\n) {\n}"),
		Entry("a module", "import (\n    math\n    struct\n)"),
		Entry(
			"a field of a struct",
			"struct tank {\n    a f64,\n    struct chan f64,\n}",
		),
		Entry("a field of a value", "tank_a := tank{\n    a = 1,\n    struct = 1,\n}"),
		Entry("a key of a routing table",
			"a -> select() -> {\n    true: b,\n    struct: c,\n}"),
	)

	It("Should place the error of an expression in its enclosing source", func() {
		_, diags := parser.ParseExpressionAt("a + struct", func(i int) (int, int) {
			Expect(i).To(BeNumerically("<=", 10))
			return 3, 7 + i
		})
		Expect(*diags).To(HaveLen(1))
		Expect((*diags)[0].Range.Start).
			To(Equal(protocol.Position{Line: 2, Character: 11}))
	})

	DescribeTable("Should keep the syntax error of a keyword that is not a name",
		func(source, want string) {
			messages, _ := parse(source)
			Expect(messages).ToNot(BeEmpty())
			Expect(messages[0]).To(ContainSubstring(want))
		},
		Entry("a struct with no name yet", "struct\n", "mismatched input '<EOF>'"),
		Entry("a struct with no name", "struct {\n    a f64\n}", "input '{'"),
		Entry("an operator with no operand", "x := not", "mismatched input '<EOF>'"),
		Entry(
			"a stage with no body at the end of a block",
			"sequence main {\n    stage a {\n        x -> stage\n    }\n}",
			"no viable alternative",
		),
		Entry("a stage with no body before a flow", "stage\na -> b\n", "input"),
		Entry("a return after a line with no operand",
			"func f(x f64) f64 {\n    y := x *\n    return y\n}", "input 'return'"),
		Entry("a return of a cast after a line with no operand",
			"func f(x i64) f64 {\n    y := x *\n    return f64(x)\n}",
			"input 'return'"),
		Entry("a break after a line with no operand",
			"func f(x f64) {\n    for {\n        y := x +\n        break\n    }\n}",
			"input 'break'"),
		Entry("a return of a negative number after a call with no end",
			"func f(x f64) f64 {\n    y := g(\n    return -1\n}", "input"),
		Entry("an export after a line with no operand",
			"x := 1 +\nexport y := 2\n", "input 'export'"),
		Entry("a return of a number with no second operand",
			"func f() i64 {\n    return 1 +\n}", "input '1'"),
		Entry("a return of a number before a line",
			"func f() {\n    return 1 +\n    y := 2\n}", "input '1'"),
		Entry("a return of a number and a call with no end",
			"func f() i64 {\n    return 1 + g(2,\n}", "input '1'"),
		Entry("an if at the top level", "if x > 1 {\n}", "input 'if'"),
		Entry("an if with parentheses at the top level",
			"if(x > 1) {\n}", "input 'if'"),
		Entry("a loop at the top level", "for i := range(3) {\n}", "input 'for'"),
		Entry("a return at the top level", "return 5\n", "input 'return'"),
		Entry("a break at the top level", "break\na -> b\n", "input 'break'"),
	)

	It("Should keep the hint for a path that has a reserved word", func() {
		messages, notes := parse("plant.struct -> out\n")
		Expect(messages[0]).To(ContainSubstring("no viable alternative"))
		Expect(notes).To(ContainElement("to name a channel, write 'plant.struct'"))
	})
})
