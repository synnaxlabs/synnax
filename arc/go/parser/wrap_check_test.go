// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/x/diagnostics"
	"go.lsp.dev/protocol"
)

func checkRange(sl, sc, el, ec uint32) protocol.Range {
	return protocol.Range{
		Start: protocol.Position{Line: sl, Character: sc},
		End:   protocol.Position{Line: el, Character: ec},
	}
}

func checkPos(l, c uint32) protocol.Position {
	return protocol.Position{Line: l, Character: c}
}

var _ = Describe("Check: a block that WrapBlock wraps", func() {
	DescribeTable("Should parse a body whose last line ends in a comment",
		func(body string) {
			Expect(parser.ParseBlock(parser.WrapBlock(body))).ToNot(BeNil())
		},
		Entry("a line comment", "x := 1 // c"),
		Entry("a line comment after a CRLF line end", "a := 1\r\nb := 2 // c"),
		Entry("a line comment and a CRLF line end", "x := 1 // c\r\n"),
		Entry("a line comment and a CR", "x := 1 // c\r"),
		Entry("a closed block comment", "x := 1 /* c */"),
		Entry("a block comment over two lines", "x := 1 /* a\n b */"),
		Entry("comments only", "// only\n// comments"),
		Entry("no text", ""),
		Entry("spaces only", "   "),
		Entry("line ends only", "\t\r\n"),
	)

	DescribeTable(
		"Should give each error its range in the body",
		func(body string, ranges ...protocol.Range) {
			_, diags := parser.ParseBlock(parser.WrapBlock(body))
			Expect(diags).To(HaveValue(HaveLen(len(ranges))))
			got := make([]protocol.Range, 0, len(*diags))
			for _, d := range *parser.UnwrapDiagnostics(diags, body) {
				got = append(got, d.Range)
			}
			Expect(got).To(Equal(ranges))
		},
		Entry(
			"a block comment open on the last line",
			"x /* c",
			checkRange(0, 3, 0, 4),
		),
		Entry("an error on the first line", "x := )", checkRange(0, 5, 0, 6)),
		Entry("an error on the last line", "x := 1\ny := )", checkRange(1, 5, 1, 6)),
		Entry(
			"an error on the brace line of one line",
			"x +",
			checkRange(0, 3, 0, 3),
		),
		Entry(
			"an error on the brace line after a last line end",
			"x := (1\n",
			checkRange(1, 0, 1, 0),
		),
		Entry(
			"multi-byte characters before an error on the first line",
			"x := \"é😀\" )",
			checkRange(0, 10, 0, 11),
		),
		Entry(
			"multi-byte characters before an error on the last line",
			"x := 1\n\"é😀\" )",
			checkRange(1, 5, 1, 6),
		),
		Entry(
			"multi-byte characters on a last line whose error is on the brace line",
			"x := 1 + // é😀",
			checkRange(0, 14, 0, 14),
		),
		Entry(
			"multi-byte characters on the last of two lines and the brace line",
			"a := 1\nb := \"é😀\" +",
			checkRange(1, 11, 1, 11),
		),
	)

	DescribeTable(
		"Should describe an error at the end of a body in the words of the body",
		func(body, message string, want protocol.Range) {
			_, diags := parser.ParseBody(body)
			Expect(diags).To(HaveValue(HaveLen(1)))
			d := (*parser.UnwrapDiagnostics(diags, body))[0]
			Expect(d.Message).To(Equal("syntax error: " + message))
			Expect(d.Range).To(Equal(want))
		},
		Entry("an operator", "return a +", "the expression ends after '+'",
			checkRange(0, 10, 0, 10)),
		Entry("a prefix operator", "return -", "the expression ends after '-'",
			checkRange(0, 8, 0, 8)),
		Entry("an operator on a later line", "a := 1\nreturn a and",
			"the expression ends after 'and'", checkRange(1, 12, 1, 12)),
		Entry("an operator before a comment and line ends", "return a + // c\n\n",
			"the expression ends after '+'", checkRange(0, 10, 0, 10)),
		Entry("an operator after multi-byte characters", `return "é😀" +`,
			"the expression ends after '+'", checkRange(0, 13, 0, 13)),
		Entry("an operator after a duration", "return 1ms +",
			"the expression ends after '+'", checkRange(0, 12, 0, 12)),
		Entry("a declaration with no value", "x :=",
			"the expression ends after ':='", checkRange(0, 4, 0, 4)),
		Entry("a name that ends in a dot", "return a.",
			"the expression ends after '.'", checkRange(0, 9, 0, 9)),
		Entry("an open call", "return f(", "the expression ends after '('",
			checkRange(0, 9, 0, 9)),
		Entry("an open index", "return a[", "the expression ends after '['",
			checkRange(0, 9, 0, 9)),
		Entry("an open parenthesis", "x := (1", "missing ')' after '1'",
			checkRange(0, 7, 0, 7)),
		Entry("an open list", "return [1, 2", "missing ']' after '2'",
			checkRange(0, 12, 0, 12)),
		Entry("a condition with no block", "if a", "missing '{' after 'a'",
			checkRange(0, 4, 0, 4)),
		Entry("an open block", "if a {", "missing '}' after '{'",
			checkRange(0, 6, 0, 6)),
		Entry("an operator in an open block", "if a {\n  x := 1 +",
			"the expression ends after '+'", checkRange(1, 10, 1, 10)),
		Entry("an else with no block", "if a {\nx := 1\n} else",
			"the expression ends after 'else'", checkRange(2, 6, 2, 6)),
		Entry("a closing brace of the body", "if a {\n x := 1 +\n}",
			"mismatched input '}'", checkRange(2, 0, 2, 1)),
		Entry("a closing brace with no block", "return 1 }",
			"extraneous input '}'", checkRange(0, 9, 0, 10)),
		Entry("text after a closing brace with no block", "return 1 } x",
			"extraneous input '}'", checkRange(0, 9, 0, 10)),
	)

	It("Should name the closing brace of an Arc program", func() {
		Expect(parser.Parse("func f() f64 {\n    return 1.0 +\n}")).Error().To(
			MatchError(ContainSubstring("mismatched input '}'")),
		)
	})

	DescribeTable(
		"Should move a position in the wrapped block to its place in the body",
		func(body string, pos, want protocol.Position) {
			Expect(parser.UnwrapPosition(pos, body)).To(Equal(want))
		},
		Entry("the opening brace", "ab\ncd", checkPos(0, 0), checkPos(0, 0)),
		Entry("the first character", "ab\ncd", checkPos(0, 1), checkPos(0, 0)),
		Entry("the end of the first line", "ab\ncd", checkPos(0, 3), checkPos(0, 2)),
		Entry("a later line", "ab\ncd", checkPos(1, 2), checkPos(1, 2)),
		Entry("the closing brace", "ab\ncd", checkPos(2, 0), checkPos(1, 2)),
		Entry("past the closing brace", "ab\ncd", checkPos(2, 1), checkPos(1, 2)),
		Entry("the closing brace after multi-byte characters", "é😀", checkPos(1, 0),
			checkPos(0, 2)),
		Entry("the closing brace of no text", "", checkPos(1, 0), checkPos(0, 0)),
		Entry("the closing brace after a last line end", "ab\n", checkPos(2, 0),
			checkPos(1, 0)),
	)

	It("Should move the range of each note and each fix, in place", func() {
		diags := &diagnostics.Diagnostics{{
			Message: "m",
			Range:   checkRange(0, 1, 2, 1),
			Notes: []protocol.DiagnosticRelatedInformation{{
				Location: protocol.Location{Range: checkRange(0, 2, 0, 3)},
				Message:  "n",
			}},
			Fixes: []diagnostics.Fix{
				{
					Title: "f",
					Edits: []protocol.TextEdit{
						{Range: checkRange(2, 0, 2, 0), NewText: "x"},
					},
				},
			},
		}}
		Expect(parser.UnwrapDiagnostics(diags, "ab\ncd")).To(BeIdenticalTo(diags))
		d := (*diags)[0]
		Expect(d.Range).To(Equal(checkRange(0, 0, 1, 2)))
		Expect(d.Notes[0].Location.Range).To(Equal(checkRange(0, 1, 0, 2)))
		Expect(d.Fixes[0].Edits[0].Range).To(Equal(checkRange(1, 2, 1, 2)))
	})
})
