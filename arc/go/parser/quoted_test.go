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

var _ = Describe("Quoted paths", func() {
	primaryName := func(src string) parser.Name {
		GinkgoHelper()
		return parser.PrimaryName(
			parser.GetPrimaryExpression(MustSucceed(parser.ParseExpression(src))),
		)
	}
	quoted := func(path string) parser.Name {
		return parser.Name{Head: path, Quoted: true}
	}

	DescribeTable("Should read the whole path in an expression",
		func(src, path string) {
			n := primaryName(src)
			Expect(n).To(Equal(quoted(path)))
			Expect(n.String()).To(Equal(path))
		},
		Entry("a dash", `'pt-01'`, "pt-01"),
		Entry("folders", `'stand_a.Stand A.pt-01'`, "stand_a.Stand A.pt-01"),
		Entry("an identifier", `'pt_01'`, "pt_01"),
		Entry("a keyword", `'if.return'`, "if.return"),
		Entry("only digits", `'2024'`, "2024"),
		Entry("the start of a comment", `'a//b /* c'`, "a//b /* c"),
		Entry("a double quote and a backtick", "'5\" `x`'", "5\" `x`"),
		Entry("an escaped quote", `'it\'s'`, "it's"),
		Entry("an escaped quote at each end", `'\'a\''`, "'a'"),
		Entry("an escaped backslash", `'a\\b'`, `a\b`),
		Entry("an escaped backslash before an escaped quote", `'a\\\'b'`, `a\'b`),
		Entry("an escaped backslash at the end", `'a\\'`, `a\`),
		Entry("an escaped line feed", `'a\nb'`, "a\nb"),
		Entry("an escaped carriage return", `'a\rb'`, "a\rb"),
		Entry("an escaped backslash before an n", `'a\\nb'`, `a\nb`),
		Entry("decomposed text, in NFC", "'e\u0301'", "\u00e9"),
	)

	It("Should read a path at each flow node", func() {
		prog := MustSucceed(parser.Parse("'Stand A.pt-01' -> 'valve-cmd'"))
		nodes := prog.AllTopLevelItem()[0].FlowStatement().AllFlowNode()
		Expect(parser.IdentifierName(nodes[0].Identifier())).
			To(Equal(quoted("Stand A.pt-01")))
		Expect(parser.IdentifierName(nodes[1].Identifier())).
			To(Equal(quoted("valve-cmd")))
	})

	DescribeTable("Should read a path at an assignment target",
		func(src string) {
			stmt := MustSucceed(parser.ParseStatement(src))
			Expect(parser.AssignmentName(stmt.Assignment())).
				To(Equal(quoted("valve-cmd")))
		},
		Entry("an assignment", "'valve-cmd' = 1"),
		Entry("a compound assignment", "'valve-cmd' += 1"),
		Entry("an indexed assignment", "'valve-cmd'[0] = 1"),
		Entry("an indexed compound assignment", "'valve-cmd'[0] += 1"),
	)

	It("Should read a path at an authority entry", func() {
		prog := MustSucceed(parser.Parse("authority ('valve-cmd' 200 other 100)"))
		entries := prog.AllTopLevelItem()[0].AuthorityBlock().AllAuthorityEntry()
		Expect(parser.AuthorityEntryName(entries[0])).To(Equal(quoted("valve-cmd")))
		Expect(parser.AuthorityEntryName(entries[1])).
			To(Equal(parser.Name{Head: "other"}))
	})

	It("Should read two paths and the operator between them", func() {
		expr := MustSucceed(parser.ParseExpression("'pt-01'-'pt-02'"))
		names := parser.CollectNamedPrimaries(expr, nil)
		Expect(names).To(HaveLen(2))
		Expect(parser.PrimaryName(names[0])).To(Equal(quoted("pt-01")))
		Expect(parser.PrimaryName(names[1])).To(Equal(quoted("pt-02")))
	})

	It("Should tell a quoted path from the bare name with the same text", func() {
		expr := MustSucceed(parser.ParseExpression("'pt' + pt"))
		Expect(parser.CollectNamedPrimaries(expr, nil)).To(HaveLen(2))
	})

	DescribeTable("Should mark a path that a call follows",
		func(src string, callee bool) {
			Expect(primaryName(src).Callee).To(Equal(callee))
		},
		Entry("a call", "'pt-01'(1)", true),
		Entry("an index", "'pt-01'[0]", false),
	)

	It("Should parse a call of a path at a flow node as an expression", func() {
		prog := MustSucceed(parser.Parse("trig -> 'pt-01'(1) -> out"))
		node := prog.AllTopLevelItem()[0].FlowStatement().AllFlowNode()[1]
		Expect(node.Function()).To(BeNil())
		name, call := parser.ExpressionCall(node.Expression())
		Expect(name.Quoted).To(BeTrue())
		Expect(call).ToNot(BeNil())
	})

	DescribeTable("Should leave a single quote alone in other text",
		func(src string) { MustSucceed(parser.Parse(src)) },
		Entry("a string", `x := "it's"`),
		Entry("a format string", `x := f"it's {1}"`),
		Entry("a string over two lines", "x := `it's\n'a'`"),
		Entry("a line comment", "x := 1 // it's"),
		Entry("a block comment", "x := 1 /* it's\n 'a */"),
	)

	DescribeTable("Should refuse text that is not a path",
		func(src, message string) {
			Expect(parser.Parse(src)).Error().To(MatchError(ContainSubstring(message)))
		},
		Entry("a quote that does not close", "x := 'pt-01",
			"token recognition error at: ''pt-01'"),
		Entry("a line feed", "x := 'pt\n01'", "token recognition error at: ''pt"),
		Entry("a carriage return", "x := 'pt\r01'", "token recognition error at: ''pt"),
		Entry("another escape", `x := 'pt\t01'`,
			`token recognition error at: ''pt\t'`),
		Entry("no text", "x := ''", "token recognition error at: '''"),
	)

	DescribeTable("Should refuse a path where the program declares a name",
		func(src string) {
			Expect(parser.Parse(src)).Error().
				To(MatchError(ContainSubstring("syntax error")))
		},
		Entry("a variable", "'x' := 1"),
		Entry("a stateful variable", "'x' $= 1"),
		Entry("a function", "func 'f'() {}"),
		Entry("an input", "func f('x' f64) {}"),
		Entry("a sequence", "sequence 'main' {}"),
		Entry("a stage", "sequence main { stage 'a' {} }"),
		Entry("an import alias", "import (math as 'm')"),
		Entry("a segment of a bare path", "x := stand.'pt-01'"),
	)

	DescribeTable("QuotePath should write text that reads back as the path",
		func(path, text string) {
			Expect(parser.QuotePath(path)).To(Equal(text))
			Expect(primaryName(text)).To(Equal(quoted(path)))
		},
		Entry("a dash", "pt-01", `'pt-01'`),
		Entry("folders", "stand_a.Stand A.pt-01", `'stand_a.Stand A.pt-01'`),
		Entry("a quote", "it's", `'it\'s'`),
		Entry("a backslash", `a\b`, `'a\\b'`),
		Entry("a backslash before a quote", `\'`, `'\\\''`),
		Entry("a line feed", "a\nb", `'a\nb'`),
		Entry("a carriage return", "a\rb", `'a\rb'`),
		Entry("a backslash before an n", `a\nb`, `'a\\nb'`),
		Entry("braces and a colon", "a}b:c", `'a}b:c'`),
	)

	DescribeTable("Should tell a bare, a dotted, and a quoted name apart",
		func(src string, bare, dotted bool) {
			n := primaryName(src)
			Expect(n.Bare()).To(Equal(bare))
			Expect(n.Dotted()).To(Equal(dotted))
		},
		Entry("bare", "pt_01", true, false),
		Entry("dotted", "stand.pt_01", false, true),
		Entry("quoted", "'pt_01'", false, false),
		Entry("quoted with folders", "'stand.pt_01'", false, false),
	)

	DescribeTable("Text should give the text that reads as the name",
		func(src string) {
			Expect(primaryName(src).Text()).To(Equal(src))
		},
		Entry("bare", "pt_01"),
		Entry("dotted", "stand.pt_01"),
		Entry("quoted", "'pt_01'"),
		Entry("quoted with an escape", `'Stand A.it\'s'`),
	)
})
