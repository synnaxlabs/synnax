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
