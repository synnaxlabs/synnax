// Copyright 2027 Synnax Labs, Inc.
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

// generateBlockURI creates a URI with block metadata.
func generateBlockURI(id string) uri.URI {
	// Base64 encode of {"is_block":true}: eyJpc19ibG9jayI6dHJ1ZX0=
	encoded := "eyJpc19ibG9jayI6dHJ1ZX0="
	return uri.URI("arc://block/" + id + "#" + encoded)
}

var _ = Describe("Block Expressions with GlobalResolver", func() {
	var server *lsp.Server

	BeforeEach(func() {
		channels := []symbol.Symbol{
			{
				Name: "sensor",
				Type: types.Chan(types.F32()),
				Kind: symbol.KindChannel,
				ID:   1,
			},
			{
				Name: "temp_c",
				Type: types.Chan(types.F32()),
				Kind: symbol.KindChannel,
				ID:   2,
			},
			{
				Name: "pressure",
				Type: types.Chan(types.F64()),
				Kind: symbol.KindChannel,
				ID:   3,
			},
		}
		server, _ = SetupTestServer(lsp.Config{
			NewRoot: func() *symbol.Symbol { return NewRoot(nil, channels...) },
		})
	})

	Describe("Hover", func() {
		It(
			"Should provide hover for channel from GlobalResolver in block expression",
			func(ctx SpecContext) {
				uri := generateBlockURI("hover-test-1")
				content := "return sensor * 1.8 + 32"
				OpenDocument(server, ctx, uri, content, "arc")

				hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Position:     protocol.Position{Line: 0, Character: 7},
				}))
				Expect(hover).ToNot(BeNil())
				Expect(HoverContents(hover)).To(ContainSubstring("chan f32"))
			},
		)

		It("Should handle multi-line block expression", func(ctx SpecContext) {
			uri := generateBlockURI("hover-test-2")
			content := "temp_f := temp_c * 1.8 + 32\nreturn temp_f"
			OpenDocument(server, ctx, uri, content, "arc")

			// Hover over "temp_c" on line 0, position 13
			hover := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Position:     protocol.Position{Line: 0, Character: 13},
			}))
			Expect(hover).ToNot(BeNil())
			Expect(HoverContents(hover)).To(ContainSubstring("chan f32"))
		})
	})

	Describe("Completion", func() {
		It("Should complete channel names from GlobalResolver", func(ctx SpecContext) {
			docURI := generateBlockURI("completion-test-1")
			content := "return sen"
			OpenDocument(server, ctx, docURI, content, "arc")

			// Request completion at "sen|"
			completions := Completion(server, ctx, docURI, 0, 10)
			Expect(completions).ToNot(BeNil())

			// Should find "sensor"
			found := false
			for _, item := range completions.Items {
				if item.Label == "sensor" {
					found = true
					Expect(ItemDetail(item)).To(Equal("chan f32"))
					break
				}
			}
			Expect(found).To(BeTrue(), "Expected to find 'sensor' in completion items")
		})

		It("Should complete with prefix matching", func(ctx SpecContext) {
			uri := generateBlockURI("completion-test-2")
			content := "return temp"
			OpenDocument(server, ctx, uri, content, "arc")

			// Request completion at "temp|"
			completions := Completion(server, ctx, uri, 0, 11)
			Expect(completions).ToNot(BeNil())

			// Should find "temp_c"
			found := false
			for _, item := range completions.Items {
				if item.Label == "temp_c" {
					found = true
					Expect(ItemDetail(item)).To(Equal("chan f32"))
					break
				}
			}
			Expect(found).To(BeTrue(), "Expected to find 'temp_c' in completion items")
		})

		It("Should complete in multi-line block", func(ctx SpecContext) {
			docURI := generateBlockURI("completion-test-3")
			content := "x := sensor\nreturn pres"

			OpenDocument(server, ctx, docURI, content, "arc")

			// Request completion at "pres|" on line 1
			completions := Completion(server, ctx, docURI, 1, 11)
			Expect(completions).ToNot(BeNil())

			// Should find "pressure"
			found := false
			for _, item := range completions.Items {
				if item.Label == "pressure" {
					found = true
					Expect(ItemDetail(item)).To(Equal("chan f64"))
					break
				}
			}
			Expect(
				found,
			).To(BeTrue(), "Expected to find 'pressure' in completion items")
		})

		It(
			"Should complete local variables and globals together",
			func(ctx SpecContext) {
				uri := generateBlockURI("completion-test-4")
				content := "sensor_value := sensor * 2\nreturn sens"
				OpenDocument(server, ctx, uri, content, "arc")

				// Request completion at "sens|" on line 1
				completions := Completion(server, ctx, uri, 1, 11)
				Expect(completions).ToNot(BeNil())

				Expect(HasCompletion(completions.Items, "sensor")).To(BeTrue())
				Expect(HasCompletion(completions.Items, "sensor_value")).To(BeTrue())
			},
		)
	})

	Describe("Diagnostics", func() {
		It(
			"Should place a diagnostic on the first line at its block position",
			func(ctx SpecContext) {
				client := &MockClient{}
				server.SetClient(client)
				OpenDocument(
					server,
					ctx,
					generateBlockURI("diagnostic-test-1"),
					"return missing * 2",
					"arc",
				)
				diags := client.Diagnostics()
				Expect(diags).To(HaveLen(1))
				Expect(diags[0].Range.Start).To(Equal(
					protocol.Position{Line: 0, Character: 7},
				))
			},
		)

		It(
			"Should publish no diagnostic for a comment on the last line",
			func(ctx SpecContext) {
				client := &MockClient{}
				server.SetClient(client)
				OpenDocument(
					server,
					ctx,
					generateBlockURI("diagnostic-comment"),
					"x := sensor * 2.0\nreturn x // doubled",
					"arc",
				)
				Expect(client.Diagnostics()).To(BeEmpty())
			},
		)

		DescribeTable(
			"Should report a value that the block knows",
			func(
				ctx SpecContext,
				content string,
				severity protocol.DiagnosticSeverity,
				message string,
			) {
				client := &MockClient{}
				server.SetClient(client)
				OpenDocument(
					server,
					ctx,
					generateBlockURI("diagnostic-known-value"),
					content,
					"arc",
				)
				diags := client.Diagnostics()
				Expect(diags).To(HaveLen(1))
				Expect(diags[0].Severity).To(Equal(severity))
				Expect(diags[0].Message).To(Equal(protocol.String(message)))
			},
			Entry(
				"that does not fit in its unit",
				"y i8 min := 3\nx i8 s := y\nreturn sensor * f32(x)",
				protocol.DiagnosticSeverityWarning,
				"unit precision loss: 3 min is 180 s, which overflows i8",
			),
			Entry(
				"by a factor above the maximum of its type",
				"y i8 K := 1\ny = 2\nx i8 pK := y\nreturn sensor * f32(x)",
				protocol.DiagnosticSeverityWarning,
				"unit precision loss: each value in K except 0 overflows i8 in pK",
			),
			Entry(
				"that overflows its type",
				"x i8 := 100 + 28\nreturn sensor * f32(x)",
				protocol.DiagnosticSeverityError,
				"constant overflow: 128 overflows i8",
			),
			Entry(
				"that is the negative of an unsigned series",
				"s series u8 := -[0, 1]\nreturn sensor * f32(s[0])",
				protocol.DiagnosticSeverityError,
				"invalid operand: operator - not supported for type series u8",
			),
		)

		DescribeTable(
			"Should place a parse error at the end of an unfinished last line",
			func(ctx SpecContext, content string, end protocol.Position) {
				client := &MockClient{}
				server.SetClient(client)
				OpenDocument(
					server,
					ctx,
					generateBlockURI("diagnostic-unfinished"),
					content,
					"arc",
				)
				diags := client.Diagnostics()
				Expect(diags).To(HaveLen(1))
				Expect(diags[0].Range.Start).To(Equal(end))
				Expect(diags[0].Message).To(BeEquivalentTo(
					"syntax error: the expression ends after '*'",
				))
			},
			Entry(
				"on one line",
				"return sensor *",
				protocol.Position{Line: 0, Character: 15},
			),
			Entry(
				"on the second line",
				"x := sensor * 2.0\nreturn x *",
				protocol.Position{Line: 1, Character: 10},
			),
			Entry(
				"that ends in a newline",
				"return sensor *\n",
				protocol.Position{Line: 0, Character: 15},
			),
		)

		It(
			"Should place a parse error on the first line at its block position",
			func(ctx SpecContext) {
				client := &MockClient{}
				server.SetClient(client)
				OpenDocument(
					server,
					ctx,
					generateBlockURI("diagnostic-test-2"),
					"x := )",
					"arc",
				)
				diags := client.Diagnostics()
				Expect(diags).To(HaveLen(1))
				Expect(diags[0].Range.Start).To(Equal(
					protocol.Position{Line: 0, Character: 5},
				))
			},
		)

		It(
			"Should place a positioned note on the first line at its block position",
			func(ctx SpecContext) {
				client := &MockClient{}
				server.SetClient(client)
				OpenDocument(
					server,
					ctx,
					generateBlockURI("diagnostic-test-3"),
					"x := f32(1 > 0)",
					"arc",
				)
				diags := client.Diagnostics()
				Expect(diags).To(HaveLen(1))
				Expect(diags[0].RelatedInformation).To(HaveLen(1))
				Expect(diags[0].RelatedInformation[0].Location.Range).To(Equal(
					protocol.Range{
						Start: protocol.Position{Line: 0, Character: 9},
						End:   protocol.Position{Line: 0, Character: 14},
					},
				))
			},
		)
	})

	Describe("DidChange", func() {
		It("Should update completions after content change", func(ctx SpecContext) {
			uri := generateBlockURI("didchange-test-1")
			initialContent := "return sen"

			OpenDocument(server, ctx, uri, initialContent, "arc")

			// Update content
			newContent := "return pres"
			ChangeDocument(server, ctx, uri, newContent, 2)

			completions := Completion(server, ctx, uri, 0, 11)

			Expect(completions).ToNot(BeNil())

			Expect(HasCompletion(completions.Items, "pressure")).
				To(BeTrue(), "Expected to find 'pressure' after content change")
		})
	})

	Describe("Rename", func() {
		// valueEdit renames the symbol on line from start to end to value.
		valueEdit := func(line, start, end uint32) protocol.TextEdit {
			return protocol.TextEdit{
				Range: protocol.Range{
					Start: protocol.Position{Line: line, Character: start},
					End:   protocol.Position{Line: line, Character: end},
				},
				NewText: "value",
			}
		}

		DescribeTable("Should rename a local variable in a block expression",
			func(ctx SpecContext, id, content string, edits ...protocol.TextEdit) {
				docURI := generateBlockURI(id)
				OpenDocument(server, ctx, docURI, content, "arc")
				edit := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 0, Character: 0},
					NewName:      "value",
				}))
				Expect(edit).ToNot(BeNil())
				Expect(edit.Changes[docURI]).To(ConsistOf(edits))
			},
			Entry("on each line", "rename-test-1", "x := 10\nreturn x * 2 + x",
				valueEdit(0, 0, 1), valueEdit(1, 7, 8), valueEdit(1, 15, 16)),
			Entry(
				"on the first line",
				"rename-test-first-line",
				"x := 10\ny := x + 1\nreturn y",
				valueEdit(0, 0, 1),
				valueEdit(1, 5, 6),
			),
		)

		It(
			"Should return nil when renaming GlobalResolver symbol in block",
			func(ctx SpecContext) {
				docURI := generateBlockURI("rename-test-2")
				content := "return sensor * 2"
				OpenDocument(server, ctx, docURI, content, "arc")

				edit := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 0, Character: 7},
					NewName:      "newSensor",
				}))
				Expect(edit).To(BeNil())
			},
		)
	})

	Describe("Definition", func() {
		It(
			"Should return nil for GlobalResolver symbols (no AST)",
			func(ctx SpecContext) {
				uri := generateBlockURI("definition-test-1")
				content := "return sensor * 2"
				OpenDocument(server, ctx, uri, content, "arc")

				locations := Definition(server, ctx, uri, 0, 7)
				Expect(locations).To(BeNil())
			},
		)

		It(
			"Should find definition of local variable in block expression",
			func(ctx SpecContext) {
				uri := generateBlockURI("definition-test-2")
				content := "x := 10\nreturn x * 2"
				OpenDocument(server, ctx, uri, content, "arc")

				locations := Definition(server, ctx, uri, 1, 7)
				Expect(locations).To(HaveLen(1))
				Expect(locations[0].Range.Start.Line).To(Equal(uint32(0)))
				Expect(locations[0].Range.Start.Character).To(Equal(uint32(0)))
			},
		)
	})

	Describe("Semantic Tokens", func() {
		It("Should return semantic tokens for block expression", func(ctx SpecContext) {
			uri := generateBlockURI("semantic-test-1")
			content := "x := sensor * 2"
			OpenDocument(server, ctx, uri, content, "arc")

			tokens := MustSucceed(
				server.SemanticTokensFull(ctx, &protocol.SemanticTokensParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				}),
			)
			Expect(decodeSemanticTokens(tokens.Data)).To(Equal([]decodedToken{
				{Line: 0, StartChar: 0, Length: 1, TokenType: tokenTypeVariable},
				{Line: 0, StartChar: 2, Length: 2, TokenType: tokenTypeOperator},
				{Line: 0, StartChar: 5, Length: 6, TokenType: tokenTypeChannel},
				{Line: 0, StartChar: 12, Length: 1, TokenType: tokenTypeOperator},
				{Line: 0, StartChar: 14, Length: 1, TokenType: tokenTypeNumber},
			}))
		})

		It("Should classify loop variables in for-range blocks", func(ctx SpecContext) {
			uri := generateBlockURI("semantic-for-loop")
			content := "for i := range(10) {\nx := i\n}"
			OpenDocument(server, ctx, uri, content, "arc")

			tokens := MustSucceed(
				server.SemanticTokensFull(ctx, &protocol.SemanticTokensParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				}),
			)
			Expect(decodeSemanticTokens(tokens.Data)).To(ContainElements(
				decodedToken{
					Line:      0,
					StartChar: 4,
					Length:    1,
					TokenType: tokenTypeVariable,
				},
				decodedToken{
					Line:      1,
					StartChar: 5,
					Length:    1,
					TokenType: tokenTypeVariable,
				},
			))
		})
	})

	Describe("Multi-statement Completion", func() {
		It(
			"Should provide completion for GlobalResolver symbols with prefix in multi-statement block",
			func(ctx SpecContext) {
				uri := generateBlockURI("completion-test-5")
				content := "x := sensor\ny := x * 2\nreturn y + sen"
				OpenDocument(server, ctx, uri, content, "arc")

				completions := Completion(server, ctx, uri, 2, 14)
				Expect(completions).ToNot(BeNil())

				Expect(HasCompletion(completions.Items, "sensor")).To(BeTrue())
			},
		)

		It(
			"Should provide completion for both local and GlobalResolver symbols in multi-statement block",
			func(ctx SpecContext) {
				uri := generateBlockURI("completion-test-6")
				content := "myVar := sensor\nmyOther := myVar * 2\nreturn my"
				OpenDocument(server, ctx, uri, content, "arc")

				completions := Completion(server, ctx, uri, 2, 9)
				Expect(completions).ToNot(BeNil())

				Expect(HasCompletion(completions.Items, "myVar")).To(BeTrue())
				Expect(HasCompletion(completions.Items, "myOther")).To(BeTrue())
			},
		)
	})
})
