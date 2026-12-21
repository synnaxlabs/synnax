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
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("Formatting", func() {
	var (
		server *lsp.Server
		uri    uri.URI
	)

	BeforeEach(func() {
		server, uri = SetupTestServer()
	})

	Describe("Full Document Formatting", func() {
		It("should format a simple function", func(ctx SpecContext) {
			content := "func add() {x i32,y i32}i32{return x+y}"
			OpenArcDocument(server, ctx, uri, content)

			edits := MustSucceed(
				server.Formatting(ctx, &protocol.DocumentFormattingParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Options:      protocol.FormattingOptions{},
				}),
			)

			Expect(edits).To(HaveLen(1))
			Expect(edits[0]).To(Equal(protocol.TextEdit{
				Range: protocol.Range{
					Start: protocol.Position{Line: 0, Character: 0},
					End:   protocol.Position{Line: 0, Character: 39},
				},
				NewText: "func add() {x i32, y i32} i32 {\n    return x + y\n}\n",
			}))
		})

		It("should return nil for already-formatted code", func(ctx SpecContext) {
			content := "func add() {x i32, y i32} i32 {\n    return x + y\n}\n"
			OpenArcDocument(server, ctx, uri, content)

			Expect(server.Formatting(ctx, &protocol.DocumentFormattingParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Options:      protocol.FormattingOptions{},
			})).To(BeNil())
		})

		It("should return nil for closed document", func(ctx SpecContext) {
			Expect(server.Formatting(ctx, &protocol.DocumentFormattingParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: "file:///nonexistent.arc",
				},
				Options: protocol.FormattingOptions{},
			})).To(BeNil())
		})

		It("should format binary operators with spaces", func(ctx SpecContext) {
			content := "x:=a+b*c"
			OpenArcDocument(server, ctx, uri, content)

			edits := MustSucceed(
				server.Formatting(ctx, &protocol.DocumentFormattingParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Options:      protocol.FormattingOptions{},
				}),
			)

			Expect(edits).To(HaveLen(1))
			Expect(edits[0]).To(Equal(protocol.TextEdit{
				Range: protocol.Range{
					Start: protocol.Position{Line: 0, Character: 0},
					End:   protocol.Position{Line: 0, Character: 8},
				},
				NewText: "x := a + b * c\n",
			}))
		})

		It("should respect tab size option", func(ctx SpecContext) {
			content := "func test(){x:=1}"
			OpenArcDocument(server, ctx, uri, content)

			edits := MustSucceed(
				server.Formatting(ctx, &protocol.DocumentFormattingParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Options: protocol.FormattingOptions{
						TabSize: 2,
					},
				}),
			)

			Expect(edits).ToNot(BeNil())
			Expect(edits[0].NewText).To(ContainSubstring("  x := 1"))
		})

		It("should preserve unit literals without space", func(ctx SpecContext) {
			content := "delay:=100ms"
			OpenArcDocument(server, ctx, uri, content)

			edits := MustSucceed(
				server.Formatting(ctx, &protocol.DocumentFormattingParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Options:      protocol.FormattingOptions{},
				}),
			)

			Expect(edits).To(HaveLen(1))
			Expect(edits[0]).To(Equal(protocol.TextEdit{
				Range: protocol.Range{
					Start: protocol.Position{Line: 0, Character: 0},
					End:   protocol.Position{Line: 0, Character: 12},
				},
				NewText: "delay := 100ms\n",
			}))
		})
	})

	Describe("Dashed names", func() {
		BeforeEach(func() {
			server, uri = SetupTestServer(lsp.Config{AllowDashedNames: true})
		})

		It("should keep dashed channel names in a document", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "sensor-1 -> valve-2\n")
			Expect(server.Formatting(ctx, &protocol.DocumentFormattingParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Options:      protocol.FormattingOptions{},
			})).To(BeNil())
		})

		It("should keep dashed channel names in a range", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, "x:=1\nsensor-1 -> valve-2\n")
			Expect(server.RangeFormatting(ctx, &protocol.DocumentRangeFormattingParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Range: protocol.Range{
					Start: protocol.Position{Line: 1, Character: 0},
					End:   protocol.Position{Line: 1, Character: 19},
				},
				Options: protocol.FormattingOptions{},
			})).To(BeNil())
		})
	})

	Describe("Range Formatting", func() {
		It("should format a specific range", func(ctx SpecContext) {
			content := "x:=1\ny:=2\nz:=3"
			OpenArcDocument(server, ctx, uri, content)

			edits := MustSucceed(
				server.RangeFormatting(ctx, &protocol.DocumentRangeFormattingParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					Range: protocol.Range{
						Start: protocol.Position{Line: 0, Character: 0},
						End:   protocol.Position{Line: 0, Character: 4},
					},
					Options: protocol.FormattingOptions{},
				}),
			)

			Expect(edits).To(HaveLen(1))
			Expect(edits[0]).To(Equal(protocol.TextEdit{
				Range: protocol.Range{
					Start: protocol.Position{Line: 0, Character: 0},
					End:   protocol.Position{Line: 2, Character: 4},
				},
				NewText: "x := 1\ny:=2\nz:=3",
			}))
		})

		It(
			"should not format the line where the range ends at character 0",
			func(ctx SpecContext) {
				content := "func f() {\nx:=1\n}\nfunc g() {\ny:=2\n}\n"
				OpenArcDocument(server, ctx, uri, content)
				edits := MustSucceed(
					server.RangeFormatting(ctx, &protocol.DocumentRangeFormattingParams{
						TextDocument: protocol.TextDocumentIdentifier{URI: uri},
						Range: protocol.Range{
							Start: protocol.Position{Line: 0, Character: 0},
							End:   protocol.Position{Line: 3, Character: 0},
						},
						Options: protocol.FormattingOptions{},
					}),
				)
				Expect(edits).To(HaveLen(1))
				Expect(edits[0]).To(Equal(protocol.TextEdit{
					Range: protocol.Range{
						Start: protocol.Position{Line: 0, Character: 0},
						End:   protocol.Position{Line: 6, Character: 0},
					},
					NewText: "func f() {\n    x := 1\n}\nfunc g() {\ny:=2\n}\n",
				}))
			},
		)

		It("should return nil for closed document", func(ctx SpecContext) {
			Expect(server.RangeFormatting(ctx, &protocol.DocumentRangeFormattingParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: "file:///nonexistent.arc",
				},
				Range: protocol.Range{
					Start: protocol.Position{Line: 0, Character: 0},
					End:   protocol.Position{Line: 0, Character: 10},
				},
				Options: protocol.FormattingOptions{},
			})).To(BeNil())
		})
	})
})
