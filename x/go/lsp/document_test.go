// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lsp_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/lsp"
	"go.lsp.dev/protocol"
)

func dashedWordChars(line string) []bool {
	marks := lsp.DefaultWordChars(line)
	for i := range len(line) {
		marks[i] = marks[i] || line[i] == '-'
	}
	return marks
}

var _ = Describe("Document", func() {
	DescribeTable(
		"CharacterToByte",
		func(line string, character uint32, expected int) {
			Expect(lsp.CharacterToByte(line, character)).To(Equal(expected))
		},
		Entry("an ASCII column", "abc", uint32(2), 2),
		Entry("a column after a two-byte rune", "°C", uint32(1), 2),
		Entry("a column after a surrogate pair", "😀x", uint32(2), 4),
		Entry("a column past the line end", "hi", uint32(5), 2),
	)

	Describe("PositionToOffset", func() {
		It("Should convert a position on the first line", func() {
			Expect(
				lsp.PositionToOffset("hello", protocol.Position{Line: 0, Character: 3}),
			).To(Equal(3))
		})

		It("Should convert a position on a subsequent line", func() {
			content := "hello\nworld"
			Expect(
				lsp.PositionToOffset(content, protocol.Position{Line: 1, Character: 2}),
			).To(Equal(8))
		})

		It("Should clamp beyond-content positions to content length", func() {
			Expect(
				lsp.PositionToOffset("hi", protocol.Position{Line: 5, Character: 0}),
			).To(Equal(2))
		})

		It("Should clamp character beyond line length", func() {
			Expect(
				lsp.PositionToOffset("hi", protocol.Position{Line: 0, Character: 100}),
			).To(Equal(2))
		})

		It("Should count characters in UTF-16 code units", func() {
			Expect(
				lsp.PositionToOffset("é = x", protocol.Position{Line: 0, Character: 2}),
			).To(Equal(3))
		})

		It("Should count a character outside the BMP as two code units", func() {
			Expect(
				lsp.PositionToOffset("😀x", protocol.Position{Line: 0, Character: 2}),
			).To(Equal(4))
		})

		It("Should clamp a character past the line end to the line end", func() {
			Expect(
				lsp.PositionToOffset(
					"hi\nthere",
					protocol.Position{Line: 0, Character: 5},
				),
			).To(Equal(2))
		})

		It("Should clamp a character past a CRLF line end before the CR", func() {
			Expect(
				lsp.PositionToOffset(
					"hi\r\nthere",
					protocol.Position{Line: 0, Character: 5},
				),
			).To(Equal(2))
		})

		It("Should return 0 for position at start", func() {
			Expect(
				lsp.PositionToOffset("hello", protocol.Position{Line: 0, Character: 0}),
			).To(Equal(0))
		})

		It("Should handle empty content", func() {
			Expect(
				lsp.PositionToOffset("", protocol.Position{Line: 0, Character: 0}),
			).To(Equal(0))
		})

		It("Should handle multi-line content with later line", func() {
			content := "line1\nline2\nline3"
			Expect(
				lsp.PositionToOffset(content, protocol.Position{Line: 2, Character: 2}),
			).To(Equal(14))
		})
	})

	Describe("ApplyIncrementalChange", func() {
		It("Should apply a single edit", func() {
			content := "hello world"
			change := &protocol.TextDocumentContentChangePartial{
				Range: protocol.Range{
					Start: protocol.Position{Line: 0, Character: 6},
					End:   protocol.Position{Line: 0, Character: 11},
				},
				Text: "there",
			}
			Expect(lsp.ApplyIncrementalChange(content, change)).To(Equal("hello there"))
		})

		It("Should apply an insertion", func() {
			content := "helloworld"
			change := &protocol.TextDocumentContentChangePartial{
				Range: protocol.Range{
					Start: protocol.Position{Line: 0, Character: 5},
					End:   protocol.Position{Line: 0, Character: 5},
				},
				Text: " ",
			}
			Expect(lsp.ApplyIncrementalChange(content, change)).To(Equal("hello world"))
		})

		It("Should apply a deletion", func() {
			content := "hello world"
			change := &protocol.TextDocumentContentChangePartial{
				Range: protocol.Range{
					Start: protocol.Position{Line: 0, Character: 5},
					End:   protocol.Position{Line: 0, Character: 6},
				},
				Text: "",
			}
			Expect(lsp.ApplyIncrementalChange(content, change)).To(Equal("helloworld"))
		})

		It("Should apply a multi-line edit", func() {
			content := "line1\nline2\nline3"
			change := &protocol.TextDocumentContentChangePartial{
				Range: protocol.Range{
					Start: protocol.Position{Line: 1, Character: 0},
					End:   protocol.Position{Line: 1, Character: 5},
				},
				Text: "replaced",
			}
			Expect(
				lsp.ApplyIncrementalChange(content, change),
			).To(Equal("line1\nreplaced\nline3"))
		})

		It("Should handle empty document", func() {
			change := &protocol.TextDocumentContentChangePartial{
				Range: protocol.Range{
					Start: protocol.Position{Line: 0, Character: 0},
					End:   protocol.Position{Line: 0, Character: 0},
				},
				Text: "new content",
			}
			Expect(lsp.ApplyIncrementalChange("", change)).To(Equal("new content"))
		})

		It("Should apply an insertion after a non-ASCII character", func() {
			change := &protocol.TextDocumentContentChangePartial{
				Range: protocol.Range{
					Start: protocol.Position{Line: 0, Character: 3},
					End:   protocol.Position{Line: 0, Character: 3},
				},
				Text: "!",
			}
			Expect(lsp.ApplyIncrementalChange("°C x", change)).To(Equal("°C !x"))
		})

		It("Should handle cross-line replacement", func() {
			content := "line1\nline2\nline3"
			change := &protocol.TextDocumentContentChangePartial{
				Range: protocol.Range{
					Start: protocol.Position{Line: 0, Character: 3},
					End:   protocol.Position{Line: 2, Character: 2},
				},
				Text: "X",
			}
			Expect(lsp.ApplyIncrementalChange(content, change)).To(Equal("linXne3"))
		})
	})

	Describe("GetLine", func() {
		It("Should return the requested line", func() {
			line, ok := lsp.GetLine("first\nsecond\nthird", 1)
			Expect(ok).To(BeTrue())
			Expect(line).To(Equal("second"))
		})

		It("Should normalize Windows-style endings", func() {
			line, ok := lsp.GetLine("a\r\nb\r\nc", 1)
			Expect(ok).To(BeTrue())
			Expect(line).To(Equal("b"))
		})

		It("Should return false for out-of-bounds line", func() {
			_, ok := lsp.GetLine("hello", 5)
			Expect(ok).To(BeFalse())
		})
	})

	Describe("DefaultWordChars", func() {
		It("Should accept alphanumeric characters", func() {
			Expect(lsp.DefaultWordChars("a")[0]).To(BeTrue())
			Expect(lsp.DefaultWordChars("Z")[0]).To(BeTrue())
			Expect(lsp.DefaultWordChars("5")[0]).To(BeTrue())
		})

		It("Should accept underscores", func() {
			Expect(lsp.DefaultWordChars("_")[0]).To(BeTrue())
		})

		It("Should reject special characters", func() {
			Expect(lsp.DefaultWordChars(" ")[0]).To(BeFalse())
			Expect(lsp.DefaultWordChars("+")[0]).To(BeFalse())
			Expect(lsp.DefaultWordChars(".")[0]).To(BeFalse())
		})
	})

	Describe("GetWordAtPosition", func() {
		It("Should extract a word in the middle of a line", func() {
			Expect(
				lsp.GetWordAtPosition(
					"hello world",
					protocol.Position{Line: 0, Character: 7},
					lsp.DefaultWordChars,
				),
			).To(Equal("world"))
		})

		It("Should extract a word at the beginning of a line", func() {
			Expect(
				lsp.GetWordAtPosition(
					"hello world",
					protocol.Position{Line: 0, Character: 0},
					lsp.DefaultWordChars,
				),
			).To(Equal("hello"))
		})

		It("Should extract a word that ends at the cursor at the line end", func() {
			Expect(
				lsp.GetWordAtPosition(
					"x := hello",
					protocol.Position{Line: 0, Character: 10},
					lsp.DefaultWordChars,
				),
			).To(Equal("hello"))
		})

		It("Should extract a word that ends at the cursor before a CRLF", func() {
			Expect(
				lsp.GetWordAtPosition(
					"°C temp\r\nnext",
					protocol.Position{Line: 0, Character: 7},
					lsp.DefaultWordChars,
				),
			).To(Equal("temp"))
		})

		It("Should return empty for position beyond line", func() {
			Expect(
				lsp.GetWordAtPosition(
					"hi",
					protocol.Position{Line: 0, Character: 10},
					lsp.DefaultWordChars,
				),
			).To(Equal(""))
		})

		It("Should return empty for position on empty content", func() {
			Expect(
				lsp.GetWordAtPosition(
					"",
					protocol.Position{Line: 0, Character: 0},
					lsp.DefaultWordChars,
				),
			).To(Equal(""))
		})

		It("Should extract a word after a non-ASCII character", func() {
			Expect(
				lsp.GetWordAtPosition(
					"°C temp",
					protocol.Position{Line: 0, Character: 3},
					lsp.DefaultWordChars,
				),
			).To(Equal("temp"))
		})

		It("Should extract word from multi-line content", func() {
			Expect(
				lsp.GetWordAtPosition(
					"first\nsecond",
					protocol.Position{Line: 1, Character: 2},
					lsp.DefaultWordChars,
				),
			).To(Equal("second"))
		})

		It("Should split a dashed name with the default word characters", func() {
			Expect(
				lsp.GetWordAtPosition(
					"ox-pt-1 + 1",
					protocol.Position{Line: 0, Character: 4},
					lsp.DefaultWordChars,
				),
			).To(Equal("pt"))
		})

		It("Should keep a dashed name whole when the caller accepts dashes", func() {
			Expect(
				lsp.GetWordAtPosition(
					"ox-pt-1 + 1",
					protocol.Position{Line: 0, Character: 4},
					dashedWordChars,
				),
			).To(Equal("ox-pt-1"))
		})
	})

	Describe("GetQualifiedPrefixWordAtPosition", func() {
		DescribeTable("Cursor on a dotted reference",
			func(content string, character uint32, expected string) {
				Expect(lsp.GetQualifiedPrefixWordAtPosition(
					content,
					protocol.Position{Line: 0, Character: character},
					lsp.DefaultWordChars,
				)).To(Equal(expected))
			},
			Entry("on the head segment of time.now",
				"time.now()", uint32(2), "time"),
			Entry("on the head segment's first character",
				"time.now()", uint32(0), "time"),
			Entry("on the tail segment of time.now",
				"time.now()", uint32(5), "time.now"),
			Entry("on the tail segment's last character",
				"time.now()", uint32(7), "time.now"),
			Entry("on the middle segment of a.b.c",
				"a.b.c", uint32(2), "a.b"),
			Entry("on the tail of a.b.c",
				"a.b.c", uint32(4), "a.b.c"),
			Entry("on a bare word",
				"hello world", uint32(2), "hello"),
			Entry("on a bare word with no qualifier",
				"now()", uint32(1), "now"),
			Entry("returns empty when past end of line",
				"hi", uint32(10), ""),
			Entry("on a tail segment that ends at the line end",
				"x := time.now", uint32(13), "time.now"),
			Entry("on a word after a non-ASCII character",
				"°C time.now", uint32(8), "time.now"),
			Entry("on a word touching the start of the line",
				"math.pow(2, 3)", uint32(0), "math"),
		)
	})

	Describe("GetWordRangeAtPosition", func() {
		It("Should return correct range for a word", func() {
			r := lsp.GetWordRangeAtPosition(
				"hello world",
				protocol.Position{Line: 0, Character: 7},
				lsp.DefaultWordChars,
			)
			Expect(r).ToNot(BeNil())
			Expect(r.Start.Character).To(Equal(uint32(6)))
			Expect(r.End.Character).To(Equal(uint32(11)))
		})

		It("Should cover a dashed name when the caller accepts dashes", func() {
			r := lsp.GetWordRangeAtPosition(
				"x := ox-pt-1",
				protocol.Position{Line: 0, Character: 9},
				dashedWordChars,
			)
			Expect(r).ToNot(BeNil())
			Expect(r.Start.Character).To(Equal(uint32(5)))
			Expect(r.End.Character).To(Equal(uint32(12)))
		})

		It("Should return the range in UTF-16 code units", func() {
			r := lsp.GetWordRangeAtPosition(
				"°C temp",
				protocol.Position{Line: 0, Character: 4},
				lsp.DefaultWordChars,
			)
			Expect(r).ToNot(BeNil())
			Expect(r.Start.Character).To(Equal(uint32(3)))
			Expect(r.End.Character).To(Equal(uint32(7)))
		})

		It("Should return the range of a word that ends at the line end", func() {
			r := lsp.GetWordRangeAtPosition(
				"x := hello",
				protocol.Position{Line: 0, Character: 10},
				lsp.DefaultWordChars,
			)
			Expect(r).ToNot(BeNil())
			Expect(r.Start.Character).To(Equal(uint32(5)))
			Expect(r.End.Character).To(Equal(uint32(10)))
		})

		It("Should return nil for empty content", func() {
			Expect(
				lsp.GetWordRangeAtPosition(
					"",
					protocol.Position{Line: 0, Character: 0},
					lsp.DefaultWordChars,
				),
			).To(BeNil())
		})

		It("Should return nil for position beyond line", func() {
			Expect(
				lsp.GetWordRangeAtPosition(
					"hi",
					protocol.Position{Line: 0, Character: 10},
					lsp.DefaultWordChars,
				),
			).To(BeNil())
		})
	})
})
