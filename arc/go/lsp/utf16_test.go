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
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// span returns the range of the characters in [start, end) of line.
func span(line, start, end uint32) protocol.Range {
	return protocol.Range{
		Start: protocol.Position{Line: line, Character: start},
		End:   protocol.Position{Line: line, Character: end},
	}
}

// A client counts each 😀 as two characters, and the lexer as one.
var _ = Describe("Positions after a non-BMP character", func() {
	var (
		server *lsp.Server
		docURI uri.URI
		client *MockClient
	)
	BeforeEach(func() {
		server, docURI, client = SetupTestServerWithClient()
	})

	DescribeTable("Should publish a diagnostic at its text", func(
		ctx SpecContext,
		content string,
		want protocol.Range,
	) {
		OpenArcDocument(server, ctx, docURI, content)
		Expect(client.Diagnostics()).To(HaveLen(1))
		Expect(client.Diagnostics()[0].Range).To(Equal(want))
	},
		Entry("on a name",
			"func test() {\n    /* 😀😀 */ x := missing\n}", span(1, 20, 27)),
		Entry("past the end of the text", "x := /* 😀😀 */ 1 +", span(0, 19, 20)),
	)

	It("Should place the related information of a diagnostic at its range", func(
		ctx SpecContext,
	) {
		OpenArcDocument(server, ctx, docURI,
			"func add() {x i64, y i64} i64 { return x + y }\n"+
				"func test() { /* 😀😀 */ z := add(1) }")
		Expect(client.Diagnostics()).To(HaveLen(1))
		diag := client.Diagnostics()[0]
		Expect(diag.Range.Start.Character).To(Equal(uint32(33)))
		Expect(diag.RelatedInformation).To(HaveLen(1))
		Expect(diag.RelatedInformation[0].Location.Range).To(Equal(diag.Range))
	})

	It("Should offer the import of the name in a diagnostic", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, docURI,
			"func test() {\n    /* 😀😀😀😀😀😀 */ x := math.abs(1.0)\n}")
		actions := asCodeActions(MustSucceed(server.CodeAction(
			ctx,
			&protocol.CodeActionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
				Context: protocol.CodeActionContext{
					Diagnostics: client.Diagnostics(),
				},
			},
		)))
		Expect(actions).To(ContainElement(HaveField("Title", "Add import 'math'")))
	})

	It("Should hover the name at the position", func(ctx SpecContext) {
		server, docURI = SetupTestServer(lsp.Config{
			NewRoot: func() *symbol.Symbol {
				return NewRoot(StaticResolver{{
					Name: "len",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I64()),
					ID:   44,
				}})
			},
		})
		OpenArcDocument(server, ctx, docURI,
			"func test(s str) i64 {\n    /* 😀😀😀😀 */ return len(s)\n}")
		hover := Hover(server, ctx, docURI, 1, 26)
		Expect(hover).ToNot(BeNil())
		Expect(HoverContents(hover)).To(HavePrefix("#### len\n##### Function"))
	})

	It("Should find a definition at its text", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, docURI,
			"func test() {\n    /* 😀😀 */ x i32 := 42\n    y := x + 10\n}")
		locations := Definition(server, ctx, docURI, 2, 9)
		Expect(locations).To(HaveLen(1))
		Expect(locations[0].Range).To(Equal(span(1, 15, 16)))
	})

	DescribeTable(
		"Should replace the typed name with a completion",
		func(
			ctx SpecContext,
			line, label string,
			start, end uint32,
		) {
			OpenArcDocument(server, ctx, docURI,
				"import ( math as m )\nfunc test() f64 {\n"+line+"\n}")
			var edits []protocol.Range
			for _, item := range Completion(server, ctx, docURI, 2, end).Items {
				if edit, ok := item.TextEdit.(*protocol.TextEdit); ok &&
					item.Label == label {
					edits = append(edits, edit.Range)
				}
			}
			Expect(edits).To(Equal([]protocol.Range{span(2, start, end)}))
		},
		Entry(
			"after a prefix",
			"    /* 😀😀 */ return m.a",
			"abs",
			uint32(22),
			uint32(25),
		),
		Entry("after a dot", "    /* 😀😀 */ return m.", "abs", uint32(22), uint32(24)),
	)

	It("Should fold to the end of the block", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, docURI, "func test() {\n    x := 1\n/* 😀😀 */ }")
		Expect(MustSucceed(server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		}))).To(ConsistOf(region(0, 0, 2, 12)))
	})
})
