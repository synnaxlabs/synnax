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
	"cmp"
	"context"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("Quoted channel names in the LSP", func() {
	const docURI = uri.URI("file:///quoted.arc")
	var renamed []int

	open := func(
		ctx context.Context,
		content string,
		channels ...string,
	) *lsp.Server {
		GinkgoHelper()
		syms := make([]symbol.Symbol, len(channels))
		for i, name := range channels {
			syms[i] = symbol.Symbol{
				Name:       name,
				Type:       types.Chan(types.F32()),
				Kind:       symbol.KindChannel,
				ID:         100 + i,
				Renameable: true,
			}
		}
		renamed = nil
		server := MustSucceed(lsp.New(lsp.Config{
			NewRoot: func() *symbol.Symbol { return NewRoot(StaticResolver(syms)) },
			OnRename: func(_ context.Context, sym *symbol.Symbol, _, _ string) error {
				renamed = append(renamed, sym.ID)
				return nil
			},
		}))
		server.SetClient(&MockClient{})
		OpenArcDocument(server, ctx, docURI, content)
		return server
	}

	Describe("Hover", func() {
		DescribeTable("Should hover the channel from any place in the quotes",
			func(ctx SpecContext, char uint32) {
				server := open(
					ctx,
					"func f() {\n    y := 'Stand A.pt 01'\n}\n",
					"Stand A.pt 01",
				)
				h := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 1, Character: char},
				}))
				Expect(h).ToNot(BeNil())
				Expect(HoverContents(h)).To(SatisfyAll(
					ContainSubstring("Stand A.pt 01"),
					ContainSubstring("chan"),
				))
			},
			Entry("the open quote", uint32(9)),
			Entry("the folder", uint32(12)),
			Entry("the name", uint32(20)),
		)

		It("Should hover nothing for a quoted name that no channel has", func(
			ctx SpecContext,
		) {
			server := open(ctx, "func g() {}\nfunc f() {\n    y := 'g'\n}\n")
			Expect(server.Hover(ctx, &protocol.HoverParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
				Position:     protocol.Position{Line: 2, Character: 10},
			})).To(BeNil())
		})
	})

	It("Should color a quoted name as one channel", func(ctx SpecContext) {
		server := open(ctx, "'Stand A.pt' -> 'b-1'", "Stand A.pt", "b-1")
		all := decodeSemanticTokens(SemanticTokens(server, ctx, docURI).Data)
		Expect(filterByType(all, tokenTypeChannel)).To(Equal([]decodedToken{
			{Line: 0, StartChar: 0, Length: 12, TokenType: tokenTypeChannel},
			{Line: 0, StartChar: 16, Length: 5, TokenType: tokenTypeChannel},
		}))
	})

	Describe("Rename", func() {
		rename := func(
			ctx context.Context,
			server *lsp.Server,
			line, character uint32,
			newName string,
		) *protocol.WorkspaceEdit {
			GinkgoHelper()
			return MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
				Position:     protocol.Position{Line: line, Character: character},
				NewName:      newName,
			}))
		}
		// apply writes edits into content. It counts positions in code points, as the
		// server does.
		apply := func(content string, edits []protocol.TextEdit) string {
			lines := strings.Split(content, "\n")
			for _, e := range slices.SortedFunc(
				slices.Values(edits),
				func(a, b protocol.TextEdit) int {
					return cmp.Or(
						cmp.Compare(b.Range.Start.Line, a.Range.Start.Line),
						cmp.Compare(b.Range.Start.Character, a.Range.Start.Character),
					)
				},
			) {
				runes := []rune(lines[e.Range.Start.Line])
				lines[e.Range.Start.Line] = string(runes[:e.Range.Start.Character]) +
					e.NewText + string(runes[e.Range.End.Character:])
			}
			return strings.Join(lines, "\n")
		}

		DescribeTable("Should give text that names the channel",
			func(
				ctx SpecContext,
				content, channel string,
				line, character uint32,
				newName, expected string,
			) {
				server := open(ctx, content, channel)
				result := rename(ctx, server, line, character, newName)
				Expect(result).ToNot(BeNil())
				Expect(renamed).To(Equal([]int{100}))
				text := apply(content, result.Changes[docURI])
				Expect(text).To(Equal(expected))
				_, diags := parser.Parse(text)
				Expect(diags.String()).To(BeEmpty())
			},
			Entry("a bare name that gets quotes",
				"func f() {\n    x f32 := sensor + 1.0\n}", "sensor",
				uint32(1), uint32(13), "PT-FU 01",
				"func f() {\n    x f32 := 'PT-FU 01' + 1.0\n}",
			),
			Entry("an authority entry that gets quotes",
				"authority (sensor 100)\nfunc f() {\n    x f32 := sensor + 1.0\n}",
				"sensor",
				uint32(2), uint32(13), "PT-FU 01",
				"authority ('PT-FU 01' 100)\nfunc f() {\n"+
					"    x f32 := 'PT-FU 01' + 1.0\n}",
			),
			Entry("a path whose new last segment needs quotes",
				"func f() {\n    x f32 := stand.pt_01 + 1.0\n}", "stand.pt_01",
				uint32(1), uint32(20), "pt 01",
				"func f() {\n    x f32 := 'stand.pt 01' + 1.0\n}",
			),
			Entry("a quoted name, which keeps its quotes",
				"func f() {\n    x f32 := 'PT-FU 01' + 1.0\n}", "PT-FU 01",
				uint32(1), uint32(15), "pt_02",
				"func f() {\n    x f32 := 'pt_02' + 1.0\n}",
			),
			Entry("a quoted path, which keeps its folder",
				"func f() {\n    x f32 := 'Stand A.pt 01' + 1.0\n}", "Stand A.pt 01",
				uint32(1), uint32(23), "it's",
				"func f() {\n    x f32 := 'Stand A.it\\'s' + 1.0\n}",
			),
			Entry("a quoted name beside a local of the same name",
				"func f() {\n    sensor := 2.0\n    x f32 := 'sensor' + sensor\n}",
				"sensor",
				uint32(2), uint32(15), "renamed",
				"func f() {\n    sensor := 2.0\n    x f32 := 'renamed' + sensor\n}",
			),
			Entry("a name that touches a keyword before its quote",
				"func f() f32 {\n    y := sensor * 2.0\n    return'sensor'\n}",
				"sensor",
				uint32(1), uint32(10), "renamed",
				"func f() f32 {\n    y := renamed * 2.0\n    return'renamed'\n}",
			),
			Entry("a name in a placeholder, escaped for its literal",
				"func f() {\n    y := sensor * 2.0\n    s := f\"{sensor}\"\n}",
				"sensor",
				uint32(1), uint32(10), "it's",
				"func f() {\n    y := 'it\\'s' * 2.0\n    s := f\"{'it\\\\'s'}\"\n}",
			),
		)

		It("Should end the edit of a quoted name at the end of its token", func(
			ctx SpecContext,
		) {
			// The Kelvin sign takes three bytes, and its NFC form is the letter K.
			kelvin := string(rune(0x212A)) + "elvin"
			content := "func f() {\n    x f32 := '" + kelvin + "' + 1.0\n" +
				"    y := Kelvin * 2.0\n}"
			server := open(ctx, content, "Kelvin")
			result := rename(ctx, server, 2, 10, "renamed")
			Expect(result).ToNot(BeNil())
			Expect(apply(content, result.Changes[docURI])).To(Equal(
				"func f() {\n    x f32 := 'renamed' + 1.0\n    y := renamed * 2.0\n}",
			))
		})

		It("Should not rename the channel from the folder in the quotes", func(
			ctx SpecContext,
		) {
			server := open(ctx, "func f() {\n    y := 'Stand A.pt'\n}", "Stand A.pt")
			Expect(rename(ctx, server, 1, 12, "bay")).To(BeNil())
			Expect(renamed).To(BeEmpty())
		})

		It("Should offer the name in the quotes, without its folder", func(
			ctx SpecContext,
		) {
			server := open(ctx, "func f() {\n    y := 'Stand A.pt'\n}", "Stand A.pt")
			Expect(server.PrepareRename(ctx, &protocol.PrepareRenameParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
				Position:     protocol.Position{Line: 1, Character: 19},
			})).To(Equal(&protocol.PrepareRenamePlaceholder{
				Range: protocol.Range{
					Start: protocol.Position{Line: 1, Character: 18},
					End:   protocol.Position{Line: 1, Character: 20},
				},
				Placeholder: "pt",
			}))
		})
	})

	Describe("Completion", func() {
		complete := func(
			ctx context.Context,
			server *lsp.Server,
			line, character uint32,
		) []protocol.CompletionItem {
			GinkgoHelper()
			list := Completion(server, ctx, docURI, line, character)
			if list == nil {
				return nil
			}
			return list.Items
		}

		It("Should insert quotes around a name that needs them", func(ctx SpecContext) {
			server := open(ctx, "func f() {\n    y := sen\n}", "sensor 1", "sensor_2")
			items := complete(ctx, server, 1, 12)
			Expect(items).To(ContainElements(
				SatisfyAll(
					HaveField("Label", "sensor 1"),
					HaveField("InsertText", protocol.NewOptional("'sensor 1'")),
				),
				SatisfyAll(
					HaveField("Label", "sensor_2"),
					HaveField("InsertText", BeZero()),
				),
			))
		})

		It("Should insert quotes in an authority entry", func(ctx SpecContext) {
			server := open(ctx, "authority (sen", "sensor 1")
			Expect(complete(ctx, server, 0, 14)).To(ContainElement(SatisfyAll(
				HaveField("Label", "sensor 1"),
				HaveField("InsertText", protocol.NewOptional("'sensor 1'")),
			)))
		})

		It("Should leave out a quoted channel that an authority entry has", func(
			ctx SpecContext,
		) {
			server := open(ctx, "authority ('sensor 1' 100 sen", "sensor 1", "sensor_2")
			Expect(complete(ctx, server, 0, 29)).To(SatisfyAll(
				ContainElement(HaveField("Label", "sensor_2")),
				Not(ContainElement(HaveField("Label", "sensor 1"))),
			))
		})

		It("Should offer nothing inside the quotes", func(ctx SpecContext) {
			server := open(ctx, "func f() {\n    y := 'sen'\n}", "sensor 1")
			Expect(complete(ctx, server, 1, 13)).To(BeEmpty())
		})
	})
})
