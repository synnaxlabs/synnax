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
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("FoldingRange", func() {
	Describe("Functions", func() {
		It("Should return folding range for a simple function", func(ctx SpecContext) {
			server, uri := SetupTestServer()
			OpenArcDocument(server, ctx, uri, "func test() {\n\tx := 1\n}")

			ranges := MustSucceed(
				server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				}),
			)

			Expect(ranges).To(HaveLen(1))
			Expect(ranges[0].StartLine).To(Equal(uint32(0)))
			Expect(ranges[0].EndLine).To(Equal(uint32(2)))
			Expect(ranges[0].Kind).To(Equal(protocol.FoldingRangeKindRegion))
		})

		It(
			"Should return folding ranges for multiple functions",
			func(ctx SpecContext) {
				server, uri := SetupTestServer()
				OpenArcDocument(
					server,
					ctx,
					uri,
					"func foo() {\n\tx := 1\n}\n\nfunc bar() {\n\ty := 2\n}",
				)

				ranges := MustSucceed(
					server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
						TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					}),
				)

				Expect(ranges).To(HaveLen(2))
				Expect(ranges[0].StartLine).To(Equal(uint32(0)))
				Expect(ranges[0].EndLine).To(Equal(uint32(2)))
				Expect(ranges[1].StartLine).To(Equal(uint32(4)))
				Expect(ranges[1].EndLine).To(Equal(uint32(6)))
			},
		)

		It(
			"Should not return folding range for single-line function",
			func(ctx SpecContext) {
				server, uri := SetupTestServer()
				OpenArcDocument(server, ctx, uri, "func test() { x := 1 }")

				ranges := MustSucceed(
					server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
						TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					}),
				)

				Expect(ranges).To(BeEmpty())
			},
		)
	})

	Describe("Sequences", func() {
		It("Should return folding range for a sequence", func(ctx SpecContext) {
			server, uri := SetupTestServer()
			OpenArcDocument(
				server,
				ctx,
				uri,
				"sequence main() {\n\tstage first {\n\t}\n}",
			)

			ranges := MustSucceed(
				server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				}),
			)

			Expect(ranges).ToNot(BeEmpty())
			hasSequenceRange := false
			for _, r := range ranges {
				if r.StartLine == 0 && r.EndLine == 3 {
					hasSequenceRange = true
					break
				}
			}
			Expect(hasSequenceRange).To(BeTrue())
		})

		It("Should fold a sequence with parameters on several lines", func(
			ctx SpecContext,
		) {
			server, uri := SetupTestServer()
			OpenArcDocument(
				server,
				ctx,
				uri,
				"sequence main(\n\tx f32,\n) {\n\tstage first {\n\t}\n}",
			)
			ranges := MustSucceed(
				server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				}),
			)
			Expect(ranges).To(ContainElement(SatisfyAll(
				HaveField("StartLine", uint32(0)),
				HaveField("EndLine", uint32(5)),
			)))
		})

		It("Should return folding ranges for nested stages", func(ctx SpecContext) {
			server, uri := SetupTestServer()
			OpenArcDocument(
				server,
				ctx,
				uri,
				"sequence main() {\n\tstage first {\n\t}\n\tstage second {\n\t}\n}",
			)

			ranges := MustSucceed(
				server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				}),
			)

			Expect(len(ranges)).To(BeNumerically(">=", 3))
		})
	})

	Describe("Loops", func() {
		It(
			"Should return folding range for a for loop inside a function",
			func(ctx SpecContext) {
				server, uri := SetupTestServer()
				OpenArcDocument(
					server,
					ctx,
					uri,
					"func test() {\n\tfor i := range(10) {\n\t\tx := i\n\t}\n}",
				)

				ranges := MustSucceed(
					server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
						TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					}),
				)

				Expect(len(ranges)).To(BeNumerically(">=", 2))
				hasLoopRange := false
				for _, r := range ranges {
					if r.StartLine == 1 && r.EndLine == 3 {
						hasLoopRange = true
						Expect(r.Kind).To(Equal(protocol.FoldingRangeKindRegion))
						break
					}
				}
				Expect(hasLoopRange).To(BeTrue())
			},
		)

		It(
			"Should not return folding range for single-line loop",
			func(ctx SpecContext) {
				server, uri := SetupTestServer()
				OpenArcDocument(
					server,
					ctx,
					uri,
					"func test() {\n\tfor i := range(10) { x := i }\n}",
				)

				ranges := MustSucceed(
					server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
						TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					}),
				)

				for _, r := range ranges {
					Expect(r.StartLine).ToNot(Equal(uint32(1)),
						"Single-line loop should not produce a folding range")
				}
			},
		)
	})

	Describe("Edge Cases", func() {
		It("Should return empty ranges for empty document", func(ctx SpecContext) {
			server, uri := SetupTestServer()
			OpenArcDocument(server, ctx, uri, "")

			ranges := MustSucceed(
				server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				}),
			)

			Expect(ranges).To(BeEmpty())
		})

		It("Should return empty ranges for unknown document", func(ctx SpecContext) {
			server, _ := SetupTestServer()

			ranges := MustSucceed(
				server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: "file:///unknown.arc",
					},
				}),
			)

			Expect(ranges).To(BeEmpty())
		})

		It(
			"Should not fold the members of an imported module",
			func(ctx SpecContext) {
				sources := map[string]string{
					"m": "export func f() i64 {\n    return 1\n}",
				}
				server, uri := SetupTestServer(lsp.Config{
					NewRoot: func() *symbol.Symbol { return NewModuleRoot(sources) },
				})
				OpenArcDocument(server, ctx, uri, "import m\n\nx := m.f()")

				ranges := MustSucceed(
					server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
						TextDocument: protocol.TextDocumentIdentifier{URI: uri},
					}),
				)

				Expect(ranges).To(BeEmpty())
			},
		)

		It(
			"Should place the folding ranges of a block in the block's text",
			func(ctx SpecContext) {
				server, _ := SetupTestServer()
				blockURI := uri.URI("arc://block/test")
				OpenArcDocument(
					server,
					ctx,
					blockURI,
					"for i := range(3) {\n\tx := i\n}",
				)

				ranges := MustSucceed(
					server.FoldingRanges(ctx, &protocol.FoldingRangeParams{
						TextDocument: protocol.TextDocumentIdentifier{URI: blockURI},
					}),
				)

				Expect(ranges).To(HaveLen(1))
				Expect(ranges[0].StartLine).To(Equal(uint32(0)))
				Expect(*ranges[0].StartCharacter).To(Equal(uint32(0)))
				Expect(ranges[0].EndLine).To(Equal(uint32(2)))
				Expect(*ranges[0].EndCharacter).To(Equal(uint32(1)))
			},
		)
	})
})
